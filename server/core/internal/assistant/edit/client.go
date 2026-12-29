package edit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/rs/xid"
)

// _maxErrorPreviewBytes caps how much of an error response body is
// surfaced to callers.
const _maxErrorPreviewBytes = 1024

// Result is the outcome of an Apply call. A batch applies whole or not
// at all: Errors is empty only when every operation landed.
type Result struct {
	// Errors holds the operation that failed, if any. The batch stops
	// at the first failure.
	Errors []OpError `json:"errors"`
}

// Client calls the Node hocuspocus service's internal per-branch
// endpoints: batched operations and flushes. The base URL points at the
// Node service (e.g. http://auth-realtime:8081).
type Client struct {
	// httpClient is the underlying HTTP client. Callers should
	// pass one with a reasonable timeout configured.
	httpClient *http.Client

	// baseURL is the Node service root, without a trailing slash.
	baseURL string
}

// NewClient constructs an edit-RPC client. The baseURL must include
// the scheme and host of the Node service; the action path is appended
// per request.
func NewClient(httpClient *http.Client, baseURL string) *Client {
	if httpClient == nil {
		httpClient = http.DefaultClient
	}

	return &Client{
		httpClient: httpClient,
		baseURL:    baseURL,
	}
}

// Apply submits the given operations to the Node service for the
// (documentID, branchID) document and returns the outcome.
//
// A system batch comes from core, not a person, so its persist may reach
// a protected branch. Only core itself passes true, never anything a
// prompt can reach. The actor is who an ordinary batch's edits are
// credited to.
//
// A transport failure is returned as an error. The batch may still have
// been applied, since the response can be lost after Node applies it. An
// operation the service refused comes back in Result.Errors.
func (c *Client) Apply(
	ctx context.Context,
	documentID, branchID xid.ID,
	ops []Operation,
	actor document.Actor,
	system bool,
) (Result, error) {
	if len(ops) == 0 {
		return Result{}, nil
	}

	// an actor leaves its client out of JSON, but the persist of these edits
	// has to name it.
	type clientActor struct {
		document.Actor

		ClientID null.String `json:"clientId"`
	}

	body, err := json.Marshal(struct {
		Operations []Operation `json:"operations"`
		Actor      clientActor `json:"actor"`
		System     bool        `json:"system"`
	}{
		Operations: ops,
		Actor:      clientActor{Actor: actor, ClientID: actor.ClientID},
		System:     system,
	})
	if err != nil {
		return Result{}, fmt.Errorf("marshaling operations: %w", err)
	}

	resp, err := c.post(ctx, branchPath(documentID, branchID, "operations"), body, http.StatusOK)
	if err != nil {
		return Result{}, err
	}
	defer resp.Body.Close() //nolint:errcheck // error provides no meaningful info

	var out Result
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return Result{}, fmt.Errorf("decoding response: %w", err)
	}

	return out, nil
}

// Flush has the Node service store what the editors of the branch hold
// and returns once core has it.
func (c *Client) Flush(ctx context.Context, documentID, branchID xid.ID) error {
	resp, err := c.post(ctx, branchPath(documentID, branchID, "flush"), nil, http.StatusNoContent)
	if err != nil {
		return err
	}

	return resp.Body.Close()
}

// CheckDocuments has the Node service check documents against the editor schema,
// in one request. It returns an error naming the first document the
// schema refuses.
func (c *Client) CheckDocuments(ctx context.Context, docs []document.RootBlock) error {
	body, err := json.Marshal(struct {
		Documents []document.RootBlock `json:"documents"`
	}{Documents: docs})
	if err != nil {
		return fmt.Errorf("marshaling documents: %w", err)
	}

	resp, err := c.post(ctx, "/api/internal/content/check", body, http.StatusOK)
	if err != nil {
		return err
	}
	defer resp.Body.Close() //nolint:errcheck // error provides no meaningful info

	var out struct {
		Errors []struct {
			Index   int    `json:"index"`
			Message string `json:"message"`
		} `json:"errors"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return fmt.Errorf("decoding response: %w", err)
	}

	if len(out.Errors) > 0 {
		return fmt.Errorf("document %d does not fit the schema: %s", out.Errors[0].Index, out.Errors[0].Message)
	}

	return nil
}

// post sends a JSON body to path on the Node service and returns the
// response when its status is want. Any other status is an error that
// shows the start of the response body. The caller closes the body.
func (c *Client) post(ctx context.Context, path string, body []byte, want int) (*http.Response, error) {
	endpoint, err := url.Parse(c.baseURL)
	if err != nil {
		return nil, fmt.Errorf("parsing base url: %w", err)
	}

	endpoint.Path = path

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		// NOCOV: the URL was just parsed, so the only remaining failure
		// is a nil context.
		return nil, fmt.Errorf("building request: %w", err)
	}

	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("posting to %s: %w", path, err)
	}

	if resp.StatusCode == want {
		return resp, nil
	}

	defer resp.Body.Close() //nolint:errcheck // error provides no meaningful info

	preview, err := io.ReadAll(io.LimitReader(resp.Body, _maxErrorPreviewBytes))
	if err != nil {
		return nil, fmt.Errorf("node %s: status %d: reading response body: %w", path, resp.StatusCode, err)
	}

	return nil, fmt.Errorf("node %s: status %d: %s", path, resp.StatusCode, string(preview))
}

// branchPath returns the path of a per-branch action on the Node service.
func branchPath(documentID, branchID xid.ID, action string) string {
	return fmt.Sprintf("/api/internal/documents/%s/branches/%s/%s", documentID, branchID, action)
}
