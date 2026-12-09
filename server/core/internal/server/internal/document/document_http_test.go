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
	"github.com/oxynote/oxynote/server/core/internal/document/file"
	hookCore "github.com/oxynote/oxynote/server/core/internal/document/hook"
	"github.com/oxynote/oxynote/server/core/internal/notification"
	"github.com/oxynote/oxynote/server/core/internal/org"
	"github.com/oxynote/oxynote/server/core/internal/search"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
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
		log:         slog.New(slog.DiscardHandler),
		db:          db,
		notifPub:    pub,
		storer:      &StorerMock{},
		hookMan:     &HookManagerMock{},
		searchQueue: &SearchQueueMock{},
		tags:        &TagNotifierMock{},
		maintainers: &MaintainersNotifierMock{},
	}

	hdl.tree.changeCallback = func(string, null.Value[xid.ID]) { cnt.tree++ }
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

// stubRole makes the caller hold the given role in the organization.
func stubRole(role org.Role) func(context.Context, string, string) (org.Role, error) {
	return func(context.Context, string, string) (org.Role, error) {
		return role, nil
	}
}

// stubRules makes every member hold the given role on every document.
func stubRules(role access.Role) func(context.Context, xid.ID, string) (access.Rules, error) {
	return func(context.Context, xid.ID, string) (access.Rules, error) {
		return access.Rules{Everyone: role}, nil
	}
}

// stubIndex makes every member hold the given role on each top-level
// document. Documents missing from roles are outside the index.
func stubIndex(roles map[xid.ID]access.Role) func(context.Context, string) (access.Index, error) {
	return func(context.Context, string) (access.Index, error) {
		ix := access.Index{
			Parents: make(map[xid.ID]null.Value[xid.ID], len(roles)),
			Rules:   make(map[xid.ID]access.Rules, len(roles)),
		}

		for id, role := range roles {
			ix.Parents[id] = null.Value[xid.ID]{}
			ix.Rules[id] = access.Rules{Everyone: role}
		}

		return ix, nil
	}
}

// assertAccessRead checks that every access read was for the session's
// member and organization.
func assertAccessRead(t *testing.T, db *DBMock) {
	t.Helper()

	for _, call := range db.FetchOrganizationMemberRoleCalls() {
		assert.Equal(t, "org1", call.OrganizationID)
		assert.Equal(t, "u1", call.UserID)
	}

	for _, call := range db.FetchAccessIndexCalls() {
		assert.Equal(t, "org1", call.OrganizationID)
	}
}

// insertAwareTx builds a Tx mock whose parent subtree holds the freshly
// inserted document, so the sort-index swap can find it.
func insertAwareTx() *TxMock {
	tx := &TxMock{}
	tx.FetchDocumentTreeByDocumentParentIDFunc = func(context.Context, null.Value[xid.ID], string) (documentCore.Summaries, error) {
		return documentCore.Summaries{{ID: tx.InsertDocumentCalls()[0].Doc.ID}}, nil
	}

	return tx
}

func Test_NewHandler(t *testing.T) {
	t.Parallel()

	db := &DBMock{}
	searcher := &SearcherMock{}
	queue := &SearchQueueMock{}
	pub := &fakePublisher{}
	st := &StorerMock{}
	man := &HookManagerMock{}
	checker := &ContentCheckerMock{}
	realtime := &ConnectionResetterMock{}
	tags := &TagNotifierMock{}

	hdl := NewHandler(slog.New(slog.DiscardHandler), db, man, searcher, queue, pub, st, checker, realtime, tags, "https://api.test", "https://app.test")
	require.NotNil(t, hdl)
	assert.NotNil(t, hdl.log)
	assert.Same(t, db, hdl.db)
	assert.Same(t, man, hdl.hookMan)
	assert.Same(t, searcher, hdl.searcher)
	assert.Same(t, queue, hdl.searchQueue)
	assert.Same(t, pub, hdl.notifPub)
	assert.Same(t, st, hdl.storer)
	assert.Same(t, checker, hdl.checker)
	assert.Same(t, realtime, hdl.realtime)
	assert.Same(t, tags, hdl.tags)
	assert.Equal(t, "https://api.test", hdl.publicURL)
	assert.Equal(t, "https://app.test", hdl.appURL)
}

func Test_Handler_RequireDocumentAccess(t *testing.T) {
	cc := map[string]struct {
		DB        *DBMock
		NoSession bool
		OmitDoc   bool
		RespCode  int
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
		"Error returned by DB.FetchOrganizationMemberRole": {
			DB: &DBMock{
				FetchOrganizationMemberRoleFunc: func(context.Context, string, string) (org.Role, error) {
					return "", assert.AnError
				},
			},
			RespCode: http.StatusInternalServerError,
		},
		"Error returned by DB.FetchDocumentRules": {
			DB: &DBMock{
				FetchDocumentRulesFunc: func(context.Context, xid.ID, string) (access.Rules, error) {
					return access.Rules{}, assert.AnError
				},
			},
			RespCode: http.StatusInternalServerError,
		},
		"Document hidden from the caller": {
			DB: &DBMock{
				FetchOrganizationMemberRoleFunc: stubRole(org.RoleMember),
				FetchDocumentRulesFunc:          stubRules(access.RoleHidden),
			},
			RespCode: http.StatusNotFound,
		},
		"Viewer of the document": {
			DB: &DBMock{
				FetchOrganizationMemberRoleFunc: stubRole(org.RoleMember),
				FetchDocumentRulesFunc:          stubRules(access.RoleViewer),
			},
			RespCode: http.StatusTeapot,
			Role:     access.RoleViewer,
		},
		"Owner of the organization": {
			DB: &DBMock{
				FetchOrganizationMemberRoleFunc: stubRole(org.RoleOwner),
				FetchDocumentRulesFunc:          stubRules(access.RoleHidden),
			},
			RespCode: http.StatusTeapot,
			Role:     access.RoleAdmin,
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

			if c.Role == "" {
				return
			}

			ff := c.DB.FetchDocumentRulesCalls()
			require.Len(t, ff, 1)
			assert.Equal(t, _documentID, ff[0].DocumentID)
			assert.Equal(t, "org1", ff[0].OrganizationID)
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

func Test_Handler_fetchDocumentRole(t *testing.T) {
	groupID := xid.New()
	rules := access.Rules{
		Everyone: access.RoleViewer,
		Grants: []access.Grant{{
			Subject: access.Subject{Type: access.SubjectGroup, ID: groupID.String()},
			Role:    access.RoleEditor,
		}},
	}

	cc := map[string]struct {
		Role      org.Role
		RoleErr   error
		GroupsErr error
		RulesErr  error
		Result    access.Role
		Err       error
	}{
		"Error returned by DB.FetchOrganizationMemberRole": {
			RoleErr: assert.AnError,
			Err:     assert.AnError,
		},
		"Error returned by DB.FetchUserAccessGroupIDs": {
			Role:      org.RoleMember,
			GroupsErr: assert.AnError,
			Err:       assert.AnError,
		},
		"Error returned by DB.FetchDocumentRules": {
			Role:     org.RoleMember,
			RulesErr: assert.AnError,
			Err:      assert.AnError,
		},
		"Member granted a role through a group": {
			Role:   org.RoleMember,
			Result: access.RoleEditor,
		},
		"Owner of the organization": {
			Role:   org.RoleOwner,
			Result: access.RoleAdmin,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := &DBMock{
				FetchOrganizationMemberRoleFunc: func(context.Context, string, string) (org.Role, error) {
					return c.Role, c.RoleErr
				},
				FetchUserAccessGroupIDsFunc: func(context.Context, string, string) ([]xid.ID, error) {
					return []xid.ID{groupID}, c.GroupsErr
				},
				FetchDocumentRulesFunc: func(context.Context, xid.ID, string) (access.Rules, error) {
					return rules, c.RulesErr
				},
			}
			hdl, _ := newTestHandler(db, &fakePublisher{})

			role, err := hdl.fetchDocumentRole(t.Context(), testSession().UserID, testSession().ActiveOrganizationID, _documentID)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, role)

			ff := db.FetchDocumentRulesCalls()
			require.Len(t, ff, 1)
			assert.Equal(t, _documentID, ff[0].DocumentID)
			assert.Equal(t, "org1", ff[0].OrganizationID)
		})
	}
}

func Test_Handler_callerDocumentRole(t *testing.T) {
	cc := map[string]struct {
		RulesErr error
		Result   access.Role
		Err      error
	}{
		"Error returned by DB.FetchDocumentRules": {
			RulesErr: assert.AnError,
			Err:      assert.AnError,
		},
		"Successful fetch": {
			Result: access.RoleEditor,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := &DBMock{
				FetchDocumentRulesFunc: func(context.Context, xid.ID, string) (access.Rules, error) {
					return access.Rules{Everyone: access.RoleEditor}, c.RulesErr
				},
			}
			hdl, _ := newTestHandler(db, &fakePublisher{})

			role, err := hdl.callerDocumentRole(t.Context(), access.Caller{UserID: "u1"}, "org1", _documentID)
			testutil.AssertEqualError(t, c.Err, err)

			ff := db.FetchDocumentRulesCalls()
			require.Len(t, ff, 1)
			assert.Equal(t, _documentID, ff[0].DocumentID)
			assert.Equal(t, "org1", ff[0].OrganizationID)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, role)
		})
	}
}

func Test_Handler_allowsMove(t *testing.T) {
	oldParentID := xid.New()
	newParentID := xid.New()
	doc := documentCore.Document{ID: xid.New(), ParentID: null.ValueFrom(oldParentID)}

	cc := map[string]struct {
		ParentID   null.Value[xid.ID]
		RoleErr    error
		Document   access.Role
		Parent     access.Role
		RulesErr   error
		RulesCalls int
		Err        error
	}{
		"Error returned by DB.FetchOrganizationMemberRole": {
			ParentID: null.ValueFrom(oldParentID),
			RoleErr:  assert.AnError,
			Err:      assert.AnError,
		},
		"Error returned by DB.FetchDocumentRules": {
			ParentID:   null.ValueFrom(oldParentID),
			RulesErr:   assert.AnError,
			RulesCalls: 1,
			Err:        assert.AnError,
		},
		"Reorder by a viewer": {
			ParentID:   null.ValueFrom(oldParentID),
			Document:   access.RoleViewer,
			RulesCalls: 1,
			Err:        access.ErrInsufficientRole,
		},
		"Reorder by an editor": {
			ParentID:   null.ValueFrom(oldParentID),
			Document:   access.RoleEditor,
			RulesCalls: 1,
		},
		"Move by an editor": {
			ParentID:   null.ValueFrom(newParentID),
			Document:   access.RoleEditor,
			RulesCalls: 1,
			Err:        access.ErrInsufficientRole,
		},
		"Move under a parent the admin only views": {
			ParentID:   null.ValueFrom(newParentID),
			Document:   access.RoleAdmin,
			Parent:     access.RoleViewer,
			RulesCalls: 2,
			Err:        access.ErrInsufficientRole,
		},
		"Move under a parent the admin edits": {
			ParentID:   null.ValueFrom(newParentID),
			Document:   access.RoleAdmin,
			Parent:     access.RoleEditor,
			RulesCalls: 2,
		},
		"Move to the top level by an admin": {
			Document:   access.RoleAdmin,
			RulesCalls: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := &DBMock{
				FetchOrganizationMemberRoleFunc: func(context.Context, string, string) (org.Role, error) {
					return org.RoleMember, c.RoleErr
				},
				FetchDocumentRulesFunc: func(_ context.Context, id xid.ID, _ string) (access.Rules, error) {
					if id == newParentID {
						return access.Rules{Everyone: c.Parent}, nil
					}

					return access.Rules{Everyone: c.Document}, c.RulesErr
				},
			}
			hdl, _ := newTestHandler(db, &fakePublisher{})

			err := hdl.allowsMove(t.Context(), testSession(), doc, c.ParentID)
			testutil.AssertEqualError(t, c.Err, err)

			// the caller is fetched once for both documents.
			assert.Len(t, db.FetchOrganizationMemberRoleCalls(), 1)

			ff := db.FetchDocumentRulesCalls()
			require.Len(t, ff, c.RulesCalls)

			if c.RulesCalls > 0 {
				assert.Equal(t, doc.ID, ff[0].DocumentID)
			}

			if c.RulesCalls == 2 {
				assert.Equal(t, newParentID, ff[1].DocumentID)
			}
		})
	}
}

func Test_Handler_allowsNewChild(t *testing.T) {
	parentID := xid.New()

	cc := map[string]struct {
		Role     access.Role
		RulesErr error
		Err      error
	}{
		"Error returned by DB.FetchDocumentRules": {
			RulesErr: assert.AnError,
			Err:      assert.AnError,
		},
		"Parent hidden from the member": {
			Role: access.RoleHidden,
			Err:  errutil.ErrNotFound,
		},
		"Viewer of the parent": {
			Role: access.RoleViewer,
			Err:  access.ErrInsufficientRole,
		},
		"Editor of the parent": {
			Role: access.RoleEditor,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := &DBMock{
				FetchOrganizationMemberRoleFunc: stubRole(org.RoleMember),
				FetchDocumentRulesFunc: func(context.Context, xid.ID, string) (access.Rules, error) {
					return access.Rules{Everyone: c.Role}, c.RulesErr
				},
			}
			hdl, _ := newTestHandler(db, &fakePublisher{})

			err := hdl.allowsNewChild(t.Context(), testSession(), parentID)
			testutil.AssertEqualError(t, c.Err, err)

			ff := db.FetchDocumentRulesCalls()
			require.Len(t, ff, 1)
			assert.Equal(t, parentID, ff[0].DocumentID)
			assert.Equal(t, "org1", ff[0].OrganizationID)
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

	// memberDB serves the branch and confirms the requested user is a
	// member who views the document.
	memberDB := func() *DBMock {
		return &DBMock{
			FetchDocumentByBranchIDFunc: func(context.Context, xid.ID, string) (*documentCore.Document, error) {
				return storedDoc(), nil
			},
			FetchOrganizationMemberRoleFunc: stubRole(org.RoleMember),
			FetchDocumentRulesFunc:          stubRules(access.RoleViewer),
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
		OmitDoc                 bool
		Body                    string
		RespCode                int
		RespJSON                string
		Inserted                int
		Updated                 int
		Notified                int
		Reviewers               int
		FetchDocumentByBranchID int
		// FetchOrganizationMemberRole counts the role lookups of the
		// requested reviewer.
		FetchOrganizationMemberRole int
		BeginTx                     int
		Entries                     int
		Committed                   int
		Rollback                    int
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
			DB: func() *DBMock {
				db := memberDB()
				db.FetchOrganizationMemberRoleFunc = func(context.Context, string, string) (org.Role, error) {
					return "", sql.ErrNoRows
				}

				return db
			}(),
			Tx:                          &TxMock{},
			Body:                        validBody,
			RespCode:                    http.StatusBadRequest,
			RespJSON:                    `{"code":"document_access.reviewer_no_access","message":"the reviewer cannot see this document"}`,
			FetchDocumentByBranchID:     1,
			FetchOrganizationMemberRole: 1,
		},
		"Error returned by DB.FetchOrganizationMemberRole": {
			DB: func() *DBMock {
				db := memberDB()
				db.FetchOrganizationMemberRoleFunc = func(context.Context, string, string) (org.Role, error) {
					return "", assert.AnError
				}

				return db
			}(),
			Tx:                          &TxMock{},
			Body:                        validBody,
			RespCode:                    http.StatusInternalServerError,
			FetchDocumentByBranchID:     1,
			FetchOrganizationMemberRole: 1,
		},
		"Reviewer cannot see the document": {
			DB: func() *DBMock {
				db := memberDB()
				db.FetchDocumentRulesFunc = stubRules(access.RoleHidden)

				return db
			}(),
			Tx:                          &TxMock{},
			Body:                        validBody,
			RespCode:                    http.StatusBadRequest,
			RespJSON:                    `{"code":"document_access.reviewer_no_access","message":"the reviewer cannot see this document"}`,
			FetchDocumentByBranchID:     1,
			FetchOrganizationMemberRole: 1,
		},
		"Error returned by DB.BeginTx": {
			DB:                          memberDB(),
			Tx:                          &TxMock{},
			BeginErr:                    errors.New("boom"),
			Body:                        validBody,
			RespCode:                    http.StatusInternalServerError,
			FetchDocumentByBranchID:     1,
			FetchOrganizationMemberRole: 1,
			BeginTx:                     1,
		},
		"Error returned by Tx.UpdateBranchReviewer": {
			DB: memberDB(),
			Tx: &TxMock{
				UpdateBranchReviewerFunc: func(context.Context, documentCore.BranchReviewer) (bool, error) {
					return false, errors.New("boom")
				},
			},
			Body:                        validBody,
			RespCode:                    http.StatusInternalServerError,
			Updated:                     1,
			FetchDocumentByBranchID:     1,
			FetchOrganizationMemberRole: 1,
			BeginTx:                     1,
			Rollback:                    1,
		},
		"Error returned by Tx.InsertBranchReviewer": {
			DB: memberDB(),
			Tx: &TxMock{
				InsertBranchReviewerFunc: func(context.Context, documentCore.BranchReviewer) (bool, error) {
					return false, errors.New("boom")
				},
			},
			Body:                        validBody,
			RespCode:                    http.StatusInternalServerError,
			Updated:                     1,
			Inserted:                    1,
			FetchDocumentByBranchID:     1,
			FetchOrganizationMemberRole: 1,
			BeginTx:                     1,
			Rollback:                    1,
		},
		"Error returned by Tx.InsertDocumentActivityEntries": {
			DB: memberDB(),
			Tx: &TxMock{
				InsertBranchReviewerFunc: reports(true),
				InsertDocumentActivityEntriesFunc: func(context.Context, ...activity.Entry) error {
					return errors.New("boom")
				},
			},
			Body:                        validBody,
			RespCode:                    http.StatusInternalServerError,
			Updated:                     1,
			Inserted:                    1,
			FetchDocumentByBranchID:     1,
			FetchOrganizationMemberRole: 1,
			BeginTx:                     1,
			Entries:                     1,
			Rollback:                    1,
		},
		"Error returned by Tx.Commit": {
			DB: memberDB(),
			Tx: &TxMock{
				InsertBranchReviewerFunc: reports(true),
				CommitFunc: func() error {
					return errors.New("boom")
				},
			},
			Body:                        validBody,
			RespCode:                    http.StatusInternalServerError,
			Updated:                     1,
			Inserted:                    1,
			FetchDocumentByBranchID:     1,
			FetchOrganizationMemberRole: 1,
			BeginTx:                     1,
			Entries:                     1,
			Committed:                   1,
			Rollback:                    1,
		},
		"Existing reviewer requested again": {
			DB:                          memberDB(),
			Tx:                          &TxMock{},
			Body:                        validBody,
			RespCode:                    http.StatusCreated,
			Inserted:                    1,
			Updated:                     2,
			Notified:                    1,
			Reviewers:                   1,
			FetchDocumentByBranchID:     1,
			FetchOrganizationMemberRole: 1,
			BeginTx:                     1,
			Entries:                     1,
			Committed:                   1,
			Rollback:                    1,
		},
		"Approved reviewer requested again": {
			DB:                          memberDB(),
			Tx:                          &TxMock{UpdateBranchReviewerFunc: reports(true)},
			Body:                        validBody,
			RespCode:                    http.StatusCreated,
			Updated:                     1,
			Notified:                    1,
			Reviewers:                   1,
			FetchDocumentByBranchID:     1,
			FetchOrganizationMemberRole: 1,
			BeginTx:                     1,
			Entries:                     1,
			Committed:                   1,
			Rollback:                    1,
			ApprovalReset:               true,
		},
		"New reviewer request": {
			DB: memberDB(),
			Tx: &TxMock{
				InsertBranchReviewerFunc: reports(true),
			},
			Body:                        validBody,
			RespCode:                    http.StatusCreated,
			Updated:                     1,
			Inserted:                    1,
			Notified:                    1,
			Reviewers:                   1,
			FetchDocumentByBranchID:     1,
			FetchOrganizationMemberRole: 1,
			BeginTx:                     1,
			Entries:                     1,
			Committed:                   1,
			Rollback:                    1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			c.DB.BeginTxFunc = testutil.StubBeginTx[sqlutil.Tx](c.Tx, c.BeginErr)

			pub := &fakePublisher{}
			hdl, cnt := newTestHandler(c.DB, pub)

			rec := httptest.NewRecorder()

			hdl.RequestBranchReviewer(rec, newRequest(http.MethodPost, c.Body, c.NoSession, c.OmitDoc, false))

			assert.Equal(t, c.RespCode, rec.Code)

			if c.RespJSON != "" {
				assert.JSONEq(t, c.RespJSON, rec.Body.String())
			}

			assert.Len(t, c.DB.FetchDocumentByBranchIDCalls(), c.FetchDocumentByBranchID)

			rr := c.DB.FetchOrganizationMemberRoleCalls()
			require.Len(t, rr, c.FetchOrganizationMemberRole)

			for _, r := range rr {
				assert.Equal(t, "u2", r.UserID)
				assert.Equal(t, "org1", r.OrganizationID)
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
			assert.Equal(t, _branchID, ee[0].Entries[0].BranchID)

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
				FetchDocumentTreeFunc:           tree,
				FetchOrganizationMemberRoleFunc: stubRole(org.RoleMember),
				FetchAccessIndexFunc: func(context.Context, string) (access.Index, error) {
					return access.Index{}, assert.AnError
				},
			},
			RespCode:          http.StatusInternalServerError,
			FetchDocumentTree: 1,
			FetchAccessIndex:  1,
		},
		"Successful fetch of the documents the member is shown": {
			DB: &DBMock{
				FetchDocumentTreeFunc:           tree,
				FetchOrganizationMemberRoleFunc: stubRole(org.RoleMember),
				FetchAccessIndexFunc: stubIndex(map[xid.ID]access.Role{
					_documentID: access.RoleViewer,
					hiddenID:    access.RoleHidden,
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

			ff := c.DB.FetchAccessIndexCalls()
			require.Len(t, ff, c.FetchAccessIndex)

			if c.FetchAccessIndex > 0 {
				assert.Equal(t, "org1", ff[0].OrganizationID)
			}

			if c.RespJSON != "" {
				assert.JSONEq(t, c.RespJSON, rec.Body.String())
			}
		})
	}
}

func Test_reparentDocument(t *testing.T) {
	t.Parallel()

	parentID := null.ValueFrom(xid.New())

	// siblings stubs the old parent's children.
	siblings := func(ss documentCore.Summaries) func(context.Context, null.Value[xid.ID], string) (documentCore.Summaries, error) {
		return func(context.Context, null.Value[xid.ID], string) (documentCore.Summaries, error) {
			return ss, nil
		}
	}

	cc := map[string]struct {
		Tx                     *TxMock
		Err                    error
		UpdateDocumentTree     int
		UpdateDocumentParentID int
	}{
		"Error returned by Tx.FetchDocumentTreeByDocumentParentID": {
			Tx: &TxMock{
				FetchDocumentTreeByDocumentParentIDFunc: func(context.Context, null.Value[xid.ID], string) (documentCore.Summaries, error) {
					return nil, assert.AnError
				},
			},
			Err: assert.AnError,
		},
		"Document missing from its parent": {
			Tx: &TxMock{
				FetchDocumentTreeByDocumentParentIDFunc: siblings(documentCore.Summaries{{ID: xid.New()}}),
			},
			Err: errutil.ErrNotFound,
		},
		"Error returned by Tx.UpdateDocumentTree": {
			Tx: &TxMock{
				FetchDocumentTreeByDocumentParentIDFunc: siblings(documentCore.Summaries{{ID: _documentID}}),
				UpdateDocumentTreeFunc: func(context.Context, documentCore.Summaries, string) error {
					return assert.AnError
				},
			},
			Err:                assert.AnError,
			UpdateDocumentTree: 1,
		},
		"Error returned by Tx.UpdateDocumentParentID": {
			Tx: &TxMock{
				FetchDocumentTreeByDocumentParentIDFunc: siblings(documentCore.Summaries{{ID: _documentID}}),
				UpdateDocumentParentIDFunc: func(context.Context, xid.ID, null.Value[xid.ID], string) error {
					return assert.AnError
				},
			},
			Err:                    assert.AnError,
			UpdateDocumentTree:     1,
			UpdateDocumentParentID: 1,
		},
		"Old parent keeps one other child": {
			Tx: &TxMock{
				FetchDocumentTreeByDocumentParentIDFunc: siblings(documentCore.Summaries{{ID: _documentID}, {ID: xid.New()}}),
			},
			UpdateDocumentParentID: 1,
		},
		"Successful move": {
			Tx: &TxMock{
				FetchDocumentTreeByDocumentParentIDFunc: siblings(documentCore.Summaries{{ID: _documentID}}),
			},
			UpdateDocumentTree:     1,
			UpdateDocumentParentID: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			err := reparentDocument(t.Context(), c.Tx, *storedDoc(), parentID)
			testutil.AssertEqualError(t, c.Err, err)

			ff := c.Tx.FetchDocumentTreeByDocumentParentIDCalls()
			require.Len(t, ff, 1)
			assert.Equal(t, null.Value[xid.ID]{}, ff[0].ParentID)
			assert.Equal(t, "org1", ff[0].OrganizationID)

			assert.Len(t, c.Tx.UpdateDocumentTreeCalls(), c.UpdateDocumentTree)

			uu := c.Tx.UpdateDocumentParentIDCalls()
			require.Len(t, uu, c.UpdateDocumentParentID)

			if c.UpdateDocumentParentID > 0 {
				assert.Equal(t, _documentID, uu[0].ID)
				assert.Equal(t, parentID, uu[0].ParentID)
				assert.Equal(t, "org1", uu[0].OrganizationID)
			}
		})
	}
}

func Test_Handler_SetMaintainersNotifier(t *testing.T) {
	t.Parallel()

	hdl := &Handler{}
	maintainers := &MaintainersNotifierMock{}

	hdl.SetMaintainersNotifier(maintainers)
	assert.Same(t, maintainers, hdl.maintainers)
}

func Test_Handler_UpdateDocumentTree(t *testing.T) {
	sameParentBody := `{"id":"` + _documentID.String() + `","sortIndex":0}`
	newParentID := xid.New()
	newParentBody := `{"id":"` + _documentID.String() + `","parentId":"` + newParentID.String() + `","sortIndex":0}`
	insufficientRole := `{"code":"document_access.insufficient_role","message":"your role on this document does not allow this"}`

	// the sibling is shown to a member and the hidden page is not.
	siblingID, hiddenID := xid.New(), xid.New()

	// ownerDB makes the caller an owner, who edits and moves every
	// document.
	ownerDB := func() *DBMock {
		return &DBMock{
			FetchOrganizationMemberRoleFunc: stubRole(org.RoleOwner),
		}
	}

	// ownerTx gives the transaction the roles an owner is shown.
	ownerTx := func(tx *TxMock) *TxMock {
		tx.FetchOrganizationMemberRoleFunc = stubRole(org.RoleOwner)
		tx.FetchAccessIndexFunc = stubIndex(map[xid.ID]access.Role{
			_documentID: access.RoleEditor,
			siblingID:   access.RoleEditor,
			hiddenID:    access.RoleEditor,
		})

		return tx
	}

	// memberDB gives the caller, a member, one role on the document and
	// another on the new parent.
	memberDB := func(docRole, parentRole access.Role) *DBMock {
		return &DBMock{
			FetchOrganizationMemberRoleFunc: stubRole(org.RoleMember),
			FetchDocumentRulesFunc: func(_ context.Context, id xid.ID, _ string) (access.Rules, error) {
				if id == newParentID {
					return access.Rules{Everyone: parentRole}, nil
				}

				return access.Rules{Everyone: docRole}, nil
			},
		}
	}

	// memberTx gives the transaction the roles a member is shown: one
	// role on the document, viewer on the sibling, the other hidden.
	memberTx := func(tx *TxMock, docRole access.Role) *TxMock {
		tx.FetchOrganizationMemberRoleFunc = stubRole(org.RoleMember)
		tx.FetchAccessIndexFunc = stubIndex(map[xid.ID]access.Role{
			_documentID: docRole,
			siblingID:   access.RoleViewer,
			hiddenID:    access.RoleHidden,
		})

		return tx
	}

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
		Maintainers                         int
		TagTreeCbs                          int
		BeginTx                             int
		FetchDocument                       int
		FetchDocumentRules                  int
		FetchAccessIndex                    int
		CheckDocumentCycle                  int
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
			DB:       &DBMock{},
			Tx:       &TxMock{},
			BeginErr: errors.New("boom"),
			Body:     sameParentBody,
			RespCode: http.StatusInternalServerError,
			BeginTx:  1,
		},
		"Error returned by Tx.FetchDocument": {
			DB: &DBMock{},
			Tx: &TxMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return nil, errors.New("boom")
				},
			},
			Body:          sameParentBody,
			RespCode:      http.StatusInternalServerError,
			BeginTx:       1,
			FetchDocument: 1,
			Rollback:      1,
		},
		"Document missing from tree": {
			DB: ownerDB(),
			Tx: ownerTx(&TxMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
				FetchDocumentTreeByDocumentParentIDFunc: func(context.Context, null.Value[xid.ID], string) (documentCore.Summaries, error) {
					return documentCore.Summaries{{ID: siblingID}}, nil
				},
			}),
			Body:                                sameParentBody,
			RespCode:                            http.StatusNotFound,
			FetchAccessIndex:                    1,
			BeginTx:                             1,
			FetchDocument:                       1,
			FetchDocumentRules:                  1,
			FetchDocumentTreeByDocumentParentID: 1,
			Rollback:                            1,
		},
		"Error returned by Tx.UpdateDocumentTree": {
			DB: ownerDB(),
			Tx: ownerTx(&TxMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
				FetchDocumentTreeByDocumentParentIDFunc: func(context.Context, null.Value[xid.ID], string) (documentCore.Summaries, error) {
					return documentCore.Summaries{{ID: _documentID}, {ID: siblingID}}, nil
				},
				UpdateDocumentTreeFunc: func(context.Context, documentCore.Summaries, string) error {
					return errors.New("boom")
				},
			}),
			Body:                                sameParentBody,
			RespCode:                            http.StatusInternalServerError,
			FetchAccessIndex:                    1,
			BeginTx:                             1,
			FetchDocument:                       1,
			FetchDocumentRules:                  1,
			FetchDocumentTreeByDocumentParentID: 1,
			UpdateDocumentTree:                  1,
			Rollback:                            1,
		},
		"Error returned by Tx.Commit": {
			DB: ownerDB(),
			Tx: ownerTx(&TxMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
				FetchDocumentTreeByDocumentParentIDFunc: func(context.Context, null.Value[xid.ID], string) (documentCore.Summaries, error) {
					return documentCore.Summaries{{ID: _documentID}, {ID: siblingID}}, nil
				},
				CommitFunc: func() error {
					return errors.New("boom")
				},
			}),
			Body:                                sameParentBody,
			RespCode:                            http.StatusInternalServerError,
			Committed:                           1,
			FetchAccessIndex:                    1,
			BeginTx:                             1,
			FetchDocument:                       1,
			FetchDocumentRules:                  1,
			FetchDocumentTreeByDocumentParentID: 1,
			UpdateDocumentTree:                  1,
			Rollback:                            1,
		},
		"Successful reorder within the same parent": {
			DB: memberDB(access.RoleEditor, access.RoleHidden),
			Tx: memberTx(&TxMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
				FetchDocumentTreeByDocumentParentIDFunc: func(context.Context, null.Value[xid.ID], string) (documentCore.Summaries, error) {
					return documentCore.Summaries{{ID: _documentID}, {ID: siblingID}}, nil
				},
			}, access.RoleEditor),
			Body:                                sameParentBody,
			RespCode:                            http.StatusOK,
			Committed:                           1,
			TreeCbs:                             1,
			FetchAccessIndex:                    1,
			BeginTx:                             1,
			FetchDocument:                       1,
			FetchDocumentRules:                  1,
			FetchDocumentTreeByDocumentParentID: 1,
			UpdateDocumentTree:                  1,
			Rollback:                            1,
		},
		"Successful move to a new parent": {
			DB: func() *DBMock {
				db := ownerDB()
				db.FetchInheritingDocumentIDsFunc = func(context.Context, xid.ID, string) ([]xid.ID, error) {
					return []xid.ID{_documentID}, nil
				}

				return db
			}(),
			Tx: ownerTx(&TxMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
				FetchDocumentTreeByDocumentParentIDFunc: func(_ context.Context, parentID null.Value[xid.ID], _ string) (documentCore.Summaries, error) {
					if parentID.Valid {
						// the requested new parent subtree.
						return documentCore.Summaries{{ID: siblingID}}, nil
					}

					// the old (root) subtree still holding the document.
					return documentCore.Summaries{{ID: _documentID}, {ID: siblingID}}, nil
				},
			}),
			Body:                                newParentBody,
			RespCode:                            http.StatusOK,
			Committed:                           1,
			TreeCbs:                             2,
			Maintainers:                         1,
			TagTreeCbs:                          1,
			FetchAccessIndex:                    1,
			BeginTx:                             1,
			FetchDocument:                       1,
			FetchDocumentRules:                  2,
			CheckDocumentCycle:                  1,
			FetchDocumentTreeByDocumentParentID: 2,
			UpdateDocumentTree:                  1,
			UpdateDocumentParentID:              1,
			Rollback:                            1,
			ResetConnections:                    1,
		},
		"New parent does not exist": {
			DB: func() *DBMock {
				db := ownerDB()
				db.FetchDocumentRulesFunc = func(_ context.Context, id xid.ID, _ string) (access.Rules, error) {
					if id == newParentID {
						return access.Rules{}, errutil.ErrNotFound
					}

					return access.Rules{}, nil
				}

				return db
			}(),
			Tx: &TxMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Body:               newParentBody,
			RespCode:           http.StatusNotFound,
			BeginTx:            1,
			FetchDocument:      1,
			FetchDocumentRules: 2,
			Rollback:           1,
		},
		"Error returned by DB.FetchDocumentRules": {
			DB: &DBMock{
				FetchDocumentRulesFunc: func(context.Context, xid.ID, string) (access.Rules, error) {
					return access.Rules{}, assert.AnError
				},
			},
			Tx: &TxMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Body:               sameParentBody,
			RespCode:           http.StatusInternalServerError,
			BeginTx:            1,
			FetchDocument:      1,
			FetchDocumentRules: 1,
			Rollback:           1,
		},
		"Reorder by a viewer": {
			DB: memberDB(access.RoleViewer, access.RoleHidden),
			Tx: &TxMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Body:               sameParentBody,
			RespCode:           http.StatusForbidden,
			RespJSON:           insufficientRole,
			BeginTx:            1,
			FetchDocument:      1,
			FetchDocumentRules: 1,
			Rollback:           1,
		},
		"Move by an editor of the document": {
			DB: memberDB(access.RoleEditor, access.RoleEditor),
			Tx: &TxMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Body:               newParentBody,
			RespCode:           http.StatusForbidden,
			RespJSON:           insufficientRole,
			BeginTx:            1,
			FetchDocument:      1,
			FetchDocumentRules: 1,
			Rollback:           1,
		},
		"Move under a parent the admin only views": {
			DB: memberDB(access.RoleAdmin, access.RoleViewer),
			Tx: &TxMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Body:               newParentBody,
			RespCode:           http.StatusForbidden,
			RespJSON:           insufficientRole,
			BeginTx:            1,
			FetchDocument:      1,
			FetchDocumentRules: 2,
			Rollback:           1,
		},
		"Error returned by Tx.CheckDocumentCycle": {
			DB: ownerDB(),
			Tx: &TxMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
				CheckDocumentCycleFunc: func(context.Context, xid.ID, xid.ID, string) (bool, error) {
					return false, errors.New("boom")
				},
			},
			Body:               newParentBody,
			RespCode:           http.StatusInternalServerError,
			BeginTx:            1,
			FetchDocument:      1,
			FetchDocumentRules: 2,
			CheckDocumentCycle: 1,
			Rollback:           1,
		},
		"New parent is the document or its descendant": {
			DB: ownerDB(),
			Tx: &TxMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
				CheckDocumentCycleFunc: func(context.Context, xid.ID, xid.ID, string) (bool, error) {
					return true, nil
				},
			},
			Body:               newParentBody,
			RespCode:           http.StatusBadRequest,
			BeginTx:            1,
			FetchDocument:      1,
			FetchDocumentRules: 2,
			CheckDocumentCycle: 1,
			Rollback:           1,
		},
		"Error returned by Tx.UpdateDocumentParentID": {
			DB: ownerDB(),
			Tx: &TxMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
				FetchDocumentTreeByDocumentParentIDFunc: func(_ context.Context, parentID null.Value[xid.ID], _ string) (documentCore.Summaries, error) {
					if parentID.Valid {
						return documentCore.Summaries{{ID: siblingID}}, nil
					}

					return documentCore.Summaries{{ID: _documentID}, {ID: siblingID}}, nil
				},
				UpdateDocumentParentIDFunc: func(context.Context, xid.ID, null.Value[xid.ID], string) error {
					return errors.New("boom")
				},
			},
			Body:                                newParentBody,
			RespCode:                            http.StatusInternalServerError,
			BeginTx:                             1,
			FetchDocument:                       1,
			FetchDocumentRules:                  2,
			CheckDocumentCycle:                  1,
			FetchDocumentTreeByDocumentParentID: 2,
			UpdateDocumentParentID:              1,
			Rollback:                            1,
		},
		"Error returned by Tx.FetchAccessIndex": {
			DB: ownerDB(),
			Tx: &TxMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
				FetchDocumentTreeByDocumentParentIDFunc: func(context.Context, null.Value[xid.ID], string) (documentCore.Summaries, error) {
					return documentCore.Summaries{{ID: _documentID}, {ID: siblingID}}, nil
				},
				FetchOrganizationMemberRoleFunc: stubRole(org.RoleOwner),
				FetchAccessIndexFunc: func(context.Context, string) (access.Index, error) {
					return access.Index{}, assert.AnError
				},
			},
			Body:                                sameParentBody,
			RespCode:                            http.StatusInternalServerError,
			BeginTx:                             1,
			FetchDocument:                       1,
			FetchDocumentRules:                  1,
			FetchAccessIndex:                    1,
			FetchDocumentTreeByDocumentParentID: 1,
			Rollback:                            1,
		},
		// the member is admin on the document through its old place and
		// only editor under the new parent.
		"Move gives the document the role of its new parent": {
			DB: func() *DBMock {
				db := memberDB(access.RoleAdmin, access.RoleEditor)
				db.FetchInheritingDocumentIDsFunc = func(context.Context, xid.ID, string) ([]xid.ID, error) {
					return []xid.ID{_documentID}, nil
				}

				return db
			}(),
			Tx: func() *TxMock {
				var moved bool

				return &TxMock{
					FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
						return storedDoc(), nil
					},
					FetchDocumentTreeByDocumentParentIDFunc: func(_ context.Context, parentID null.Value[xid.ID], _ string) (documentCore.Summaries, error) {
						if parentID.Valid {
							return documentCore.Summaries{{ID: siblingID}}, nil
						}

						return documentCore.Summaries{{ID: _documentID}, {ID: siblingID}}, nil
					},
					UpdateDocumentParentIDFunc: func(context.Context, xid.ID, null.Value[xid.ID], string) error {
						moved = true

						return nil
					},
					FetchOrganizationMemberRoleFunc: stubRole(org.RoleMember),
					FetchAccessIndexFunc: func(ctx context.Context, organizationID string) (access.Index, error) {
						role := access.RoleAdmin
						if moved {
							role = access.RoleEditor
						}

						return stubIndex(map[xid.ID]access.Role{
							_documentID: role,
							siblingID:   access.RoleViewer,
						})(ctx, organizationID)
					},
				}
			}(),
			Body:                                newParentBody,
			RespCode:                            http.StatusOK,
			Committed:                           1,
			TreeCbs:                             2,
			TagTreeCbs:                          1,
			Maintainers:                         1,
			FetchAccessIndex:                    1,
			BeginTx:                             1,
			FetchDocument:                       1,
			FetchDocumentRules:                  2,
			CheckDocumentCycle:                  1,
			FetchDocumentTreeByDocumentParentID: 2,
			UpdateDocumentTree:                  1,
			UpdateDocumentParentID:              1,
			Rollback:                            1,
			ResetConnections:                    1,
			Check: func(t *testing.T, rec *httptest.ResponseRecorder, _ *TxMock) {
				t.Helper()

				assert.JSONEq(t, `[`+
					`{"id":"`+_documentID.String()+`","documentName":"Doc","defaultBranchId":null,"icon":"","protected":false,"role":"editor"},`+
					`{"id":"`+siblingID.String()+`","documentName":"","defaultBranchId":null,"icon":"","protected":false,"role":"viewer"}`+
					`]`, rec.Body.String())
			},
		},
		"Reorder keeps a hidden sibling in place": {
			DB: memberDB(access.RoleEditor, access.RoleHidden),
			Tx: memberTx(&TxMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
				FetchDocumentTreeByDocumentParentIDFunc: func(context.Context, null.Value[xid.ID], string) (documentCore.Summaries, error) {
					return documentCore.Summaries{{ID: hiddenID}, {ID: siblingID}, {ID: _documentID}}, nil
				},
			}, access.RoleEditor),
			Body:                                sameParentBody,
			RespCode:                            http.StatusOK,
			Committed:                           1,
			TreeCbs:                             1,
			BeginTx:                             1,
			FetchDocument:                       1,
			FetchDocumentRules:                  1,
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
			DB: ownerDB(),
			Tx: ownerTx(&TxMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
				FetchDocumentTreeByDocumentParentIDFunc: func(context.Context, null.Value[xid.ID], string) (documentCore.Summaries, error) {
					return documentCore.Summaries{{ID: siblingID}, {ID: _documentID}}, nil
				},
			}),
			Body:                                sameParentBody,
			RespCode:                            http.StatusOK,
			Committed:                           1,
			TreeCbs:                             1,
			FetchAccessIndex:                    1,
			BeginTx:                             1,
			FetchDocument:                       1,
			FetchDocumentRules:                  1,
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
			assert.Len(t, c.Tx.FetchDocumentCalls(), c.FetchDocument)
			assert.Len(t, c.DB.FetchDocumentRulesCalls(), c.FetchDocumentRules)
			assert.Len(t, c.Tx.FetchAccessIndexCalls(), c.FetchAccessIndex)
			assert.Len(t, c.Tx.CheckDocumentCycleCalls(), c.CheckDocumentCycle)
			assert.Len(t, c.Tx.FetchDocumentTreeByDocumentParentIDCalls(), c.FetchDocumentTreeByDocumentParentID)
			assert.Len(t, c.Tx.UpdateDocumentTreeCalls(), c.UpdateDocumentTree)
			assert.Len(t, c.Tx.UpdateDocumentParentIDCalls(), c.UpdateDocumentParentID)
			assert.Len(t, c.Tx.CommitCalls(), c.Committed)
			assert.Len(t, c.Tx.RollbackCalls(), c.Rollback)
			assert.Equal(t, c.TreeCbs, cnt.tree)
			assert.Len(t, hdl.tags.(*TagNotifierMock).NotifyTreeChangeCalls(), c.TagTreeCbs)

			if c.FetchAccessIndex > 0 {
				assert.Equal(t, "org1", c.Tx.FetchAccessIndexCalls()[0].OrganizationID)

				mm := c.Tx.FetchOrganizationMemberRoleCalls()
				require.Len(t, mm, 1)
				assert.Equal(t, "org1", mm[0].OrganizationID)
				assert.Equal(t, "u1", mm[0].UserID)
			}

			mm := hdl.maintainers.(*MaintainersNotifierMock).NotifyMaintainersChangeCalls()
			require.Len(t, mm, c.Maintainers)

			for _, m := range mm {
				assert.Equal(t, "org1", m.OrganizationID)
				assert.Equal(t, []xid.ID{_documentID}, m.DocumentIDs)
			}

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
	index := stubIndex(map[xid.ID]access.Role{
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
				FetchOrganizationMemberRoleFunc: stubRole(org.RoleMember),
				FetchAccessIndexFunc:            index,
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
			assertAccessRead(t, c.DB)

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
				FetchRecentlyViewedDocumentsFunc: func(context.Context, string, string, search.ViewFrom, int) ([]search.RecentDocument, error) {
					return []search.RecentDocument{doc, hidden}, nil
				},
				FetchOrganizationMemberRoleFunc: stubRole(org.RoleMember),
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

			assertAccessRead(t, c.DB)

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

func Test_Handler_SearchDocumentsLegacy(t *testing.T) {
	hiddenID := xid.New()

	cc := map[string]struct {
		DB              *DBMock
		Searcher        *SearcherMock
		NoSession       bool
		Query           string
		RespCode        int
		RespBody        string
		SearchDocuments int
		Documents       search.DocumentFilter
	}{
		"No session in context": {
			DB:        &DBMock{},
			Searcher:  &SearcherMock{},
			NoSession: true,
			Query:     "?q=test",
			RespCode:  http.StatusUnauthorized,
		},
		"Error returned by DB.FetchAccessIndex": {
			DB: &DBMock{
				FetchAccessIndexFunc: func(context.Context, string) (access.Index, error) {
					return access.Index{}, assert.AnError
				},
			},
			Searcher: &SearcherMock{},
			Query:    "?q=test",
			RespCode: http.StatusInternalServerError,
		},
		"Invalid search query": {
			DB: &DBMock{},
			Searcher: &SearcherMock{
				SearchDocumentsFunc: func(context.Context, string, string, search.DocumentFilter) ([]byte, error) {
					return nil, search.ErrInvalidQuery
				},
			},
			RespCode:        http.StatusBadRequest,
			SearchDocuments: 1,
		},
		"Error returned by Searcher.SearchDocuments": {
			DB: &DBMock{},
			Searcher: &SearcherMock{
				SearchDocumentsFunc: func(context.Context, string, string, search.DocumentFilter) ([]byte, error) {
					return nil, errors.New("boom")
				},
			},
			Query:           "?q=test",
			RespCode:        http.StatusInternalServerError,
			SearchDocuments: 1,
		},
		"Successful search": {
			DB: &DBMock{
				FetchOrganizationMemberRoleFunc: stubRole(org.RoleMember),
				FetchAccessIndexFunc: stubIndex(map[xid.ID]access.Role{
					_documentID: access.RoleViewer,
					hiddenID:    access.RoleHidden,
				}),
			},
			Searcher: &SearcherMock{
				SearchDocumentsFunc: func(context.Context, string, string, search.DocumentFilter) ([]byte, error) {
					return []byte(`{"hits":[]}`), nil
				},
			},
			Query:           "?q=test",
			RespCode:        http.StatusOK,
			RespBody:        `{"hits":[]}`,
			SearchDocuments: 1,
			Documents:       search.DocumentFilter{IDs: []xid.ID{hiddenID}},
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

			hdl.SearchDocumentsLegacy(rec, req)

			assert.Equal(t, c.RespCode, rec.Code)
			assertAccessRead(t, c.DB)

			ss := c.Searcher.SearchDocumentsCalls()
			require.Len(t, ss, c.SearchDocuments)

			if c.SearchDocuments > 0 {
				assert.Equal(t, c.Documents, ss[0].Df)
			}

			if c.RespBody != "" {
				assert.JSONEq(t, c.RespBody, rec.Body.String())
				assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
			}
		})
	}
}

func Test_Handler_CreateDocument(t *testing.T) {
	validBody := `{"name":"New doc","icon":"mingcute:rocket-fill"}`
	parentID := xid.New()
	parentBody := `{"name":"New doc","icon":"mingcute:rocket-fill","parentId":"` + parentID.String() + `"}`

	cc := map[string]struct {
		DB                                  *DBMock
		Tx                                  *TxMock
		Queue                               *SearchQueueMock
		BeginErr                            error
		NoSession                           bool
		Body                                string
		RespCode                            int
		RespJSON                            string
		FetchDocumentRules                  int
		Committed                           int
		TreeCbs                             int
		BeginTx                             int
		InsertDocument                      int
		InsertDocumentActivityEntries       int
		RecordDocumentBranchHistoryEntry    int
		ReplaceDocumentRules                int
		Enqueue                             int
		FetchDocumentTreeByDocumentParentID int
		UpdateDocumentTree                  int
		Rollback                            int
	}{
		"No session in context": {
			Tx:        &TxMock{},
			NoSession: true,
			Body:      validBody,
			RespCode:  http.StatusUnauthorized,
		},
		"Invalid JSON body": {
			Tx:       &TxMock{},
			Body:     "{",
			RespCode: http.StatusBadRequest,
		},
		"Empty name": {
			Tx:       &TxMock{},
			Body:     `{"name":"","icon":"mingcute:rocket-fill"}`,
			RespCode: http.StatusBadRequest,
			RespJSON: `{"code":"document.invalid_name","message":"document name cannot be empty"}`,
		},
		"Name of only white space": {
			Tx:       &TxMock{},
			Body:     `{"name":"   ","icon":"mingcute:rocket-fill"}`,
			RespCode: http.StatusBadRequest,
			RespJSON: `{"code":"document.invalid_name","message":"document name cannot be empty"}`,
		},
		"Name over 200 characters": {
			Tx:       &TxMock{},
			Body:     `{"name":"` + strings.Repeat("a", 201) + `","icon":"mingcute:rocket-fill"}`,
			RespCode: http.StatusBadRequest,
			RespJSON: `{"code":"document.name_too_long","message":"document name cannot be longer than 200 characters"}`,
		},
		"Icon the picker does not offer": {
			Tx:       &TxMock{},
			Body:     `{"name":"New doc","icon":"not-an-icon"}`,
			RespCode: http.StatusBadRequest,
			RespJSON: `{"code":"document.invalid_icon","message":"document icon is not one the icon picker offers"}`,
		},
		"Error returned by DB.BeginTx": {
			Tx:       &TxMock{},
			BeginErr: errors.New("boom"),
			Body:     validBody,
			RespCode: http.StatusInternalServerError,
			BeginTx:  1,
		},
		"Parent document does not exist": {
			DB: &DBMock{
				FetchDocumentRulesFunc: func(context.Context, xid.ID, string) (access.Rules, error) {
					return access.Rules{}, errutil.ErrNotFound
				},
			},
			Tx:                 &TxMock{},
			Body:               parentBody,
			RespCode:           http.StatusNotFound,
			FetchDocumentRules: 1,
		},
		"Parent the member cannot edit": {
			DB: &DBMock{
				FetchOrganizationMemberRoleFunc: stubRole(org.RoleMember),
				FetchDocumentRulesFunc:          stubRules(access.RoleViewer),
			},
			Tx:                 &TxMock{},
			Body:               parentBody,
			RespCode:           http.StatusForbidden,
			RespJSON:           `{"code":"document_access.insufficient_role","message":"your role on this document does not allow this"}`,
			FetchDocumentRules: 1,
		},
		"Error returned by Tx.InsertDocument": {
			Tx: &TxMock{
				InsertDocumentFunc: func(context.Context, documentCore.Document) error {
					return errors.New("boom")
				},
			},
			Body:           validBody,
			RespCode:       http.StatusInternalServerError,
			BeginTx:        1,
			InsertDocument: 1,
			Rollback:       1,
		},
		"Error returned by Tx.InsertDocumentActivityEntries": {
			Tx: &TxMock{
				InsertDocumentActivityEntriesFunc: func(context.Context, ...activity.Entry) error {
					return errors.New("boom")
				},
			},
			Body:                             validBody,
			RespCode:                         http.StatusInternalServerError,
			BeginTx:                          1,
			InsertDocument:                   1,
			InsertDocumentActivityEntries:    1,
			RecordDocumentBranchHistoryEntry: 1,
			Rollback:                         1,
		},
		"Error returned by Tx.RecordDocumentBranchHistoryEntry": {
			Tx: &TxMock{
				RecordDocumentBranchHistoryEntryFunc: func(context.Context, xid.ID, string, null.String, bool) error {
					return errors.New("boom")
				},
			},
			Body:                             validBody,
			RespCode:                         http.StatusInternalServerError,
			BeginTx:                          1,
			InsertDocument:                   1,
			RecordDocumentBranchHistoryEntry: 1,
			Rollback:                         1,
		},
		"Error returned by SearchQueue.Enqueue": {
			Tx: &TxMock{},
			Queue: &SearchQueueMock{
				EnqueueFunc: func(context.Context, sqlutil.Tx, search.Job) error {
					return errors.New("boom")
				},
			},
			Body:                             validBody,
			RespCode:                         http.StatusInternalServerError,
			BeginTx:                          1,
			InsertDocument:                   1,
			InsertDocumentActivityEntries:    1,
			RecordDocumentBranchHistoryEntry: 1,
			Enqueue:                          1,
			Rollback:                         1,
		},
		"Error returned by Tx.ReplaceDocumentRules": {
			Tx: &TxMock{
				ReplaceDocumentRulesFunc: func(context.Context, access.Rules, string) error {
					return assert.AnError
				},
			},
			Body:                             validBody,
			RespCode:                         http.StatusInternalServerError,
			BeginTx:                          1,
			InsertDocument:                   1,
			InsertDocumentActivityEntries:    1,
			RecordDocumentBranchHistoryEntry: 1,
			Enqueue:                          1,
			ReplaceDocumentRules:             1,
			Rollback:                         1,
		},
		"Error returned by Tx.FetchDocumentTreeByDocumentParentID": {
			Tx: &TxMock{
				FetchDocumentTreeByDocumentParentIDFunc: func(context.Context, null.Value[xid.ID], string) (documentCore.Summaries, error) {
					return nil, errors.New("boom")
				},
			},
			Body:                                validBody,
			RespCode:                            http.StatusInternalServerError,
			BeginTx:                             1,
			InsertDocument:                      1,
			InsertDocumentActivityEntries:       1,
			RecordDocumentBranchHistoryEntry:    1,
			ReplaceDocumentRules:                1,
			Enqueue:                             1,
			FetchDocumentTreeByDocumentParentID: 1,
			Rollback:                            1,
		},
		"Sort index swap error": {
			Tx:                                  &TxMock{},
			Body:                                validBody,
			RespCode:                            http.StatusBadRequest,
			BeginTx:                             1,
			InsertDocument:                      1,
			InsertDocumentActivityEntries:       1,
			RecordDocumentBranchHistoryEntry:    1,
			ReplaceDocumentRules:                1,
			Enqueue:                             1,
			FetchDocumentTreeByDocumentParentID: 1,
			Rollback:                            1,
		},
		"Error returned by Tx.UpdateDocumentTree": {
			Tx: func() *TxMock {
				tx := insertAwareTx()
				tx.UpdateDocumentTreeFunc = func(context.Context, documentCore.Summaries, string) error {
					return errors.New("boom")
				}

				return tx
			}(),
			Body:                                validBody,
			RespCode:                            http.StatusInternalServerError,
			BeginTx:                             1,
			InsertDocument:                      1,
			InsertDocumentActivityEntries:       1,
			RecordDocumentBranchHistoryEntry:    1,
			ReplaceDocumentRules:                1,
			Enqueue:                             1,
			FetchDocumentTreeByDocumentParentID: 1,
			UpdateDocumentTree:                  1,
			Rollback:                            1,
		},
		"Error returned by Tx.Commit": {
			Tx: func() *TxMock {
				tx := insertAwareTx()
				tx.CommitFunc = func() error {
					return errors.New("boom")
				}

				return tx
			}(),
			Body:                                validBody,
			RespCode:                            http.StatusInternalServerError,
			Committed:                           1,
			BeginTx:                             1,
			InsertDocument:                      1,
			InsertDocumentActivityEntries:       1,
			RecordDocumentBranchHistoryEntry:    1,
			ReplaceDocumentRules:                1,
			Enqueue:                             1,
			FetchDocumentTreeByDocumentParentID: 1,
			UpdateDocumentTree:                  1,
			Rollback:                            1,
		},
		"Successful nested creation": {
			DB: &DBMock{
				FetchOrganizationMemberRoleFunc: stubRole(org.RoleMember),
				FetchDocumentRulesFunc:          stubRules(access.RoleEditor),
			},
			Tx:                                  insertAwareTx(),
			Body:                                parentBody,
			RespCode:                            http.StatusCreated,
			FetchDocumentRules:                  1,
			Committed:                           1,
			TreeCbs:                             1,
			BeginTx:                             1,
			InsertDocument:                      1,
			InsertDocumentActivityEntries:       1,
			RecordDocumentBranchHistoryEntry:    1,
			Enqueue:                             1,
			FetchDocumentTreeByDocumentParentID: 1,
			UpdateDocumentTree:                  1,
			Rollback:                            1,
		},
		"Successful creation": {
			Tx:                                  insertAwareTx(),
			Body:                                validBody,
			RespCode:                            http.StatusCreated,
			Committed:                           1,
			TreeCbs:                             1,
			BeginTx:                             1,
			InsertDocument:                      1,
			InsertDocumentActivityEntries:       1,
			RecordDocumentBranchHistoryEntry:    1,
			ReplaceDocumentRules:                1,
			Enqueue:                             1,
			FetchDocumentTreeByDocumentParentID: 1,
			UpdateDocumentTree:                  1,
			Rollback:                            1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			queue := c.Queue
			if queue == nil {
				queue = &SearchQueueMock{}
			}

			db := c.DB
			if db == nil {
				db = &DBMock{}
			}

			db.BeginTxFunc = testutil.StubBeginTx[sqlutil.Tx](c.Tx, c.BeginErr)

			hdl, cnt := newTestHandler(db, &fakePublisher{})
			hdl.searchQueue = queue

			rec := httptest.NewRecorder()

			hdl.CreateDocument(rec, newRequest(http.MethodPost, c.Body, c.NoSession, true, true))

			assert.Equal(t, c.RespCode, rec.Code)

			if c.RespJSON != "" {
				assert.JSONEq(t, c.RespJSON, rec.Body.String())
			}

			assert.Len(t, db.BeginTxCalls(), c.BeginTx)

			ff := db.FetchDocumentRulesCalls()
			require.Len(t, ff, c.FetchDocumentRules)

			if c.FetchDocumentRules > 0 {
				assert.Equal(t, parentID, ff[0].DocumentID)
				assert.Equal(t, "org1", ff[0].OrganizationID)
			}

			assert.Len(t, c.Tx.InsertDocumentCalls(), c.InsertDocument)
			assert.Len(t, c.Tx.InsertDocumentActivityEntriesCalls(), c.InsertDocumentActivityEntries)
			assert.Len(t, c.Tx.RecordDocumentBranchHistoryEntryCalls(), c.RecordDocumentBranchHistoryEntry)
			assert.Len(t, c.Tx.ReplaceDocumentRulesCalls(), c.ReplaceDocumentRules)
			assert.Empty(t, c.Tx.CopyDocumentRulesCalls())
			assert.Len(t, queue.EnqueueCalls(), c.Enqueue)
			assert.Len(t, c.Tx.FetchDocumentTreeByDocumentParentIDCalls(), c.FetchDocumentTreeByDocumentParentID)
			assert.Len(t, c.Tx.UpdateDocumentTreeCalls(), c.UpdateDocumentTree)
			assert.Len(t, c.Tx.CommitCalls(), c.Committed)
			assert.Len(t, c.Tx.RollbackCalls(), c.Rollback)
			assert.Equal(t, c.TreeCbs, cnt.tree)

			if c.RespCode == http.StatusCreated {
				assert.Contains(t, rec.Body.String(), `"New doc"`)

				doc := c.Tx.InsertDocumentCalls()[0].Doc
				// a nested document inherits, so only a top-level one
				// gets rules.
				if c.ReplaceDocumentRules != 0 {
					rules := c.Tx.ReplaceDocumentRulesCalls()[0]
					assert.Equal(t, access.CreatorRules(doc.ID, "u1"), rules.Rules)
					assert.Equal(t, "org1", rules.OrganizationID)
				}

				// the first content is a boundary entry, so a later edit
				// can be rolled back to it.
				require.Len(t, c.Tx.RecordDocumentBranchHistoryEntryCalls(), 1)
				entry := c.Tx.RecordDocumentBranchHistoryEntryCalls()[0]
				assert.Equal(t, c.Tx.InsertDocumentCalls()[0].Doc.BranchID, entry.BranchID)
				assert.Equal(t, "org1", entry.OrganizationID)
				assert.True(t, entry.Boundary)
				assert.Equal(t, null.StringFrom("u1"), entry.By)

				ee := c.Tx.InsertDocumentActivityEntriesCalls()[0].Entries
				require.Len(t, ee, 1)
				assert.Equal(t, activity.TypeDocumentCreated, ee[0].Type)
				assert.Equal(t, activity.UserActor("u1"), ee[0].Actor)
				assert.Equal(t, c.Tx.InsertDocumentCalls()[0].Doc.BranchID, ee[0].BranchID)

				// a new document has no source branch to copy hooks from.
				assert.Empty(t, c.Tx.FetchDocumentHooksByBranchIDCalls())
				assert.Empty(t, hdl.hookMan.(*HookManagerMock).SetUpBranchCalls())
			}
		})
	}
}

func Test_Handler_DeleteDocument(t *testing.T) {
	// subtreeDB serves the document and a subtree whose single page u2
	// created and whose rules make everyone an editor.
	subtreeDB := func(role org.Role) *DBMock {
		return &DBMock{
			FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
				return storedDoc(), nil
			},
			FetchOrganizationMemberRoleFunc: stubRole(role),
			FetchSubtreeAccessFunc: func(context.Context, xid.ID, string) (access.Subtree, error) {
				return access.Subtree{
					CreatorIDs: []null.String{null.StringFrom("u2")},
					Rules:      []access.Rules{{Everyone: access.RoleEditor}},
				}, nil
			},
		}
	}

	cc := map[string]struct {
		DB                 *DBMock
		Tx                 *TxMock
		Queue              *SearchQueueMock
		BeginErr           error
		NoSession          bool
		OmitDoc            bool
		RespCode           int
		RespJSON           string
		Committed          int
		TreeCbs            int
		FetchDocument      int
		FetchSubtreeAccess int
		BeginTx            int
		DeleteDocument     int
		Enqueue            int
		Rollback           int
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
		"Error returned by DB.FetchOrganizationMemberRole": {
			DB: &DBMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
				FetchOrganizationMemberRoleFunc: func(context.Context, string, string) (org.Role, error) {
					return "", assert.AnError
				},
			},
			Tx:            &TxMock{},
			RespCode:      http.StatusInternalServerError,
			FetchDocument: 1,
		},
		"Error returned by DB.FetchSubtreeAccess": {
			DB: &DBMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
				FetchSubtreeAccessFunc: func(context.Context, xid.ID, string) (access.Subtree, error) {
					return access.Subtree{}, assert.AnError
				},
			},
			Tx:                 &TxMock{},
			RespCode:           http.StatusInternalServerError,
			FetchDocument:      1,
			FetchSubtreeAccess: 1,
		},
		"Subtree the member neither created nor administers": {
			DB:                 subtreeDB(org.RoleMember),
			Tx:                 &TxMock{},
			RespCode:           http.StatusForbidden,
			RespJSON:           `{"code":"document_access.restricted_subtree","message":"only admins of every document below, or the person who created them all and can still edit them, can delete this document"}`,
			FetchDocument:      1,
			FetchSubtreeAccess: 1,
		},
		"Error returned by DB.BeginTx": {
			DB:                 subtreeDB(org.RoleOwner),
			Tx:                 &TxMock{},
			BeginErr:           errors.New("boom"),
			RespCode:           http.StatusInternalServerError,
			FetchDocument:      1,
			FetchSubtreeAccess: 1,
			BeginTx:            1,
		},
		"Error returned by Tx.DeleteDocument": {
			DB: subtreeDB(org.RoleOwner),
			Tx: &TxMock{
				DeleteDocumentFunc: func(context.Context, xid.ID, string) ([]xid.ID, error) {
					return nil, errors.New("boom")
				},
			},
			RespCode:           http.StatusInternalServerError,
			FetchDocument:      1,
			FetchSubtreeAccess: 1,
			BeginTx:            1,
			DeleteDocument:     1,
			Rollback:           1,
		},
		"Error returned by SearchQueue.Enqueue": {
			DB: subtreeDB(org.RoleOwner),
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
			RespCode:           http.StatusInternalServerError,
			FetchDocument:      1,
			FetchSubtreeAccess: 1,
			BeginTx:            1,
			DeleteDocument:     1,
			Enqueue:            1,
			Rollback:           1,
		},
		"Error returned by Tx.Commit": {
			DB: subtreeDB(org.RoleOwner),
			Tx: &TxMock{
				CommitFunc: func() error {
					return errors.New("boom")
				},
			},
			RespCode:           http.StatusInternalServerError,
			Committed:          1,
			FetchDocument:      1,
			FetchSubtreeAccess: 1,
			BeginTx:            1,
			DeleteDocument:     1,
			Rollback:           1,
		},
		"Owner deletes a subtree they did not create": {
			DB: subtreeDB(org.RoleOwner),
			Tx: &TxMock{
				DeleteDocumentFunc: func(_ context.Context, id xid.ID, _ string) ([]xid.ID, error) {
					return []xid.ID{id}, nil
				},
			},
			RespCode:           http.StatusOK,
			Committed:          1,
			TreeCbs:            1,
			FetchDocument:      1,
			FetchSubtreeAccess: 1,
			BeginTx:            1,
			DeleteDocument:     1,
			Enqueue:            1,
			Rollback:           1,
		},
		"Successful deletion by the creator of every page": {
			DB: &DBMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
				FetchOrganizationMemberRoleFunc: stubRole(org.RoleMember),
				FetchSubtreeAccessFunc: func(context.Context, xid.ID, string) (access.Subtree, error) {
					return access.Subtree{
						CreatorIDs: []null.String{null.StringFrom("u1")},
						Rules:      []access.Rules{{Everyone: access.RoleEditor}},
					}, nil
				},
			},
			Tx: &TxMock{
				DeleteDocumentFunc: func(_ context.Context, id xid.ID, _ string) ([]xid.ID, error) {
					return []xid.ID{id}, nil
				},
			},
			RespCode:           http.StatusOK,
			Committed:          1,
			TreeCbs:            1,
			FetchDocument:      1,
			FetchSubtreeAccess: 1,
			BeginTx:            1,
			DeleteDocument:     1,
			Enqueue:            1,
			Rollback:           1,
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

			ss := c.DB.FetchSubtreeAccessCalls()
			require.Len(t, ss, c.FetchSubtreeAccess)

			if c.FetchSubtreeAccess > 0 {
				assert.Equal(t, _documentID, ss[0].ID)
				assert.Equal(t, "org1", ss[0].OrganizationID)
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
	// imageDB serves a document whose content holds an image served by that
	// same document, plus the file row that image refers to. Duplication
	// copies the file from that row.
	imageDB := func() *DBMock {
		return &DBMock{
			FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
				doc := storedDoc()
				doc.Content = documentCore.RootBlock{
					Type: documentCore.BlockNodeDoc,
					Content: []documentCore.Block{
						{
							Type: documentCore.BlockNodeImageBlock,
							Attrs: documentCore.Attributes{
								"uid": "img-1-aaaaaaaaaaaaaaa",
								"src": "https://app.test/core" + documentCore.FilePath(_documentID, "img-1-aaaaaaaaaaaaaaa", "shot.png"),
							},
						},
					},
				}

				return doc, nil
			},
			FetchDocumentFileFunc: func(_ context.Context, id, organizationID string) (*file.File, error) {
				f := file.NewFile(id, file.LocationDocument, "key", _documentID, organizationID, "shot.png", 1024, "image/png")

				return &f, nil
			},
		}
	}

	cc := map[string]struct {
		DB        *DBMock
		Tx        *TxMock
		Storer    *StorerMock
		BeginErr  error
		NoSession bool
		OmitDoc   bool
		RespCode  int
		Committed int
		TreeCbs   int
		Copies    int
		// CopiedUID is the source block uid the case's hook is anchored
		// to.
		CopiedUID                           string
		FetchDocument                       int
		FetchDocumentRules                  int
		BeginTx                             int
		InsertDocument                      int
		InsertDocumentActivityEntries       int
		FetchDocumentHooksByBranchID        int
		InsertDocumentHook                  int
		RecordDocumentBranchHistoryEntry    int
		CopyBranchTags                      int
		CopyDocumentRules                   int
		Enqueue                             int
		FetchDocumentTreeByDocumentParentID int
		UpdateDocumentTree                  int
		Rollback                            int
		SetUpBranch                         int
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
		"Parent the member cannot edit": {
			DB: &DBMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					doc := storedDoc()
					doc.ParentID = null.ValueFrom(xid.New())

					return doc, nil
				},
				FetchOrganizationMemberRoleFunc: stubRole(org.RoleMember),
				FetchDocumentRulesFunc:          stubRules(access.RoleViewer),
			},
			Tx:                 &TxMock{},
			RespCode:           http.StatusForbidden,
			FetchDocument:      1,
			FetchDocumentRules: 1,
		},
		"Error returned by DB.BeginTx": {
			DB: &DBMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx:            &TxMock{},
			BeginErr:      errors.New("boom"),
			RespCode:      http.StatusInternalServerError,
			FetchDocument: 1,
			BeginTx:       1,
		},
		"Error returned by Tx.InsertDocument": {
			DB: &DBMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx: &TxMock{
				InsertDocumentFunc: func(context.Context, documentCore.Document) error {
					return errors.New("boom")
				},
			},
			RespCode:       http.StatusInternalServerError,
			FetchDocument:  1,
			BeginTx:        1,
			InsertDocument: 1,
			Rollback:       1,
		},
		"Error returned by Tx.InsertDocumentActivityEntries": {
			DB: &DBMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx: &TxMock{
				InsertDocumentActivityEntriesFunc: func(context.Context, ...activity.Entry) error {
					return errors.New("boom")
				},
			},
			RespCode:                         http.StatusInternalServerError,
			FetchDocument:                    1,
			BeginTx:                          1,
			InsertDocument:                   1,
			InsertDocumentActivityEntries:    1,
			RecordDocumentBranchHistoryEntry: 1,
			FetchDocumentHooksByBranchID:     1,
			Rollback:                         1,
		},
		"Error returned by Tx.CopyBranchTags": {
			DB: &DBMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx: &TxMock{
				CopyBranchTagsFunc: func(context.Context, string, xid.ID, xid.ID) error {
					return errors.New("boom")
				},
			},
			RespCode:                         http.StatusInternalServerError,
			FetchDocument:                    1,
			BeginTx:                          1,
			InsertDocument:                   1,
			InsertDocumentActivityEntries:    1,
			FetchDocumentHooksByBranchID:     1,
			RecordDocumentBranchHistoryEntry: 1,
			CopyBranchTags:                   1,
			Rollback:                         1,
		},
		"Sort index swap error": {
			DB: &DBMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx:                                  &TxMock{},
			RespCode:                            http.StatusBadRequest,
			FetchDocument:                       1,
			BeginTx:                             1,
			InsertDocument:                      1,
			InsertDocumentActivityEntries:       1,
			FetchDocumentHooksByBranchID:        1,
			RecordDocumentBranchHistoryEntry:    1,
			CopyBranchTags:                      1,
			CopyDocumentRules:                   1,
			Enqueue:                             1,
			FetchDocumentTreeByDocumentParentID: 1,
			Rollback:                            1,
		},
		"Error returned by Tx.Commit": {
			DB: &DBMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx: func() *TxMock {
				tx := insertAwareTx()
				tx.CommitFunc = func() error {
					return errors.New("boom")
				}

				return tx
			}(),
			RespCode:                            http.StatusInternalServerError,
			Committed:                           1,
			FetchDocument:                       1,
			BeginTx:                             1,
			InsertDocument:                      1,
			InsertDocumentActivityEntries:       1,
			FetchDocumentHooksByBranchID:        1,
			RecordDocumentBranchHistoryEntry:    1,
			CopyBranchTags:                      1,
			CopyDocumentRules:                   1,
			Enqueue:                             1,
			FetchDocumentTreeByDocumentParentID: 1,
			UpdateDocumentTree:                  1,
			Rollback:                            1,
		},
		"Successful duplication": {
			DB: &DBMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx:                                  insertAwareTx(),
			RespCode:                            http.StatusCreated,
			Committed:                           1,
			TreeCbs:                             1,
			FetchDocument:                       1,
			BeginTx:                             1,
			InsertDocument:                      1,
			InsertDocumentActivityEntries:       1,
			FetchDocumentHooksByBranchID:        1,
			RecordDocumentBranchHistoryEntry:    1,
			CopyBranchTags:                      1,
			CopyDocumentRules:                   1,
			Enqueue:                             1,
			FetchDocumentTreeByDocumentParentID: 1,
			UpdateDocumentTree:                  1,
			Rollback:                            1,
			SetUpBranch:                         1,
		},
		"Files are copied along with the document": {
			DB:                                  imageDB(),
			Tx:                                  insertAwareTx(),
			Storer:                              &StorerMock{},
			RespCode:                            http.StatusCreated,
			Committed:                           1,
			TreeCbs:                             1,
			Copies:                              1,
			FetchDocument:                       1,
			BeginTx:                             1,
			InsertDocument:                      1,
			InsertDocumentActivityEntries:       1,
			FetchDocumentHooksByBranchID:        1,
			RecordDocumentBranchHistoryEntry:    1,
			CopyBranchTags:                      1,
			CopyDocumentRules:                   1,
			Enqueue:                             1,
			FetchDocumentTreeByDocumentParentID: 1,
			UpdateDocumentTree:                  1,
			Rollback:                            1,
			SetUpBranch:                         1,
		},
		"Failing file copy still yields the duplicate": {
			DB: imageDB(),
			Tx: insertAwareTx(),
			Storer: &StorerMock{
				CopyFunc: func(context.Context, string, string, string, string) error {
					return errors.New("boom")
				},
			},
			RespCode:                            http.StatusCreated,
			Committed:                           1,
			TreeCbs:                             1,
			Copies:                              1,
			FetchDocument:                       1,
			BeginTx:                             1,
			InsertDocument:                      1,
			InsertDocumentActivityEntries:       1,
			FetchDocumentHooksByBranchID:        1,
			RecordDocumentBranchHistoryEntry:    1,
			CopyBranchTags:                      1,
			CopyDocumentRules:                   1,
			Enqueue:                             1,
			FetchDocumentTreeByDocumentParentID: 1,
			UpdateDocumentTree:                  1,
			Rollback:                            1,
			SetUpBranch:                         1,
		},
		"Hooks follow the regenerated block uids": {
			DB: imageDB(),
			Tx: func() *TxMock {
				tx := insertAwareTx()
				tx.FetchDocumentHooksByBranchIDFunc = func(context.Context, xid.ID, string) ([]hookCore.Hook, error) {
					return []hookCore.Hook{{BlockID: null.StringFrom("img-1-aaaaaaaaaaaaaaa")}}, nil
				}

				return tx
			}(),
			Storer:                              &StorerMock{},
			RespCode:                            http.StatusCreated,
			Committed:                           1,
			TreeCbs:                             1,
			Copies:                              1,
			CopiedUID:                           "img-1-aaaaaaaaaaaaaaa",
			FetchDocument:                       1,
			BeginTx:                             1,
			InsertDocument:                      1,
			InsertDocumentActivityEntries:       1,
			FetchDocumentHooksByBranchID:        1,
			InsertDocumentHook:                  1,
			RecordDocumentBranchHistoryEntry:    1,
			CopyBranchTags:                      1,
			CopyDocumentRules:                   1,
			Enqueue:                             1,
			FetchDocumentTreeByDocumentParentID: 1,
			UpdateDocumentTree:                  1,
			Rollback:                            1,
			SetUpBranch:                         1,
		},
		"Error returned by Tx.FetchDocumentHooksByBranchID": {
			DB: &DBMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*documentCore.Document, error) {
					return storedDoc(), nil
				},
			},
			Tx: func() *TxMock {
				tx := insertAwareTx()
				tx.FetchDocumentHooksByBranchIDFunc = func(context.Context, xid.ID, string) ([]hookCore.Hook, error) {
					return nil, errors.New("boom")
				}

				return tx
			}(),
			RespCode:                     http.StatusInternalServerError,
			FetchDocument:                1,
			BeginTx:                      1,
			InsertDocument:               1,
			FetchDocumentHooksByBranchID: 1,
			Rollback:                     1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			storer := c.Storer
			if storer == nil {
				storer = &StorerMock{}
			}

			c.DB.BeginTxFunc = testutil.StubBeginTx[sqlutil.Tx](c.Tx, c.BeginErr)

			hdl, cnt := newTestHandler(c.DB, &fakePublisher{})
			hdl.storer = storer

			queue := &SearchQueueMock{}
			hdl.searchQueue = queue

			man := &HookManagerMock{}
			hdl.hookMan = man

			rec := httptest.NewRecorder()

			hdl.DuplicateDocument(rec, newRequest(http.MethodPost, "", c.NoSession, c.OmitDoc, true))

			assert.Equal(t, c.RespCode, rec.Code)
			assert.Len(t, c.DB.FetchDocumentCalls(), c.FetchDocument)
			assert.Len(t, c.DB.BeginTxCalls(), c.BeginTx)
			assert.Len(t, c.Tx.InsertDocumentCalls(), c.InsertDocument)
			assert.Len(t, c.Tx.InsertDocumentActivityEntriesCalls(), c.InsertDocumentActivityEntries)
			assert.Len(t, c.Tx.FetchDocumentHooksByBranchIDCalls(), c.FetchDocumentHooksByBranchID)
			assert.Len(t, c.Tx.InsertDocumentHookCalls(), c.InsertDocumentHook)
			assert.Len(t, c.Tx.RecordDocumentBranchHistoryEntryCalls(), c.RecordDocumentBranchHistoryEntry)
			assert.Len(t, c.Tx.CopyBranchTagsCalls(), c.CopyBranchTags)
			assert.Len(t, c.Tx.CopyDocumentRulesCalls(), c.CopyDocumentRules)
			assert.Empty(t, c.Tx.ReplaceDocumentRulesCalls())
			assert.Len(t, queue.EnqueueCalls(), c.Enqueue)
			assert.Len(t, c.Tx.FetchDocumentTreeByDocumentParentIDCalls(), c.FetchDocumentTreeByDocumentParentID)
			assert.Len(t, c.Tx.UpdateDocumentTreeCalls(), c.UpdateDocumentTree)
			assert.Len(t, c.Tx.CommitCalls(), c.Committed)
			assert.Len(t, c.Tx.RollbackCalls(), c.Rollback)
			assert.Len(t, man.SetUpBranchCalls(), c.SetUpBranch)
			assert.Equal(t, c.TreeCbs, cnt.tree)

			assert.Len(t, c.DB.FetchDocumentRulesCalls(), c.FetchDocumentRules)

			assert.Len(t, c.DB.FetchDocumentFileCalls(), c.Copies)
			assert.Len(t, c.DB.InsertDocumentFileCalls(), c.Copies)
			assert.Len(t, storer.CopyCalls(), c.Copies)

			if c.RespCode == http.StatusCreated {
				// the duplicate is a new document owned by the caller.
				require.Len(t, c.Tx.InsertDocumentCalls(), 1)
				dupl := c.Tx.InsertDocumentCalls()[0].Doc
				assert.NotEqual(t, _documentID, dupl.ID)

				// the duplicate copies the source's rules, not its parent's.
				rules := c.Tx.CopyDocumentRulesCalls()[0]
				assert.Equal(t, _documentID, rules.FromID)
				assert.Equal(t, dupl.ID, rules.DocumentID)
				assert.Equal(t, "org1", rules.OrganizationID)

				// the entry lands on the copy and points at the source.
				ee := c.Tx.InsertDocumentActivityEntriesCalls()[0].Entries
				require.Len(t, ee, 1)
				assert.Equal(t, activity.TypeDocumentDuplicated, ee[0].Type)
				assert.Equal(t, dupl.BranchID, ee[0].BranchID)
				assert.Equal(t, activity.NewTarget(activity.TargetKindDocument, _documentID.String()), ee[0].Target)

				// the copy's default branch takes the source's tags before
				// the commit.
				require.Len(t, c.Tx.CopyBranchTagsCalls(), 1)
				assert.Equal(t, _branchID, c.Tx.CopyBranchTagsCalls()[0].FromBranchID)
				assert.Equal(t, dupl.BranchID, c.Tx.CopyBranchTagsCalls()[0].ToBranchID)

				// the hooks are copied inside the transaction, re-anchored
				// to the duplicate's regenerated block uids, and set up once
				// it commits.
				hh := c.Tx.FetchDocumentHooksByBranchIDCalls()
				require.Len(t, hh, 1)
				assert.Equal(t, _branchID, hh[0].BranchID)
				assert.Equal(t, "org1", hh[0].OrganizationID)

				pp := man.SetUpBranchCalls()
				require.Len(t, pp, 1)
				assert.Equal(t, dupl.BranchID, pp[0].BranchID)

				if c.CopiedUID != "" {
					ii := c.Tx.InsertDocumentHookCalls()
					require.Len(t, ii, 1)
					assert.Equal(t, null.ValueFrom(dupl.ID), ii[0].Hk.DocumentID)
					assert.True(t, ii[0].Hk.BlockID.Valid)
					assert.NotEqual(t, c.CopiedUID, ii[0].Hk.BlockID.String)
				}

				// the duplicate starts with a boundary entry.
				require.Len(t, c.Tx.RecordDocumentBranchHistoryEntryCalls(), 1)
				entry := c.Tx.RecordDocumentBranchHistoryEntryCalls()[0]
				assert.Equal(t, dupl.BranchID, entry.BranchID)
				assert.True(t, entry.Boundary)
			}
		})
	}
}

func Test_Handler_copyDocumentFiles(t *testing.T) {
	toDocumentID := xid.New()

	fileDB := func() *DBMock {
		return &DBMock{
			FetchDocumentFileFunc: func(_ context.Context, id, organizationID string) (*file.File, error) {
				f := file.NewFile(id, file.LocationComment, file.Key(organizationID, _documentID, id), _documentID, organizationID, "shot.png", 1024, "image/png")

				return &f, nil
			},
		}
	}

	cc := map[string]struct {
		DB                *DBMock
		Storer            *StorerMock
		Files             map[string]string
		Inserts           int
		Copies            int
		FetchDocumentFile int
	}{
		"Nothing to copy": {
			DB:     fileDB(),
			Storer: &StorerMock{},
			Files:  map[string]string{},
		},
		"Error returned by DB.FetchDocumentFile": {
			DB: &DBMock{
				FetchDocumentFileFunc: func(context.Context, string, string) (*file.File, error) {
					return nil, errors.New("boom")
				},
			},
			Storer:            &StorerMock{},
			Files:             map[string]string{"old-1": "new-1"},
			FetchDocumentFile: 1,
		},
		"File of another document": {
			DB: &DBMock{
				FetchDocumentFileFunc: func(_ context.Context, id, organizationID string) (*file.File, error) {
					other := xid.New()
					f := file.NewFile(id, file.LocationComment, file.Key(organizationID, other, id), other, organizationID, "shot.png", 1024, "image/png")

					return &f, nil
				},
			},
			Storer:            &StorerMock{},
			Files:             map[string]string{"old-1": "new-1"},
			FetchDocumentFile: 1,
		},
		"Error returned by DB.InsertDocumentFile": {
			DB: func() *DBMock {
				db := fileDB()
				db.InsertDocumentFileFunc = func(context.Context, file.File) error {
					return errors.New("boom")
				}

				return db
			}(),
			Storer:            &StorerMock{},
			Files:             map[string]string{"old-1": "new-1"},
			Inserts:           1,
			FetchDocumentFile: 1,
		},
		"Error returned by Storer.Copy": {
			DB: fileDB(),
			Storer: &StorerMock{
				CopyFunc: func(context.Context, string, string, string, string) error {
					return errors.New("boom")
				},
			},
			Files:             map[string]string{"old-1": "new-1"},
			Inserts:           1,
			Copies:            1,
			FetchDocumentFile: 1,
		},
		"Successful copy": {
			DB:                fileDB(),
			Storer:            &StorerMock{},
			Files:             map[string]string{"old-1": "new-1"},
			Inserts:           1,
			Copies:            1,
			FetchDocumentFile: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			hdl, _ := newTestHandler(c.DB, &fakePublisher{})
			hdl.storer = c.Storer

			hdl.copyDocumentFiles(t.Context(), c.Files, _documentID, toDocumentID, "org1")

			assert.Len(t, c.DB.FetchDocumentFileCalls(), c.FetchDocumentFile)

			ff := c.DB.InsertDocumentFileCalls()
			require.Len(t, ff, c.Inserts)

			cf := c.Storer.CopyCalls()
			require.Len(t, cf, c.Copies)

			if c.Inserts == 0 {
				return
			}

			// the copy owns its row, keyed under the new document.
			assert.Equal(t, "new-1", ff[0].F.ID)
			assert.Equal(t, file.LocationComment, ff[0].F.Location)
			assert.Equal(t, file.Key("org1", toDocumentID, "new-1"), ff[0].F.StorageKey)
			assert.Equal(t, toDocumentID, ff[0].F.DocumentID.V)

			if c.Copies == 0 {
				return
			}

			// the copy goes from the source row's key to the new row's, so
			// both carry the extension.
			assert.Equal(t, file.Folder("org1", _documentID)+"/", cf[0].SrcFolder)
			assert.Equal(t, "old-1", cf[0].SrcID)
			assert.Equal(t, file.Folder("org1", toDocumentID)+"/", cf[0].DstFolder)
			assert.Equal(t, "new-1", cf[0].DstID)
		})
	}
}

func Test_Handler_insertDocument(t *testing.T) {
	doc := documentCore.Document{ID: xid.New(), BranchID: xid.New()}
	sourceBranchID := xid.New()
	entry := activity.NewDocumentCreated(activity.UserActor("u1"), doc)

	type check func(*testing.T, *TxMock, *SearchQueueMock)

	checks := func(cc ...check) []check { return cc }

	wasInsertDocumentCalled := func(count int) check {
		return func(t *testing.T, tx *TxMock, _ *SearchQueueMock) {
			ff := tx.InsertDocumentCalls()
			require.Len(t, ff, count)

			if count == 0 {
				return
			}

			assert.Equal(t, doc, ff[0].Doc)
		}
	}

	wasFetchHooksCalled := func(count int) check {
		return func(t *testing.T, tx *TxMock, _ *SearchQueueMock) {
			ff := tx.FetchDocumentHooksByBranchIDCalls()
			require.Len(t, ff, count)

			if count == 0 {
				return
			}

			assert.Equal(t, sourceBranchID, ff[0].BranchID)
			assert.Equal(t, "org1", ff[0].OrganizationID)
		}
	}

	wasRecordHistoryCalled := func(count int) check {
		return func(t *testing.T, tx *TxMock, _ *SearchQueueMock) {
			ff := tx.RecordDocumentBranchHistoryEntryCalls()
			require.Len(t, ff, count)

			if count == 0 {
				return
			}

			assert.Equal(t, doc.BranchID, ff[0].BranchID)
			assert.Equal(t, "org1", ff[0].OrganizationID)
			assert.Equal(t, null.StringFrom("u1"), ff[0].By)
			assert.True(t, ff[0].Boundary)
		}
	}

	wasInsertActivityCalled := func(count int) check {
		return func(t *testing.T, tx *TxMock, _ *SearchQueueMock) {
			ff := tx.InsertDocumentActivityEntriesCalls()
			require.Len(t, ff, count)

			if count == 0 {
				return
			}

			assert.Equal(t, []activity.Entry{entry}, ff[0].Entries)
		}
	}

	wasCopyTagsCalled := func(count int) check {
		return func(t *testing.T, tx *TxMock, _ *SearchQueueMock) {
			ff := tx.CopyBranchTagsCalls()
			require.Len(t, ff, count)

			if count == 0 {
				return
			}

			assert.Equal(t, "org1", ff[0].OrganizationID)
			assert.Equal(t, sourceBranchID, ff[0].FromBranchID)
			assert.Equal(t, doc.BranchID, ff[0].ToBranchID)
		}
	}

	wasEnqueueCalled := func(count int) check {
		return func(t *testing.T, tx *TxMock, queue *SearchQueueMock) {
			ff := queue.EnqueueCalls()
			require.Len(t, ff, count)

			if count == 0 {
				return
			}

			assert.Same(t, tx, ff[0].Tx)
			assert.Equal(t, search.BranchScope("org1", doc.ID, doc.BranchID), ff[0].J)
		}
	}

	cc := map[string]struct {
		Tx     *TxMock
		Queue  *SearchQueueMock
		Source null.Value[xid.ID]
		Err    error
		Checks []check
	}{
		"Error returned by Tx.InsertDocument": {
			Tx:  &TxMock{InsertDocumentFunc: func(context.Context, documentCore.Document) error { return assert.AnError }},
			Err: assert.AnError,
			Checks: checks(
				wasInsertDocumentCalled(1),
				wasRecordHistoryCalled(0),
				wasEnqueueCalled(0),
			),
		},
		"Error returned by Tx.FetchDocumentHooksByBranchID": {
			Tx: &TxMock{FetchDocumentHooksByBranchIDFunc: func(context.Context, xid.ID, string) ([]hookCore.Hook, error) {
				return nil, assert.AnError
			}},
			Source: null.ValueFrom(sourceBranchID),
			Err:    assert.AnError,
			Checks: checks(
				wasInsertDocumentCalled(1),
				wasFetchHooksCalled(1),
				wasRecordHistoryCalled(0),
				wasEnqueueCalled(0),
			),
		},
		"Error returned by Tx.RecordDocumentBranchHistoryEntry": {
			Tx: &TxMock{RecordDocumentBranchHistoryEntryFunc: func(context.Context, xid.ID, string, null.String, bool) error {
				return assert.AnError
			}},
			Err: assert.AnError,
			Checks: checks(
				wasFetchHooksCalled(0),
				wasRecordHistoryCalled(1),
				wasInsertActivityCalled(0),
				wasEnqueueCalled(0),
			),
		},
		"Error returned by Tx.InsertDocumentActivityEntries": {
			Tx:  &TxMock{InsertDocumentActivityEntriesFunc: func(context.Context, ...activity.Entry) error { return assert.AnError }},
			Err: assert.AnError,
			Checks: checks(
				wasRecordHistoryCalled(1),
				wasInsertActivityCalled(1),
				wasEnqueueCalled(0),
			),
		},
		"Error returned by Tx.CopyBranchTags": {
			Tx:     &TxMock{CopyBranchTagsFunc: func(context.Context, string, xid.ID, xid.ID) error { return assert.AnError }},
			Source: null.ValueFrom(sourceBranchID),
			Err:    assert.AnError,
			Checks: checks(
				wasInsertActivityCalled(1),
				wasCopyTagsCalled(1),
				wasEnqueueCalled(0),
			),
		},
		"Error returned by SearchQueue.Enqueue": {
			Tx:    &TxMock{},
			Queue: &SearchQueueMock{EnqueueFunc: func(context.Context, sqlutil.Tx, search.Job) error { return assert.AnError }},
			Err:   assert.AnError,
			Checks: checks(
				wasEnqueueCalled(1),
			),
		},
		"New document": {
			Tx: &TxMock{},
			Checks: checks(
				wasInsertDocumentCalled(1),
				wasFetchHooksCalled(0),
				wasRecordHistoryCalled(1),
				wasInsertActivityCalled(1),
				wasCopyTagsCalled(0),
				wasEnqueueCalled(1),
			),
		},
		"Copy of another branch": {
			Tx:     &TxMock{},
			Source: null.ValueFrom(sourceBranchID),
			Checks: checks(
				wasInsertDocumentCalled(1),
				wasFetchHooksCalled(1),
				wasRecordHistoryCalled(1),
				wasInsertActivityCalled(1),
				wasCopyTagsCalled(1),
				wasEnqueueCalled(1),
			),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			queue := c.Queue
			if queue == nil {
				queue = &SearchQueueMock{}
			}

			hdl, _ := newTestHandler(&DBMock{}, &fakePublisher{})
			hdl.searchQueue = queue

			err := hdl.insertDocument(t.Context(), c.Tx, doc, entry, c.Source, nil, auth.Session{UserID: "u1", ActiveOrganizationID: "org1"})
			testutil.AssertEqualError(t, c.Err, err)

			for _, ch := range c.Checks {
				ch(t, c.Tx, queue)
			}
		})
	}
}

func Test_moveDocumentToTop(t *testing.T) {
	doc := documentCore.Document{ID: xid.New()}
	other := xid.New()

	cc := map[string]struct {
		Tree      documentCore.Summaries
		FetchErr  error
		UpdateErr error
		Err       error
		Updated   []xid.ID
	}{
		"Error returned by Tx.FetchDocumentTreeByDocumentParentID": {
			FetchErr: assert.AnError,
			Err:      assert.AnError,
		},
		"Document missing from the tree": {
			Tree: documentCore.Summaries{{ID: other}},
			Err:  assert.AnError,
		},
		"Error returned by Tx.UpdateDocumentTree": {
			Tree:      documentCore.Summaries{{ID: other}, {ID: doc.ID}},
			UpdateErr: assert.AnError,
			Err:       assert.AnError,
			Updated:   []xid.ID{doc.ID, other},
		},
		"Document moved first": {
			Tree:    documentCore.Summaries{{ID: other}, {ID: doc.ID}},
			Updated: []xid.ID{doc.ID, other},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			tx := &TxMock{
				FetchDocumentTreeByDocumentParentIDFunc: func(context.Context, null.Value[xid.ID], string) (documentCore.Summaries, error) {
					return c.Tree, c.FetchErr
				},
				UpdateDocumentTreeFunc: func(context.Context, documentCore.Summaries, string) error { return c.UpdateErr },
			}

			err := moveDocumentToTop(t.Context(), tx, doc, "org1")
			testutil.AssertEqualError(t, c.Err, err)

			if c.Updated == nil {
				assert.Empty(t, tx.UpdateDocumentTreeCalls())

				return
			}

			require.Len(t, tx.UpdateDocumentTreeCalls(), 1)

			ids := make([]xid.ID, 0, len(c.Updated))
			for _, s := range tx.UpdateDocumentTreeCalls()[0].Ss {
				ids = append(ids, s.ID)
			}

			assert.Equal(t, c.Updated, ids)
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
