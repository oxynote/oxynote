package document

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/access"
	documentCore "github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	"github.com/oxynote/oxynote/server/core/internal/notification"
	"github.com/oxynote/oxynote/server/core/internal/org"
	"github.com/oxynote/oxynote/server/core/internal/search"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	"github.com/oxynote/oxynote/server/core/pkg/sqlutil"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m, testutil.IgnoreBleveWorkers())
}

// fixed IDs used across test requests.
var (
	_documentID = xid.New()
	_branchID   = xid.New()
	_branchID2  = xid.New()

	_historyEntryID = xid.New()

	_dataSourceID = xid.New()
)

// fakePublisher captures published notifications.
type fakePublisher struct {
	calls []struct {
		OrganizationID string
		Core           notification.Core
		UserIDs        []string
	}
}

func (p *fakePublisher) PublishNotifications(organizationID string, nc notification.Core, userIDs ...string) {
	p.calls = append(p.calls, struct {
		OrganizationID string
		Core           notification.Core
		UserIDs        []string
	}{organizationID, nc, userIDs})
}

// callbackCounts tracks how many times each ws change callback fired.
type callbackCounts struct {
	tree, metadata, reviewers int
}

// newTestHandler builds a Handler with all ws change callbacks counting
// into the returned callbackCounts.
func newTestHandler(db DB, pub *fakePublisher) (*Handler, *callbackCounts) {
	cnt := &callbackCounts{}

	hdl := &Handler{
		log:            slog.New(slog.DiscardHandler),
		db:             db,
		notifPub:       pub,
		documentMan:    &ManagerMock{},
		hookMan:        &HookManagerMock{},
		searchQueue:    &SearchQueueMock{},
		tags:           &TagNotifierMock{},
		documentAccess: &AccessNotifierMock{},
	}

	hdl.tree.changeCallback = func(string) { cnt.tree++ }
	hdl.metadata.changeCallback = func(string, documentCore.Document) { cnt.metadata++ }
	hdl.reviewers.changeCallback = func(string, xid.ID) { cnt.reviewers++ }

	return hdl, cnt
}

// newRequest builds a request carrying a session and the standard chi
// parameters unless the respective omit flags are set.
func newRequest(method, body string, noSession, omitDoc, omitBranch bool) *http.Request {
	req := httptest.NewRequest(method, "http://test.com/", http.NoBody)

	if body != "" {
		req = httptest.NewRequest(method, "http://test.com/", strings.NewReader(body))
	}

	ctx := req.Context()

	if !noSession {
		ctx = auth.AddSessionToContext(ctx, auth.Session{
			UserID:               "u1",
			ActiveOrganizationID: "org1",
		})
	}

	if !omitDoc {
		ctx = testutil.AddChiCtx(ctx, "documentId", _documentID.String())
	}

	if !omitBranch {
		ctx = testutil.AddChiCtx(ctx, "branchId", _branchID.String())
	}

	return req.WithContext(ctx)
}

// storedDoc builds a stored document on its default branch.
func storedDoc() *documentCore.Document {
	return &documentCore.Document{
		ID:             _documentID,
		OrganizationID: "org1",
		BranchID:       _branchID,
		BranchName:     documentCore.DefaultBranch,
		DocumentName:   "Doc",
		Default:        true,
	}
}

// branchDoc builds a stored document on a non-default branch.
func branchDoc(branchID xid.ID) *documentCore.Document {
	return &documentCore.Document{
		ID:             _documentID,
		OrganizationID: "org1",
		BranchID:       branchID,
		BranchName:     "feature",
		DocumentName:   "Doc",
	}
}

// stubRules makes every document follow rules that give everyone the role.
func stubRules(everyone access.Role) func(context.Context, xid.ID, string) (access.Rules, error) {
	return func(context.Context, xid.ID, string) (access.Rules, error) {
		return access.Rules{Everyone: everyone}, nil
	}
}

// stubAccessIndex gives everyone the roles on the given top-level documents.
func stubAccessIndex(roles map[xid.ID]access.Role) func(context.Context, string) (access.Index, error) {
	ix := access.Index{
		Parents: make(map[xid.ID]null.Value[xid.ID], len(roles)),
		Rules:   make(map[xid.ID]access.Rules, len(roles)),
	}

	for id, role := range roles {
		ix.Parents[id] = null.Value[xid.ID]{}
		ix.Rules[id] = access.Rules{Everyone: role}
	}

	return func(context.Context, string) (access.Index, error) {
		return ix, nil
	}
}

// assertMemberRead checks that every member lookup was for the session's
// user and organization.
func assertMemberRead(t *testing.T, calls []struct {
	Ctx            context.Context
	OrganizationID string
	UserID         string
},
) {
	t.Helper()

	for _, call := range calls {
		assert.Equal(t, "u1", call.UserID)
		assert.Equal(t, "org1", call.OrganizationID)
	}
}

func Test_NewHandler(t *testing.T) {
	t.Parallel()

	db := &DBMock{}
	searcher := &SearcherMock{}
	queue := &SearchQueueMock{}
	pub := &fakePublisher{}
	man := &ManagerMock{}
	hookMan := &HookManagerMock{}
	realtime := &ConnectionResetterMock{}
	tags := &TagNotifierMock{}

	hdl := NewHandler(slog.New(slog.DiscardHandler), db, man, hookMan, searcher, queue, pub, realtime, tags)
	require.NotNil(t, hdl)
	assert.NotNil(t, hdl.log)
	assert.Same(t, db, hdl.db)
	assert.Same(t, man, hdl.documentMan)
	assert.Same(t, hookMan, hdl.hookMan)
	assert.Same(t, searcher, hdl.searcher)
	assert.Same(t, queue, hdl.searchQueue)
	assert.Same(t, pub, hdl.notifPub)
	assert.Same(t, realtime, hdl.realtime)
	assert.Same(t, tags, hdl.tags)
}

func Test_Handler_RequireDocumentAccess(t *testing.T) {
	cc := map[string]struct {
		DB        *DBMock
		NoSession bool
		OmitDoc   bool
		RespCode  int
		Lookups   int
		// Role is the role the next handler finds on the request. It is
		// empty when the next handler is not called.
		Role access.Role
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
		"Error returned by DB.FetchDocumentRules": {
			DB: &DBMock{
				FetchDocumentRulesFunc: func(context.Context, xid.ID, string) (access.Rules, error) {
					return access.Rules{}, assert.AnError
				},
			},
			RespCode: http.StatusInternalServerError,
			Lookups:  1,
		},
		"Document hidden from the caller": {
			DB: &DBMock{
				FetchDocumentRulesFunc: stubRules(access.RoleHidden),
			},
			RespCode: http.StatusNotFound,
			Lookups:  1,
		},
		"Viewer of the document": {
			DB: &DBMock{
				FetchDocumentRulesFunc: stubRules(access.RoleViewer),
			},
			RespCode: http.StatusTeapot,
			Lookups:  1,
			Role:     access.RoleViewer,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			hdl, _ := newTestHandler(c.DB, &fakePublisher{})

			var role access.Role

			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var err error

				role, err = extractDocumentRole(r.Context())
				assert.NoError(t, err)

				w.WriteHeader(http.StatusTeapot)
			})

			rec := httptest.NewRecorder()

			hdl.RequireDocumentAccess(next).
				ServeHTTP(rec, newRequest(http.MethodGet, "", c.NoSession, c.OmitDoc, true))

			assert.Equal(t, c.RespCode, rec.Code)
			assert.Equal(t, c.Role, role)

			assertMemberRead(t, c.DB.FetchOrganizationMemberRoleCalls())

			ff := c.DB.FetchDocumentRulesCalls()
			require.Len(t, ff, c.Lookups)

			for _, f := range ff {
				assert.Equal(t, "org1", f.OrganizationID)
				assert.Equal(t, _documentID, f.DocumentID)
			}
		})
	}
}

func Test_Handler_RequireDocumentRole(t *testing.T) {
	cc := map[string]struct {
		Role     access.Role
		RespCode int
		RespJSON string
	}{
		"No stored role": {
			RespCode: http.StatusInternalServerError,
		},
		"Role below the least role": {
			Role:     access.RoleViewer,
			RespCode: http.StatusForbidden,
			RespJSON: `{"code":"document_access.insufficient_role","message":"your role on this document does not allow this"}`,
		},
		"Role at the least role": {
			Role:     access.RoleEditor,
			RespCode: http.StatusTeapot,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			hdl, _ := newTestHandler(&DBMock{}, &fakePublisher{})

			next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusTeapot)
			})

			req := newRequest(http.MethodGet, "", false, false, true)
			if c.Role != "" {
				req = req.WithContext(context.WithValue(req.Context(), _contextKeyDocumentRole, c.Role))
			}

			rec := httptest.NewRecorder()

			hdl.RequireDocumentRole(access.RoleEditor)(next).ServeHTTP(rec, req)

			assert.Equal(t, c.RespCode, rec.Code)

			if c.RespJSON != "" {
				assert.JSONEq(t, c.RespJSON, rec.Body.String())
			}
		})
	}
}

func Test_Handler_FetchDocumentMaintainers(t *testing.T) {
	cc := map[string]struct {
		DB                       *DBMock
		NoSession                bool
		OmitDoc                  bool
		RespCode                 int
		RespJSON                 string
		FetchDocumentMaintainers int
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
		"Error returned by DB.FetchDocumentMaintainers": {
			DB: &DBMock{
				FetchDocumentMaintainersFunc: func(context.Context, xid.ID, string) ([]string, error) {
					return nil, errors.New("boom")
				},
			},
			RespCode:                 http.StatusInternalServerError,
			FetchDocumentMaintainers: 1,
		},
		"Successful fetch": {
			DB: &DBMock{
				FetchDocumentMaintainersFunc: func(context.Context, xid.ID, string) ([]string, error) {
					return []string{"u1", "u2"}, nil
				},
			},
			RespCode:                 http.StatusOK,
			RespJSON:                 `["u1","u2"]`,
			FetchDocumentMaintainers: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			hdl, _ := newTestHandler(c.DB, &fakePublisher{})

			rec := httptest.NewRecorder()

			hdl.FetchDocumentMaintainers(rec, newRequest(http.MethodGet, "", c.NoSession, c.OmitDoc, true))

			assert.Equal(t, c.RespCode, rec.Code)
			assert.Len(t, c.DB.FetchDocumentMaintainersCalls(), c.FetchDocumentMaintainers)

			if c.RespJSON != "" {
				assert.JSONEq(t, c.RespJSON, rec.Body.String())
			}
		})
	}
}

func Test_Handler_VerifyDocumentAccess(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		NoSession bool
		Role      access.Role
		RespCode  int
		RespJSON  string
	}{
		"No session in context": {
			NoSession: true,
			Role:      access.RoleEditor,
			RespCode:  http.StatusUnauthorized,
			RespJSON:  `{"code":"account.not_authenticated","message":"not authenticated"}`,
		},
		"No stored role": {
			RespCode: http.StatusInternalServerError,
		},
		"Successful fetch": {
			Role:     access.RoleEditor,
			RespCode: http.StatusOK,
			RespJSON: `{"role":"editor"}`,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			hdl, _ := newTestHandler(&DBMock{}, &fakePublisher{})

			req := newRequest(http.MethodGet, "", c.NoSession, false, true)
			if c.Role != "" {
				req = req.WithContext(context.WithValue(req.Context(), _contextKeyDocumentRole, c.Role))
			}

			rec := httptest.NewRecorder()

			hdl.VerifyDocumentAccess(rec, req)

			assert.Equal(t, c.RespCode, rec.Code)

			if c.RespJSON != "" {
				assert.JSONEq(t, c.RespJSON, rec.Body.String())
			}
		})
	}
}

func Test_Handler_FetchBranchReviewers(t *testing.T) {
	cc := map[string]struct {
		DB                      *DBMock
		NoSession               bool
		OmitDoc                 bool
		OmitBranch              bool
		RespCode                int
		FetchDocumentByBranchID int
		FetchBranchReviewers    int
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
		"Error returned by DB.FetchDocumentByBranchID": {
			DB: &DBMock{
				FetchDocumentByBranchIDFunc: func(context.Context, xid.ID, string) (*documentCore.Document, error) {
					return nil, errors.New("boom")
				},
			},
			RespCode:                http.StatusInternalServerError,
			FetchDocumentByBranchID: 1,
		},
		"Branch of another document": {
			DB: &DBMock{
				FetchDocumentByBranchIDFunc: func(context.Context, xid.ID, string) (*documentCore.Document, error) {
					doc := storedDoc()
					doc.ID = xid.New()

					return doc, nil
				},
			},
			RespCode:                http.StatusNotFound,
			FetchDocumentByBranchID: 1,
		},
		"Error returned by DB.FetchBranchReviewers": {
			DB: &DBMock{
				FetchBranchReviewersFunc: func(context.Context, xid.ID, string) ([]documentCore.BranchReviewer, error) {
					return nil, errors.New("boom")
				},
			},
			RespCode:                http.StatusInternalServerError,
			FetchDocumentByBranchID: 1,
			FetchBranchReviewers:    1,
		},
		"Successful fetch": {
			DB: &DBMock{
				FetchBranchReviewersFunc: func(context.Context, xid.ID, string) ([]documentCore.BranchReviewer, error) {
					return []documentCore.BranchReviewer{{BranchID: _branchID, UserID: "u2"}}, nil
				},
			},
			RespCode:                http.StatusOK,
			FetchDocumentByBranchID: 1,
			FetchBranchReviewers:    1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			if c.DB.FetchDocumentByBranchIDFunc == nil {
				c.DB.FetchDocumentByBranchIDFunc = func(context.Context, xid.ID, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				}
			}

			hdl, _ := newTestHandler(c.DB, &fakePublisher{})

			rec := httptest.NewRecorder()

			hdl.FetchBranchReviewers(rec, newRequest(http.MethodGet, "", c.NoSession, c.OmitDoc, c.OmitBranch))

			assert.Equal(t, c.RespCode, rec.Code)
			assert.Len(t, c.DB.FetchDocumentByBranchIDCalls(), c.FetchDocumentByBranchID)
			assert.Len(t, c.DB.FetchBranchReviewersCalls(), c.FetchBranchReviewers)

			if c.RespCode == http.StatusOK {
				assert.Contains(t, rec.Body.String(), `"u2"`)
			}
		})
	}
}

func Test_Handler_RequestBranchReviewer(t *testing.T) {
	validBody := `{"userId":"u2"}`

	// memberDB serves the branch.
	memberDB := func() *DBMock {
		return &DBMock{
			FetchDocumentByBranchIDFunc: func(context.Context, xid.ID, string) (*documentCore.Document, error) {
				return storedDoc(), nil
			},
		}
	}

	// reports stubs a reviewer write that reports the given change.
	reports := func(changed bool) func(context.Context, documentCore.BranchReviewer) (bool, error) {
		return func(context.Context, documentCore.BranchReviewer) (bool, error) {
			return changed, nil
		}
	}

	cc := map[string]struct {
		DB *DBMock
		// ReviewerRole, MemberErr and RulesErr answer the lookup of the
		// requested reviewer's role.
		ReviewerRole            access.Role
		MemberErr               error
		RulesErr                error
		Tx                      *TxMock
		BeginErr                error
		NoSession               bool
		OmitDoc                 bool
		Body                    string
		RespCode                int
		RespJSON                string
		Inserted                int
		Updated                 int
		Notified                int
		Reviewers               int
		FetchDocumentByBranchID int
		// FetchDocumentRules counts the role lookups of the requested
		// reviewer.
		FetchDocumentRules int
		BeginTx            int
		Entries            int
		Committed          int
		Rollback           int
		// ApprovalReset tells whether the request cleared an approval.
		ApprovalReset bool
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
		"Error returned by DB.FetchDocumentByBranchID": {
			DB: &DBMock{
				FetchDocumentByBranchIDFunc: func(context.Context, xid.ID, string) (*documentCore.Document, error) {
					return nil, errors.New("boom")
				},
			},
			Tx:                      &TxMock{},
			Body:                    validBody,
			RespCode:                http.StatusInternalServerError,
			FetchDocumentByBranchID: 1,
		},
		"Branch of another document": {
			DB: &DBMock{
				FetchDocumentByBranchIDFunc: func(context.Context, xid.ID, string) (*documentCore.Document, error) {
					doc := storedDoc()
					doc.ID = xid.New()

					return doc, nil
				},
			},
			Tx:                      &TxMock{},
			Body:                    validBody,
			RespCode:                http.StatusNotFound,
			FetchDocumentByBranchID: 1,
		},
		"Invalid JSON body": {
			DB: &DBMock{
				FetchDocumentByBranchIDFunc: func(context.Context, xid.ID, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx:                      &TxMock{},
			Body:                    "{",
			RespCode:                http.StatusBadRequest,
			FetchDocumentByBranchID: 1,
		},
		"Not an organization member": {
			DB:                      memberDB(),
			MemberErr:               sql.ErrNoRows,
			Tx:                      &TxMock{},
			Body:                    validBody,
			RespCode:                http.StatusBadRequest,
			RespJSON:                `{"code":"document_access.reviewer_no_access","message":"the reviewer cannot see this document"}`,
			FetchDocumentByBranchID: 1,
		},
		"Error returned by DB.FetchDocumentRules": {
			DB:                      memberDB(),
			RulesErr:                assert.AnError,
			Tx:                      &TxMock{},
			Body:                    validBody,
			RespCode:                http.StatusInternalServerError,
			FetchDocumentByBranchID: 1,
			FetchDocumentRules:      1,
		},
		"Reviewer cannot see the document": {
			DB:                      memberDB(),
			ReviewerRole:            access.RoleHidden,
			Tx:                      &TxMock{},
			Body:                    validBody,
			RespCode:                http.StatusBadRequest,
			RespJSON:                `{"code":"document_access.reviewer_no_access","message":"the reviewer cannot see this document"}`,
			FetchDocumentByBranchID: 1,
			FetchDocumentRules:      1,
		},
		"Error returned by DB.BeginTx": {
			DB:                      memberDB(),
			ReviewerRole:            access.RoleViewer,
			Tx:                      &TxMock{},
			BeginErr:                errors.New("boom"),
			Body:                    validBody,
			RespCode:                http.StatusInternalServerError,
			FetchDocumentByBranchID: 1,
			FetchDocumentRules:      1,
			BeginTx:                 1,
		},
		"Error returned by Tx.UpdateBranchReviewer": {
			DB:           memberDB(),
			ReviewerRole: access.RoleViewer,
			Tx: &TxMock{
				UpdateBranchReviewerFunc: func(context.Context, documentCore.BranchReviewer) (bool, error) {
					return false, errors.New("boom")
				},
			},
			Body:                    validBody,
			RespCode:                http.StatusInternalServerError,
			Updated:                 1,
			FetchDocumentByBranchID: 1,
			FetchDocumentRules:      1,
			BeginTx:                 1,
			Rollback:                1,
		},
		"Error returned by Tx.InsertBranchReviewer": {
			DB:           memberDB(),
			ReviewerRole: access.RoleViewer,
			Tx: &TxMock{
				InsertBranchReviewerFunc: func(context.Context, documentCore.BranchReviewer) (bool, error) {
					return false, errors.New("boom")
				},
			},
			Body:                    validBody,
			RespCode:                http.StatusInternalServerError,
			Updated:                 1,
			Inserted:                1,
			FetchDocumentByBranchID: 1,
			FetchDocumentRules:      1,
			BeginTx:                 1,
			Rollback:                1,
		},
		"Error returned by Tx.InsertDocumentActivityEntries": {
			DB:           memberDB(),
			ReviewerRole: access.RoleViewer,
			Tx: &TxMock{
				InsertBranchReviewerFunc: reports(true),
				InsertDocumentActivityEntriesFunc: func(context.Context, ...activity.Entry) error {
					return errors.New("boom")
				},
			},
			Body:                    validBody,
			RespCode:                http.StatusInternalServerError,
			Updated:                 1,
			Inserted:                1,
			FetchDocumentByBranchID: 1,
			FetchDocumentRules:      1,
			BeginTx:                 1,
			Entries:                 1,
			Rollback:                1,
		},
		"Error returned by Tx.Commit": {
			DB:           memberDB(),
			ReviewerRole: access.RoleViewer,
			Tx: &TxMock{
				InsertBranchReviewerFunc: reports(true),
				CommitFunc: func() error {
					return errors.New("boom")
				},
			},
			Body:                    validBody,
			RespCode:                http.StatusInternalServerError,
			Updated:                 1,
			Inserted:                1,
			FetchDocumentByBranchID: 1,
			FetchDocumentRules:      1,
			BeginTx:                 1,
			Entries:                 1,
			Committed:               1,
			Rollback:                1,
		},
		"Existing reviewer requested again": {
			DB:                      memberDB(),
			ReviewerRole:            access.RoleViewer,
			Tx:                      &TxMock{},
			Body:                    validBody,
			RespCode:                http.StatusCreated,
			Inserted:                1,
			Updated:                 2,
			Notified:                1,
			Reviewers:               1,
			FetchDocumentByBranchID: 1,
			FetchDocumentRules:      1,
			BeginTx:                 1,
			Entries:                 1,
			Committed:               1,
			Rollback:                1,
		},
		"Approved reviewer requested again": {
			DB:                      memberDB(),
			ReviewerRole:            access.RoleViewer,
			Tx:                      &TxMock{UpdateBranchReviewerFunc: reports(true)},
			Body:                    validBody,
			RespCode:                http.StatusCreated,
			Updated:                 1,
			Notified:                1,
			Reviewers:               1,
			FetchDocumentByBranchID: 1,
			FetchDocumentRules:      1,
			BeginTx:                 1,
			Entries:                 1,
			Committed:               1,
			Rollback:                1,
			ApprovalReset:           true,
		},
		"New reviewer request": {
			DB:           memberDB(),
			ReviewerRole: access.RoleViewer,
			Tx: &TxMock{
				InsertBranchReviewerFunc: reports(true),
			},
			Body:                    validBody,
			RespCode:                http.StatusCreated,
			Updated:                 1,
			Inserted:                1,
			Notified:                1,
			Reviewers:               1,
			FetchDocumentByBranchID: 1,
			FetchDocumentRules:      1,
			BeginTx:                 1,
			Entries:                 1,
			Committed:               1,
			Rollback:                1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			c.DB.BeginTxFunc = testutil.StubBeginTx[sqlutil.Tx](c.Tx, c.BeginErr)

			c.DB.FetchOrganizationMemberRoleFunc = func(context.Context, string, string) (org.Role, error) {
				return org.RoleMember, c.MemberErr
			}
			c.DB.FetchDocumentRulesFunc = func(context.Context, xid.ID, string) (access.Rules, error) {
				return access.Rules{Everyone: c.ReviewerRole}, c.RulesErr
			}

			pub := &fakePublisher{}
			hdl, cnt := newTestHandler(c.DB, pub)

			rec := httptest.NewRecorder()

			hdl.RequestBranchReviewer(rec, newRequest(http.MethodPost, c.Body, c.NoSession, c.OmitDoc, false))

			assert.Equal(t, c.RespCode, rec.Code)

			if c.RespJSON != "" {
				assert.JSONEq(t, c.RespJSON, rec.Body.String())
			}

			assert.Len(t, c.DB.FetchDocumentByBranchIDCalls(), c.FetchDocumentByBranchID)

			for _, m := range c.DB.FetchOrganizationMemberRoleCalls() {
				assert.Equal(t, "u2", m.UserID)
				assert.Equal(t, "org1", m.OrganizationID)
			}

			rr := c.DB.FetchDocumentRulesCalls()
			require.Len(t, rr, c.FetchDocumentRules)

			for _, r := range rr {
				assert.Equal(t, "org1", r.OrganizationID)
				assert.Equal(t, _documentID, r.DocumentID)
			}

			assert.Len(t, c.DB.BeginTxCalls(), c.BeginTx)
			assert.Len(t, c.Tx.InsertBranchReviewerCalls(), c.Inserted)
			assert.Len(t, c.Tx.UpdateBranchReviewerCalls(), c.Updated)
			assert.Len(t, c.Tx.CommitCalls(), c.Committed)
			assert.Len(t, c.Tx.RollbackCalls(), c.Rollback)
			require.Len(t, pub.calls, c.Notified)
			assert.Equal(t, c.Reviewers, cnt.reviewers)

			if c.Notified > 0 {
				assert.Equal(t, []string{"u2"}, pub.calls[0].UserIDs)
			}

			ee := c.Tx.InsertDocumentActivityEntriesCalls()
			require.Len(t, ee, c.Entries)

			if c.Entries == 0 {
				return
			}

			require.Len(t, ee[0].Entries, 1)
			assert.Equal(t, activity.TypeReviewRequested, ee[0].Entries[0].Type)
			assert.Equal(t, activity.UserActor("u1"), ee[0].Entries[0].Actor)
			assert.Equal(t, activity.NewTarget(activity.TargetKindUser, "u2"), ee[0].Entries[0].Target)
			assert.Equal(t, null.ValueFrom(_branchID), ee[0].Entries[0].BranchID)

			md := activity.Metadata{}
			if c.ApprovalReset {
				md[activity.MetaKeyApprovalReset] = true
			}

			assert.Equal(t, md, ee[0].Entries[0].Metadata)
		})
	}
}

func Test_Handler_RemoveBranchReviewer(t *testing.T) {
	// branchDB serves the branch the request names.
	branchDB := func() *DBMock {
		return &DBMock{
			FetchDocumentByBranchIDFunc: func(context.Context, xid.ID, string) (*documentCore.Document, error) {
				return storedDoc(), nil
			},
		}
	}

	// removed reports the user as a reviewer the delete removed.
	removed := func(context.Context, xid.ID, string, string) (bool, error) {
		return true, nil
	}

	cc := map[string]struct {
		DB                      *DBMock
		Tx                      *TxMock
		BeginErr                error
		NoSession               bool
		OmitDoc                 bool
		Query                   string
		RespCode                int
		Deleted                 int
		Reviewers               int
		FetchDocumentByBranchID int
		BeginTx                 int
		Entries                 int
		Committed               int
		Rollback                int
	}{
		"No session in context": {
			DB:        &DBMock{},
			Tx:        &TxMock{},
			NoSession: true,
			Query:     "?userId=u2",
			RespCode:  http.StatusUnauthorized,
		},
		"Missing document ID parameter": {
			DB:       &DBMock{},
			Tx:       &TxMock{},
			OmitDoc:  true,
			Query:    "?userId=u2",
			RespCode: http.StatusNotFound,
		},
		"Missing user ID query parameter": {
			DB:       &DBMock{},
			Tx:       &TxMock{},
			RespCode: http.StatusBadRequest,
		},
		"Error returned by DB.FetchDocumentByBranchID": {
			DB: &DBMock{
				FetchDocumentByBranchIDFunc: func(context.Context, xid.ID, string) (*documentCore.Document, error) {
					return nil, errors.New("boom")
				},
			},
			Tx:                      &TxMock{},
			Query:                   "?userId=u2",
			RespCode:                http.StatusInternalServerError,
			FetchDocumentByBranchID: 1,
		},
		"Branch of another document": {
			DB: &DBMock{
				FetchDocumentByBranchIDFunc: func(context.Context, xid.ID, string) (*documentCore.Document, error) {
					doc := storedDoc()
					doc.ID = xid.New()

					return doc, nil
				},
			},
			Tx:                      &TxMock{},
			Query:                   "?userId=u2",
			RespCode:                http.StatusNotFound,
			FetchDocumentByBranchID: 1,
		},
		"Error returned by DB.BeginTx": {
			DB:                      branchDB(),
			Tx:                      &TxMock{},
			BeginErr:                errors.New("boom"),
			Query:                   "?userId=u2",
			RespCode:                http.StatusInternalServerError,
			FetchDocumentByBranchID: 1,
			BeginTx:                 1,
		},
		"Error returned by Tx.DeleteBranchReviewer": {
			DB: branchDB(),
			Tx: &TxMock{
				DeleteBranchReviewerFunc: func(context.Context, xid.ID, string, string) (bool, error) {
					return false, errors.New("boom")
				},
			},
			Query:                   "?userId=u2",
			RespCode:                http.StatusInternalServerError,
			Deleted:                 1,
			FetchDocumentByBranchID: 1,
			BeginTx:                 1,
			Rollback:                1,
		},
		"Error returned by Tx.InsertDocumentActivityEntries": {
			DB: branchDB(),
			Tx: &TxMock{
				DeleteBranchReviewerFunc: removed,
				InsertDocumentActivityEntriesFunc: func(context.Context, ...activity.Entry) error {
					return errors.New("boom")
				},
			},
			Query:                   "?userId=u2",
			RespCode:                http.StatusInternalServerError,
			Deleted:                 1,
			FetchDocumentByBranchID: 1,
			BeginTx:                 1,
			Entries:                 1,
			Rollback:                1,
		},
		"Error returned by Tx.Commit": {
			DB: branchDB(),
			Tx: &TxMock{
				DeleteBranchReviewerFunc: removed,
				CommitFunc: func() error {
					return errors.New("boom")
				},
			},
			Query:                   "?userId=u2",
			RespCode:                http.StatusInternalServerError,
			Deleted:                 1,
			FetchDocumentByBranchID: 1,
			BeginTx:                 1,
			Entries:                 1,
			Committed:               1,
			Rollback:                1,
		},
		"User who is not a reviewer records no entry": {
			DB:                      branchDB(),
			Tx:                      &TxMock{},
			Query:                   "?userId=u2",
			RespCode:                http.StatusNoContent,
			Deleted:                 1,
			Reviewers:               1,
			FetchDocumentByBranchID: 1,
			BeginTx:                 1,
			Committed:               1,
			Rollback:                1,
		},
		"Successful removal": {
			DB:                      branchDB(),
			Tx:                      &TxMock{DeleteBranchReviewerFunc: removed},
			Query:                   "?userId=u2",
			RespCode:                http.StatusNoContent,
			Deleted:                 1,
			Reviewers:               1,
			FetchDocumentByBranchID: 1,
			BeginTx:                 1,
			Entries:                 1,
			Committed:               1,
			Rollback:                1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			c.DB.BeginTxFunc = testutil.StubBeginTx[sqlutil.Tx](c.Tx, c.BeginErr)

			hdl, cnt := newTestHandler(c.DB, &fakePublisher{})

			req := httptest.NewRequest(http.MethodDelete, "http://test.com/"+c.Query, http.NoBody)

			ctx := req.Context()

			if !c.NoSession {
				ctx = auth.AddSessionToContext(ctx, auth.Session{
					UserID:               "u1",
					ActiveOrganizationID: "org1",
				})
			}

			if !c.OmitDoc {
				ctx = testutil.AddChiCtx(ctx, "documentId", _documentID.String())
			}

			ctx = testutil.AddChiCtx(ctx, "branchId", _branchID.String())

			rec := httptest.NewRecorder()

			hdl.RemoveBranchReviewer(rec, req.WithContext(ctx))

			assert.Equal(t, c.RespCode, rec.Code)
			assert.Len(t, c.DB.FetchDocumentByBranchIDCalls(), c.FetchDocumentByBranchID)
			assert.Len(t, c.DB.BeginTxCalls(), c.BeginTx)
			assert.Len(t, c.Tx.DeleteBranchReviewerCalls(), c.Deleted)
			assert.Len(t, c.Tx.CommitCalls(), c.Committed)
			assert.Len(t, c.Tx.RollbackCalls(), c.Rollback)
			assert.Equal(t, c.Reviewers, cnt.reviewers)

			ee := c.Tx.InsertDocumentActivityEntriesCalls()
			require.Len(t, ee, c.Entries)

			if c.Entries == 0 {
				return
			}

			require.Len(t, ee[0].Entries, 1)
			assert.Equal(t, activity.TypeReviewWithdrawn, ee[0].Entries[0].Type)
			assert.Equal(t, activity.UserActor("u1"), ee[0].Entries[0].Actor)
			assert.Equal(t, activity.NewTarget(activity.TargetKindUser, "u2"), ee[0].Entries[0].Target)
		})
	}
}

func Test_Handler_UpdateBranchReviewApproval(t *testing.T) {
	validBody := `{"approved":true}`

	// branchDB serves the branch the request names.
	branchDB := func() *DBMock {
		return &DBMock{
			FetchDocumentByBranchIDFunc: func(context.Context, xid.ID, string) (*documentCore.Document, error) {
				return storedDoc(), nil
			},
		}
	}

	// reports stubs a reviewer write that reports the given change.
	reports := func(changed bool) func(context.Context, documentCore.BranchReviewer) (bool, error) {
		return func(context.Context, documentCore.BranchReviewer) (bool, error) {
			return changed, nil
		}
	}

	cc := map[string]struct {
		DB                      *DBMock
		Tx                      *TxMock
		BeginErr                error
		NoSession               bool
		Body                    string
		RespCode                int
		Inserted                int
		Updated                 int
		Reviewers               int
		FetchDocumentByBranchID int
		BeginTx                 int
		Entries                 int
		Committed               int
		Rollback                int
		EntryType               activity.Type
		// Approved is the approval the update stores.
		Approved bool
	}{
		"No session in context": {
			DB:        &DBMock{},
			Tx:        &TxMock{},
			NoSession: true,
			Body:      validBody,
			RespCode:  http.StatusUnauthorized,
		},
		"Error returned by DB.FetchDocumentByBranchID": {
			DB: &DBMock{
				FetchDocumentByBranchIDFunc: func(context.Context, xid.ID, string) (*documentCore.Document, error) {
					return nil, errors.New("boom")
				},
			},
			Tx:                      &TxMock{},
			Body:                    validBody,
			RespCode:                http.StatusInternalServerError,
			FetchDocumentByBranchID: 1,
		},
		"Branch of another document": {
			DB: &DBMock{
				FetchDocumentByBranchIDFunc: func(context.Context, xid.ID, string) (*documentCore.Document, error) {
					doc := storedDoc()
					doc.ID = xid.New()

					return doc, nil
				},
			},
			Tx:                      &TxMock{},
			Body:                    validBody,
			RespCode:                http.StatusNotFound,
			FetchDocumentByBranchID: 1,
		},
		"Invalid JSON body": {
			DB:                      branchDB(),
			Tx:                      &TxMock{},
			Body:                    "{",
			RespCode:                http.StatusBadRequest,
			FetchDocumentByBranchID: 1,
		},
		"Error returned by DB.BeginTx": {
			DB:                      branchDB(),
			Tx:                      &TxMock{},
			BeginErr:                errors.New("boom"),
			Body:                    validBody,
			RespCode:                http.StatusInternalServerError,
			FetchDocumentByBranchID: 1,
			BeginTx:                 1,
		},
		"Error returned by Tx.UpdateBranchReviewer": {
			DB: branchDB(),
			Tx: &TxMock{
				UpdateBranchReviewerFunc: func(context.Context, documentCore.BranchReviewer) (bool, error) {
					return false, errors.New("boom")
				},
			},
			Body:                    validBody,
			RespCode:                http.StatusInternalServerError,
			Updated:                 1,
			FetchDocumentByBranchID: 1,
			BeginTx:                 1,
			Rollback:                1,
		},
		"Error returned by Tx.InsertBranchReviewer": {
			DB: branchDB(),
			Tx: &TxMock{
				InsertBranchReviewerFunc: func(context.Context, documentCore.BranchReviewer) (bool, error) {
					return false, errors.New("boom")
				},
			},
			Body:                    validBody,
			RespCode:                http.StatusInternalServerError,
			Updated:                 1,
			Inserted:                1,
			FetchDocumentByBranchID: 1,
			BeginTx:                 1,
			Rollback:                1,
		},
		"Error returned by Tx.InsertDocumentActivityEntries": {
			DB: branchDB(),
			Tx: &TxMock{
				UpdateBranchReviewerFunc: reports(true),
				InsertDocumentActivityEntriesFunc: func(context.Context, ...activity.Entry) error {
					return errors.New("boom")
				},
			},
			Body:                    validBody,
			RespCode:                http.StatusInternalServerError,
			Updated:                 1,
			FetchDocumentByBranchID: 1,
			BeginTx:                 1,
			Entries:                 1,
			Rollback:                1,
			EntryType:               activity.TypeReviewApproved,
		},
		"Error returned by Tx.Commit": {
			DB: branchDB(),
			Tx: &TxMock{
				UpdateBranchReviewerFunc: reports(true),
				CommitFunc: func() error {
					return errors.New("boom")
				},
			},
			Body:                    validBody,
			RespCode:                http.StatusInternalServerError,
			Updated:                 1,
			FetchDocumentByBranchID: 1,
			BeginTx:                 1,
			Entries:                 1,
			Committed:               1,
			Rollback:                1,
			EntryType:               activity.TypeReviewApproved,
		},
		"Existing reviewer approval": {
			DB:                      branchDB(),
			Tx:                      &TxMock{UpdateBranchReviewerFunc: reports(true)},
			Body:                    validBody,
			RespCode:                http.StatusOK,
			Updated:                 1,
			Reviewers:               1,
			FetchDocumentByBranchID: 1,
			BeginTx:                 1,
			Entries:                 1,
			Committed:               1,
			Approved:                true,
			Rollback:                1,
			EntryType:               activity.TypeReviewApproved,
		},
		"Approving again records no entry": {
			DB:                      branchDB(),
			Tx:                      &TxMock{},
			Body:                    validBody,
			RespCode:                http.StatusOK,
			Updated:                 2,
			Inserted:                1,
			Reviewers:               1,
			FetchDocumentByBranchID: 1,
			BeginTx:                 1,
			Committed:               1,
			Approved:                true,
			Rollback:                1,
		},
		"Existing reviewer takes the approval back": {
			DB:                      branchDB(),
			Tx:                      &TxMock{UpdateBranchReviewerFunc: reports(true)},
			Body:                    `{"approved":false}`,
			RespCode:                http.StatusOK,
			Updated:                 1,
			Reviewers:               1,
			FetchDocumentByBranchID: 1,
			BeginTx:                 1,
			Entries:                 1,
			Committed:               1,
			Rollback:                1,
			EntryType:               activity.TypeReviewUnapproved,
		},
		"Unapproving as a non-reviewer adds no reviewer and records nothing": {
			DB:                      branchDB(),
			Tx:                      &TxMock{},
			Body:                    `{"approved":false}`,
			RespCode:                http.StatusOK,
			Updated:                 1,
			Reviewers:               1,
			FetchDocumentByBranchID: 1,
			BeginTx:                 1,
			Committed:               1,
			Rollback:                1,
		},
		"New reviewer approval": {
			DB:                      branchDB(),
			Tx:                      &TxMock{InsertBranchReviewerFunc: reports(true)},
			Body:                    validBody,
			RespCode:                http.StatusOK,
			Updated:                 1,
			Inserted:                1,
			Reviewers:               1,
			FetchDocumentByBranchID: 1,
			BeginTx:                 1,
			Entries:                 1,
			Committed:               1,
			Approved:                true,
			Rollback:                1,
			EntryType:               activity.TypeReviewApproved,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			c.DB.BeginTxFunc = testutil.StubBeginTx[sqlutil.Tx](c.Tx, c.BeginErr)

			hdl, cnt := newTestHandler(c.DB, &fakePublisher{})

			rec := httptest.NewRecorder()

			hdl.UpdateBranchReviewApproval(rec, newRequest(http.MethodPut, c.Body, c.NoSession, false, false))

			assert.Equal(t, c.RespCode, rec.Code)
			assert.Len(t, c.DB.FetchDocumentByBranchIDCalls(), c.FetchDocumentByBranchID)
			assert.Len(t, c.DB.BeginTxCalls(), c.BeginTx)
			assert.Len(t, c.Tx.InsertBranchReviewerCalls(), c.Inserted)
			assert.Len(t, c.Tx.UpdateBranchReviewerCalls(), c.Updated)
			assert.Len(t, c.Tx.CommitCalls(), c.Committed)
			assert.Len(t, c.Tx.RollbackCalls(), c.Rollback)
			assert.Equal(t, c.Reviewers, cnt.reviewers)

			// PreviouslyApproved is deliberately not asserted: the update
			// query persists currently_approved alone, so whatever the
			// handler puts in that field never reaches the row.
			if c.Updated > 0 && c.RespCode == http.StatusOK {
				assert.Equal(t, c.Approved, c.Tx.UpdateBranchReviewerCalls()[0].Reviewer.CurrentlyApproved)
			}

			ee := c.Tx.InsertDocumentActivityEntriesCalls()
			require.Len(t, ee, c.Entries)

			if c.Entries == 0 {
				return
			}

			require.Len(t, ee[0].Entries, 1)
			assert.Equal(t, c.EntryType, ee[0].Entries[0].Type)
			assert.Equal(t, activity.UserActor("u1"), ee[0].Entries[0].Actor)
			assert.Equal(t, activity.Target{}, ee[0].Entries[0].Target)
		})
	}
}

func Test_Handler_FetchDocumentTree(t *testing.T) {
	hiddenID := xid.New()
	tree := func(context.Context, string) (documentCore.Summaries, error) {
		return documentCore.Summaries{
			{ID: _documentID, DocumentName: "Doc"},
			{ID: hiddenID, DocumentName: "Hidden"},
		}, nil
	}

	cc := map[string]struct {
		DB                *DBMock
		NoSession         bool
		RespCode          int
		RespJSON          string
		FetchDocumentTree int
		FetchAccessIndex  int
	}{
		"No session in context": {
			DB:        &DBMock{},
			NoSession: true,
			RespCode:  http.StatusUnauthorized,
		},
		"Error returned by DB.FetchDocumentTree": {
			DB: &DBMock{
				FetchDocumentTreeFunc: func(context.Context, string) (documentCore.Summaries, error) {
					return nil, errors.New("boom")
				},
			},
			RespCode:          http.StatusInternalServerError,
			FetchDocumentTree: 1,
		},
		"Error returned by DB.FetchAccessIndex": {
			DB: &DBMock{
				FetchAccessIndexFunc: func(context.Context, string) (access.Index, error) {
					return access.Index{}, assert.AnError
				},
				FetchDocumentTreeFunc: tree,
			},
			RespCode:          http.StatusInternalServerError,
			FetchDocumentTree: 1,
			FetchAccessIndex:  1,
		},
		"Successful fetch of the documents the member is shown": {
			DB: &DBMock{
				FetchDocumentTreeFunc: tree,
				FetchAccessIndexFunc: stubAccessIndex(map[xid.ID]access.Role{
					_documentID: access.RoleViewer,
				}),
			},
			RespCode:          http.StatusOK,
			RespJSON:          `[{"id":"` + _documentID.String() + `","documentName":"Doc","defaultBranchId":null,"icon":"","protected":false,"role":"viewer"}]`,
			FetchDocumentTree: 1,
			FetchAccessIndex:  1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			hdl, _ := newTestHandler(c.DB, &fakePublisher{})

			rec := httptest.NewRecorder()

			hdl.FetchDocumentTree(rec, newRequest(http.MethodGet, "", c.NoSession, true, true))

			assert.Equal(t, c.RespCode, rec.Code)
			assert.Len(t, c.DB.FetchDocumentTreeCalls(), c.FetchDocumentTree)

			assert.Len(t, c.DB.FetchAccessIndexCalls(), c.FetchAccessIndex)
			assertMemberRead(t, c.DB.FetchOrganizationMemberRoleCalls())

			if c.RespJSON != "" {
				assert.JSONEq(t, c.RespJSON, rec.Body.String())
			}
		})
	}
}

func Test_Handler_SetAccessNotifier(t *testing.T) {
	t.Parallel()

	hdl := &Handler{}
	documentAccess := &AccessNotifierMock{}

	hdl.SetAccessNotifier(documentAccess)
	assert.Same(t, documentAccess, hdl.documentAccess)
}

func Test_Handler_UpdateDocumentTree(t *testing.T) {
	sameParentBody := `{"id":"` + _documentID.String() + `","sortIndex":0}`
	newParentID := xid.New()
	newParentBody := `{"id":"` + _documentID.String() + `","parentId":"` + newParentID.String() + `","sortIndex":0}`
	insufficientRole := `{"code":"document_access.insufficient_role","message":"your role on this document does not allow this"}`

	// the sibling is shown to a member and the hidden page is not.
	siblingID, hiddenID := xid.New(), xid.New()

	// moved reports whether the document already has its new parent.
	var moved bool

	cc := map[string]struct {
		DB                                  *DBMock
		Tx                                  *TxMock
		BeginErr                            error
		NoSession                           bool
		Body                                string
		RespCode                            int
		RespJSON                            string
		Committed                           int
		TreeCbs                             int
		AccessChanges                       int
		TagTreeCbs                          int
		BeginTx                             int
		FetchDocument                       int
		LockOrganization                    int
		FetchAccessIndex                    int
		FetchDocumentTreeByDocumentParentID int
		UpdateDocumentTree                  int
		UpdateDocumentParentID              int
		Rollback                            int
		ResetConnections                    int
		Check                               func(*testing.T, *httptest.ResponseRecorder, *TxMock)
	}{
		"No session in context": {
			DB:        &DBMock{},
			Tx:        &TxMock{},
			NoSession: true,
			Body:      sameParentBody,
			RespCode:  http.StatusUnauthorized,
		},
		"Invalid JSON body": {
			DB:       &DBMock{},
			Tx:       &TxMock{},
			Body:     "{",
			RespCode: http.StatusBadRequest,
		},
		"Error returned by DB.BeginTx": {
			DB: &DBMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx:            &TxMock{},
			BeginErr:      errors.New("boom"),
			Body:          sameParentBody,
			RespCode:      http.StatusInternalServerError,
			BeginTx:       1,
			FetchDocument: 1,
		},
		"Error returned by DB.FetchDocument": {
			DB: &DBMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return nil, errors.New("boom")
				},
			},
			Tx:            &TxMock{},
			Body:          sameParentBody,
			RespCode:      http.StatusInternalServerError,
			FetchDocument: 1,
		},
		"Document missing from tree": {
			DB: &DBMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx: &TxMock{
				FetchDocumentTreeByDocumentParentIDFunc: func(context.Context, null.Value[xid.ID], string) (documentCore.Summaries, error) {
					return documentCore.Summaries{{ID: siblingID}}, nil
				},
			},
			Body:                                sameParentBody,
			RespCode:                            http.StatusNotFound,
			FetchAccessIndex:                    1,
			BeginTx:                             1,
			FetchDocument:                       1,
			LockOrganization:                    1,
			UpdateDocumentParentID:              1,
			FetchDocumentTreeByDocumentParentID: 1,
			Rollback:                            1,
		},
		"Error returned by Tx.UpdateDocumentTree": {
			DB: &DBMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx: &TxMock{
				FetchDocumentTreeByDocumentParentIDFunc: func(context.Context, null.Value[xid.ID], string) (documentCore.Summaries, error) {
					return documentCore.Summaries{{ID: _documentID}, {ID: siblingID}}, nil
				},
				UpdateDocumentTreeFunc: func(context.Context, documentCore.Summaries, string) error {
					return errors.New("boom")
				},
			},
			Body:                                sameParentBody,
			RespCode:                            http.StatusInternalServerError,
			FetchAccessIndex:                    1,
			BeginTx:                             1,
			FetchDocument:                       1,
			LockOrganization:                    1,
			UpdateDocumentParentID:              1,
			FetchDocumentTreeByDocumentParentID: 1,
			UpdateDocumentTree:                  1,
			Rollback:                            1,
		},
		"Error returned by Tx.Commit": {
			DB: &DBMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx: &TxMock{
				FetchDocumentTreeByDocumentParentIDFunc: func(context.Context, null.Value[xid.ID], string) (documentCore.Summaries, error) {
					return documentCore.Summaries{{ID: _documentID}, {ID: siblingID}}, nil
				},
				CommitFunc: func() error {
					return errors.New("boom")
				},
			},
			Body:                                sameParentBody,
			RespCode:                            http.StatusInternalServerError,
			Committed:                           1,
			FetchAccessIndex:                    1,
			BeginTx:                             1,
			FetchDocument:                       1,
			LockOrganization:                    1,
			UpdateDocumentParentID:              1,
			FetchDocumentTreeByDocumentParentID: 1,
			UpdateDocumentTree:                  1,
			Rollback:                            1,
		},
		"Successful reorder within the same parent": {
			DB: &DBMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx: &TxMock{
				FetchDocumentTreeByDocumentParentIDFunc: func(context.Context, null.Value[xid.ID], string) (documentCore.Summaries, error) {
					return documentCore.Summaries{{ID: _documentID}, {ID: siblingID}}, nil
				},
			},
			Body:                                sameParentBody,
			RespCode:                            http.StatusOK,
			Committed:                           1,
			TreeCbs:                             1,
			FetchAccessIndex:                    1,
			BeginTx:                             1,
			FetchDocument:                       1,
			LockOrganization:                    1,
			UpdateDocumentParentID:              1,
			FetchDocumentTreeByDocumentParentID: 1,
			UpdateDocumentTree:                  1,
			Rollback:                            1,
		},
		"Successful move to a new parent": {
			DB: &DBMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
				FetchInheritingDocumentIDsFunc: func(context.Context, xid.ID, string) ([]xid.ID, error) {
					return []xid.ID{_documentID}, nil
				},
			},
			Tx: &TxMock{
				FetchDocumentTreeByDocumentParentIDFunc: func(_ context.Context, parentID null.Value[xid.ID], _ string) (documentCore.Summaries, error) {
					if parentID.Valid {
						// the new parent's children, the moved one last.
						return documentCore.Summaries{{ID: siblingID}, {ID: _documentID, DocumentName: "Doc"}}, nil
					}

					// the old (root) subtree still holding the document.
					return documentCore.Summaries{{ID: _documentID}, {ID: siblingID}}, nil
				},
			},
			Body:                                newParentBody,
			RespCode:                            http.StatusOK,
			Committed:                           1,
			TreeCbs:                             1,
			AccessChanges:                       1,
			TagTreeCbs:                          1,
			FetchAccessIndex:                    1,
			BeginTx:                             1,
			FetchDocument:                       1,
			LockOrganization:                    1,
			UpdateDocumentParentID:              1,
			FetchDocumentTreeByDocumentParentID: 1,
			UpdateDocumentTree:                  1,
			Rollback:                            1,
			ResetConnections:                    1,
		},
		"New parent does not exist": {
			DB: &DBMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx: &TxMock{
				FetchDocumentRulesFunc: func(_ context.Context, id xid.ID, _ string) (access.Rules, error) {
					if id == newParentID {
						return access.Rules{}, sql.ErrNoRows
					}

					return access.Rules{Everyone: access.RoleAdmin}, nil
				},
			},
			Body:             newParentBody,
			RespCode:         http.StatusNotFound,
			FetchDocument:    1,
			LockOrganization: 1,
			BeginTx:          1,
			Rollback:         1,
		},
		"Error returned by Tx.LockOrganization": {
			DB: &DBMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx: &TxMock{
				LockOrganizationFunc: func(context.Context, string) error {
					return assert.AnError
				},
			},
			Body:             sameParentBody,
			RespCode:         http.StatusInternalServerError,
			FetchDocument:    1,
			LockOrganization: 1,
			BeginTx:          1,
			Rollback:         1,
		},
		"Editor moves under a new parent": {
			DB: &DBMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx: &TxMock{
				FetchDocumentRulesFunc: stubRules(access.RoleEditor),
			},
			Body:             newParentBody,
			RespCode:         http.StatusForbidden,
			RespJSON:         insufficientRole,
			FetchDocument:    1,
			LockOrganization: 1,
			BeginTx:          1,
			Rollback:         1,
		},
		"New parent is the document or its descendant": {
			DB: &DBMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx: &TxMock{
				UpdateDocumentParentIDFunc: func(context.Context, activity.Actor, xid.ID, null.Value[xid.ID], null.Value[xid.ID], string) error {
					return documentCore.ErrInvalidParent
				},
			},
			Body:                   newParentBody,
			RespCode:               http.StatusBadRequest,
			BeginTx:                1,
			FetchDocument:          1,
			LockOrganization:       1,
			UpdateDocumentParentID: 1,
			Rollback:               1,
		},
		"Error returned by Tx.UpdateDocumentParentID": {
			DB: &DBMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx: &TxMock{
				FetchDocumentTreeByDocumentParentIDFunc: func(_ context.Context, parentID null.Value[xid.ID], _ string) (documentCore.Summaries, error) {
					if parentID.Valid {
						return documentCore.Summaries{{ID: siblingID}, {ID: _documentID, DocumentName: "Doc"}}, nil
					}

					return documentCore.Summaries{{ID: _documentID}, {ID: siblingID}}, nil
				},
				UpdateDocumentParentIDFunc: func(context.Context, activity.Actor, xid.ID, null.Value[xid.ID], null.Value[xid.ID], string) error {
					return errors.New("boom")
				},
			},
			Body:                   newParentBody,
			RespCode:               http.StatusInternalServerError,
			BeginTx:                1,
			FetchDocument:          1,
			LockOrganization:       1,
			UpdateDocumentParentID: 1,
			Rollback:               1,
		},
		"Error returned by Tx.FetchAccessIndex": {
			DB: &DBMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx: &TxMock{
				FetchAccessIndexFunc: func(context.Context, string) (access.Index, error) {
					return access.Index{}, assert.AnError
				},
				FetchDocumentTreeByDocumentParentIDFunc: func(context.Context, null.Value[xid.ID], string) (documentCore.Summaries, error) {
					return documentCore.Summaries{{ID: _documentID}, {ID: siblingID}}, nil
				},
			},
			Body:                                sameParentBody,
			RespCode:                            http.StatusInternalServerError,
			BeginTx:                             1,
			FetchDocument:                       1,
			LockOrganization:                    1,
			UpdateDocumentParentID:              1,
			FetchAccessIndex:                    1,
			FetchDocumentTreeByDocumentParentID: 1,
			Rollback:                            1,
		},
		// the member is admin on the document through its old place and
		// only editor under the new parent.
		"Move gives the document the role of its new parent": {
			DB: &DBMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
				FetchInheritingDocumentIDsFunc: func(context.Context, xid.ID, string) ([]xid.ID, error) {
					return []xid.ID{_documentID}, nil
				},
			},
			Tx: &TxMock{
				UpdateDocumentParentIDFunc: func(context.Context, activity.Actor, xid.ID, null.Value[xid.ID], null.Value[xid.ID], string) error {
					moved = true

					return nil
				},
				FetchAccessIndexFunc: func(ctx context.Context, organizationID string) (access.Index, error) {
					role := access.RoleAdmin
					if moved {
						role = access.RoleEditor
					}

					return stubAccessIndex(map[xid.ID]access.Role{
						_documentID: role,
						siblingID:   access.RoleViewer,
					})(ctx, organizationID)
				},
				FetchDocumentTreeByDocumentParentIDFunc: func(_ context.Context, parentID null.Value[xid.ID], _ string) (documentCore.Summaries, error) {
					if parentID.Valid {
						return documentCore.Summaries{{ID: siblingID}, {ID: _documentID, DocumentName: "Doc"}}, nil
					}

					return documentCore.Summaries{{ID: _documentID}, {ID: siblingID}}, nil
				},
			},
			Body:                                newParentBody,
			RespCode:                            http.StatusOK,
			Committed:                           1,
			TreeCbs:                             1,
			TagTreeCbs:                          1,
			AccessChanges:                       1,
			FetchAccessIndex:                    1,
			BeginTx:                             1,
			FetchDocument:                       1,
			LockOrganization:                    1,
			UpdateDocumentParentID:              1,
			FetchDocumentTreeByDocumentParentID: 1,
			UpdateDocumentTree:                  1,
			Rollback:                            1,
			ResetConnections:                    1,
			Check: func(t *testing.T, rec *httptest.ResponseRecorder, tx *TxMock) {
				t.Helper()

				// the move starts from the parent the access check saw.
				uu := tx.UpdateDocumentParentIDCalls()
				require.Len(t, uu, 1)
				assert.Equal(t, activity.UserActor("u1"), uu[0].Actor)
				assert.Equal(t, storedDoc().ParentID, uu[0].FromID)
				assert.Equal(t, null.ValueFrom(newParentID), uu[0].ToID)

				assert.JSONEq(t, `[`+
					`{"id":"`+_documentID.String()+`","documentName":"Doc","defaultBranchId":null,"icon":"","protected":false,"role":"editor"},`+
					`{"id":"`+siblingID.String()+`","documentName":"","defaultBranchId":null,"icon":"","protected":false,"role":"viewer"}`+
					`]`, rec.Body.String())
			},
		},
		"Reorder keeps a hidden sibling in place": {
			DB: &DBMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx: &TxMock{
				FetchDocumentTreeByDocumentParentIDFunc: func(context.Context, null.Value[xid.ID], string) (documentCore.Summaries, error) {
					return documentCore.Summaries{{ID: hiddenID}, {ID: siblingID}, {ID: _documentID}}, nil
				},
			},
			Body:                                sameParentBody,
			RespCode:                            http.StatusOK,
			Committed:                           1,
			TreeCbs:                             1,
			BeginTx:                             1,
			FetchDocument:                       1,
			LockOrganization:                    1,
			UpdateDocumentParentID:              1,
			FetchAccessIndex:                    1,
			FetchDocumentTreeByDocumentParentID: 1,
			UpdateDocumentTree:                  1,
			Rollback:                            1,
			Check: func(t *testing.T, rec *httptest.ResponseRecorder, tx *TxMock) {
				t.Helper()

				// the member moved the document first among the two
				// pages they are shown. The hidden one stays first.
				uu := tx.UpdateDocumentTreeCalls()
				require.Len(t, uu, 1)
				assert.Equal(t, documentCore.Summaries{{ID: hiddenID}, {ID: _documentID}, {ID: siblingID}}, uu[0].Ss)

				assert.JSONEq(t, `[`+
					`{"id":"`+_documentID.String()+`","documentName":"","defaultBranchId":null,"icon":"","protected":false,"role":"editor"},`+
					`{"id":"`+siblingID.String()+`","documentName":"","defaultBranchId":null,"icon":"","protected":false,"role":"viewer"}`+
					`]`, rec.Body.String())
			},
		},
		"Response carries the swapped ordering": {
			DB: &DBMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx: &TxMock{
				FetchDocumentTreeByDocumentParentIDFunc: func(context.Context, null.Value[xid.ID], string) (documentCore.Summaries, error) {
					return documentCore.Summaries{{ID: siblingID}, {ID: _documentID}}, nil
				},
			},
			Body:                                sameParentBody,
			RespCode:                            http.StatusOK,
			Committed:                           1,
			TreeCbs:                             1,
			FetchAccessIndex:                    1,
			BeginTx:                             1,
			FetchDocument:                       1,
			LockOrganization:                    1,
			UpdateDocumentParentID:              1,
			FetchDocumentTreeByDocumentParentID: 1,
			UpdateDocumentTree:                  1,
			Rollback:                            1,
			Check: func(t *testing.T, rec *httptest.ResponseRecorder, _ *TxMock) {
				t.Helper()

				// the persisted ordering is the swapped one, so the client
				// must not be handed back the ordering it asked to change.
				var got documentCore.Summaries

				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
				require.Len(t, got, 2)
				assert.Equal(t, _documentID, got[0].ID)
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			c.DB.BeginTxFunc = testutil.StubBeginTx[sqlutil.Tx](c.Tx, c.BeginErr)

			if c.Tx.FetchDocumentRulesFunc == nil {
				c.Tx.FetchDocumentRulesFunc = stubRules(access.RoleAdmin)
			}

			// after the move the member is shown the document and its
			// sibling, and not the hidden page.
			if c.Tx.FetchAccessIndexFunc == nil {
				c.Tx.FetchAccessIndexFunc = stubAccessIndex(map[xid.ID]access.Role{
					_documentID: access.RoleEditor,
					siblingID:   access.RoleViewer,
				})
			}

			hdl, cnt := newTestHandler(c.DB, &fakePublisher{})

			realtime := &ConnectionResetterMock{}
			hdl.realtime = realtime

			rec := httptest.NewRecorder()

			hdl.UpdateDocumentTree(rec, newRequest(http.MethodPut, c.Body, c.NoSession, true, true))

			assert.Equal(t, c.RespCode, rec.Code)

			if c.RespJSON != "" {
				assert.JSONEq(t, c.RespJSON, rec.Body.String())
			}

			assert.Len(t, c.DB.BeginTxCalls(), c.BeginTx)
			assert.Len(t, c.DB.FetchDocumentCalls(), c.FetchDocument)
			assert.Len(t, c.Tx.LockOrganizationCalls(), c.LockOrganization)
			assert.Len(t, c.Tx.FetchAccessIndexCalls(), c.FetchAccessIndex)
			assert.Len(t, c.Tx.FetchDocumentTreeByDocumentParentIDCalls(), c.FetchDocumentTreeByDocumentParentID)
			assert.Len(t, c.Tx.UpdateDocumentTreeCalls(), c.UpdateDocumentTree)
			assert.Len(t, c.Tx.UpdateDocumentParentIDCalls(), c.UpdateDocumentParentID)
			assert.Len(t, c.Tx.CommitCalls(), c.Committed)
			assert.Len(t, c.Tx.RollbackCalls(), c.Rollback)
			assert.Equal(t, c.TreeCbs, cnt.tree)
			assert.Len(t, hdl.tags.(*TagNotifierMock).NotifyTreeChangeCalls(), c.TagTreeCbs)

			// the document's own rules are checked first, then the ones of a
			// new parent.
			for i, call := range c.Tx.FetchDocumentRulesCalls() {
				assert.Equal(t, "org1", call.OrganizationID)
				assert.Equal(t, []xid.ID{_documentID, newParentID}[i], call.DocumentID)
			}

			// notifyDocumentMoved has its own test of what is announced.
			assert.Len(t, hdl.documentAccess.(*AccessNotifierMock).NotifyDocumentAccessChangeCalls(), c.AccessChanges)

			assertMemberRead(t, c.Tx.FetchOrganizationMemberRoleCalls())

			// access is read through the transaction, under the lock.
			assert.Empty(t, c.DB.FetchOrganizationMemberRoleCalls())

			// a move drops the connections to the document and to every
			// document that follows its rules.
			ii := c.DB.FetchInheritingDocumentIDsCalls()
			require.Len(t, ii, c.ResetConnections)

			rr := realtime.ResetConnectionsCalls()
			require.Len(t, rr, c.ResetConnections)

			if c.ResetConnections > 0 {
				assert.Equal(t, _documentID, ii[0].ID)
				assert.Equal(t, "org1", ii[0].OrganizationID)
				assert.Equal(t, []xid.ID{_documentID}, rr[0].DocumentIDs)
				assert.Nil(t, rr[0].UserIDs)
			}

			if c.Check != nil {
				c.Check(t, rec, c.Tx)
			}
		})
	}
}

func Test_Handler_SearchDocuments(t *testing.T) {
	updatedAt := time.Date(2026, 10, 4, 9, 12, 41, 0, time.UTC)

	doc := documentCore.Document{
		ID:             _documentID,
		OrganizationID: "org1",
		BranchID:       _branchID,
		BranchName:     documentCore.DefaultBranch,
		DocumentName:   "Shipments",
		Icon:           "truck",
		Default:        true,
		UpdatedAt:      updatedAt,
		LastUpdatedBy:  null.StringFrom("u2"),
	}

	docJSON := `{
		"id": "` + _documentID.String() + `",
		"title": "Shipments",
		"titleHtml": null,
		"icon": "truck",
		"branch": {"id": "` + _branchID.String() + `", "name": "main", "default": true},
		"updatedAt": "2026-10-04T09:12:41Z",
		"updatedBy": "u2"
	}`

	chart := search.Block{
		ID:       _branchID.String() + "-m1",
		BranchID: _branchID,
		Type:     "metricBlock",
		Text:     "<mark>Shipments</mark> per minute",
		Attrs: map[string]string{
			"dataSourceId":      _dataSourceID.String(),
			"visualizationType": "timeseries",
		},
	}

	// stubSearcher answers every search with the page or the error.
	stubSearcher := func(page search.GroupPage, err error) *SearcherMock {
		return &SearcherMock{
			SearchGroupsFunc: func(context.Context, search.GroupQuery) (search.GroupPage, error) {
				return page, err
			},
		}
	}

	paragraphPage := search.GroupPage{
		Groups: []search.Group{
			{
				DocumentID: _documentID,
				BranchID:   _branchID,
				Hits: []search.Block{
					{
						ID:       _branchID.String() + "-p1",
						BranchID: _branchID,
						Type:     "paragraph",
						Text:     "<mark>shipment</mark> events",
					},
				},
				TotalHits:     4,
				NextHitsToken: null.StringFrom("more"),
			},
		},
		TotalHits:      1,
		TotalDocuments: 1,
		NextPageToken:  null.StringFrom("next"),
	}

	// the member views the document and not the hidden one.
	hiddenID := xid.New()
	viewable := stubAccessIndex(map[xid.ID]access.Role{
		_documentID: access.RoleViewer,
		hiddenID:    access.RoleHidden,
	})

	chartPage := search.GroupPage{
		Groups: []search.Group{
			{
				DocumentID: _documentID,
				BranchID:   _branchID,
				Hits:       []search.Block{chart},
				TotalHits:  1,
			},
		},
		TotalHits:      1,
		TotalDocuments: 1,
	}

	cc := map[string]struct {
		DB                        *DBMock
		Searcher                  *SearcherMock
		NoSession                 bool
		Query                     string
		RespCode                  int
		RespJSON                  string
		SearchGroups              int
		FetchDocumentsByBranchIDs int
		Check                     func(*testing.T, *DBMock, *SearcherMock)
	}{
		"No session in context": {
			DB:        &DBMock{},
			Searcher:  &SearcherMock{},
			NoSession: true,
			Query:     "?q=shipment",
			RespCode:  http.StatusUnauthorized,
		},
		"Invalid limit": {
			DB:       &DBMock{},
			Searcher: &SearcherMock{},
			Query:    "?q=shipment&limit=abc",
			RespCode: http.StatusBadRequest,
		},
		"Invalid current document id": {
			DB:       &DBMock{},
			Searcher: &SearcherMock{},
			Query:    "?q=shipment&currentDocId=nope",
			RespCode: http.StatusBadRequest,
		},
		"Empty current document id": {
			DB:       &DBMock{},
			Searcher: &SearcherMock{},
			Query:    "?q=shipment&currentDocId=",
			RespCode: http.StatusBadRequest,
		},
		"Error returned by DB.FetchAccessIndex": {
			DB: &DBMock{
				FetchAccessIndexFunc: func(context.Context, string) (access.Index, error) {
					return access.Index{}, assert.AnError
				},
			},
			Searcher: &SearcherMock{},
			Query:    "?q=shipment",
			RespCode: http.StatusInternalServerError,
		},
		"Short query": {
			DB:           &DBMock{},
			Searcher:     stubSearcher(search.GroupPage{}, search.ErrInvalidQuery),
			Query:        "?q=a",
			RespCode:     http.StatusBadRequest,
			SearchGroups: 1,
		},
		"Error returned by Searcher.SearchGroups": {
			DB:           &DBMock{},
			Searcher:     stubSearcher(search.GroupPage{}, assert.AnError),
			Query:        "?q=shipment",
			RespCode:     http.StatusInternalServerError,
			SearchGroups: 1,
		},
		"Invalid page token": {
			DB:           &DBMock{},
			Searcher:     stubSearcher(search.GroupPage{}, search.ErrInvalidPageToken),
			Query:        "?q=shipment&nextToken=nope",
			RespCode:     http.StatusBadRequest,
			SearchGroups: 1,
		},
		"Error returned by DB.FetchDocumentsByBranchIDs": {
			DB: &DBMock{
				FetchDocumentsByBranchIDsFunc: func(context.Context, []xid.ID, string) ([]documentCore.Document, error) {
					return nil, assert.AnError
				},
			},
			Searcher:                  stubSearcher(paragraphPage, nil),
			Query:                     "?q=shipment",
			RespCode:                  http.StatusInternalServerError,
			SearchGroups:              1,
			FetchDocumentsByBranchIDs: 1,
		},
		"Successful search": {
			DB: &DBMock{
				FetchAccessIndexFunc: viewable,
				FetchDocumentsByBranchIDsFunc: func(context.Context, []xid.ID, string) ([]documentCore.Document, error) {
					return []documentCore.Document{doc}, nil
				},
			},
			Searcher: stubSearcher(paragraphPage, nil),
			Query:    "?q=shipment&limit=500&hitsLimit=5&currentDocId=" + _documentID.String() + "&nextToken=token",
			RespCode: http.StatusOK,
			RespJSON: `{
				"total": {"hits": 1, "documents": 1, "capped": false},
				"nextToken": "next",
				"results": [{
					"document": ` + docJSON + `,
					"hits": [{"id": "p1", "type": "paragraph", "text": "<mark>shipment</mark> events"}],
					"totalHits": 4,
					"nextHitsToken": "more"
				}]
			}`,
			SearchGroups:              1,
			FetchDocumentsByBranchIDs: 1,
			Check: func(t *testing.T, db *DBMock, searcher *SearcherMock) {
				t.Helper()

				sf := searcher.SearchGroupsCalls()
				require.Len(t, sf, 1)
				assert.Equal(t, search.GroupQuery{
					OrganizationID:    "org1",
					Query:             "shipment",
					CurrentDocumentID: null.ValueFrom(_documentID),
					Limit:             search.GroupLimitMax,
					HitsLimit:         5,
					PageToken:         "token",
					Documents:         search.DocumentFilter{IDs: []xid.ID{hiddenID}},
				}, sf[0].Gq)

				df := db.FetchDocumentsByBranchIDsCalls()
				require.Len(t, df, 1)
				assert.Equal(t, []xid.ID{_branchID}, df[0].BranchIDs)
				assert.Equal(t, "org1", df[0].OrganizationID)
			},
		},
		"Successful search with charts": {
			DB: &DBMock{
				FetchDocumentsByBranchIDsFunc: func(context.Context, []xid.ID, string) ([]documentCore.Document, error) {
					return []documentCore.Document{doc}, nil
				},
			},
			Searcher: stubSearcher(chartPage, nil),
			Query:    "?q=shipment",
			RespCode: http.StatusOK,
			RespJSON: `{
				"total": {"hits": 1, "documents": 1, "capped": false},
				"nextToken": null,
				"results": [{
					"document": ` + docJSON + `,
					"hits": [{
						"id": "m1",
						"type": "metricBlock",
						"text": "<mark>Shipments</mark> per minute",
						"attrs": {"dataSourceId": "` + _dataSourceID.String() + `", "visualizationType": "timeseries"}
					}],
					"totalHits": 1,
					"nextHitsToken": null
				}]
			}`,
			SearchGroups:              1,
			FetchDocumentsByBranchIDs: 1,
			Check: func(t *testing.T, _ *DBMock, searcher *SearcherMock) {
				t.Helper()

				sf := searcher.SearchGroupsCalls()
				require.Len(t, sf, 1)
				assert.False(t, sf[0].Gq.CurrentDocumentID.Valid)
				assert.Equal(t, search.GroupLimitDefault, sf[0].Gq.Limit)
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			hdl, _ := newTestHandler(c.DB, &fakePublisher{})
			hdl.searcher = c.Searcher

			req := httptest.NewRequest(http.MethodGet, "http://test.com/"+c.Query, http.NoBody)

			if !c.NoSession {
				req = req.WithContext(auth.AddSessionToContext(req.Context(), auth.Session{
					UserID:               "u1",
					ActiveOrganizationID: "org1",
				}))
			}

			rec := httptest.NewRecorder()

			hdl.SearchDocuments(rec, req)

			assert.Equal(t, c.RespCode, rec.Code)
			assert.Len(t, c.Searcher.SearchGroupsCalls(), c.SearchGroups)
			assert.Len(t, c.DB.FetchDocumentsByBranchIDsCalls(), c.FetchDocumentsByBranchIDs)
			assertMemberRead(t, c.DB.FetchOrganizationMemberRoleCalls())

			if c.RespJSON != "" {
				assert.JSONEq(t, c.RespJSON, rec.Body.String())
			}

			if c.Check != nil {
				c.Check(t, c.DB, c.Searcher)
			}
		})
	}
}

func Test_Handler_FetchRecentlyViewedDocuments(t *testing.T) {
	doc := search.RecentDocument{
		ID:             _documentID,
		OrganizationID: "org1",
		BranchID:       _branchID,
		BranchName:     documentCore.DefaultBranch,
		DocumentName:   "Shipments",
		Icon:           "truck",
		Default:        true,
		UpdatedAt:      time.Date(2026, 10, 4, 9, 12, 41, 0, time.UTC),
		LastUpdatedBy:  null.StringFrom("u2"),
		ViewedAt:       time.Date(2026, 10, 7, 8, 0, 0, 0, time.UTC),
	}

	hidden := doc
	hidden.ID = xid.New()

	cc := map[string]struct {
		DB        *DBMock
		NoSession bool
		Query     string
		RespCode  int
		RespJSON  string
		From      search.ViewFrom
		Limit     int
	}{
		"No session in context": {
			DB:        &DBMock{},
			NoSession: true,
			RespCode:  http.StatusUnauthorized,
		},
		"Invalid limit": {
			DB:       &DBMock{},
			Query:    "?limit=abc",
			RespCode: http.StatusBadRequest,
		},
		"Invalid origin": {
			DB:       &DBMock{},
			Query:    "?from=tree",
			RespCode: http.StatusBadRequest,
		},
		"Error returned by DB.FetchRecentlyViewedDocuments": {
			DB: &DBMock{
				FetchRecentlyViewedDocumentsFunc: func(context.Context, string, string, search.ViewFrom, int) ([]search.RecentDocument, error) {
					return nil, assert.AnError
				},
			},
			RespCode: http.StatusInternalServerError,
			From:     search.ViewFromAll,
			Limit:    search.GroupLimitDefault,
		},
		"Error returned by DB.FetchAccessIndex": {
			DB: &DBMock{
				FetchAccessIndexFunc: func(context.Context, string) (access.Index, error) {
					return access.Index{}, assert.AnError
				},
			},
			RespCode: http.StatusInternalServerError,
			From:     search.ViewFromAll,
			Limit:    search.GroupLimitDefault,
		},
		"Successful listing of the documents the member can view": {
			DB: &DBMock{
				// the hidden document is the parent of the viewable one, so
				// the member is shown it only as a placeholder.
				FetchAccessIndexFunc: func(context.Context, string) (access.Index, error) {
					return access.Index{
						Parents: map[xid.ID]null.Value[xid.ID]{
							hidden.ID:   {},
							_documentID: null.ValueFrom(hidden.ID),
						},
						Rules: map[xid.ID]access.Rules{
							hidden.ID:   {Everyone: access.RoleHidden},
							_documentID: {Everyone: access.RoleViewer},
						},
					}, nil
				},
				FetchRecentlyViewedDocumentsFunc: func(context.Context, string, string, search.ViewFrom, int) ([]search.RecentDocument, error) {
					return []search.RecentDocument{doc, hidden}, nil
				},
			},
			Query:    "?from=search&limit=5",
			RespCode: http.StatusOK,
			RespJSON: `{
				"results": [{
					"id": "` + _documentID.String() + `",
					"title": "Shipments",
					"titleHtml": null,
					"icon": "truck",
					"branch": {"id": "` + _branchID.String() + `", "name": "main", "default": true},
					"updatedAt": "2026-10-04T09:12:41Z",
					"updatedBy": "u2",
					"viewedAt": "2026-10-07T08:00:00Z"
				}]
			}`,
			From:  search.ViewFromSearch,
			Limit: 5,
		},
		"Successful listing capped at the maximum": {
			DB: &DBMock{
				FetchRecentlyViewedDocumentsFunc: func(context.Context, string, string, search.ViewFrom, int) ([]search.RecentDocument, error) {
					return nil, nil
				},
			},
			Query:    "?limit=500",
			RespCode: http.StatusOK,
			RespJSON: `{"results": []}`,
			From:     search.ViewFromAll,
			Limit:    search.GroupLimitMax,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			hdl, _ := newTestHandler(c.DB, &fakePublisher{})

			req := httptest.NewRequest(http.MethodGet, "http://test.com/"+c.Query, http.NoBody)

			if !c.NoSession {
				req = req.WithContext(auth.AddSessionToContext(req.Context(), auth.Session{
					UserID:               "u1",
					ActiveOrganizationID: "org1",
				}))
			}

			rec := httptest.NewRecorder()

			hdl.FetchRecentlyViewedDocuments(rec, req)

			assert.Equal(t, c.RespCode, rec.Code)

			if c.RespJSON != "" {
				assert.JSONEq(t, c.RespJSON, rec.Body.String())
			}

			assertMemberRead(t, c.DB.FetchOrganizationMemberRoleCalls())

			ff := c.DB.FetchRecentlyViewedDocumentsCalls()

			if c.Limit == 0 {
				assert.Empty(t, ff)
				return
			}

			require.Len(t, ff, 1)
			assert.Equal(t, "u1", ff[0].UserID)
			assert.Equal(t, "org1", ff[0].OrganizationID)
			assert.Equal(t, c.From, ff[0].From)
			assert.Equal(t, c.Limit, ff[0].Limit)
		})
	}
}

func Test_Handler_CreateDocument(t *testing.T) {
	parentID := xid.New()
	validBody := `{"name":"New doc","icon":"mingcute:rocket-fill","parentId":"` + parentID.String() + `"}`

	cc := map[string]struct {
		NoSession bool
		Body      string
		CreateErr error
		Creates   int
		RespCode  int
		RespJSON  string
	}{
		"No session in context": {
			NoSession: true,
			Body:      validBody,
			RespCode:  http.StatusUnauthorized,
		},
		"Invalid JSON body": {
			Body:     "{",
			RespCode: http.StatusBadRequest,
		},
		"Empty name": {
			Body:     `{"name":"","icon":"mingcute:rocket-fill"}`,
			RespCode: http.StatusBadRequest,
			RespJSON: `{"code":"document.invalid_name","message":"document name cannot be empty"}`,
		},
		"Name of only white space": {
			Body:     `{"name":"   ","icon":"mingcute:rocket-fill"}`,
			RespCode: http.StatusBadRequest,
			RespJSON: `{"code":"document.invalid_name","message":"document name cannot be empty"}`,
		},
		"Name over 200 characters": {
			Body:     `{"name":"` + strings.Repeat("a", 201) + `","icon":"mingcute:rocket-fill"}`,
			RespCode: http.StatusBadRequest,
			RespJSON: `{"code":"document.name_too_long","message":"document name cannot be longer than 200 characters"}`,
		},
		"Icon the picker does not offer": {
			Body:     `{"name":"New doc","icon":"not-an-icon"}`,
			RespCode: http.StatusBadRequest,
			RespJSON: `{"code":"document.invalid_icon","message":"document icon is not one the icon picker offers"}`,
		},
		"Parent document does not exist": {
			Body:      validBody,
			CreateErr: sql.ErrNoRows,
			Creates:   1,
			RespCode:  http.StatusNotFound,
		},
		"Parent the member cannot edit": {
			Body:      validBody,
			CreateErr: access.ErrInsufficientRole,
			Creates:   1,
			RespCode:  http.StatusForbidden,
			RespJSON:  `{"code":"document_access.insufficient_role","message":"your role on this document does not allow this"}`,
		},
		"Successful creation": {
			Body:     validBody,
			Creates:  1,
			RespCode: http.StatusCreated,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			man := &ManagerMock{
				CreateDocumentFunc: func(context.Context, activity.Actor, documentCore.Document) error { return c.CreateErr },
			}
			hdl, _ := newTestHandler(&DBMock{}, &fakePublisher{})
			hdl.documentMan = man

			rec := httptest.NewRecorder()

			hdl.CreateDocument(rec, newRequest(http.MethodPost, c.Body, c.NoSession, true, true))

			assert.Equal(t, c.RespCode, rec.Code)

			if c.RespJSON != "" {
				assert.JSONEq(t, c.RespJSON, rec.Body.String())
			}

			require.Len(t, man.CreateDocumentCalls(), c.Creates)

			for _, call := range man.CreateDocumentCalls() {
				assert.Equal(t, activity.UserActor("u1"), call.Actor)
				assert.Equal(t, "New doc", call.Doc.DocumentName)
				assert.Equal(t, "org1", call.Doc.OrganizationID)
				assert.Equal(t, null.StringFrom("u1"), call.Doc.CreatedBy)
				assert.Equal(t, null.ValueFrom(parentID), call.Doc.ParentID)
			}

			if c.RespCode == http.StatusCreated {
				assert.Contains(t, rec.Body.String(), man.CreateDocumentCalls()[0].Doc.ID.String())
			}
		})
	}
}

func Test_Handler_DeleteDocument(t *testing.T) {
	// docDB serves the document.
	docDB := func() *DBMock {
		return &DBMock{
			FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
				return storedDoc(), nil
			},
		}
	}

	cc := map[string]struct {
		DB               *DBMock
		Tx               *TxMock
		Queue            *SearchQueueMock
		BeginErr         error
		NoSession        bool
		OmitDoc          bool
		RespCode         int
		RespJSON         string
		Committed        int
		TreeCbs          int
		FetchDocument    int
		LockOrganization int
		BeginTx          int
		DeleteDocument   int
		Enqueue          int
		Rollback         int
	}{
		"No session in context": {
			DB:        &DBMock{},
			Tx:        &TxMock{},
			NoSession: true,
			RespCode:  http.StatusUnauthorized,
		},
		"Missing document ID parameter": {
			DB:       &DBMock{},
			Tx:       &TxMock{},
			OmitDoc:  true,
			RespCode: http.StatusNotFound,
		},
		"Error returned by DB.FetchDocument": {
			DB: &DBMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return nil, errors.New("boom")
				},
			},
			Tx:            &TxMock{},
			RespCode:      http.StatusInternalServerError,
			FetchDocument: 1,
		},
		"Error returned by Tx.LockOrganization": {
			DB: docDB(),
			Tx: &TxMock{
				LockOrganizationFunc: func(context.Context, string) error {
					return assert.AnError
				},
			},
			RespCode:         http.StatusInternalServerError,
			FetchDocument:    1,
			LockOrganization: 1,
			BeginTx:          1,
			Rollback:         1,
		},
		"Subtree the member neither created nor administers": {
			DB: docDB(),
			Tx: &TxMock{
				FetchSubtreeAccessFunc: func(context.Context, xid.ID, string) (access.Subtree, error) {
					return access.Subtree{Rules: []access.Rules{{Everyone: access.RoleHidden}}}, nil
				},
			},
			RespCode:         http.StatusForbidden,
			RespJSON:         `{"code":"document_access.restricted_subtree","message":"only admins of every document below, or the person who created them all and can still edit them, can delete this document"}`,
			FetchDocument:    1,
			LockOrganization: 1,
			BeginTx:          1,
			Rollback:         1,
		},
		"Error returned by DB.BeginTx": {
			DB:            docDB(),
			Tx:            &TxMock{},
			BeginErr:      errors.New("boom"),
			RespCode:      http.StatusInternalServerError,
			FetchDocument: 1,
			BeginTx:       1,
		},
		"Error returned by Tx.DeleteDocument": {
			DB: docDB(),
			Tx: &TxMock{
				DeleteDocumentFunc: func(context.Context, xid.ID, string) ([]xid.ID, error) {
					return nil, errors.New("boom")
				},
			},
			RespCode:         http.StatusInternalServerError,
			FetchDocument:    1,
			LockOrganization: 1,
			BeginTx:          1,
			DeleteDocument:   1,
			Rollback:         1,
		},
		"Error returned by SearchQueue.Enqueue": {
			DB: docDB(),
			Tx: &TxMock{
				DeleteDocumentFunc: func(context.Context, xid.ID, string) ([]xid.ID, error) {
					return []xid.ID{_documentID}, nil
				},
			},
			Queue: &SearchQueueMock{
				EnqueueFunc: func(context.Context, sqlutil.Tx, search.Job) error {
					return errors.New("boom")
				},
			},
			RespCode:         http.StatusInternalServerError,
			FetchDocument:    1,
			LockOrganization: 1,
			BeginTx:          1,
			DeleteDocument:   1,
			Enqueue:          1,
			Rollback:         1,
		},
		"Error returned by Tx.Commit": {
			DB: docDB(),
			Tx: &TxMock{
				CommitFunc: func() error {
					return errors.New("boom")
				},
			},
			RespCode:         http.StatusInternalServerError,
			Committed:        1,
			FetchDocument:    1,
			LockOrganization: 1,
			BeginTx:          1,
			DeleteDocument:   1,
			Rollback:         1,
		},
		"Successful deletion": {
			DB: docDB(),
			Tx: &TxMock{
				DeleteDocumentFunc: func(_ context.Context, id xid.ID, _ string) ([]xid.ID, error) {
					return []xid.ID{id}, nil
				},
			},
			RespCode:         http.StatusOK,
			Committed:        1,
			TreeCbs:          1,
			FetchDocument:    1,
			LockOrganization: 1,
			BeginTx:          1,
			DeleteDocument:   1,
			Enqueue:          1,
			Rollback:         1,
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

			rec := httptest.NewRecorder()

			hdl.DeleteDocument(rec, newRequest(http.MethodDelete, "", c.NoSession, c.OmitDoc, true))

			assert.Equal(t, c.RespCode, rec.Code)

			if c.RespJSON != "" {
				assert.JSONEq(t, c.RespJSON, rec.Body.String())
			}

			assert.Len(t, c.DB.FetchDocumentCalls(), c.FetchDocument)

			assert.Len(t, c.Tx.LockOrganizationCalls(), c.LockOrganization)

			for _, call := range c.Tx.FetchOrganizationMemberRoleCalls() {
				assert.Equal(t, "u1", call.UserID)
				assert.Equal(t, "org1", call.OrganizationID)
			}

			for _, call := range c.Tx.FetchSubtreeAccessCalls() {
				assert.Equal(t, _documentID, call.DocumentID)
				assert.Equal(t, "org1", call.OrganizationID)
			}

			assert.Len(t, c.DB.BeginTxCalls(), c.BeginTx)
			assert.Len(t, c.Tx.DeleteDocumentCalls(), c.DeleteDocument)
			assert.Len(t, queue.EnqueueCalls(), c.Enqueue)
			assert.Len(t, c.Tx.CommitCalls(), c.Committed)
			assert.Len(t, c.Tx.RollbackCalls(), c.Rollback)
			assert.Equal(t, c.TreeCbs, cnt.tree)

			if c.RespCode == http.StatusOK {
				require.Len(t, c.Tx.DeleteDocumentCalls(), 1)
				assert.Equal(t, _documentID, c.Tx.DeleteDocumentCalls()[0].ID)

				// the resync of the returned subtree ids rides the same
				// transaction as the delete.
				qq := queue.EnqueueCalls()
				require.Len(t, qq, 1)
				assert.Same(t, c.Tx, qq[0].Tx)
				assert.Equal(t, search.DocumentScope("org1", _documentID), qq[0].J)
			}
		})
	}
}

func Test_Handler_DuplicateDocument(t *testing.T) {
	duplicate := documentCore.Document{ID: xid.New(), DocumentName: "Copy"}

	cc := map[string]struct {
		NoSession    bool
		OmitDoc      bool
		DuplicateErr error
		Duplicates   int
		RespCode     int
	}{
		"No session in context": {
			NoSession: true,
			RespCode:  http.StatusUnauthorized,
		},
		"Missing document ID parameter": {
			OmitDoc:  true,
			RespCode: http.StatusNotFound,
		},
		"Error returned by Manager.DuplicateDocument": {
			DuplicateErr: assert.AnError,
			Duplicates:   1,
			RespCode:     http.StatusInternalServerError,
		},
		"Successful duplication": {
			Duplicates: 1,
			RespCode:   http.StatusCreated,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			man := &ManagerMock{
				DuplicateDocumentFunc: func(context.Context, activity.Actor, xid.ID, string) (documentCore.Document, error) {
					return duplicate, c.DuplicateErr
				},
			}
			hdl, _ := newTestHandler(&DBMock{}, &fakePublisher{})
			hdl.documentMan = man

			rec := httptest.NewRecorder()

			hdl.DuplicateDocument(rec, newRequest(http.MethodPost, "", c.NoSession, c.OmitDoc, true))

			assert.Equal(t, c.RespCode, rec.Code)
			require.Len(t, man.DuplicateDocumentCalls(), c.Duplicates)

			for _, call := range man.DuplicateDocumentCalls() {
				assert.Equal(t, activity.UserActor("u1"), call.Actor)
				assert.Equal(t, _documentID, call.ID)
				assert.Equal(t, "org1", call.OrganizationID)
			}

			if c.RespCode == http.StatusCreated {
				assert.Contains(t, rec.Body.String(), duplicate.ID.String())
			}
		})
	}
}

func Test_Handler_resetDocumentConnections(t *testing.T) {
	ids := []xid.ID{_documentID, xid.New()}

	cc := map[string]struct {
		FetchErr         error
		ResetErr         error
		ResetConnections int
		Log              string
	}{
		"Error returned by DB.FetchInheritingDocumentIDs": {
			FetchErr: assert.AnError,
			Log:      "cannot fetch the documents whose connections to reset",
		},
		"Error returned by ConnectionResetter.ResetConnections": {
			ResetErr:         assert.AnError,
			ResetConnections: 1,
			Log:              "cannot reset document connections",
		},
		"Successful reset": {
			ResetConnections: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer

			db := &DBMock{
				FetchInheritingDocumentIDsFunc: func(context.Context, xid.ID, string) ([]xid.ID, error) {
					return ids, c.FetchErr
				},
			}
			realtime := &ConnectionResetterMock{
				ResetConnectionsFunc: func(context.Context, []xid.ID, []string) error {
					return c.ResetErr
				},
			}
			hdl, _ := newTestHandler(db, &fakePublisher{})
			hdl.log = slog.New(slog.NewTextHandler(&buf, nil))
			hdl.realtime = realtime

			// the request is gone, but the reset still runs.
			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			hdl.resetDocumentConnections(ctx, _documentID, "org1")

			ff := db.FetchInheritingDocumentIDsCalls()
			require.Len(t, ff, 1)
			assert.NoError(t, ff[0].Ctx.Err())
			assert.Equal(t, _documentID, ff[0].ID)
			assert.Equal(t, "org1", ff[0].OrganizationID)

			rr := realtime.ResetConnectionsCalls()
			require.Len(t, rr, c.ResetConnections)

			if c.ResetConnections > 0 {
				assert.NoError(t, rr[0].Ctx.Err())
				assert.Equal(t, ids, rr[0].DocumentIDs)
				assert.Nil(t, rr[0].UserIDs)
			}

			if c.Log == "" {
				assert.Empty(t, buf.String())

				return
			}

			assert.Contains(t, buf.String(), c.Log)
		})
	}
}

func Test_extractDocumentRole(t *testing.T) {
	cc := map[string]struct {
		// Value is what the context holds under the role key, nothing
		// when nil.
		Value  any
		Result access.Role
		Err    error
	}{
		"Context without a role": {
			Err: ErrNoDocumentRole,
		},
		"Context with a value of another type": {
			Value: "editor",
			Err:   ErrNoDocumentRole,
		},
		"Context with a role": {
			Value:  access.RoleEditor,
			Result: access.RoleEditor,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			ctx := t.Context()
			if c.Value != nil {
				ctx = context.WithValue(ctx, _contextKeyDocumentRole, c.Value)
			}

			role, err := extractDocumentRole(ctx)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, role)
		})
	}
}

func Test_upsertBranchReviewer(t *testing.T) {
	branchID := xid.New()

	// writes stubs reviewer writes that report the given changes, one per
	// call in order.
	writes := func(changes ...bool) func(context.Context, documentCore.BranchReviewer) (bool, error) {
		return func(context.Context, documentCore.BranchReviewer) (bool, error) {
			changed := changes[0]
			changes = changes[1:]

			return changed, nil
		}
	}

	// fails stubs a reviewer write that fails.
	fails := func(context.Context, documentCore.BranchReviewer) (bool, error) {
		return false, assert.AnError
	}

	cc := map[string]struct {
		Tx       *TxMock
		Approved bool
		Updates  int
		Inserts  int
		Result   bool
		Err      error
	}{
		"Error returned by Tx.UpdateBranchReviewer": {
			Tx:       &TxMock{UpdateBranchReviewerFunc: fails},
			Approved: true,
			Updates:  1,
			Err:      assert.AnError,
		},
		"Error returned by Tx.InsertBranchReviewer": {
			Tx:       &TxMock{UpdateBranchReviewerFunc: writes(false), InsertBranchReviewerFunc: fails},
			Approved: true,
			Updates:  1,
			Inserts:  1,
			Err:      assert.AnError,
		},
		"Error returned by the second Tx.UpdateBranchReviewer": {
			Tx: &TxMock{
				UpdateBranchReviewerFunc: func() func(context.Context, documentCore.BranchReviewer) (bool, error) {
					calls := 0

					return func(context.Context, documentCore.BranchReviewer) (bool, error) {
						calls++
						if calls == 2 {
							return false, assert.AnError
						}

						return false, nil
					}
				}(),
				InsertBranchReviewerFunc: writes(false),
			},
			Approved: true,
			Updates:  2,
			Inserts:  1,
			Err:      assert.AnError,
		},
		"Reviewer approves": {
			Tx:       &TxMock{UpdateBranchReviewerFunc: writes(true)},
			Approved: true,
			Updates:  1,
			Result:   true,
		},
		"Reviewer approves again": {
			Tx:       &TxMock{UpdateBranchReviewerFunc: writes(false, false), InsertBranchReviewerFunc: writes(false)},
			Approved: true,
			Updates:  2,
			Inserts:  1,
		},
		"New reviewer approves": {
			Tx:       &TxMock{UpdateBranchReviewerFunc: writes(false), InsertBranchReviewerFunc: writes(true)},
			Approved: true,
			Updates:  1,
			Inserts:  1,
			Result:   true,
		},
		"New reviewer is requested": {
			Tx:      &TxMock{UpdateBranchReviewerFunc: writes(false), InsertBranchReviewerFunc: writes(true)},
			Updates: 1,
			Inserts: 1,
		},
		"Reviewer added by another request meanwhile approves": {
			Tx:       &TxMock{UpdateBranchReviewerFunc: writes(false, true), InsertBranchReviewerFunc: writes(false)},
			Approved: true,
			Updates:  2,
			Inserts:  1,
			Result:   true,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			changed, err := upsertBranchReviewer(t.Context(), c.Tx, branchID, "u1", "org1", c.Approved)
			testutil.AssertEqualError(t, c.Err, err)

			reviewer := documentCore.BranchReviewer{
				BranchID:          branchID,
				UserID:            "u1",
				OrganizationID:    "org1",
				CurrentlyApproved: c.Approved,
			}

			uu := c.Tx.UpdateBranchReviewerCalls()
			require.Len(t, uu, c.Updates)

			for _, u := range uu {
				assert.Equal(t, reviewer, u.Reviewer)
			}

			ii := c.Tx.InsertBranchReviewerCalls()
			require.Len(t, ii, c.Inserts)

			for _, i := range ii {
				assert.Equal(t, reviewer, i.Reviewer)
			}

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, changed)
		})
	}
}
