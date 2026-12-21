package mcp

import (
	"context"
	"net/http"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/oxynote/oxynote/server/core/internal/assistant"
	"github.com/oxynote/oxynote/server/core/internal/assistant/tools"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
)

// server builds the MCP server for one request's identity: the tools
// the token's scopes allow, plus the organization's documents as
// resources. Stateless transport means every request gets a fresh
// build, which keeps the tool list and the resource list in step with
// the token and the document tree.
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
		// every list depends on the token.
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

	set := h.man.ToolSet(session.OrganizationID, activity.MCPActor(session.UserID, session.ClientID))

	for _, e := range set.Entries() {
		// a tool no scope grants is not offered: an internal one addresses
		// conversation state this surface has none of, and the rest answer
		// to the scope their access maps onto.
		scope, ok := toolScope(e.Info.Traits)
		if !ok || !slices.Contains(session.Scopes, scope) {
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

	if slices.Contains(session.Scopes, ScopeDocumentRead) {
		h.addResources(srv, session, set)
	}

	return srv
}

// toolScope returns the OAuth scope a token needs to be offered a tool
// with the given traits. An internal tool answers to no scope: it
// addresses conversation state only the assistant has.
func toolScope(tr tools.Traits) (string, bool) {
	switch {
	case tr.Internal:
		return "", false
	case tr.DataSource:
		return ScopeDataSourceRead, true
	case tr.Write:
		return ScopeDocumentWrite, true
	default:
		return ScopeDocumentRead, true
	}
}
