package demologs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// ErrNotFound is returned when the store does not know what was asked for.
var ErrNotFound = errors.New("not found")

// Client sends requests to the HTTP API of a store.
type Client struct {
	// http sends the requests.
	http *http.Client

	// url addresses the store.
	url string
}

// NewClient creates a fresh instance of Client.
func NewClient(httpClient *http.Client, url string) *Client {
	return &Client{
		http: httpClient,
		url:  strings.TrimRight(url, "/"),
	}
}

// Get returns the response body of a GET request.
func (c *Client) Get(ctx context.Context, path string) ([]byte, error) {
	return c.Send(ctx, http.MethodGet, path, "application/json", nil)
}

// Send sends a request and returns the response body.
func (c *Client) Send(ctx context.Context, method, path, contentType string, body io.Reader) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.url+path, body)
	if err != nil {
		return nil, fmt.Errorf("creating request: %w", err)
	}

	// OpenSearch refuses an empty content type, even without a body.
	req.Header.Set("Content-Type", contentType)

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("sending request: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck // error provides no meaningful info

	res, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("reading response: %w", err)
	}

	switch resp.StatusCode {
	case http.StatusOK, http.StatusCreated, http.StatusNoContent:
		return res, nil
	case http.StatusNotFound:
		return nil, ErrNotFound
	default:
		return nil, fmt.Errorf("unexpected status %d: %s", resp.StatusCode, res)
	}
}
