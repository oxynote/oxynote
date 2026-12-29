// Package activity provides HTTP handlers for document activity logs.
package activity

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/oxynote/oxynote/server/core/internal/access"
	activityCore "github.com/oxynote/oxynote/server/core/internal/document/activity"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	"github.com/oxynote/oxynote/server/core/pkg/httpserver"
	"github.com/rs/xid"
)

// Handler holds dependencies required for activity log operations.
type Handler struct {
	log *slog.Logger
	db  DB
}

// NewHandler creates a new handler instance with the provided logger and
// database.
func NewHandler(log *slog.Logger, db DB) *Handler {
	return &Handler{
		log: log,
		db:  db,
	}
}

// FetchDocumentActivity handles the listing of a page of a document's
// activity log. A document the user cannot view is left out of the entries
// that point at it.
func (h *Handler) FetchDocumentActivity(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	var qr activityCore.Query

	if err := httpserver.DecodeForm(r, &qr); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err := qr.Validate(); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	id, err := httpserver.ExtractNamedID(r, "documentId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	page, err := h.db.FetchDocumentActivity(r.Context(), id, session.ActiveOrganizationID, qr)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if refs := page.Refs(); len(refs.Documents) > 0 {
		visible, _, err := access.FetchViewableDocuments(r.Context(), h.db, session.UserID, session.ActiveOrganizationID)
		if err != nil {
			httpserver.RespondError(h.log, w, err)
			return
		}

		refs.HideDocuments(visible)
	}

	httpserver.Respond(h.log, w, page, http.StatusOK)
}

// DB is an interface that handles communication with the activity log
// database.
//
//go:generate ../../../../../scripts/codegen/mock -t internal DB db
type DB interface {
	access.DB

	// FetchDocumentActivity should fetch a page of the document's log, with
	// the names of what its entries point at.
	FetchDocumentActivity(
		ctx context.Context,
		documentID xid.ID,
		organizationID string,
		qr activityCore.Query,
	) (activityCore.Page, error)
}
