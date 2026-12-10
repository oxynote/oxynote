package manager

import (
	"context"
	"database/sql"
	"log/slog"
	"testing"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/internal/org"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

const (
	// _org is the organization every call is made for.
	_org = "org"

	// _user is the user every call is made for.
	_user = "user"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

func Test_NewManager(t *testing.T) {
	t.Parallel()

	db := &DBMock{}

	m := NewManager(slog.New(slog.DiscardHandler), db)
	require.NotNil(t, m)
	assert.NotNil(t, m.log)
	assert.Equal(t, db, m.db)
}

func Test_Manager_AllowsRole(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Role    org.Role
		RoleErr error
		Err     error
	}{
		"Error returned by DB.FetchOrganizationMemberRole": {
			RoleErr: assert.AnError,
			Err:     assert.AnError,
		},
		"Role too low": {
			Role: org.RoleMember,
			Err:  org.ErrForbidden,
		},
		"Role high enough": {
			Role: org.RoleOwner,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			m := NewManager(slog.New(slog.DiscardHandler), stubMember(c.Role, c.RoleErr))

			err := m.AllowsRole(t.Context(), _user, _org, org.RoleOwner)
			testutil.AssertEqualError(t, c.Err, err)
		})
	}
}

func Test_Manager_FetchCaller(t *testing.T) {
	t.Parallel()

	// error
	m := NewManager(slog.New(slog.DiscardHandler), stubMember(org.RoleMember, assert.AnError))

	_, err := m.FetchCaller(t.Context(), _user, _org)
	testutil.AssertEqualError(t, assert.AnError, err)

	// success
	m = NewManager(slog.New(slog.DiscardHandler), stubMember(org.RoleOwner, nil))

	caller, err := m.FetchCaller(t.Context(), _user, _org)
	require.NoError(t, err)
	assert.Equal(t, access.Caller{UserID: _user, Owner: true}, caller)
}

func Test_Manager_CanManageResource(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Role         org.Role
		RoleErr      error
		Manager      bool
		ManagerErr   error
		ManagerCalls int
		Result       bool
		Err          error
	}{
		"Error returned by DB.FetchOrganizationMemberRole": {
			RoleErr: assert.AnError,
			Err:     assert.AnError,
		},
		"Owner manages every resource": {
			Role:   org.RoleOwner,
			Result: true,
		},
		"Error returned by DB.CanManageResource": {
			Role:         org.RoleMember,
			ManagerErr:   assert.AnError,
			ManagerCalls: 1,
			Err:          assert.AnError,
		},
		"Member who does not manage the resource": {
			Role:         org.RoleMember,
			ManagerCalls: 1,
		},
		"Member who manages the resource": {
			Role:         org.RoleMember,
			Manager:      true,
			ManagerCalls: 1,
			Result:       true,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := stubMember(c.Role, c.RoleErr)
			db.CanManageResourceFunc = func(context.Context, access.Resource, string, string) (bool, error) {
				return c.Manager, c.ManagerErr
			}

			m := NewManager(slog.New(slog.DiscardHandler), db)

			res, err := m.CanManageResource(t.Context(), _user, _org, access.ResourceTags)
			testutil.AssertEqualError(t, c.Err, err)

			calls := db.CanManageResourceCalls()
			require.Len(t, calls, c.ManagerCalls)

			for _, call := range calls {
				assert.Equal(t, access.ResourceTags, call.Resource)
				assert.Equal(t, _user, call.UserID)
				assert.Equal(t, _org, call.OrganizationID)
			}

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_Manager_AllowsResourceManaging(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Manager    bool
		ManagerErr error
		Err        error
	}{
		"Error returned by DB.CanManageResource": {
			ManagerErr: assert.AnError,
			Err:        assert.AnError,
		},
		"Member who does not manage the resource": {
			Err: access.ErrForbiddenResource,
		},
		"Member who manages the resource": {
			Manager: true,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := stubMember(org.RoleMember, nil)
			db.CanManageResourceFunc = func(context.Context, access.Resource, string, string) (bool, error) {
				return c.Manager, c.ManagerErr
			}

			m := NewManager(slog.New(slog.DiscardHandler), db)

			err := m.AllowsResourceManaging(t.Context(), _user, _org, access.ResourceVariables)
			testutil.AssertEqualError(t, c.Err, err)

			calls := db.CanManageResourceCalls()
			require.Len(t, calls, 1)
			assert.Equal(t, access.ResourceVariables, calls[0].Resource)
			assert.Equal(t, _user, calls[0].UserID)
			assert.Equal(t, _org, calls[0].OrganizationID)
		})
	}
}

func Test_Manager_FetchDocumentRole(t *testing.T) {
	t.Parallel()

	docID := xid.New()

	cc := map[string]struct {
		RoleErr  error
		RulesErr error
		Result   access.Role
		Err      error
	}{
		"Error returned by DB.FetchOrganizationMemberRole": {
			RoleErr: assert.AnError,
			Err:     assert.AnError,
		},
		"Error returned by DB.FetchDocumentRules": {
			RulesErr: assert.AnError,
			Err:      assert.AnError,
		},
		"Successful fetch": {
			Result: access.RoleViewer,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := stubMember(org.RoleMember, c.RoleErr)
			db.FetchDocumentRulesFunc = func(context.Context, xid.ID, string) (access.Rules, error) {
				return access.Rules{Everyone: access.RoleViewer}, c.RulesErr
			}

			m := NewManager(slog.New(slog.DiscardHandler), db)

			res, err := m.FetchDocumentRole(t.Context(), _user, _org, docID)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)

			calls := db.FetchDocumentRulesCalls()
			require.Len(t, calls, 1)
			assert.Equal(t, docID, calls[0].DocumentID)
			assert.Equal(t, _org, calls[0].OrganizationID)
		})
	}
}

func Test_Manager_AllowsDocumentRole(t *testing.T) {
	t.Parallel()

	docID := xid.New()

	cc := map[string]struct {
		Everyone access.Role
		RulesErr error
		Err      error
	}{
		"Error returned by DB.FetchDocumentRules": {
			RulesErr: assert.AnError,
			Err:      assert.AnError,
		},
		"Hidden document": {
			Everyone: access.RoleHidden,
			Err:      errutil.ErrNotFound,
		},
		"Role too low": {
			Everyone: access.RoleViewer,
			Err:      access.ErrInsufficientRole,
		},
		"Role high enough": {
			Everyone: access.RoleEditor,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := stubMember(org.RoleMember, nil)
			db.FetchDocumentRulesFunc = func(context.Context, xid.ID, string) (access.Rules, error) {
				return access.Rules{Everyone: c.Everyone}, c.RulesErr
			}

			m := NewManager(slog.New(slog.DiscardHandler), db)

			err := m.AllowsDocumentRole(t.Context(), _user, _org, docID, access.RoleEditor)
			testutil.AssertEqualError(t, c.Err, err)

			calls := db.FetchDocumentRulesCalls()
			require.Len(t, calls, 1)
			assert.Equal(t, docID, calls[0].DocumentID)
			assert.Equal(t, _org, calls[0].OrganizationID)
		})
	}
}

func Test_Manager_AllowsDocumentMoving(t *testing.T) {
	t.Parallel()

	docID, oldParentID, newParentID := xid.New(), xid.New(), xid.New()
	from := null.ValueFrom(oldParentID)

	cc := map[string]struct {
		RoleErr    error
		To         null.Value[xid.ID]
		DocRole    access.Role
		DocErr     error
		ParentRole access.Role
		ParentErr  error
		RulesIDs   []xid.ID
		Err        error
	}{
		"Error returned by DB.FetchOrganizationMemberRole": {
			RoleErr: assert.AnError,
			To:      from,
			Err:     assert.AnError,
		},
		"Error returned by DB.FetchDocumentRules for the document": {
			To:       from,
			DocErr:   assert.AnError,
			RulesIDs: []xid.ID{docID},
			Err:      assert.AnError,
		},
		"Viewer reorders under the same parent": {
			To:       from,
			DocRole:  access.RoleViewer,
			RulesIDs: []xid.ID{docID},
			Err:      access.ErrInsufficientRole,
		},
		"Editor reorders under the same parent": {
			To:       from,
			DocRole:  access.RoleEditor,
			RulesIDs: []xid.ID{docID},
		},
		"Editor moves under a new parent": {
			To:         null.ValueFrom(newParentID),
			DocRole:    access.RoleEditor,
			ParentRole: access.RoleAdmin,
			RulesIDs:   []xid.ID{docID},
			Err:        access.ErrInsufficientRole,
		},
		"Admin moves to the top level": {
			DocRole:  access.RoleAdmin,
			RulesIDs: []xid.ID{docID},
		},
		"Error returned by DB.FetchDocumentRules for the new parent": {
			To:        null.ValueFrom(newParentID),
			DocRole:   access.RoleAdmin,
			ParentErr: assert.AnError,
			RulesIDs:  []xid.ID{docID, newParentID},
			Err:       assert.AnError,
		},
		"Admin moves under a parent they view": {
			To:         null.ValueFrom(newParentID),
			DocRole:    access.RoleAdmin,
			ParentRole: access.RoleViewer,
			RulesIDs:   []xid.ID{docID, newParentID},
			Err:        access.ErrInsufficientRole,
		},
		"Admin moves under a parent they edit": {
			To:         null.ValueFrom(newParentID),
			DocRole:    access.RoleAdmin,
			ParentRole: access.RoleEditor,
			RulesIDs:   []xid.ID{docID, newParentID},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := stubMember(org.RoleMember, c.RoleErr)
			db.FetchDocumentRulesFunc = func(_ context.Context, id xid.ID, _ string) (access.Rules, error) {
				switch id {
				case docID:
					return access.Rules{Everyone: c.DocRole}, c.DocErr
				case newParentID:
					return access.Rules{Everyone: c.ParentRole}, c.ParentErr
				default:
					t.Errorf("unexpected rules read for %s", id)

					return access.Rules{}, assert.AnError
				}
			}

			m := NewManager(slog.New(slog.DiscardHandler), db)

			err := m.AllowsDocumentMoving(t.Context(), _user, _org, docID, from, c.To)
			testutil.AssertEqualError(t, c.Err, err)

			calls := db.FetchDocumentRulesCalls()
			require.Len(t, calls, len(c.RulesIDs))

			for i, call := range calls {
				assert.Equal(t, c.RulesIDs[i], call.DocumentID)
				assert.Equal(t, _org, call.OrganizationID)
			}
		})
	}
}

func Test_Manager_AllowsDocumentDeleting(t *testing.T) {
	t.Parallel()

	docID := xid.New()

	cc := map[string]struct {
		RoleErr    error
		Subtree    access.Subtree
		SubtreeErr error
		Err        error
	}{
		"Error returned by DB.FetchOrganizationMemberRole": {
			RoleErr: assert.AnError,
			Err:     assert.AnError,
		},
		"Error returned by DB.FetchSubtreeAccess": {
			SubtreeErr: assert.AnError,
			Err:        assert.AnError,
		},
		"Member who neither created nor administers the subtree": {
			Subtree: access.Subtree{
				CreatorIDs: []null.String{null.StringFrom("other")},
				Rules:      []access.Rules{{Everyone: access.RoleEditor}},
			},
			Err: access.ErrRestrictedSubtree,
		},
		"Member who created the whole subtree": {
			Subtree: access.Subtree{
				CreatorIDs: []null.String{null.StringFrom(_user)},
				Rules:      []access.Rules{{Everyone: access.RoleEditor}},
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := stubMember(org.RoleMember, c.RoleErr)
			db.FetchSubtreeAccessFunc = func(context.Context, xid.ID, string) (access.Subtree, error) {
				return c.Subtree, c.SubtreeErr
			}

			m := NewManager(slog.New(slog.DiscardHandler), db)

			err := m.AllowsDocumentDeleting(t.Context(), _user, _org, docID)
			testutil.AssertEqualError(t, c.Err, err)

			if c.RoleErr != nil {
				return
			}

			calls := db.FetchSubtreeAccessCalls()
			require.Len(t, calls, 1)
			assert.Equal(t, docID, calls[0].DocumentID)
			assert.Equal(t, _org, calls[0].OrganizationID)
		})
	}
}

func Test_Manager_FetchDocumentRoles(t *testing.T) {
	t.Parallel()

	shown := xid.New()
	db := stubMember(org.RoleMember, nil)
	db.FetchAccessIndexFunc = func(context.Context, string) (access.Index, error) {
		return access.Index{
			Parents: map[xid.ID]null.Value[xid.ID]{shown: {}},
			Rules: map[xid.ID]access.Rules{
				shown: {SourceDocumentID: shown, Everyone: access.RoleEditor},
			},
		}, nil
	}

	m := NewManager(slog.New(slog.DiscardHandler), db)

	res, err := m.FetchDocumentRoles(t.Context(), _user, _org)
	require.NoError(t, err)
	assert.Equal(t, map[xid.ID]access.Role{shown: access.RoleEditor}, res)
	assert.Len(t, db.FetchAccessIndexCalls(), 1)
}

func Test_Manager_FetchDocumentRolesTx(t *testing.T) {
	t.Parallel()

	shown, hidden := xid.New(), xid.New()
	ix := access.Index{
		Parents: map[xid.ID]null.Value[xid.ID]{
			shown:  {},
			hidden: {},
		},
		Rules: map[xid.ID]access.Rules{
			shown:  {Everyone: access.RoleViewer},
			hidden: {Everyone: access.RoleHidden},
		},
	}

	cc := map[string]struct {
		RoleErr  error
		IndexErr error
		Result   map[xid.ID]access.Role
		Err      error
	}{
		"Error returned by Tx.FetchOrganizationMemberRole": {
			RoleErr: assert.AnError,
			Err:     assert.AnError,
		},
		"Error returned by Tx.FetchAccessIndex": {
			IndexErr: assert.AnError,
			Err:      assert.AnError,
		},
		"Successful fetch": {
			Result: map[xid.ID]access.Role{shown: access.RoleViewer},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			tx := stubMember(org.RoleMember, c.RoleErr)
			tx.FetchAccessIndexFunc = func(context.Context, string) (access.Index, error) {
				return ix, c.IndexErr
			}

			db := &DBMock{}
			m := NewManager(slog.New(slog.DiscardHandler), db)

			res, err := m.FetchDocumentRolesTx(t.Context(), tx, _user, _org)
			testutil.AssertEqualError(t, c.Err, err)
			assert.Empty(t, db.FetchOrganizationMemberRoleCalls())
			assert.Empty(t, db.FetchAccessIndexCalls())

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)

			calls := tx.FetchAccessIndexCalls()
			require.Len(t, calls, 1)
			assert.Equal(t, _org, calls[0].OrganizationID)
		})
	}
}

func Test_Manager_FetchViewableDocuments(t *testing.T) {
	t.Parallel()

	shown, hidden := xid.New(), xid.New()
	ix := access.Index{
		Parents: map[xid.ID]null.Value[xid.ID]{
			shown:  {},
			hidden: {},
		},
		Rules: map[xid.ID]access.Rules{
			shown:  {Everyone: access.RoleViewer},
			hidden: {Everyone: access.RoleHidden},
		},
	}

	cc := map[string]struct {
		RoleErr  error
		IndexErr error
		Visible  []xid.ID
		Hidden   []xid.ID
		Err      error
	}{
		"Error returned by DB.FetchOrganizationMemberRole": {
			RoleErr: assert.AnError,
			Err:     assert.AnError,
		},
		"Error returned by DB.FetchAccessIndex": {
			IndexErr: assert.AnError,
			Err:      assert.AnError,
		},
		"Successful fetch": {
			Visible: []xid.ID{shown},
			Hidden:  []xid.ID{hidden},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := stubMember(org.RoleMember, c.RoleErr)
			db.FetchAccessIndexFunc = func(context.Context, string) (access.Index, error) {
				return ix, c.IndexErr
			}

			m := NewManager(slog.New(slog.DiscardHandler), db)

			visible, hidden, err := m.FetchViewableDocuments(t.Context(), _user, _org)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Visible, visible)
			assert.Equal(t, c.Hidden, hidden)

			calls := db.FetchAccessIndexCalls()
			require.Len(t, calls, 1)
			assert.Equal(t, _org, calls[0].OrganizationID)
		})
	}
}

func Test_Manager_NewViewerCheck(t *testing.T) {
	t.Parallel()

	docID := xid.New()
	rules := access.Rules{
		Everyone: access.RoleHidden,
		Grants: []access.Grant{{
			Subject: access.Subject{Type: access.SubjectUser, ID: "viewer"},
			Role:    access.RoleViewer,
		}},
	}

	cc := map[string]struct {
		RulesErr error
		UserID   string
		RoleErr  error
		Result   bool
		Err      error
	}{
		"Error returned by DB.FetchDocumentRules": {
			RulesErr: assert.AnError,
			Err:      assert.AnError,
		},
		"Error returned by DB.FetchOrganizationMemberRole": {
			UserID:  "viewer",
			RoleErr: assert.AnError,
			Err:     assert.AnError,
		},
		"User who is not a member": {
			UserID:  "viewer",
			RoleErr: sql.ErrNoRows,
		},
		"Member the document is hidden from": {
			UserID: "other",
		},
		"Member who can view the document": {
			UserID: "viewer",
			Result: true,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := stubMember(org.RoleMember, c.RoleErr)
			db.FetchDocumentRulesFunc = func(context.Context, xid.ID, string) (access.Rules, error) {
				return rules, c.RulesErr
			}

			m := NewManager(slog.New(slog.DiscardHandler), db)

			canView, err := m.NewViewerCheck(t.Context(), _org, docID)
			if c.RulesErr != nil {
				testutil.AssertEqualError(t, c.Err, err)
				return
			}

			require.NoError(t, err)

			res, err := canView(c.UserID)
			testutil.AssertEqualError(t, c.Err, err)

			again, err := canView(c.UserID)
			testutil.AssertEqualError(t, c.Err, err)
			assert.Equal(t, res, again)

			calls := db.FetchDocumentRulesCalls()
			require.Len(t, calls, 1)
			assert.Equal(t, docID, calls[0].DocumentID)
			assert.Equal(t, _org, calls[0].OrganizationID)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_Manager_FilterViewers(t *testing.T) {
	t.Parallel()

	docID := xid.New()
	rules := access.Rules{
		Everyone: access.RoleHidden,
		Grants: []access.Grant{{
			Subject: access.Subject{Type: access.SubjectUser, ID: "viewer"},
			Role:    access.RoleViewer,
		}},
	}

	cc := map[string]struct {
		RulesErr error
		RoleErr  error
		Result   []string
		Err      error
	}{
		"Error returned by DB.FetchDocumentRules": {
			RulesErr: assert.AnError,
			Err:      assert.AnError,
		},
		"Error returned by DB.FetchOrganizationMemberRole": {
			RoleErr: assert.AnError,
			Err:     assert.AnError,
		},
		"Only members who can view the document": {
			Result: []string{"viewer"},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := &DBMock{
				FetchOrganizationMemberRoleFunc: func(_ context.Context, _, userID string) (org.Role, error) {
					if userID == "former" {
						return "", sql.ErrNoRows
					}

					return org.RoleMember, c.RoleErr
				},
				FetchDocumentRulesFunc: func(context.Context, xid.ID, string) (access.Rules, error) {
					return rules, c.RulesErr
				},
			}

			m := NewManager(slog.New(slog.DiscardHandler), db)

			res, err := m.FilterViewers(t.Context(), _org, docID, []string{"former", "viewer", "other"})
			testutil.AssertEqualError(t, c.Err, err)

			calls := db.FetchDocumentRulesCalls()
			require.Len(t, calls, 1)
			assert.Equal(t, docID, calls[0].DocumentID)
			assert.Equal(t, _org, calls[0].OrganizationID)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_Manager_callerDocumentRole(t *testing.T) {
	t.Parallel()

	docID := xid.New()
	caller := access.Caller{UserID: "viewer"}

	// error
	db := &DBMock{
		FetchDocumentRulesFunc: func(context.Context, xid.ID, string) (access.Rules, error) {
			return access.Rules{}, assert.AnError
		},
	}
	m := NewManager(slog.New(slog.DiscardHandler), db)

	_, err := m.callerDocumentRole(t.Context(), caller, _org, docID)
	testutil.AssertEqualError(t, assert.AnError, err)

	// success
	db = &DBMock{
		FetchDocumentRulesFunc: func(context.Context, xid.ID, string) (access.Rules, error) {
			return access.Rules{
				Everyone: access.RoleViewer,
				Grants: []access.Grant{{
					Subject: access.Subject{Type: access.SubjectUser, ID: "viewer"},
					Role:    access.RoleEditor,
				}},
			}, nil
		},
	}
	m = NewManager(slog.New(slog.DiscardHandler), db)

	role, err := m.callerDocumentRole(t.Context(), caller, _org, docID)
	require.NoError(t, err)
	assert.Equal(t, access.RoleEditor, role)

	calls := db.FetchDocumentRulesCalls()
	require.Len(t, calls, 1)
	assert.Equal(t, docID, calls[0].DocumentID)
	assert.Equal(t, _org, calls[0].OrganizationID)
}

func Test_fetchRole(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Role    org.Role
		RoleErr error
		Result  org.Role
		Err     error
	}{
		"Error returned by DB.FetchOrganizationMemberRole": {
			RoleErr: assert.AnError,
			Err:     assert.AnError,
		},
		"User is no longer a member": {
			RoleErr: sql.ErrNoRows,
			Err:     org.ErrForbidden,
		},
		"Successful fetch": {
			Role:   org.RoleMember,
			Result: org.RoleMember,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := stubMember(c.Role, c.RoleErr)

			res, err := fetchRole(t.Context(), db, _user, _org)
			testutil.AssertEqualError(t, c.Err, err)

			calls := db.FetchOrganizationMemberRoleCalls()
			require.Len(t, calls, 1)
			assert.Equal(t, _org, calls[0].OrganizationID)
			assert.Equal(t, _user, calls[0].UserID)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_fetchCaller(t *testing.T) {
	t.Parallel()

	groupIDs := []xid.ID{xid.New()}

	cc := map[string]struct {
		RoleErr  error
		GroupErr error
		Result   access.Caller
		Err      error
	}{
		"Error returned by DB.FetchOrganizationMemberRole": {
			RoleErr: assert.AnError,
			Err:     assert.AnError,
		},
		"Error returned by DB.FetchUserAccessGroupIDs": {
			GroupErr: assert.AnError,
			Err:      assert.AnError,
		},
		"Successful fetch": {
			Result: access.Caller{UserID: _user, GroupIDs: groupIDs, Owner: true},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := stubMember(org.RoleOwner, c.RoleErr)
			db.FetchUserAccessGroupIDsFunc = func(context.Context, string, string) ([]xid.ID, error) {
				return groupIDs, c.GroupErr
			}

			res, err := fetchCaller(t.Context(), db, _user, _org)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)

			calls := db.FetchUserAccessGroupIDsCalls()
			require.Len(t, calls, 1)
			assert.Equal(t, _user, calls[0].UserID)
			assert.Equal(t, _org, calls[0].OrganizationID)
		})
	}
}

// stubMember returns a database that knows the user as a member with the
// given role, or fails the role read with roleErr.
func stubMember(role org.Role, roleErr error) *DBMock {
	return &DBMock{
		FetchOrganizationMemberRoleFunc: func(context.Context, string, string) (org.Role, error) {
			return role, roleErr
		},
	}
}
