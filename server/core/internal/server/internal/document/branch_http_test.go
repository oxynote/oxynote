package document

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/guregu/null/v5"
	documentCore "github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	commentCore "github.com/oxynote/oxynote/server/core/internal/document/comment"
	"github.com/oxynote/oxynote/server/core/internal/search"
	"github.com/oxynote/oxynote/server/core/pkg/sqlutil"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// assertBranchRead checks that every recorded read names the tested
// document and branch.
func assertBranchRead(t *testing.T, calls []struct {
	Ctx      context.Context
	DocID    xid.ID
	BranchID xid.ID
},
) {
	t.Helper()

	for _, f := range calls {
		assert.Equal(t, _documentID, f.DocID)
		assert.Equal(t, _branchID, f.BranchID)
	}
}

func Test_Handler_FetchDocumentBranchesUnsafe(t *testing.T) {
	cc := map[string]struct {
		DB                          *DBMock
		OmitDoc                     bool
		RespCode                    int
		FetchDocumentBranchesUnsafe int
	}{
		"Missing document ID parameter": {
			DB:       &DBMock{},
			OmitDoc:  true,
			RespCode: http.StatusNotFound,
		},
		"Error returned by DB.FetchDocumentBranchesUnsafe": {
			DB: &DBMock{
				FetchDocumentBranchesUnsafeFunc: func(context.Context, xid.ID) ([]documentCore.BranchSummary, error) {
					return nil, errors.New("boom")
				},
			},
			RespCode:                    http.StatusInternalServerError,
			FetchDocumentBranchesUnsafe: 1,
		},
		"Successful fetch without a session": {
			DB: &DBMock{
				FetchDocumentBranchesUnsafeFunc: func(context.Context, xid.ID) ([]documentCore.BranchSummary, error) {
					return []documentCore.BranchSummary{{BranchID: _branchID}}, nil
				},
			},
			RespCode:                    http.StatusOK,
			FetchDocumentBranchesUnsafe: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			hdl, _ := newTestHandler(c.DB, &fakePublisher{})

			rec := httptest.NewRecorder()

			// the unsafe endpoints are session-free by design.
			hdl.FetchDocumentBranchesUnsafe(rec, newRequest(http.MethodGet, "", true, c.OmitDoc, true))

			assert.Equal(t, c.RespCode, rec.Code)
			assert.Len(t, c.DB.FetchDocumentBranchesUnsafeCalls(), c.FetchDocumentBranchesUnsafe)

			if c.RespCode == http.StatusOK {
				assert.Contains(t, rec.Body.String(), _branchID.String())
			}
		})
	}
}

func Test_Handler_FetchDocumentBranchByIDUnsafe(t *testing.T) {
	cc := map[string]struct {
		DB                        *DBMock
		OmitDoc                   bool
		OmitBranch                bool
		RespCode                  int
		FetchDocumentBranchUnsafe int
	}{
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
		"Branch belongs to another document": {
			DB: &DBMock{
				FetchDocumentBranchUnsafeFunc: func(context.Context, xid.ID, xid.ID) (*documentCore.Document, error) {
					return nil, sql.ErrNoRows
				},
			},
			RespCode:                  http.StatusNotFound,
			FetchDocumentBranchUnsafe: 1,
		},
		"Error returned by DB.FetchDocumentBranchUnsafe": {
			DB: &DBMock{
				FetchDocumentBranchUnsafeFunc: func(context.Context, xid.ID, xid.ID) (*documentCore.Document, error) {
					return nil, errors.New("boom")
				},
			},
			RespCode:                  http.StatusInternalServerError,
			FetchDocumentBranchUnsafe: 1,
		},
		"Successful fetch without a session": {
			DB: &DBMock{
				FetchDocumentBranchUnsafeFunc: func(context.Context, xid.ID, xid.ID) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			RespCode:                  http.StatusOK,
			FetchDocumentBranchUnsafe: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			hdl, _ := newTestHandler(c.DB, &fakePublisher{})

			rec := httptest.NewRecorder()

			hdl.FetchDocumentBranchByIDUnsafe(rec, newRequest(http.MethodGet, "", true, c.OmitDoc, c.OmitBranch))

			assert.Equal(t, c.RespCode, rec.Code)
			assert.Len(t, c.DB.FetchDocumentBranchUnsafeCalls(), c.FetchDocumentBranchUnsafe)

			assertBranchRead(t, c.DB.FetchDocumentBranchUnsafeCalls())

			if c.RespCode == http.StatusOK {
				assert.Contains(t, rec.Body.String(), _documentID.String())
			}
		})
	}
}

// lostEdit is one write of the edit that took comments out of the branch.
// It is a clearing write when Lost is false.
type lostEdit struct {
	IDs  []string
	Lost bool
}

// assertLostEdits checks the writes of the lost edits in order.
func assertLostEdits(t *testing.T, tx *TxMock, exp []lostEdit) {
	t.Helper()

	ll := tx.UpdateDocumentCommentsLostEditCalls()
	require.Len(t, ll, len(exp))

	for i, le := range exp {
		assert.Equal(t, le.IDs, ll[i].Ids)
		assert.Equal(t, le.Lost, ll[i].Le.Valid)
	}
}

func Test_Handler_UpdateDocumentBranchByIDUnsafe(t *testing.T) {
	validBody := `{"name":"Renamed","authors":["u1","u9"],"editors":[{"userId":"u1","kind":"user"},{"userId":"u9","kind":"mcp","clientId":"c1"}],"renamer":{"userId":"u9","kind":"mcp","clientId":"c1"},"icon":"mingcute:file-code-fill","iconChanger":{"userId":"u1","kind":"user"}}`
	editBody := `{"name":"Doc","content":{"type":"doc","content":[{"type":"paragraph"}]},"authors":["u1","u9"],"editors":[{"userId":"u1","kind":"user"},{"userId":"u9","kind":"mcp","clientId":"c1"}]}`

	// stubText serves the stored document holding one line of text.
	stubText := func(marks ...documentCore.Mark) func(context.Context, xid.ID, xid.ID) (*documentCore.Document, error) {
		return func(context.Context, xid.ID, xid.ID) (*documentCore.Document, error) {
			doc := storedDoc()
			doc.Content = documentCore.RootBlock{
				Type: documentCore.BlockNodeDoc,
				Content: []documentCore.Block{{
					Type:    documentCore.BlockNodeParagraph,
					Content: []documentCore.Block{{Type: documentCore.BlockNodeText, Text: "hi", Marks: marks}},
				}},
			}

			return doc, nil
		}
	}

	commented := documentCore.Mark{Type: "comment", Attrs: map[string]any{"commentId": "c1"}}

	cc := map[string]struct {
		DB         *DBMock
		Tx         *TxMock
		Queue      *SearchQueueMock
		BeginErr   error
		OmitDoc    bool
		OmitBranch bool
		Body       string
		RespCode   int
		Committed  int
		Metadata   int
		SearchJobs int
		// CommentChecks is how many comment checks the persist schedules.
		CommentChecks int
		CheckErr      error
		BranchID      xid.ID
		// History is how many history entries the persist records.
		History int
		// HistoryBy is who the recorded entry is credited to.
		HistoryBy                 null.String
		FetchDocumentBranchUnsafe int
		BeginTx                   int
		UpdateDocument            int
		Rollback                  int
		// Edits is how many times the persist asks for a content edit.
		Edits int
		// Editors is who the content edit is credited to.
		Editors []documentCore.Actor
		// Changes is how many times the persist records a rename or an
		// icon change.
		Changes int
		// LostEdits holds the comments the persist took out of the branch
		// or put back.
		LostEdits []lostEdit
	}{
		"Unchanged persist writes no history entry": {
			DB: &DBMock{
				FetchDocumentBranchUnsafeFunc: func(context.Context, xid.ID, xid.ID) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx:                        &TxMock{},
			Body:                      `{"name":"Doc","authors":["u1","u9"],"editors":[{"userId":"u1","kind":"user"},{"userId":"u9","kind":"mcp","clientId":"c1"}]}`,
			RespCode:                  http.StatusOK,
			Committed:                 1,
			Metadata:                  1,
			SearchJobs:                1,
			FetchDocumentBranchUnsafe: 1,
			BeginTx:                   1,
			UpdateDocument:            1,
			Edits:                     1,
			Rollback:                  1,
		},
		"Error returned by Tx.RecordDocumentBranchHistoryEntry": {
			DB: &DBMock{
				FetchDocumentBranchUnsafeFunc: func(context.Context, xid.ID, xid.ID) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx: &TxMock{
				RecordDocumentBranchHistoryEntryFunc: func(context.Context, xid.ID, string, null.String, bool) (xid.ID, error) {
					return xid.ID{}, errors.New("boom")
				},
			},
			Body:                      validBody,
			RespCode:                  http.StatusInternalServerError,
			History:                   1,
			HistoryBy:                 null.StringFrom("u9"),
			FetchDocumentBranchUnsafe: 1,
			BeginTx:                   1,
			UpdateDocument:            1,
			Rollback:                  1,
		},
		"System write records an unattributed entry": {
			DB: &DBMock{
				FetchDocumentBranchUnsafeFunc: func(context.Context, xid.ID, xid.ID) (*documentCore.Document, error) {
					doc := storedDoc()
					doc.LastUpdatedBy = null.StringFrom("u5")

					return doc, nil
				},
			},
			Tx:                        &TxMock{},
			Body:                      `{"name":"Renamed","system":true}`,
			RespCode:                  http.StatusOK,
			Committed:                 1,
			Metadata:                  1,
			SearchJobs:                1,
			History:                   1,
			FetchDocumentBranchUnsafe: 1,
			BeginTx:                   1,
			UpdateDocument:            1,
			Edits:                     1,
			Rollback:                  1,
		},
		"Edit naming no authors records an unattributed entry": {
			DB: &DBMock{
				FetchDocumentBranchUnsafeFunc: func(context.Context, xid.ID, xid.ID) (*documentCore.Document, error) {
					doc := storedDoc()
					doc.LastUpdatedBy = null.StringFrom("u5")

					return doc, nil
				},
			},
			Tx:                        &TxMock{},
			Body:                      `{"name":"Renamed"}`,
			RespCode:                  http.StatusOK,
			Committed:                 1,
			Metadata:                  1,
			SearchJobs:                1,
			History:                   1,
			FetchDocumentBranchUnsafe: 1,
			BeginTx:                   1,
			UpdateDocument:            1,
			Edits:                     1,
			Rollback:                  1,
		},
		"Edit is credited to each editor": {
			DB: &DBMock{
				FetchDocumentBranchUnsafeFunc: func(context.Context, xid.ID, xid.ID) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx: &TxMock{
				RecordDocumentBranchHistoryEntryFunc: func(context.Context, xid.ID, string, null.String, bool) (xid.ID, error) {
					return _historyEntryID, nil
				},
			},
			Body:                      editBody,
			RespCode:                  http.StatusOK,
			Committed:                 1,
			Metadata:                  1,
			SearchJobs:                1,
			History:                   1,
			HistoryBy:                 null.StringFrom("u9"),
			FetchDocumentBranchUnsafe: 1,
			BeginTx:                   1,
			UpdateDocument:            1,
			Edits:                     1,
			Editors:                   []documentCore.Actor{documentCore.UserActor("u1"), documentCore.MCPActor("u9", "c1")},
			Rollback:                  1,
			CommentChecks:             1,
		},
		"Error returned by CommentManager.ScheduleCheck": {
			DB: &DBMock{FetchDocumentBranchUnsafeFunc: stubText()},
			Tx: &TxMock{
				RecordDocumentBranchHistoryEntryFunc: func(context.Context, xid.ID, string, null.String, bool) (xid.ID, error) {
					return _historyEntryID, nil
				},
			},
			Body:                      editBody,
			RespCode:                  http.StatusInternalServerError,
			SearchJobs:                1,
			History:                   1,
			HistoryBy:                 null.StringFrom("u9"),
			FetchDocumentBranchUnsafe: 1,
			BeginTx:                   1,
			UpdateDocument:            1,
			Edits:                     1,
			Editors:                   []documentCore.Actor{documentCore.UserActor("u1"), documentCore.MCPActor("u9", "c1")},
			Rollback:                  1,
			CommentChecks:             1,
			CheckErr:                  assert.AnError,
		},
		"Comment mark alone is no edit": {
			DB:                        &DBMock{FetchDocumentBranchUnsafeFunc: stubText()},
			Tx:                        &TxMock{},
			Body:                      `{"name":"Doc","content":{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"hi","marks":[{"type":"comment","attrs":{"commentId":"c1"}}]}]}]},"authors":["u1","u9"],"editors":[{"userId":"u1","kind":"user"},{"userId":"u9","kind":"mcp","clientId":"c1"}]}`,
			RespCode:                  http.StatusOK,
			Committed:                 1,
			Metadata:                  1,
			SearchJobs:                1,
			History:                   1,
			HistoryBy:                 null.StringFrom("u9"),
			FetchDocumentBranchUnsafe: 1,
			BeginTx:                   1,
			UpdateDocument:            1,
			Edits:                     1,
			Rollback:                  1,
			CommentChecks:             1,
			LostEdits:                 []lostEdit{{IDs: []string{"c1"}}},
		},
		"Comment on part of the text is no edit": {
			DB:                        &DBMock{FetchDocumentBranchUnsafeFunc: stubText()},
			Tx:                        &TxMock{},
			Body:                      `{"name":"Doc","content":{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"h"},{"type":"text","text":"i","marks":[{"type":"comment","attrs":{"commentId":"c1"}}]}]}]},"authors":["u1","u9"],"editors":[{"userId":"u1","kind":"user"},{"userId":"u9","kind":"mcp","clientId":"c1"}]}`,
			RespCode:                  http.StatusOK,
			Committed:                 1,
			Metadata:                  1,
			SearchJobs:                1,
			History:                   1,
			HistoryBy:                 null.StringFrom("u9"),
			FetchDocumentBranchUnsafe: 1,
			BeginTx:                   1,
			UpdateDocument:            1,
			Edits:                     1,
			Rollback:                  1,
			CommentChecks:             1,
			LostEdits:                 []lostEdit{{IDs: []string{"c1"}}},
		},
		"Error returned by Tx.RecordDocumentContentEdit": {
			DB: &DBMock{
				FetchDocumentBranchUnsafeFunc: func(context.Context, xid.ID, xid.ID) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx: &TxMock{
				RecordDocumentBranchHistoryEntryFunc: func(context.Context, xid.ID, string, null.String, bool) (xid.ID, error) {
					return _historyEntryID, nil
				},
				RecordDocumentContentEditFunc: func(context.Context, documentCore.Document, xid.ID, []documentCore.Actor) (null.Value[xid.ID], error) {
					return null.Value[xid.ID]{}, errors.New("boom")
				},
			},
			Body:                      editBody,
			RespCode:                  http.StatusInternalServerError,
			History:                   1,
			HistoryBy:                 null.StringFrom("u9"),
			FetchDocumentBranchUnsafe: 1,
			BeginTx:                   1,
			UpdateDocument:            1,
			Edits:                     1,
			Editors:                   []documentCore.Actor{documentCore.UserActor("u1"), documentCore.MCPActor("u9", "c1")},
			Rollback:                  1,
		},
		"Error returned by Tx.RecordDocumentValueChange": {
			DB: &DBMock{
				FetchDocumentBranchUnsafeFunc: func(context.Context, xid.ID, xid.ID) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx: &TxMock{
				RecordDocumentValueChangeFunc: func(context.Context, activity.Entry) error {
					return errors.New("boom")
				},
			},
			Body:                      validBody,
			RespCode:                  http.StatusInternalServerError,
			History:                   1,
			HistoryBy:                 null.StringFrom("u9"),
			FetchDocumentBranchUnsafe: 1,
			BeginTx:                   1,
			UpdateDocument:            1,
			Edits:                     1,
			Changes:                   1,
			Rollback:                  1,
		},
		"Persist that takes a comment out": {
			DB: &DBMock{FetchDocumentBranchUnsafeFunc: stubText(commented)},
			Tx: &TxMock{
				RecordDocumentBranchHistoryEntryFunc: func(context.Context, xid.ID, string, null.String, bool) (xid.ID, error) {
					return _historyEntryID, nil
				},
			},
			Body:                      editBody,
			RespCode:                  http.StatusOK,
			Committed:                 1,
			Metadata:                  1,
			SearchJobs:                1,
			History:                   1,
			HistoryBy:                 null.StringFrom("u9"),
			FetchDocumentBranchUnsafe: 1,
			BeginTx:                   1,
			UpdateDocument:            1,
			Edits:                     1,
			Editors:                   []documentCore.Actor{documentCore.UserActor("u1"), documentCore.MCPActor("u9", "c1")},
			Rollback:                  1,
			CommentChecks:             1,
			LostEdits:                 []lostEdit{{IDs: []string{"c1"}, Lost: true}},
		},
		"Error returned by Tx.UpdateDocumentCommentsLostEdit": {
			DB: &DBMock{FetchDocumentBranchUnsafeFunc: stubText(commented)},
			Tx: &TxMock{
				RecordDocumentBranchHistoryEntryFunc: func(context.Context, xid.ID, string, null.String, bool) (xid.ID, error) {
					return _historyEntryID, nil
				},
				UpdateDocumentCommentsLostEditFunc: func(context.Context, []string, xid.ID, string, null.Value[commentCore.LostEdit]) error {
					return errors.New("boom")
				},
			},
			Body:                      editBody,
			RespCode:                  http.StatusInternalServerError,
			SearchJobs:                1,
			History:                   1,
			HistoryBy:                 null.StringFrom("u9"),
			FetchDocumentBranchUnsafe: 1,
			BeginTx:                   1,
			UpdateDocument:            1,
			Edits:                     1,
			Editors:                   []documentCore.Actor{documentCore.UserActor("u1"), documentCore.MCPActor("u9", "c1")},
			Rollback:                  1,
			LostEdits:                 []lostEdit{{IDs: []string{"c1"}, Lost: true}},
		},
		"Missing document ID parameter": {
			DB:       &DBMock{},
			Tx:       &TxMock{},
			OmitDoc:  true,
			Body:     validBody,
			RespCode: http.StatusNotFound,
		},
		"Missing branch ID parameter": {
			DB:         &DBMock{},
			Tx:         &TxMock{},
			OmitBranch: true,
			Body:       validBody,
			RespCode:   http.StatusNotFound,
		},
		"Branch belongs to another document": {
			DB: &DBMock{
				FetchDocumentBranchUnsafeFunc: func(context.Context, xid.ID, xid.ID) (*documentCore.Document, error) {
					return nil, sql.ErrNoRows
				},
			},
			Tx:                        &TxMock{},
			Body:                      validBody,
			RespCode:                  http.StatusNotFound,
			FetchDocumentBranchUnsafe: 1,
		},
		"Error returned by DB.FetchDocumentBranchUnsafe": {
			DB: &DBMock{
				FetchDocumentBranchUnsafeFunc: func(context.Context, xid.ID, xid.ID) (*documentCore.Document, error) {
					return nil, errors.New("boom")
				},
			},
			Tx:                        &TxMock{},
			Body:                      validBody,
			RespCode:                  http.StatusInternalServerError,
			FetchDocumentBranchUnsafe: 1,
		},
		"Invalid JSON body": {
			DB: &DBMock{
				FetchDocumentBranchUnsafeFunc: func(context.Context, xid.ID, xid.ID) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx:                        &TxMock{},
			Body:                      "{",
			RespCode:                  http.StatusBadRequest,
			FetchDocumentBranchUnsafe: 1,
		},
		"Protected document rejects a user update": {
			DB: &DBMock{
				FetchDocumentBranchUnsafeFunc: func(context.Context, xid.ID, xid.ID) (*documentCore.Document, error) {
					doc := storedDoc()
					doc.Protected = true

					return doc, nil
				},
			},
			Tx:                        &TxMock{},
			Body:                      validBody,
			RespCode:                  http.StatusForbidden,
			FetchDocumentBranchUnsafe: 1,
		},
		"Error returned by DB.BeginTx": {
			DB: &DBMock{
				FetchDocumentBranchUnsafeFunc: func(context.Context, xid.ID, xid.ID) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx:                        &TxMock{},
			BeginErr:                  errors.New("boom"),
			Body:                      validBody,
			RespCode:                  http.StatusInternalServerError,
			FetchDocumentBranchUnsafe: 1,
			BeginTx:                   1,
		},
		"Error returned by Tx.UpdateDocument": {
			DB: &DBMock{
				FetchDocumentBranchUnsafeFunc: func(context.Context, xid.ID, xid.ID) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx: &TxMock{
				UpdateDocumentFunc: func(context.Context, documentCore.Document) error {
					return errors.New("boom")
				},
			},
			Body:                      validBody,
			RespCode:                  http.StatusInternalServerError,
			FetchDocumentBranchUnsafe: 1,
			BeginTx:                   1,
			UpdateDocument:            1,
			Rollback:                  1,
		},
		"Error returned by SearchQueue.Enqueue": {
			DB: &DBMock{
				FetchDocumentBranchUnsafeFunc: func(context.Context, xid.ID, xid.ID) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx: &TxMock{},
			Queue: &SearchQueueMock{
				EnqueueFunc: func(context.Context, sqlutil.Tx, search.Job) error {
					return errors.New("boom")
				},
			},
			Body:                      validBody,
			RespCode:                  http.StatusInternalServerError,
			SearchJobs:                1,
			History:                   1,
			HistoryBy:                 null.StringFrom("u9"),
			FetchDocumentBranchUnsafe: 1,
			BeginTx:                   1,
			UpdateDocument:            1,
			Edits:                     1,
			Changes:                   2,
			Rollback:                  1,
		},
		"Error returned by Tx.Commit": {
			DB: &DBMock{
				FetchDocumentBranchUnsafeFunc: func(context.Context, xid.ID, xid.ID) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx: &TxMock{
				CommitFunc: func() error {
					return errors.New("boom")
				},
			},
			Body:                      validBody,
			RespCode:                  http.StatusInternalServerError,
			Committed:                 1,
			SearchJobs:                1,
			History:                   1,
			HistoryBy:                 null.StringFrom("u9"),
			FetchDocumentBranchUnsafe: 1,
			BeginTx:                   1,
			UpdateDocument:            1,
			Edits:                     1,
			Changes:                   2,
			Rollback:                  1,
		},
		"Successful update": {
			DB: &DBMock{
				FetchDocumentBranchUnsafeFunc: func(context.Context, xid.ID, xid.ID) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx:                        &TxMock{},
			Body:                      validBody,
			RespCode:                  http.StatusOK,
			Committed:                 1,
			Metadata:                  1,
			SearchJobs:                1,
			History:                   1,
			HistoryBy:                 null.StringFrom("u9"),
			FetchDocumentBranchUnsafe: 1,
			BeginTx:                   1,
			UpdateDocument:            1,
			Edits:                     1,
			Changes:                   2,
			Rollback:                  1,
		},
		"Feature branch queues its own search job": {
			DB: &DBMock{
				FetchDocumentBranchUnsafeFunc: func(context.Context, xid.ID, xid.ID) (*documentCore.Document, error) {
					return branchDoc(_branchID2), nil
				},
			},
			Tx:                        &TxMock{},
			Body:                      validBody,
			RespCode:                  http.StatusOK,
			Committed:                 1,
			Metadata:                  1,
			SearchJobs:                1,
			BranchID:                  _branchID2,
			History:                   1,
			HistoryBy:                 null.StringFrom("u9"),
			FetchDocumentBranchUnsafe: 1,
			BeginTx:                   1,
			UpdateDocument:            1,
			Edits:                     1,
			Changes:                   2,
			Rollback:                  1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			queue := c.Queue
			if queue == nil {
				queue = &SearchQueueMock{}
			}

			c.DB.BeginTxFunc = testutil.StubBeginTx[sqlutil.Tx](c.Tx, c.BeginErr)

			hdl, cnt := newTestHandler(c.DB, &fakePublisher{})
			hdl.searchQueue = queue

			commentMan := &CommentManagerMock{
				ScheduleCheckFunc: func(_ context.Context, tx sqlutil.Tx, documentID xid.ID) error {
					assert.Same(t, c.Tx, tx)
					assert.Equal(t, _documentID, documentID)
					assert.Empty(t, c.Tx.CommitCalls())

					return c.CheckErr
				},
			}
			hdl.commentMan = commentMan

			rec := httptest.NewRecorder()

			hdl.UpdateDocumentBranchByIDUnsafe(rec, newRequest(http.MethodPut, c.Body, true, c.OmitDoc, c.OmitBranch))

			assert.Equal(t, c.RespCode, rec.Code)
			assert.Len(t, c.DB.FetchDocumentBranchUnsafeCalls(), c.FetchDocumentBranchUnsafe)

			assertBranchRead(t, c.DB.FetchDocumentBranchUnsafeCalls())

			assert.Len(t, c.DB.BeginTxCalls(), c.BeginTx)
			assert.Len(t, c.Tx.UpdateDocumentCalls(), c.UpdateDocument)
			assert.Len(t, c.Tx.CommitCalls(), c.Committed)
			assert.Len(t, c.Tx.RollbackCalls(), c.Rollback)
			assert.Equal(t, c.Metadata, cnt.metadata)

			qq := queue.EnqueueCalls()
			require.Len(t, qq, c.SearchJobs)

			if c.SearchJobs > 0 {
				assert.Same(t, c.Tx, qq[0].Tx)
			}

			assert.Len(t, commentMan.ScheduleCheckCalls(), c.CommentChecks)

			// the entry is ordinary and records the persisted branch,
			// credited to the last author. A system write is not
			// credited to anyone.
			hh := c.Tx.RecordDocumentBranchHistoryEntryCalls()
			require.Len(t, hh, c.History)

			if c.History > 0 {
				branchID := c.BranchID
				if branchID.IsZero() {
					branchID = _branchID
				}

				assert.Equal(t, branchID, hh[0].BranchID)
				assert.Equal(t, "org1", hh[0].OrganizationID)
				assert.Equal(t, c.HistoryBy, hh[0].By)
				assert.False(t, hh[0].Boundary)
			}

			ed := c.Tx.RecordDocumentContentEditCalls()
			require.Len(t, ed, c.Edits)

			if c.Edits > 0 {
				assert.Equal(t, c.Editors, ed[0].Editors)
			}

			if len(c.Editors) > 0 {
				assert.Equal(t, _branchID, ed[0].Doc.BranchID)
				assert.Equal(t, _historyEntryID, ed[0].HistoryEntryID)
			}

			vv := c.Tx.RecordDocumentValueChangeCalls()
			require.Len(t, vv, c.Changes)

			if c.Changes > 0 {
				assert.Equal(t, activity.TypeDocumentRenamed, vv[0].E.Type)
				assert.Equal(t, &activity.ValueChange{From: "Doc", To: "Renamed"}, vv[0].E.Data)
				assert.Equal(t, documentCore.MCPActor("u9", "c1"), vv[0].E.Actor)
			}

			if c.Changes > 1 {
				assert.Equal(t, activity.TypeDocumentIconChanged, vv[1].E.Type)
				assert.Equal(t, documentCore.UserActor("u1"), vv[1].E.Actor)
				assert.Equal(t, &activity.ValueChange{To: "mingcute:file-code-fill"}, vv[1].E.Data)
			}

			assertLostEdits(t, c.Tx, c.LostEdits)

			// the job is scoped to the persisted branch, whichever branch
			// it is.
			if !c.BranchID.IsZero() {
				j := qq[0].J
				assert.Equal(t, c.BranchID, j.BranchID.V)
				assert.True(t, j.DocumentID.Valid)
			}
		})
	}
}

func Test_recordLostComments(t *testing.T) {
	// stubDoc returns the document with each comment on a line of its own.
	stubDoc := func(ids ...string) documentCore.Document {
		doc := *storedDoc()
		doc.Content = documentCore.RootBlock{Type: documentCore.BlockNodeDoc}

		for _, id := range ids {
			doc.Content.Content = append(doc.Content.Content, documentCore.Block{
				Type: documentCore.BlockNodeText,
				Text: id,
				Marks: []documentCore.Mark{{
					Type:  "comment",
					Attrs: map[string]any{"commentId": id},
				}},
			})
		}

		return doc
	}

	editID := null.ValueFrom(xid.New())
	editors := []documentCore.Actor{documentCore.UserActor("u1")}
	c1, c2 := xid.New().String(), xid.New().String()

	cc := map[string]struct {
		Tx     *TxMock
		Before documentCore.Document
		After  documentCore.Document
		// Anchored are the comments whose anchor is stored.
		Anchored []string
		Lost     []string
		Found    []string
		Err      error
	}{
		"Error returned by Tx.UpdateDocumentCommentsLostEdit": {
			Tx: &TxMock{
				UpdateDocumentCommentsLostEditFunc: func(context.Context, []string, xid.ID, string, null.Value[commentCore.LostEdit]) error {
					return assert.AnError
				},
			},
			Before:   stubDoc(c1),
			After:    stubDoc(c2),
			Anchored: []string{c1},
			Lost:     []string{c1},
			Err:      assert.AnError,
		},
		"Error returned by Tx.UpdateDocumentCommentAnchor": {
			Tx: &TxMock{
				UpdateDocumentCommentAnchorFunc: func(context.Context, commentCore.Comment) error {
					return assert.AnError
				},
			},
			Before:   stubDoc(c1),
			After:    stubDoc(c2),
			Anchored: []string{c1},
			Err:      assert.AnError,
		},
		"Comment that is still being written": {
			Tx:     &TxMock{},
			Before: stubDoc("pending-u1-1"),
			After:  stubDoc(),
			Lost:   []string{"pending-u1-1"},
		},
		"No comment came or went": {
			Tx:     &TxMock{},
			Before: stubDoc(c1),
			After:  stubDoc(c1),
		},
		"One comment lost and another put back": {
			Tx:       &TxMock{},
			Before:   stubDoc(c1),
			After:    stubDoc(c2),
			Anchored: []string{c1},
			Lost:     []string{c1},
			Found:    []string{c2},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			err := recordLostComments(t.Context(), c.Tx, c.Before, c.After, editID, editors)
			testutil.AssertEqualError(t, c.Err, err)

			var anchored, lost, found []string

			for _, call := range c.Tx.UpdateDocumentCommentAnchorCalls() {
				anchored = append(anchored, call.C.ID.String())
				assert.Equal(t, _branchID, call.C.BranchID)
				assert.Equal(t, "org1", call.C.OrganizationID)
				assert.Equal(t, call.C.ID.String(), call.C.Anchor.V.Text)
			}

			for _, call := range c.Tx.UpdateDocumentCommentsLostEditCalls() {
				assert.Equal(t, _branchID, call.BranchID)
				assert.Equal(t, "org1", call.OrganizationID)

				if !call.Le.Valid {
					found = call.Ids
					continue
				}

				lost = call.Ids
				assert.Equal(t, editID, call.Le.V.EditID)
				assert.Equal(t, editors, call.Le.V.Editors)
				assert.WithinDuration(t, time.Now(), call.Le.V.At, time.Minute)
			}

			assert.Equal(t, c.Anchored, anchored)
			assert.Equal(t, c.Lost, lost)
			assert.Equal(t, c.Found, found)
		})
	}
}

func Test_Handler_MergeBranches(t *testing.T) {
	validBody := `{"fromBranchId":"` + _branchID2.String() + `","toBranchId":"` + _branchID.String() + `"}`

	fetchByBranch := func(_ context.Context, _, branchID xid.ID, _ string) (*documentCore.Document, error) {
		if branchID == _branchID2 {
			return branchDoc(_branchID2), nil
		}

		return storedDoc(), nil
	}

	cc := map[string]struct {
		DB                  *DBMock
		Tx                  *TxMock
		BeginErr            error
		NoSession           bool
		OmitDoc             bool
		Body                string
		RespCode            int
		RespJSON            string
		Committed           int
		Metadata            int
		Reviewers           int
		TagChanges          int
		FetchDocumentBranch int
		BeginTx             int
		MergeDocumentBranch int
		Enqueue             int
		Rollback            int
		SetUpBranch         int
		ScheduleCheck       int
		EnqueueErr          error
		CheckErr            error
	}{
		"No session in context": {
			DB:        &DBMock{},
			Tx:        &TxMock{},
			NoSession: true,
			Body:      validBody,
			RespCode:  http.StatusUnauthorized,
		},
		"Missing document ID parameter": {
			DB:       &DBMock{},
			Tx:       &TxMock{},
			OmitDoc:  true,
			Body:     validBody,
			RespCode: http.StatusNotFound,
		},
		"Invalid JSON body": {
			DB:       &DBMock{},
			Tx:       &TxMock{},
			Body:     "{",
			RespCode: http.StatusBadRequest,
		},
		"Merging a branch into itself": {
			DB:       &DBMock{},
			Tx:       &TxMock{},
			Body:     `{"fromBranchId":"` + _branchID.String() + `","toBranchId":"` + _branchID.String() + `"}`,
			RespCode: http.StatusBadRequest,
			RespJSON: `{"code":"document.branch_self_merge","message":"cannot merge a branch into itself"}`,
		},
		"Error returned by DB.FetchDocumentBranch": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
					return nil, errors.New("boom")
				},
			},
			Tx:                  &TxMock{},
			Body:                validBody,
			RespCode:            http.StatusInternalServerError,
			FetchDocumentBranch: 1,
		},
		"Source branch of another document": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(_ context.Context, _, branchID xid.ID, _ string) (*documentCore.Document, error) {
					if branchID == _branchID2 {
						return nil, sql.ErrNoRows
					}

					return storedDoc(), nil
				},
			},
			Tx:                  &TxMock{},
			Body:                validBody,
			RespCode:            http.StatusNotFound,
			RespJSON:            `{"code":"general","message":"not found"}`,
			FetchDocumentBranch: 1,
		},
		"Target branch of another document": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(_ context.Context, _, branchID xid.ID, _ string) (*documentCore.Document, error) {
					if branchID == _branchID {
						return nil, sql.ErrNoRows
					}

					return branchDoc(_branchID2), nil
				},
			},
			Tx:                  &TxMock{},
			Body:                validBody,
			RespCode:            http.StatusNotFound,
			RespJSON:            `{"code":"general","message":"not found"}`,
			FetchDocumentBranch: 2,
		},
		"Error returned by DB.BeginTx": {
			DB:                  &DBMock{FetchDocumentBranchFunc: fetchByBranch},
			Tx:                  &TxMock{},
			BeginErr:            errors.New("boom"),
			Body:                validBody,
			RespCode:            http.StatusInternalServerError,
			FetchDocumentBranch: 2,
			BeginTx:             1,
		},
		"Error returned by Tx.MergeDocumentBranch": {
			DB: &DBMock{FetchDocumentBranchFunc: fetchByBranch},
			Tx: &TxMock{
				MergeDocumentBranchFunc: func(context.Context, documentCore.Actor, documentCore.Document, documentCore.Document) error {
					return errors.New("boom")
				},
			},
			Body:                validBody,
			RespCode:            http.StatusInternalServerError,
			FetchDocumentBranch: 2,
			BeginTx:             1,
			MergeDocumentBranch: 1,
			Rollback:            1,
		},
		"Error returned by SearchQueue.Enqueue": {
			DB:                  &DBMock{FetchDocumentBranchFunc: fetchByBranch},
			Tx:                  &TxMock{},
			Body:                validBody,
			RespCode:            http.StatusInternalServerError,
			FetchDocumentBranch: 2,
			BeginTx:             1,
			MergeDocumentBranch: 1,
			Enqueue:             1,
			EnqueueErr:          assert.AnError,
			Rollback:            1,
		},
		"Error returned by CommentManager.ScheduleCheck": {
			DB:                  &DBMock{FetchDocumentBranchFunc: fetchByBranch},
			Tx:                  &TxMock{},
			Body:                validBody,
			RespCode:            http.StatusInternalServerError,
			FetchDocumentBranch: 2,
			BeginTx:             1,
			MergeDocumentBranch: 1,
			Enqueue:             1,
			Rollback:            1,
			ScheduleCheck:       1,
			CheckErr:            assert.AnError,
		},
		"Error returned by Tx.Commit": {
			DB: &DBMock{FetchDocumentBranchFunc: fetchByBranch},
			Tx: &TxMock{
				CommitFunc: func() error {
					return errors.New("boom")
				},
			},
			Body:                validBody,
			RespCode:            http.StatusInternalServerError,
			Committed:           1,
			FetchDocumentBranch: 2,
			BeginTx:             1,
			MergeDocumentBranch: 1,
			Enqueue:             1,
			Rollback:            1,
			ScheduleCheck:       1,
		},
		"Successful merge": {
			DB:                  &DBMock{FetchDocumentBranchFunc: fetchByBranch},
			Tx:                  &TxMock{},
			Body:                validBody,
			RespCode:            http.StatusOK,
			Committed:           1,
			Metadata:            1,
			Reviewers:           1,
			TagChanges:          1,
			FetchDocumentBranch: 2,
			BeginTx:             1,
			MergeDocumentBranch: 1,
			Enqueue:             1,
			Rollback:            1,
			SetUpBranch:         1,
			ScheduleCheck:       1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			c.DB.BeginTxFunc = testutil.StubBeginTx[sqlutil.Tx](c.Tx, c.BeginErr)

			hdl, cnt := newTestHandler(c.DB, &fakePublisher{})

			queue := &SearchQueueMock{
				EnqueueFunc: func(context.Context, sqlutil.Tx, search.Job) error {
					return c.EnqueueErr
				},
			}
			hdl.searchQueue = queue

			man := &HookManagerMock{}
			hdl.hookMan = man

			commentMan := &CommentManagerMock{
				ScheduleCheckFunc: func(_ context.Context, tx sqlutil.Tx, documentID xid.ID) error {
					assert.Same(t, c.Tx, tx)
					assert.Equal(t, _documentID, documentID)
					assert.Empty(t, c.Tx.CommitCalls())

					return c.CheckErr
				},
			}
			hdl.commentMan = commentMan

			tags := &TagNotifierMock{}
			hdl.tags = tags

			rec := httptest.NewRecorder()

			hdl.MergeBranches(rec, newRequest(http.MethodPut, c.Body, c.NoSession, c.OmitDoc, true))

			assert.Equal(t, c.RespCode, rec.Code)

			if c.RespJSON != "" {
				assert.JSONEq(t, c.RespJSON, rec.Body.String())
			}

			assert.Len(t, c.Tx.CommitCalls(), c.Committed)
			assert.Equal(t, c.Metadata, cnt.metadata)
			assert.Equal(t, c.Reviewers, cnt.reviewers)
			assert.Len(t, c.DB.FetchDocumentBranchCalls(), c.FetchDocumentBranch)

			for _, f := range c.DB.FetchDocumentBranchCalls() {
				assert.Equal(t, _documentID, f.DocID)
				assert.Equal(t, "org1", f.OrganizationID)
			}

			assert.Len(t, c.DB.BeginTxCalls(), c.BeginTx)
			require.Len(t, c.Tx.MergeDocumentBranchCalls(), c.MergeDocumentBranch)

			for _, m := range c.Tx.MergeDocumentBranchCalls() {
				assert.Equal(t, documentCore.UserActor("u1"), m.Actor)
				assert.Equal(t, *branchDoc(_branchID2), m.Source)
				testutil.AssertFilterEqual(t, storedDoc().MergeBranch(branchDoc(_branchID2).Branch, "u1"), m.Target, time.Time{})
			}

			require.Len(t, queue.EnqueueCalls(), c.Enqueue)
			assert.Len(t, c.Tx.RollbackCalls(), c.Rollback)
			require.Len(t, man.SetUpBranchCalls(), c.SetUpBranch)
			require.Len(t, commentMan.ScheduleCheckCalls(), c.ScheduleCheck)
			require.Len(t, tags.NotifyTreeChangeCalls(), c.TagChanges)
			require.Len(t, tags.NotifyBranchTagsChangeCalls(), c.TagChanges)

			if c.RespCode == http.StatusOK {
				// the target is queued before the commit.
				qq := queue.EnqueueCalls()
				assert.Same(t, c.Tx, qq[0].Tx)
				assert.Equal(t, search.BranchScope("org1", _documentID, _branchID), qq[0].J)

				// the copied hooks are set up once the merge commits.
				pp := man.SetUpBranchCalls()
				assert.Equal(t, _branchID, pp[0].BranchID)
				assert.Equal(t, "org1", pp[0].OrganizationID)

				// the target's tags are announced to everyone else.
				assert.Equal(t, "org1", tags.NotifyTreeChangeCalls()[0].OrganizationID)

				nn := tags.NotifyBranchTagsChangeCalls()[0]
				assert.Equal(t, "org1", nn.OrganizationID)
				assert.Equal(t, _documentID, nn.DocumentID)
				assert.Equal(t, _branchID, nn.BranchID)
			}
		})
	}
}

func Test_Handler_FetchDocumentBranches(t *testing.T) {
	cc := map[string]struct {
		DB                    *DBMock
		NoSession             bool
		OmitDoc               bool
		RespCode              int
		FetchDocumentBranches int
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
		"Error returned by DB.FetchDocumentBranches": {
			DB: &DBMock{
				FetchDocumentBranchesFunc: func(context.Context, xid.ID, string) ([]documentCore.BranchSummary, error) {
					return nil, errors.New("boom")
				},
			},
			RespCode:              http.StatusInternalServerError,
			FetchDocumentBranches: 1,
		},
		"Successful fetch": {
			DB: &DBMock{
				FetchDocumentBranchesFunc: func(context.Context, xid.ID, string) ([]documentCore.BranchSummary, error) {
					return []documentCore.BranchSummary{{BranchID: _branchID}}, nil
				},
			},
			RespCode:              http.StatusOK,
			FetchDocumentBranches: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			hdl, _ := newTestHandler(c.DB, &fakePublisher{})

			rec := httptest.NewRecorder()

			hdl.FetchDocumentBranches(rec, newRequest(http.MethodGet, "", c.NoSession, c.OmitDoc, true))

			assert.Equal(t, c.RespCode, rec.Code)
			assert.Len(t, c.DB.FetchDocumentBranchesCalls(), c.FetchDocumentBranches)

			if c.RespCode == http.StatusOK {
				assert.Contains(t, rec.Body.String(), _branchID.String())
			}
		})
	}
}

func Test_Handler_CreateDocumentBranch(t *testing.T) {
	validBody := `{"branch":"feature","sourceBranchId":"` + _branchID.String() + `"}`

	cc := map[string]struct {
		DB        *DBMock
		Tx        *TxMock
		Queue     *SearchQueueMock
		BeginErr  error
		NoSession bool
		OmitDoc   bool
		Body      string
		RespCode  int
		RespJSON  string
		Committed int
		Metadata  int
		// History is how many history entries the fork records.
		History              int
		FetchDocumentBranch  int
		BeginTx              int
		InsertDocumentBranch int
		CopyDocumentHooks    int
		CopyBranchTags       int
		Enqueue              int
		Rollback             int
		SetUpBranch          int
	}{
		"Error returned by Tx.RecordDocumentBranchHistoryEntry": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx: &TxMock{
				RecordDocumentBranchHistoryEntryFunc: func(context.Context, xid.ID, string, null.String, bool) (xid.ID, error) {
					return xid.ID{}, errors.New("boom")
				},
			},
			Body:                 validBody,
			RespCode:             http.StatusInternalServerError,
			History:              1,
			FetchDocumentBranch:  1,
			BeginTx:              1,
			InsertDocumentBranch: 1,
			CopyDocumentHooks:    1,
			Rollback:             1,
		},
		"No session in context": {
			DB:        &DBMock{},
			Tx:        &TxMock{},
			NoSession: true,
			Body:      validBody,
			RespCode:  http.StatusUnauthorized,
		},
		"Missing document ID parameter": {
			DB:       &DBMock{},
			Tx:       &TxMock{},
			OmitDoc:  true,
			Body:     validBody,
			RespCode: http.StatusNotFound,
		},
		"Source branch of another document": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
					return nil, sql.ErrNoRows
				},
			},
			Tx:                  &TxMock{},
			Body:                validBody,
			RespCode:            http.StatusNotFound,
			FetchDocumentBranch: 1,
		},
		"Invalid JSON body": {
			DB:       &DBMock{},
			Tx:       &TxMock{},
			Body:     "{",
			RespCode: http.StatusBadRequest,
		},
		"Empty branch name": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx:                  &TxMock{},
			Body:                `{"branch":"","sourceBranchId":"` + _branchID.String() + `"}`,
			RespCode:            http.StatusBadRequest,
			RespJSON:            `{"code":"document.invalid_branch_name","message":"branch name cannot be empty"}`,
			FetchDocumentBranch: 1,
		},
		"Blank branch name": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx:                  &TxMock{},
			Body:                `{"branch":"   ","sourceBranchId":"` + _branchID.String() + `"}`,
			RespCode:            http.StatusBadRequest,
			RespJSON:            `{"code":"document.invalid_branch_name","message":"branch name cannot be empty"}`,
			FetchDocumentBranch: 1,
		},
		"Branch name over the length limit": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx:                  &TxMock{},
			Body:                `{"branch":"` + strings.Repeat("a", 101) + `","sourceBranchId":"` + _branchID.String() + `"}`,
			RespCode:            http.StatusBadRequest,
			RespJSON:            `{"code":"document.branch_name_too_long","message":"branch name cannot be longer than 100 characters"}`,
			FetchDocumentBranch: 1,
		},
		"Error returned by DB.FetchDocumentBranch": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
					return nil, errors.New("boom")
				},
			},
			Tx:                  &TxMock{},
			Body:                validBody,
			RespCode:            http.StatusInternalServerError,
			FetchDocumentBranch: 1,
		},
		"Error returned by DB.BeginTx": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx:                  &TxMock{},
			BeginErr:            errors.New("boom"),
			Body:                validBody,
			RespCode:            http.StatusInternalServerError,
			FetchDocumentBranch: 1,
			BeginTx:             1,
		},
		"Error returned by Tx.InsertDocumentBranch": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx: &TxMock{
				InsertDocumentBranchFunc: func(context.Context, documentCore.Actor, documentCore.Document, documentCore.Document) error {
					return errors.New("boom")
				},
			},
			Body:                 validBody,
			RespCode:             http.StatusInternalServerError,
			FetchDocumentBranch:  1,
			BeginTx:              1,
			InsertDocumentBranch: 1,
			Rollback:             1,
		},
		"Error returned by Tx.CopyDocumentHooks": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx: &TxMock{
				CopyDocumentHooksFunc: func(context.Context, xid.ID, xid.ID, xid.ID, string, map[string]string) error {
					return errors.New("boom")
				},
			},
			Body:                 validBody,
			RespCode:             http.StatusInternalServerError,
			FetchDocumentBranch:  1,
			BeginTx:              1,
			InsertDocumentBranch: 1,
			CopyDocumentHooks:    1,
			Rollback:             1,
		},
		"Error returned by Tx.Commit": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx: &TxMock{
				CommitFunc: func() error {
					return errors.New("boom")
				},
			},
			Body:                 validBody,
			RespCode:             http.StatusInternalServerError,
			Committed:            1,
			History:              1,
			FetchDocumentBranch:  1,
			BeginTx:              1,
			InsertDocumentBranch: 1,
			CopyDocumentHooks:    1,
			CopyBranchTags:       1,
			Enqueue:              1,
			Rollback:             1,
		},
		"Error returned by SearchQueue.Enqueue": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx: &TxMock{},
			Queue: &SearchQueueMock{
				EnqueueFunc: func(context.Context, sqlutil.Tx, search.Job) error {
					return errors.New("boom")
				},
			},
			Body:                 validBody,
			RespCode:             http.StatusInternalServerError,
			History:              1,
			FetchDocumentBranch:  1,
			BeginTx:              1,
			InsertDocumentBranch: 1,
			CopyDocumentHooks:    1,
			CopyBranchTags:       1,
			Enqueue:              1,
			Rollback:             1,
		},
		"Successful branch creation": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx:                   &TxMock{},
			Body:                 validBody,
			RespCode:             http.StatusCreated,
			Committed:            1,
			Metadata:             1,
			History:              1,
			FetchDocumentBranch:  1,
			BeginTx:              1,
			InsertDocumentBranch: 1,
			CopyDocumentHooks:    1,
			CopyBranchTags:       1,
			Enqueue:              1,
			Rollback:             1,
			SetUpBranch:          1,
		},
		"Error returned by Tx.CopyBranchTags": {
			DB: &DBMock{FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
				return storedDoc(), nil
			}},
			Tx: &TxMock{
				CopyBranchTagsFunc: func(context.Context, string, xid.ID, xid.ID) error {
					return errors.New("boom")
				},
			},
			Body:                 validBody,
			RespCode:             http.StatusInternalServerError,
			History:              1,
			FetchDocumentBranch:  1,
			BeginTx:              1,
			InsertDocumentBranch: 1,
			CopyDocumentHooks:    1,
			CopyBranchTags:       1,
			Rollback:             1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			queue := c.Queue
			if queue == nil {
				queue = &SearchQueueMock{}
			}

			c.DB.BeginTxFunc = testutil.StubBeginTx[sqlutil.Tx](c.Tx, c.BeginErr)

			hdl, cnt := newTestHandler(c.DB, &fakePublisher{})
			hdl.searchQueue = queue

			man := &HookManagerMock{}
			hdl.hookMan = man

			rec := httptest.NewRecorder()

			hdl.CreateDocumentBranch(rec, newRequest(http.MethodPost, c.Body, c.NoSession, c.OmitDoc, true))

			assert.Equal(t, c.RespCode, rec.Code)

			if c.RespJSON != "" {
				assert.JSONEq(t, c.RespJSON, rec.Body.String())
			}

			assert.Len(t, c.Tx.CommitCalls(), c.Committed)
			assert.Equal(t, c.Metadata, cnt.metadata)
			assert.Len(t, c.Tx.RecordDocumentBranchHistoryEntryCalls(), c.History)
			assert.Len(t, c.DB.FetchDocumentBranchCalls(), c.FetchDocumentBranch)

			for _, f := range c.DB.FetchDocumentBranchCalls() {
				assert.Equal(t, _documentID, f.DocID)
				assert.Equal(t, _branchID, f.BranchID)
				assert.Equal(t, "org1", f.OrganizationID)
			}

			assert.Len(t, c.DB.BeginTxCalls(), c.BeginTx)
			require.Len(t, c.Tx.InsertDocumentBranchCalls(), c.InsertDocumentBranch)

			for _, b := range c.Tx.InsertDocumentBranchCalls() {
				assert.Equal(t, documentCore.UserActor("u1"), b.Actor)
				assert.Equal(t, *storedDoc(), b.Source)
			}

			assert.Len(t, c.Tx.CopyDocumentHooksCalls(), c.CopyDocumentHooks)
			assert.Len(t, c.Tx.CopyBranchTagsCalls(), c.CopyBranchTags)
			assert.Len(t, queue.EnqueueCalls(), c.Enqueue)
			assert.Len(t, c.Tx.RollbackCalls(), c.Rollback)
			assert.Len(t, man.SetUpBranchCalls(), c.SetUpBranch)

			if c.RespCode == http.StatusCreated {
				forked := c.Tx.InsertDocumentBranchCalls()[0].Fork
				assert.Equal(t, "feature", forked.BranchName)
				assert.NotEqual(t, _branchID, forked.BranchID)
				assert.False(t, forked.Protected)
				assert.Nil(t, forked.RawContent)

				// the fork starts with a boundary entry of its own content.
				entry := c.Tx.RecordDocumentBranchHistoryEntryCalls()[0]
				assert.Equal(t, forked.BranchID, entry.BranchID)
				assert.Equal(t, "org1", entry.OrganizationID)
				assert.True(t, entry.Boundary)
				assert.Equal(t, null.StringFrom("u1"), entry.By)

				// the source's hooks are copied inside the transaction and
				// set up once it commits.
				hh := c.Tx.CopyDocumentHooksCalls()
				require.Len(t, hh, 1)
				assert.Equal(t, _branchID, hh[0].FromBranchID)
				assert.Equal(t, forked.BranchID, hh[0].ToBranchID)
				assert.Equal(t, _documentID, hh[0].DocumentID)
				assert.Equal(t, "org1", hh[0].OrganizationID)
				assert.Nil(t, hh[0].NewBlockIDs)

				pp := man.SetUpBranchCalls()
				require.Len(t, pp, 1)
				assert.Equal(t, forked.BranchID, pp[0].BranchID)
				assert.Equal(t, "org1", pp[0].OrganizationID)

				// the fork takes the source's tags before the commit.
				require.Len(t, c.Tx.CopyBranchTagsCalls(), 1)
				assert.Equal(t, _branchID, c.Tx.CopyBranchTagsCalls()[0].FromBranchID)
				assert.Equal(t, forked.BranchID, c.Tx.CopyBranchTagsCalls()[0].ToBranchID)

				// the fork is queued under its own branch id before the
				// commit, so the branch is searchable without an edit.
				qq := queue.EnqueueCalls()
				require.Len(t, qq, 1)
				assert.Same(t, c.Tx, qq[0].Tx)
				assert.Equal(t, search.BranchScope("org1", forked.ID, forked.BranchID), qq[0].J)
			}
		})
	}
}

func Test_Handler_DeleteDocumentBranch(t *testing.T) {
	cc := map[string]struct {
		DB                  *DBMock
		Tx                  *TxMock
		BeginErr            error
		Queue               *SearchQueueMock
		NoSession           bool
		OmitDoc             bool
		OmitBranch          bool
		RespCode            int
		RespJSON            string
		Deleted             int
		Committed           int
		FetchDocumentBranch int
		BeginTx             int
		Enqueue             int
		Rollback            int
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
		"Error returned by DB.FetchDocumentBranch": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
					return nil, errors.New("boom")
				},
			},
			RespCode:            http.StatusInternalServerError,
			FetchDocumentBranch: 1,
		},
		"Branch of another document": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
					return nil, sql.ErrNoRows
				},
			},
			RespCode:            http.StatusNotFound,
			RespJSON:            `{"code":"general","message":"not found"}`,
			FetchDocumentBranch: 1,
		},
		"Default branch cannot be deleted": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			RespCode:            http.StatusConflict,
			RespJSON:            `{"code":"document.default_branch","message":"cannot delete the default branch"}`,
			FetchDocumentBranch: 1,
		},
		"Error returned by DB.BeginTx": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
					return branchDoc(_branchID), nil
				},
			},
			BeginErr:            errors.New("boom"),
			RespCode:            http.StatusInternalServerError,
			FetchDocumentBranch: 1,
			BeginTx:             1,
		},
		"Error returned by Tx.DeleteDocumentBranch": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
					return branchDoc(_branchID), nil
				},
			},
			Tx: &TxMock{
				DeleteDocumentBranchFunc: func(context.Context, documentCore.Actor, documentCore.Document) error {
					return errors.New("boom")
				},
			},
			RespCode:            http.StatusInternalServerError,
			Deleted:             1,
			FetchDocumentBranch: 1,
			BeginTx:             1,
			Rollback:            1,
		},
		"Error returned by SearchQueue.Enqueue": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
					return branchDoc(_branchID), nil
				},
			},
			Queue: &SearchQueueMock{
				EnqueueFunc: func(context.Context, sqlutil.Tx, search.Job) error {
					return errors.New("boom")
				},
			},
			RespCode:            http.StatusInternalServerError,
			Deleted:             1,
			FetchDocumentBranch: 1,
			BeginTx:             1,
			Enqueue:             1,
			Rollback:            1,
		},
		"Error returned by Tx.Commit": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
					return branchDoc(_branchID), nil
				},
			},
			Tx: &TxMock{
				CommitFunc: func() error {
					return errors.New("boom")
				},
			},
			RespCode:            http.StatusInternalServerError,
			Deleted:             1,
			Committed:           1,
			FetchDocumentBranch: 1,
			BeginTx:             1,
			Enqueue:             1,
			Rollback:            1,
		},
		"Successful deletion": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
					return branchDoc(_branchID), nil
				},
			},
			RespCode:            http.StatusNoContent,
			Deleted:             1,
			Committed:           1,
			FetchDocumentBranch: 1,
			BeginTx:             1,
			Enqueue:             1,
			Rollback:            1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			tx := c.Tx
			if tx == nil {
				tx = &TxMock{}
			}

			queue := c.Queue
			if queue == nil {
				queue = &SearchQueueMock{}
			}

			c.DB.BeginTxFunc = testutil.StubBeginTx[sqlutil.Tx](tx, c.BeginErr)

			hdl, _ := newTestHandler(c.DB, &fakePublisher{})
			hdl.searchQueue = queue

			rec := httptest.NewRecorder()

			hdl.DeleteDocumentBranch(rec, newRequest(http.MethodDelete, "", c.NoSession, c.OmitDoc, c.OmitBranch))

			assert.Equal(t, c.RespCode, rec.Code)

			if c.RespJSON != "" {
				assert.JSONEq(t, c.RespJSON, rec.Body.String())
			}

			assert.Len(t, c.DB.FetchDocumentBranchCalls(), c.FetchDocumentBranch)

			for _, f := range c.DB.FetchDocumentBranchCalls() {
				assert.Equal(t, _documentID, f.DocID)
				assert.Equal(t, _branchID, f.BranchID)
				assert.Equal(t, "org1", f.OrganizationID)
			}

			assert.Len(t, c.DB.BeginTxCalls(), c.BeginTx)
			require.Len(t, tx.DeleteDocumentBranchCalls(), c.Deleted)

			for _, d := range tx.DeleteDocumentBranchCalls() {
				assert.Equal(t, documentCore.UserActor("u1"), d.Actor)
				assert.Equal(t, *branchDoc(_branchID), d.Doc)
			}

			assert.Len(t, queue.EnqueueCalls(), c.Enqueue)
			assert.Len(t, tx.CommitCalls(), c.Committed)
			assert.Len(t, tx.RollbackCalls(), c.Rollback)

			// the branch row is gone with its content, so the worker finds
			// nothing under the scope and clears it.
			if c.RespCode == http.StatusNoContent {
				qq := queue.EnqueueCalls()
				require.Len(t, qq, 1)
				assert.Same(t, tx, qq[0].Tx)
				assert.Equal(t, search.BranchScope("org1", _documentID, _branchID), qq[0].J)
			}
		})
	}
}

func Test_Handler_UpdateDocumentBranch(t *testing.T) {
	validBody := `{"name":"Renamed","protected":true}`

	cc := map[string]struct {
		DB        *DBMock
		Tx        *TxMock
		BeginErr  error
		Queue     *SearchQueueMock
		NoSession bool
		OmitDoc   bool
		Body      string
		WantName  string
		// Before is the branch as it was stored.
		Before              documentCore.Document
		RespCode            int
		RespJSON            string
		Updated             int
		Metadata            int
		Jobs                int
		FetchDocumentBranch int
		BeginTx             int
		Committed           int
		Rollback            int
	}{
		"No session in context": {
			DB:        &DBMock{},
			NoSession: true,
			Body:      validBody,
			RespCode:  http.StatusUnauthorized,
		},
		"Missing document ID parameter": {
			DB:       &DBMock{},
			OmitDoc:  true,
			Body:     validBody,
			RespCode: http.StatusNotFound,
		},
		"Error returned by DB.FetchDocumentBranch": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
					return nil, errors.New("boom")
				},
			},
			Body:                validBody,
			RespCode:            http.StatusInternalServerError,
			FetchDocumentBranch: 1,
		},
		"Branch of another document": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
					return nil, sql.ErrNoRows
				},
			},
			Body:                validBody,
			RespCode:            http.StatusNotFound,
			FetchDocumentBranch: 1,
		},
		"Invalid JSON body": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Body:                "{",
			RespCode:            http.StatusBadRequest,
			FetchDocumentBranch: 1,
		},
		"Empty branch name": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
					return branchDoc(_branchID), nil
				},
			},
			Body:                `{"name":""}`,
			RespCode:            http.StatusBadRequest,
			RespJSON:            `{"code":"document.invalid_branch_name","message":"branch name cannot be empty"}`,
			FetchDocumentBranch: 1,
		},
		"Blank branch name": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
					return branchDoc(_branchID), nil
				},
			},
			Body:                `{"name":"   "}`,
			RespCode:            http.StatusBadRequest,
			RespJSON:            `{"code":"document.invalid_branch_name","message":"branch name cannot be empty"}`,
			FetchDocumentBranch: 1,
		},
		"Branch name over the length limit": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
					return branchDoc(_branchID), nil
				},
			},
			Body:                `{"name":"` + strings.Repeat("a", 101) + `"}`,
			RespCode:            http.StatusBadRequest,
			RespJSON:            `{"code":"document.branch_name_too_long","message":"branch name cannot be longer than 100 characters"}`,
			FetchDocumentBranch: 1,
		},
		"Error returned by DB.BeginTx": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
					return branchDoc(_branchID), nil
				},
			},
			BeginErr:            errors.New("boom"),
			Body:                validBody,
			RespCode:            http.StatusInternalServerError,
			FetchDocumentBranch: 1,
			BeginTx:             1,
		},
		"Error returned by Tx.UpdateDocumentBranchMetadata": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
					return branchDoc(_branchID), nil
				},
			},
			Tx: &TxMock{
				UpdateDocumentBranchMetadataFunc: func(context.Context, documentCore.Actor, documentCore.Document, documentCore.Document) error {
					return errors.New("boom")
				},
			},
			Body:                validBody,
			RespCode:            http.StatusInternalServerError,
			Before:              *branchDoc(_branchID),
			Updated:             1,
			FetchDocumentBranch: 1,
			BeginTx:             1,
			Rollback:            1,
		},
		"Error returned by SearchQueue.Enqueue": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
					return branchDoc(_branchID), nil
				},
			},
			Queue: &SearchQueueMock{
				EnqueueFunc: func(context.Context, sqlutil.Tx, search.Job) error {
					return errors.New("boom")
				},
			},
			Body:                validBody,
			RespCode:            http.StatusInternalServerError,
			Before:              *branchDoc(_branchID),
			Updated:             1,
			Jobs:                1,
			FetchDocumentBranch: 1,
			BeginTx:             1,
			Rollback:            1,
		},
		// the main branch is found by its flag in the tree and content
		// queries, but its name is what the user sees; renaming it would
		// leave the document looking nameless.
		"Error returned by Tx.Commit": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
					return branchDoc(_branchID), nil
				},
			},
			Tx: &TxMock{
				CommitFunc: func() error {
					return errors.New("boom")
				},
			},
			Body:                validBody,
			RespCode:            http.StatusInternalServerError,
			Before:              *branchDoc(_branchID),
			Updated:             1,
			Jobs:                1,
			FetchDocumentBranch: 1,
			BeginTx:             1,
			Committed:           1,
			Rollback:            1,
		},
		"Renaming the default branch is rejected": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Body:                validBody,
			RespCode:            http.StatusBadRequest,
			FetchDocumentBranch: 1,
		},
		"Protecting the default branch is allowed": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Body:                `{"protected":true}`,
			WantName:            documentCore.DefaultBranch,
			RespCode:            http.StatusOK,
			Before:              *storedDoc(),
			Updated:             1,
			Metadata:            1,
			FetchDocumentBranch: 1,
			BeginTx:             1,
			Committed:           1,
			Rollback:            1,
		},
		"Successful update": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
					return branchDoc(_branchID), nil
				},
			},
			Body:                validBody,
			WantName:            "Renamed",
			RespCode:            http.StatusOK,
			Before:              *branchDoc(_branchID),
			Updated:             1,
			Metadata:            1,
			Jobs:                1,
			FetchDocumentBranch: 1,
			BeginTx:             1,
			Committed:           1,
			Rollback:            1,
		},
		"Name is stored without surrounding white space": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
					return branchDoc(_branchID), nil
				},
			},
			Body:                `{"name":"  Renamed ","protected":true}`,
			WantName:            "Renamed",
			RespCode:            http.StatusOK,
			Before:              *branchDoc(_branchID),
			Updated:             1,
			Metadata:            1,
			Jobs:                1,
			FetchDocumentBranch: 1,
			BeginTx:             1,
			Committed:           1,
			Rollback:            1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			tx := c.Tx
			if tx == nil {
				tx = &TxMock{}
			}

			queue := c.Queue
			if queue == nil {
				queue = &SearchQueueMock{}
			}

			c.DB.BeginTxFunc = testutil.StubBeginTx[sqlutil.Tx](tx, c.BeginErr)

			hdl, cnt := newTestHandler(c.DB, &fakePublisher{})
			hdl.searchQueue = queue

			rec := httptest.NewRecorder()

			hdl.UpdateDocumentBranch(rec, newRequest(http.MethodPut, c.Body, c.NoSession, c.OmitDoc, false))

			assert.Equal(t, c.RespCode, rec.Code)

			if c.RespJSON != "" {
				assert.JSONEq(t, c.RespJSON, rec.Body.String())
			}

			assert.Len(t, c.DB.FetchDocumentBranchCalls(), c.FetchDocumentBranch)

			for _, f := range c.DB.FetchDocumentBranchCalls() {
				assert.Equal(t, _documentID, f.DocID)
				assert.Equal(t, _branchID, f.BranchID)
				assert.Equal(t, "org1", f.OrganizationID)
			}

			assert.Len(t, c.DB.BeginTxCalls(), c.BeginTx)

			ff := tx.UpdateDocumentBranchMetadataCalls()
			require.Len(t, ff, c.Updated)

			for _, f := range ff {
				assert.Equal(t, documentCore.UserActor("u1"), f.Actor)
				assert.Equal(t, c.Before, f.Before)
			}

			assert.Len(t, tx.CommitCalls(), c.Committed)
			assert.Len(t, tx.RollbackCalls(), c.Rollback)

			qq := queue.EnqueueCalls()
			require.Len(t, qq, c.Jobs)
			assert.Equal(t, c.Metadata, cnt.metadata)

			if c.RespCode == http.StatusOK {
				assert.Equal(t, c.WantName, ff[0].After.BranchName)
				assert.True(t, ff[0].After.Protected)
			}

			// a rename resyncs the branch, since every entry carries the
			// branch name.
			if c.Jobs == 1 {
				assert.Same(t, tx, qq[0].Tx)
			}

			if c.Jobs == 1 && c.RespCode == http.StatusOK {
				assert.Equal(t, search.BranchScope("org1", _documentID, _branchID), qq[0].J)
			}
		})
	}
}

func Test_Handler_RecordDocumentBranchView(t *testing.T) {
	cc := map[string]struct {
		DB                        *DBMock
		NoSession                 bool
		OmitDoc                   bool
		OmitBranch                bool
		Query                     string
		RespCode                  int
		Upserted                  int
		From                      search.ViewFrom
		CheckDocumentBranchExists int
	}{
		"No session in context": {
			DB:        &DBMock{},
			NoSession: true,
			RespCode:  http.StatusUnauthorized,
		},
		"Invalid origin": {
			DB:       &DBMock{},
			Query:    "from=tree",
			RespCode: http.StatusBadRequest,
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
		"Error returned by DB.CheckDocumentBranchExists": {
			DB: &DBMock{
				CheckDocumentBranchExistsFunc: func(context.Context, xid.ID, xid.ID, string) error {
					return assert.AnError
				},
			},
			RespCode:                  http.StatusInternalServerError,
			CheckDocumentBranchExists: 1,
		},
		"Branch of another document": {
			DB: &DBMock{
				CheckDocumentBranchExistsFunc: func(context.Context, xid.ID, xid.ID, string) error {
					return sql.ErrNoRows
				},
			},
			RespCode:                  http.StatusNotFound,
			CheckDocumentBranchExists: 1,
		},
		"Error returned by DB.UpsertDocumentBranchView": {
			DB: &DBMock{
				CheckDocumentBranchExistsFunc: func(context.Context, xid.ID, xid.ID, string) error {
					return nil
				},
				UpsertDocumentBranchViewFunc: func(context.Context, string, string, xid.ID, search.ViewFrom, time.Time) error {
					return assert.AnError
				},
			},
			RespCode:                  http.StatusInternalServerError,
			Upserted:                  1,
			From:                      search.ViewFromAll,
			CheckDocumentBranchExists: 1,
		},
		"Successful record": {
			DB: &DBMock{
				CheckDocumentBranchExistsFunc: func(context.Context, xid.ID, xid.ID, string) error {
					return nil
				},
			},
			RespCode:                  http.StatusNoContent,
			Upserted:                  1,
			From:                      search.ViewFromAll,
			CheckDocumentBranchExists: 1,
		},
		"Successful record from search": {
			DB: &DBMock{
				CheckDocumentBranchExistsFunc: func(context.Context, xid.ID, xid.ID, string) error {
					return nil
				},
			},
			Query:                     "from=search",
			RespCode:                  http.StatusNoContent,
			Upserted:                  1,
			From:                      search.ViewFromSearch,
			CheckDocumentBranchExists: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			hdl, _ := newTestHandler(c.DB, &fakePublisher{})

			req := newRequest(http.MethodPost, "", c.NoSession, c.OmitDoc, c.OmitBranch)
			req.URL.RawQuery = c.Query

			rec := httptest.NewRecorder()

			hdl.RecordDocumentBranchView(rec, req)

			assert.Equal(t, c.RespCode, rec.Code)
			assert.Len(t, c.DB.CheckDocumentBranchExistsCalls(), c.CheckDocumentBranchExists)

			for _, f := range c.DB.CheckDocumentBranchExistsCalls() {
				assert.Equal(t, _documentID, f.DocID)
				assert.Equal(t, _branchID, f.BranchID)
				assert.Equal(t, "org1", f.OrganizationID)
			}

			ff := c.DB.UpsertDocumentBranchViewCalls()
			require.Len(t, ff, c.Upserted)

			if c.Upserted == 0 {
				return
			}

			assert.Equal(t, "u1", ff[0].UserID)
			assert.Equal(t, "org1", ff[0].OrganizationID)
			assert.Equal(t, _branchID, ff[0].BranchID)
			assert.Equal(t, c.From, ff[0].From)
			assert.False(t, ff[0].ViewedAt.IsZero())

			if c.RespCode == http.StatusNoContent {
				assert.Empty(t, rec.Body.String())
			}
		})
	}
}

func Test_Handler_FetchDocumentBranchViews(t *testing.T) {
	viewedAt := time.Date(2026, 10, 27, 8, 0, 0, 0, time.UTC)

	cc := map[string]struct {
		DB                        *DBMock
		NoSession                 bool
		OmitDoc                   bool
		OmitBranch                bool
		RespCode                  int
		RespJSON                  string
		CheckDocumentBranchExists int
		FetchDocumentBranchViews  int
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
		"Error returned by DB.CheckDocumentBranchExists": {
			DB: &DBMock{
				CheckDocumentBranchExistsFunc: func(context.Context, xid.ID, xid.ID, string) error {
					return assert.AnError
				},
			},
			RespCode:                  http.StatusInternalServerError,
			CheckDocumentBranchExists: 1,
		},
		"Branch of another document": {
			DB: &DBMock{
				CheckDocumentBranchExistsFunc: func(context.Context, xid.ID, xid.ID, string) error {
					return sql.ErrNoRows
				},
			},
			RespCode:                  http.StatusNotFound,
			RespJSON:                  `{"code":"general","message":"not found"}`,
			CheckDocumentBranchExists: 1,
		},
		"Error returned by DB.FetchDocumentBranchViews": {
			DB: &DBMock{
				CheckDocumentBranchExistsFunc: func(context.Context, xid.ID, xid.ID, string) error {
					return nil
				},
				FetchDocumentBranchViewsFunc: func(context.Context, xid.ID, string) ([]documentCore.BranchView, error) {
					return nil, assert.AnError
				},
			},
			RespCode:                  http.StatusInternalServerError,
			CheckDocumentBranchExists: 1,
			FetchDocumentBranchViews:  1,
		},
		"Successful fetch": {
			DB: &DBMock{
				CheckDocumentBranchExistsFunc: func(context.Context, xid.ID, xid.ID, string) error {
					return nil
				},
				FetchDocumentBranchViewsFunc: func(context.Context, xid.ID, string) ([]documentCore.BranchView, error) {
					return []documentCore.BranchView{
						{UserID: "u2", ViewedAt: viewedAt},
						{UserID: "u1", ViewedAt: viewedAt.Add(-time.Hour)},
					}, nil
				},
			},
			RespCode:                  http.StatusOK,
			RespJSON:                  `[{"userId":"u2","viewedAt":"2026-10-27T08:00:00Z"},{"userId":"u1","viewedAt":"2026-10-27T07:00:00Z"}]`,
			CheckDocumentBranchExists: 1,
			FetchDocumentBranchViews:  1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			hdl, _ := newTestHandler(c.DB, &fakePublisher{})

			rec := httptest.NewRecorder()

			hdl.FetchDocumentBranchViews(rec, newRequest(http.MethodGet, "", c.NoSession, c.OmitDoc, c.OmitBranch))

			assert.Equal(t, c.RespCode, rec.Code)
			assert.Len(t, c.DB.CheckDocumentBranchExistsCalls(), c.CheckDocumentBranchExists)

			for _, f := range c.DB.CheckDocumentBranchExistsCalls() {
				assert.Equal(t, _documentID, f.DocID)
				assert.Equal(t, _branchID, f.BranchID)
				assert.Equal(t, "org1", f.OrganizationID)
			}

			if c.RespJSON != "" {
				assert.JSONEq(t, c.RespJSON, rec.Body.String())
			}

			ff := c.DB.FetchDocumentBranchViewsCalls()
			require.Len(t, ff, c.FetchDocumentBranchViews)

			if c.FetchDocumentBranchViews == 0 {
				return
			}

			assert.Equal(t, _branchID, ff[0].BranchID)
			assert.Equal(t, "org1", ff[0].OrganizationID)
		})
	}
}

func Test_Handler_SearchDocumentBranch(t *testing.T) {
	dataSourceID := xid.New()

	chartPage := search.BranchPage{
		Hits: []search.Block{
			{
				ID:       _branchID.String() + "-p1",
				BranchID: _branchID,
				Type:     "paragraph",
				Text:     "<mark>lag</mark> grows",
			},
			{
				ID:       _branchID.String() + "-m1",
				BranchID: _branchID,
				Type:     "metricBlock",
				Text:     "<mark>Lag</mark>",
				Attrs: map[string]string{
					"dataSourceId":      dataSourceID.String(),
					"visualizationType": "bar",
				},
			},
		},
		TotalHits:     7,
		NextPageToken: null.StringFrom("next"),
	}

	// stubSearcher answers every branch search with the page or the error.
	stubSearcher := func(page search.BranchPage, err error) *SearcherMock {
		return &SearcherMock{
			SearchBranchFunc: func(context.Context, search.BranchQuery) (search.BranchPage, error) {
				return page, err
			},
		}
	}

	cc := map[string]struct {
		DB                        *DBMock
		Searcher                  *SearcherMock
		NoSession                 bool
		OmitDoc                   bool
		OmitBranch                bool
		Query                     string
		RespCode                  int
		RespJSON                  string
		Check                     func(*testing.T, *DBMock, *SearcherMock)
		CheckDocumentBranchExists int
		SearchBranch              int
	}{
		"No session in context": {
			DB:        &DBMock{},
			Searcher:  &SearcherMock{},
			NoSession: true,
			RespCode:  http.StatusUnauthorized,
		},
		"Missing document ID parameter": {
			DB:       &DBMock{},
			Searcher: &SearcherMock{},
			OmitDoc:  true,
			RespCode: http.StatusNotFound,
		},
		"Missing branch ID parameter": {
			DB:         &DBMock{},
			Searcher:   &SearcherMock{},
			OmitBranch: true,
			RespCode:   http.StatusNotFound,
		},
		"Invalid limit": {
			DB:       &DBMock{},
			Searcher: &SearcherMock{},
			Query:    "q=lag&limit=abc",
			RespCode: http.StatusBadRequest,
		},
		"Error returned by DB.CheckDocumentBranchExists": {
			DB: &DBMock{
				CheckDocumentBranchExistsFunc: func(context.Context, xid.ID, xid.ID, string) error {
					return assert.AnError
				},
			},
			Searcher:                  &SearcherMock{},
			Query:                     "q=lag",
			RespCode:                  http.StatusInternalServerError,
			CheckDocumentBranchExists: 1,
		},
		"Branch of another document": {
			DB: &DBMock{
				CheckDocumentBranchExistsFunc: func(context.Context, xid.ID, xid.ID, string) error {
					return sql.ErrNoRows
				},
			},
			Searcher: &SearcherMock{},
			Query:    "q=lag",
			RespCode: http.StatusNotFound,
			Check: func(t *testing.T, _ *DBMock, searcher *SearcherMock) {
				t.Helper()

				assert.Empty(t, searcher.SearchBranchCalls())
			},
			CheckDocumentBranchExists: 1,
		},
		"Error returned by Searcher.SearchBranch": {
			DB: &DBMock{
				CheckDocumentBranchExistsFunc: func(context.Context, xid.ID, xid.ID, string) error {
					return nil
				},
			},
			Searcher:                  stubSearcher(search.BranchPage{}, assert.AnError),
			Query:                     "q=lag",
			RespCode:                  http.StatusInternalServerError,
			CheckDocumentBranchExists: 1,
			SearchBranch:              1,
		},
		"Invalid query": {
			DB: &DBMock{
				CheckDocumentBranchExistsFunc: func(context.Context, xid.ID, xid.ID, string) error {
					return nil
				},
			},
			Searcher:                  stubSearcher(search.BranchPage{}, search.ErrInvalidQuery),
			RespCode:                  http.StatusBadRequest,
			CheckDocumentBranchExists: 1,
			SearchBranch:              1,
		},
		"Successful search": {
			DB: &DBMock{
				CheckDocumentBranchExistsFunc: func(context.Context, xid.ID, xid.ID, string) error {
					return nil
				},
			},
			Searcher: stubSearcher(search.BranchPage{
				Hits:      []search.Block{chartPage.Hits[0]},
				TotalHits: 1,
			}, nil),
			Query:    "q=lag&limit=5&nextToken=token",
			RespCode: http.StatusOK,
			RespJSON: `{
				"totalHits": 1,
				"nextToken": null,
				"hits": [{"id": "p1", "type": "paragraph", "text": "<mark>lag</mark> grows"}]
			}`,
			Check: func(t *testing.T, _ *DBMock, searcher *SearcherMock) {
				t.Helper()

				sf := searcher.SearchBranchCalls()
				require.Len(t, sf, 1)
				assert.Equal(t, search.BranchQuery{
					OrganizationID: "org1",
					BranchID:       _branchID,
					Query:          "lag",
					Limit:          5,
					PageToken:      "token",
				}, sf[0].Bq)
			},
			CheckDocumentBranchExists: 1,
			SearchBranch:              1,
		},
		"Successful search with charts": {
			DB: &DBMock{
				CheckDocumentBranchExistsFunc: func(context.Context, xid.ID, xid.ID, string) error {
					return nil
				},
			},
			Searcher: stubSearcher(chartPage, nil),
			Query:    "q=lag",
			RespCode: http.StatusOK,
			RespJSON: `{
				"totalHits": 7,
				"nextToken": "next",
				"hits": [
					{"id": "p1", "type": "paragraph", "text": "<mark>lag</mark> grows"},
					{
						"id": "m1",
						"type": "metricBlock",
						"text": "<mark>Lag</mark>",
						"attrs": {"dataSourceId": "` + dataSourceID.String() + `", "visualizationType": "bar"}
					}
				]
			}`,
			CheckDocumentBranchExists: 1,
			SearchBranch:              1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			hdl, _ := newTestHandler(c.DB, &fakePublisher{})
			hdl.searcher = c.Searcher

			req := newRequest(http.MethodGet, "", c.NoSession, c.OmitDoc, c.OmitBranch)
			req.URL.RawQuery = c.Query

			rec := httptest.NewRecorder()

			hdl.SearchDocumentBranch(rec, req)

			assert.Equal(t, c.RespCode, rec.Code)
			assert.Len(t, c.DB.CheckDocumentBranchExistsCalls(), c.CheckDocumentBranchExists)

			for _, f := range c.DB.CheckDocumentBranchExistsCalls() {
				assert.Equal(t, _documentID, f.DocID)
				assert.Equal(t, _branchID, f.BranchID)
				assert.Equal(t, "org1", f.OrganizationID)
			}

			assert.Len(t, c.Searcher.SearchBranchCalls(), c.SearchBranch)

			if c.RespJSON != "" {
				assert.JSONEq(t, c.RespJSON, rec.Body.String())
			}

			if c.Check != nil {
				c.Check(t, c.DB, c.Searcher)
			}
		})
	}
}
