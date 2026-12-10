// Package realtime calls the realtime service that holds the open
// document connections.
package realtime

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"

	"github.com/rs/xid"
)

// Client calls the realtime service's internal endpoints.
type Client struct {
	httpClient *http.Client

	// baseURL is the service root, such as http://auth-realtime:8081.
	baseURL string
}

// NewClient creates a client of the realtime service at baseURL.
func NewClient(httpClient *http.Client, baseURL string) *Client {
	return &Client{
		httpClient: httpClient,
		baseURL:    baseURL,
	}
}

// ResetConnections drops every connection to the given documents and every
// connection of the given users. Each client reconnects, and its access
// is decided again.
func (c *Client) ResetConnections(ctx context.Context, documentIDs []xid.ID, userIDs []string) error {
	endpoint, err := url.JoinPath(c.baseURL, "/api/internal/connections/reset")
	if err != nil {
		return fmt.Errorf("joining the reset url: %w", err)
	}

	body, err := json.Marshal(struct {
		DocumentIDs []xid.ID `json:"documentIds"`
		UserIDs     []string `json:"userIds"`
	}{
		DocumentIDs: documentIDs,
		UserIDs:     userIDs,
	})
	if err != nil {
		// NOCOV: ids and strings always encode.
		return fmt.Errorf("encoding the reset: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		// NOCOV: the URL was just joined, so the only remaining failure is
		// a nil context.
		return fmt.Errorf("building the reset request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("resetting connections: %w", err)
	}

	defer resp.Body.Close() //nolint:errcheck // error provides no meaningful info

	if resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("resetting connections: status %d", resp.StatusCode)
	}

	return nil
}
