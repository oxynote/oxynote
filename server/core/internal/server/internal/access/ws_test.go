package access

import (
	"bytes"
	"context"
	"log/slog"
	"testing"

	accessCore "github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	"github.com/oxynote/wetsocks/wsserver"
	wsMock "github.com/oxynote/wetsocks/wsserver/_mock"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stubViewerDB returns a database in which only u1 can view a document.
func stubViewerDB() *DBMock {
	return &DBMock{
		FetchDocumentRulesFunc: func(context.Context, xid.ID, string) (accessCore.Rules, error) {
			return accessCore.Rules{
				Everyone: accessCore.RoleHidden,
				Grants: []accessCore.Grant{{
					Subject: accessCore.Subject{Type: accessCore.SubjectUser, ID: "u1"},
					Role:    accessCore.RoleViewer,
				}},
			}, nil
		},
	}
}

func Test_Handler_BindDocumentAccessChange(t *testing.T) {
	t.Parallel()

	topicCtx := func(orgID string, documentID xid.ID) context.Context {
		return wsserver.NewTopicParamsContext(
			auth.AddSessionToContext(t.Context(), auth.Session{
				UserID:               "u1",
				ActiveOrganizationID: orgID,
			}),
			map[string]string{"documentId": documentID.String()},
		)
	}

	hdl := &Handler{log: slog.New(slog.DiscardHandler), db: stubViewerDB()}
	tpc := &wsMock.Topic{}

	hdl.BindDocumentAccessChange(tpc)
	require.NotNil(t, hdl.documentAccess.changeCallback)

	hdl.documentAccess.changeCallback(t.Context(), "org1", _documentID)

	pubs := tpc.PublishManyCalls()
	require.Len(t, pubs, 1)
	assert.Equal(t, struct{}{}, pubs[0].Payload)

	assert.True(t, pubs[0].Filter(topicCtx("org1", _documentID), "topic"))
	assert.False(t, pubs[0].Filter(topicCtx("org1", xid.New()), "topic"))
	assert.False(t, pubs[0].Filter(topicCtx("org2", _documentID), "topic"))

	// a member the document is hidden from.
	hidden := wsserver.NewTopicParamsContext(
		auth.AddSessionToContext(t.Context(), auth.Session{
			UserID:               "u2",
			ActiveOrganizationID: "org1",
		}),
		map[string]string{"documentId": _documentID.String()},
	)
	assert.False(t, pubs[0].Filter(hidden, "topic"))
}

func Test_Handler_AnnounceDocumentAccessChange(t *testing.T) {
	t.Parallel()

	ids := []xid.ID{_documentID, xid.New()}

	cc := map[string]struct {
		FetchErr  error
		ResetErr  error
		Resets    int
		Published []xid.ID
		Log       string
	}{
		"Error returned by DB.FetchInheritingDocumentIDs": {
			FetchErr: assert.AnError,
			Log:      "cannot fetch the documents whose access changed",
		},
		"Error returned by ConnectionResetter.ResetConnections": {
			ResetErr:  assert.AnError,
			Resets:    1,
			Published: ids,
			Log:       "cannot reset document connections",
		},
		"Successful announcement": {
			Resets:    1,
			Published: ids,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var (
				buf       bytes.Buffer
				published []xid.ID
			)

			db := &DBMock{
				FetchInheritingDocumentIDsFunc: func(context.Context, xid.ID, string) ([]xid.ID, error) {
					return ids, c.FetchErr
				},
			}
			realtime := &ConnectionResetterMock{
				ResetConnectionsFunc: func(context.Context, []xid.ID, []string) error { return c.ResetErr },
			}

			hdl := &Handler{log: slog.New(slog.NewTextHandler(&buf, nil)), db: db, realtime: realtime}
			hdl.documentAccess.changeCallback = func(ctx context.Context, orgID string, documentID xid.ID) {
				assert.NoError(t, ctx.Err())
				assert.Equal(t, "org1", orgID)

				published = append(published, documentID)
			}

			// the request is gone, but the change is still announced.
			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			hdl.AnnounceDocumentAccessChange(ctx, "org1", _documentID)

			fetches := db.FetchInheritingDocumentIDsCalls()
			require.Len(t, fetches, 1)
			assert.NoError(t, fetches[0].Ctx.Err())
			assert.Equal(t, _documentID, fetches[0].ID)
			assert.Equal(t, "org1", fetches[0].OrganizationID)

			resets := realtime.ResetConnectionsCalls()
			require.Len(t, resets, c.Resets)

			for _, r := range resets {
				assert.NoError(t, r.Ctx.Err())
				assert.Equal(t, ids, r.DocumentIDs)
				assert.Empty(t, r.UserIDs)
			}

			assert.Equal(t, c.Published, published)

			if c.Log == "" {
				assert.Empty(t, buf.String())
				return
			}

			assert.Contains(t, buf.String(), c.Log)
		})
	}
}

func Test_Handler_NotifyDocumentAccessChange(t *testing.T) {
	t.Parallel()

	first, second, child, failing := xid.New(), xid.New(), xid.New(), xid.New()

	cc := map[string]struct {
		IDs       []xid.ID
		Fetches   int
		Published []xid.ID
		Log       string
	}{
		"No documents": {},
		// the child inherits from both, so it is announced once.
		"Inheriting documents announced once": {
			IDs:       []xid.ID{first, second},
			Fetches:   2,
			Published: []xid.ID{first, second, child},
		},
		"Error returned by DB.FetchInheritingDocumentIDs": {
			IDs:       []xid.ID{failing, second},
			Fetches:   2,
			Published: []xid.ID{second, child},
			Log:       "cannot fetch the documents whose access changed",
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer

			db := &DBMock{
				FetchInheritingDocumentIDsFunc: func(_ context.Context, id xid.ID, _ string) ([]xid.ID, error) {
					if id == failing {
						return nil, assert.AnError
					}

					return []xid.ID{id, child}, nil
				},
			}

			var published []xid.ID

			hdl := &Handler{log: slog.New(slog.NewTextHandler(&buf, nil)), db: db}

			hdl.documentAccess.changeCallback = func(ctx context.Context, orgID string, documentID xid.ID) {
				assert.NoError(t, ctx.Err())
				assert.Equal(t, "org1", orgID)

				published = append(published, documentID)
			}

			hdl.NotifyDocumentAccessChange(t.Context(), "org1", c.IDs...)

			ff := db.FetchInheritingDocumentIDsCalls()
			require.Len(t, ff, c.Fetches)

			for _, f := range ff {
				_, ok := f.Ctx.Deadline()
				assert.True(t, ok)
				assert.Equal(t, "org1", f.OrganizationID)
			}

			assert.ElementsMatch(t, c.Published, published)
			assert.Contains(t, buf.String(), c.Log)
		})
	}
}

func Test_Handler_publishDocumentAccessChange(t *testing.T) {
	t.Parallel()

	ids := []xid.ID{xid.New(), xid.New()}

	cc := map[string]struct {
		Bound     bool
		Published []xid.ID
	}{
		"No topic bound": {},
		"Bound topic announced": {
			Bound:     true,
			Published: ids,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var published []xid.ID

			hdl := &Handler{}

			if c.Bound {
				hdl.documentAccess.changeCallback = func(ctx context.Context, orgID string, documentID xid.ID) {
					_, ok := ctx.Deadline()
					assert.True(t, ok)
					assert.Equal(t, "org1", orgID)

					published = append(published, documentID)
				}
			}

			hdl.publishDocumentAccessChange(t.Context(), "org1", ids)

			assert.Equal(t, c.Published, published)
		})
	}
}

func Test_Handler_BindOrgAccessChange(t *testing.T) {
	t.Parallel()

	sessionCtx := func(orgID string) context.Context {
		return auth.AddSessionToContext(t.Context(), auth.Session{
			UserID:               "u1",
			ActiveOrganizationID: orgID,
		})
	}

	hdl := &Handler{}
	tpc := &wsMock.Topic{}

	hdl.BindOrgAccessChange(tpc)
	require.NotNil(t, hdl.orgAccess.changeCallback)

	hdl.orgAccess.changeCallback("org1")

	pubs := tpc.PublishManyCalls()
	require.Len(t, pubs, 1)
	assert.Equal(t, struct{}{}, pubs[0].Payload)

	assert.True(t, pubs[0].Filter(sessionCtx("org1"), "topic"))
	assert.False(t, pubs[0].Filter(sessionCtx("org2"), "topic"))
	assert.False(t, pubs[0].Filter(t.Context(), "topic"))
}

func Test_Handler_notifyOrgAccessChange(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Bound     bool
		Published []string
	}{
		"No topic bound": {},
		"Bound topic announced": {
			Bound:     true,
			Published: []string{"org1"},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var published []string

			hdl := &Handler{}

			if c.Bound {
				hdl.orgAccess.changeCallback = func(orgID string) {
					published = append(published, orgID)
				}
			}

			hdl.notifyOrgAccessChange("org1")

			assert.Equal(t, c.Published, published)
		})
	}
}
