package manager

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/apps/github"
	"github.com/oxynote/oxynote/server/core/internal/apps/webchange"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/hook"
	"github.com/oxynote/oxynote/server/core/internal/document/hook/processor"
	"github.com/oxynote/oxynote/server/core/internal/notification"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

// fakePublisher records published notifications.
type fakePublisher struct {
	mu sync.Mutex

	organizationIDs []string
	codes           []notification.Code
	cores           []notification.Core
	userIDs         [][]string
}

func (f *fakePublisher) PublishNotifications(organizationID string, core notification.Core, userIDs ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.organizationIDs = append(f.organizationIDs, organizationID)
	f.codes = append(f.codes, core.Code)
	f.cores = append(f.cores, core)
	f.userIDs = append(f.userIDs, userIDs)
}

// fakeChangeDetection is a changedetection.io server that creates the
// watcher "w-new" and records the watchers it deletes.
type fakeChangeDetection struct {
	mu sync.Mutex

	deleted []string
}

// newFakeChangeDetection starts a fake changedetection.io server and
// returns a client for it.
func newFakeChangeDetection(t *testing.T) (*fakeChangeDetection, *webchange.Client) {
	t.Helper()

	f := &fakeChangeDetection{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			w.WriteHeader(http.StatusCreated)

			_, err := w.Write([]byte(`{"uuid":"w-new"}`))
			assert.NoError(t, err)
		case http.MethodDelete:
			f.mu.Lock()
			f.deleted = append(f.deleted, strings.TrimPrefix(r.URL.Path, "/api/v1/watch/"))
			f.mu.Unlock()

			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	return f, webchange.NewClient(srv.URL, "key")
}

// deletedWatchers returns the watchers the server deleted.
func (f *fakeChangeDetection) deletedWatchers() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.deleted
}

// stubHook builds a scheduled-reminder hook attached to the given branch,
// due at the given schedule.
func stubHook(t *testing.T, branchID xid.ID, schedule time.Time) hook.Hook {
	t.Helper()

	settings, err := json.Marshal(map[string]any{
		"schedule": schedule,
	})
	require.NoError(t, err)

	return hook.Hook{
		ID:             xid.New(),
		Type:           hook.TypeScheduledReminder,
		DocumentID:     null.ValueFrom(xid.New()),
		OrganizationID: null.StringFrom("org-1"),
		BranchID:       null.ValueFrom(branchID),
		Settings:       processor.Settings(settings),
		State:          null.ValueFrom(processor.State(`{}`)),
		Status:         processor.StatusActive,
	}
}

// stubDocument builds a document containing a single block "b1".
func stubDocument() *document.Document {
	return &document.Document{
		ID:             xid.New(),
		OrganizationID: "org-1",
		Content: document.RootBlock{
			Type: document.BlockNodeDoc,
			Content: []document.Block{
				{Type: document.BlockNodeParagraph, Attrs: document.Attributes{"uid": "b1"}},
			},
		},
	}
}

// newTestManager creates a Manager with an unconfigured GitHub client, the
// given changedetection client (unconfigured when nil) and the given mocks.
func newTestManager(t *testing.T, db *DBMock, pub *fakePublisher, wc *webchange.Client) *Manager {
	t.Helper()

	githubMan, err := github.NewManager(nil, github.Options{})
	require.NoError(t, err)

	if wc == nil {
		wc = webchange.NewClient("", "")
	}

	return NewManager(slog.New(slog.DiscardHandler), db, &FlusherMock{}, githubMan, wc, pub)
}

// urlWatcherHook builds a url-watcher hook that already holds a
// changedetection.io watcher in its state.
func urlWatcherHook(branchID xid.ID) hook.Hook {
	return hook.Hook{
		ID:             xid.New(),
		Type:           hook.TypeURLWatcher,
		DocumentID:     null.ValueFrom(xid.New()),
		OrganizationID: null.StringFrom("org-1"),
		BranchID:       null.ValueFrom(branchID),
		Settings:       processor.Settings(`{"url":"https://example.com"}`),
		State:          null.ValueFrom(processor.State(`{"watcherId":"w1"}`)),
		Status:         processor.StatusActive,
	}
}

// stubStoredHooks makes the DB mock answer a hook fetch with a copy of
// the matching hook.
func stubStoredHooks(db *DBMock, hooks []hook.Hook) *DBMock {
	db.FetchDocumentHookFunc = func(_ context.Context, id xid.ID, _ string) (*hook.Hook, error) {
		for _, h := range hooks {
			if h.ID == id {
				return &h, nil
			}
		}

		return nil, sql.ErrNoRows
	}

	return db
}

func Test_Manager_Start(t *testing.T) {
	t.Parallel()

	fetched := make(chan struct{})

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	db := &DBMock{
		FetchPaginatedDocumentHooksFunc: func(context.Context, xid.ID, int64) ([]hook.Hook, error) {
			close(fetched)
			cancel()

			return nil, nil
		},
	}

	pub := &fakePublisher{}
	man := newTestManager(t, db, pub, nil)

	stopped := make(chan struct{})

	go func() {
		defer close(stopped)

		man.Start(ctx)
	}()

	<-fetched
	<-stopped

	assert.Len(t, db.FetchPaginatedDocumentHooksCalls(), 1)
	assert.Empty(t, db.FetchDocumentHookCalls())
	assert.Empty(t, db.FetchDocumentByBranchIDCalls())
	assert.Empty(t, db.UpdateDocumentHookCalls())
	assert.Empty(t, db.ReclaimDocumentHookCalls())
	assert.Empty(t, db.FetchDocumentMaintainersCalls())
	assert.Empty(t, pub.codes)
}

func Test_Manager_SetUpBranch(t *testing.T) {
	t.Parallel()

	branchID := xid.New()

	cc := map[string]struct {
		FetchErr        error
		HookFetches     int
		DocumentFetches int
		// Updated is the hooks the set up stores, by their place in the
		// branch.
		Updated []int
	}{
		"Error returned by db.FetchDocumentHooksByBranchID": {
			FetchErr: assert.AnError,
		},
		"Only the hooks not set up yet are set up": {
			HookFetches:     1,
			DocumentFetches: 1,
			Updated:         []int{1},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			set := stubHook(t, branchID, time.Now().Add(time.Hour))

			unset := stubHook(t, branchID, time.Now().Add(time.Hour))
			unset.State = null.Value[processor.State]{}

			hooks := []hook.Hook{set, unset}

			db := stubStoredHooks(&DBMock{
				FetchDocumentHooksByBranchIDFunc: func(context.Context, xid.ID, string) ([]hook.Hook, error) {
					return hooks, c.FetchErr
				},
				FetchDocumentByBranchIDFunc: func(context.Context, xid.ID, string) (*document.Document, error) {
					return stubDocument(), nil
				},
				UpdateDocumentHookFunc: func(context.Context, document.Actor, hook.Hook, hook.Hook, any) error {
					return nil
				},
			}, hooks)

			pub := &fakePublisher{}

			newTestManager(t, db, pub, nil).SetUpBranch(t.Context(), branchID, "org-1")

			ff := db.FetchDocumentHooksByBranchIDCalls()
			require.Len(t, ff, 1)
			assert.Equal(t, branchID, ff[0].BranchID)
			assert.Equal(t, "org-1", ff[0].OrganizationID)

			assert.Len(t, db.FetchDocumentHookCalls(), c.HookFetches)
			assert.Len(t, db.FetchDocumentByBranchIDCalls(), c.DocumentFetches)
			assert.Empty(t, db.ReclaimDocumentHookCalls())
			assert.Empty(t, db.FetchDocumentMaintainersCalls())
			assert.Empty(t, pub.codes)

			uu := db.UpdateDocumentHookCalls()
			require.Len(t, uu, len(c.Updated))

			for i, idx := range c.Updated {
				assert.Equal(t, hooks[idx].ID, uu[i].After.ID)
				assert.True(t, uu[i].After.State.Valid)
			}
		})
	}
}

func Test_Manager_processHooks(t *testing.T) {
	t.Parallel()

	branchID := xid.New()

	type check func(*testing.T, *DBMock, []hook.Hook, *fakePublisher, error)

	checks := func(cc ...check) []check { return cc }

	hasError := func(expect bool) check {
		return func(t *testing.T, _ *DBMock, _ []hook.Hook, _ *fakePublisher, err error) {
			if expect {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)
		}
	}

	wasDeleteCalled := func(count int) check {
		return func(t *testing.T, db *DBMock, _ []hook.Hook, _ *fakePublisher, _ error) {
			require.Len(t, db.ReclaimDocumentHookCalls(), count)
		}
	}

	wasUpdateCalled := func(count int) check {
		return func(t *testing.T, db *DBMock, _ []hook.Hook, _ *fakePublisher, _ error) {
			ff := db.UpdateDocumentHookCalls()
			require.Len(t, ff, count)

			for _, f := range ff {
				assert.Equal(t, document.SystemActor(), f.Actor)
				assert.Equal(t, f.Before.ID, f.After.ID)
			}
		}
	}

	wasChangeCalled := func(count int) check {
		return func(t *testing.T, _ *DBMock, changes []hook.Hook, _ *fakePublisher, _ error) {
			require.Len(t, changes, count)
		}
	}

	wasFetchDocumentCalled := func(count int) check {
		return func(t *testing.T, db *DBMock, _ []hook.Hook, _ *fakePublisher, _ error) {
			require.Len(t, db.FetchDocumentByBranchIDCalls(), count)
		}
	}

	wasFetchPaginatedCalled := func(count int) check {
		return func(t *testing.T, db *DBMock, _ []hook.Hook, _ *fakePublisher, _ error) {
			require.Len(t, db.FetchPaginatedDocumentHooksCalls(), count)
		}
	}

	wasFetchHookCalled := func(count int) check {
		return func(t *testing.T, db *DBMock, _ []hook.Hook, _ *fakePublisher, _ error) {
			require.Len(t, db.FetchDocumentHookCalls(), count)
		}
	}

	wasFetchMaintainersCalled := func(count int) check {
		return func(t *testing.T, db *DBMock, _ []hook.Hook, _ *fakePublisher, _ error) {
			require.Len(t, db.FetchDocumentMaintainersCalls(), count)
		}
	}

	wasPublished := func(codes ...notification.Code) check {
		return func(t *testing.T, _ *DBMock, _ []hook.Hook, pub *fakePublisher, _ error) {
			assert.Equal(t, codes, pub.codes)
		}
	}

	hasUpdated := func(fn func(*testing.T, hook.Hook)) check {
		return func(t *testing.T, db *DBMock, _ []hook.Hook, _ *fakePublisher, _ error) {
			ff := db.UpdateDocumentHookCalls()
			require.NotEmpty(t, ff)
			fn(t, ff[0].After)
		}
	}

	hasUpdatedTriggered := func(expected bool) check {
		return hasUpdated(func(t *testing.T, h hook.Hook) {
			assert.Equal(t, expected, h.Triggered)
		})
	}

	hasUpdatedStatus := func(expected processor.Status) check {
		return hasUpdated(func(t *testing.T, h hook.Hook) {
			assert.Equal(t, expected, h.Status)
		})
	}

	hasUpdatedSoftDeletion := func(expected bool) check {
		return hasUpdated(func(t *testing.T, h hook.Hook) {
			assert.Equal(t, expected, h.SoftDeletedAt.Valid)
		})
	}

	cc := map[string]struct {
		Hooks     func(t *testing.T) []hook.Hook
		FetchErr  error
		StoredErr error
		DocErr    error
		Doc       *document.Document
		MaintErr  error
		UpdateErr error
		// CD makes the changedetection client a configured fake, whose
		// deleted watchers Watchers expects.
		CD       bool
		Watchers []string
		// Write has a write hold the first hook's lock during the pass and
		// store what Write returns before it lets go.
		Write  func(hook.Hook) hook.Hook
		Checks []check
	}{
		"Error returned by db.FetchPaginatedDocumentHooks": {
			Hooks:    func(*testing.T) []hook.Hook { return nil },
			FetchErr: assert.AnError,
			Checks: checks(
				hasError(true),
				wasUpdateCalled(0),
				wasFetchPaginatedCalled(1),
				wasFetchHookCalled(0),
				wasFetchDocumentCalled(0),
				wasDeleteCalled(0),
				wasFetchMaintainersCalled(0),
				wasPublished(),
				wasChangeCalled(0),
			),
		},
		"Error returned by db.FetchDocumentHook skips the hook": {
			Hooks: func(t *testing.T) []hook.Hook {
				return []hook.Hook{stubHook(t, branchID, time.Now().Add(time.Hour))}
			},
			StoredErr: assert.AnError,
			Checks: checks(
				hasError(false),
				wasFetchDocumentCalled(0),
				wasUpdateCalled(0),
				wasFetchPaginatedCalled(1),
				wasFetchHookCalled(1),
				wasDeleteCalled(0),
				wasFetchMaintainersCalled(0),
				wasPublished(),
				wasChangeCalled(0),
			),
		},
		"Hook a write holds is run as the write stored it": {
			Hooks: func(t *testing.T) []hook.Hook {
				return []hook.Hook{stubHook(t, branchID, time.Now().Add(time.Hour))}
			},
			Doc: stubDocument(),
			Write: func(h hook.Hook) hook.Hook {
				h.Settings = processor.Settings(`{"schedule":"2999-01-01T00:00:00Z"}`)

				return h
			},
			Checks: checks(
				hasError(false),
				wasUpdateCalled(1),
				hasUpdated(func(t *testing.T, h hook.Hook) {
					assert.JSONEq(t, `{"schedule":"2999-01-01T00:00:00Z"}`, string(h.Settings))
				}),
				wasFetchPaginatedCalled(1),
				wasFetchHookCalled(1),
				wasFetchDocumentCalled(1),
				wasDeleteCalled(0),
				wasFetchMaintainersCalled(0),
				wasPublished(),
				wasChangeCalled(0),
			),
		},
		"Hook deleted meanwhile is skipped": {
			Hooks: func(t *testing.T) []hook.Hook {
				return []hook.Hook{stubHook(t, branchID, time.Now().Add(time.Hour))}
			},
			StoredErr: sql.ErrNoRows,
			Checks: checks(
				hasError(false),
				wasFetchDocumentCalled(0),
				wasUpdateCalled(0),
				wasFetchPaginatedCalled(1),
				wasFetchHookCalled(1),
				wasDeleteCalled(0),
				wasFetchMaintainersCalled(0),
				wasPublished(),
				wasChangeCalled(0),
			),
		},
		"Orphaned hook without a branch is deleted": {
			Hooks: func(t *testing.T) []hook.Hook {
				h := stubHook(t, branchID, time.Now().Add(time.Hour))
				h.BranchID = null.Value[xid.ID]{}

				return []hook.Hook{h}
			},
			Checks: checks(
				hasError(false),
				wasDeleteCalled(1),
				wasFetchDocumentCalled(0),
				wasUpdateCalled(0),
				wasChangeCalled(1),
				wasFetchPaginatedCalled(1),
				wasFetchHookCalled(1),
				wasFetchMaintainersCalled(0),
				wasPublished(),
			),
		},
		"Orphaned hook without a document is deleted": {
			Hooks: func(t *testing.T) []hook.Hook {
				h := stubHook(t, branchID, time.Now().Add(time.Hour))
				h.DocumentID = null.Value[xid.ID]{}

				return []hook.Hook{h}
			},
			Checks: checks(
				hasError(false),
				wasDeleteCalled(1),
				wasFetchDocumentCalled(0),
				wasUpdateCalled(0),
				wasFetchPaginatedCalled(1),
				wasFetchHookCalled(1),
				wasFetchMaintainersCalled(0),
				wasPublished(),
				wasChangeCalled(1),
			),
		},
		// the organization row is deleted outside of core, taking the
		// documents with it; the hook row is what is left of the watcher.
		"Orphaned hook without an organization is deleted": {
			Hooks: func(t *testing.T) []hook.Hook {
				h := stubHook(t, branchID, time.Now().Add(time.Hour))
				h.OrganizationID = null.String{}

				return []hook.Hook{h}
			},
			Checks: checks(
				hasError(false),
				wasDeleteCalled(1),
				wasFetchDocumentCalled(0),
				wasUpdateCalled(0),
				wasFetchPaginatedCalled(1),
				wasFetchHookCalled(0),
				wasFetchMaintainersCalled(0),
				wasPublished(),
				wasChangeCalled(1),
			),
		},
		"Orphaned URL watcher has its watcher torn down": {
			Hooks: func(_ *testing.T) []hook.Hook {
				h := urlWatcherHook(branchID)
				h.BranchID = null.Value[xid.ID]{}

				return []hook.Hook{h}
			},
			CD:       true,
			Watchers: []string{"w1"},
			Checks: checks(
				hasError(false),
				wasDeleteCalled(1),
				wasFetchPaginatedCalled(1),
				wasFetchHookCalled(1),
				wasFetchDocumentCalled(0),
				wasUpdateCalled(0),
				wasFetchMaintainersCalled(0),
				wasPublished(),
				wasChangeCalled(1),
			),
		},
		// a copy cut loose before it was set up holds nothing outside.
		"Orphaned URL watcher never set up is deleted": {
			Hooks: func(_ *testing.T) []hook.Hook {
				h := urlWatcherHook(branchID)
				h.State = null.Value[processor.State]{}
				h.BranchID = null.Value[xid.ID]{}

				return []hook.Hook{h}
			},
			CD: true,
			Checks: checks(
				hasError(false),
				wasDeleteCalled(1),
				wasFetchPaginatedCalled(1),
				wasFetchHookCalled(1),
				wasFetchDocumentCalled(0),
				wasUpdateCalled(0),
				wasFetchMaintainersCalled(0),
				wasPublished(),
				wasChangeCalled(1),
			),
		},
		"Hook never set up is set up": {
			Hooks: func(_ *testing.T) []hook.Hook {
				h := urlWatcherHook(branchID)
				h.State = null.Value[processor.State]{}
				h.Status = processor.StatusInitializing

				return []hook.Hook{h}
			},
			Doc: stubDocument(),
			CD:  true,
			Checks: checks(
				hasError(false),
				wasUpdateCalled(1),
				hasUpdatedStatus(processor.StatusActive),
				hasUpdated(func(t *testing.T, h hook.Hook) {
					require.True(t, h.State.Valid)
					assert.JSONEq(t, `{"watcherId":"w-new","lastChangedAt":null}`, string(h.State.V))
				}),
				wasPublished(),
				wasFetchPaginatedCalled(1),
				wasFetchHookCalled(1),
				wasFetchDocumentCalled(1),
				wasDeleteCalled(0),
				wasFetchMaintainersCalled(0),
				wasChangeCalled(1),
			),
		},
		// the copy's source may well check its target, so the copy's own
		// failure is shown on it but not announced.
		"Copy that cannot be set up takes the failure without a notification": {
			Hooks: func(_ *testing.T) []hook.Hook {
				h := urlWatcherHook(branchID)
				h.State = null.Value[processor.State]{}
				h.Status = processor.StatusInitializing

				return []hook.Hook{h}
			},
			Doc: stubDocument(),
			Checks: checks(
				hasError(false),
				wasUpdateCalled(1),
				hasUpdatedStatus(processor.StatusUnconfigured),
				hasUpdated(func(t *testing.T, h hook.Hook) {
					assert.False(t, h.State.Valid)
				}),
				wasPublished(),
				wasFetchPaginatedCalled(1),
				wasFetchHookCalled(1),
				wasFetchDocumentCalled(1),
				wasDeleteCalled(0),
				wasFetchMaintainersCalled(0),
				wasChangeCalled(1),
			),
		},
		"Failed update of a setup tears down the new watcher": {
			Hooks: func(_ *testing.T) []hook.Hook {
				h := urlWatcherHook(branchID)
				h.State = null.Value[processor.State]{}

				return []hook.Hook{h}
			},
			Doc:       stubDocument(),
			CD:        true,
			UpdateErr: assert.AnError,
			Watchers:  []string{"w-new"},
			Checks: checks(
				hasError(false),
				wasFetchPaginatedCalled(1),
				wasFetchHookCalled(1),
				wasFetchDocumentCalled(1),
				wasUpdateCalled(1),
				wasDeleteCalled(0),
				wasFetchMaintainersCalled(0),
				wasPublished(),
				wasChangeCalled(0),
			),
		},
		"Processing failure still persists the cleared soft deletion": {
			Hooks: func(t *testing.T) []hook.Hook {
				h := stubHook(t, branchID, time.Now().Add(time.Hour))
				h.BlockID = null.StringFrom("b1")
				h.SoftDeletedAt = null.TimeFrom(time.Now().Add(-time.Hour))
				// unparsable settings make Process fail.
				h.Settings = processor.Settings(`{"schedule": 1}`)

				return []hook.Hook{h}
			},
			Doc: stubDocument(),
			Checks: checks(
				hasError(false),
				wasUpdateCalled(1),
				hasUpdatedSoftDeletion(false),
				wasFetchPaginatedCalled(1),
				wasFetchHookCalled(1),
				wasFetchDocumentCalled(1),
				wasDeleteCalled(0),
				wasFetchMaintainersCalled(0),
				wasPublished(),
				wasChangeCalled(1),
			),
		},
		"Unconfigured integration is a status and notifies once": {
			Hooks: func(_ *testing.T) []hook.Hook {
				h := urlWatcherHook(branchID)
				h.Triggered = true

				return []hook.Hook{h}
			},
			Doc: stubDocument(),
			Checks: checks(
				hasError(false),
				wasUpdateCalled(1),
				hasUpdatedStatus(processor.StatusUnconfigured),
				hasUpdatedTriggered(true),
				wasPublished(notification.NotificationDocumentHookNeedsAttention),
				wasFetchPaginatedCalled(1),
				wasFetchHookCalled(1),
				wasFetchDocumentCalled(1),
				wasDeleteCalled(0),
				wasFetchMaintainersCalled(1),
				wasChangeCalled(1),
			),
		},
		"Hook already not active is not re-notified": {
			Hooks: func(_ *testing.T) []hook.Hook {
				h := urlWatcherHook(branchID)
				h.Status = processor.StatusUnconfigured

				return []hook.Hook{h}
			},
			Doc: stubDocument(),
			Checks: checks(
				hasError(false),
				wasUpdateCalled(1),
				wasPublished(),
				wasFetchPaginatedCalled(1),
				wasFetchHookCalled(1),
				wasFetchDocumentCalled(1),
				wasDeleteCalled(0),
				wasFetchMaintainersCalled(0),
				wasChangeCalled(0),
			),
		},
		"Missing document deletes the hook": {
			Hooks: func(t *testing.T) []hook.Hook {
				return []hook.Hook{stubHook(t, branchID, time.Now().Add(time.Hour))}
			},
			DocErr: sql.ErrNoRows,
			Checks: checks(
				hasError(false),
				wasDeleteCalled(1),
				wasUpdateCalled(0),
				wasFetchPaginatedCalled(1),
				wasFetchHookCalled(1),
				wasFetchDocumentCalled(1),
				wasFetchMaintainersCalled(0),
				wasPublished(),
				wasChangeCalled(1),
			),
		},
		"Document fetch failure skips the hook": {
			Hooks: func(t *testing.T) []hook.Hook {
				return []hook.Hook{stubHook(t, branchID, time.Now().Add(time.Hour))}
			},
			DocErr: assert.AnError,
			Checks: checks(
				hasError(false),
				wasDeleteCalled(0),
				wasUpdateCalled(0),
				wasFetchPaginatedCalled(1),
				wasFetchHookCalled(1),
				wasFetchDocumentCalled(1),
				wasFetchMaintainersCalled(0),
				wasPublished(),
				wasChangeCalled(0),
			),
		},
		"Healthy hook is processed and updated": {
			Hooks: func(t *testing.T) []hook.Hook {
				return []hook.Hook{stubHook(t, branchID, time.Now().Add(1000*time.Hour))}
			},
			Doc: stubDocument(),
			Checks: checks(
				hasError(false),
				wasUpdateCalled(1),
				hasUpdatedTriggered(false),
				wasPublished(),
				wasChangeCalled(0),
				wasFetchPaginatedCalled(1),
				wasFetchHookCalled(1),
				wasFetchDocumentCalled(1),
				wasDeleteCalled(0),
				wasFetchMaintainersCalled(0),
			),
		},
		"Hook that triggers notifies the maintainers": {
			Hooks: func(t *testing.T) []hook.Hook {
				return []hook.Hook{stubHook(t, branchID, time.Now().Add(-time.Hour))}
			},
			Doc: stubDocument(),
			Checks: checks(
				hasError(false),
				wasUpdateCalled(1),
				hasUpdatedTriggered(true),
				wasPublished(notification.NotificationDocumentHookTriggered),
				wasChangeCalled(1),
				wasFetchPaginatedCalled(1),
				wasFetchHookCalled(1),
				wasFetchDocumentCalled(1),
				wasDeleteCalled(0),
				wasFetchMaintainersCalled(1),
			),
		},
		"Already triggered hook is not re-notified": {
			Hooks: func(t *testing.T) []hook.Hook {
				h := stubHook(t, branchID, time.Now().Add(-time.Hour))
				h.Triggered = true

				return []hook.Hook{h}
			},
			Doc: stubDocument(),
			Checks: checks(
				hasError(false),
				wasUpdateCalled(1),
				wasPublished(),
				wasFetchPaginatedCalled(1),
				wasFetchHookCalled(1),
				wasFetchDocumentCalled(1),
				wasDeleteCalled(0),
				wasFetchMaintainersCalled(0),
				wasChangeCalled(0),
			),
		},
		// the unpersisted result would be recomputed into the same
		// transition on the next cycle, notifying again every five minutes.
		"Failed update suppresses the notification": {
			Hooks: func(t *testing.T) []hook.Hook {
				return []hook.Hook{stubHook(t, branchID, time.Now().Add(-time.Hour))}
			},
			Doc:       stubDocument(),
			UpdateErr: assert.AnError,
			Checks: checks(
				hasError(false),
				wasUpdateCalled(1),
				wasPublished(),
				wasFetchPaginatedCalled(1),
				wasFetchHookCalled(1),
				wasFetchDocumentCalled(1),
				wasDeleteCalled(0),
				wasFetchMaintainersCalled(0),
				wasChangeCalled(0),
			),
		},
		// the hook kept its triggered flag while it could not check, so
		// coming back triggered is the transition to announce.
		"Inactive hook back as triggered notifies the maintainers": {
			Hooks: func(t *testing.T) []hook.Hook {
				h := stubHook(t, branchID, time.Now().Add(-time.Hour))
				h.Status = processor.StatusUnconfigured

				return []hook.Hook{h}
			},
			Doc: stubDocument(),
			Checks: checks(
				hasError(false),
				hasUpdatedStatus(processor.StatusActive),
				hasUpdatedTriggered(true),
				wasPublished(notification.NotificationDocumentHookTriggered),
				wasChangeCalled(1),
				wasFetchPaginatedCalled(1),
				wasFetchHookCalled(1),
				wasFetchDocumentCalled(1),
				wasUpdateCalled(1),
				wasDeleteCalled(0),
				wasFetchMaintainersCalled(1),
			),
		},
		"Maintainer fetch failure suppresses the notification": {
			Hooks: func(t *testing.T) []hook.Hook {
				return []hook.Hook{stubHook(t, branchID, time.Now().Add(-time.Hour))}
			},
			Doc:      stubDocument(),
			MaintErr: assert.AnError,
			Checks: checks(
				hasError(false),
				wasUpdateCalled(1),
				wasPublished(),
				wasFetchPaginatedCalled(1),
				wasFetchHookCalled(1),
				wasFetchDocumentCalled(1),
				wasDeleteCalled(0),
				wasFetchMaintainersCalled(1),
				wasChangeCalled(1),
			),
		},
		"Documents are fetched once per branch": {
			Hooks: func(t *testing.T) []hook.Hook {
				return []hook.Hook{
					stubHook(t, branchID, time.Now().Add(time.Hour)),
					stubHook(t, branchID, time.Now().Add(time.Hour)),
				}
			},
			Doc: stubDocument(),
			Checks: checks(
				hasError(false),
				wasFetchDocumentCalled(1),
				wasUpdateCalled(2),
				wasFetchPaginatedCalled(1),
				wasFetchHookCalled(2),
				wasDeleteCalled(0),
				wasFetchMaintainersCalled(0),
				wasPublished(),
				wasChangeCalled(0),
			),
		},
		"Missing block soft-deletes the hook": {
			Hooks: func(t *testing.T) []hook.Hook {
				h := stubHook(t, branchID, time.Now().Add(time.Hour))
				h.BlockID = null.StringFrom("missing-block")

				return []hook.Hook{h}
			},
			Doc: stubDocument(),
			Checks: checks(
				hasError(false),
				wasUpdateCalled(1),
				hasUpdatedSoftDeletion(true),
				wasFetchPaginatedCalled(1),
				wasFetchHookCalled(1),
				wasFetchDocumentCalled(1),
				wasDeleteCalled(0),
				wasFetchMaintainersCalled(0),
				wasPublished(),
				wasChangeCalled(1),
			),
		},
		// the hook's block is gone, so its result would describe nothing: the
		// elapsed schedule must not trigger it, and no notification about
		// the vanished block may go out.
		"Soft-deleted hook is not processed or notified": {
			Hooks: func(t *testing.T) []hook.Hook {
				h := stubHook(t, branchID, time.Now().Add(-time.Hour))
				h.BlockID = null.StringFrom("missing-block")

				return []hook.Hook{h}
			},
			Doc: stubDocument(),
			Checks: checks(
				hasError(false),
				wasUpdateCalled(1),
				hasUpdatedTriggered(false),
				hasUpdatedSoftDeletion(true),
				wasPublished(),
				wasFetchPaginatedCalled(1),
				wasFetchHookCalled(1),
				wasFetchDocumentCalled(1),
				wasDeleteCalled(0),
				wasFetchMaintainersCalled(0),
				wasChangeCalled(1),
			),
		},
		"Reappearing block clears the soft deletion": {
			Hooks: func(t *testing.T) []hook.Hook {
				h := stubHook(t, branchID, time.Now().Add(time.Hour))
				h.BlockID = null.StringFrom("b1")
				h.SoftDeletedAt = null.TimeFrom(time.Now().Add(-time.Hour))

				return []hook.Hook{h}
			},
			Doc: stubDocument(),
			Checks: checks(
				hasError(false),
				wasUpdateCalled(1),
				hasUpdatedSoftDeletion(false),
				wasFetchPaginatedCalled(1),
				wasFetchHookCalled(1),
				wasFetchDocumentCalled(1),
				wasDeleteCalled(0),
				wasFetchMaintainersCalled(0),
				wasPublished(),
				wasChangeCalled(1),
			),
		},
		"Retention-expired soft-deleted hook is deleted": {
			Hooks: func(t *testing.T) []hook.Hook {
				h := stubHook(t, branchID, time.Now().Add(time.Hour))
				h.BlockID = null.StringFrom("missing-block")
				h.SoftDeletedAt = null.TimeFrom(time.Now().Add(-_hookRetentionDuration - time.Hour))

				return []hook.Hook{h}
			},
			Doc: stubDocument(),
			Checks: checks(
				hasError(false),
				wasDeleteCalled(1),
				wasUpdateCalled(0),
				wasFetchPaginatedCalled(1),
				wasFetchHookCalled(1),
				wasFetchDocumentCalled(1),
				wasFetchMaintainersCalled(0),
				wasPublished(),
				wasChangeCalled(1),
			),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			hooks := c.Hooks(t)

			db := stubStoredHooks(&DBMock{
				FetchPaginatedDocumentHooksFunc: func(_ context.Context, offsetID xid.ID, _ int64) ([]hook.Hook, error) {
					if !offsetID.IsZero() {
						return nil, nil
					}

					return hooks, c.FetchErr
				},
				FetchDocumentByBranchIDFunc: func(context.Context, xid.ID, string) (*document.Document, error) {
					return c.Doc, c.DocErr
				},
				FetchDocumentMaintainersFunc: func(context.Context, xid.ID, string) ([]string, error) {
					return []string{"user-1"}, c.MaintErr
				},
				UpdateDocumentHookFunc: func(context.Context, document.Actor, hook.Hook, hook.Hook, any) error {
					return c.UpdateErr
				},
			}, hooks)

			if c.StoredErr != nil {
				db.FetchDocumentHookFunc = func(context.Context, xid.ID, string) (*hook.Hook, error) {
					return nil, c.StoredErr
				}
			}

			var (
				cd *fakeChangeDetection
				wc *webchange.Client
			)

			if c.CD {
				cd, wc = newFakeChangeDetection(t)
			}

			pub := &fakePublisher{}

			var changes []hook.Hook

			man := newTestManager(t, db, pub, wc)
			man.BindHookChange(func(h hook.Hook) { changes = append(changes, h) })

			if c.Write != nil {
				var mu sync.Mutex

				stored := hooks[0]

				db.FetchDocumentHookFunc = func(context.Context, xid.ID, string) (*hook.Hook, error) {
					mu.Lock()
					defer mu.Unlock()

					hk := stored

					return &hk, nil
				}

				unlock, err := man.hookMu.Lock(t.Context(), stored.ID)
				require.NoError(t, err)

				go func() {
					mu.Lock()
					stored = c.Write(stored)
					mu.Unlock()

					unlock()
				}()
			}

			err := man.processHooks(t.Context())

			for _, ch := range c.Checks {
				ch(t, db, changes, pub, err)
			}

			if cd != nil {
				assert.Equal(t, c.Watchers, cd.deletedWatchers())
			}
		})
	}
}

func Test_Manager_runHook(t *testing.T) {
	t.Parallel()

	branchID := xid.New()

	cc := map[string]struct {
		Schedule    time.Time
		Settings    processor.Settings
		BlockID     null.String
		SoftDeleted bool
		// Deleted and Triggered are the hook's after the run.
		Deleted   bool
		Triggered bool
		Log       string
	}{
		"Hook of the whole page": {
			Schedule:  time.Now().Add(-time.Hour),
			Triggered: true,
		},
		"Missing block marks the hook and skips the run": {
			Schedule: time.Now().Add(-time.Hour),
			BlockID:  null.StringFrom("gone"),
			Deleted:  true,
		},
		"Block that stays missing": {
			Schedule:    time.Now().Add(-time.Hour),
			BlockID:     null.StringFrom("gone"),
			SoftDeleted: true,
			Deleted:     true,
		},
		"Block that is back lifts the mark and runs": {
			Schedule:    time.Now().Add(-time.Hour),
			BlockID:     null.StringFrom("b1"),
			SoftDeleted: true,
			Triggered:   true,
		},
		"Failed run is logged": {
			Settings: processor.Settings(`{`),
			Log:      "processing document hook",
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer

			db := &DBMock{}
			man := newTestManager(t, db, &fakePublisher{}, nil)
			man.log = slog.New(slog.NewTextHandler(&buf, nil))

			h := stubHook(t, branchID, c.Schedule)
			h.BlockID = c.BlockID

			if c.Settings != nil {
				h.Settings = c.Settings
			}

			if c.SoftDeleted {
				h.SoftDeletedAt = null.TimeFrom(time.Now())
			}

			man.runHook(t.Context(), stubDocument(), &h)

			assert.Equal(t, c.Deleted, h.SoftDeletedAt.Valid)
			assert.Equal(t, c.Triggered, h.Triggered)
			assert.Empty(t, db.UpdateDocumentHookCalls())

			if c.Log == "" {
				assert.Empty(t, buf.String())

				return
			}

			assert.Contains(t, buf.String(), c.Log)
		})
	}
}

func Test_Manager_summarize(t *testing.T) {
	t.Parallel()

	prev := urlWatcherHook(xid.New())
	prev.Type = hook.TypeGithubTracking
	prev.Settings = processor.Settings(`{"repository":"repo","branch":"main","paths":["a.md"]}`)

	cc := map[string]struct {
		Triggered bool
		State     string
		Result    any
		Log       string
	}{
		"Hook that did not trigger": {
			State: `{"pathsChecksums":{},"changedPaths":2}`,
		},
		"Hook that triggered": {
			Triggered: true,
			State:     `{"pathsChecksums":{},"changedPaths":2}`,
			Result:    processor.GithubTrackingSummary{ChangedPaths: 2},
		},
		"Hook that triggered with a malformed state": {
			Triggered: true,
			State:     `{`,
			Log:       "cannot summarize hook run",
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer

			man := newTestManager(t, &DBMock{}, &fakePublisher{}, nil)
			man.log = slog.New(slog.NewTextHandler(&buf, nil))

			h := prev
			h.Triggered = c.Triggered
			h.State = null.ValueFrom(processor.State(c.State))

			assert.Equal(t, c.Result, man.summarize(prev, h))

			if c.Log == "" {
				assert.Empty(t, buf.String())

				return
			}

			assert.Contains(t, buf.String(), c.Log)
		})
	}
}

func Test_Manager_notifyTransition(t *testing.T) {
	t.Parallel()

	branchID := xid.New()

	urlHook := urlWatcherHook(branchID)

	failedHook := urlHook
	failedHook.Status = processor.StatusUnreachableURL

	triggeredHook := urlHook
	triggeredHook.Triggered = true

	// a copy carries its source's triggered flag into its first run.
	triggeredCopyHook := triggeredHook
	triggeredCopyHook.Status = processor.StatusInitializing

	githubHook := urlHook
	githubHook.Type = hook.TypeGithubTracking
	githubHook.Settings = processor.Settings(`{"repository":"repo","branch":"main","paths":["a.md","b.md","c.md"]}`)

	triggeredGithubHook := githubHook
	triggeredGithubHook.Triggered = true

	branchlessFailedHook := failedHook
	branchlessFailedHook.BranchID = null.Value[xid.ID]{}

	cc := map[string]struct {
		DB      *DBMock
		Prev    hook.Hook
		Hook    hook.Hook
		Summary any
		Fetches int
		Cores   []notification.Core
	}{
		"Hook that keeps its status and triggered flag": {
			DB:   &DBMock{},
			Prev: urlHook,
			Hook: urlHook,
		},
		"Hook that stays triggered": {
			DB:   &DBMock{},
			Prev: triggeredHook,
			Hook: triggeredHook,
		},
		"Copy that was triggered at its source": {
			DB:   &DBMock{},
			Prev: triggeredCopyHook,
			Hook: triggeredHook,
		},
		"Error returned by DB.FetchDocumentMaintainers": {
			DB: &DBMock{
				FetchDocumentMaintainersFunc: func(context.Context, xid.ID, string) ([]string, error) {
					return nil, assert.AnError
				},
			},
			Prev:    urlHook,
			Hook:    triggeredHook,
			Fetches: 1,
		},
		"Hook that can no longer check its target": {
			DB:      &DBMock{},
			Prev:    urlHook,
			Hook:    failedHook,
			Fetches: 1,
			Cores: []notification.Core{
				notification.NewDocumentHookNeedsAttentionNotification(
					urlHook.DocumentID.V,
					hook.TypeURLWatcher,
					null.String{},
					branchID,
					processor.StatusUnreachableURL,
					urlHook.Settings,
				),
			},
		},
		"Hook without a branch": {
			DB:      &DBMock{},
			Prev:    urlHook,
			Hook:    branchlessFailedHook,
			Fetches: 1,
			Cores: []notification.Core{
				notification.NewDocumentHookNeedsAttentionNotification(
					urlHook.DocumentID.V,
					hook.TypeURLWatcher,
					null.String{},
					xid.ID{},
					processor.StatusUnreachableURL,
					urlHook.Settings,
				),
			},
		},
		"Hook that triggered": {
			DB:      &DBMock{},
			Prev:    urlHook,
			Hook:    triggeredHook,
			Fetches: 1,
			Cores: []notification.Core{
				notification.NewDocumentHookTriggeredNotification(
					urlHook.DocumentID.V,
					hook.TypeURLWatcher,
					null.String{},
					branchID,
					urlHook.Settings,
					nil,
				),
			},
		},
		"GitHub hook that triggered": {
			DB:      &DBMock{},
			Prev:    githubHook,
			Hook:    triggeredGithubHook,
			Summary: processor.GithubTrackingSummary{ChangedPaths: 2},
			Fetches: 1,
			Cores: []notification.Core{
				notification.NewDocumentHookTriggeredNotification(
					urlHook.DocumentID.V,
					hook.TypeGithubTracking,
					null.String{},
					branchID,
					githubHook.Settings,
					processor.GithubTrackingSummary{ChangedPaths: 2},
				),
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			pub := &fakePublisher{}

			man := newTestManager(t, c.DB, pub, nil)
			man.notifyTransition(t.Context(), c.Prev, c.Hook, c.Summary)

			assert.Len(t, c.DB.FetchDocumentMaintainersCalls(), c.Fetches)
			assert.Equal(t, c.Cores, pub.cores)
		})
	}
}

func Test_Manager_input(t *testing.T) {
	t.Parallel()

	man := newTestManager(t, &DBMock{}, &fakePublisher{}, nil)

	got := man.input("org-1")
	require.NotNil(t, got)

	// the deployment has neither integration, and the input says so the
	// way the processors ask.
	assert.Same(t, man.webchangeClient, got.ChangeDetection())

	_, err := got.Github(t.Context())
	testutil.AssertEqualError(t, github.ErrNotConfigured, err)
}
