package manager

import (
	"context"
	"database/sql"
	"net/http"
	"testing"
	"time"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/apps/webchange"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/hook"
	"github.com/oxynote/oxynote/server/core/internal/document/hook/processor"
	"github.com/oxynote/oxynote/server/core/internal/notification"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stubStoredHook makes the DB mock answer a hook fetch with a copy of the
// hook, or fail with fetchErr.
func stubStoredHook(db *DBMock, hk hook.Hook, fetchErr error) *DBMock {
	db.FetchDocumentHookFunc = func(context.Context, xid.ID, string) (*hook.Hook, error) {
		if fetchErr != nil {
			return nil, fetchErr
		}

		return &hk, nil
	}

	return db
}

// _agentActor is an MCP client acting for u1.
var _agentActor = document.MCPActor("u1", "client-1")

func Test_Manager_CreateHook(t *testing.T) {
	t.Parallel()

	branchID := xid.New()

	cc := map[string]struct {
		Type     hook.Type
		BlockID  null.String
		Settings processor.Settings
		CD       bool
		// Unreachable points the changedetection client at a closed port.
		Unreachable bool
		Protected   bool
		FlushErr    error
		FetchErr    error
		InsertErr   error
		Flushes     int
		Fetches     int
		Inserts     int
		Watchers    []string
		// Triggered is whether the new hook has triggered already.
		Triggered    bool
		MaintFetches int
		Published    []notification.Code
		Err          error
	}{
		"Error returned by flusher.Flush": {
			Type:     hook.TypeScheduledReminder,
			Settings: processor.Settings(`{}`),
			FlushErr: assert.AnError,
			Flushes:  1,
			Err:      assert.AnError,
		},
		"Error returned by db.FetchDocumentBranch": {
			Type:     hook.TypeScheduledReminder,
			Settings: processor.Settings(`{}`),
			FetchErr: sql.ErrNoRows,
			Flushes:  1,
			Fetches:  1,
			Err:      sql.ErrNoRows,
		},
		"Protected branch is refused": {
			Type:      hook.TypeScheduledReminder,
			Settings:  processor.Settings(`{}`),
			Protected: true,
			Flushes:   1,
			Fetches:   1,
			Err:       document.ErrBranchProtected,
		},
		"Block the branch does not hold is refused": {
			Type:     hook.TypeScheduledReminder,
			BlockID:  null.StringFrom("nope"),
			Settings: processor.Settings(`{}`),
			Flushes:  1,
			Fetches:  1,
			Err:      hook.ErrBlockNotFound,
		},
		"Unknown type is refused": {
			Type:     "bogus",
			Settings: processor.Settings(`{}`),
			Flushes:  1,
			Fetches:  1,
			Err:      hook.ErrInvalidType,
		},
		"Hook that cannot check its target is refused": {
			Type:     hook.TypeURLWatcher,
			Settings: processor.Settings(`{"url":"https://example.com"}`),
			Flushes:  1,
			Fetches:  1,
			Err:      errutil.New(http.StatusUnprocessableEntity, "document_hook.unconfigured", "the integration the hook needs is not configured"),
		},
		"Service the hook checks is unreachable": {
			Type:        hook.TypeURLWatcher,
			Settings:    processor.Settings(`{"url":"https://example.com"}`),
			Unreachable: true,
			Flushes:     1,
			Fetches:     1,
			Err:         hook.ErrUpstreamUnavailable,
		},
		// the hook was not stored, so the watcher it created is torn down.
		"Error returned by db.InsertDocumentHook": {
			Type:      hook.TypeURLWatcher,
			Settings:  processor.Settings(`{"url":"https://example.com"}`),
			CD:        true,
			InsertErr: assert.AnError,
			Flushes:   1,
			Fetches:   1,
			Inserts:   1,
			Watchers:  []string{"w-new"},
			Err:       assert.AnError,
		},
		"Successful creation": {
			Type:     hook.TypeURLWatcher,
			BlockID:  null.StringFrom("b1"),
			Settings: processor.Settings(`{"url":"https://example.com"}`),
			CD:       true,
			Flushes:  1,
			Fetches:  1,
			Inserts:  1,
		},
		"Reminder with a past date triggers right away": {
			Type:         hook.TypeScheduledReminder,
			Settings:     processor.Settings(`{"schedule":"2020-01-01T00:00:00Z"}`),
			Flushes:      1,
			Fetches:      1,
			Inserts:      1,
			Triggered:    true,
			MaintFetches: 1,
			Published:    []notification.Code{notification.NotificationDocumentHookTriggered},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var (
				cd *fakeChangeDetection
				wc *webchange.Client
			)

			if c.CD {
				cd, wc = newFakeChangeDetection(t)
			}

			if c.Unreachable {
				wc = webchange.NewClient("http://127.0.0.1:1", "key")
			}

			documentID := xid.New()

			doc := stubDocument()
			doc.ID = documentID
			doc.Protected = c.Protected

			dbm := &DBMock{
				InsertDocumentHookFunc: func(context.Context, document.Actor, hook.Hook, any) error {
					return c.InsertErr
				},
				FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*document.Document, error) {
					return doc, c.FetchErr
				},
				FetchDocumentMaintainersFunc: func(context.Context, xid.ID, string) ([]string, error) {
					return []string{"user-1"}, nil
				},
			}
			pub := &fakePublisher{}
			man := newTestManager(t, dbm, pub, wc)

			if c.FlushErr != nil {
				man.flusher = &FlusherMock{
					FlushFunc: func(context.Context, xid.ID, xid.ID) error {
						return c.FlushErr
					},
				}
			}

			var changes []hook.Hook

			man.BindHookChange(func(h hook.Hook) { changes = append(changes, h) })

			hk, err := man.CreateHook(t.Context(), hook.CreateInput{
				Type:     c.Type,
				BranchID: branchID,
				BlockID:  c.BlockID,
				Settings: c.Settings,
			}, documentID, "org-1", _agentActor)
			testutil.AssertEqualError(t, c.Err, err)

			assert.Len(t, man.flusher.(*FlusherMock).FlushCalls(), c.Flushes)
			assert.Len(t, dbm.FetchDocumentBranchCalls(), c.Fetches)
			require.Len(t, dbm.InsertDocumentHookCalls(), c.Inserts)
			assert.Len(t, dbm.FetchDocumentMaintainersCalls(), c.MaintFetches)
			assert.Equal(t, c.Published, pub.codes)

			if cd != nil {
				assert.Equal(t, c.Watchers, cd.deletedWatchers())
			}

			if err != nil {
				assert.Nil(t, hk)
				assert.Empty(t, changes)

				return
			}

			assert.Equal(t, []hook.Hook{*hk}, changes)
			assert.Equal(t, *hk, dbm.InsertDocumentHookCalls()[0].Hk)
			assert.Equal(t, _agentActor, dbm.InsertDocumentHookCalls()[0].Actor)
			assert.Nil(t, dbm.InsertDocumentHookCalls()[0].Summary)
			assert.Equal(t, c.Triggered, hk.Triggered)
			assert.Equal(t, null.ValueFrom(documentID), hk.DocumentID)
			assert.Equal(t, null.ValueFrom(branchID), hk.BranchID)
			assert.Equal(t, c.BlockID, hk.BlockID)
			assert.Equal(t, null.StringFrom("org-1"), hk.OrganizationID)
			assert.Equal(t, processor.StatusActive, hk.Status)
			assert.True(t, hk.State.Valid)

			ff := dbm.FetchDocumentBranchCalls()
			require.Len(t, ff, 1)
			assert.Equal(t, documentID, ff[0].DocID)
			assert.Equal(t, branchID, ff[0].BranchID)
			assert.Equal(t, "org-1", ff[0].OrganizationID)

			flushes := man.flusher.(*FlusherMock).FlushCalls()
			require.Len(t, flushes, 1)
			assert.Equal(t, documentID, flushes[0].DocumentID)
			assert.Equal(t, branchID, flushes[0].BranchID)
		})
	}
}

func Test_Manager_UpdateHook(t *testing.T) {
	t.Parallel()

	branchID := xid.New()
	settings := processor.Settings(`{"url":"https://example.com"}`)

	cc := map[string]struct {
		// Held has another write hold the hook's lock until the update
		// gives up.
		Held          bool
		Branchless    bool
		OtherDocument bool
		Unreachable   bool
		// Reminder makes the stored hook a reminder that is still ahead.
		Reminder  bool
		Settings  processor.Settings
		FetchErr  error
		FlushErr  error
		UpdateErr error
		Fetches   int
		Flushes   int
		Updates   int
		Watchers  []string
		// Triggered is whether the saved hook has triggered already.
		Triggered    bool
		MaintFetches int
		Published    []notification.Code
		Err          error
	}{
		"Hook another write holds": {
			Held:     true,
			Settings: settings,
			Err:      context.DeadlineExceeded,
		},
		"Error returned by db.FetchDocumentHook": {
			Settings: settings,
			FetchErr: sql.ErrNoRows,
			Fetches:  1,
			Err:      sql.ErrNoRows,
		},
		"Hook of another document": {
			Settings:      settings,
			OtherDocument: true,
			Fetches:       1,
			Err:           hook.ErrHookMismatch,
		},
		"Error returned by flusher.Flush": {
			Settings: settings,
			FlushErr: assert.AnError,
			Fetches:  1,
			Flushes:  1,
			Err:      assert.AnError,
		},
		"Settings the processor refuses": {
			Settings: processor.Settings(`{"url":"ftp://example.com"}`),
			Fetches:  1,
			Flushes:  1,
			Err:      processor.ErrInvalidURL,
		},
		"Service the hook checks is unreachable": {
			Settings:    settings,
			Unreachable: true,
			Fetches:     1,
			Flushes:     1,
			Err:         hook.ErrUpstreamUnavailable,
		},
		"Error returned by db.UpdateDocumentHook tears down the setup": {
			Settings:  settings,
			UpdateErr: assert.AnError,
			Fetches:   1,
			Flushes:   1,
			Updates:   1,
			Watchers:  []string{"w-new"},
			Err:       assert.AnError,
		},
		"Hook without a branch is not flushed": {
			Settings:   settings,
			Branchless: true,
			Fetches:    1,
			Updates:    1,
		},
		"Successful update": {
			Settings: settings,
			Fetches:  1,
			Flushes:  1,
			Updates:  1,
		},
		"Reminder moved to a past date triggers right away": {
			Settings:     processor.Settings(`{"schedule":"2020-01-01T00:00:00Z"}`),
			Reminder:     true,
			Fetches:      1,
			Flushes:      1,
			Updates:      1,
			Triggered:    true,
			MaintFetches: 1,
			Published:    []notification.Code{notification.NotificationDocumentHookTriggered},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			// the stored hook is a url watcher copy that the update sets up,
			// so a failure after it has a watcher to tear down.
			stored := urlWatcherHook(branchID)
			stored.State = null.Value[processor.State]{}
			stored.Settings = processor.Settings(`{"url":"https://old.example.com"}`)

			if c.Reminder {
				stored = stubHook(t, branchID, time.Now().Add(time.Hour))
			}

			if c.Branchless {
				stored.BranchID = null.Value[xid.ID]{}
			}

			cd, wc := newFakeChangeDetection(t)
			if c.Unreachable {
				wc = webchange.NewClient("http://127.0.0.1:1", "key")
			}

			dbm := stubStoredHook(&DBMock{
				UpdateDocumentHookFunc: func(context.Context, document.Actor, hook.Hook, hook.Hook, any) error {
					return c.UpdateErr
				},
				FetchDocumentMaintainersFunc: func(context.Context, xid.ID, string) ([]string, error) {
					return []string{"user-1"}, nil
				},
			}, stored, c.FetchErr)
			pub := &fakePublisher{}
			man := newTestManager(t, dbm, pub, wc)

			if c.FlushErr != nil {
				man.flusher = &FlusherMock{
					FlushFunc: func(context.Context, xid.ID, xid.ID) error {
						return c.FlushErr
					},
				}
			}

			var changes []hook.Hook

			man.BindHookChange(func(h hook.Hook) { changes = append(changes, h) })

			ctx := t.Context()

			if c.Held {
				unlock, err := man.hookMu.Lock(ctx, stored.ID)
				require.NoError(t, err)

				defer unlock()

				var cancel context.CancelFunc

				ctx, cancel = context.WithTimeout(ctx, 50*time.Millisecond)
				defer cancel()
			}

			documentID := stored.DocumentID.V
			if c.OtherDocument {
				documentID = xid.New()
			}

			hk, err := man.UpdateHook(ctx, stored.ID, documentID, "org-1", hook.UpdateInput{Settings: c.Settings}, _agentActor)
			testutil.AssertEqualError(t, c.Err, err)

			assert.Len(t, dbm.FetchDocumentHookCalls(), c.Fetches)
			assert.Len(t, man.flusher.(*FlusherMock).FlushCalls(), c.Flushes)
			assert.Len(t, dbm.UpdateDocumentHookCalls(), c.Updates)
			assert.Len(t, dbm.FetchDocumentMaintainersCalls(), c.MaintFetches)
			assert.Equal(t, c.Published, pub.codes)
			assert.Equal(t, c.Watchers, cd.deletedWatchers())

			if err != nil {
				assert.Nil(t, hk)
				assert.Empty(t, changes)

				return
			}

			ll := dbm.FetchDocumentHookCalls()
			require.Len(t, ll, 1)
			assert.Equal(t, stored.ID, ll[0].ID)
			assert.Equal(t, "org-1", ll[0].OrganizationID)

			assert.Equal(t, *hk, dbm.UpdateDocumentHookCalls()[0].After)
			assert.Equal(t, stored.Settings, dbm.UpdateDocumentHookCalls()[0].Before.Settings)
			assert.Equal(t, _agentActor, dbm.UpdateDocumentHookCalls()[0].Actor)
			assert.Nil(t, dbm.UpdateDocumentHookCalls()[0].Summary)
			assert.Equal(t, c.Triggered, hk.Triggered)
			assert.Equal(t, c.Settings, hk.Settings)
			assert.True(t, hk.State.Valid)
			assert.True(t, hk.UpdatedAt.Valid)
			assert.Equal(t, []hook.Hook{*hk}, changes)
		})
	}
}

func Test_Manager_DeleteHook(t *testing.T) {
	t.Parallel()

	branchID := xid.New()

	cc := map[string]struct {
		// Held has another write hold the hook's lock until the delete
		// gives up.
		Held          bool
		Hook          func(*testing.T) hook.Hook
		OtherDocument bool
		// Protected has the hook's branch protected.
		Protected bool
		// CDURL points changedetection at this address.
		CDURL          string
		FetchErr       error
		BranchFetchErr error
		FlushErr       error
		DelErr         error
		Fetches        int
		BranchFetches  int
		Flushes        int
		Deletes        int
		Err            error
	}{
		"Hook another write holds": {
			Held: true,
			Hook: func(t *testing.T) hook.Hook {
				return stubHook(t, branchID, time.Now().Add(time.Hour))
			},
			Err: context.DeadlineExceeded,
		},
		"Error returned by db.FetchDocumentHook": {
			Hook: func(t *testing.T) hook.Hook {
				return stubHook(t, branchID, time.Now().Add(time.Hour))
			},
			FetchErr: sql.ErrNoRows,
			Fetches:  1,
			Err:      sql.ErrNoRows,
		},
		"Hook of another document": {
			Hook: func(t *testing.T) hook.Hook {
				return stubHook(t, branchID, time.Now().Add(time.Hour))
			},
			OtherDocument: true,
			Fetches:       1,
			Err:           hook.ErrHookMismatch,
		},
		"Error returned by db.FetchDocumentByBranchID": {
			Hook: func(t *testing.T) hook.Hook {
				return stubHook(t, branchID, time.Now().Add(time.Hour))
			},
			BranchFetchErr: sql.ErrNoRows,
			Fetches:        1,
			BranchFetches:  1,
			Err:            sql.ErrNoRows,
		},
		"Hook on a protected branch is refused": {
			Hook: func(t *testing.T) hook.Hook {
				return stubHook(t, branchID, time.Now().Add(time.Hour))
			},
			Protected:     true,
			Fetches:       1,
			BranchFetches: 1,
			Err:           document.ErrBranchProtected,
		},
		"Error returned by flusher.Flush": {
			Hook: func(t *testing.T) hook.Hook {
				return stubHook(t, branchID, time.Now().Add(time.Hour))
			},
			FlushErr:      assert.AnError,
			Fetches:       1,
			BranchFetches: 1,
			Flushes:       1,
			Err:           assert.AnError,
		},
		// the row goes only once the resource it describes is gone, so a
		// failed teardown keeps it.
		"Unreachable changedetection keeps the hook": {
			Hook: func(*testing.T) hook.Hook {
				return urlWatcherHook(branchID)
			},
			CDURL:         "http://127.0.0.1:1",
			Fetches:       1,
			BranchFetches: 1,
			Flushes:       1,
			Err:           hook.ErrUpstreamUnavailable,
		},
		// a stored state that does not decode is no service's failure.
		"Malformed state keeps the hook": {
			Hook: func(*testing.T) hook.Hook {
				hk := urlWatcherHook(branchID)
				hk.State = null.ValueFrom(processor.State(`{`))

				return hk
			},
			Fetches:       1,
			BranchFetches: 1,
			Flushes:       1,
			Err:           assert.AnError,
		},
		"Error returned by db.DeleteDocumentHook": {
			Hook: func(t *testing.T) hook.Hook {
				return stubHook(t, branchID, time.Now().Add(time.Hour))
			},
			DelErr:        assert.AnError,
			Fetches:       1,
			BranchFetches: 1,
			Flushes:       1,
			Deletes:       1,
			Err:           assert.AnError,
		},
		"Hook never set up is deleted": {
			Hook: func(*testing.T) hook.Hook {
				hk := urlWatcherHook(branchID)
				hk.State = null.Value[processor.State]{}

				return hk
			},
			Fetches:       1,
			BranchFetches: 1,
			Flushes:       1,
			Deletes:       1,
		},
		"Hook without a branch is not flushed": {
			Hook: func(t *testing.T) hook.Hook {
				hk := stubHook(t, branchID, time.Now().Add(time.Hour))
				hk.BranchID = null.Value[xid.ID]{}

				return hk
			},
			Fetches: 1,
			Deletes: 1,
		},
		"Successful deletion": {
			Hook: func(t *testing.T) hook.Hook {
				return stubHook(t, branchID, time.Now().Add(time.Hour))
			},
			Fetches:       1,
			BranchFetches: 1,
			Flushes:       1,
			Deletes:       1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			hk := c.Hook(t)

			var wc *webchange.Client

			if c.CDURL != "" {
				wc = webchange.NewClient(c.CDURL, "key")
			}

			dbm := stubStoredHook(&DBMock{
				DeleteDocumentHookFunc: func(context.Context, document.Actor, hook.Hook) error {
					return c.DelErr
				},
				FetchDocumentByBranchIDFunc: func(context.Context, xid.ID, string) (*document.Document, error) {
					return &document.Document{Protected: c.Protected}, c.BranchFetchErr
				},
			}, hk, c.FetchErr)
			man := newTestManager(t, dbm, &fakePublisher{}, wc)

			if c.FlushErr != nil {
				man.flusher = &FlusherMock{
					FlushFunc: func(context.Context, xid.ID, xid.ID) error {
						return c.FlushErr
					},
				}
			}

			var changes []hook.Hook

			man.BindHookChange(func(h hook.Hook) { changes = append(changes, h) })

			ctx := t.Context()

			if c.Held {
				unlock, err := man.hookMu.Lock(ctx, hk.ID)
				require.NoError(t, err)

				defer unlock()

				var cancel context.CancelFunc

				ctx, cancel = context.WithTimeout(ctx, 50*time.Millisecond)
				defer cancel()
			}

			documentID := hk.DocumentID.V
			if c.OtherDocument {
				documentID = xid.New()
			}

			err := man.DeleteHook(ctx, hk.ID, documentID, "org-1", _agentActor)
			testutil.AssertEqualError(t, c.Err, err)

			// only a service the hook could not reach is reported as one.
			if c.Err != hook.ErrUpstreamUnavailable { //nolint:err113,errorlint // the sentinel is returned as is
				assert.NotEqual(t, hook.ErrUpstreamUnavailable, err)
			}

			assert.Len(t, dbm.FetchDocumentHookCalls(), c.Fetches)
			assert.Len(t, dbm.FetchDocumentByBranchIDCalls(), c.BranchFetches)
			assert.Len(t, man.flusher.(*FlusherMock).FlushCalls(), c.Flushes)

			ff := dbm.DeleteDocumentHookCalls()
			require.Len(t, ff, c.Deletes)

			if err != nil {
				assert.Empty(t, changes)

				return
			}

			assert.Equal(t, hk.ID, ff[0].Hk.ID)
			assert.Equal(t, _agentActor, ff[0].Actor)
			assert.Len(t, changes, 1)

			if hk.BranchID.Valid {
				flushes := man.flusher.(*FlusherMock).FlushCalls()
				require.Len(t, flushes, 1)
				assert.Equal(t, hk.BranchID.V, flushes[0].BranchID)
			}
		})
	}
}

func Test_Manager_ResetHook(t *testing.T) {
	t.Parallel()

	branchID := xid.New()

	// unset returns a url watcher that is not set up yet, so a reset sets
	// it up and a failure after that has a watcher to tear down.
	unset := func(*testing.T) hook.Hook {
		hk := urlWatcherHook(branchID)
		hk.State = null.Value[processor.State]{}

		return hk
	}

	cc := map[string]struct {
		// Held has another write hold the hook's lock until the reset
		// gives up.
		Held          bool
		Hook          func(*testing.T) hook.Hook
		OtherDocument bool
		CD            bool
		Unreachable   bool
		FetchErr      error
		UpdateErr     error
		Fetches       int
		Updates       int
		MaintFetches  int
		Status        processor.Status
		Triggered     bool
		Published     []notification.Code
		Watchers      []string
		Err           error
	}{
		"Hook another write holds": {
			Held: true,
			Hook: func(t *testing.T) hook.Hook {
				return stubHook(t, branchID, time.Now().Add(time.Hour))
			},
			Err: context.DeadlineExceeded,
		},
		"Error returned by db.FetchDocumentHook": {
			Hook: func(t *testing.T) hook.Hook {
				return stubHook(t, branchID, time.Now().Add(time.Hour))
			},
			FetchErr: sql.ErrNoRows,
			Fetches:  1,
			Err:      sql.ErrNoRows,
		},
		"Hook of another document": {
			Hook: func(t *testing.T) hook.Hook {
				return stubHook(t, branchID, time.Now().Add(time.Hour))
			},
			OtherDocument: true,
			Fetches:       1,
			Err:           hook.ErrHookMismatch,
		},
		"Service the hook checks is unreachable": {
			Hook:        unset,
			Unreachable: true,
			Fetches:     1,
			Err:         hook.ErrUpstreamUnavailable,
		},
		"Error returned by db.UpdateDocumentHook tears down the setup": {
			Hook:      unset,
			CD:        true,
			UpdateErr: assert.AnError,
			Fetches:   1,
			Updates:   1,
			Watchers:  []string{"w-new"},
			Err:       assert.AnError,
		},
		// there is nothing to refuse: the hook is stored with the status
		// that tells why it cannot check.
		"Hook that cannot check its target is stored with its status": {
			Hook: func(*testing.T) hook.Hook {
				return urlWatcherHook(branchID)
			},
			Fetches:      1,
			Updates:      1,
			MaintFetches: 1,
			Status:       processor.StatusUnconfigured,
			Published:    []notification.Code{notification.NotificationDocumentHookNeedsAttention},
		},
		"Hook without a branch": {
			Hook: func(t *testing.T) hook.Hook {
				h := stubHook(t, branchID, time.Now().Add(time.Hour))
				h.BranchID = null.Value[xid.ID]{}

				return h
			},
			Fetches: 1,
			Updates: 1,
			Status:  processor.StatusActive,
		},
		"Reminder with a past date triggers right away": {
			Hook: func(t *testing.T) hook.Hook {
				return stubHook(t, branchID, time.Now().Add(-time.Hour))
			},
			Fetches:      1,
			Updates:      1,
			MaintFetches: 1,
			Status:       processor.StatusActive,
			Triggered:    true,
			Published:    []notification.Code{notification.NotificationDocumentHookTriggered},
		},
		"Successful reset": {
			Hook: func(t *testing.T) hook.Hook {
				h := stubHook(t, branchID, time.Now().Add(time.Hour))
				h.Triggered = true

				return h
			},
			Fetches: 1,
			Updates: 1,
			Status:  processor.StatusActive,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			stored := c.Hook(t)

			db := stubStoredHook(&DBMock{
				UpdateDocumentHookFunc: func(context.Context, document.Actor, hook.Hook, hook.Hook, any) error {
					return c.UpdateErr
				},
				FetchDocumentMaintainersFunc: func(context.Context, xid.ID, string) ([]string, error) {
					return []string{"user-1"}, nil
				},
			}, stored, c.FetchErr)

			var (
				cd *fakeChangeDetection
				wc *webchange.Client
			)

			if c.CD {
				cd, wc = newFakeChangeDetection(t)
			}

			if c.Unreachable {
				wc = webchange.NewClient("http://127.0.0.1:1", "key")
			}

			pub := &fakePublisher{}
			man := newTestManager(t, db, pub, wc)

			var changes []hook.Hook

			man.BindHookChange(func(h hook.Hook) { changes = append(changes, h) })

			ctx := t.Context()

			if c.Held {
				unlock, err := man.hookMu.Lock(ctx, stored.ID)
				require.NoError(t, err)

				defer unlock()

				var cancel context.CancelFunc

				ctx, cancel = context.WithTimeout(ctx, 50*time.Millisecond)
				defer cancel()
			}

			documentID := stored.DocumentID.V
			if c.OtherDocument {
				documentID = xid.New()
			}

			hk, err := man.ResetHook(ctx, stored.ID, documentID, "org-1", _agentActor)
			testutil.AssertEqualError(t, c.Err, err)

			assert.Len(t, db.FetchDocumentHookCalls(), c.Fetches)

			ff := db.UpdateDocumentHookCalls()
			require.Len(t, ff, c.Updates)

			assert.Len(t, db.FetchDocumentMaintainersCalls(), c.MaintFetches)
			assert.Equal(t, c.Published, pub.codes)

			if cd != nil {
				assert.Equal(t, c.Watchers, cd.deletedWatchers())
			}

			if err != nil {
				assert.Empty(t, changes)

				return
			}

			assert.Equal(t, *hk, ff[0].After)
			assert.Equal(t, stored.Status, ff[0].Before.Status)
			assert.Equal(t, _agentActor, ff[0].Actor)
			assert.Nil(t, ff[0].Summary)
			assert.Equal(t, c.Status, hk.Status)
			assert.Equal(t, c.Triggered, hk.Triggered)
			assert.True(t, hk.UpdatedAt.Valid)
			assert.Equal(t, []hook.Hook{*hk}, changes)
		})
	}
}
