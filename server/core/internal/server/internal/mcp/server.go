package mcp

import (
	"context"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/oxynote/oxynote/server/core/internal/assistant"
	"github.com/oxynote/oxynote/server/core/internal/document"
	mcpCore "github.com/oxynote/oxynote/server/core/internal/mcp"
)

// server builds the MCP server for one request's identity: the tools
// the client's permissions allow, plus the organization's documents as
// resources. Stateless transport means every request gets a fresh
// build, which keeps the tool list and the resource list in step with
// the permissions and the document tree.
//
// The transport builds the server before it parses the JSON-RPC body,
// so a receiving middleware registers the documents once the method is
// known. Only resources/list fetches the document tree and the roles.
func (h *Handler) server(r *http.Request) *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{
		Name:    "oxynote",
		Title:   "Oxynote",
		Version: h.version,
	}, &mcp.ServerOptions{
		// NOTE: no Logger. A stateless server opens a session for every
		// request, and the SDK logs each one at info level.
		Instructions: assistant.MCPInstructions(),
		// the documents are registered while resources/list is served.
		// Without ListChanged the SDK does not notify the client of it.
		Capabilities: &mcp.ServerCapabilities{
			Resources: &mcp.ResourceCapabilities{},
			// the tools never change once the server is built, but the SDK
			// sets ListChanged by default. A client would then keep a
			// stream open for changes that never come.
			Tools: &mcp.ToolCapabilities{},
		},
		// every list depends on the client and its user.
		SetCacheable: func(_ context.Context, _ mcp.Request, c *mcp.Cacheable) {
			c.CacheScope = "private"
		},
	})

	session, err := sessionFromContext(r.Context())
	if err != nil {
		// NOCOV: the bearer middleware rejects the request before the
		// server is built when no valid token is present.
		h.log.Error("mcp session missing from request context")

		return srv
	}

	set := h.man.ToolSet(session.OrganizationID, document.MCPActor(session.UserID, session.ClientID))

	for _, e := range set.Entries() {
		t, ok := mcpCore.NewTool(e.Info)
		if !ok || !session.Permissions.Allows(t) {
			continue
		}

		// the wire shape is the tool's own description: same name, same
		// prose, same argument schema the assistant's model sees.
		srv.AddTool(&mcp.Tool{
			Name:        string(e.Info.Name),
			Description: e.Info.Description,
			InputSchema: e.Info.Schema(),
			Annotations: annotations(e),
		}, h.toolHandler(e))
	}

	// every client may read documents, so the resources need no check.
	h.addResources(srv, session, set)

	return srv
}
