package db

import (
	"context"
	"database/sql"
	"testing"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/guregu/null/v5"
	"github.com/jmoiron/sqlx"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	"github.com/oxynote/oxynote/server/core/internal/document/hook"
	"github.com/oxynote/oxynote/server/core/internal/document/hook/processor"
	"github.com/oxynote/oxynote/server/core/pkg/sqlutil"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/oxynote/oxynote/server/core/pkg/timeutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func prepDocumentHooks(t *testing.T, db *DB, count int, fn func(int, *hook.Hook)) []hook.Hook {
	t.Helper()

	res := make([]hook.Hook, count)

	now := timeutil.Now().Truncate(time.Second)

	// hooks missing a document after fn ran share one lazily created
	// branch, so a single call produces hooks of the same document.
	var branch *document.Document

	for i := range count {
		hk := hook.Hook{
			ID:            xid.New(),
			CrossBranchID: xid.New(),
			Type:          hook.TypeURLWatcher,
			BlockID:       null.StringFrom("block-" + xid.New().String()),
			// JSONB round-trips in canonical form (space after the
			// colon), so the fixture uses that form for comparisons.
			Settings:  processor.Settings(`{"url": "http://watched.test"}`),
			State:     null.ValueFrom(processor.State(`{"watcherId":"w1"}`)),
			Status:    processor.StatusActive,
			CreatedAt: now,
		}

		if fn != nil {
			fn(i, &hk)
		}

		if !hk.DocumentID.Valid {
			if branch == nil {
				branch = prepDocumentBranches(t, db, 1, nil)[0]
			}

			hk.DocumentID = null.ValueFrom(branch.ID)
			hk.OrganizationID = null.StringFrom(branch.OrganizationID)
			hk.BranchID = null.ValueFrom(branch.BranchID)
		}

		res[i] = hk

		q, args := db.builder.Insert("document_hooks").
			SetMap(map[string]any{
				"id":                 hk.ID,
				"cross_branch_id":    hk.CrossBranchID,
				"type":               hk.Type,
				"fk_document_id":     hk.DocumentID.V,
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

		_, err := db.sql.Exec(q, args...)
		require.NoError(t, err)
	}

	return res
}

// prepBranchlessHook creates a hook whose branch is gone.
func prepBranchlessHook(t *testing.T, db *DB) hook.Hook {
	t.Helper()

	doc := prepDocuments(t, db, 1, nil)[0]

	return prepDocumentHooks(t, db, 1, func(_ int, hk *hook.Hook) {
		hk.DocumentID = null.ValueFrom(doc.ID)
		hk.OrganizationID = null.StringFrom(doc.OrganizationID)
	})[0]
}

// assertHookHistory checks that the branch has one ordinary history entry,
// credited to the actor's user and holding hooks with exactly the settings.
func assertHookHistory(t *testing.T, db *DB, branchID xid.ID, actor document.Actor, exp []processor.Settings) {
	t.Helper()

	assert.Equal(t, 1, countHistoryEntries(t, db, branchID))

	entry, err := db.fetchNewestDocumentBranchHistoryEntry(t.Context(), db.sql, branchID)
	require.NoError(t, err)
	require.NotNil(t, entry)
	assert.False(t, entry.Boundary)
	assert.Equal(t, actor.UserID, entry.LastUpdatedBy)
	require.Len(t, entry.Hooks, len(exp))

	for i, st := range exp {
		assert.JSONEq(t, string(st), string(entry.Hooks[i].Settings))
	}
}

func Test_agent_InsertDocumentHook(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		Actor            document.Actor
		Triggered        bool
		Summary          any
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(*testing.T, *DB) tcase {
			return tcase{
				CancelledContext: true,
				Actor:            document.SystemActor(),
				Err:              assert.AnError,
			}
		},
		"Entry that cannot be stored": func(*testing.T, *DB) tcase {
			return tcase{
				Actor: document.UserActor("unknown"),
				Err:   assert.AnError,
			}
		},
		"Hook that triggers right away": func(t *testing.T, db *DB) tcase {
			return tcase{
				Actor:     document.UserActor(prepUsers(t, db, 1)[0]),
				Triggered: true,
				Summary:   map[string]any{"found": "change"},
			}
		},
		"Successful insert": func(t *testing.T, db *DB) tcase {
			return tcase{
				Actor: document.UserActor(prepUsers(t, db, 1)[0]),
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if c.CancelledContext {
				cancel()
			}

			// the new hook is on the branch of an existing one.
			hk := prepDocumentHooks(t, db, 1, nil)[0]
			hk.ID, hk.CrossBranchID = xid.New(), xid.New()
			hk.BlockID = null.String{}
			hk.Triggered = c.Triggered

			err := db.InsertDocumentHook(ctx, c.Actor, hk, c.Summary)
			testutil.RequireEqualError(t, c.Err, err)

			res, ferr := db.FetchDocumentHook(t.Context(), hk.ID, hk.OrganizationID.String)

			if err != nil {
				testutil.AssertEqualError(t, sql.ErrNoRows, ferr)
				assertRecorded(t, db, hk.OrganizationID.String, hk.DocumentID.V)
				assert.Zero(t, countHistoryEntries(t, db, hk.BranchID.V))

				return
			}

			require.NoError(t, ferr)
			testutil.AssertFilterEqual(t, &hk, res)

			entries := activity.NewHookCreated(c.Actor, hk, c.Summary)
			if c.Triggered {
				require.Len(t, entries, 2)
			}

			assertRecorded(t, db, hk.OrganizationID.String, hk.DocumentID.V, entries...)
			assertHookHistory(t, db, hk.BranchID.V, c.Actor, []processor.Settings{hk.Settings})
		})
	}
}

func Test_agent_CopyDocumentHooks(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		NewBlockIDs      map[string]string
		// MissingBranch copies into a branch that does not exist.
		MissingBranch bool
		// Blocks are the block ids of the copies, in order.
		Blocks []null.String
		Err    error
	}

	cc := map[string]tcase{
		"Cancelled context": {
			CancelledContext: true,
			Err:              assert.AnError,
		},
		"Non-existent target branch": {
			MissingBranch: true,
			Err:           assert.AnError,
		},
		"Fork keeps block ids": {
			Blocks: []null.String{null.StringFrom("old-uid"), {}, null.StringFrom("gone-uid")},
		},
		// a duplicated branch carries fresh block uids, so a hook anchored
		// to a block follows the map, a document-level hook is copied as it
		// is, and a hook whose block the map does not name is dropped.
		"Duplicate re-anchors through the uid map": {
			NewBlockIDs: map[string]string{"old-uid": "new-uid"},
			Blocks:      []null.String{null.StringFrom("new-uid"), {}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			blocks := []null.String{null.StringFrom("old-uid"), {}, null.StringFrom("gone-uid")}

			hooks := prepDocumentHooks(t, db, len(blocks), func(i int, hk *hook.Hook) {
				hk.BlockID = blocks[i]
				hk.CreatedAt = hk.CreatedAt.Add(time.Duration(i) * time.Second)
			})

			target := prepDocuments(t, db, 1, func(_ int, doc *document.Document) {
				doc.OrganizationID = hooks[0].OrganizationID.String
			})[0]

			toBranchID := target.BranchID
			if c.MissingBranch {
				toBranchID = xid.New()
			}

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if c.CancelledContext {
				cancel()
			}

			err := db.CopyDocumentHooks(ctx, hooks[0].BranchID.V, toBranchID, target.ID, target.OrganizationID, c.NewBlockIDs)
			testutil.RequireEqualError(t, c.Err, err)

			res, err := db.FetchDocumentHooksByBranchID(t.Context(), target.BranchID, target.OrganizationID)
			require.NoError(t, err)

			copied := make([]null.String, 0, len(res))

			for _, hk := range res {
				copied = append(copied, hk.BlockID)

				assert.Equal(t, null.ValueFrom(target.ID), hk.DocumentID)
				assert.False(t, hk.State.Valid)
			}

			assert.ElementsMatch(t, c.Blocks, copied)

			// a copy is no change someone made to the hooks.
			assertRecorded(t, db, target.OrganizationID, target.ID)
		})
	}
}

func Test_agent_copyDocumentHooks(t *testing.T) {
	t.Parallel()

	db := prepTempDB(t)
	hk := prepDocumentHooks(t, db, 1, nil)[0]
	orgID := hk.OrganizationID.String
	target := prepDocuments(t, db, 1, func(_ int, doc *document.Document) {
		doc.OrganizationID = orgID
	})[0]

	tx, err := db.sql.BeginTxx(t.Context(), nil)
	require.NoError(t, err)

	defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

	// success - the copy exists only in the transaction
	require.NoError(t, db.copyDocumentHooks(t.Context(), tx, hk.BranchID.V, target.BranchID, target.ID, orgID, nil))

	res, err := db.fetchDocumentHooksByBranchID(t.Context(), tx, target.BranchID, orgID)
	require.NoError(t, err)
	require.Len(t, res, 1)
	assert.Equal(t, hk.BlockID, res[0].BlockID)

	res, err = db.FetchDocumentHooksByBranchID(t.Context(), target.BranchID, orgID)
	require.NoError(t, err)
	assert.Empty(t, res)

	// error
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	require.Error(t, db.copyDocumentHooks(ctx, tx, hk.BranchID.V, target.BranchID, target.ID, orgID, nil))
}

func Test_agent_insertDocumentHook(t *testing.T) {
	type tcase struct {
		Hook hook.Hook
		Err  error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Duplicate hook ID": func(t *testing.T, db *DB) tcase {
			hk := prepDocumentHooks(t, db, 1, nil)[0]

			return tcase{
				Hook: hk,
				Err:  assert.AnError,
			}
		},
		"Successful insert": func(t *testing.T, db *DB) tcase {
			branch := prepDocumentBranches(t, db, 1, nil)[0]

			return tcase{
				Hook: hook.Hook{
					ID:             xid.New(),
					CrossBranchID:  xid.New(),
					Type:           hook.TypeScheduledReminder,
					DocumentID:     null.ValueFrom(branch.ID),
					OrganizationID: null.StringFrom(branch.OrganizationID),
					BranchID:       null.ValueFrom(branch.BranchID),
					Settings:       processor.Settings(`{"schedule": "0 0 * * * *"}`),
					Status:         processor.StatusActive,
					Triggered:      true,
					CreatedAt:      timeutil.Now().Truncate(time.Second),
					UpdatedAt:      null.TimeFrom(timeutil.Now().Truncate(time.Second)),
				},
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			err := sqlutil.WrapTx(t.Context(), db.sql, func(tx *sqlx.Tx) error {
				return db.insertDocumentHook(t.Context(), tx, c.Hook)
			})
			testutil.RequireEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			res, err := db.FetchDocumentHook(t.Context(), c.Hook.ID, c.Hook.OrganizationID.String)
			require.NoError(t, err)
			testutil.AssertFilterEqual(t, &c.Hook, res)
		})
	}
}

func Test_agent_FetchDocumentHook(t *testing.T) {
	type tcase struct {
		ID             xid.ID
		OrganizationID string
		Result         *hook.Hook
		Err            error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Hook not found": func(*testing.T, *DB) tcase {
			return tcase{
				ID:             xid.New(),
				OrganizationID: "non-existent-org-id",
				Err:            sql.ErrNoRows,
			}
		},
		"Successful fetch": func(t *testing.T, db *DB) tcase {
			hk := prepDocumentHooks(t, db, 1, nil)[0]

			return tcase{
				ID:             hk.ID,
				OrganizationID: hk.OrganizationID.String,
				Result:         &hk,
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			res, err := db.FetchDocumentHook(t.Context(), c.ID, c.OrganizationID)
			testutil.AssertEqualError(t, c.Err, err)
			testutil.AssertFilterEqual(t, c.Result, res)
		})
	}
}

func Test_agent_FetchPaginatedDocumentHooks(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		OffsetID         xid.ID
		Limit            int64
		Result           []hook.Hook
		Err              error
		// Check inspects the result in place of Result.
		Check func(t *testing.T, res []hook.Hook)
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(*testing.T, *DB) tcase {
			return tcase{
				CancelledContext: true,
				OffsetID:         xid.NilID(),
				Limit:            10,
				Err:              assert.AnError,
			}
		},
		"No hooks": func(*testing.T, *DB) tcase {
			return tcase{
				OffsetID: xid.NilID(),
				Limit:    10,
				Result:   []hook.Hook{},
			}
		},
		"First page": func(t *testing.T, db *DB) tcase {
			hooks := prepDocumentHooks(t, db, 3, nil)

			return tcase{
				OffsetID: xid.NilID(),
				Limit:    2,
				Result:   hooks[:2],
			}
		},
		"Second page": func(t *testing.T, db *DB) tcase {
			hooks := prepDocumentHooks(t, db, 3, nil)

			return tcase{
				OffsetID: hooks[1].ID,
				Limit:    2,
				Result:   hooks[2:],
			}
		},
		// the organization is deleted by the auth service, outside of core,
		// and the rows it leaves behind are the only trace of the external
		// watchers: the sweep has to keep finding them.
		"Hooks outlive their organization": func(t *testing.T, db *DB) tcase {
			hooks := prepDocumentHooks(t, db, 3, nil)

			q, args := db.builder.Delete("organizations").
				Where(sq.Eq{"id": hooks[0].OrganizationID}).
				MustSql()

			_, err := db.sql.Exec(q, args...)
			require.NoError(t, err)

			return tcase{
				OffsetID: xid.NilID(),
				Limit:    10,
				Check: func(t *testing.T, res []hook.Hook) {
					require.Len(t, res, len(hooks))

					for _, hk := range res {
						assert.False(t, hk.OrganizationID.Valid)
						assert.True(t, hk.State.Valid, "the watcher stays addressable without its organization")
					}
				},
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if c.CancelledContext {
				cancel()
			}

			res, err := db.FetchPaginatedDocumentHooks(ctx, c.OffsetID, c.Limit)
			testutil.AssertEqualError(t, c.Err, err)

			if c.Check != nil {
				c.Check(t, res)

				return
			}

			testutil.AssertFilterEqual(t, c.Result, res)
		})
	}
}

func Test_agent_UpdateDocumentHook(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		Actor            document.Actor
		Before           hook.Hook
		After            hook.Hook
		Summary          any
		// Types are the types of the entries written, in order.
		Types []activity.Type
		// History is the settings the branch's history entry holds, or nil
		// when the update records none.
		History []processor.Settings
		Err     error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			hk := prepDocumentHooks(t, db, 1, nil)[0]

			return tcase{
				CancelledContext: true,
				Actor:            document.SystemActor(),
				Before:           hk,
				After:            hk,
				Err:              assert.AnError,
			}
		},
		"Entry that cannot be stored": func(t *testing.T, db *DB) tcase {
			hk := prepDocumentHooks(t, db, 1, nil)[0]

			after := hk
			after.Settings = processor.Settings(`{"url": "http://updated.test"}`)

			return tcase{
				Actor:  document.UserActor("unknown"),
				Before: hk,
				After:  after,
				Err:    assert.AnError,
			}
		},
		"Settings saved by a user that trigger the hook": func(t *testing.T, db *DB) tcase {
			hk := prepDocumentHooks(t, db, 1, func(_ int, hk *hook.Hook) {
				hk.BlockID = null.String{}
			})[0]

			after := hk
			after.Settings = processor.Settings(`{"url": "http://updated.test"}`)
			after.State = null.ValueFrom(processor.State(`{"watcherId":"w2"}`))
			after.Triggered = true
			after.UpdatedAt = null.TimeFrom(timeutil.Now().Truncate(time.Second))

			return tcase{
				Actor:   document.UserActor(prepUsers(t, db, 1)[0]),
				Before:  hk,
				After:   after,
				Summary: map[string]any{"found": "change"},
				Types:   []activity.Type{activity.TypeHookUpdated, activity.TypeHookTriggered},
				History: []processor.Settings{after.Settings},
			}
		},
		"Reset by a user": func(t *testing.T, db *DB) tcase {
			hk := prepDocumentHooks(t, db, 1, func(_ int, hk *hook.Hook) {
				hk.Triggered = true
			})[0]

			after := hk
			after.Triggered = false
			after.UpdatedAt = null.TimeFrom(timeutil.Now().Truncate(time.Second))

			return tcase{
				Actor:  document.UserActor(prepUsers(t, db, 1)[0]),
				Before: hk,
				After:  after,
				Types:  []activity.Type{activity.TypeHookReset},
			}
		},
		"Run that finds a change": func(t *testing.T, db *DB) tcase {
			hk := prepDocumentHooks(t, db, 1, nil)[0]

			after := hk
			after.Triggered = true

			return tcase{
				Actor:   document.SystemActor(),
				Before:  hk,
				After:   after,
				Summary: map[string]any{"found": "change"},
				Types:   []activity.Type{activity.TypeHookTriggered},
			}
		},
		"Run that cannot check the target": func(t *testing.T, db *DB) tcase {
			hk := prepDocumentHooks(t, db, 1, nil)[0]

			after := hk
			after.Status = processor.StatusUnreachableURL

			return tcase{
				Actor:  document.SystemActor(),
				Before: hk,
				After:  after,
				Types:  []activity.Type{activity.TypeHookNeedsAttention},
			}
		},
		"Run without a transition": func(t *testing.T, db *DB) tcase {
			hk := prepDocumentHooks(t, db, 1, nil)[0]

			after := hk
			after.State = null.ValueFrom(processor.State(`{"watcherId":"w2"}`))
			after.SoftDeletedAt = null.TimeFrom(timeutil.Now().Truncate(time.Second))

			return tcase{
				Actor:  document.SystemActor(),
				Before: hk,
				After:  after,
			}
		},
		"Hook without a branch": func(t *testing.T, db *DB) tcase {
			hk := prepBranchlessHook(t, db)

			after := hk
			after.Triggered = true

			return tcase{
				Actor:  document.SystemActor(),
				Before: hk,
				After:  after,
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if c.CancelledContext {
				cancel()
			}

			err := db.UpdateDocumentHook(ctx, c.Actor, c.Before, c.After, c.Summary)
			testutil.RequireEqualError(t, c.Err, err)

			exp := c.After
			if err != nil {
				exp = c.Before
			}

			res, err := db.FetchDocumentHook(t.Context(), exp.ID, exp.OrganizationID.String)
			require.NoError(t, err)
			testutil.AssertFilterEqual(t, &exp, res)

			var entries []activity.Entry
			if len(c.Types) > 0 {
				entries = activity.NewHookUpdated(c.Actor, c.Before, c.After, c.Summary)
			}

			require.Len(t, entries, len(c.Types))

			for i, tp := range c.Types {
				assert.Equal(t, tp, entries[i].Type)
			}

			assertRecorded(t, db, exp.OrganizationID.String, exp.DocumentID.V, entries...)

			if c.History == nil {
				assert.Zero(t, countHistoryEntries(t, db, exp.BranchID.V))

				return
			}

			assertHookHistory(t, db, exp.BranchID.V, c.Actor, c.History)
		})
	}
}

func Test_agent_DeleteDocumentHook(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		Actor            document.Actor
		Hook             hook.Hook
		Entries          []activity.Entry
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			return tcase{
				CancelledContext: true,
				Actor:            document.SystemActor(),
				Hook:             prepDocumentHooks(t, db, 1, nil)[0],
				Err:              assert.AnError,
			}
		},
		"Entry that cannot be stored": func(t *testing.T, db *DB) tcase {
			return tcase{
				Actor: document.UserActor("unknown"),
				Hook:  prepDocumentHooks(t, db, 1, nil)[0],
				Err:   assert.AnError,
			}
		},
		"Hook without a branch": func(t *testing.T, db *DB) tcase {
			return tcase{
				Actor: document.SystemActor(),
				Hook:  prepBranchlessHook(t, db),
			}
		},
		"Successful delete": func(t *testing.T, db *DB) tcase {
			actor := document.UserActor(prepUsers(t, db, 1)[0])
			hk := prepDocumentHooks(t, db, 1, nil)[0]

			return tcase{
				Actor:   actor,
				Hook:    hk,
				Entries: []activity.Entry{activity.NewHookDeleted(actor, hk)},
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if c.CancelledContext {
				cancel()
			}

			err := db.DeleteDocumentHook(ctx, c.Actor, c.Hook)
			testutil.RequireEqualError(t, c.Err, err)
			assertRecorded(t, db, c.Hook.OrganizationID.String, c.Hook.DocumentID.V, c.Entries...)

			res, ferr := db.FetchDocumentHook(t.Context(), c.Hook.ID, c.Hook.OrganizationID.String)

			if err != nil {
				require.NoError(t, ferr)
				testutil.AssertFilterEqual(t, &c.Hook, res)
				assert.Zero(t, countHistoryEntries(t, db, c.Hook.BranchID.V))

				return
			}

			testutil.AssertEqualError(t, sql.ErrNoRows, ferr)
			assert.Nil(t, res)

			if c.Hook.BranchID.Valid {
				assertHookHistory(t, db, c.Hook.BranchID.V, c.Actor, nil)
			}
		})
	}
}

func Test_agent_recordHookHistory(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		Err              error
	}

	cc := map[string]tcase{
		"Cancelled context": {
			CancelledContext: true,
			Err:              assert.AnError,
		},
		"Successful record": {},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			branch := prepDocumentBranches(t, db, 1, nil)[0]
			// history leaves out a hook on a block the branch lacks.
			hk := prepDocumentHooks(t, db, 1, func(_ int, hk *hook.Hook) {
				hk.DocumentID = null.ValueFrom(branch.ID)
				hk.OrganizationID = null.StringFrom(branch.OrganizationID)
				hk.BranchID = null.ValueFrom(branch.BranchID)
				hk.BlockID = null.String{}
			})[0]
			actor := document.UserActor(prepUsers(t, db, 1)[0])

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if c.CancelledContext {
				cancel()
			}

			err := sqlutil.WrapTx(t.Context(), db.sql, func(tx *sqlx.Tx) error {
				return db.recordHookHistory(ctx, tx, actor, hk)
			})
			testutil.RequireEqualError(t, c.Err, err)

			if err != nil {
				assert.Zero(t, countHistoryEntries(t, db, hk.BranchID.V))

				return
			}

			assertHookHistory(t, db, hk.BranchID.V, actor, []processor.Settings{hk.Settings})
		})
	}
}

func Test_agent_ReclaimDocumentHook(t *testing.T) {
	t.Parallel()

	db := prepTempDB(t)
	hk := prepDocumentHooks(t, db, 1, nil)[0]

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	// error
	require.Error(t, db.ReclaimDocumentHook(ctx, hk.ID))

	// success, without an entry
	require.NoError(t, db.ReclaimDocumentHook(t.Context(), hk.ID))

	_, err := db.FetchDocumentHook(t.Context(), hk.ID, hk.OrganizationID.String)
	testutil.AssertEqualError(t, sql.ErrNoRows, err)
	assertRecorded(t, db, hk.OrganizationID.String, hk.DocumentID.V)
}

func Test_agent_deleteDocumentHook(t *testing.T) {
	t.Parallel()

	db := prepTempDB(t)
	hooks := prepDocumentHooks(t, db, 2, nil)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	// error
	require.Error(t, db.deleteDocumentHook(ctx, db.sql, hooks[0].ID))

	// success, only the given hook
	require.NoError(t, db.deleteDocumentHook(t.Context(), db.sql, hooks[0].ID))

	res, err := db.FetchDocumentHooksByBranchID(t.Context(), hooks[0].BranchID.V, hooks[0].OrganizationID.String)
	require.NoError(t, err)
	require.Len(t, res, 1)
	assert.Equal(t, hooks[1].ID, res[0].ID)
}

func Test_agent_FetchDocumentHooksByBranchID(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		BranchID         xid.ID
		OrganizationID   string
		Result           []hook.Hook
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(*testing.T, *DB) tcase {
			return tcase{
				CancelledContext: true,
				BranchID:         xid.New(),
				OrganizationID:   "org-id",
				Err:              assert.AnError,
			}
		},
		"No hooks": func(*testing.T, *DB) tcase {
			return tcase{
				BranchID:       xid.New(),
				OrganizationID: "non-existent-org-id",
				Result:         []hook.Hook{},
			}
		},
		"Soft deleted hooks are excluded": func(t *testing.T, db *DB) tcase {
			hooks := prepDocumentHooks(t, db, 2, func(i int, hk *hook.Hook) {
				if i == 1 {
					hk.SoftDeletedAt = null.TimeFrom(timeutil.Now().Truncate(time.Second))
				}
			})

			return tcase{
				BranchID:       hooks[0].BranchID.V,
				OrganizationID: hooks[0].OrganizationID.String,
				Result:         hooks[:1],
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if c.CancelledContext {
				cancel()
			}

			res, err := db.FetchDocumentHooksByBranchID(ctx, c.BranchID, c.OrganizationID)
			testutil.AssertEqualError(t, c.Err, err)
			testutil.AssertFilterEqual(t, c.Result, res)
		})
	}
}

func Test_agent_fetchDocumentHooksByBranchID(t *testing.T) {
	t.Parallel()

	db := prepTempDB(t)
	hk := prepDocumentHooks(t, db, 1, nil)[0]

	tx, err := db.sql.BeginTxx(t.Context(), nil)
	require.NoError(t, err)

	defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

	_, err = tx.Exec("DELETE FROM document_hooks WHERE id = $1", hk.ID)
	require.NoError(t, err)

	// success - reads through the given queryer
	res, err := db.fetchDocumentHooksByBranchID(t.Context(), tx, hk.BranchID.V, hk.OrganizationID.String)
	require.NoError(t, err)
	assert.Empty(t, res)

	res, err = db.fetchDocumentHooksByBranchID(t.Context(), db.sql, hk.BranchID.V, hk.OrganizationID.String)
	require.NoError(t, err)
	testutil.AssertFilterEqual(t, []hook.Hook{hk}, res)

	// error
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err = db.fetchDocumentHooksByBranchID(ctx, tx, hk.BranchID.V, hk.OrganizationID.String)
	require.Error(t, err)
}

func Test_agent_detachDocumentHooksByBranchID(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		BranchID         xid.ID
		OrganizationID   string
		Err              error
		// Check inspects the rows the detach left behind.
		Check func(t *testing.T, db *DB)
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(*testing.T, *DB) tcase {
			return tcase{
				CancelledContext: true,
				BranchID:         xid.New(),
				OrganizationID:   "org-id",
				Err:              assert.AnError,
			}
		},
		// the branch's hooks lose their branch and document, a hook of
		// another branch keeps both.
		"Successful detach": func(t *testing.T, db *DB) tcase {
			hooks := prepDocumentHooks(t, db, 2, nil)
			other := prepDocumentHooks(t, db, 1, nil)[0]

			return tcase{
				BranchID:       hooks[0].BranchID.V,
				OrganizationID: hooks[0].OrganizationID.String,
				Check: func(t *testing.T, db *DB) {
					type refs struct {
						BranchID   null.Value[xid.ID] `db:"fk_branch_id"`
						DocumentID null.Value[xid.ID] `db:"fk_document_id"`
					}

					var rows []refs

					q, args := db.builder.Select("fk_branch_id", "fk_document_id").
						From("document_hooks").
						Where(sq.Eq{
							"id": []xid.ID{hooks[0].ID, hooks[1].ID},
						}).
						MustSql()

					err := db.sql.Select(&rows, q, args...)
					require.NoError(t, err)
					require.Len(t, rows, 2)

					for _, r := range rows {
						assert.False(t, r.BranchID.Valid)
						assert.False(t, r.DocumentID.Valid)
					}

					var kept refs

					q, args = db.builder.Select("fk_branch_id", "fk_document_id").
						From("document_hooks").
						Where(sq.Eq{"id": other.ID}).
						MustSql()

					err = db.sql.Get(&kept, q, args...)
					require.NoError(t, err)
					assert.Equal(t, other.BranchID, kept.BranchID)
					assert.Equal(t, other.DocumentID, kept.DocumentID)
				},
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if c.CancelledContext {
				cancel()
			}

			err := sqlutil.WrapTx(t.Context(), db.sql, func(tx *sqlx.Tx) error {
				return db.detachDocumentHooksByBranchID(ctx, tx, c.BranchID, c.OrganizationID)
			})
			testutil.RequireEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			if c.Check != nil {
				c.Check(t, db)
			}
		})
	}
}
