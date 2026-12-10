// Package manager decides what a member of an organization may see and do.
package manager

import (
	"context"
	"errors"
	"log/slog"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/internal/org"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/rs/xid"
)

// Manager applies an organization's access rules to its members.
type Manager struct {
	log *slog.Logger
	db  DB
}

// NewManager creates a new Manager.
func NewManager(log *slog.Logger, db DB) *Manager {
	return &Manager{
		log: log.With("component", "access-manager"),
		db:  db,
	}
}

// AllowsRole checks that a user holds at least the given org role.
func (m *Manager) AllowsRole(ctx context.Context, userID, organizationID string, least org.Role) error {
	role, err := fetchRole(ctx, m.db, userID, organizationID)
	if err != nil {
		return err
	}

	return role.Allows(least)
}

// FetchCaller returns a member with their role and access groups.
func (m *Manager) FetchCaller(ctx context.Context, userID, organizationID string) (access.Caller, error) {
	return fetchCaller(ctx, m.db, userID, organizationID)
}

// CanManageResource reports whether a member is an owner or manages the
// resource.
func (m *Manager) CanManageResource(ctx context.Context, userID, organizationID string, resource access.Resource) (bool, error) {
	role, err := fetchRole(ctx, m.db, userID, organizationID)
	if err != nil {
		return false, err
	}

	if role == org.RoleOwner {
		return true, nil
	}

	return m.db.CanManageResource(ctx, resource, userID, organizationID)
}

// AllowsResourceManaging is the error form of CanManageResource.
func (m *Manager) AllowsResourceManaging(ctx context.Context, userID, organizationID string, resource access.Resource) error {
	ok, err := m.CanManageResource(ctx, userID, organizationID, resource)
	if err != nil {
		return err
	}

	if !ok {
		return access.ErrForbiddenResource
	}

	return nil
}

// FetchDocumentRole returns the role a member holds on a document.
func (m *Manager) FetchDocumentRole(ctx context.Context, userID, organizationID string, documentID xid.ID) (access.Role, error) {
	caller, err := m.FetchCaller(ctx, userID, organizationID)
	if err != nil {
		return "", err
	}

	return m.callerDocumentRole(ctx, caller, organizationID, documentID)
}

// AllowsDocumentRole checks that a member holds at least the given role on a
// document. A hidden one is not found, like a missing one.
func (m *Manager) AllowsDocumentRole(ctx context.Context, userID, organizationID string, documentID xid.ID, least access.Role) error {
	role, err := m.FetchDocumentRole(ctx, userID, organizationID, documentID)
	if err != nil {
		return err
	}

	return role.Allows(least)
}

// AllowsDocumentMoving checks that a member may place a document under the
// parent. A new parent can change the document's rules, so it needs an admin.
func (m *Manager) AllowsDocumentMoving(ctx context.Context, userID, organizationID string, documentID xid.ID, from, to null.Value[xid.ID]) error {
	caller, err := m.FetchCaller(ctx, userID, organizationID)
	if err != nil {
		return err
	}

	role, err := m.callerDocumentRole(ctx, caller, organizationID, documentID)
	if err != nil {
		return err
	}

	if from == to {
		return role.Allows(access.RoleEditor)
	}

	if err = role.Allows(access.RoleAdmin); err != nil {
		return err
	}

	if !to.Valid {
		return nil
	}

	parentRole, err := m.callerDocumentRole(ctx, caller, organizationID, to.V)
	if err != nil {
		return err
	}

	return parentRole.Allows(access.RoleEditor)
}

// AllowsDocumentDeleting checks that a member may delete a document and its
// subtree.
func (m *Manager) AllowsDocumentDeleting(ctx context.Context, userID, organizationID string, documentID xid.ID) error {
	caller, err := m.FetchCaller(ctx, userID, organizationID)
	if err != nil {
		return err
	}

	subtree, err := m.db.FetchSubtreeAccess(ctx, documentID, organizationID)
	if err != nil {
		return err
	}

	return subtree.AllowsDelete(caller)
}

// FetchDocumentRoles returns the role of every document a member is shown.
func (m *Manager) FetchDocumentRoles(ctx context.Context, userID, organizationID string) (map[xid.ID]access.Role, error) {
	return m.FetchDocumentRolesTx(ctx, m.db, userID, organizationID)
}

// FetchDocumentRolesTx is FetchDocumentRoles read through a transaction.
func (m *Manager) FetchDocumentRolesTx(ctx context.Context, tx DB, userID, organizationID string) (map[xid.ID]access.Role, error) {
	caller, err := fetchCaller(ctx, tx, userID, organizationID)
	if err != nil {
		return nil, err
	}

	ix, err := tx.FetchAccessIndex(ctx, organizationID)
	if err != nil {
		return nil, err
	}

	return ix.Shown(caller), nil
}

// FetchViewableDocuments returns the documents a member can view and the
// ones hidden from them.
func (m *Manager) FetchViewableDocuments(ctx context.Context, userID, organizationID string) ([]xid.ID, []xid.ID, error) {
	caller, err := m.FetchCaller(ctx, userID, organizationID)
	if err != nil {
		return nil, nil, err
	}

	ix, err := m.db.FetchAccessIndex(ctx, organizationID)
	if err != nil {
		return nil, nil, err
	}

	visible, hidden := ix.Viewable(caller)

	return visible, hidden, nil
}

// NewViewerCheck reads a document's rules once and returns a per-user check.
func (m *Manager) NewViewerCheck(ctx context.Context, organizationID string, documentID xid.ID) (func(userID string) (bool, error), error) {
	rules, err := m.db.FetchDocumentRules(ctx, documentID, organizationID)
	if err != nil {
		return nil, err
	}

	return func(userID string) (bool, error) {
		caller, err := m.FetchCaller(ctx, userID, organizationID)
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
func (m *Manager) FilterViewers(ctx context.Context, organizationID string, documentID xid.ID, userIDs []string) ([]string, error) {
	canView, err := m.NewViewerCheck(ctx, organizationID, documentID)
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

// callerDocumentRole returns the role the caller holds on a document.
func (m *Manager) callerDocumentRole(ctx context.Context, caller access.Caller, organizationID string, documentID xid.ID) (access.Role, error) {
	rules, err := m.db.FetchDocumentRules(ctx, documentID, organizationID)
	if err != nil {
		return "", err
	}

	return rules.RoleFor(caller), nil
}

// fetchRole returns the role a user holds in an organization. A user who
// is not a member gets org.ErrForbidden, like a role that is too low.
func fetchRole(ctx context.Context, db MemberDB, userID, organizationID string) (org.Role, error) {
	role, err := db.FetchOrganizationMemberRole(ctx, organizationID, userID)
	if err != nil {
		if errutil.IsNotFound(err) {
			return "", org.ErrForbidden
		}

		return "", err
	}

	return role, nil
}

// fetchCaller returns a member with their role and access groups.
func fetchCaller(ctx context.Context, db MemberDB, userID, organizationID string) (access.Caller, error) {
	role, err := fetchRole(ctx, db, userID, organizationID)
	if err != nil {
		return access.Caller{}, err
	}

	groupIDs, err := db.FetchUserAccessGroupIDs(ctx, userID, organizationID)
	if err != nil {
		return access.Caller{}, err
	}

	return access.NewCaller(userID, groupIDs, role), nil
}

// DB defines the access data the Manager reads, from a db or a transaction.
//
//go:generate ../../../scripts/codegen/mock -t internal DB db
type DB interface {
	MemberDB
	RulesDB
}

// MemberDB reads who a member is.
type MemberDB interface {
	// FetchOrganizationMemberRole should retrieve a user's org role.
	FetchOrganizationMemberRole(ctx context.Context, organizationID, userID string) (org.Role, error)

	// FetchUserAccessGroupIDs should retrieve a user's access groups.
	FetchUserAccessGroupIDs(ctx context.Context, userID, organizationID string) ([]xid.ID, error)
}

// RulesDB reads the access rules of documents and resources.
type RulesDB interface {
	// FetchDocumentRules should retrieve the rules a document follows.
	FetchDocumentRules(ctx context.Context, documentID xid.ID, organizationID string) (access.Rules, error)

	// FetchAccessIndex should retrieve the organization's access index.
	FetchAccessIndex(ctx context.Context, organizationID string) (access.Index, error)

	// FetchSubtreeAccess should retrieve the access of a document's subtree.
	FetchSubtreeAccess(ctx context.Context, documentID xid.ID, organizationID string) (access.Subtree, error)

	// CanManageResource should report whether a member manages a resource.
	CanManageResource(ctx context.Context, resource access.Resource, userID, organizationID string) (bool, error)
}
