package access

import (
	"context"
	"database/sql"
	"testing"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/org"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// _org is the organization every call is made for.
	_org = "org"

	// _user is the user every call is made for.
	_user = "user"
)

func Test_AllowsRole(t *testing.T) {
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

			db := stubMember(c.Role, c.RoleErr)

			err := AllowsRole(t.Context(), db, _user, _org, org.RoleOwner)
			testutil.AssertEqualError(t, c.Err, err)
		})
	}
}

func Test_CanManageResource(t *testing.T) {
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
			db.CanManageResourceFunc = func(context.Context, Resource, string, string) (bool, error) {
				return c.Manager, c.ManagerErr
			}

			res, err := CanManageResource(t.Context(), db, _user, _org, ResourceTags)
			testutil.AssertEqualError(t, c.Err, err)

			calls := db.CanManageResourceCalls()
			require.Len(t, calls, c.ManagerCalls)

			for _, call := range calls {
				assert.Equal(t, ResourceTags, call.Resource)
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

func Test_AllowsResourceManaging(t *testing.T) {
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
			Err: ErrForbiddenResource,
		},
		"Member who manages the resource": {
			Manager: true,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := stubMember(org.RoleMember, nil)
			db.CanManageResourceFunc = func(context.Context, Resource, string, string) (bool, error) {
				return c.Manager, c.ManagerErr
			}

			err := AllowsResourceManaging(t.Context(), db, _user, _org, ResourceVariables)
			testutil.AssertEqualError(t, c.Err, err)

			calls := db.CanManageResourceCalls()
			require.Len(t, calls, 1)
			assert.Equal(t, ResourceVariables, calls[0].Resource)
			assert.Equal(t, _user, calls[0].UserID)
			assert.Equal(t, _org, calls[0].OrganizationID)
		})
	}
}

func Test_FetchDocumentRole(t *testing.T) {
	t.Parallel()

	docID := xid.New()

	cc := map[string]struct {
		RoleErr  error
		RulesErr error
		Result   Role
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
			Result: RoleViewer,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := stubMember(org.RoleMember, c.RoleErr)
			db.FetchDocumentRulesFunc = func(context.Context, xid.ID, string) (Rules, error) {
				return Rules{Everyone: RoleViewer}, c.RulesErr
			}

			res, err := FetchDocumentRole(t.Context(), db, _user, _org, docID)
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

func Test_AllowsDocumentRole(t *testing.T) {
	t.Parallel()

	docID := xid.New()

	cc := map[string]struct {
		Everyone Role
		RulesErr error
		Err      error
	}{
		"Error returned by DB.FetchDocumentRules": {
			RulesErr: assert.AnError,
			Err:      assert.AnError,
		},
		"Hidden document": {
			Everyone: RoleHidden,
			Err:      errutil.ErrNotFound,
		},
		"Role too low": {
			Everyone: RoleViewer,
			Err:      ErrInsufficientRole,
		},
		"Role high enough": {
			Everyone: RoleEditor,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := stubMember(org.RoleMember, nil)
			db.FetchDocumentRulesFunc = func(context.Context, xid.ID, string) (Rules, error) {
				return Rules{Everyone: c.Everyone}, c.RulesErr
			}

			err := AllowsDocumentRole(t.Context(), db, _user, _org, docID, RoleEditor)
			testutil.AssertEqualError(t, c.Err, err)

			calls := db.FetchDocumentRulesCalls()
			require.Len(t, calls, 1)
			assert.Equal(t, docID, calls[0].DocumentID)
			assert.Equal(t, _org, calls[0].OrganizationID)
		})
	}
}

func Test_AllowsDocumentCreating(t *testing.T) {
	t.Parallel()

	parentID := xid.New()

	cc := map[string]struct {
		LockErr  error
		RoleErr  error
		ParentID null.Value[xid.ID]
		Role     Role
		RulesErr error
		Rules    int
		Err      error
	}{
		"Error returned by Tx.LockOrganization": {
			LockErr:  assert.AnError,
			ParentID: null.ValueFrom(parentID),
			Err:      assert.AnError,
		},
		"Error returned by Tx.FetchOrganizationMemberRole": {
			RoleErr:  assert.AnError,
			ParentID: null.ValueFrom(parentID),
			Err:      assert.AnError,
		},
		"Error returned by Tx.FetchDocumentRules": {
			ParentID: null.ValueFrom(parentID),
			RulesErr: assert.AnError,
			Rules:    1,
			Err:      assert.AnError,
		},
		"Viewer of the parent": {
			ParentID: null.ValueFrom(parentID),
			Role:     RoleViewer,
			Rules:    1,
			Err:      ErrInsufficientRole,
		},
		"Editor of the parent": {
			ParentID: null.ValueFrom(parentID),
			Role:     RoleEditor,
			Rules:    1,
		},
		"Top level": {},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			tx, calls := stubLockedTx(c.LockErr, c.RoleErr)
			tx.FetchDocumentRulesFunc = func(context.Context, xid.ID, string) (Rules, error) {
				return Rules{Everyone: c.Role}, c.RulesErr
			}

			err := AllowsDocumentCreating(t.Context(), tx, _user, _org, c.ParentID)
			testutil.AssertEqualError(t, c.Err, err)

			// nothing is read before the lock is held.
			require.Len(t, tx.LockOrganizationCalls(), 1)
			assert.Equal(t, _org, tx.LockOrganizationCalls()[0].OrganizationID)
			assert.Equal(t, "lock", (*calls)[0])

			require.Len(t, tx.FetchDocumentRulesCalls(), c.Rules)

			for _, call := range tx.FetchDocumentRulesCalls() {
				assert.Equal(t, parentID, call.DocumentID)
				assert.Equal(t, _org, call.OrganizationID)
			}
		})
	}
}

func Test_AllowsDocumentMoving(t *testing.T) {
	t.Parallel()

	docID, oldParentID, newParentID := xid.New(), xid.New(), xid.New()
	from := null.ValueFrom(oldParentID)

	cc := map[string]struct {
		LockErr    error
		RoleErr    error
		To         null.Value[xid.ID]
		DocRole    Role
		DocErr     error
		ParentRole Role
		ParentErr  error
		RulesIDs   []xid.ID
		Err        error
	}{
		"Error returned by Tx.LockOrganization": {
			LockErr: assert.AnError,
			Err:     assert.AnError,
		},
		"Error returned by Tx.FetchOrganizationMemberRole": {
			RoleErr: assert.AnError,
			To:      from,
			Err:     assert.AnError,
		},
		"Error returned by Tx.FetchDocumentRules for the document": {
			To:       from,
			DocErr:   assert.AnError,
			RulesIDs: []xid.ID{docID},
			Err:      assert.AnError,
		},
		"Viewer reorders under the same parent": {
			To:       from,
			DocRole:  RoleViewer,
			RulesIDs: []xid.ID{docID},
			Err:      ErrInsufficientRole,
		},
		"Editor reorders under the same parent": {
			To:       from,
			DocRole:  RoleEditor,
			RulesIDs: []xid.ID{docID},
		},
		"Editor moves under a new parent": {
			To:         null.ValueFrom(newParentID),
			DocRole:    RoleEditor,
			ParentRole: RoleAdmin,
			RulesIDs:   []xid.ID{docID},
			Err:        ErrInsufficientRole,
		},
		"Admin moves to the top level": {
			DocRole:  RoleAdmin,
			RulesIDs: []xid.ID{docID},
		},
		"Error returned by Tx.FetchDocumentRules for the new parent": {
			To:        null.ValueFrom(newParentID),
			DocRole:   RoleAdmin,
			ParentErr: assert.AnError,
			RulesIDs:  []xid.ID{docID, newParentID},
			Err:       assert.AnError,
		},
		"Admin moves under a parent they view": {
			To:         null.ValueFrom(newParentID),
			DocRole:    RoleAdmin,
			ParentRole: RoleViewer,
			RulesIDs:   []xid.ID{docID, newParentID},
			Err:        ErrInsufficientRole,
		},
		"Admin moves under a parent they edit": {
			To:         null.ValueFrom(newParentID),
			DocRole:    RoleAdmin,
			ParentRole: RoleEditor,
			RulesIDs:   []xid.ID{docID, newParentID},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			tx, calls := stubLockedTx(c.LockErr, c.RoleErr)
			tx.FetchDocumentRulesFunc = func(_ context.Context, id xid.ID, _ string) (Rules, error) {
				switch id {
				case docID:
					return Rules{Everyone: c.DocRole}, c.DocErr
				case newParentID:
					return Rules{Everyone: c.ParentRole}, c.ParentErr
				default:
					t.Errorf("unexpected rules read for %s", id)

					return Rules{}, assert.AnError
				}
			}

			err := AllowsDocumentMoving(t.Context(), tx, _user, _org, docID, from, c.To)
			testutil.AssertEqualError(t, c.Err, err)

			// nothing is read before the lock is held.
			require.Len(t, tx.LockOrganizationCalls(), 1)
			assert.Equal(t, _org, tx.LockOrganizationCalls()[0].OrganizationID)
			assert.Equal(t, "lock", (*calls)[0])

			if c.LockErr != nil {
				assert.Len(t, *calls, 1)
			}

			reads := tx.FetchDocumentRulesCalls()
			require.Len(t, reads, len(c.RulesIDs))

			for i, call := range reads {
				assert.Equal(t, c.RulesIDs[i], call.DocumentID)
				assert.Equal(t, _org, call.OrganizationID)
			}
		})
	}
}

func Test_AllowsDocumentDeleting(t *testing.T) {
	t.Parallel()

	docID := xid.New()

	cc := map[string]struct {
		LockErr    error
		RoleErr    error
		Subtree    Subtree
		SubtreeErr error
		Err        error
	}{
		"Error returned by Tx.LockOrganization": {
			LockErr: assert.AnError,
			Err:     assert.AnError,
		},
		"Error returned by Tx.FetchOrganizationMemberRole": {
			RoleErr: assert.AnError,
			Err:     assert.AnError,
		},
		"Error returned by Tx.FetchSubtreeAccess": {
			SubtreeErr: assert.AnError,
			Err:        assert.AnError,
		},
		"Member who neither created nor administers the subtree": {
			Subtree: Subtree{
				CreatorIDs: []null.String{null.StringFrom("other")},
				Rules:      []Rules{{Everyone: RoleEditor}},
			},
			Err: ErrRestrictedSubtree,
		},
		"Member who created the whole subtree": {
			Subtree: Subtree{
				CreatorIDs: []null.String{null.StringFrom(_user)},
				Rules:      []Rules{{Everyone: RoleEditor}},
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			tx, calls := stubLockedTx(c.LockErr, c.RoleErr)
			tx.FetchSubtreeAccessFunc = func(context.Context, xid.ID, string) (Subtree, error) {
				return c.Subtree, c.SubtreeErr
			}

			err := AllowsDocumentDeleting(t.Context(), tx, _user, _org, docID)
			testutil.AssertEqualError(t, c.Err, err)

			// nothing is read before the lock is held.
			require.Len(t, tx.LockOrganizationCalls(), 1)
			assert.Equal(t, _org, tx.LockOrganizationCalls()[0].OrganizationID)
			assert.Equal(t, "lock", (*calls)[0])

			if c.LockErr != nil {
				assert.Len(t, *calls, 1)
			}

			if c.LockErr != nil || c.RoleErr != nil {
				return
			}

			reads := tx.FetchSubtreeAccessCalls()
			require.Len(t, reads, 1)
			assert.Equal(t, docID, reads[0].DocumentID)
			assert.Equal(t, _org, reads[0].OrganizationID)
		})
	}
}

func Test_FetchDocumentRoles(t *testing.T) {
	t.Parallel()

	shown, hidden := xid.New(), xid.New()
	ix := Index{
		Parents: map[xid.ID]null.Value[xid.ID]{
			shown:  {},
			hidden: {},
		},
		Rules: map[xid.ID]Rules{
			shown:  {Everyone: RoleViewer},
			hidden: {Everyone: RoleHidden},
		},
	}

	cc := map[string]struct {
		RoleErr  error
		IndexErr error
		Result   map[xid.ID]Role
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
			Result: map[xid.ID]Role{shown: RoleViewer},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := stubMember(org.RoleMember, c.RoleErr)
			db.FetchAccessIndexFunc = func(context.Context, string) (Index, error) {
				return ix, c.IndexErr
			}

			res, err := FetchDocumentRoles(t.Context(), db, _user, _org)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)

			calls := db.FetchAccessIndexCalls()
			require.Len(t, calls, 1)
			assert.Equal(t, _org, calls[0].OrganizationID)
		})
	}
}

func Test_FetchViewableDocuments(t *testing.T) {
	t.Parallel()

	shown, hidden := xid.New(), xid.New()
	ix := Index{
		Parents: map[xid.ID]null.Value[xid.ID]{
			shown:  {},
			hidden: {},
		},
		Rules: map[xid.ID]Rules{
			shown:  {Everyone: RoleViewer},
			hidden: {Everyone: RoleHidden},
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
			db.FetchAccessIndexFunc = func(context.Context, string) (Index, error) {
				return ix, c.IndexErr
			}

			visible, hidden, err := FetchViewableDocuments(t.Context(), db, _user, _org)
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

func Test_NewViewerCheck(t *testing.T) {
	t.Parallel()

	docID := xid.New()
	rules := Rules{
		Everyone: RoleHidden,
		Grants: []Grant{{
			Subject: Subject{Type: SubjectUser, ID: "viewer"},
			Role:    RoleViewer,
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
			db.FetchDocumentRulesFunc = func(context.Context, xid.ID, string) (Rules, error) {
				return rules, c.RulesErr
			}

			canView, err := NewViewerCheck(t.Context(), db, _org, docID)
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

func Test_FilterViewers(t *testing.T) {
	t.Parallel()

	docID := xid.New()
	rules := Rules{
		Everyone: RoleHidden,
		Grants: []Grant{{
			Subject: Subject{Type: SubjectUser, ID: "viewer"},
			Role:    RoleViewer,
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
				FetchDocumentRulesFunc: func(context.Context, xid.ID, string) (Rules, error) {
					return rules, c.RulesErr
				},
			}

			res, err := FilterViewers(t.Context(), db, _org, docID, []string{"former", "viewer", "other"})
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

func Test_AllowsRulesChanging(t *testing.T) {
	t.Parallel()

	docID := xid.New()

	cc := map[string]struct {
		LockErr error
		RoleErr error
		Role    Role
		Err     error
	}{
		"Error returned by Tx.LockOrganization": {
			LockErr: assert.AnError,
			Err:     assert.AnError,
		},
		"Error returned by Tx.FetchOrganizationMemberRole": {
			RoleErr: assert.AnError,
			Err:     assert.AnError,
		},
		"Hidden document": {
			Role: RoleHidden,
			Err:  errutil.ErrNotFound,
		},
		"Editor": {
			Role: RoleEditor,
			Err:  ErrInsufficientRole,
		},
		"Admin": {
			Role: RoleAdmin,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			tx, calls := stubLockedTx(c.LockErr, c.RoleErr)
			tx.FetchDocumentRulesFunc = func(context.Context, xid.ID, string) (Rules, error) {
				return Rules{Everyone: c.Role}, nil
			}

			err := AllowsRulesChanging(t.Context(), tx, _user, _org, docID)
			testutil.AssertEqualError(t, c.Err, err)

			// nothing is read before the lock is held.
			require.Len(t, tx.LockOrganizationCalls(), 1)
			assert.Equal(t, _org, tx.LockOrganizationCalls()[0].OrganizationID)
			assert.Equal(t, "lock", (*calls)[0])

			if c.LockErr != nil {
				assert.Len(t, *calls, 1)
			}

			if c.LockErr != nil || c.RoleErr != nil {
				return
			}

			reads := tx.FetchDocumentRulesCalls()
			require.Len(t, reads, 1)
			assert.Equal(t, docID, reads[0].DocumentID)
			assert.Equal(t, _org, reads[0].OrganizationID)
		})
	}
}

func Test_FetchCaller(t *testing.T) {
	t.Parallel()

	groupIDs := []xid.ID{xid.New()}

	cc := map[string]struct {
		RoleErr  error
		GroupErr error
		Result   Caller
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
			Result: Caller{UserID: _user, GroupIDs: groupIDs, Owner: true},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := stubMember(org.RoleOwner, c.RoleErr)
			db.FetchUserAccessGroupIDsFunc = func(context.Context, string, string) ([]xid.ID, error) {
				return groupIDs, c.GroupErr
			}

			res, err := FetchCaller(t.Context(), db, _user, _org)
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

// stubLockedTx stubs a transaction of an org member, and records the order
// of the lock and the first read.
func stubLockedTx(lockErr, roleErr error) (*TxMock, *[]string) {
	calls := &[]string{}

	return &TxMock{
		LockOrganizationFunc: func(context.Context, string) error {
			*calls = append(*calls, "lock")

			return lockErr
		},
		FetchOrganizationMemberRoleFunc: func(context.Context, string, string) (org.Role, error) {
			*calls = append(*calls, "member")

			return org.RoleMember, roleErr
		},
	}, calls
}
