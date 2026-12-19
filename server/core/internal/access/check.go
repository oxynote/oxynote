package access

import (
	"context"
	"errors"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/org"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/sqlutil"
	"github.com/rs/xid"
)

// AllowsRole checks that a user holds at least the given org role.
func AllowsRole(ctx context.Context, db DB, userID, organizationID string, least org.Role) error {
	role, err := fetchRole(ctx, db, userID, organizationID)
	if err != nil {
		return err
	}

	return role.Allows(least)
}

// CanManageResource reports whether a member is an owner or manages the
// resource.
func CanManageResource(ctx context.Context, db DB, userID, organizationID string, resource Resource) (bool, error) {
	role, err := fetchRole(ctx, db, userID, organizationID)
	if err != nil {
		return false, err
	}

	if role == org.RoleOwner {
		return true, nil
	}

	return db.CanManageResource(ctx, resource, userID, organizationID)
}

// AllowsResourceManaging is the error form of CanManageResource.
func AllowsResourceManaging(ctx context.Context, db DB, userID, organizationID string, resource Resource) error {
	ok, err := CanManageResource(ctx, db, userID, organizationID, resource)
	if err != nil {
		return err
	}

	if !ok {
		return ErrForbiddenResource
	}

	return nil
}

// AllowsDocumentRole checks that a member holds at least the given role on a
// document. A hidden one is not found, like a missing one.
func AllowsDocumentRole(ctx context.Context, db DB, userID, organizationID string, documentID xid.ID, least Role) error {
	role, err := FetchDocumentRole(ctx, db, userID, organizationID, documentID)
	if err != nil {
		return err
	}

	return role.Allows(least)
}

// AllowsDocumentCreating checks that a member may add a document under the
// parent. A null parent is the top level, where every member may. It locks
// the organization, so the tree and the access rules cannot change until
// the transaction ends.
func AllowsDocumentCreating(ctx context.Context, tx Tx, userID, organizationID string, parentID null.Value[xid.ID]) error {
	if err := tx.LockOrganization(ctx, organizationID); err != nil {
		return err
	}

	if !parentID.Valid {
		return nil
	}

	return AllowsDocumentRole(ctx, tx, userID, organizationID, parentID.V, RoleEditor)
}

// AllowsDocumentMoving checks that a member may place a document under the
// parent. A new parent can change the document's rules, so it needs an admin.
// It locks the organization, so the tree and the access rules cannot change
// until the transaction ends.
func AllowsDocumentMoving(
	ctx context.Context,
	tx Tx,
	userID string,
	organizationID string,
	documentID xid.ID,
	from null.Value[xid.ID],
	to null.Value[xid.ID],
) error {
	if err := tx.LockOrganization(ctx, organizationID); err != nil {
		return err
	}

	if from == to {
		return AllowsDocumentRole(ctx, tx, userID, organizationID, documentID, RoleEditor)
	}

	if err := AllowsDocumentRole(ctx, tx, userID, organizationID, documentID, RoleAdmin); err != nil {
		return err
	}

	if !to.Valid {
		return nil
	}

	return AllowsDocumentRole(ctx, tx, userID, organizationID, to.V, RoleEditor)
}

// AllowsDocumentDeleting checks that a member may delete a document and its
// subtree. It locks the organization, so the tree and the access rules
// cannot change until the transaction ends.
func AllowsDocumentDeleting(ctx context.Context, tx Tx, userID, organizationID string, documentID xid.ID) error {
	if err := tx.LockOrganization(ctx, organizationID); err != nil {
		return err
	}

	caller, err := FetchCaller(ctx, tx, userID, organizationID)
	if err != nil {
		return err
	}

	subtree, err := tx.FetchSubtreeAccess(ctx, documentID, organizationID)
	if err != nil {
		return err
	}

	return subtree.AllowsDelete(caller)
}

// AllowsRulesChanging checks that a member may change the access rules of a
// document. It locks the organization, so the tree and the access rules
// cannot change until the transaction ends.
func AllowsRulesChanging(ctx context.Context, tx Tx, userID, organizationID string, documentID xid.ID) error {
	if err := tx.LockOrganization(ctx, organizationID); err != nil {
		return err
	}

	return AllowsDocumentRole(ctx, tx, userID, organizationID, documentID, RoleAdmin)
}

// FetchCaller returns a member with their role and access groups.
func FetchCaller(ctx context.Context, db DB, userID, organizationID string) (Caller, error) {
	role, err := fetchRole(ctx, db, userID, organizationID)
	if err != nil {
		return Caller{}, err
	}

	groupIDs, err := db.FetchUserAccessGroupIDs(ctx, userID, organizationID)
	if err != nil {
		return Caller{}, err
	}

	return NewCaller(userID, groupIDs, role), nil
}

// FetchDocumentRole returns the role a member holds on a document.
func FetchDocumentRole(ctx context.Context, db DB, userID, organizationID string, documentID xid.ID) (Role, error) {
	caller, err := FetchCaller(ctx, db, userID, organizationID)
	if err != nil {
		return "", err
	}

	rules, err := db.FetchDocumentRules(ctx, documentID, organizationID)
	if err != nil {
		return "", err
	}

	return rules.RoleFor(caller), nil
}

// FetchDocumentRoles returns the role of every document a member is shown.
func FetchDocumentRoles(ctx context.Context, db DB, userID, organizationID string) (map[xid.ID]Role, error) {
	caller, err := FetchCaller(ctx, db, userID, organizationID)
	if err != nil {
		return nil, err
	}

	ix, err := db.FetchAccessIndex(ctx, organizationID)
	if err != nil {
		return nil, err
	}

	return ix.Shown(caller), nil
}

// FetchViewableDocuments returns the documents a member can view and the
// ones hidden from them.
func FetchViewableDocuments(ctx context.Context, db DB, userID, organizationID string) ([]xid.ID, []xid.ID, error) {
	caller, err := FetchCaller(ctx, db, userID, organizationID)
	if err != nil {
		return nil, nil, err
	}

	ix, err := db.FetchAccessIndex(ctx, organizationID)
	if err != nil {
		return nil, nil, err
	}

	visible, hidden := ix.Viewable(caller)

	return visible, hidden, nil
}

// NewViewerCheck reads a document's rules once and returns a per-user check.
func NewViewerCheck(ctx context.Context, db DB, organizationID string, documentID xid.ID) (func(userID string) (bool, error), error) {
	rules, err := db.FetchDocumentRules(ctx, documentID, organizationID)
	if err != nil {
		return nil, err
	}

	return func(userID string) (bool, error) {
		caller, err := FetchCaller(ctx, db, userID, organizationID)
		if err != nil {
			if errors.Is(err, org.ErrForbidden) {
				return false, nil
			}

			return false, err
		}

		return rules.AllowsView(caller) == nil, nil
	}, nil
}

// FilterViewers returns the users who are members and can view the document.
func FilterViewers(ctx context.Context, db DB, organizationID string, documentID xid.ID, userIDs []string) ([]string, error) {
	canView, err := NewViewerCheck(ctx, db, organizationID, documentID)
	if err != nil {
		return nil, err
	}

	viewers := make([]string, 0, len(userIDs))

	for _, userID := range userIDs {
		ok, err := canView(userID)
		if err != nil {
			return nil, err
		}

		if ok {
			viewers = append(viewers, userID)
		}
	}

	return viewers, nil
}

// fetchRole returns the role a user holds in an organization. A user who
// is not a member gets org.ErrForbidden, like a role that is too low.
func fetchRole(ctx context.Context, db DB, userID, organizationID string) (org.Role, error) {
	role, err := db.FetchOrganizationMemberRole(ctx, organizationID, userID)
	if err != nil {
		if errutil.IsNotFound(err) {
			return "", org.ErrForbidden
		}

		return "", err
	}

	return role, nil
}

// DB reads who a member is and the access rules of an organization.
//
//go:generate ../../scripts/codegen/mock -t both DB db
type DB interface {
	// FetchOrganizationMemberRole should retrieve a user's org role.
	FetchOrganizationMemberRole(ctx context.Context, organizationID, userID string) (org.Role, error)

	// FetchUserAccessGroupIDs should retrieve a user's access groups.
	FetchUserAccessGroupIDs(ctx context.Context, userID, organizationID string) ([]xid.ID, error)

	// FetchDocumentRules should retrieve the rules a document follows.
	FetchDocumentRules(ctx context.Context, documentID xid.ID, organizationID string) (Rules, error)

	// FetchAccessIndex should retrieve the organization's access index.
	FetchAccessIndex(ctx context.Context, organizationID string) (Index, error)

	// FetchSubtreeAccess should retrieve the access of a document's subtree.
	FetchSubtreeAccess(ctx context.Context, documentID xid.ID, organizationID string) (Subtree, error)

	// CanManageResource should report whether a member manages a resource.
	CanManageResource(ctx context.Context, resource Resource, userID, organizationID string) (bool, error)
}

// Tx is a transaction that reads access data and can lock the organization.
//
//go:generate ../../scripts/codegen/mock -t internal Tx tx
type Tx interface {
	sqlutil.Tx
	DB

	// LockOrganization should keep the organization's document tree and
	// access rules from changing until the transaction ends.
	LockOrganization(ctx context.Context, organizationID string) error
}
