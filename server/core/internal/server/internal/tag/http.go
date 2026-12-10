// Package tag provides HTTP handlers for managing document tags.
package tag

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/oxynote/oxynote/server/core/internal/access"
	documentCore "github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	tagCore "github.com/oxynote/oxynote/server/core/internal/tag"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/httpserver"
	"github.com/oxynote/oxynote/server/core/pkg/sqlutil"
	"github.com/rs/xid"
)

// Handler holds dependencies required for tag operations.
type Handler struct {
	log    *slog.Logger
	db     DB
	access AccessManager

	tree struct {
		changeCallback     func(organizationID string)
		userChangeCallback func(organizationID, userID string)
	}

	branchTags struct {
		changeCallback func(organizationID string, documentID, branchID xid.ID)
	}
}

// NewHandler creates a new tag handling instance.
func NewHandler(log *slog.Logger, db DB, accessMan AccessManager) *Handler {
	return &Handler{
		log:    log.With("component", "tag-handler"),
		db:     db,
		access: accessMan,
	}
}

// FetchTagTree handles the retrieval of the organization's tag tree, with
// the documents the caller is shown.
func (h *Handler) FetchTagTree(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	tree, err := h.db.FetchTagTree(r.Context(), session.ActiveOrganizationID, session.UserID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	roles, err := h.access.FetchDocumentRoles(r.Context(), session.UserID, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	httpserver.Respond(h.log, w, tree.Shown(roles), http.StatusOK)
}

// UpdateTagTree handles moving a tag to another position in the tree.
func (h *Handler) UpdateTagTree(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	var data tagCore.SwapInput

	if err := httpserver.DecodeJSON(r, &data); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	tree, err := h.db.FetchTagTree(r.Context(), session.ActiveOrganizationID, session.UserID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	roles, err := h.access.FetchDocumentRoles(r.Context(), session.UserID, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	swapped, err := tree.Swap(data.ID, data.SortIndex)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err = h.db.UpdateTagTree(r.Context(), swapped, session.ActiveOrganizationID); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	h.NotifyTreeChange(session.ActiveOrganizationID)

	httpserver.Respond(h.log, w, swapped.Shown(roles), http.StatusOK)
}

// CreateTag handles the creation of a new tag.
func (h *Handler) CreateTag(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	var inp tagCore.CreateInput

	if err := httpserver.DecodeJSON(r, &inp); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	t, err := tagCore.NewTag(inp, session.ActiveOrganizationID, session.UserID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err = h.db.InsertTag(r.Context(), t); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	h.NotifyTreeChange(session.ActiveOrganizationID)

	httpserver.Respond(h.log, w, t, http.StatusCreated)
}

// UpdateTag handles renaming or recolouring an existing tag.
func (h *Handler) UpdateTag(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	tagID, err := httpserver.ExtractNamedID(r, "tagId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	var inp tagCore.UpdateInput

	if err = httpserver.DecodeJSON(r, &inp); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	t, err := h.db.FetchTag(r.Context(), tagID, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	nt, err := t.ApplyUpdate(inp)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err = h.db.UpdateTag(r.Context(), nt); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	h.NotifyTreeChange(session.ActiveOrganizationID)

	httpserver.Respond(h.log, w, nil, http.StatusNoContent)
}

// SetTagVisibility handles whether the caller keeps a tag out of their own
// sidebar. Nobody else's tree changes, so only the caller is told.
func (h *Handler) SetTagVisibility(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	tagID, err := httpserver.ExtractNamedID(r, "tagId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	var inp tagCore.VisibilityInput

	if err = httpserver.DecodeJSON(r, &inp); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	err = h.db.SetTagVisibility(
		r.Context(),
		session.ActiveOrganizationID,
		session.UserID,
		tagID,
		inp,
	)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	h.notifyUserTreeChange(session.ActiveOrganizationID, session.UserID)

	httpserver.Respond(h.log, w, nil, http.StatusNoContent)
}

// DeleteTag handles the removal of a tag and every assignment of it.
func (h *Handler) DeleteTag(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	tagID, err := httpserver.ExtractNamedID(r, "tagId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err = h.db.DeleteTag(r.Context(), tagID, session.ActiveOrganizationID); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	h.NotifyTreeChange(session.ActiveOrganizationID)

	httpserver.Respond(h.log, w, nil, http.StatusNoContent)
}

// FetchBranchTags handles the retrieval of the ids of the tags the path
// branch carries.
func (h *Handler) FetchBranchTags(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	documentID, branchID, err := extractBranchPath(r)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	ids, err := h.db.FetchBranchTagIDs(r.Context(), session.ActiveOrganizationID, documentID, branchID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	httpserver.Respond(h.log, w, ids, http.StatusOK)
}

// AssignBranchTag handles making the path branch carry a tag.
func (h *Handler) AssignBranchTag(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	documentID, branchID, err := extractBranchPath(r)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	var inp tagCore.AssignInput

	if err = httpserver.DecodeJSON(r, &inp); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	doc, err := h.db.FetchDocumentByBranchID(r.Context(), branchID, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	// the route checked the caller's role on the path document only. A
	// branch of another document may be hidden from them, so it is not
	// found.
	if doc.ID != documentID {
		httpserver.RespondError(h.log, w, errutil.ErrNotFound)
		return
	}

	if err = doc.AllowsDocumentChange(); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	tx, err := sqlutil.BeginTx[Tx](r.Context(), h.db)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

	changed, err := tx.AssignBranchTag(r.Context(), session.ActiveOrganizationID, documentID, branchID, inp.TagID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if changed {
		err = tx.RecordDocumentTagChange(
			r.Context(),
			activity.UserActor(session.UserID),
			activity.TypeTagAssigned,
			*doc,
			inp.TagID,
		)
		if err != nil {
			httpserver.RespondError(h.log, w, err)
			return
		}
	}

	if err = tx.Commit(); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	h.NotifyTreeChange(session.ActiveOrganizationID)
	h.NotifyBranchTagsChange(session.ActiveOrganizationID, documentID, branchID)

	httpserver.Respond(h.log, w, nil, http.StatusNoContent)
}

// UnassignBranchTag handles stopping the path branch carrying a tag.
func (h *Handler) UnassignBranchTag(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	documentID, branchID, err := extractBranchPath(r)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	tagID, err := httpserver.ExtractNamedID(r, "tagId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	doc, err := h.db.FetchDocumentByBranchID(r.Context(), branchID, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	// the route checked the caller's role on the path document only. A
	// branch of another document may be hidden from them, so it is not
	// found.
	if doc.ID != documentID {
		httpserver.RespondError(h.log, w, errutil.ErrNotFound)
		return
	}

	if err = doc.AllowsDocumentChange(); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	tx, err := sqlutil.BeginTx[Tx](r.Context(), h.db)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

	changed, err := tx.UnassignBranchTag(r.Context(), session.ActiveOrganizationID, documentID, branchID, tagID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if changed {
		err = tx.RecordDocumentTagChange(
			r.Context(),
			activity.UserActor(session.UserID),
			activity.TypeTagUnassigned,
			*doc,
			tagID,
		)
		if err != nil {
			httpserver.RespondError(h.log, w, err)
			return
		}
	}

	if err = tx.Commit(); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	h.NotifyTreeChange(session.ActiveOrganizationID)
	h.NotifyBranchTagsChange(session.ActiveOrganizationID, documentID, branchID)

	httpserver.Respond(h.log, w, nil, http.StatusNoContent)
}

// extractBranchPath reads the document and branch ids out of the request
// path.
func extractBranchPath(r *http.Request) (xid.ID, xid.ID, error) {
	documentID, err := httpserver.ExtractNamedID(r, "documentId")
	if err != nil {
		return xid.NilID(), xid.NilID(), err
	}

	branchID, err := httpserver.ExtractNamedID(r, "branchId")
	if err != nil {
		return xid.NilID(), xid.NilID(), err
	}

	return documentID, branchID, nil
}

// AccessManager reads which tagged documents a member is shown.
//
//go:generate ../../../../scripts/codegen/mock -t internal AccessManager access_manager
type AccessManager interface {
	auth.ViewerChecker

	// FetchDocumentRoles should return the role of every document a
	// member is shown.
	FetchDocumentRoles(ctx context.Context, userID, organizationID string) (map[xid.ID]access.Role, error)
}

// DB is an interface that handles communication with the tag database.
//
//go:generate ../../../../scripts/codegen/mock -t internal DB db
type DB interface {
	sqlutil.DB
	TreeDB
	BranchTagDB
}

// Tx is the transaction a branch's tag change runs in, with its activity
// entry.
//
//go:generate ../../../../scripts/codegen/mock -t internal Tx tx
type Tx interface {
	sqlutil.Tx
	BranchTagDB
}

// TreeDB is an interface that handles communication with the database of
// an organization's tag tree: the tags, their order and who hides them.
type TreeDB interface {
	// FetchTag should fetch one tag of the organization.
	FetchTag(ctx context.Context, id xid.ID, organizationID string) (*tagCore.Tag, error)

	// FetchTagTree should fetch an organization's tags together with the
	// documents whose default branch carries each of them, in their display
	// order. Each summary's Hidden should reflect the given user's own
	// preference.
	FetchTagTree(ctx context.Context, organizationID, userID string) (tagCore.Summaries, error)

	// UpdateTagTree should rewrite the display order of an organization's
	// tags to the order of the given tree.
	UpdateTagTree(ctx context.Context, tree tagCore.Summaries, organizationID string) error

	// InsertTag should store a new tag at the end of its organization's tags.
	InsertTag(ctx context.Context, t tagCore.Tag) error

	// UpdateTag should rewrite a tag's name and colour, preserving its
	// assignments.
	UpdateTag(ctx context.Context, t tagCore.Tag) error

	// SetTagVisibility should record whether one user keeps a tag out of
	// their sidebar, leaving every other user's view untouched.
	SetTagVisibility(
		ctx context.Context,
		organizationID, userID string,
		id xid.ID,
		inp tagCore.VisibilityInput,
	) error

	// DeleteTag should remove a tag and every assignment of it.
	DeleteTag(ctx context.Context, id xid.ID, organizationID string) error
}

// BranchTagDB is an interface that handles communication with the database
// of the tags a document's branch carries.
type BranchTagDB interface {
	// FetchBranchTagIDs should fetch the ids of the tags a document's branch
	// carries, in the tags' display order.
	FetchBranchTagIDs(ctx context.Context, organizationID string, documentID, branchID xid.ID) ([]xid.ID, error)

	// AssignBranchTag should make a document's branch carry a tag and
	// report whether it did not before. Assigning a tag the branch already
	// carries should change nothing.
	AssignBranchTag(ctx context.Context, organizationID string, documentID, branchID, tagID xid.ID) (bool, error)

	// UnassignBranchTag should stop a document's branch carrying a tag and
	// report whether it carried it. Removing a tag the branch does not
	// carry should change nothing.
	UnassignBranchTag(ctx context.Context, organizationID string, documentID, branchID, tagID xid.ID) (bool, error)

	// FetchDocumentByBranchID should fetch a document joined against the
	// branch identified by branchID.
	FetchDocumentByBranchID(ctx context.Context, branchID xid.ID, organizationID string) (*documentCore.Document, error)

	// RecordDocumentTagChange should record a tag assigned to or
	// unassigned from the document's branch.
	RecordDocumentTagChange(
		ctx context.Context,
		actor activity.Actor,
		tp activity.Type,
		doc documentCore.Document,
		tagID xid.ID,
	) error
}
