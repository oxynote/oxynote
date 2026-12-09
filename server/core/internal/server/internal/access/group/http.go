// Package group provides HTTP handlers for managing an organization's
// access groups.
package group

import (
	"context"
	"log/slog"
	"net/http"
	"slices"

	"github.com/guregu/null/v5"
	groupCore "github.com/oxynote/oxynote/server/core/internal/access/group"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	"github.com/oxynote/oxynote/server/core/pkg/httpserver"
	"github.com/oxynote/oxynote/server/core/pkg/logutil"
	"github.com/rs/xid"
)

// Handler holds dependencies required for access group operations.
type Handler struct {
	log         *slog.Logger
	db          DB
	realtime    ConnectionResetter
	tree        TreeNotifier
	tags        TagNotifier
	maintainers MaintainersNotifier
}

// NewHandler creates a new access group handling instance.
func NewHandler(log *slog.Logger, db DB, realtime ConnectionResetter, tree TreeNotifier, tags TagNotifier, maintainers MaintainersNotifier) *Handler {
	return &Handler{
		log:         log.With("component", "access-group-handler"),
		db:          db,
		realtime:    realtime,
		tree:        tree,
		tags:        tags,
		maintainers: maintainers,
	}
}

// FetchAccessGroups handles the retrieval of the organization's access
// groups with their members.
func (h *Handler) FetchAccessGroups(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	groups, err := h.db.FetchAccessGroups(r.Context(), session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	httpserver.Respond(h.log, w, groups, http.StatusOK)
}

// CreateAccessGroup handles the creation of an access group without
// members.
func (h *Handler) CreateAccessGroup(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	var inp groupCore.Input

	if err := httpserver.DecodeJSON(r, &inp); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	g, err := groupCore.NewGroup(inp, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err = h.db.InsertAccessGroup(r.Context(), g); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	httpserver.Respond(h.log, w, g, http.StatusCreated)
}

// UpdateAccessGroup handles renaming an access group.
func (h *Handler) UpdateAccessGroup(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	id, err := httpserver.ExtractNamedID(r, "groupId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	var inp groupCore.Input

	if err = httpserver.DecodeJSON(r, &inp); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	g, err := h.db.FetchAccessGroup(r.Context(), id, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	ng, err := g.ApplyUpdate(inp)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err = h.db.UpdateAccessGroup(r.Context(), ng); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	httpserver.Respond(h.log, w, nil, http.StatusNoContent)
}

// UpdateAccessGroupMembers handles replacing every member of an access
// group.
func (h *Handler) UpdateAccessGroupMembers(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	id, err := httpserver.ExtractNamedID(r, "groupId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	var inp groupCore.MembersInput

	if err = httpserver.DecodeJSON(r, &inp); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	g, err := h.db.FetchAccessGroup(r.Context(), id, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	maintained, err := h.db.FetchGroupMaintainedDocumentIDs(r.Context(), id, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err = h.db.ReplaceAccessGroupMembers(r.Context(), id, session.ActiveOrganizationID, inp.Users()); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	h.resetUserConnections(r.Context(), slices.Concat(g.UserIDs, inp.Users()))
	h.notifyListChange(session.ActiveOrganizationID)
	h.maintainers.NotifyMaintainersChange(r.Context(), session.ActiveOrganizationID, maintained...)

	httpserver.Respond(h.log, w, nil, http.StatusNoContent)
}

// DeleteAccessGroup handles the deletion of an access group.
func (h *Handler) DeleteAccessGroup(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	id, err := httpserver.ExtractNamedID(r, "groupId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	g, err := h.db.FetchAccessGroup(r.Context(), id, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	// the deletion drops the group's grants, so they are read first.
	maintained, err := h.db.FetchGroupMaintainedDocumentIDs(r.Context(), id, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err = h.db.DeleteAccessGroup(r.Context(), id, session.ActiveOrganizationID); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	h.resetUserConnections(r.Context(), g.UserIDs)
	h.notifyListChange(session.ActiveOrganizationID)
	h.maintainers.NotifyMaintainersChange(r.Context(), session.ActiveOrganizationID, maintained...)

	httpserver.Respond(h.log, w, nil, http.StatusNoContent)
}

// resetUserConnections drops every document connection of the users whose
// groups changed, so each one learns their new roles. The change has
// committed, so a failure is only logged, and a client that leaves does
// not stop the reset.
func (h *Handler) resetUserConnections(ctx context.Context, userIDs []string) {
	if err := h.realtime.ResetConnections(context.WithoutCancel(ctx), nil, userIDs); err != nil {
		logutil.Critical(h.log, err).Error("cannot reset user connections")
	}
}

// notifyListChange tells every client in the organization to refetch
// its trees. A change of access can show or hide a page anywhere in them,
// so no parent is named.
func (h *Handler) notifyListChange(organizationID string) {
	h.tree.NotifyTreeChange(organizationID, null.Value[xid.ID]{})
	h.tags.NotifyTreeChange(organizationID)
}

// DB is an interface that handles communication with the access group
// database.
//
//go:generate ../../../../../scripts/codegen/mock -t internal DB db
type DB interface {
	// InsertAccessGroup should insert a new access group without members.
	InsertAccessGroup(ctx context.Context, g groupCore.Group) error

	// FetchAccessGroup should retrieve one access group of the
	// organization with its members.
	FetchAccessGroup(ctx context.Context, id xid.ID, organizationID string) (*groupCore.Group, error)

	// FetchAccessGroups should retrieve the access groups of an
	// organization with their members.
	FetchAccessGroups(ctx context.Context, organizationID string) ([]groupCore.Group, error)

	// UpdateAccessGroup should update the name of an access group.
	UpdateAccessGroup(ctx context.Context, g groupCore.Group) error

	// ReplaceAccessGroupMembers should make the given users the only
	// members of an access group.
	ReplaceAccessGroupMembers(ctx context.Context, id xid.ID, organizationID string, userIDs []string) error

	// DeleteAccessGroup should delete an access group and its memberships.
	DeleteAccessGroup(ctx context.Context, id xid.ID, organizationID string) error

	// FetchGroupMaintainedDocumentIDs should retrieve the documents whose
	// rules make an access group a maintainer.
	FetchGroupMaintainedDocumentIDs(ctx context.Context, id xid.ID, organizationID string) ([]xid.ID, error)
}

// MaintainersNotifier tells connected clients to refetch the maintainers
// of documents.
//
//go:generate ../../../../../scripts/codegen/mock -t internal MaintainersNotifier maintainers_notifier
type MaintainersNotifier interface {
	// NotifyMaintainersChange should tell the clients of each document,
	// and of every document that inherits its rules, that its
	// maintainers changed.
	NotifyMaintainersChange(ctx context.Context, organizationID string, documentIDs ...xid.ID)
}

// ConnectionResetter drops the open document connections that a change
// of access makes stale.
//
//go:generate ../../../../../scripts/codegen/mock -t internal ConnectionResetter connection_resetter
type ConnectionResetter interface {
	// ResetConnections should drop every connection to the given
	// documents and every connection of the given users.
	ResetConnections(ctx context.Context, documentIDs []xid.ID, userIDs []string) error
}

// TreeNotifier tells connected clients to refetch the document tree.
//
//go:generate ../../../../../scripts/codegen/mock -t internal TreeNotifier tree_notifier
type TreeNotifier interface {
	// NotifyTreeChange should tell subscribers that the tree under
	// parentID (a null value means the root) changed in organizationID.
	NotifyTreeChange(organizationID string, parentID null.Value[xid.ID])
}

// TagNotifier tells connected clients to refetch the tag tree.
//
//go:generate ../../../../../scripts/codegen/mock -t internal TagNotifier tag_notifier
type TagNotifier interface {
	// NotifyTreeChange should tell subscribers that the tag tree of
	// organizationID changed.
	NotifyTreeChange(organizationID string)
}
