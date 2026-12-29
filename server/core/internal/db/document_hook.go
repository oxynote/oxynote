package db

import (
	"context"

	sq "github.com/Masterminds/squirrel"
	"github.com/guregu/null/v5"
	"github.com/jmoiron/sqlx"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	"github.com/oxynote/oxynote/server/core/internal/document/hook"
	"github.com/oxynote/oxynote/server/core/pkg/sqlutil"
	"github.com/rs/xid"
)

// InsertDocumentHook inserts a new document hook, and records it in the log
// and its branch in history. The summary is what a hook that triggered right
// away found.
func (a *agent) InsertDocumentHook(ctx context.Context, actor document.Actor, hk hook.Hook, summary any) error {
	return sqlutil.WrapTx(ctx, a.sql, func(tx *sqlx.Tx) error {
		if err := a.insertDocumentHook(ctx, tx, hk); err != nil {
			return err
		}

		if err := a.recordHookHistory(ctx, tx, actor, hk); err != nil {
			return err
		}

		return a.insertDocumentActivityEntries(ctx, tx, activity.NewHookCreated(actor, hk, summary)...)
	})
}

// CopyDocumentHooks inserts copies of a branch's hooks into another branch
// of the given document, which may be a new one. The copies are not set up.
// When newBlockIDs is set, block hooks follow it to their new block and
// those it does not name are dropped.
func (a *agent) CopyDocumentHooks(
	ctx context.Context,
	fromBranchID, toBranchID, documentID xid.ID,
	organizationID string,
	newBlockIDs map[string]string,
) error {
	return sqlutil.WrapTx(ctx, a.sql, func(tx *sqlx.Tx) error {
		return a.copyDocumentHooks(ctx, tx, fromBranchID, toBranchID, documentID, organizationID, newBlockIDs)
	})
}

// copyDocumentHooks inserts copies of a branch's hooks into another branch.
func (a *agent) copyDocumentHooks(
	ctx context.Context,
	tx *sqlx.Tx,
	fromBranchID, toBranchID, documentID xid.ID,
	organizationID string,
	newBlockIDs map[string]string,
) error {
	hooks, err := a.fetchDocumentHooksByBranchID(ctx, tx, fromBranchID, organizationID)
	if err != nil {
		return err
	}

	for _, hk := range hooks {
		blockID := hk.BlockID

		if newBlockIDs != nil && blockID.Valid {
			newID, ok := newBlockIDs[blockID.String]
			if !ok {
				continue
			}

			blockID = null.StringFrom(newID)
		}

		if err = a.insertDocumentHook(ctx, tx, hk.NewCopy(documentID, toBranchID, blockID)); err != nil {
			return err
		}
	}

	return nil
}

// insertDocumentHook inserts the hook's row.
func (a *agent) insertDocumentHook(ctx context.Context, tx *sqlx.Tx, hk hook.Hook) error {
	q, args := a.builder.Insert("document_hooks").
		SetMap(map[string]any{
			"id":                 hk.ID,
			"cross_branch_id":    hk.CrossBranchID,
			"type":               hk.Type,
			"fk_document_id":     hk.DocumentID,
			"fk_organization_id": hk.OrganizationID,
			"fk_branch_id":       hk.BranchID,
			"block_id":           hk.BlockID,
			"settings":           hk.Settings,
			"state":              hk.State,
			"status":             hk.Status,
			"triggered":          hk.Triggered,
			"created_at":         hk.CreatedAt,
			"updated_at":         hk.UpdatedAt,
			"soft_deleted_at":    hk.SoftDeletedAt,
		}).MustSql()

	_, err := tx.ExecContext(ctx, q, args...)

	return err
}

// FetchDocumentHook retrieves a document hook by its ID from the database.
func (a *agent) FetchDocumentHook(ctx context.Context, id xid.ID, organizationID string) (*hook.Hook, error) {
	q, args := a.selectDocumentHook(a.builder.Select()).
		Where(sq.Eq{
			"document_hooks.id":                 id,
			"document_hooks.fk_organization_id": organizationID,
		}).
		Limit(1).
		MustSql()

	hk := &hook.Hook{}
	if err := sqlx.GetContext(ctx, a.sql, hk, q, args...); err != nil {
		return nil, err
	}

	return hk, nil
}

// FetchPaginatedDocumentHooks retrieves a list of document hooks
// from the database with pagination support.
func (a *agent) FetchPaginatedDocumentHooks(ctx context.Context, offsetID xid.ID, limit int64) ([]hook.Hook, error) {
	b := a.selectDocumentHook(a.builder.Select()).
		OrderBy("document_hooks.id ASC").
		Limit(uint64(limit))

	if !offsetID.IsNil() {
		b = b.Where(sq.Gt{"document_hooks.id": offsetID})
	}

	q, args := b.MustSql()

	hooks := []hook.Hook{}
	if err := sqlx.SelectContext(ctx, a.sql, &hooks, q, args...); err != nil {
		return nil, err
	}

	return hooks, nil
}

// UpdateDocumentHook stores a hook after a save, a reset or a run, and
// records what the actor changed and what became of the hook. The summary is
// what a triggered hook found. History holds a hook's settings but not its
// state, so only new settings record the branch in it.
func (a *agent) UpdateDocumentHook(ctx context.Context, actor document.Actor, before, after hook.Hook, summary any) error {
	return sqlutil.WrapTx(ctx, a.sql, func(tx *sqlx.Tx) error {
		q, args := a.builder.Update("document_hooks").
			SetMap(map[string]any{
				"settings":        after.Settings,
				"state":           after.State,
				"status":          after.Status,
				"triggered":       after.Triggered,
				"updated_at":      after.UpdatedAt,
				"soft_deleted_at": after.SoftDeletedAt,
			}).
			Where(sq.Eq{
				"id":                 after.ID,
				"fk_organization_id": after.OrganizationID,
			}).MustSql()

		if _, err := tx.ExecContext(ctx, q, args...); err != nil {
			return err
		}

		if !after.BranchID.Valid {
			return nil
		}

		if !after.Settings.Equal(before.Settings) {
			if err := a.recordHookHistory(ctx, tx, actor, after); err != nil {
				return err
			}
		}

		return a.insertDocumentActivityEntries(ctx, tx, activity.NewHookUpdated(actor, before, after, summary)...)
	})
}

// DeleteDocumentHook deletes a hook a user removed, and records it in the
// log and its branch in history.
func (a *agent) DeleteDocumentHook(ctx context.Context, actor document.Actor, hk hook.Hook) error {
	return sqlutil.WrapTx(ctx, a.sql, func(tx *sqlx.Tx) error {
		if err := a.deleteDocumentHook(ctx, tx, hk.ID); err != nil {
			return err
		}

		if !hk.BranchID.Valid {
			return nil
		}

		if err := a.recordHookHistory(ctx, tx, actor, hk); err != nil {
			return err
		}

		return a.insertDocumentActivityEntries(ctx, tx, activity.NewHookDeleted(actor, hk))
	})
}

// recordHookHistory records the hook's branch in history, credited to the
// actor.
func (a *agent) recordHookHistory(ctx context.Context, tx *sqlx.Tx, actor document.Actor, hk hook.Hook) error {
	_, err := a.recordDocumentBranchHistoryEntry(ctx, tx, hk.BranchID.V, hk.OrganizationID.String, actor.UserID, false)

	return err
}

// ReclaimDocumentHook deletes a hook whose block, branch or document is
// gone. Nobody removed the hook itself, so nothing is recorded.
func (a *agent) ReclaimDocumentHook(ctx context.Context, id xid.ID) error {
	return a.deleteDocumentHook(ctx, a.sql, id)
}

// deleteDocumentHook deletes the hook's row.
func (a *agent) deleteDocumentHook(ctx context.Context, ex sqlx.ExecerContext, id xid.ID) error {
	q, args := a.builder.Delete("document_hooks").
		Where(sq.Eq{
			"id": id,
		}).MustSql()

	_, err := ex.ExecContext(ctx, q, args...)

	return err
}

// FetchDocumentHooksByBranchID retrieves all document hooks for a specific branch.
func (a *agent) FetchDocumentHooksByBranchID(ctx context.Context, branchID xid.ID, organizationID string) ([]hook.Hook, error) {
	return a.fetchDocumentHooksByBranchID(ctx, a.sql, branchID, organizationID)
}

// fetchDocumentHooksByBranchID retrieves the hooks of a branch through the
// given queryer.
func (a *agent) fetchDocumentHooksByBranchID(ctx context.Context, q sqlx.QueryerContext, branchID xid.ID, organizationID string) ([]hook.Hook, error) {
	sqlq, args := a.selectDocumentHook(a.builder.Select()).
		Where(sq.Eq{
			"document_hooks.fk_branch_id":       branchID,
			"document_hooks.fk_organization_id": organizationID,
		}).
		Where(sq.Eq{"soft_deleted_at": nil}).
		MustSql()

	hooks := []hook.Hook{}

	if err := sqlx.SelectContext(ctx, q, &hooks, sqlq, args...); err != nil {
		return nil, err
	}

	return hooks, nil
}

// detachDocumentHooksByBranchID cuts every hook of a branch loose from the
// branch and its document. The hook manager job tears down the external
// resources and deletes the rows, as it does for a deleted branch. A
// soft-delete mark is not used because the job lifts it whenever the
// hook's block is still in the branch, which is the case when the hooks
// are being replaced rather than their blocks removed.
func (a *agent) detachDocumentHooksByBranchID(ctx context.Context, tx *sqlx.Tx, branchID xid.ID, organizationID string) error {
	q, args := a.builder.Update("document_hooks").
		SetMap(map[string]any{
			"fk_branch_id":   nil,
			"fk_document_id": nil,
		}).
		Where(sq.Eq{
			"fk_branch_id":       branchID,
			"fk_organization_id": organizationID,
		}).
		MustSql()

	_, err := tx.ExecContext(ctx, q, args...)

	return err
}

// selectDocumentHook prepares a sql select statement for fetching document hooks.
func (a *agent) selectDocumentHook(b sq.SelectBuilder) sq.SelectBuilder {
	return b.Columns(
		`document_hooks.id AS "id"`,
		`document_hooks.cross_branch_id AS "cross_branch_id"`,
		`document_hooks.type AS "type"`,
		`document_hooks.fk_document_id AS "fk_document_id"`,
		`document_hooks.fk_organization_id AS "fk_organization_id"`,
		`document_hooks.fk_branch_id AS "fk_branch_id"`,
		`document_hooks.block_id AS "block_id"`,
		`document_hooks.settings AS "settings"`,
		`document_hooks.state AS "state"`,
		`document_hooks.triggered AS "triggered"`,
		`document_hooks.created_at AS "created_at"`,
		`document_hooks.updated_at AS "updated_at"`,
		`document_hooks.soft_deleted_at AS "soft_deleted_at"`,
		`document_hooks.status AS "status"`,
	).From("document_hooks")
}
