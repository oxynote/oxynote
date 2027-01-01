// Package client provides HTTP handlers for the MCP clients a user approved
// and the tools they can be offered.
package client

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/oxynote/oxynote/server/core/internal/assistant/tools"
	"github.com/oxynote/oxynote/server/core/internal/document"
	mcpCore "github.com/oxynote/oxynote/server/core/internal/mcp"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	"github.com/oxynote/oxynote/server/core/pkg/httpserver"
)

// Handler holds dependencies required for MCP client operations.
type Handler struct {
	log *slog.Logger
	db  DB
	man Manager
}

// NewHandler creates a new MCP client handling instance.
func NewHandler(log *slog.Logger, db DB, man Manager) *Handler {
	return &Handler{
		log: log.With("component", "mcp-client-handler"),
		db:  db,
		man: man,
	}
}

// FetchMCPClients handles the retrieval of the MCP clients the session user
// approved.
func (h *Handler) FetchMCPClients(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	clients, err := h.db.FetchMCPClients(r.Context(), session.UserID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	httpserver.Respond(h.log, w, clients, http.StatusOK)
}

// UpdateMCPClient handles a change to the name and permissions of an MCP
// client the session user approved.
func (h *Handler) UpdateMCPClient(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	clientID, err := httpserver.ExtractTextParam(r, "clientId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	var inp mcpCore.UpdateInput

	if err = httpserver.DecodeJSON(r, &inp); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	c, err := h.db.FetchMCPClient(r.Context(), session.UserID, clientID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	nc, err := c.ApplyUpdate(inp)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err = h.db.UpdateMCPClient(r.Context(), session.UserID, nc); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	httpserver.Respond(h.log, w, nil, http.StatusNoContent)
}

// FetchMCPTools handles the retrieval of every tool an MCP client can be
// offered.
func (h *Handler) FetchMCPTools(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	set := h.man.ToolSet(session.ActiveOrganizationID, document.UserActor(session.UserID))
	res := []mcpCore.Tool{}

	for _, e := range set.Entries() {
		if t, offered := mcpCore.NewTool(e.Info); offered {
			res = append(res, t)
		}
	}

	httpserver.Respond(h.log, w, res, http.StatusOK)
}

// Manager builds the tool registry.
//
//go:generate ../../../../../scripts/codegen/mock -t internal Manager
type Manager interface {
	// ToolSet should build the tool registry scoped to the organization
	// and the actor working in it.
	ToolSet(orgID string, actor document.Actor) *tools.Set
}

// DB is an interface that handles communication with the MCP clients
// database.
//
//go:generate ../../../../../scripts/codegen/mock -t internal DB db
type DB interface {
	// FetchMCPClients should retrieve the MCP clients the user approved.
	FetchMCPClients(ctx context.Context, userID string) ([]mcpCore.Client, error)

	// FetchMCPClient should retrieve one MCP client the user approved.
	FetchMCPClient(ctx context.Context, userID, clientID string) (*mcpCore.Client, error)

	// UpdateMCPClient should rewrite the name and permissions of an MCP
	// client the user approved.
	UpdateMCPClient(ctx context.Context, userID string, c mcpCore.Client) error
}
