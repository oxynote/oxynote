// Package access provides HTTP handlers for the access rules of
// documents and the managers of resources.
package access

import (
	"context"
	"log/slog"
	"net/http"

	accessCore "github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	"github.com/oxynote/oxynote/server/core/pkg/httpserver"
	"github.com/oxynote/oxynote/server/core/pkg/logutil"
	"github.com/rs/xid"
)

// Handler holds dependencies required for access rule operations.
type Handler struct {
	log      *slog.Logger
	db       DB
	access   Manager
	realtime ConnectionResetter
	tree     TreeNotifier
	tags     TagNotifier

	documentAccess struct {
		changeCallback func(ctx context.Context, organizationID string, documentID xid.ID)
	}

	orgAccess struct {
		changeCallback func(organizationID string)
	}
}

// NewHandler creates a new access rule handling instance.
func NewHandler(
	log *slog.Logger,
	db DB,
	accessMan Manager,
	realtime ConnectionResetter,
	tree TreeNotifier,
	tags TagNotifier,
) *Handler {
	return &Handler{
		log:      log.With("component", "access-handler"),
		db:       db,
		access:   accessMan,
		realtime: realtime,
		tree:     tree,
		tags:     tags,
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

	if err = h.db.ReplaceDocumentRules(r.Context(), activity.UserActor(session.UserID), replacement, session.ActiveOrganizationID); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	h.NotifyDocumentAccessChange(r.Context(), session.ActiveOrganizationID, id)

	h.resetDocumentConnections(r.Context(), id, session.ActiveOrganizationID)
	h.notifyListChange(session.ActiveOrganizationID)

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

	if err = h.db.ClearDocumentRules(r.Context(), activity.UserActor(session.UserID), id, session.ActiveOrganizationID); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	h.NotifyDocumentAccessChange(r.Context(), session.ActiveOrganizationID, id)

	h.resetDocumentConnections(r.Context(), id, session.ActiveOrganizationID)
	h.notifyListChange(session.ActiveOrganizationID)

	httpserver.Respond(h.log, w, nil, http.StatusNoContent)
}

// FetchResourceManagers handles the retrieval of who manages each
// resource, with whether the caller may edit it.
func (h *Handler) FetchResourceManagers(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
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
		canEdit, err := h.access.CanManageResource(r.Context(), session.UserID, session.ActiveOrganizationID, m.Resource)
		if err != nil {
			httpserver.RespondError(h.log, w, err)
			return
		}

		res = append(res, resourceManagers{
			Resource: m.Resource,
			Managers: m.Subjects,
			CanEdit:  canEdit,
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

// resetDocumentConnections drops the connections to a document and to
// every document that follows its rules, so each one learns its new
// role. The change has committed, so a failure is only logged, and a
// client that leaves does not stop the reset.
func (h *Handler) resetDocumentConnections(ctx context.Context, documentID xid.ID, organizationID string) {
	ctx = context.WithoutCancel(ctx)

	ids, err := h.db.FetchInheritingDocumentIDs(ctx, documentID, organizationID)
	if err != nil {
		logutil.Critical(h.log, err).Error("cannot fetch the documents whose connections to reset")
		return
	}

	if err = h.realtime.ResetConnections(ctx, ids, nil); err != nil {
		logutil.Critical(h.log, err).Error("cannot reset document connections")
	}
}

// fetchRules retrieves the rules a document follows and the session's
// member they are checked for.
func (h *Handler) fetchRules(ctx context.Context, documentID xid.ID, session auth.Session) (accessCore.Rules, accessCore.Caller, error) {
	caller, err := h.access.FetchCaller(ctx, session.UserID, session.ActiveOrganizationID)
	if err != nil {
		return accessCore.Rules{}, accessCore.Caller{}, err
	}

	rules, err := h.db.FetchDocumentRules(ctx, documentID, session.ActiveOrganizationID)
	if err != nil {
		return accessCore.Rules{}, accessCore.Caller{}, err
	}

	return rules, caller, nil
}

// RefreshTrees handles a change of a member's organization role. The role
// decides which pages the member is shown and their role on each, so
// every client in the organization refetches its trees and access.
func (h *Handler) RefreshTrees(w http.ResponseWriter, r *http.Request) {
	id, err := httpserver.ExtractParam(r, "organizationId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	h.notifyListChange(id)
	h.notifyOrgAccessChange(id)

	httpserver.Respond(h.log, w, nil, http.StatusNoContent)
}

// notifyListChange tells every client in the organization to refetch
// its trees. A change of access can show or hide a page anywhere in them,
// so no parent is named.
func (h *Handler) notifyListChange(organizationID string) {
	h.tree.NotifyTreeChange(organizationID)
	h.tags.NotifyTreeChange(organizationID)
}

// Manager reads the member a rules change is checked for, who can view a
// document, and who manages a resource.
//
//go:generate ../../../../scripts/codegen/mock -t internal Manager manager
type Manager interface {
	auth.ViewerChecker

	// FetchCaller should return a member of an organization with their
	// role and access groups.
	FetchCaller(ctx context.Context, userID, organizationID string) (accessCore.Caller, error)

	// CanManageResource should report whether a member is an owner or
	// manages the resource.
	CanManageResource(ctx context.Context, userID, organizationID string, resource accessCore.Resource) (bool, error)
}

// DB is an interface that handles communication with the access
// database.
//
//go:generate ../../../../scripts/codegen/mock -t internal DB db
type DB interface {
	// FetchDocumentRules should retrieve the access rules a document
	// follows.
	FetchDocumentRules(ctx context.Context, documentID xid.ID, organizationID string) (accessCore.Rules, error)

	// ReplaceDocumentRules should give a document the rules it owns.
	ReplaceDocumentRules(ctx context.Context, actor activity.Actor, rules accessCore.Rules, organizationID string) error

	// ClearDocumentRules should remove a document's own access rules.
	ClearDocumentRules(ctx context.Context, actor activity.Actor, documentID xid.ID, organizationID string) error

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

// ConnectionResetter drops the open document connections that a change
// of access makes stale.
//
//go:generate ../../../../scripts/codegen/mock -t internal ConnectionResetter connection_resetter
type ConnectionResetter interface {
	// ResetConnections should drop every connection to the given
	// documents and every connection of the given users.
	ResetConnections(ctx context.Context, documentIDs []xid.ID, userIDs []string) error
}

// TreeNotifier tells connected clients to refetch the document tree.
//
//go:generate ../../../../scripts/codegen/mock -t internal TreeNotifier tree_notifier
type TreeNotifier interface {
	// NotifyTreeChange should tell subscribers that the document tree
	// of the organization changed.
	NotifyTreeChange(organizationID string)
}

// TagNotifier tells connected clients to refetch the tag tree.
//
//go:generate ../../../../scripts/codegen/mock -t internal TagNotifier tag_notifier
type TagNotifier interface {
	// NotifyTreeChange should tell subscribers that the tag tree of
	// organizationID changed.
	NotifyTreeChange(organizationID string)
}
