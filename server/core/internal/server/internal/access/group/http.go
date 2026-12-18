// Package group provides HTTP handlers for managing an organization's
// access groups.
package group

import (
	"context"
	"log/slog"
	"net/http"
	"slices"

	groupCore "github.com/oxynote/oxynote/server/core/internal/access/group"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	"github.com/oxynote/oxynote/server/core/internal/storage"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/httpserver"
	"github.com/oxynote/oxynote/server/core/pkg/logutil"
	"github.com/rs/xid"
)

// Handler holds dependencies required for access group operations.
type Handler struct {
	log            *slog.Logger
	db             DB
	storer         Storer
	realtime       ConnectionResetter
	tree           TreeNotifier
	tags           TagNotifier
	documentAccess AccessNotifier
	publicURL      string
}

// NewHandler creates a new access group handling instance. publicURL is
// the origin the Location of an image is built on.
func NewHandler(
	log *slog.Logger,
	db DB,
	storer Storer,
	realtime ConnectionResetter,
	tree TreeNotifier,
	tags TagNotifier,
	documentAccess AccessNotifier,
	publicURL string,
) *Handler {
	return &Handler{
		log:            log.With("component", "access-group-handler"),
		db:             db,
		storer:         storer,
		realtime:       realtime,
		tree:           tree,
		tags:           tags,
		documentAccess: documentAccess,
		publicURL:      publicURL,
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

	granted, err := h.db.FetchGroupGrantedDocumentIDs(r.Context(), id, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err = h.db.ReplaceAccessGroupMembers(r.Context(), activity.UserActor(session.UserID), id, session.ActiveOrganizationID, inp.Users()); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	h.resetUserConnections(r.Context(), slices.Concat(g.UserIDs, inp.Users()))
	h.notifyListChange(session.ActiveOrganizationID)
	h.documentAccess.NotifyDocumentAccessChange(r.Context(), session.ActiveOrganizationID, granted...)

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
	granted, err := h.db.FetchGroupGrantedDocumentIDs(r.Context(), id, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err = h.db.DeleteAccessGroup(r.Context(), activity.UserActor(session.UserID), id, session.ActiveOrganizationID); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	// the image is deleted even when the group had none, since an upload
	// may have landed after the group was read. The group is gone, so a
	// failure only leaves its image behind.
	if err = h.storer.Delete(r.Context(), groupCore.ImageFolder(session.ActiveOrganizationID), id.String()); err != nil {
		logutil.Critical(h.log, err).Error("cannot delete access group image")
	}

	h.resetUserConnections(r.Context(), g.UserIDs)
	h.notifyListChange(session.ActiveOrganizationID)
	h.documentAccess.NotifyDocumentAccessChange(r.Context(), session.ActiveOrganizationID, granted...)

	httpserver.Respond(h.log, w, nil, http.StatusNoContent)
}

// UploadAccessGroupImage handles the upload of an access group's image.
func (h *Handler) UploadAccessGroupImage(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	id, err := httpserver.ExtractNamedID(r, "groupId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if _, err = h.db.FetchAccessGroup(r.Context(), id, session.ActiveOrganizationID); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	file, err := httpserver.FormFile(w, r, "image", storage.ImagePolicy.MaxUploadBytes(), storage.ErrSizeLimitExceeded)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}
	defer file.Close() //nolint:errcheck // error provides no meaningful info

	data, contentType, err := storage.ReadObject(file, storage.ImagePolicy)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err = h.storer.Upload(r.Context(), groupCore.ImageFolder(session.ActiveOrganizationID), id.String(), data, contentType); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	imageLocation := httpserver.CacheBust(h.publicURL + groupCore.ImagePath(id))

	// the upload overwrote the object under the same key. Deleting it on a
	// failed update would also delete the image the row still points to.
	err = h.db.UpdateAccessGroupImage(r.Context(), id, session.ActiveOrganizationID, imageLocation)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	httpserver.Respond(
		h.log,
		w,
		nil,
		http.StatusCreated,
		httpserver.LocationHeader(imageLocation),
	)
}

// RetrieveAccessGroupImage handles the retrieval of an access group's
// image.
func (h *Handler) RetrieveAccessGroupImage(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	id, err := httpserver.ExtractNamedID(r, "groupId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if _, err = h.db.FetchAccessGroup(r.Context(), id, session.ActiveOrganizationID); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	obj, found, err := h.storer.Retrieve(r.Context(), groupCore.ImageFolder(session.ActiveOrganizationID), id.String())
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if !found {
		httpserver.RespondError(h.log, w, errutil.ErrNotFound)
		return
	}

	defer obj.Body.Close() //nolint:errcheck // error provides no meaningful info

	httpserver.ServeObject(
		h.log,
		w,
		r,
		obj.ETag,
		obj.ContentType,
		obj.Body,
	)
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
	h.tree.NotifyTreeChange(organizationID)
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
	ReplaceAccessGroupMembers(ctx context.Context, actor activity.Actor, id xid.ID, organizationID string, userIDs []string) error

	// DeleteAccessGroup should delete an access group and its memberships.
	DeleteAccessGroup(ctx context.Context, actor activity.Actor, id xid.ID, organizationID string) error

	// UpdateAccessGroupImage should point an access group at its image.
	UpdateAccessGroupImage(ctx context.Context, id xid.ID, organizationID, image string) error

	// FetchGroupGrantedDocumentIDs should retrieve the documents whose
	// rules grant an access group a role.
	FetchGroupGrantedDocumentIDs(ctx context.Context, id xid.ID, organizationID string) ([]xid.ID, error)
}

// AccessNotifier tells connected clients to refetch the access
// of documents.
//
//go:generate ../../../../../scripts/codegen/mock -t internal AccessNotifier access_notifier
type AccessNotifier interface {
	// NotifyDocumentAccessChange should tell the clients of each document,
	// and of every document that inherits its rules, that its access
	// changed.
	NotifyDocumentAccessChange(ctx context.Context, organizationID string, documentIDs ...xid.ID)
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
	// NotifyTreeChange should tell subscribers that the document tree
	// of the organization changed.
	NotifyTreeChange(organizationID string)
}

// TagNotifier tells connected clients to refetch the tag tree.
//
//go:generate ../../../../../scripts/codegen/mock -t internal TagNotifier tag_notifier
type TagNotifier interface {
	// NotifyTreeChange should tell subscribers that the tag tree of
	// organizationID changed.
	NotifyTreeChange(organizationID string)
}

// Storer stores, serves and deletes the images of access groups.
//
//go:generate ../../../../../scripts/codegen/mock -t internal Storer storer
type Storer interface {
	// Upload should store the object's bytes under the given content
	// type.
	Upload(ctx context.Context, folder, id string, data []byte, contentType string) error

	// Retrieve should return the object stored under the id, and whether
	// it exists.
	Retrieve(ctx context.Context, folder, id string) (*storage.ObjectInfo, bool, error)

	// Delete should delete the object stored under the id.
	Delete(ctx context.Context, folder, id string) error
}
