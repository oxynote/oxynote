// Package group provides HTTP handlers for managing an organization's
// access groups.
package group

import (
	"context"
	"log/slog"
	"net/http"

	groupCore "github.com/oxynote/oxynote/server/core/internal/access/group"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	"github.com/oxynote/oxynote/server/core/pkg/httpserver"
	"github.com/rs/xid"
)

// Handler holds dependencies required for access group operations.
type Handler struct {
	log         *slog.Logger
	db          DB
	maintainers MaintainersNotifier
}

// NewHandler creates a new access group handling instance.
func NewHandler(log *slog.Logger, db DB, maintainers MaintainersNotifier) *Handler {
	return &Handler{
		log:         log.With("component", "access-group-handler"),
		db:          db,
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

	maintained, err := h.db.FetchGroupMaintainedDocumentIDs(r.Context(), id, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err = h.db.ReplaceAccessGroupMembers(r.Context(), id, session.ActiveOrganizationID, inp.Users()); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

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

	h.maintainers.NotifyMaintainersChange(r.Context(), session.ActiveOrganizationID, maintained...)

	httpserver.Respond(h.log, w, nil, http.StatusNoContent)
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
