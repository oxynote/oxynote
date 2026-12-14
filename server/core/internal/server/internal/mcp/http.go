// Package mcp serves the Model Context Protocol surface: the
// assistant's tools and the organization's documents over streamable
// HTTP, authenticated with OAuth bearer tokens instead of cookie
// sessions.
package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"

	sdkauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/internal/assistant/tools"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	"github.com/rs/xid"
)

// OAuth scopes the MCP surface understands. auth-realtime advertises
// the same three values in its authorization-server metadata.
const (
	// ScopeDocumentRead grants the document read tools and all resource
	// reads.
	ScopeDocumentRead = "documents:read"

	// ScopeDocumentWrite grants the document write tools.
	ScopeDocumentWrite = "documents:write"

	// ScopeDataSourceRead grants the data-source tools. Reading an
	// organisation's documents and querying the databases and metric
	// stores it connects to are different permissions, so they are
	// different grants.
	ScopeDataSourceRead = "data-sources:read"
)

// _methodListResources is the JSON-RPC method that lists the resources.
const _methodListResources = "resources/list"

// _contextKeyListsResources keys whether the request body asks for the
// resource list.
const _contextKeyListsResources contextKey = iota

// contextKey keys the values this package stores on a request context.
type contextKey int

// Options configures the MCP surface.
type Options struct {
	// SessionURL is the full URL of auth-realtime's internal MCP
	// session endpoint used to validate bearer tokens.
	SessionURL string

	// ResourceURL is the canonical public URL of this MCP server
	// (RFC 8707). The RFC 9728 metadata URL advertised in
	// WWW-Authenticate challenges is derived from it. Empty turns the
	// MCP surface off.
	ResourceURL string

	// Version specifies the version reported to MCP clients.
	Version string
}

// Enabled reports whether the MCP surface is served.
func (o Options) Enabled() bool {
	return o.ResourceURL != ""
}

// Validate checks whether the options are valid.
func (o Options) Validate() error {
	if o.SessionURL == "" {
		return errors.New("missing mcp session url")
	}

	if o.ResourceURL == "" {
		return errors.New("missing mcp resource url")
	}

	return nil
}

// Handler serves the MCP endpoint.
type Handler struct {
	log     *slog.Logger
	man     Manager
	db      DB
	access  AccessManager
	handler http.Handler
	version string
}

// NewHandler creates a fresh instance of Handler.
func NewHandler(
	log *slog.Logger,
	man Manager,
	db DB,
	accessMan AccessManager,
	client *http.Client,
	opts Options,
) (*Handler, error) {
	if err := opts.Validate(); err != nil {
		return nil, err
	}

	metadataURL, err := resourceMetadataURL(opts.ResourceURL)
	if err != nil {
		return nil, fmt.Errorf("deriving resource metadata url: %w", err)
	}

	h := &Handler{
		log:     log.With("component", "mcp-handler"),
		man:     man,
		db:      db,
		access:  accessMan,
		version: opts.Version,
	}

	streamable := mcp.NewStreamableHTTPHandler(
		func(r *http.Request) *mcp.Server {
			return h.server(r)
		},
		&mcp.StreamableHTTPOptions{
			Stateless:                  true,
			Logger:                     h.log,
			DisableLocalhostProtection: true,
		},
	)

	h.handler = sdkauth.RequireBearerToken(
		newVerifier(client, opts.SessionURL),
		&sdkauth.RequireBearerTokenOptions{
			ResourceMetadataURL: metadataURL,
		},
	)(peekListsResources(streamable))

	return h, nil
}

// ServeHTTP serves the MCP surface: bearer validation first, then the
// streamable HTTP transport.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.handler.ServeHTTP(w, r)
}

// peekListsResources tells the server whether the request lists the
// resources. The transport builds the server before it reads the body,
// so the body is peeked here, after bearer validation.
func peekListsResources(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), _contextKeyListsResources, listsResources(r))

		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// listsResources reports whether the JSON-RPC body, a message or a
// batch, asks for the resource list. It reads no more than the
// transport accepts and puts back what it read, so the transport still
// gets the whole body and still refuses one that is too large.
func listsResources(r *http.Request) bool {
	body, err := io.ReadAll(io.LimitReader(r.Body, mcp.DefaultMaxRequestBodyBytes))

	r.Body = struct {
		io.Reader
		io.Closer
	}{
		Reader: io.MultiReader(bytes.NewReader(body), r.Body),
		Closer: r.Body,
	}

	if err != nil {
		return false
	}

	type message struct {
		Method string `json:"method"`
	}

	var batch []message

	if trimmed := bytes.TrimSpace(body); len(trimmed) > 0 && trimmed[0] == '[' {
		if err = json.Unmarshal(body, &batch); err != nil {
			return false
		}
	} else {
		var msg message

		if err = json.Unmarshal(body, &msg); err != nil {
			return false
		}

		batch = []message{msg}
	}

	return slices.ContainsFunc(batch, func(m message) bool {
		return m.Method == _methodListResources
	})
}

// resourceMetadataURL derives the RFC 9728 protected-resource metadata
// URL for the given resource: the well-known prefix is inserted between
// the origin and the resource's path.
func resourceMetadataURL(resource string) (string, error) {
	u, err := url.Parse(resource)
	if err != nil {
		return "", err
	}

	if u.Scheme == "" || u.Host == "" {
		return "", errors.New("resource url must be absolute")
	}

	u.Path = "/.well-known/oauth-protected-resource" + u.Path

	return u.String(), nil
}

// Manager builds per-identity tool registries. The assistant's Manager
// satisfies it.
//
//go:generate ../../../../scripts/codegen/mock -t internal Manager
type Manager interface {
	// ToolSet should build the tool registry scoped to the organization
	// and the actor working in it.
	ToolSet(orgID string, actor activity.Actor) *tools.Set
}

// AccessManager reads which documents the user can view.
//
//go:generate ../../../../scripts/codegen/mock -t internal AccessManager access_manager
type AccessManager interface {
	// FetchDocumentRoles should return the role of every document a
	// member is shown.
	FetchDocumentRoles(ctx context.Context, userID, organizationID string) (map[xid.ID]access.Role, error)
}

// DB is the persistence surface the MCP resources require. The db
// package's agent satisfies it.
//
//go:generate ../../../../scripts/codegen/mock -t internal DB db
type DB interface {
	// FetchDocumentTree should return all documents for the org as a
	// nested summary tree. Used to list document resources.
	FetchDocumentTree(ctx context.Context, organizationID string) (document.Summaries, error)
}
