package history

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/document"
	historyCore "github.com/oxynote/oxynote/server/core/internal/document/history"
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

func Test_Handler_FetchDocumentHistoryEntry(t *testing.T) {
	documentID, branchID, entryID := xid.New(), xid.New(), xid.New()
	at := time.Date(2026, 12, 18, 10, 5, 0, 0, time.UTC)

	doc := &document.Document{ID: documentID}

	entry := &historyCore.Entry{
		ID:           entryID,
		DocumentID:   documentID,
		BranchID:     branchID,
		DocumentName: "Runbook",
		Icon:         "book",
		Content: document.RootBlock{
			Type: document.BlockNodeDoc,
			Content: []document.Block{
				{Type: "paragraph", Text: "Restart the queue."},
			},
		},
		Hooks:         historyCore.Hooks{},
		LastUpdatedBy: null.StringFrom("u2"),
		CreatedAt:     at,
		UpdatedAt:     at.Add(10 * time.Minute),
	}

	fetchDoc := func(context.Context, xid.ID, string) (*document.Document, error) {
		return doc, nil
	}

	cc := map[string]struct {
		DB                              *DBMock
		NoSession                       bool
		OmitDoc                         bool
		OmitBranch                      bool
		OmitEntry                       bool
		RespCode                        int
		RespJSON                        string
		FetchDocumentByBranchID         int
		FetchDocumentBranchHistoryEntry int
	}{
		"No session in context": {
			DB:        &DBMock{},
			NoSession: true,
			RespCode:  http.StatusUnauthorized,
		},
		"Missing document ID parameter": {
			DB:       &DBMock{},
			OmitDoc:  true,
			RespCode: http.StatusNotFound,
		},
		"Missing branch ID parameter": {
			DB:         &DBMock{},
			OmitBranch: true,
			RespCode:   http.StatusNotFound,
		},
		"Missing history entry ID parameter": {
			DB:        &DBMock{},
			OmitEntry: true,
			RespCode:  http.StatusNotFound,
		},
		"Error returned by DB.FetchDocumentByBranchID": {
			DB: &DBMock{
				FetchDocumentByBranchIDFunc: func(context.Context, xid.ID, string) (*document.Document, error) {
					return nil, assert.AnError
				},
			},
			RespCode:                http.StatusInternalServerError,
			FetchDocumentByBranchID: 1,
		},
		"Branch of another document": {
			DB: &DBMock{
				FetchDocumentByBranchIDFunc: func(context.Context, xid.ID, string) (*document.Document, error) {
					return &document.Document{ID: xid.New()}, nil
				},
			},
			RespCode:                http.StatusNotFound,
			RespJSON:                `{"code":"document.branch_mismatch","message":"branch does not belong to the document"}`,
			FetchDocumentByBranchID: 1,
		},
		"Trimmed history entry": {
			DB: &DBMock{
				FetchDocumentByBranchIDFunc: fetchDoc,
				FetchDocumentBranchHistoryEntryFunc: func(context.Context, xid.ID, xid.ID, string) (*historyCore.Entry, error) {
					return nil, sql.ErrNoRows
				},
			},
			RespCode:                        http.StatusNotFound,
			FetchDocumentByBranchID:         1,
			FetchDocumentBranchHistoryEntry: 1,
		},
		"Error returned by DB.FetchDocumentBranchHistoryEntry": {
			DB: &DBMock{
				FetchDocumentByBranchIDFunc: fetchDoc,
				FetchDocumentBranchHistoryEntryFunc: func(context.Context, xid.ID, xid.ID, string) (*historyCore.Entry, error) {
					return nil, assert.AnError
				},
			},
			RespCode:                        http.StatusInternalServerError,
			FetchDocumentByBranchID:         1,
			FetchDocumentBranchHistoryEntry: 1,
		},
		"Successful fetch": {
			DB: &DBMock{
				FetchDocumentByBranchIDFunc: fetchDoc,
				FetchDocumentBranchHistoryEntryFunc: func(context.Context, xid.ID, xid.ID, string) (*historyCore.Entry, error) {
					return entry, nil
				},
			},
			RespCode: http.StatusOK,
			RespJSON: fmt.Sprintf(`{
				"id": %q,
				"documentId": %q,
				"branchId": %q,
				"documentName": "Runbook",
				"icon": "book",
				"content": {"type": "doc", "content": [{"type": "paragraph", "text": "Restart the queue."}]},
				"hooks": [],
				"lastUpdatedBy": "u2",
				"boundary": false,
				"createdAt": "2026-12-18T10:05:00Z",
				"updatedAt": "2026-12-18T10:15:00Z"
			}`, entryID, documentID, branchID),
			FetchDocumentByBranchID:         1,
			FetchDocumentBranchHistoryEntry: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			req := httptest.NewRequest(http.MethodGet, "http://test.com/", http.NoBody)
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

			if !c.OmitBranch {
				ctx = testutil.AddChiCtx(ctx, "branchId", branchID.String())
			}

			if !c.OmitEntry {
				ctx = testutil.AddChiCtx(ctx, "historyEntryId", entryID.String())
			}

			rec := httptest.NewRecorder()

			NewHandler(slog.New(slog.DiscardHandler), c.DB).FetchDocumentHistoryEntry(rec, req.WithContext(ctx))

			assert.Equal(t, c.RespCode, rec.Code)

			if c.RespJSON != "" {
				assert.JSONEq(t, c.RespJSON, rec.Body.String())
			}

			bb := c.DB.FetchDocumentByBranchIDCalls()
			require.Len(t, bb, c.FetchDocumentByBranchID)

			if c.FetchDocumentByBranchID > 0 {
				assert.Equal(t, branchID, bb[0].BranchID)
				assert.Equal(t, "org1", bb[0].OrganizationID)
			}

			ff := c.DB.FetchDocumentBranchHistoryEntryCalls()
			require.Len(t, ff, c.FetchDocumentBranchHistoryEntry)

			if c.FetchDocumentBranchHistoryEntry == 0 {
				return
			}

			assert.Equal(t, entryID, ff[0].ID)
			assert.Equal(t, branchID, ff[0].BranchID)
			assert.Equal(t, "org1", ff[0].OrganizationID)
		})
	}
}
