package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/guregu/null/v5"
	"github.com/jmoiron/sqlx"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	"github.com/oxynote/oxynote/server/core/internal/document/comment"
	"github.com/oxynote/oxynote/server/core/pkg/sqlutil"
	"github.com/oxynote/oxynote/server/core/pkg/timeutil"
	"github.com/rs/xid"
)

// _activityEntryWindow is how long an entry keeps taking the later changes
// of the same kind its actor makes.
const _activityEntryWindow = 30 * time.Minute

// RecordDocumentCommentDetached records the edit that detached the comment.
func (a *agent) RecordDocumentCommentDetached(ctx context.Context, c comment.Comment, le comment.LostEdit) error {
	return a.insertDocumentActivityEntries(ctx, a.sql, activity.NewCommentDetached(c, le))
}

// RecordDocumentContentEdit adds a save to the content edit entry of each
// of its editors, up to the given history entry. It returns the id of the
// first editor's entry. It runs in the transaction that wrote the branch,
// because that write keeps two saves from both opening an entry.
func (a *agent) RecordDocumentContentEdit(
	ctx context.Context,
	doc document.Document,
	historyEntryID xid.ID,
	editors []document.Actor,
) (null.Value[xid.ID], error) {
	var first null.Value[xid.ID]

	err := sqlutil.WrapTx(ctx, a.sql, func(tx *sqlx.Tx) error {
		for _, ed := range editors {
			e := activity.NewContentEdited(ed, doc, historyEntryID, timeutil.Now())

			id, err := a.recordDocumentActivityEntry(ctx, tx, e, a.selectOpenDocumentActivityEntry(e), "lastVersionId")
			if err != nil {
				return err
			}

			if !first.Valid {
				first = null.ValueFrom(id)
			}
		}

		return nil
	})

	return first, err
}

// RecordDocumentValueChange adds a rename or an icon change to its actor's
// entry, unless another change of that kind or a merge of the branch came
// after it. An entry that is back at its first value is deleted. It runs in the transaction that wrote
// the branch, like RecordDocumentContentEdit.
func (a *agent) RecordDocumentValueChange(ctx context.Context, e activity.Entry) error {
	return sqlutil.WrapTx(ctx, a.sql, func(tx *sqlx.Tx) error {
		open := a.selectOpenDocumentActivityEntry(e).
			Where(`NOT EXISTS (
				SELECT 1 FROM document_activity_entries n
				WHERE n.fk_branch_id = e.fk_branch_id
				AND n.type = e.type
				AND (n.created_at, n.id) > (e.created_at, e.id)
			)`).
			Where(`NOT EXISTS (
				SELECT 1 FROM document_activity_entries m
				WHERE m.fk_document_id = e.fk_document_id
				AND m.type = ?
				AND m.data -> 'source' ->> 'id' = e.fk_branch_id
				AND m.created_at > e.updated_at
			)`, activity.TypeBranchMerged)

		id, err := a.recordDocumentActivityEntry(ctx, tx, e, open, "to")
		if err != nil {
			return err
		}

		q, args := a.builder.Delete("document_activity_entries").
			Where(sq.Eq{"id": id}).
			Where("data ->> 'from' = data ->> 'to'").
			MustSql()

		_, err = tx.ExecContext(ctx, q, args...)

		return err
	})
}

// recordDocumentActivityEntry sets one data field of the open entry to the
// value it has in e, or inserts e when no entry is open. It returns the id
// of the entry that holds the change.
func (a *agent) recordDocumentActivityEntry(
	ctx context.Context,
	tx *sqlx.Tx,
	e activity.Entry,
	open sq.SelectBuilder,
	field string,
) (xid.ID, error) {
	q, args := open.MustSql()

	var id xid.ID

	err := sqlx.GetContext(ctx, tx, &id, q, args...)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return e.ID, a.insertDocumentActivityEntries(ctx, tx, e)
		}

		return xid.ID{}, err
	}

	data, err := json.Marshal(e.Data)
	if err != nil {
		// NOCOV: the data structs hold only plain values.
		return xid.ID{}, err
	}

	q, args = a.builder.Update("document_activity_entries").
		Set("data", sq.Expr("jsonb_set(data, ARRAY[?], ?::jsonb -> ?)", field, string(data), field)).
		Set("updated_at", e.CreatedAt).
		Where(sq.Eq{"id": id}).
		MustSql()

	_, err = tx.ExecContext(ctx, q, args...)

	return id, err
}

// selectOpenDocumentActivityEntry prepares a sql select statement for the
// id of the entry that takes e's change: the newest one of the same type,
// actor and branch. A merge into the branch since it last grew closes it.
func (a *agent) selectOpenDocumentActivityEntry(e activity.Entry) sq.SelectBuilder {
	return a.builder.Select("e.id").
		From("document_activity_entries e").
		Where(sq.Eq{
			"e.fk_organization_id": e.OrganizationID,
			"e.fk_branch_id":       e.Branch.V.ID,
			"e.type":               e.Type,
			"e.actor_kind":         e.Actor.Kind,
			"e.fk_actor_id":        e.Actor.UserID,
			"e.actor_client_id":    e.Actor.ClientID,
		}).
		Where(sq.Gt{"e.created_at": e.CreatedAt.Add(-_activityEntryWindow)}).
		Where(`NOT EXISTS (
			SELECT 1 FROM document_activity_entries m
			WHERE m.fk_branch_id = e.fk_branch_id
			AND m.type = ?
			AND m.created_at > e.updated_at
		)`, activity.TypeBranchMerged).
		OrderBy("e.created_at DESC", "e.id DESC").
		Limit(1)
}

// insertDocumentActivityEntries inserts the entries through the given
// executor, all in one statement.
func (a *agent) insertDocumentActivityEntries(ctx context.Context, ex sqlx.ExecerContext, entries ...activity.Entry) error {
	if len(entries) == 0 {
		return nil
	}

	b := a.builder.Insert("document_activity_entries").Columns(
		"id",
		"fk_organization_id",
		"fk_document_id",
		"fk_branch_id",
		"actor_kind",
		"fk_actor_id",
		"actor_client_id",
		"category",
		"type",
		"data",
		"created_at",
		"updated_at",
	)

	for _, e := range entries {
		data, err := json.Marshal(e.Data)
		if err != nil {
			return err
		}

		b = b.Values(
			e.ID,
			e.OrganizationID,
			e.DocumentID,
			null.NewValue(e.Branch.V.ID, e.Branch.Valid),
			e.Actor.Kind,
			e.Actor.UserID,
			e.Actor.ClientID,
			e.Type.Category(),
			e.Type,
			data,
			e.CreatedAt,
			e.UpdatedAt,
		)
	}

	q, args := b.MustSql()

	_, err := ex.ExecContext(ctx, q, args...)

	return err
}

// FetchDocumentActivity retrieves a page of the document's log. The names
// of the documents it points at are not checked against what the reader
// can see.
func (a *agent) FetchDocumentActivity(
	ctx context.Context,
	documentID xid.ID,
	organizationID string,
	qr activity.Query,
) (activity.Page, error) {
	size := qr.PageSize()

	b := a.selectDocumentActivityEntry(a.builder.Select(), organizationID).
		Where(sq.Eq{"document_activity_entries.fk_document_id": documentID})

	b = a.applyDocumentActivityFilter(b, documentID, qr)
	b = a.applyDocumentActivityCursor(b, qr)

	// one entry past the page tells whether a next page exists.
	entries, err := a.fetchDocumentActivityEntries(ctx, b.Limit(size+1))
	if err != nil {
		return activity.Page{}, err
	}

	page := activity.Page{Entries: entries}

	if uint64(len(page.Entries)) > size {
		page.Entries = page.Entries[:size]

		last := page.Entries[size-1]
		page.Next = null.ValueFrom(activity.Cursor{CreatedAt: last.CreatedAt, ID: last.ID})
	}

	if err := a.loadDocumentActivityContentDiffs(ctx, page.Entries, organizationID); err != nil {
		return activity.Page{}, err
	}

	if err := a.loadDocumentActivityComments(ctx, page, organizationID); err != nil {
		return activity.Page{}, err
	}

	if err := a.loadDocumentActivityNames(ctx, page.Refs(), documentID, organizationID); err != nil {
		return activity.Page{}, err
	}

	return page, nil
}

// fetchDocumentActivityEntries retrieves the entries the statement selects.
// The names of what they point at are not set.
func (a *agent) fetchDocumentActivityEntries(ctx context.Context, b sq.SelectBuilder) ([]activity.Entry, error) {
	var rows []struct {
		activity.Entry

		BranchID null.Value[xid.ID] `db:"fk_branch_id"`
		RawData  []byte             `db:"data"`
	}

	q, args := b.MustSql()

	if err := sqlx.SelectContext(ctx, a.sql, &rows, q, args...); err != nil {
		return nil, err
	}

	entries := make([]activity.Entry, len(rows))

	for i, r := range rows {
		if err := r.Decode(r.RawData); err != nil {
			return nil, err
		}

		r.Branch = null.NewValue(activity.BranchRef{ID: r.BranchID.V}, r.BranchID.Valid)
		entries[i] = r.Entry
	}

	return entries, nil
}

// selectDocumentActivityEntry prepares a sql select statement for fetching
// the organization's activity entries.
func (a *agent) selectDocumentActivityEntry(b sq.SelectBuilder, organizationID string) sq.SelectBuilder {
	return b.Columns(
		`document_activity_entries.id AS "id"`,
		`document_activity_entries.fk_organization_id AS "fk_organization_id"`,
		`document_activity_entries.fk_document_id AS "fk_document_id"`,
		`document_activity_entries.type AS "type"`,
		`document_activity_entries.actor_kind AS "actor.actor_kind"`,
		`document_activity_entries.fk_actor_id AS "actor.fk_actor_id"`,
		`document_activity_entries.actor_client_id AS "actor.actor_client_id"`,
		`document_activity_entries.fk_branch_id AS "fk_branch_id"`,
		`document_activity_entries.data AS "data"`,
		`document_activity_entries.created_at AS "created_at"`,
		`document_activity_entries.updated_at AS "updated_at"`,
	).
		From("document_activity_entries").
		Where(sq.Eq{"document_activity_entries.fk_organization_id": organizationID})
}

// applyDocumentActivityFilter keeps the document's entries the query asks
// for.
func (a *agent) applyDocumentActivityFilter(b sq.SelectBuilder, documentID xid.ID, qr activity.Query) sq.SelectBuilder {
	if len(qr.Categories) > 0 {
		b = b.Where(sq.Eq{"category": qr.Categories})
	}

	if len(qr.BranchIDs) > 0 {
		b = b.Where(sq.Or{
			sq.Eq{"fk_branch_id": qr.BranchIDs},
			sq.Eq{
				"type":                      activity.TypeBranchMerged,
				"data -> 'source' ->> 'id'": qr.BranchIDs,
			},
		})
	}

	if len(qr.UserIDs) > 0 || len(qr.ActorKinds) > 0 {
		b = b.Where(sq.Or{
			actorFilter("actor_kind", "fk_actor_id", qr),
			// the system writes a detached entry for the people whose edits
			// deleted the text.
			sq.And{
				sq.Eq{"type": activity.TypeCommentDetached},
				a.builder.Select("1").
					From("jsonb_array_elements(data -> 'editors') editor").
					Where(actorFilter("editor ->> 'kind'", "editor ->> 'userId'", qr)).
					Prefix("EXISTS (").
					Suffix(")"),
			},
			// a thread also belongs to the people who replied in it.
			sq.And{
				sq.Eq{"type": activity.TypeCommentCreated},
				a.builder.Select("data -> 'comment' ->> 'id'").
					From("document_activity_entries").
					Where(sq.Eq{
						"fk_document_id": documentID,
						"category":       activity.CategoryComment,
						"type":           activity.TypeCommentReplied,
					}).
					Where(actorFilter("actor_kind", "fk_actor_id", qr)).
					Prefix("data -> 'comment' ->> 'id' IN (").
					Suffix(")"),
			},
		})
	}

	if !qr.From.IsZero() {
		b = b.Where(sq.GtOrEq{"document_activity_entries.created_at": qr.From.UTC()})
	}

	if !qr.To.IsZero() {
		b = b.Where(sq.Lt{"document_activity_entries.created_at": qr.To.UTC()})
	}

	if len(qr.CommentStatuses) > 0 {
		b = b.Where(sq.Eq{"type": activity.TypeCommentCreated}).
			Where(a.selectDocumentActivityThread(qr.CommentStatuses).Prefix("EXISTS (").Suffix(")"))
	}

	// the thread's own entry shows its replies, so they are listed only for
	// one thread.
	if qr.CommentID.IsNil() {
		return b.Where(sq.NotEq{"type": activity.TypeCommentReplied})
	}

	return b.Where(sq.Eq{
		"category":                   activity.CategoryComment,
		"data -> 'comment' ->> 'id'": qr.CommentID.String(),
	})
}

// actorFilter matches the query's users and actor kinds against the given
// expressions.
func actorFilter(kind, userID string, qr activity.Query) sq.Eq {
	eq := sq.Eq{}

	if len(qr.UserIDs) > 0 {
		eq[userID] = qr.UserIDs
	}

	if len(qr.ActorKinds) > 0 {
		eq[kind] = qr.ActorKinds
	}

	return eq
}

// selectDocumentActivityThread prepares a sql select statement for the
// thread an entry started, when it has one of the given statuses. A thread
// with nothing left in it has none.
func (a *agent) selectDocumentActivityThread(statuses []activity.CommentStatus) sq.SelectBuilder {
	match := sq.Or{}

	for _, cs := range statuses {
		switch cs {
		case activity.CommentStatusOpen:
			match = append(match, sq.Expr("NOT c.resolved"))
		case activity.CommentStatusResolved:
			match = append(match, sq.Expr("c.resolved"))
		case activity.CommentStatusDetached:
			match = append(match, sq.Expr("c.detached_at IS NOT NULL"))
		}
	}

	return a.builder.Select("1").
		From("document_comments c").
		Where("c.id = data -> 'comment' ->> 'id'").
		Where("c.fk_organization_id = document_activity_entries.fk_organization_id").
		Where(`(c.deleted_at IS NULL OR EXISTS (
			SELECT 1 FROM document_comment_replies r
			WHERE r.fk_document_comment_id = c.id AND r.deleted_at IS NULL
		))`).
		Where(match)
}

// applyDocumentActivityCursor sorts the entries and skips the ones up to
// the query's cursor.
func (a *agent) applyDocumentActivityCursor(b sq.SelectBuilder, qr activity.Query) sq.SelectBuilder {
	if qr.Sort == activity.SortOldest {
		if !qr.Cursor.ID.IsNil() {
			b = b.Where(
				"(document_activity_entries.created_at, document_activity_entries.id) > (?, ?)",
				qr.Cursor.CreatedAt,
				qr.Cursor.ID,
			)
		}

		return b.OrderBy("document_activity_entries.created_at", "document_activity_entries.id")
	}

	if !qr.Cursor.ID.IsNil() {
		b = b.Where(
			"(document_activity_entries.created_at, document_activity_entries.id) < (?, ?)",
			qr.Cursor.CreatedAt,
			qr.Cursor.ID,
		)
	}

	return b.OrderBy("document_activity_entries.created_at DESC", "document_activity_entries.id DESC")
}
