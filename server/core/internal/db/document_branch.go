package db

import (
	"context"
	"database/sql"
	"errors"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/guregu/null/v5"
	"github.com/jmoiron/sqlx"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	"github.com/oxynote/oxynote/server/core/internal/document/history"
	"github.com/oxynote/oxynote/server/core/internal/document/hook"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/sqlutil"
	"github.com/oxynote/oxynote/server/core/pkg/timeutil"
	"github.com/rs/xid"
)

// _historyAggregationDuration is the length of the time bucket that
// ordinary history entries of one branch collapse into.
var _historyAggregationDuration = 30 * time.Minute

// ForkDocumentBranch inserts a branch forked from the source branch of the
// same document, with copies of the source's hooks and tags, and records it
// in the log and in history. A taken branch name surfaces as the
// duplicate-name unique violation — swallowing it would hand the caller the
// pre-existing branch as if it were freshly created.
func (a *agent) ForkDocumentBranch(ctx context.Context, actor document.Actor, source, fork document.Document) error {
	return sqlutil.WrapTx(ctx, a.sql, func(tx *sqlx.Tx) error {
		q, args := a.builder.Insert("document_branches").
			SetMap(documentBranchRow(fork)).
			MustSql()

		if _, err := tx.ExecContext(ctx, q, args...); err != nil {
			return err
		}

		err := a.copyDocumentHooks(ctx, tx, source.BranchID, fork.BranchID, fork.ID, fork.OrganizationID, nil)
		if err != nil {
			return err
		}

		// the hooks are in place, so the history entry lists them.
		_, err = a.recordDocumentBranchHistoryEntry(ctx, tx, fork.BranchID, fork.OrganizationID, actor.UserID, true)
		if err != nil {
			return err
		}

		if err = a.copyBranchTags(ctx, tx, fork.OrganizationID, source.BranchID, fork.BranchID); err != nil {
			return err
		}

		return a.insertDocumentActivityEntries(ctx, tx, activity.NewBranchForked(actor, source, fork))
	})
}

// FetchDocumentBranches fetches all branches for a document as lightweight summaries.
func (a *agent) FetchDocumentBranches(ctx context.Context, docID xid.ID, organizationID string) ([]document.BranchSummary, error) {
	q, args := a.selectBranchSummary(a.builder.Select()).
		Where(sq.Eq{
			"fk_document_id":     docID,
			"fk_organization_id": organizationID,
		}).
		MustSql()

	branches := []document.BranchSummary{}

	if err := sqlx.SelectContext(ctx, a.sql, &branches, q, args...); err != nil {
		return nil, err
	}

	return branches, nil
}

// FetchDocumentBranchesByOrganizationID fetches every branch of the
// organization's documents as lightweight summaries, grouped by document
// with each document's default branch first.
func (a *agent) FetchDocumentBranchesByOrganizationID(ctx context.Context, organizationID string) ([]document.BranchSummary, error) {
	q, args := a.selectBranchSummary(a.builder.Select()).
		Where(sq.Eq{
			"fk_organization_id": organizationID,
		}).
		OrderBy("fk_document_id", `"default" DESC`, "created_at", "id").
		MustSql()

	branches := []document.BranchSummary{}

	if err := sqlx.SelectContext(ctx, a.sql, &branches, q, args...); err != nil {
		return nil, err
	}

	return branches, nil
}

// PersistDocumentBranch stores the branch as the editor sent it, and records
// the change in its history and its activity log. It returns the id of the
// content edit entry, or null when no one edited the content.
func (a *agent) PersistDocumentBranch(ctx context.Context, before, after document.Document, ui document.UpdateInput) (null.Value[xid.ID], error) {
	var editID null.Value[xid.ID]

	err := sqlutil.WrapTx(ctx, a.sql, func(tx *sqlx.Tx) error {
		if err := a.updateDocument(ctx, tx, after); err != nil {
			return err
		}

		// Hocuspocus also persists when it first loads a page, with no
		// change.
		if before.SnapshotEqual(after) {
			return nil
		}

		// without authors, LastUpdatedBy still names an earlier editor.
		var by null.String
		if !ui.System && len(ui.Authors) > 0 {
			by = after.LastUpdatedBy
		}

		historyEntryID, err := a.recordDocumentBranchHistoryEntry(ctx, tx, after.BranchID, after.OrganizationID, by, false)
		if err != nil {
			return err
		}

		// a system write is in the history, but has no one to credit in the
		// log.
		if ui.System {
			return nil
		}

		for _, e := range activity.NewValueChanges(before, after, ui) {
			if _, err = a.recordDocumentActivityEntry(ctx, tx, e); err != nil {
				return err
			}
		}

		if after.ContentEdited(before) {
			for _, ed := range ui.Editors {
				id, err := a.recordDocumentActivityEntry(ctx, tx, activity.NewContentEdited(ed, after, historyEntryID))
				if err != nil {
					return err
				}

				if !editID.Valid {
					editID = null.ValueFrom(id)
				}
			}
		}

		return nil
	})

	return editID, err
}

// MergeDocumentBranch stores target, which holds the source branch's
// content, with the hooks, tags and approvals of the source branch in place
// of its own. The target's comments are cleared. It records what the merge
// replaced.
func (a *agent) MergeDocumentBranch(ctx context.Context, actor document.Actor, source, target document.Document) error {
	return sqlutil.WrapTx(ctx, a.sql, func(tx *sqlx.Tx) error {
		var (
			orgID = target.OrganizationID
			merge activity.Merge
			err   error
		)

		merge.Reviewers, err = a.fetchBranchReviewers(ctx, tx, source.BranchID, orgID)
		if err != nil {
			return err
		}

		merge.HooksBefore, err = a.fetchDocumentHooksByBranchID(ctx, tx, target.BranchID, orgID)
		if err != nil {
			return err
		}

		merge.HooksAfter, err = a.fetchDocumentHooksByBranchID(ctx, tx, source.BranchID, orgID)
		if err != nil {
			return err
		}

		// a hook save locks the hook and then the branch, and a content save
		// the branch and then its comments. Another order can deadlock.
		if err = a.detachDocumentHooksByBranchID(ctx, tx, target.BranchID, orgID); err != nil {
			return err
		}

		if err = a.updateDocument(ctx, tx, target); err != nil {
			return err
		}

		merge.CommentsCleared, err = a.deleteDocumentCommentsByBranchID(ctx, tx, target.BranchID, orgID)
		if err != nil {
			return err
		}

		for _, hk := range merge.HooksAfter {
			if err = a.insertDocumentHook(ctx, tx, hk.NewCopy(target.ID, target.BranchID, hk.BlockID)); err != nil {
				return err
			}
		}

		// the hooks are in place, so the history entry lists them.
		if _, err = a.recordDocumentBranchHistoryEntry(ctx, tx, target.BranchID, orgID, actor.UserID, true); err != nil {
			return err
		}

		if err = a.insertDocumentActivityEntries(ctx, tx, activity.NewBranchMerged(actor, source, target, merge)); err != nil {
			return err
		}

		if err = a.replaceBranchTags(ctx, tx, orgID, source.BranchID, target.BranchID); err != nil {
			return err
		}

		return a.promoteBranchApprovals(ctx, tx, source.BranchID, target.BranchID, orgID)
	})
}

// DeleteDocumentBranch deletes the document's branch with its comments and
// records it. A branch that is already gone changes nothing.
func (a *agent) DeleteDocumentBranch(ctx context.Context, actor document.Actor, doc document.Document) error {
	return sqlutil.WrapTx(ctx, a.sql, func(tx *sqlx.Tx) error {
		q, args := a.builder.Delete("document_branches").
			Where(sq.Eq{
				"id":                 doc.BranchID,
				"fk_organization_id": doc.OrganizationID,
			}).
			Suffix("RETURNING branch_name").
			MustSql()

		// the branch may have been renamed since doc was read.
		if err := sqlx.GetContext(ctx, tx, &doc.BranchName, q, args...); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}

			return err
		}

		// the branch goes first, in the order a save locks them.
		if _, err := a.deleteDocumentCommentsByBranchID(ctx, tx, doc.BranchID, doc.OrganizationID); err != nil {
			return err
		}

		return a.insertDocumentActivityEntries(ctx, tx, activity.NewBranchDeleted(actor, doc))
	})
}

// UpdateDocumentBranchMetadata updates the name and protection status of a
// branch and records what differs from before. It does not modify content or
// insert a history entry.
func (a *agent) UpdateDocumentBranchMetadata(ctx context.Context, actor document.Actor, before, after document.Document) error {
	return sqlutil.WrapTx(ctx, a.sql, func(tx *sqlx.Tx) error {
		q, args := a.builder.Update("document_branches").
			SetMap(map[string]any{
				"branch_name":        after.BranchName,
				"protected":          after.Protected,
				"updated_at":         after.UpdatedAt,
				"fk_last_updated_by": after.LastUpdatedBy,
			}).
			Where(sq.Eq{
				"id":                 after.BranchID,
				"fk_organization_id": after.OrganizationID,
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

		return a.insertDocumentActivityEntries(ctx, tx, activity.NewBranchUpdated(actor, before, after)...)
	})
}

// CheckDocumentBranchExists checks if a branch exists in the given document
// of the organization.
func (a *agent) CheckDocumentBranchExists(ctx context.Context, docID, branchID xid.ID, organizationID string) error {
	var n int

	q, args := a.builder.Select("1").From("document_branches").
		Where(sq.Eq{
			"id":                 branchID,
			"fk_document_id":     docID,
			"fk_organization_id": organizationID,
		}).
		Limit(1).
		MustSql()

	return sqlx.GetContext(ctx, a.sql, &n, q, args...)
}

// FetchDocumentBranch fetches a document joined against one of its own
// branches. A branch of another document is not found.
func (a *agent) FetchDocumentBranch(ctx context.Context, docID, branchID xid.ID, organizationID string) (*document.Document, error) {
	q, args := a.selectDocumentBranch(a.builder.Select()).
		Where(sq.Eq{
			"db.id":                        branchID,
			"documents.id":                 docID,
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

// FetchDocumentByBranchID fetches a document joined against the branch identified by branchID.
func (a *agent) FetchDocumentByBranchID(ctx context.Context, branchID xid.ID, organizationID string) (*document.Document, error) {
	q, args := a.selectDocumentBranch(a.builder.Select()).
		Where(sq.Eq{
			"db.id":                        branchID,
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

// FetchDocumentBranchHistoryEntry fetches a history entry of the branch.
func (a *agent) FetchDocumentBranchHistoryEntry(
	ctx context.Context,
	id xid.ID,
	branchID xid.ID,
	organizationID string,
) (*history.Entry, error) {
	q, args := a.selectDocumentBranchHistoryEntry(a.builder.Select()).
		Where(sq.Eq{
			"id":           id,
			"fk_branch_id": branchID,
		}).
		Where("fk_document_id IN (SELECT id FROM documents WHERE fk_organization_id = ?)", organizationID).
		MustSql()

	entry := &history.Entry{}

	if err := sqlx.GetContext(ctx, a.sql, entry, q, args...); err != nil {
		return nil, err
	}

	return entry, nil
}

// FetchDocumentsByBranchIDs fetches the documents joined against each of
// the given branches within the organization. A branch that does not exist
// there is left out, and the order is unspecified.
func (a *agent) FetchDocumentsByBranchIDs(ctx context.Context, branchIDs []xid.ID, organizationID string) ([]document.Document, error) {
	docs := []document.Document{}

	if len(branchIDs) == 0 {
		return docs, nil
	}

	q, args := a.selectDocumentBranch(a.builder.Select()).
		Where(sq.Eq{
			"db.id":                        branchIDs,
			"documents.fk_organization_id": organizationID,
		}).
		MustSql()

	if err := sqlx.SelectContext(ctx, a.sql, &docs, q, args...); err != nil {
		return nil, err
	}

	return docs, nil
}

// FetchDocumentBranchesUnsafe fetches all branches for a document as lightweight
// summaries without checking organization ownership.
// This is intended only for internal system use cases.
func (a *agent) FetchDocumentBranchesUnsafe(ctx context.Context, docID xid.ID) ([]document.BranchSummary, error) {
	q, args := a.selectBranchSummary(a.builder.Select()).
		Where(sq.Eq{
			"fk_document_id": docID,
		}).
		MustSql()

	branches := []document.BranchSummary{}

	if err := sqlx.SelectContext(ctx, a.sql, &branches, q, args...); err != nil {
		return nil, err
	}

	return branches, nil
}

// FetchDocumentBranchUnsafe fetches a document joined against one of its own
// branches without checking organization ownership. A branch of another
// document is not found.
// This is intended only for internal system use cases.
func (a *agent) FetchDocumentBranchUnsafe(ctx context.Context, docID, branchID xid.ID) (*document.Document, error) {
	q, args := a.selectDocumentBranch(a.builder.Select()).
		Where(sq.Eq{
			"db.id":        branchID,
			"documents.id": docID,
		}).
		Limit(1).
		MustSql()

	doc := &document.Document{}

	if err := sqlx.GetContext(ctx, a.sql, doc, q, args...); err != nil {
		return nil, err
	}

	return doc, nil
}

// FetchDocumentUnsafeByBranchID fetches a document joined against the branch
// identified by branchID without checking organization ownership.
// This is intended only for internal system use cases.
func (a *agent) FetchDocumentUnsafeByBranchID(ctx context.Context, branchID xid.ID) (*document.Document, error) {
	q, args := a.selectDocumentBranch(a.builder.Select()).
		Where(sq.Eq{
			"db.id": branchID,
		}).
		Limit(1).
		MustSql()

	doc := &document.Document{}

	if err := sqlx.GetContext(ctx, a.sql, doc, q, args...); err != nil {
		return nil, err
	}

	return doc, nil
}

// FetchDocumentBranchesAfter fetches up to limit branches whose id sorts
// after the given one, joined against their document, in id order and
// across every organization.
func (a *agent) FetchDocumentBranchesAfter(ctx context.Context, after xid.ID, limit int) ([]document.Document, error) {
	// a zero id is compared as its string form, since its driver value
	// would be a null the comparison cannot take.
	q, args := a.selectDocumentBranch(a.builder.Select()).
		Where(sq.Gt{
			"db.id": after.String(),
		}).
		OrderBy("db.id ASC").
		Limit(uint64(limit)).
		MustSql()

	docs := []document.Document{}

	if err := sqlx.SelectContext(ctx, a.sql, &docs, q, args...); err != nil {
		return nil, err
	}

	return docs, nil
}

// selectDocumentBranch prepares a select statement joining a document against
// one of its branches. The organization scope is left to the caller, since
// the unsafe variants exist precisely to go without it.
func (a *agent) selectDocumentBranch(b sq.SelectBuilder) sq.SelectBuilder {
	return b.Columns(
		`db.id AS "branch_id"`,
		`documents.id AS "id"`,
		`documents.fk_organization_id AS "fk_organization_id"`,
		`documents.fk_parent_id AS "fk_parent_id"`,
		`db.branch_name AS "branch_name"`,
		`db.document_name AS "document_name"`,
		`db.icon AS "icon"`,
		`db.content AS "content"`,
		`db.raw_content AS "raw_content"`,
		`db.protected AS "protected"`,
		`db."default" AS "default"`,
		`db.created_at AS "created_at"`,
		`db.fk_created_by AS "fk_created_by"`,
		`db.updated_at AS "updated_at"`,
		`db.fk_last_updated_by AS "fk_last_updated_by"`,
	).From("documents").
		Join("document_branches db ON db.fk_document_id = documents.id")
}

// selectBranchSummary prepares a select statement for the lightweight branch
// summary columns. The organization scope is left to the caller, since the
// unsafe variants exist precisely to go without it.
func (a *agent) selectBranchSummary(b sq.SelectBuilder) sq.SelectBuilder {
	return b.Columns(
		`id AS "branch_id"`,
		`fk_document_id AS "document_id"`,
		`branch_name AS "branch_name"`,
		`document_name AS "document_name"`,
		`icon AS "icon"`,
		`protected AS "protected"`,
		`"default" AS "default"`,
		`created_at AS "created_at"`,
		`fk_created_by AS "fk_created_by"`,
		`updated_at AS "updated_at"`,
		`fk_last_updated_by AS "fk_last_updated_by"`,
	).From("document_branches")
}

// RecordDocumentBranchHistoryEntry records the branch as it stands, with
// the hooks its content holds. It locks the branch row before reading it,
// so two writers cannot race on the newest entry. Called inside the
// transaction that wrote the branch, it records what that transaction
// wrote.
//
// Ordinary entries aggregate: an edit in the same 30-minute bucket as the
// branch's newest ordinary entry updates that entry in place. A boundary
// entry (create, duplicate, fork, merge) is always its own row and closes
// the bucket. The count trim runs afterwards; age trimming lives in the
// file manager, since it has to reach branches that stopped writing.
// It returns the id of the entry that now holds the branch.
func (a *agent) RecordDocumentBranchHistoryEntry(
	ctx context.Context,
	branchID xid.ID,
	organizationID string,
	by null.String,
	boundary bool,
) (xid.ID, error) {
	var id xid.ID

	err := sqlutil.WrapTx(ctx, a.sql, func(tx *sqlx.Tx) error {
		var err error

		id, err = a.recordDocumentBranchHistoryEntry(ctx, tx, branchID, organizationID, by, boundary)

		return err
	})

	return id, err
}

// recordDocumentBranchHistoryEntry records the branch as the transaction
// sees it.
func (a *agent) recordDocumentBranchHistoryEntry(
	ctx context.Context,
	tx *sqlx.Tx,
	branchID xid.ID,
	organizationID string,
	by null.String,
	boundary bool,
) (xid.ID, error) {
	q, args := a.selectDocumentBranch(a.builder.Select()).
		Where(sq.Eq{
			"db.id":                        branchID,
			"documents.fk_organization_id": organizationID,
		}).
		// a stronger lock would deadlock two transactions that each
		// added a hook to the branch.
		Suffix("FOR NO KEY UPDATE OF db").
		MustSql()

	var doc document.Document

	if err := sqlx.GetContext(ctx, tx, &doc, q, args...); err != nil {
		return xid.ID{}, err
	}

	hooks, err := a.fetchDocumentBranchHistoryHooks(ctx, tx, branchID)
	if err != nil {
		return xid.ID{}, err
	}

	entry := history.NewEntry(
		doc,
		timeutil.Now(),
		by,
		history.NewHooks(doc, hooks),
		boundary,
	)

	return a.insertDocumentBranchHistoryEntry(ctx, tx, entry)
}

// insertDocumentBranchHistoryEntry writes the entry, folds it into the
// branch's newest one, or skips it when it matches the newest one. It
// returns the id of the row that holds the entry. The caller holds the
// branch row lock.
func (a *agent) insertDocumentBranchHistoryEntry(ctx context.Context, tx *sqlx.Tx, entry history.Entry) (xid.ID, error) {
	checksum, err := entry.Sum()
	if err != nil {
		return xid.ID{}, err
	}

	newest, err := a.fetchNewestDocumentBranchHistoryEntry(ctx, tx, entry.BranchID)
	if err != nil {
		return xid.ID{}, err
	}

	if newest != nil && newest.Checksum == checksum && !entry.Boundary {
		return newest.ID, nil
	}

	aggregates := newest != nil &&
		!newest.Boundary &&
		!entry.Boundary &&
		newest.CreatedAt.Truncate(_historyAggregationDuration).Equal(entry.CreatedAt.Truncate(_historyAggregationDuration))

	if aggregates {
		set := map[string]any{
			"document_name": entry.DocumentName,
			"icon":          entry.Icon,
			"content":       entry.Content,
			"hooks":         entry.Hooks,
			"checksum":      checksum,
			"updated_at":    entry.UpdatedAt,
		}

		// a system write has no author. Keep the user whose edits the
		// entry still holds.
		if entry.LastUpdatedBy.Valid {
			set["fk_last_updated_by"] = entry.LastUpdatedBy
		}

		q, args := a.builder.Update("document_branch_history_entries").
			SetMap(set).
			Where(sq.Eq{"id": newest.ID}).
			MustSql()

		if _, err = tx.ExecContext(ctx, q, args...); err != nil {
			return xid.ID{}, err
		}

		return newest.ID, nil
	}

	q, args := a.builder.Insert("document_branch_history_entries").
		SetMap(map[string]any{
			"id":                 entry.ID,
			"fk_document_id":     entry.DocumentID,
			"fk_branch_id":       entry.BranchID,
			"document_name":      entry.DocumentName,
			"icon":               entry.Icon,
			"content":            entry.Content,
			"hooks":              entry.Hooks,
			"fk_last_updated_by": entry.LastUpdatedBy,
			"boundary":           entry.Boundary,
			"checksum":           checksum,
			"created_at":         entry.CreatedAt,
			"updated_at":         entry.UpdatedAt,
		}).
		MustSql()

	if _, err := tx.ExecContext(ctx, q, args...); err != nil {
		return xid.ID{}, err
	}

	if err := a.trimDocumentBranchHistoryEntries(ctx, tx, entry.BranchID); err != nil {
		return xid.ID{}, err
	}

	return entry.ID, nil
}

// fetchDocumentBranchHistoryHooks fetches every hook of the branch,
// soft-deleted ones included. The fixed order keeps the entry checksum
// stable.
func (a *agent) fetchDocumentBranchHistoryHooks(ctx context.Context, q sqlx.QueryerContext, branchID xid.ID) ([]hook.Hook, error) {
	sqlq, args := a.selectDocumentHook(a.builder.Select()).
		Where(sq.Eq{"document_hooks.fk_branch_id": branchID}).
		OrderBy("document_hooks.created_at ASC", "document_hooks.id ASC").
		MustSql()

	hooks := []hook.Hook{}

	if err := sqlx.SelectContext(ctx, q, &hooks, sqlq, args...); err != nil {
		return nil, err
	}

	return hooks, nil
}

// fetchNewestDocumentBranchHistoryEntry retrieves the branch's newest
// history entry, or nil when the branch has none.
func (a *agent) fetchNewestDocumentBranchHistoryEntry(ctx context.Context, q sqlx.QueryerContext, branchID xid.ID) (*history.Entry, error) {
	sqlq, args := a.selectDocumentBranchHistoryEntry(a.builder.Select()).
		Where(sq.Eq{"fk_branch_id": branchID}).
		OrderBy("created_at DESC", "id DESC").
		Limit(1).
		MustSql()

	var newest history.Entry

	err := sqlx.GetContext(ctx, q, &newest, sqlq, args...)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil //nolint:nilnil // no entry is a regular outcome, not an error
		}

		return nil, err
	}

	return &newest, nil
}

// fetchDocumentBranchHistoryPredecessors maps each kept history entry
// of the ids to the entry before it on its branch. The value is null for
// a branch's oldest kept entry.
func (a *agent) fetchDocumentBranchHistoryPredecessors(
	ctx context.Context,
	ids []string,
	organizationID string,
) (map[string]null.String, error) {
	q, args := a.builder.Select(
		"e.id",
		`(SELECT p.id FROM document_branch_history_entries p
			WHERE p.fk_branch_id = e.fk_branch_id
			AND (p.created_at, p.id) < (e.created_at, e.id)
			ORDER BY p.created_at DESC, p.id DESC
			LIMIT 1)`,
	).
		From("document_branch_history_entries e").
		Join("documents ON documents.id = e.fk_document_id").
		Where(sq.Eq{
			"e.id":                         ids,
			"documents.fk_organization_id": organizationID,
		}).
		MustSql()

	return a.fetchStringMap(ctx, q, args)
}

// trimDocumentBranchHistoryEntries keeps only the newest entries of a branch.
func (a *agent) trimDocumentBranchHistoryEntries(ctx context.Context, ex sqlx.ExecerContext, branchID xid.ID) error {
	// a zero limit means unlimited retention; without this guard the
	// subquery below would emit LIMIT 0 and the delete would drop every
	// snapshot of the branch.
	if a.opts.MaxDocumentHistoryEntries == 0 {
		return nil
	}

	b := a.builder.Select("id").
		From("document_branch_history_entries").
		Where(sq.Eq{"fk_branch_id": branchID}).
		OrderBy("created_at DESC", "id DESC").
		Limit(a.opts.MaxDocumentHistoryEntries).
		Prefix("id NOT IN (").
		Suffix(")")

	q, args := a.builder.Delete("document_branch_history_entries").Where(sq.And{
		b,
		sq.Eq{"fk_branch_id": branchID},
	}).MustSql()

	_, err := ex.ExecContext(ctx, q, args...)

	return err
}

// selectDocumentBranchHistoryEntry prepares a sql select statement for
// fetching history entries.
func (a *agent) selectDocumentBranchHistoryEntry(b sq.SelectBuilder) sq.SelectBuilder {
	return b.Columns(
		`id AS "id"`,
		`fk_document_id AS "fk_document_id"`,
		`fk_branch_id AS "fk_branch_id"`,
		`document_name AS "document_name"`,
		`icon AS "icon"`,
		`content AS "content"`,
		`hooks AS "hooks"`,
		`fk_last_updated_by AS "fk_last_updated_by"`,
		`boundary AS "boundary"`,
		`checksum AS "checksum"`,
		`created_at AS "created_at"`,
		`updated_at AS "updated_at"`,
	).From("document_branch_history_entries")
}

// documentBranchRow maps a document's branch onto the document_branches
// columns.
func documentBranchRow(doc document.Document) map[string]any {
	return map[string]any{
		"id":                 doc.BranchID,
		"fk_document_id":     doc.ID,
		"fk_organization_id": doc.OrganizationID,
		"branch_name":        doc.BranchName,
		"document_name":      doc.DocumentName,
		"icon":               doc.Icon,
		"content":            doc.Content,
		"protected":          doc.Protected,
		`"default"`:          doc.Default,
		"raw_content":        doc.RawContent,
		"created_at":         doc.CreatedAt,
		"fk_created_by":      doc.CreatedBy,
		"updated_at":         doc.UpdatedAt,
		"fk_last_updated_by": doc.LastUpdatedBy,
	}
}
