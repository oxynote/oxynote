package access

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	accessCore "github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	orgCore "github.com/oxynote/oxynote/server/core/internal/org"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	"github.com/oxynote/oxynote/server/core/pkg/sqlutil"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

var (
	// _documentID is the document the tests operate on.
	_documentID = xid.New()

	// _parentID is the parent _documentID inherits from.
	_parentID = xid.New()

	// _groupID is the access group u1 is in.
	_groupID = xid.New()
)

// serve runs a handler method on a request with the given method carrying
// the body, one path parameter and, unless noSession is set, a session of
// u1 in org1.
func serve(handle http.HandlerFunc, method, body, param, value string, noSession bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "http://test.com/", strings.NewReader(body))
	ctx := testutil.AddChiCtx(req.Context(), param, value)

	if !noSession {
		ctx = auth.AddSessionToContext(ctx, auth.Session{
			UserID:               "u1",
			ActiveOrganizationID: "org1",
		})
	}

	rec := httptest.NewRecorder()
	handle(rec, req.WithContext(ctx))

	return rec
}

// stubCaller makes the caller a member with the organization role who is in
// _groupID, or fails the role read with err.
func stubCaller(db *DBMock, role orgCore.Role, err error) {
	db.FetchOrganizationMemberRoleFunc = func(context.Context, string, string) (orgCore.Role, error) {
		return role, err
	}
	db.FetchUserAccessGroupIDsFunc = func(context.Context, string, string) ([]xid.ID, error) {
		return []xid.ID{_groupID}, nil
	}
}

// stubDB returns a database in which the document follows the rules and is
// the only one that does.
func stubDB(rules accessCore.Rules) *DBMock {
	return &DBMock{
		FetchInheritingDocumentIDsFunc: func(context.Context, xid.ID, string) ([]xid.ID, error) {
			return []xid.ID{_documentID}, nil
		},
		FetchDocumentRulesFunc: func(context.Context, xid.ID, string) (accessCore.Rules, error) {
			return rules, nil
		},
	}
}

// stubTx returns a transaction in which the document follows the rules.
func stubTx(rules accessCore.Rules) *TxMock {
	return &TxMock{
		FetchDocumentRulesFunc: func(context.Context, xid.ID, string) (accessCore.Rules, error) {
			return rules, nil
		},
	}
}

// adminRules returns the document's own rules, with u1's group as admin
// and u1 listed as its maintainer.
func adminRules() accessCore.Rules {
	return accessCore.Rules{
		SourceDocumentID: _documentID,
		Everyone:         accessCore.RoleViewer,
		Grants: []accessCore.Grant{{
			Subject: accessCore.Subject{Type: accessCore.SubjectGroup, ID: _groupID.String()},
			Role:    accessCore.RoleAdmin,
			Options: accessCore.GroupOptions{MaintainerIDs: []string{"u1"}},
		}},
	}
}

// editorRules returns the parent's rules, which make u1 an editor.
func editorRules() accessCore.Rules {
	return accessCore.Rules{
		SourceDocumentID: _parentID,
		Everyone:         accessCore.RoleEditor,
		Grants: []accessCore.Grant{{
			Subject:    accessCore.Subject{Type: accessCore.SubjectUser, ID: "u2"},
			Role:       accessCore.RoleAdmin,
			Maintainer: true,
		}},
	}
}

// hiddenRules returns rules that hide the document from u1.
func hiddenRules() accessCore.Rules {
	rules := editorRules()
	rules.Everyone = accessCore.RoleHidden

	return rules
}

// _validJSON is a rules body that Validate accepts.
const _validJSON = `{"everyone":"hidden","grants":[{"subject":{"type":"user","id":"u1"},"role":"admin","maintainer":true}]}`

func Test_NewHandler(t *testing.T) {
	t.Parallel()

	db := &DBMock{}
	realtime := &ConnectionResetterMock{}
	tree := &TreeNotifierMock{}
	tags := &TagNotifierMock{}
	hdl := NewHandler(slog.New(slog.DiscardHandler), db, realtime, tree, tags)

	require.NotNil(t, hdl)
	assert.NotNil(t, hdl.log)
	assert.Equal(t, db, hdl.db)
	assert.Equal(t, realtime, hdl.realtime)
	assert.Equal(t, tree, hdl.tree)
	assert.Equal(t, tags, hdl.tags)
}

func Test_Handler_FetchDocumentRules(t *testing.T) {
	t.Parallel()

	type check func(*testing.T, *DBMock, *httptest.ResponseRecorder)

	checks := func(cc ...check) []check { return cc }

	hasResp := func(code int, body string) check {
		return func(t *testing.T, _ *DBMock, rec *httptest.ResponseRecorder) {
			testutil.AssertResponse(t, rec, code, body)
		}
	}

	wasFetchRulesCalled := func(count int) check {
		return func(t *testing.T, db *DBMock, _ *httptest.ResponseRecorder) {
			ff := db.FetchDocumentRulesCalls()
			require.Len(t, ff, count)

			for _, f := range ff {
				assert.Equal(t, _documentID, f.DocumentID)
				assert.Equal(t, "org1", f.OrganizationID)
			}
		}
	}

	cc := map[string]struct {
		Role       orgCore.Role
		RoleErr    error
		DB         *DBMock
		NoSession  bool
		DocumentID string
		Checks     []check
	}{
		"No session in context": {
			DB:         &DBMock{},
			NoSession:  true,
			DocumentID: _documentID.String(),
			Checks: checks(
				hasResp(http.StatusUnauthorized, `{"code":"account.not_authenticated","message":"not authenticated"}`),
				wasFetchRulesCalled(0),
			),
		},
		"Invalid document id": {
			DB:         &DBMock{},
			DocumentID: "bogus",
			Checks: checks(
				hasResp(http.StatusNotFound, `{"code":"general","message":"not found"}`),
				wasFetchRulesCalled(0),
			),
		},
		"Error returned by DB.FetchOrganizationMemberRole": {
			RoleErr:    assert.AnError,
			DB:         &DBMock{},
			DocumentID: _documentID.String(),
			Checks: checks(
				hasResp(http.StatusInternalServerError, `{"code":"general","message":"internal server error"}`),
				wasFetchRulesCalled(0),
			),
		},
		"Error returned by DB.FetchDocumentRules": {
			Role: orgCore.RoleMember,
			DB: &DBMock{
				FetchDocumentRulesFunc: func(context.Context, xid.ID, string) (accessCore.Rules, error) {
					return accessCore.Rules{}, assert.AnError
				},
			},
			DocumentID: _documentID.String(),
			Checks: checks(
				hasResp(http.StatusInternalServerError, `{"code":"general","message":"internal server error"}`),
				wasFetchRulesCalled(1),
			),
		},
		"Hidden document": {
			Role:       orgCore.RoleMember,
			DB:         stubDB(hiddenRules()),
			DocumentID: _documentID.String(),
			Checks: checks(
				hasResp(http.StatusNotFound, `{"code":"general","message":"not found"}`),
				wasFetchRulesCalled(1),
			),
		},
		"Inherited rules for an editor": {
			Role:       orgCore.RoleMember,
			DB:         stubDB(editorRules()),
			DocumentID: _documentID.String(),
			Checks: checks(
				hasResp(http.StatusOK, `{
					"sourceDocumentId":"`+_parentID.String()+`",
					"inherited":true,
					"everyone":"editor",
					"grants":[{"subject":{"type":"user","id":"u2"},"role":"admin","maintainer":true}],
					"canManage":false
				}`),
				wasFetchRulesCalled(1),
			),
		},
		"Default rules for an owner": {
			Role: orgCore.RoleOwner,
			DB: stubDB(accessCore.Rules{
				Everyone: accessCore.RoleEditor,
				Grants:   []accessCore.Grant{},
			}),
			DocumentID: _documentID.String(),
			Checks: checks(
				hasResp(http.StatusOK, `{
					"sourceDocumentId":null,
					"inherited":false,
					"everyone":"editor",
					"grants":[],
					"canManage":true
				}`),
				wasFetchRulesCalled(1),
			),
		},
		"Own rules for an admin": {
			Role:       orgCore.RoleMember,
			DB:         stubDB(adminRules()),
			DocumentID: _documentID.String(),
			Checks: checks(
				hasResp(http.StatusOK, `{
					"sourceDocumentId":"`+_documentID.String()+`",
					"inherited":false,
					"everyone":"viewer",
					"grants":[{"subject":{"type":"group","id":"`+_groupID.String()+`"},"role":"admin","maintainer":false,"options":{"maintainerIds":["u1"]}}],
					"canManage":true
				}`),
				wasFetchRulesCalled(1),
			),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			stubCaller(c.DB, c.Role, c.RoleErr)

			hdl := Handler{log: slog.New(slog.DiscardHandler), db: c.DB}
			rec := serve(hdl.FetchDocumentRules, http.MethodGet, "", "documentId", c.DocumentID, c.NoSession)

			for _, ch := range c.Checks {
				ch(t, c.DB, rec)
			}
		})
	}
}

func Test_Handler_UpdateDocumentRules(t *testing.T) {
	t.Parallel()

	// deps holds the collaborators besides the database, and how often
	// a document access change was announced.
	type deps struct {
		tx       *TxMock
		realtime *ConnectionResetterMock
		tree     *TreeNotifierMock
		tags     *TagNotifierMock
		changes  int
	}

	type check func(*testing.T, *DBMock, deps, *httptest.ResponseRecorder)

	checks := func(cc ...check) []check { return cc }

	hasResp := func(code int, body string) check {
		return func(t *testing.T, _ *DBMock, _ deps, rec *httptest.ResponseRecorder) {
			testutil.AssertResponse(t, rec, code, body)
		}
	}

	wasFetchRulesCalled := func(count int) check {
		return func(t *testing.T, db *DBMock, _ deps, _ *httptest.ResponseRecorder) {
			assert.Len(t, db.FetchDocumentRulesCalls(), count)
		}
	}

	wasReplaceCalled := func(count int) check {
		return func(t *testing.T, _ *DBMock, d deps, _ *httptest.ResponseRecorder) {
			rr := d.tx.ReplaceDocumentRulesCalls()
			require.Len(t, rr, count)

			for _, r := range rr {
				assert.Equal(t, activity.UserActor("u1"), r.Actor)
				assert.Equal(t, "org1", r.OrganizationID)
				assert.Equal(t, accessCore.Rules{
					SourceDocumentID: _documentID,
					Everyone:         accessCore.RoleHidden,
					Grants: []accessCore.Grant{{
						Subject:    accessCore.Subject{Type: accessCore.SubjectUser, ID: "u1"},
						Role:       accessCore.RoleAdmin,
						Maintainer: true,
					}},
				}, r.Rules)
			}
		}
	}

	wasResetCalled := func(count int) check {
		return func(t *testing.T, _ *DBMock, d deps, _ *httptest.ResponseRecorder) {
			calls := d.realtime.ResetConnectionsCalls()
			require.Len(t, calls, count)

			for _, call := range calls {
				assert.Equal(t, []xid.ID{_documentID}, call.DocumentIDs)
				assert.Empty(t, call.UserIDs)
			}
		}
	}

	wasNotifyCalled := func(count int) check {
		return func(t *testing.T, _ *DBMock, d deps, _ *httptest.ResponseRecorder) {
			trees := d.tree.NotifyTreeChangeCalls()
			require.Len(t, trees, count)

			for _, call := range trees {
				assert.Equal(t, "org1", call.OrganizationID)
			}

			tags := d.tags.NotifyTreeChangeCalls()
			require.Len(t, tags, count)

			for _, call := range tags {
				assert.Equal(t, "org1", call.OrganizationID)
			}
		}
	}

	wasChangeCalled := func(count int) check {
		return func(t *testing.T, _ *DBMock, d deps, _ *httptest.ResponseRecorder) {
			assert.Equal(t, count, d.changes)
		}
	}

	hasTxCalls := func(locks, commits int) check {
		return func(t *testing.T, _ *DBMock, d deps, _ *httptest.ResponseRecorder) {
			assert.Len(t, d.tx.LockOrganizationCalls(), locks)
			assert.Len(t, d.tx.CommitCalls(), commits)
			assert.Len(t, d.tx.RollbackCalls(), locks)
		}
	}

	replaceFails := func(tx *TxMock) *TxMock {
		tx.ReplaceDocumentRulesFunc = func(context.Context, activity.Actor, accessCore.Rules, string) error {
			return assert.AnError
		}

		return tx
	}

	commitFails := func(tx *TxMock) *TxMock {
		tx.CommitFunc = func() error { return assert.AnError }

		return tx
	}

	cc := map[string]struct {
		Role       orgCore.Role
		DB         *DBMock
		Tx         *TxMock
		BeginErr   error
		NoSession  bool
		DocumentID string
		JSON       string
		Checks     []check
	}{
		"No session in context": {
			DB:         &DBMock{},
			NoSession:  true,
			Tx:         &TxMock{},
			DocumentID: _documentID.String(),
			JSON:       _validJSON,
			Checks: checks(
				hasResp(http.StatusUnauthorized, `{"code":"account.not_authenticated","message":"not authenticated"}`),
				wasFetchRulesCalled(0),
				wasReplaceCalled(0),
				hasTxCalls(0, 0),
				wasChangeCalled(0),
				wasResetCalled(0),
				wasNotifyCalled(0),
			),
		},
		"Invalid document id": {
			DB:         &DBMock{},
			Tx:         &TxMock{},
			DocumentID: "bogus",
			JSON:       _validJSON,
			Checks: checks(
				hasResp(http.StatusNotFound, `{"code":"general","message":"not found"}`),
				wasFetchRulesCalled(0),
				wasReplaceCalled(0),
				hasTxCalls(0, 0),
				wasChangeCalled(0),
				wasResetCalled(0),
				wasNotifyCalled(0),
			),
		},
		"Error returned by DB.FetchDocumentRules": {
			Role: orgCore.RoleMember,
			DB: &DBMock{
				FetchDocumentRulesFunc: func(context.Context, xid.ID, string) (accessCore.Rules, error) {
					return accessCore.Rules{}, assert.AnError
				},
			},
			Tx:         &TxMock{},
			DocumentID: _documentID.String(),
			JSON:       _validJSON,
			Checks: checks(
				hasResp(http.StatusInternalServerError, `{"code":"general","message":"internal server error"}`),
				wasFetchRulesCalled(1),
				wasReplaceCalled(0),
				hasTxCalls(0, 0),
				wasChangeCalled(0),
				wasResetCalled(0),
				wasNotifyCalled(0),
			),
		},
		"Hidden document": {
			Role:       orgCore.RoleMember,
			DB:         stubDB(hiddenRules()),
			Tx:         &TxMock{},
			DocumentID: _documentID.String(),
			JSON:       _validJSON,
			Checks: checks(
				hasResp(http.StatusNotFound, `{"code":"general","message":"not found"}`),
				wasFetchRulesCalled(1),
				wasReplaceCalled(0),
				hasTxCalls(0, 0),
				wasChangeCalled(0),
				wasResetCalled(0),
				wasNotifyCalled(0),
			),
		},
		"Editor who is not an admin": {
			Role:       orgCore.RoleMember,
			DB:         stubDB(editorRules()),
			Tx:         &TxMock{},
			DocumentID: _documentID.String(),
			JSON:       _validJSON,
			Checks: checks(
				hasResp(http.StatusForbidden, `{"code":"document_access.insufficient_role","message":"your role on this document does not allow this"}`),
				wasFetchRulesCalled(1),
				wasReplaceCalled(0),
				hasTxCalls(0, 0),
				wasChangeCalled(0),
				wasResetCalled(0),
				wasNotifyCalled(0),
			),
		},
		"Malformed body on a hidden document": {
			Role:       orgCore.RoleMember,
			DB:         stubDB(hiddenRules()),
			Tx:         &TxMock{},
			DocumentID: _documentID.String(),
			JSON:       `{`,
			Checks: checks(
				hasResp(http.StatusNotFound, `{"code":"general","message":"not found"}`),
				wasFetchRulesCalled(1),
				wasReplaceCalled(0),
				hasTxCalls(0, 0),
				wasChangeCalled(0),
				wasResetCalled(0),
				wasNotifyCalled(0),
			),
		},
		"Malformed body": {
			Role:       orgCore.RoleMember,
			DB:         stubDB(adminRules()),
			Tx:         &TxMock{},
			DocumentID: _documentID.String(),
			JSON:       `{`,
			Checks: checks(
				hasResp(http.StatusBadRequest, `{"code":"request.invalid_json","message":"invalid JSON body"}`),
				wasFetchRulesCalled(1),
				wasReplaceCalled(0),
				hasTxCalls(0, 0),
				wasChangeCalled(0),
				wasResetCalled(0),
				wasNotifyCalled(0),
			),
		},
		"Rules without a maintainer": {
			Role:       orgCore.RoleMember,
			DB:         stubDB(adminRules()),
			Tx:         &TxMock{},
			DocumentID: _documentID.String(),
			JSON:       `{"everyone":"hidden","grants":[{"subject":{"type":"user","id":"u1"},"role":"admin","maintainer":false}]}`,
			Checks: checks(
				hasResp(http.StatusBadRequest, `{"code":"document_access.no_maintainer","message":"a document needs at least one maintainer"}`),
				wasFetchRulesCalled(1),
				wasReplaceCalled(0),
				hasTxCalls(0, 0),
				wasChangeCalled(0),
				wasResetCalled(0),
				wasNotifyCalled(0),
			),
		},
		"Error returned by DB.BeginTx": {
			Role:       orgCore.RoleMember,
			DB:         stubDB(adminRules()),
			BeginErr:   assert.AnError,
			Tx:         &TxMock{},
			DocumentID: _documentID.String(),
			JSON:       _validJSON,
			Checks: checks(
				hasResp(http.StatusInternalServerError, `{"code":"general","message":"internal server error"}`),
				wasFetchRulesCalled(1),
				wasReplaceCalled(0),
				hasTxCalls(0, 0),
				wasChangeCalled(0),
				wasResetCalled(0),
				wasNotifyCalled(0),
			),
		},
		"Admin who lost the role while the body was read": {
			Role:       orgCore.RoleMember,
			DB:         stubDB(adminRules()),
			Tx:         stubTx(editorRules()),
			DocumentID: _documentID.String(),
			JSON:       _validJSON,
			Checks: checks(
				hasResp(http.StatusForbidden, `{"code":"document_access.insufficient_role","message":"your role on this document does not allow this"}`),
				wasFetchRulesCalled(1),
				wasReplaceCalled(0),
				hasTxCalls(1, 0),
				wasChangeCalled(0),
				wasResetCalled(0),
				wasNotifyCalled(0),
			),
		},
		"Error returned by Tx.Commit": {
			Role:       orgCore.RoleMember,
			DB:         stubDB(adminRules()),
			Tx:         commitFails(stubTx(adminRules())),
			DocumentID: _documentID.String(),
			JSON:       _validJSON,
			Checks: checks(
				hasResp(http.StatusInternalServerError, `{"code":"general","message":"internal server error"}`),
				wasFetchRulesCalled(1),
				wasReplaceCalled(1),
				hasTxCalls(1, 1),
				wasChangeCalled(0),
				wasResetCalled(0),
				wasNotifyCalled(0),
			),
		},
		"Error returned by Tx.ReplaceDocumentRules": {
			Role:       orgCore.RoleMember,
			DB:         stubDB(adminRules()),
			Tx:         replaceFails(stubTx(adminRules())),
			DocumentID: _documentID.String(),
			JSON:       _validJSON,
			Checks: checks(
				hasResp(http.StatusInternalServerError, `{"code":"general","message":"internal server error"}`),
				wasFetchRulesCalled(1),
				wasReplaceCalled(1),
				hasTxCalls(1, 0),
				wasChangeCalled(0),
				wasResetCalled(0),
				wasNotifyCalled(0),
			),
		},
		"Successful update by an admin": {
			Role:       orgCore.RoleMember,
			DB:         stubDB(adminRules()),
			Tx:         stubTx(adminRules()),
			DocumentID: _documentID.String(),
			JSON:       _validJSON,
			Checks: checks(
				hasResp(http.StatusNoContent, ""),
				wasFetchRulesCalled(1),
				wasReplaceCalled(1),
				hasTxCalls(1, 1),
				wasChangeCalled(1),
				wasResetCalled(1),
				wasNotifyCalled(1),
			),
		},
		"Successful update by an owner": {
			Role:       orgCore.RoleOwner,
			DB:         stubDB(hiddenRules()),
			Tx:         stubTx(hiddenRules()),
			DocumentID: _documentID.String(),
			JSON:       _validJSON,
			Checks: checks(
				hasResp(http.StatusNoContent, ""),
				wasFetchRulesCalled(1),
				wasReplaceCalled(1),
				hasTxCalls(1, 1),
				wasChangeCalled(1),
				wasResetCalled(1),
				wasNotifyCalled(1),
			),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			stubCaller(c.DB, c.Role, nil)

			c.DB.BeginTxFunc = testutil.StubBeginTx[sqlutil.Tx](c.Tx, c.BeginErr)
			c.Tx.FetchOrganizationMemberRoleFunc = c.DB.FetchOrganizationMemberRoleFunc
			c.Tx.FetchUserAccessGroupIDsFunc = c.DB.FetchUserAccessGroupIDsFunc

			d := deps{
				tx:       c.Tx,
				realtime: &ConnectionResetterMock{},
				tree:     &TreeNotifierMock{},
				tags:     &TagNotifierMock{},
			}
			hdl := Handler{
				log:      slog.New(slog.DiscardHandler),
				db:       c.DB,
				realtime: d.realtime,
				tree:     d.tree,
				tags:     d.tags,
			}
			hdl.documentAccess.changeCallback = func(_ context.Context, orgID string, documentID xid.ID) {
				assert.Equal(t, "org1", orgID)
				assert.Equal(t, _documentID, documentID)

				d.changes++
			}

			rec := serve(hdl.UpdateDocumentRules, http.MethodPut, c.JSON, "documentId", c.DocumentID, c.NoSession)

			for _, ch := range c.Checks {
				ch(t, c.DB, d, rec)
			}
		})
	}
}

func Test_Handler_DeleteDocumentRules(t *testing.T) {
	t.Parallel()

	// deps holds the collaborators besides the database, and how often
	// a document access change was announced.
	type deps struct {
		tx       *TxMock
		realtime *ConnectionResetterMock
		tree     *TreeNotifierMock
		tags     *TagNotifierMock
		changes  int
	}

	type check func(*testing.T, *DBMock, deps, *httptest.ResponseRecorder)

	checks := func(cc ...check) []check { return cc }

	hasResp := func(code int, body string) check {
		return func(t *testing.T, _ *DBMock, _ deps, rec *httptest.ResponseRecorder) {
			testutil.AssertResponse(t, rec, code, body)
		}
	}

	wasFetchRulesCalled := func(count int) check {
		return func(t *testing.T, _ *DBMock, d deps, _ *httptest.ResponseRecorder) {
			assert.Len(t, d.tx.FetchDocumentRulesCalls(), count)
		}
	}

	wasClearCalled := func(count int) check {
		return func(t *testing.T, _ *DBMock, d deps, _ *httptest.ResponseRecorder) {
			cc := d.tx.ClearDocumentRulesCalls()
			require.Len(t, cc, count)

			for _, c := range cc {
				assert.Equal(t, activity.UserActor("u1"), c.Actor)
				assert.Equal(t, _documentID, c.DocumentID)
				assert.Equal(t, "org1", c.OrganizationID)
			}
		}
	}

	wasResetCalled := func(count int) check {
		return func(t *testing.T, _ *DBMock, d deps, _ *httptest.ResponseRecorder) {
			calls := d.realtime.ResetConnectionsCalls()
			require.Len(t, calls, count)

			for _, call := range calls {
				assert.Equal(t, []xid.ID{_documentID}, call.DocumentIDs)
				assert.Empty(t, call.UserIDs)
			}
		}
	}

	wasNotifyCalled := func(count int) check {
		return func(t *testing.T, _ *DBMock, d deps, _ *httptest.ResponseRecorder) {
			trees := d.tree.NotifyTreeChangeCalls()
			require.Len(t, trees, count)

			for _, call := range trees {
				assert.Equal(t, "org1", call.OrganizationID)
			}

			tags := d.tags.NotifyTreeChangeCalls()
			require.Len(t, tags, count)

			for _, call := range tags {
				assert.Equal(t, "org1", call.OrganizationID)
			}
		}
	}

	wasChangeCalled := func(count int) check {
		return func(t *testing.T, _ *DBMock, d deps, _ *httptest.ResponseRecorder) {
			assert.Equal(t, count, d.changes)
		}
	}

	hasTxCalls := func(locks, commits int) check {
		return func(t *testing.T, _ *DBMock, d deps, _ *httptest.ResponseRecorder) {
			assert.Len(t, d.tx.LockOrganizationCalls(), locks)
			assert.Len(t, d.tx.CommitCalls(), commits)
			assert.Len(t, d.tx.RollbackCalls(), locks)
		}
	}

	clearFails := func(tx *TxMock) *TxMock {
		tx.ClearDocumentRulesFunc = func(context.Context, activity.Actor, xid.ID, string) error {
			return accessCore.ErrTopLevelRules
		}

		return tx
	}

	commitFails := func(tx *TxMock) *TxMock {
		tx.CommitFunc = func() error { return assert.AnError }

		return tx
	}

	cc := map[string]struct {
		Role       orgCore.Role
		DB         *DBMock
		Tx         *TxMock
		BeginErr   error
		NoSession  bool
		DocumentID string
		Checks     []check
	}{
		"No session in context": {
			DB:         &DBMock{},
			NoSession:  true,
			Tx:         &TxMock{},
			DocumentID: _documentID.String(),
			Checks: checks(
				hasResp(http.StatusUnauthorized, `{"code":"account.not_authenticated","message":"not authenticated"}`),
				wasFetchRulesCalled(0),
				wasClearCalled(0),
				hasTxCalls(0, 0),
				wasChangeCalled(0),
				wasResetCalled(0),
				wasNotifyCalled(0),
			),
		},
		"Invalid document id": {
			DB:         &DBMock{},
			Tx:         &TxMock{},
			DocumentID: "bogus",
			Checks: checks(
				hasResp(http.StatusNotFound, `{"code":"general","message":"not found"}`),
				wasFetchRulesCalled(0),
				wasClearCalled(0),
				hasTxCalls(0, 0),
				wasChangeCalled(0),
				wasResetCalled(0),
				wasNotifyCalled(0),
			),
		},
		"Error returned by Tx.FetchDocumentRules": {
			Role: orgCore.RoleMember,
			DB:   &DBMock{},
			Tx: &TxMock{
				FetchDocumentRulesFunc: func(context.Context, xid.ID, string) (accessCore.Rules, error) {
					return accessCore.Rules{}, assert.AnError
				},
			},
			DocumentID: _documentID.String(),
			Checks: checks(
				hasResp(http.StatusInternalServerError, `{"code":"general","message":"internal server error"}`),
				wasFetchRulesCalled(1),
				wasClearCalled(0),
				hasTxCalls(1, 0),
				wasChangeCalled(0),
				wasResetCalled(0),
				wasNotifyCalled(0),
			),
		},
		"Hidden document": {
			Role:       orgCore.RoleMember,
			DB:         &DBMock{},
			Tx:         stubTx(hiddenRules()),
			DocumentID: _documentID.String(),
			Checks: checks(
				hasResp(http.StatusNotFound, `{"code":"general","message":"not found"}`),
				wasFetchRulesCalled(1),
				wasClearCalled(0),
				hasTxCalls(1, 0),
				wasChangeCalled(0),
				wasResetCalled(0),
				wasNotifyCalled(0),
			),
		},
		"Editor who is not an admin": {
			Role:       orgCore.RoleMember,
			DB:         &DBMock{},
			Tx:         stubTx(editorRules()),
			DocumentID: _documentID.String(),
			Checks: checks(
				hasResp(http.StatusForbidden, `{"code":"document_access.insufficient_role","message":"your role on this document does not allow this"}`),
				wasFetchRulesCalled(1),
				wasClearCalled(0),
				hasTxCalls(1, 0),
				wasChangeCalled(0),
				wasResetCalled(0),
				wasNotifyCalled(0),
			),
		},
		"Error returned by DB.BeginTx": {
			Role:       orgCore.RoleMember,
			DB:         &DBMock{},
			BeginErr:   assert.AnError,
			Tx:         &TxMock{},
			DocumentID: _documentID.String(),
			Checks: checks(
				hasResp(http.StatusInternalServerError, `{"code":"general","message":"internal server error"}`),
				wasFetchRulesCalled(0),
				wasClearCalled(0),
				hasTxCalls(0, 0),
				wasChangeCalled(0),
				wasResetCalled(0),
				wasNotifyCalled(0),
			),
		},
		"Error returned by Tx.Commit": {
			Role:       orgCore.RoleMember,
			DB:         &DBMock{},
			Tx:         commitFails(stubTx(adminRules())),
			DocumentID: _documentID.String(),
			Checks: checks(
				hasResp(http.StatusInternalServerError, `{"code":"general","message":"internal server error"}`),
				wasFetchRulesCalled(1),
				wasClearCalled(1),
				hasTxCalls(1, 1),
				wasChangeCalled(0),
				wasResetCalled(0),
				wasNotifyCalled(0),
			),
		},
		"Error returned by Tx.ClearDocumentRules": {
			Role:       orgCore.RoleMember,
			DB:         &DBMock{},
			Tx:         clearFails(stubTx(adminRules())),
			DocumentID: _documentID.String(),
			Checks: checks(
				hasResp(http.StatusConflict, `{"code":"document_access.top_level_rules","message":"a top-level document must keep its own rules"}`),
				wasFetchRulesCalled(1),
				wasClearCalled(1),
				hasTxCalls(1, 0),
				wasChangeCalled(0),
				wasResetCalled(0),
				wasNotifyCalled(0),
			),
		},
		"Successful delete": {
			Role:       orgCore.RoleMember,
			DB:         stubDB(adminRules()),
			Tx:         stubTx(adminRules()),
			DocumentID: _documentID.String(),
			Checks: checks(
				hasResp(http.StatusNoContent, ""),
				wasFetchRulesCalled(1),
				wasClearCalled(1),
				hasTxCalls(1, 1),
				wasChangeCalled(1),
				wasResetCalled(1),
				wasNotifyCalled(1),
			),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			stubCaller(c.DB, c.Role, nil)

			c.DB.BeginTxFunc = testutil.StubBeginTx[sqlutil.Tx](c.Tx, c.BeginErr)
			c.Tx.FetchOrganizationMemberRoleFunc = c.DB.FetchOrganizationMemberRoleFunc
			c.Tx.FetchUserAccessGroupIDsFunc = c.DB.FetchUserAccessGroupIDsFunc

			d := deps{
				tx:       c.Tx,
				realtime: &ConnectionResetterMock{},
				tree:     &TreeNotifierMock{},
				tags:     &TagNotifierMock{},
			}
			hdl := Handler{
				log:      slog.New(slog.DiscardHandler),
				db:       c.DB,
				realtime: d.realtime,
				tree:     d.tree,
				tags:     d.tags,
			}
			hdl.documentAccess.changeCallback = func(_ context.Context, orgID string, documentID xid.ID) {
				assert.Equal(t, "org1", orgID)
				assert.Equal(t, _documentID, documentID)

				d.changes++
			}

			rec := serve(hdl.DeleteDocumentRules, http.MethodDelete, "", "documentId", c.DocumentID, c.NoSession)

			for _, ch := range c.Checks {
				ch(t, c.DB, d, rec)
			}
		})
	}
}

// stubManagersDB returns a database in which tags are managed by u2 and
// _groupID, and data sources by u2.
func stubManagersDB() *DBMock {
	db := stubDB(accessCore.Rules{})
	db.FetchResourceManagersFunc = func(context.Context, string) ([]accessCore.Managers, error) {
		return []accessCore.Managers{
			{
				Resource: accessCore.ResourceTags,
				Subjects: []accessCore.Subject{
					{Type: accessCore.SubjectUser, ID: "u2"},
					{Type: accessCore.SubjectGroup, ID: _groupID.String()},
				},
			},
			{Resource: accessCore.ResourceVariables, Subjects: []accessCore.Subject{}},
			{
				Resource: accessCore.ResourceDataSources,
				Subjects: []accessCore.Subject{{Type: accessCore.SubjectUser, ID: "u2"}},
			},
		}, nil
	}

	return db
}

func Test_Handler_FetchResourceManagers(t *testing.T) {
	t.Parallel()

	type check func(*testing.T, *DBMock, *httptest.ResponseRecorder)

	checks := func(cc ...check) []check { return cc }

	hasResp := func(code int, body string) check {
		return func(t *testing.T, _ *DBMock, rec *httptest.ResponseRecorder) {
			testutil.AssertResponse(t, rec, code, body)
		}
	}

	wasFetchManagersCalled := func(count int) check {
		return func(t *testing.T, db *DBMock, _ *httptest.ResponseRecorder) {
			ff := db.FetchResourceManagersCalls()
			require.Len(t, ff, count)

			for _, f := range ff {
				assert.Equal(t, "org1", f.OrganizationID)
			}
		}
	}

	wasCanManageCalled := func(resources ...accessCore.Resource) check {
		return func(t *testing.T, db *DBMock, _ *httptest.ResponseRecorder) {
			cc := db.CanManageResourceCalls()
			require.Len(t, cc, len(resources))

			for i, c := range cc {
				assert.Equal(t, "u1", c.UserID)
				assert.Equal(t, "org1", c.OrganizationID)
				assert.Equal(t, resources[i], c.Resource)
			}
		}
	}

	cc := map[string]struct {
		Managed    []accessCore.Resource
		ManagedErr error
		DB         *DBMock
		NoSession  bool
		Checks     []check
	}{
		"No session in context": {
			DB:        &DBMock{},
			NoSession: true,
			Checks: checks(
				hasResp(http.StatusUnauthorized, `{"code":"account.not_authenticated","message":"not authenticated"}`),
				wasFetchManagersCalled(0),
				wasCanManageCalled(),
			),
		},
		"Error returned by DB.FetchResourceManagers": {
			DB: &DBMock{
				FetchResourceManagersFunc: func(context.Context, string) ([]accessCore.Managers, error) {
					return nil, assert.AnError
				},
			},
			Checks: checks(
				hasResp(http.StatusInternalServerError, `{"code":"general","message":"internal server error"}`),
				wasFetchManagersCalled(1),
				wasCanManageCalled(),
			),
		},
		"Error returned by DB.CanManageResource": {
			ManagedErr: assert.AnError,
			DB:         stubManagersDB(),
			Checks: checks(
				hasResp(http.StatusInternalServerError, `{"code":"general","message":"internal server error"}`),
				wasFetchManagersCalled(1),
				wasCanManageCalled(accessCore.ResourceTags),
			),
		},
		"Member managing tags": {
			Managed: []accessCore.Resource{accessCore.ResourceTags},
			DB:      stubManagersDB(),
			Checks: checks(
				hasResp(http.StatusOK, `[
					{"resource":"tags","managers":[{"type":"user","id":"u2"},{"type":"group","id":"`+_groupID.String()+`"}],"canEdit":true},
					{"resource":"variables","managers":[],"canEdit":false},
					{"resource":"data-sources","managers":[{"type":"user","id":"u2"}],"canEdit":false}
				]`),
				wasFetchManagersCalled(1),
				wasCanManageCalled(accessCore.Resources()...),
			),
		},
		"Member managing everything": {
			Managed: accessCore.Resources(),
			DB:      stubManagersDB(),
			Checks: checks(
				hasResp(http.StatusOK, `[
					{"resource":"tags","managers":[{"type":"user","id":"u2"},{"type":"group","id":"`+_groupID.String()+`"}],"canEdit":true},
					{"resource":"variables","managers":[],"canEdit":true},
					{"resource":"data-sources","managers":[{"type":"user","id":"u2"}],"canEdit":true}
				]`),
				wasFetchManagersCalled(1),
				wasCanManageCalled(accessCore.Resources()...),
			),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			c.DB.CanManageResourceFunc = func(_ context.Context, resource accessCore.Resource, _, _ string) (bool, error) {
				return slices.Contains(c.Managed, resource), c.ManagedErr
			}

			hdl := Handler{log: slog.New(slog.DiscardHandler), db: c.DB}
			rec := serve(hdl.FetchResourceManagers, http.MethodGet, "", "", "", c.NoSession)

			for _, ch := range c.Checks {
				ch(t, c.DB, rec)
			}
		})
	}
}

func Test_Handler_UpdateResourceManagers(t *testing.T) {
	t.Parallel()

	type check func(*testing.T, *DBMock, *httptest.ResponseRecorder)

	checks := func(cc ...check) []check { return cc }

	hasResp := func(code int, body string) check {
		return func(t *testing.T, _ *DBMock, rec *httptest.ResponseRecorder) {
			testutil.AssertResponse(t, rec, code, body)
		}
	}

	wasReplaceManagersCalled := func(count int) check {
		return func(t *testing.T, db *DBMock, _ *httptest.ResponseRecorder) {
			rr := db.ReplaceResourceManagersCalls()
			require.Len(t, rr, count)

			for _, r := range rr {
				assert.Equal(t, accessCore.Managers{
					Resource: accessCore.ResourceVariables,
					Subjects: []accessCore.Subject{
						{Type: accessCore.SubjectUser, ID: "u2"},
						{Type: accessCore.SubjectGroup, ID: _groupID.String()},
					},
				}, r.Managers)
				assert.Equal(t, "org1", r.OrganizationID)
			}
		}
	}

	validJSON := `{"managers":[{"type":"user","id":"u2"},{"type":"group","id":"` + _groupID.String() + `"}]}`

	cc := map[string]struct {
		DB        *DBMock
		NoSession bool
		Resource  string
		JSON      string
		Checks    []check
	}{
		"No session in context": {
			DB:        &DBMock{},
			NoSession: true,
			Resource:  "variables",
			JSON:      validJSON,
			Checks: checks(
				hasResp(http.StatusUnauthorized, `{"code":"account.not_authenticated","message":"not authenticated"}`),
				wasReplaceManagersCalled(0),
			),
		},
		"Missing resource": {
			DB:   &DBMock{},
			JSON: validJSON,
			Checks: checks(
				hasResp(http.StatusNotFound, `{"code":"general","message":"not found"}`),
				wasReplaceManagersCalled(0),
			),
		},
		"Invalid JSON": {
			DB:       &DBMock{},
			Resource: "variables",
			JSON:     `{`,
			Checks: checks(
				hasResp(http.StatusBadRequest, `{"code":"request.invalid_json","message":"invalid JSON body"}`),
				wasReplaceManagersCalled(0),
			),
		},
		"Unknown resource": {
			DB:       &DBMock{},
			Resource: "documents",
			JSON:     validJSON,
			Checks: checks(
				hasResp(http.StatusNotFound, `{"code":"resource_access.invalid_resource","message":"the resource must be tags, variables or data-sources"}`),
				wasReplaceManagersCalled(0),
			),
		},
		"Duplicate manager": {
			DB:       &DBMock{},
			Resource: "variables",
			JSON:     `{"managers":[{"type":"user","id":"u2"},{"type":"user","id":"u2"}]}`,
			Checks: checks(
				hasResp(http.StatusBadRequest, `{"code":"resource_access.duplicate_manager","message":"a user or a group can be listed only once"}`),
				wasReplaceManagersCalled(0),
			),
		},
		"Error returned by DB.ReplaceResourceManagers": {
			DB: &DBMock{
				ReplaceResourceManagersFunc: func(context.Context, accessCore.Managers, string) error {
					return accessCore.ErrUnknownManager
				},
			},
			Resource: "variables",
			JSON:     validJSON,
			Checks: checks(
				hasResp(http.StatusBadRequest, `{"code":"resource_access.unknown_manager","message":"managers must be members and groups of the organization"}`),
				wasReplaceManagersCalled(1),
			),
		},
		"Successful replacement": {
			DB:       &DBMock{},
			Resource: " Variables ",
			JSON:     validJSON,
			Checks: checks(
				hasResp(http.StatusNoContent, ""),
				wasReplaceManagersCalled(1),
			),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			hdl := Handler{log: slog.New(slog.DiscardHandler), db: c.DB}
			rec := serve(hdl.UpdateResourceManagers, http.MethodPut, c.JSON, "resource", c.Resource, c.NoSession)

			for _, ch := range c.Checks {
				ch(t, c.DB, rec)
			}
		})
	}
}

func Test_Handler_resetDocumentConnections(t *testing.T) {
	t.Parallel()

	ids := []xid.ID{_documentID, xid.New()}

	cc := map[string]struct {
		FetchErr   error
		ResetErr   error
		ResetCalls int
		Log        string
	}{
		"Error returned by DB.FetchInheritingDocumentIDs": {
			FetchErr: assert.AnError,
			Log:      "cannot fetch the documents whose connections to reset",
		},
		"Error returned by ConnectionResetter.ResetConnections": {
			ResetErr:   assert.AnError,
			ResetCalls: 1,
			Log:        "cannot reset document connections",
		},
		"Successful reset": {
			ResetCalls: 1,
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
			hdl := Handler{
				log:      slog.New(slog.NewTextHandler(&buf, nil)),
				db:       db,
				realtime: realtime,
			}

			// the request is gone, but the reset still runs.
			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			hdl.resetDocumentConnections(ctx, _documentID, "org1")

			fetches := db.FetchInheritingDocumentIDsCalls()
			require.Len(t, fetches, 1)
			assert.NoError(t, fetches[0].Ctx.Err())
			assert.Equal(t, _documentID, fetches[0].ID)
			assert.Equal(t, "org1", fetches[0].OrganizationID)

			resets := realtime.ResetConnectionsCalls()
			require.Len(t, resets, c.ResetCalls)

			for _, r := range resets {
				assert.NoError(t, r.Ctx.Err())
				assert.Equal(t, ids, r.DocumentIDs)
				assert.Empty(t, r.UserIDs)
			}

			if c.Log == "" {
				assert.Empty(t, buf.String())
				return
			}

			assert.Contains(t, buf.String(), c.Log)
		})
	}
}

func Test_Handler_RefreshTrees(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		OrganizationID string
		RespCode       int
		Notifies       int
	}{
		"Missing organization id": {
			RespCode: http.StatusNotFound,
		},
		"Lists and access refreshed": {
			OrganizationID: "org2",
			RespCode:       http.StatusNoContent,
			Notifies:       1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var accessChanges []string

			tree := &TreeNotifierMock{}
			tags := &TagNotifierMock{}
			hdl := Handler{log: slog.New(slog.DiscardHandler), tree: tree, tags: tags}
			hdl.orgAccess.changeCallback = func(orgID string) {
				accessChanges = append(accessChanges, orgID)
			}

			rec := serve(hdl.RefreshTrees, http.MethodPost, "", "organizationId", c.OrganizationID, true)

			assert.Equal(t, c.RespCode, rec.Code)
			assert.Len(t, accessChanges, c.Notifies)

			for _, orgID := range accessChanges {
				assert.Equal(t, c.OrganizationID, orgID)
			}

			tt := tree.NotifyTreeChangeCalls()
			require.Len(t, tt, c.Notifies)

			for _, call := range tt {
				assert.Equal(t, c.OrganizationID, call.OrganizationID)
			}

			assert.Len(t, tags.NotifyTreeChangeCalls(), c.Notifies)
		})
	}
}

func Test_Handler_notifyListChange(t *testing.T) {
	t.Parallel()

	tree := &TreeNotifierMock{}
	tags := &TagNotifierMock{}
	hdl := Handler{tree: tree, tags: tags}

	hdl.notifyListChange("org1")

	tt := tree.NotifyTreeChangeCalls()
	require.Len(t, tt, 1)
	assert.Equal(t, "org1", tt[0].OrganizationID)

	tg := tags.NotifyTreeChangeCalls()
	require.Len(t, tg, 1)
	assert.Equal(t, "org1", tg[0].OrganizationID)
}
