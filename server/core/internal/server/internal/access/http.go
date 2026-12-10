// Package access provides HTTP handlers for the access rules of
// documents and the managers of resources.
package access

import (
	"context"
	"log/slog"
	"net/http"

	accessCore "github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	"github.com/oxynote/oxynote/server/core/pkg/httpserver"
	"github.com/rs/xid"
)

// Handler holds dependencies required for access rule operations.
type Handler struct {
	log *slog.Logger
	db  DB

	maintainers struct {
		changeCallback func(ctx context.Context, organizationID string, documentID xid.ID)
	}
}

// NewHandler creates a new access rule handling instance.
func NewHandler(log *slog.Logger, db DB) *Handler {
	return &Handler{
		log: log.With("component", "access-handler"),
		db:  db,
	}
}

// FetchDocumentRules handles the retrieval of the access rules a document
// follows, with whether the caller may change them.
func (h *Handler) FetchDocumentRules(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	id, err := httpserver.ExtractNamedID(r, "documentId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	rules, caller, err := h.fetchRules(r.Context(), id, session)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err = rules.AllowsView(caller); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	httpserver.Respond(
		h.log,
		w,
		struct {
			SourceDocumentID xid.ID             `json:"sourceDocumentId"`
			Inherited        bool               `json:"inherited"`
			Everyone         accessCore.Role    `json:"everyone"`
			Grants           []accessCore.Grant `json:"grants"`
			CanManage        bool               `json:"canManage"`
		}{
			SourceDocumentID: rules.SourceDocumentID,
			Inherited:        !rules.SourceDocumentID.IsZero() && rules.SourceDocumentID != id,
			Everyone:         rules.Everyone,
			Grants:           rules.Grants,
			CanManage:        rules.CanManage(caller),
		},
		http.StatusOK,
	)
}

// UpdateDocumentRules handles giving a document its own access rules.
func (h *Handler) UpdateDocumentRules(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	id, err := httpserver.ExtractNamedID(r, "documentId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	rules, caller, err := h.fetchRules(r.Context(), id, session)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	// the body is read only after the access check. So a document hidden
	// from the caller answers 404 whatever the body holds.
	if err = rules.AllowsManage(caller); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	var inp accessCore.RulesInput

	if err = httpserver.DecodeJSON(r, &inp); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	replacement, err := accessCore.NewRules(inp, id)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err = h.db.ReplaceDocumentRules(r.Context(), replacement, session.ActiveOrganizationID); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	h.NotifyMaintainersChange(r.Context(), session.ActiveOrganizationID, id)

	httpserver.Respond(h.log, w, nil, http.StatusNoContent)
}

// DeleteDocumentRules handles removing a document's own access rules, so
// it inherits again.
func (h *Handler) DeleteDocumentRules(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	id, err := httpserver.ExtractNamedID(r, "documentId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	rules, caller, err := h.fetchRules(r.Context(), id, session)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err = rules.AllowsManage(caller); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err = h.db.ClearDocumentRules(r.Context(), id, session.ActiveOrganizationID); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	h.NotifyMaintainersChange(r.Context(), session.ActiveOrganizationID, id)

	httpserver.Respond(h.log, w, nil, http.StatusNoContent)
}

// FetchResourceManagers handles the retrieval of who manages each
// resource, with whether the caller may edit it.
func (h *Handler) FetchResourceManagers(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	caller, err := h.fetchCaller(r.Context(), session)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	managers, err := h.db.FetchResourceManagers(r.Context(), session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	type resourceManagers struct {
		Resource accessCore.Resource  `json:"resource"`
		Managers []accessCore.Subject `json:"managers"`
		CanEdit  bool                 `json:"canEdit"`
	}

	res := make([]resourceManagers, 0, len(managers))

	for _, m := range managers {
		res = append(res, resourceManagers{
			Resource: m.Resource,
			Managers: m.Subjects,
			CanEdit:  m.CanEdit(caller),
		})
	}

	httpserver.Respond(h.log, w, res, http.StatusOK)
}

// UpdateResourceManagers handles setting who manages a resource.
func (h *Handler) UpdateResourceManagers(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	param, err := httpserver.ExtractParam(r, "resource")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	var resource accessCore.Resource

	if err = resource.UnmarshalText([]byte(param)); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	var inp accessCore.ManagersInput

	if err = httpserver.DecodeJSON(r, &inp); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	managers, err := accessCore.NewManagers(inp, resource)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err = h.db.ReplaceResourceManagers(r.Context(), managers, session.ActiveOrganizationID); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	httpserver.Respond(h.log, w, nil, http.StatusNoContent)
}

// fetchRules retrieves the rules a document follows and the session's
// member they are checked for.
func (h *Handler) fetchRules(ctx context.Context, documentID xid.ID, session auth.Session) (accessCore.Rules, accessCore.Caller, error) {
	caller, err := h.fetchCaller(ctx, session)
	if err != nil {
		return accessCore.Rules{}, accessCore.Caller{}, err
	}

	rules, err := h.db.FetchDocumentRules(ctx, documentID, session.ActiveOrganizationID)
	if err != nil {
		return accessCore.Rules{}, accessCore.Caller{}, err
	}

	return rules, caller, nil
}

// fetchCaller retrieves the session's member with their role and access
// groups.
func (h *Handler) fetchCaller(ctx context.Context, session auth.Session) (accessCore.Caller, error) {
	role, err := auth.FetchRole(ctx, h.db, session)
	if err != nil {
		return accessCore.Caller{}, err
	}

	groupIDs, err := h.db.FetchUserAccessGroupIDs(ctx, session.UserID, session.ActiveOrganizationID)
	if err != nil {
		return accessCore.Caller{}, err
	}

	return accessCore.NewCaller(session.UserID, groupIDs, role), nil
}

// DB is an interface that handles communication with the access
// database.
//
//go:generate ../../../../scripts/codegen/mock -t internal DB db
type DB interface {
	auth.DB

	// FetchUserAccessGroupIDs should retrieve the access groups a user is
	// in within an organization.
	FetchUserAccessGroupIDs(ctx context.Context, userID, organizationID string) ([]xid.ID, error)

	// FetchDocumentRules should retrieve the access rules a document
	// follows.
	FetchDocumentRules(ctx context.Context, documentID xid.ID, organizationID string) (accessCore.Rules, error)

	// ReplaceDocumentRules should give a document the rules it owns.
	ReplaceDocumentRules(ctx context.Context, rules accessCore.Rules, organizationID string) error

	// ClearDocumentRules should remove a document's own access rules.
	ClearDocumentRules(ctx context.Context, documentID xid.ID, organizationID string) error

	// FetchInheritingDocumentIDs should retrieve the IDs of a document
	// and of every document below it that follows the same rules.
	FetchInheritingDocumentIDs(ctx context.Context, id xid.ID, organizationID string) ([]xid.ID, error)

	// FetchResourceManagers should retrieve the managers of every
	// resource of an organization.
	FetchResourceManagers(ctx context.Context, organizationID string) ([]accessCore.Managers, error)

	// ReplaceResourceManagers should make the given members and groups
	// the only managers of a resource.
	ReplaceResourceManagers(ctx context.Context, managers accessCore.Managers, organizationID string) error
}
