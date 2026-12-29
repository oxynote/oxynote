package activity

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/internal/document"
	activityCore "github.com/oxynote/oxynote/server/core/internal/document/activity"
	"github.com/oxynote/oxynote/server/core/internal/org"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

func Test_NewHandler(t *testing.T) {
	t.Parallel()

	db := &DBMock{}

	hdl := NewHandler(slog.New(slog.DiscardHandler), db)
	require.NotNil(t, hdl)
	assert.NotNil(t, hdl.log)
	assert.Same(t, db, hdl.db)
}

func Test_Handler_FetchDocumentActivity(t *testing.T) {
	documentID, sourceID, entryID := xid.New(), xid.New(), xid.New()
	at := time.Date(2026, 11, 27, 10, 14, 3, 0, time.UTC)
	cursor := activityCore.Cursor{CreatedAt: at, ID: entryID}
	cursorText := "1795774443000000:" + entryID.String()

	// stubPage returns one page whose only entry has the data.
	stubPage := func(tp activityCore.Type, data func() any) func(context.Context, xid.ID, string, activityCore.Query) (activityCore.Page, error) {
		return func(context.Context, xid.ID, string, activityCore.Query) (activityCore.Page, error) {
			return activityCore.Page{
				Entries: []activityCore.Entry{{
					ID:        entryID,
					Type:      tp,
					Actor:     document.UserActor("u2"),
					Data:      data(),
					CreatedAt: at,
					UpdatedAt: at,
				}},
				Next: null.ValueFrom(cursor),
			}, nil
		}
	}

	duplicated := func() any {
		return &activityCore.DocumentDuplicated{
			Source: null.ValueFrom(activityCore.DocumentRef{ID: sourceID, Name: "Runbook"}),
		}
	}

	// respPage returns the page as it is sent.
	respPage := func(tp activityCore.Type, data string) string {
		return fmt.Sprintf(`{
			"entries": [{
				"id": %[1]q,
				"type": %[2]q,
				"actor": {"kind": "user", "userId": "u2"},
				"branch": null,
				"data": %[3]s,
				"createdAt": "2026-11-27T10:14:03Z",
				"updatedAt": "2026-11-27T10:14:03Z"
			}],
			"next": %[4]q
		}`, entryID, tp, data, cursorText)
	}

	cc := map[string]struct {
		DB        *DBMock
		NoSession bool
		Query     string
		OmitDoc   bool
		RespCode  int
		RespJSON  string
		Fetched   int
		Qr        activityCore.Query
	}{
		"No session in context": {
			DB:        &DBMock{},
			NoSession: true,
			RespCode:  http.StatusUnauthorized,
		},
		"Invalid form": {
			DB:       &DBMock{},
			Query:    "?limit=many",
			RespCode: http.StatusBadRequest,
			RespJSON: `{"code":"request.invalid_form","message":"invalid form data"}`,
		},
		"Unknown category": {
			DB:       &DBMock{},
			Query:    "?category=edit",
			RespCode: http.StatusBadRequest,
			RespJSON: `{"code":"activity.invalid_category","message":"invalid category"}`,
		},
		"Missing document ID parameter": {
			DB:       &DBMock{},
			OmitDoc:  true,
			RespCode: http.StatusNotFound,
		},
		"Error returned by DB.FetchDocumentActivity": {
			DB: &DBMock{
				FetchDocumentActivityFunc: func(context.Context, xid.ID, string, activityCore.Query) (activityCore.Page, error) {
					return activityCore.Page{}, assert.AnError
				},
			},
			RespCode: http.StatusInternalServerError,
			Fetched:  1,
		},
		"Error returned by DB.FetchAccessIndex": {
			DB: &DBMock{
				FetchDocumentActivityFunc: stubPage(activityCore.TypeDocumentDuplicated, duplicated),
				FetchAccessIndexFunc: func(context.Context, string) (access.Index, error) {
					return access.Index{}, assert.AnError
				},
			},
			RespCode: http.StatusInternalServerError,
			Fetched:  1,
		},
		"Document the user cannot view": {
			DB: &DBMock{
				FetchDocumentActivityFunc: stubPage(activityCore.TypeDocumentDuplicated, duplicated),
			},
			RespCode: http.StatusOK,
			RespJSON: respPage(activityCore.TypeDocumentDuplicated, `{"source": null}`),
			Fetched:  1,
		},
		"Document the user can view": {
			DB: &DBMock{
				FetchDocumentActivityFunc: stubPage(activityCore.TypeDocumentDuplicated, duplicated),
				// an owner can view every document of the index.
				FetchOrganizationMemberRoleFunc: func(context.Context, string, string) (org.Role, error) {
					return org.RoleOwner, nil
				},
				FetchAccessIndexFunc: func(context.Context, string) (access.Index, error) {
					return access.Index{Parents: map[xid.ID]null.Value[xid.ID]{sourceID: {}}}, nil
				},
			},
			RespCode: http.StatusOK,
			RespJSON: respPage(
				activityCore.TypeDocumentDuplicated,
				fmt.Sprintf(`{"source": {"id": %q, "name": "Runbook"}}`, sourceID),
			),
			Fetched: 1,
		},
		"Every filter": {
			DB: &DBMock{
				FetchDocumentActivityFunc: stubPage(activityCore.TypeDocumentCreated, func() any { return &activityCore.NoData{} }),
			},
			Query: "?category=comment&category=review&actorKind=mcp&actorKind=assistant&commentStatus=open&commentStatus=detached&sort=oldest" +
				"&cursor=" + cursorText + "&limit=1" +
				"&branchId=" + sourceID.String() + "&branchId=" + entryID.String() + "&userId=u2&userId=u3&commentId=" + documentID.String() +
				"&from=2026-11-01T00:00:00Z&to=2026-11-02T00:00:00Z",
			RespCode: http.StatusOK,
			RespJSON: respPage(activityCore.TypeDocumentCreated, `{}`),
			Fetched:  1,
			Qr: activityCore.Query{
				Categories:      []activityCore.Category{activityCore.CategoryComment, activityCore.CategoryReview},
				ActorKinds:      []document.ActorKind{document.ActorKindMCP, document.ActorKindAssistant},
				CommentStatuses: []activityCore.CommentStatus{activityCore.CommentStatusOpen, activityCore.CommentStatusDetached},
				Sort:            activityCore.SortOldest,
				Cursor:          cursor,
				Limit:           1,
				BranchIDs:       []xid.ID{sourceID, entryID},
				UserIDs:         []string{"u2", "u3"},
				CommentID:       documentID,
				From:            time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC),
				To:              time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC),
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			req := httptest.NewRequest(http.MethodGet, "http://test.com/"+c.Query, http.NoBody)
			ctx := req.Context()

			if !c.NoSession {
				ctx = auth.AddSessionToContext(ctx, auth.Session{
					UserID:               "u1",
					ActiveOrganizationID: "org1",
				})
			}

			if !c.OmitDoc {
				ctx = testutil.AddChiCtx(ctx, "documentId", documentID.String())
			}

			rec := httptest.NewRecorder()

			NewHandler(slog.New(slog.DiscardHandler), c.DB).FetchDocumentActivity(rec, req.WithContext(ctx))

			assert.Equal(t, c.RespCode, rec.Code)

			if c.RespJSON != "" {
				assert.JSONEq(t, c.RespJSON, rec.Body.String())
			}

			ff := c.DB.FetchDocumentActivityCalls()
			require.Len(t, ff, c.Fetched)

			if c.Fetched == 0 {
				return
			}

			assert.Equal(t, documentID, ff[0].DocumentID)
			assert.Equal(t, "org1", ff[0].OrganizationID)
			assert.Equal(t, c.Qr, ff[0].Qr)
		})
	}
}
