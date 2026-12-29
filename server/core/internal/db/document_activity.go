package db

import (
	"context"
	"encoding/json"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/guregu/null/v5"
	"github.com/jmoiron/sqlx"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	"github.com/oxynote/oxynote/server/core/internal/document/comment"
	"github.com/rs/xid"
)

// RecordDocumentCommentDetached records the edit that detached the comment.
func (a *agent) RecordDocumentCommentDetached(ctx context.Context, c comment.Comment, le comment.LostEdit) error {
	return a.insertDocumentActivityEntries(ctx, a.sql, activity.NewCommentDetached(c, le))
}

// recordDocumentActivityEntry adds a change to its actor's newest entry of
// that type, or inserts it when that entry does not take it. An entry that
// is back at its first value is deleted. It returns the id of the entry that
// holds the change. The caller has written the branch in this transaction,
// so no other save can run at the same time.
func (a *agent) recordDocumentActivityEntry(ctx context.Context, tx *sqlx.Tx, e activity.Entry) (xid.ID, error) {
	newest, err := a.fetchNewestDocumentActivityEntry(ctx, tx, e)
	if err != nil {
		return xid.ID{}, err
	}

	lastMerge, err := a.fetchLastMergeTime(ctx, tx, e)
	if err != nil {
		return xid.ID{}, err
	}

	if newest == nil || !newest.Takes(e, lastMerge) {
		return e.ID, a.insertDocumentActivityEntries(ctx, tx, e)
	}

	newest.Extend(e)

	if newest.Undone() {
		return newest.ID, a.deleteDocumentActivityEntry(ctx, tx, newest.ID)
	}

	return newest.ID, a.updateDocumentActivityEntry(ctx, tx, *newest)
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

// updateDocumentActivityEntry stores the data of an entry that took a later
// change.
func (a *agent) updateDocumentActivityEntry(ctx context.Context, tx *sqlx.Tx, e activity.Entry) error {
	data, err := json.Marshal(e.Data)
	if err != nil {
		// NOCOV: the data structs hold only plain values.
		return err
	}

	q, args := a.builder.Update("document_activity_entries").
		Set("data", data).
		Set("updated_at", e.UpdatedAt).
		Where(sq.Eq{"id": e.ID}).
		MustSql()

	_, err = tx.ExecContext(ctx, q, args...)

	return err
}

// deleteDocumentActivityEntry deletes the entry.
func (a *agent) deleteDocumentActivityEntry(ctx context.Context, tx *sqlx.Tx, id xid.ID) error {
	q, args := a.builder.Delete("document_activity_entries").
		Where(sq.Eq{"id": id}).
		MustSql()

	_, err := tx.ExecContext(ctx, q, args...)

	return err
}

// fetchNewestDocumentActivityEntry retrieves the newest entry of e's type,
// branch and actor, or nil.
func (a *agent) fetchNewestDocumentActivityEntry(ctx context.Context, tx *sqlx.Tx, e activity.Entry) (*activity.Entry, error) {
	b := a.selectDocumentActivityEntry(a.builder.Select(), e.OrganizationID).
		Where(sq.Eq{
			"fk_branch_id":    e.Branch.V.ID,
			"type":            e.Type,
			"actor_kind":      e.Actor.Kind,
			"fk_actor_id":     e.Actor.UserID,
			"actor_client_id": e.Actor.ClientID,
		}).
		OrderBy("created_at DESC", "id DESC").
		Limit(1)

	entries, err := a.fetchDocumentActivityEntries(ctx, tx, b)
	if err != nil || len(entries) == 0 {
		return nil, err
	}

	return &entries[0], nil
}

// fetchLastMergeTime retrieves when e's branch was last merged, into another
// one or with another into it, or a zero time.
func (a *agent) fetchLastMergeTime(ctx context.Context, tx *sqlx.Tx, e activity.Entry) (time.Time, error) {
	q, args := a.builder.Select("MAX(created_at)").
		From("document_activity_entries").
		Where(sq.Eq{
			"fk_organization_id": e.OrganizationID,
			"fk_document_id":     e.DocumentID,
			"type":               activity.TypeBranchMerged,
		}).
		Where(sq.Or{
			sq.Eq{"fk_branch_id": e.Branch.V.ID},
			sq.Eq{"data -> 'source' ->> 'id'": e.Branch.V.ID},
		}).
		MustSql()

	var at null.Time

	err := sqlx.GetContext(ctx, tx, &at, q, args...)

	return at.Time, err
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
	entries, err := a.fetchDocumentActivityEntries(ctx, a.sql, b.Limit(size+1))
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

	if err := a.loadDocumentActivityRefs(ctx, page.Refs(), documentID, organizationID); err != nil {
		return activity.Page{}, err
	}

	return page, nil
}

// fetchDocumentActivityEntries retrieves the entries the statement selects.
// The names of what they point at are not set.
func (a *agent) fetchDocumentActivityEntries(ctx context.Context, qx sqlx.QueryerContext, b sq.SelectBuilder) ([]activity.Entry, error) {
	var rows []struct {
		activity.Entry

		BranchID null.Value[xid.ID] `db:"fk_branch_id"`
		RawData  []byte             `db:"data"`
	}

	q, args := b.MustSql()

	if err := sqlx.SelectContext(ctx, qx, &rows, q, args...); err != nil {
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
func actorFilter(kindExpr, userIDExpr string, qr activity.Query) sq.Eq {
	eq := sq.Eq{}

	if len(qr.UserIDs) > 0 {
		eq[userIDExpr] = qr.UserIDs
	}

	if len(qr.ActorKinds) > 0 {
		eq[kindExpr] = qr.ActorKinds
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
