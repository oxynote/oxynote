package document

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"testing"

	"github.com/oxynote/oxynote/server/core/internal/access"
	documentCore "github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/org"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	"github.com/oxynote/wetsocks/wsserver"
	wsMock "github.com/oxynote/wetsocks/wsserver/_mock"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// docTopicCtx returns a subscriber context for the given document topic.
func docTopicCtx(orgID string, documentID xid.ID) context.Context {
	return wsserver.NewTopicParamsContext(
		auth.AddSessionToContext(context.Background(), auth.Session{
			UserID:               "u1",
			ActiveOrganizationID: orgID,
		}),
		map[string]string{"documentId": documentID.String()},
	)
}

func Test_Handler_BindTreeChange(t *testing.T) {
	t.Parallel()

	hdl := &Handler{}
	tpc := &wsMock.Topic{}

	hdl.BindTreeChange(tpc)
	require.NotNil(t, hdl.tree.changeCallback)
}

func Test_Handler_NotifyTreeChange(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Bound     bool
		Published int
	}{
		"Unbound handler publishes nothing": {},
		"Bound handler publishes the change": {
			Bound:     true,
			Published: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			hdl := &Handler{}
			tpc := &wsMock.Topic{}

			if c.Bound {
				hdl.BindTreeChange(tpc)
			}

			hdl.NotifyTreeChange("org1")

			// a later bind must not replay the dropped change.
			if !c.Bound {
				hdl.BindTreeChange(tpc)
			}

			pubs := tpc.PublishManyCalls()
			require.Len(t, pubs, c.Published)

			if c.Published == 0 {
				return
			}

			assert.Equal(t, struct{}{}, pubs[0].Payload)

			ctx := auth.AddSessionToContext(t.Context(), auth.Session{
				UserID:               "u1",
				ActiveOrganizationID: "org1",
			})

			assert.True(t, pubs[0].Filter(ctx, "topic"))
			assert.False(t, pubs[0].Filter(t.Context(), "topic"))
		})
	}
}

// stubViewerCheck lets only u1 view every document.
func stubViewerCheck(context.Context, string, xid.ID) (func(string) (bool, error), error) {
	return func(userID string) (bool, error) {
		return userID == "u1", nil
	}, nil
}

func Test_Handler_BindReviewersChange(t *testing.T) {
	t.Parallel()

	hdl := &Handler{
		log:    slog.New(slog.DiscardHandler),
		access: &AccessManagerMock{NewViewerCheckFunc: stubViewerCheck},
	}

	tpc := &wsMock.Topic{}

	hdl.BindReviewersChange(tpc)
	require.NotNil(t, hdl.reviewers.changeCallback)

	hdl.reviewers.changeCallback("org1", _documentID)

	pubs := tpc.PublishManyCalls()
	require.Len(t, pubs, 1)
	assert.Equal(t, struct{}{}, pubs[0].Payload)

	assert.True(t, pubs[0].Filter(docTopicCtx("org1", _documentID), "topic"))
	assert.False(t, pubs[0].Filter(docTopicCtx("org1", xid.New()), "topic"))
	assert.False(t, pubs[0].Filter(docTopicCtx("org2", _documentID), "topic"))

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

func Test_Handler_BindMetadataChange(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		DB                      *DBMock
		Access                  *AccessManagerMock
		Published               int
		FetchDocumentBranches   int
		FetchDocumentByBranchID int
		Viewer                  bool
		Log                     string
	}{
		"Error returned by AccessManager.FetchDocumentRole": {
			DB: &DBMock{},
			Access: &AccessManagerMock{
				FetchDocumentRoleFunc: func(context.Context, string, string, xid.ID) (access.Role, error) {
					return "", assert.AnError
				},
			},
			Log: "cannot fetch document role",
		},
		"Unknown document": {
			DB: &DBMock{},
			Access: &AccessManagerMock{
				FetchDocumentRoleFunc: func(context.Context, string, string, xid.ID) (access.Role, error) {
					return "", sql.ErrNoRows
				},
			},
		},
		"Subscriber no longer a member": {
			DB: &DBMock{},
			Access: &AccessManagerMock{
				FetchDocumentRoleFunc: func(context.Context, string, string, xid.ID) (access.Role, error) {
					return "", org.ErrForbidden
				},
			},
		},
		"Subscriber the document is hidden from": {
			DB: &DBMock{},
			Access: &AccessManagerMock{
				FetchDocumentRoleFunc: stubDocumentRole(access.RoleHidden),
			},
		},
		"Error returned by DB.FetchDocumentBranches": {
			DB: &DBMock{
				FetchDocumentBranchesFunc: func(context.Context, xid.ID, string) ([]documentCore.BranchSummary, error) {
					return nil, errors.New("boom")
				},
			},
			FetchDocumentBranches: 1,
			Viewer:                true,
		},
		"Error returned by DB.FetchDocumentByBranchID skips the branch": {
			DB: &DBMock{
				FetchDocumentBranchesFunc: func(context.Context, xid.ID, string) ([]documentCore.BranchSummary, error) {
					return []documentCore.BranchSummary{{BranchID: _branchID}, {BranchID: _branchID2}}, nil
				},
				FetchDocumentByBranchIDFunc: func(_ context.Context, branchID xid.ID, _ string) (*documentCore.Document, error) {
					if branchID == _branchID {
						return nil, errors.New("boom")
					}

					return storedDoc(), nil
				},
			},
			Published:               1,
			FetchDocumentBranches:   1,
			FetchDocumentByBranchID: 2,
			Viewer:                  true,
		},
		"Initial state sync publishes each branch": {
			DB: &DBMock{
				FetchDocumentBranchesFunc: func(context.Context, xid.ID, string) ([]documentCore.BranchSummary, error) {
					return []documentCore.BranchSummary{{BranchID: _branchID}, {BranchID: _branchID2}}, nil
				},
				FetchDocumentByBranchIDFunc: func(context.Context, xid.ID, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Published:               2,
			FetchDocumentBranches:   1,
			FetchDocumentByBranchID: 2,
			Viewer:                  true,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer

			am := c.Access
			if am == nil {
				am = &AccessManagerMock{
					FetchDocumentRoleFunc: stubDocumentRole(access.RoleViewer),
				}
			}

			// the subscriber passes the publish filter only as a viewer.
			am.NewViewerCheckFunc = func(context.Context, string, xid.ID) (func(string) (bool, error), error) {
				return func(string) (bool, error) {
					return c.Viewer, nil
				}, nil
			}

			hdl := &Handler{
				log:    slog.New(slog.NewTextHandler(&buf, nil)),
				db:     c.DB,
				access: am,
			}

			// deliver the OnSub callback immediately with a subscriber
			// context for the tested document.
			tpc := &wsMock.Topic{
				OnSubFunc: func(fn func(context.Context)) {
					fn(docTopicCtx("org1", _documentID))
				},
			}

			hdl.BindMetadataChange(tpc)
			require.NotNil(t, hdl.metadata.changeCallback)

			assert.Len(t, tpc.OnSubCalls(), 1)

			rr := am.FetchDocumentRoleCalls()
			require.Len(t, rr, 1)
			assert.Equal(t, "u1", rr[0].UserID)
			assert.Equal(t, "org1", rr[0].OrganizationID)
			assert.Equal(t, _documentID, rr[0].DocumentID)

			if c.Log == "" {
				assert.NotContains(t, buf.String(), "cannot fetch document role")
			} else {
				assert.Contains(t, buf.String(), c.Log)
			}

			assert.Len(t, c.DB.FetchDocumentBranchesCalls(), c.FetchDocumentBranches)
			assert.Len(t, c.DB.FetchDocumentByBranchIDCalls(), c.FetchDocumentByBranchID)
			assert.Len(t, tpc.PublishOneCalls(), c.Published)

			if c.Published > 0 {
				meta, ok := tpc.PublishOneCalls()[0].Payload.(BranchMetadata)
				require.True(t, ok)
				assert.Equal(t, _branchID, meta.BranchID)
				assert.Equal(t, "Doc", meta.DocumentName)
			}

			// a metadata change publishes to matching subscribers only.
			hdl.metadata.changeCallback("org1", *storedDoc())

			pubs := tpc.PublishManyCalls()
			require.Len(t, pubs, 1)

			meta, ok := pubs[0].Payload.(BranchMetadata)
			require.True(t, ok)
			assert.Equal(t, _branchID, meta.BranchID)

			assert.Equal(t, c.Viewer, pubs[0].Filter(docTopicCtx("org1", _documentID), "topic"))
			assert.False(t, pubs[0].Filter(docTopicCtx("org1", xid.New()), "topic"))
			assert.False(t, pubs[0].Filter(docTopicCtx("org2", _documentID), "topic"))
		})
	}
}
