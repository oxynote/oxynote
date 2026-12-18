// Package history provides HTTP handlers for branch history entries.
package history

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/oxynote/oxynote/server/core/internal/document"
	historyCore "github.com/oxynote/oxynote/server/core/internal/document/history"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	"github.com/oxynote/oxynote/server/core/pkg/httpserver"
	"github.com/rs/xid"
)

// Handler holds dependencies required for history entry operations.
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

// FetchDocumentHistoryEntry handles the retrieval of one history entry
// of a branch.
func (h *Handler) FetchDocumentHistoryEntry(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	id, err := httpserver.ExtractNamedID(r, "documentId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	branchID, err := httpserver.ExtractNamedID(r, "branchId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	entryID, err := httpserver.ExtractNamedID(r, "historyEntryId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	doc, err := h.db.FetchDocumentByBranchID(r.Context(), branchID, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if doc.ID != id {
		httpserver.RespondError(h.log, w, document.ErrBranchMismatch)
		return
	}

	entry, err := h.db.FetchDocumentBranchHistoryEntry(r.Context(), entryID, branchID, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	httpserver.Respond(h.log, w, entry, http.StatusOK)
}

// DB is an interface that handles communication with the history entry
// database.
//
//go:generate ../../../../../scripts/codegen/mock -t internal DB db
type DB interface {
	// FetchDocumentByBranchID should fetch the document joined against
	// the branch identified by branchID.
	FetchDocumentByBranchID(ctx context.Context, branchID xid.ID, organizationID string) (*document.Document, error)

	// FetchDocumentBranchHistoryEntry should fetch a history entry of the
	// branch.
	FetchDocumentBranchHistoryEntry(
		ctx context.Context,
		id xid.ID,
		branchID xid.ID,
		organizationID string,
	) (*historyCore.Entry, error)
}
