package db

import (
	"context"
	"strings"

	sq "github.com/Masterminds/squirrel"
	"github.com/guregu/null/v5"
	"github.com/jmoiron/sqlx"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/sqlutil"
	"github.com/rs/xid"
)

// InsertDocument inserts a new document and its first branch atomically,
// last among its siblings, and records it.
func (a *agent) InsertDocument(ctx context.Context, actor document.Actor, doc document.Document) error {
	return a.insertDocument(ctx, doc, activity.NewDocumentCreated(actor, doc))
}

// InsertDuplicatedDocument inserts a document copied from the source one,
// as InsertDocument does, and records where it came from.
func (a *agent) InsertDuplicatedDocument(ctx context.Context, actor document.Actor, doc document.Document, sourceID xid.ID) error {
	return a.insertDocument(ctx, doc, activity.NewDocumentDuplicated(actor, doc, sourceID))
}

// insertDocument inserts a document, its first branch and its first
// activity entry.
func (a *agent) insertDocument(ctx context.Context, doc document.Document, entry activity.Entry) error {
	return sqlutil.WrapTx(ctx, a.sql, func(tx *sqlx.Tx) error {
		if err := a.lockOrganization(ctx, tx, doc.OrganizationID); err != nil {
			return err
		}

		pos, err := a.fetchNextSortIndex(ctx, tx, doc.ParentID, doc.OrganizationID)
		if err != nil {
			return err
		}

		q, args := a.builder.Insert("documents").
			SetMap(map[string]any{
				"id":                 doc.ID,
				"sort_index":         pos,
				"fk_organization_id": doc.OrganizationID,
				"fk_parent_id":       doc.ParentID,
				"created_at":         doc.CreatedAt,
				"fk_created_by":      doc.CreatedBy,
				"updated_at":         doc.UpdatedAt,
				"fk_last_updated_by": doc.LastUpdatedBy,
			}).MustSql()

		if _, err = tx.ExecContext(ctx, q, args...); err != nil {
			return err
		}

		q, args = a.builder.Insert("document_branches").
			SetMap(documentBranchRow(doc)).
			MustSql()

		if _, err = tx.ExecContext(ctx, q, args...); err != nil {
			return err
		}

		return a.insertDocumentActivityEntries(ctx, tx, entry)
	})
}

// fetchNextSortIndex retrieves the position after the last child of a
// parent. It is one past the highest index and not the count, because
// deletions and moves leave gaps.
func (a *agent) fetchNextSortIndex(ctx context.Context, tx *sqlx.Tx, parentID null.Value[xid.ID], organizationID string) (int64, error) {
	q, args := a.builder.Select("COALESCE(MAX(sort_index) + 1, 0)").From("documents").
		Where(sq.Eq{
			"fk_parent_id":       parentID,
			"fk_organization_id": organizationID,
		}).MustSql()

	var pos int64

	if err := sqlx.GetContext(ctx, tx, &pos, q, args...); err != nil {
		return 0, err
	}

	return pos, nil
}

// CheckDocumentExists returns nil if the document exists and belongs to the
// given organization, or sql.ErrNoRows if not found.
func (a *agent) CheckDocumentExists(ctx context.Context, id xid.ID, organizationID string) error {
	var n int

	q, args := a.builder.Select("1").From("documents").
		Where(sq.Eq{
			"id":                 id,
			"fk_organization_id": organizationID,
		}).
		Limit(1).
		MustSql()

	return sqlx.GetContext(ctx, a.sql, &n, q, args...)
}

// FetchDocument retrieves a document by its ID and organization ID,
// joined against the specified branch.
func (a *agent) FetchDocument(ctx context.Context, id xid.ID, organizationID, branchName string) (*document.Document, error) {
	q, args := a.selectDocumentWithBranch(a.builder.Select(), branchName).
		Where(sq.Eq{
			"documents.id":                 id,
			"documents.fk_organization_id": organizationID,
		}).
		Limit(1).
		MustSql()

	doc := &document.Document{}

	if err := sqlx.GetContext(ctx, a.sql, doc, q, args...); err != nil {
		return nil, err
	}

	return doc, nil
}

// UpdateDocumentTree gives sibling documents the order they are listed in.
func (a *agent) UpdateDocumentTree(ctx context.Context, ss document.Summaries, organizationID string) error {
	return sqlutil.WrapTx(ctx, a.sql, func(tx *sqlx.Tx) error {
		if err := a.lockOrganization(ctx, tx, organizationID); err != nil {
			return err
		}

		const q = `
			UPDATE documents
			SET sort_index = listed.position - 1
			FROM unnest(string_to_array($1, ',')) WITH ORDINALITY AS listed (id, position)
			WHERE documents.id = listed.id
				AND documents.fk_organization_id = $2
				AND documents.sort_index <> listed.position - 1
		`

		// the driver takes no slice, so the ids go in as one string.
		ids := make([]string, 0, len(ss))
		for _, s := range ss {
			ids = append(ids, s.ID.String())
		}

		_, err := tx.ExecContext(ctx, q, strings.Join(ids, ","), organizationID)

		return err
	})
}

// MoveDocumentToTop puts a document first among the children of its parent.
// It goes one below the lowest index, so its siblings keep theirs.
func (a *agent) MoveDocumentToTop(ctx context.Context, id xid.ID, parentID null.Value[xid.ID], organizationID string) error {
	return sqlutil.WrapTx(ctx, a.sql, func(tx *sqlx.Tx) error {
		if err := a.lockOrganization(ctx, tx, organizationID); err != nil {
			return err
		}

		q, args := a.builder.Update("documents").
			Set("sort_index", sq.Select("MIN(sort_index) - 1").
				From("documents").
				Where(sq.Eq{
					"fk_parent_id":       parentID,
					"fk_organization_id": organizationID,
				}).
				Prefix("(").
				Suffix(")")).
			Where(sq.Eq{
				"id":                 id,
				"fk_parent_id":       parentID,
				"fk_organization_id": organizationID,
			}).
			MustSql()

		res, err := tx.ExecContext(ctx, q, args...)
		if err != nil {
			return err
		}

		n, err := res.RowsAffected()
		if err != nil {
			return err
		}

		if n == 0 {
			return errutil.ErrNotFound
		}

		return nil
	})
}

// FetchDocumentTree fetches the document tree.
func (a *agent) FetchDocumentTree(ctx context.Context, organizationID string) (document.Summaries, error) {
	q, args := a.selectDocumentTree(a.builder.Select(), organizationID).
		MustSql()

	return a.fetchDocumentTree(ctx, null.Value[xid.ID]{}, q, args...)
}

// FetchDocumentTreeByDocumentParentID fetchs the document tree for the given parent id.
func (a *agent) FetchDocumentTreeByDocumentParentID(ctx context.Context, parentID null.Value[xid.ID], organizationID string) (document.Summaries, error) {
	q, args := a.selectDocumentTree(a.builder.Select(), organizationID).
		Where(sq.Eq{
			"documents.fk_parent_id": parentID,
		}).
		MustSql()

	return a.fetchDocumentTree(ctx, parentID, q, args...)
}

// UpdateDocument updates the content of a document's branch, with the
// document name and icon stored beside it. It leaves the branch name and
// protection alone, because the given document may hold old ones.
func (a *agent) UpdateDocument(ctx context.Context, doc document.Document) error {
	return sqlutil.WrapTx(ctx, a.sql, func(tx *sqlx.Tx) error {
		q, args := a.builder.Update("documents").
			SetMap(map[string]any{
				"updated_at":         doc.UpdatedAt,
				"fk_last_updated_by": doc.LastUpdatedBy,
			}).
			Where(sq.Eq{
				"id":                 doc.ID,
				"fk_organization_id": doc.OrganizationID,
			}).MustSql()

		if _, err := tx.ExecContext(ctx, q, args...); err != nil {
			return err
		}

		q, args = a.builder.Update("document_branches").
			SetMap(map[string]any{
				"document_name":      doc.DocumentName,
				"icon":               doc.Icon,
				"content":            doc.Content,
				"raw_content":        doc.RawContent,
				"updated_at":         doc.UpdatedAt,
				"fk_last_updated_by": doc.LastUpdatedBy,
			}).
			Where(sq.Eq{
				"id":                 doc.BranchID,
				"fk_organization_id": doc.OrganizationID,
			}).MustSql()

		res, err := tx.ExecContext(ctx, q, args...)
		if err != nil {
			return err
		}

		n, err := res.RowsAffected()
		if err != nil {
			return err
		}

		if n == 0 {
			return errutil.ErrNotFound
		}

		return nil
	})
}

// UpdateDocumentParentID moves a document from one parent to another,
// placing it last among its new siblings. A document moved to the top level
// keeps the rules it followed. With the same parent twice it changes
// nothing, but still keeps the tree from changing until the transaction
// ends.
func (a *agent) UpdateDocumentParentID(ctx context.Context, actor document.Actor, id xid.ID, fromID, toID null.Value[xid.ID], organizationID string) error {
	return sqlutil.WrapTx(ctx, a.sql, func(tx *sqlx.Tx) error {
		if err := a.lockOrganization(ctx, tx, organizationID); err != nil {
			return err
		}

		q, args := a.builder.Select("fk_parent_id").
			From("documents").
			Where(sq.Eq{
				"id":                 id,
				"fk_organization_id": organizationID,
			}).
			MustSql()

		var parentID null.Value[xid.ID]

		if err := sqlx.GetContext(ctx, tx, &parentID, q, args...); err != nil {
			return err
		}

		if parentID != fromID {
			return document.ErrParentChanged
		}

		if fromID == toID {
			return nil
		}

		if toID.Valid {
			cycle, err := a.checkDocumentCycle(ctx, tx, id, toID.V, organizationID)
			if err != nil {
				return err
			}

			if cycle {
				return document.ErrInvalidParent
			}
		} else {
			// a top-level document must own rules.
			if err := a.keepInheritedDocumentRules(ctx, tx, id, organizationID); err != nil {
				return err
			}
		}

		pos, err := a.fetchNextSortIndex(ctx, tx, toID, organizationID)
		if err != nil {
			return err
		}

		q, args = a.builder.Update("documents").
			SetMap(map[string]any{
				"fk_parent_id": toID,
				"sort_index":   pos,
			}).
			Where(sq.Eq{
				"id":                 id,
				"fk_organization_id": organizationID,
			}).MustSql()

		if _, err = tx.ExecContext(ctx, q, args...); err != nil {
			return err
		}

		return a.insertDocumentActivityEntries(ctx, tx, activity.NewDocumentMoved(actor, organizationID, id, toID))
	})
}

// checkDocumentCycle reports whether making parentID the parent of id would
// create a cycle, i.e. whether parentID is the document itself or one of
// its descendants. It walks up from the new parent, so the work is bounded
// by the tree depth rather than its size.
func (a *agent) checkDocumentCycle(ctx context.Context, q sqlx.QueryerContext, id, parentID xid.ID, organizationID string) (bool, error) {
	const query = `
		WITH RECURSIVE ancestors AS (
			SELECT id, fk_parent_id
			FROM documents
			WHERE id = $1 AND fk_organization_id = $3
			UNION ALL
			SELECT d.id, d.fk_parent_id
			FROM documents d
			JOIN ancestors a ON d.id = a.fk_parent_id
			WHERE d.fk_organization_id = $3
		)
		SELECT EXISTS (SELECT 1 FROM ancestors WHERE id = $2)
	`

	var cycle bool

	if err := sqlx.GetContext(ctx, q, &cycle, query, parentID, id, organizationID); err != nil {
		return false, err
	}

	return cycle, nil
}

// keepInheritedDocumentRules gives a document that inherits its rules a
// copy of them, so it keeps them once it has no parent.
func (a *agent) keepInheritedDocumentRules(ctx context.Context, tx *sqlx.Tx, id xid.ID, organizationID string) error {
	sourceID, err := a.fetchRulesSourceID(ctx, tx, id, organizationID)
	if err != nil {
		return err
	}

	if sourceID.IsZero() || sourceID == id {
		return nil
	}

	return a.copyDocumentRules(ctx, tx, sourceID, id, organizationID)
}

// fetchRulesSourceID retrieves the nearest document a document takes its
// rules from, itself included. It is zero when no document in the chain
// owns rules.
func (a *agent) fetchRulesSourceID(ctx context.Context, tx *sqlx.Tx, id xid.ID, organizationID string) (xid.ID, error) {
	q, args := a.builder.Select("id").
		Prefix(_rulesSourceCTE, id, organizationID, organizationID).
		From("ancestors").
		Where("everyone_access IS NOT NULL").
		MustSql()

	var ids []xid.ID

	if err := sqlx.SelectContext(ctx, tx, &ids, q, args...); err != nil {
		return xid.ID{}, err
	}

	if len(ids) == 0 {
		return xid.ID{}, nil
	}

	return ids[0], nil
}

// DeleteDocument deletes a document from the database, returning the ids
// of the document and of every descendant the delete cascaded to.
// Deleting the row destroys the subtree, so the ids are collected here
// rather than by the caller: after the delete there is nothing left to
// tell the search index which documents went away. The caller queues the
// index removal from them, in the same transaction when it runs in one.
func (a *agent) DeleteDocument(ctx context.Context, id xid.ID, organizationID string) ([]xid.ID, error) {
	var ids []xid.ID

	err := sqlutil.WrapTx(ctx, a.sql, func(tx *sqlx.Tx) error {
		if err := a.lockOrganization(ctx, tx, organizationID); err != nil {
			return err
		}

		var err error

		ids, err = a.fetchDocumentSubtreeIDs(ctx, tx, id, organizationID)
		if err != nil {
			return err
		}

		q, args := a.builder.Delete("documents").
			Where(sq.Eq{
				"id":                 id,
				"fk_organization_id": organizationID,
			}).MustSql()

		_, err = tx.ExecContext(ctx, q, args...)

		return err
	})
	if err != nil {
		return nil, err
	}

	return ids, nil
}

// fetchDocumentSubtreeIDs retrieves the IDs of the document and of every
// document below it in the tree.
func (a *agent) fetchDocumentSubtreeIDs(
	ctx context.Context,
	q sqlx.QueryerContext,
	id xid.ID,
	organizationID string,
) ([]xid.ID, error) {
	const query = `
		WITH RECURSIVE subtree AS (
			SELECT id
			FROM documents
			WHERE id = $1 AND fk_organization_id = $2
			UNION ALL
			SELECT d.id
			FROM documents d
			JOIN subtree s ON d.fk_parent_id = s.id
			WHERE d.fk_organization_id = $2
		)
		SELECT id FROM subtree
	`

	var ids []xid.ID

	if err := sqlx.SelectContext(ctx, q, &ids, query, id, organizationID); err != nil {
		return nil, err
	}

	return ids, nil
}

// fetchDocumentTree fetchs the document tree for the given query and arguments.
// Rows arrive ordered by sort index alone, so parents and children interleave.
// The tree is therefore indexed first and materialised afterwards: attaching
// children while scanning would mean holding pointers into child slices that
// a later append can reallocate, silently dropping whole subtrees.
func (a *agent) fetchDocumentTree(ctx context.Context, rootID null.Value[xid.ID], q string, args ...any) (document.Summaries, error) {
	var data []struct {
		*document.Summary

		ParentID null.Value[xid.ID] `db:"fk_parent_id"`
	}

	if err := sqlx.SelectContext(ctx, a.sql, &data, q, args...); err != nil {
		return nil, err
	}

	var (
		root      []xid.ID
		summaries = make(map[xid.ID]*document.Summary, len(data))
		children  = make(map[xid.ID][]xid.ID)
	)

	for _, d := range data {
		summaries[d.ID] = d.Summary

		if d.ParentID == rootID {
			root = append(root, d.ID)

			continue
		}

		children[d.ParentID.V] = append(children[d.ParentID.V], d.ID)
	}

	res := make(document.Summaries, 0, len(root))

	for _, id := range root {
		res = append(res, buildDocumentSubtree(id, summaries, children))
	}

	return res, nil
}

// buildDocumentSubtree materialises the subtree rooted at the given id.
// Documents whose parent is absent from the result set are unreachable from
// any root and stay out of the tree, as they did before.
func buildDocumentSubtree(
	id xid.ID,
	summaries map[xid.ID]*document.Summary,
	children map[xid.ID][]xid.ID,
) document.Summary {
	res := *summaries[id]

	ids := children[id]
	if len(ids) == 0 {
		return res
	}

	res.Children = make(document.Summaries, 0, len(ids))

	for _, childID := range ids {
		res.Children = append(res.Children, buildDocumentSubtree(childID, summaries, children))
	}

	return res
}

// selectDocumentTree prepares a sql select statement for fetching the document tree.
func (a *agent) selectDocumentTree(b sq.SelectBuilder, organizationID string) sq.SelectBuilder {
	return b.Columns(
		`documents.id AS "id"`,
		`db.document_name AS "document_name"`,
		`db.id AS "default_branch_id"`,
		`db.icon AS "icon"`,
		`db.protected AS "protected"`,
		`documents.fk_parent_id AS "fk_parent_id"`,
	).From("documents").
		// joined on the flag rather than the name, which is user-facing:
		// a renamed main branch would leave every row nameless.
		LeftJoin(`document_branches db ON db.fk_document_id = documents.id AND db."default"`).
		Where(sq.Eq{
			"documents.fk_organization_id": organizationID,
		}).
		OrderBy("documents.sort_index", "documents.id")
}

// selectDocumentWithBranch narrows the document-branch select down to the
// branch carrying the given name.
func (a *agent) selectDocumentWithBranch(b sq.SelectBuilder, branchName string) sq.SelectBuilder {
	return a.selectDocumentBranch(b).Where(sq.Eq{"db.branch_name": branchName})
}
