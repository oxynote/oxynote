package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/internal/assistant/tools"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
)

// _documentMIMEType is the media type of a document resource body: the
// JSON the get_document tool produces.
const _documentMIMEType = "application/json"

// _methodListResources is the JSON-RPC method that lists the resources.
const _methodListResources = "resources/list"

// addResources registers the URI template that names the documents and
// answers resources/list with the documents the user can view. Reading a
// resource goes through the same read tool the assistant uses, so the
// body is exactly the shape the model already knows.
func (h *Handler) addResources(srv *mcp.Server, session Session, set *tools.Set) {
	srv.AddResourceTemplate(&mcp.ResourceTemplate{
		Name:        "document-branch",
		Title:       "Oxynote document branch",
		Description: "One branch of an Oxynote document, by document and branch id: its metadata, its branches and its content as XML markup, one element per block.",
		MIMEType:    _documentMIMEType,
		URITemplate: _resourceURITemplate,
	}, h.readDocument(set))

	// the list is answered here instead of registered with AddResource:
	// this runs once the method is known, and AddResource inside the
	// live session would schedule a resources/list_changed notification
	// the client never asked for.
	srv.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method != _methodListResources {
				return next(ctx, method, req)
			}

			var cursor string

			if params, _ := req.GetParams().(*mcp.ListResourcesParams); params != nil {
				cursor = params.Cursor
			}

			return h.listResources(ctx, session, cursor)
		}
	})
}

// listResources lists the documents the user can view, in URI order and
// a page at a time, the way the SDK lists what is registered with it.
// The cursor is the last URI of the previous page.
func (h *Handler) listResources(
	ctx context.Context,
	session Session,
	cursor string,
) (*mcp.ListResourcesResult, error) {
	if _, _, ok := parseResourceURI(cursor); cursor != "" && !ok {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "invalid cursor"}
	}

	res := &mcp.ListResourcesResult{
		// the cache scope the SDK fills in for the lists it builds.
		CacheScope: "public",
		Resources:  []*mcp.Resource{},
	}

	tree, err := h.db.FetchDocumentTree(ctx, session.OrganizationID)
	if err != nil {
		// listing failure degrades the resource list, not the request:
		// tools remain fully usable and the template still resolves
		// direct reads.
		h.log.Error(
			"cannot list documents for resources",
			slog.String("organization_id", session.OrganizationID),
			slog.String("error", err.Error()),
		)

		return res, nil
	}

	roles, err := h.access.FetchDocumentRoles(ctx, session.UserID, session.OrganizationID)
	if err != nil {
		h.log.Error(
			"cannot fetch document roles for resources",
			slog.String("organization_id", session.OrganizationID),
			slog.String("error", err.Error()),
		)

		return res, nil
	}

	// each document the user can view is listed on its default branch,
	// which is what a reader lands on without picking one.
	for _, s := range tree.Descendants() {
		if role, ok := roles[s.ID]; !ok || role == access.RoleHidden {
			continue
		}

		if uri := resourceURI(s.ID, s.DefaultBranchID); uri > cursor {
			res.Resources = append(res.Resources, &mcp.Resource{
				URI:      uri,
				Name:     s.DocumentName,
				MIMEType: _documentMIMEType,
			})
		}
	}

	slices.SortFunc(res.Resources, func(a, b *mcp.Resource) int {
		return strings.Compare(a.URI, b.URI)
	})

	if len(res.Resources) > mcp.DefaultPageSize {
		res.Resources = res.Resources[:mcp.DefaultPageSize]
		res.NextCursor = res.Resources[mcp.DefaultPageSize-1].URI
	}

	return res, nil
}

// readDocument serves a document resource read through the get_document
// tool from the request's own tool set, so organization scoping and
// output shape stay identical to a tool call.
func (h *Handler) readDocument(set *tools.Set) mcp.ResourceHandler {
	return func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		// a resource names a document and one of its branches; anything
		// short of that names nothing.
		id, branchID, ok := parseResourceURI(req.Params.URI)
		if !ok {
			return nil, mcp.ResourceNotFoundError(req.Params.URI)
		}

		raw, err := json.Marshal(map[string]string{"document_id": id.String(), "branch_id": branchID.String()})
		if err != nil {
			// NOCOV: two string fields always marshal.
			return nil, err
		}

		get, ok := set.Entry(tools.NameGetDocument)
		if !ok {
			// NOCOV: every tool set registers get_document.
			return nil, errors.New("get_document tool not registered")
		}

		out, err := get.Tool.Run(ctx, json.RawMessage(raw))
		if err != nil {
			if errutil.IsNotFound(err) || errors.Is(err, tools.ErrUnknownDocument) || errors.Is(err, tools.ErrUnknownBranch) {
				return nil, mcp.ResourceNotFoundError(req.Params.URI)
			}

			// an internal failure must not read as "document does not
			// exist" to the client.
			return nil, err
		}

		return &mcp.ReadResourceResult{
			Contents: []*mcp.ResourceContents{{
				URI:      req.Params.URI,
				MIMEType: _documentMIMEType,
				Text:     out,
			}},
		}, nil
	}
}
