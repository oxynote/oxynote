package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jarcoal/httpmock"
	"github.com/oxynote/oxynote/server/core/internal/assistant/tools"
	toolsMock "github.com/oxynote/oxynote/server/core/internal/assistant/tools/_mock"
	"github.com/oxynote/oxynote/server/core/internal/document"
	mcpCore "github.com/oxynote/oxynote/server/core/internal/mcp"
	"github.com/oxynote/oxynote/server/core/pkg/memkit"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m, testutil.IgnoreBleveWorkers())
}

// _testSessionURL is the internal MCP session endpoint the mocked
// transport answers for.
const _testSessionURL = "http://auth.test/api/internal/mcp/session"

// _readPermissions lets a client read everything but data sources.
var _readPermissions = mcpCore.Permissions{
	Documents:   mcpCore.AccessRead,
	Tags:        mcpCore.AccessRead,
	Variables:   mcpCore.AccessRead,
	Hooks:       mcpCore.AccessRead,
	DataSources: mcpCore.AccessOff,
}

// _testResourceURL is the canonical MCP resource URL used across tests.
const _testResourceURL = "http://front.test/core/api/mcp"

// stubSet builds a real tool set over the given tools DB and access
// mocks, so the bridged tools behave exactly as the assistant's would.
func stubSet(db *toolsMock.DB) *tools.Set {
	return tools.New(tools.NewDeps(
		slog.New(slog.DiscardHandler),
		db,
		&toolsMock.Searcher{},
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		&toolsMock.EditApplier{},
		nil,
		nil,
		nil,
		memkit.NewValueStore[document.RootBlock](time.Hour),
		"org1",
		document.MCPActor("user1", "client1"),
	))
}

// stubSession answers the session endpoint with a valid session. Its scopes
// allow nothing, since only the client's permissions count.
func stubSession() httpmock.Responder {
	return httpmock.NewStringResponder(
		http.StatusOK,
		`{"userId":"user1","organizationId":"org1","clientId":"client1","scopes":[],"expiresAt":32503680000}`,
	)
}

// prepHandler builds a Handler whose bearer middleware talks to a
// mocked session endpoint answering with the given responder. Unless the
// database mock says otherwise, the client is approved.
func prepHandler(
	t *testing.T,
	session httpmock.Responder,
	man *ManagerMock,
	db *DBMock,
) *Handler {
	t.Helper()

	if db.FetchMCPClientFunc == nil {
		db.FetchMCPClientFunc = func(context.Context, string, string) (*mcpCore.Client, error) {
			return &mcpCore.Client{Permissions: _readPermissions}, nil
		}
	}

	client, mt := testutil.MockHTTP()
	mt.RegisterResponder(http.MethodGet, _testSessionURL, session)

	hdl, err := NewHandler(slog.New(slog.DiscardHandler), man, db, client, Options{
		SessionURL:  _testSessionURL,
		ResourceURL: _testResourceURL,
	})
	require.NoError(t, err)

	return hdl
}

// rpc posts one JSON-RPC message to the handler with a bearer token and
// returns the HTTP status plus the decoded JSON-RPC response payload
// pulled out of the SSE stream (nil when the response carried no data).
func rpc(t *testing.T, hdl http.Handler, body string) (int, map[string]any) {
	t.Helper()

	ctx, cancel := context.WithCancel(t.Context())

	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "http://test.com/", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer tok")

	rec := httptest.NewRecorder()
	hdl.ServeHTTP(rec, req)

	// the SDK's stream keep-alive goroutine ends with the request context.
	// net/http cancels it once ServeHTTP returns, but httptest never does.
	cancel()

	return rec.Code, ssePayload(t, rec.Body.String())
}

// ssePayload decodes the first JSON-RPC message of an SSE stream, or
// returns nil when the stream carried no data.
func ssePayload(t *testing.T, body string) map[string]any {
	t.Helper()

	for line := range strings.SplitSeq(body, "\n") {
		data, ok := strings.CutPrefix(line, "data: ")
		if !ok {
			continue
		}

		var payload map[string]any

		require.NoError(t, json.Unmarshal([]byte(data), &payload))

		return payload
	}

	return nil
}

func Test_Options_Validate(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Options Options
		Err     error
	}{
		"Missing session url": {
			Err: errors.New("missing mcp session url"),
		},
		"Missing resource url": {
			Options: Options{SessionURL: _testSessionURL},
			Err:     errors.New("missing mcp resource url"),
		},
		"Valid options": {
			Options: Options{SessionURL: _testSessionURL, ResourceURL: _testResourceURL, Version: "0.11.0"},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Options.Validate())
		})
	}
}

func Test_Options_Enabled(t *testing.T) {
	t.Parallel()

	assert.False(t, Options{SessionURL: _testSessionURL}.Enabled())
	assert.True(t, Options{ResourceURL: _testResourceURL}.Enabled())
}

func Test_NewHandler(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Options Options
		Err     error
	}{
		"Invalid options": {
			Err: errors.New("missing mcp session url"),
		},
		"Underivable metadata url": {
			Options: Options{SessionURL: _testSessionURL, ResourceURL: "://bad"},
			Err: fmt.Errorf(
				"deriving resource metadata url: %w",
				&url.Error{Op: "parse", URL: "://bad", Err: errors.New("missing protocol scheme")},
			),
		},
		"Successful creation": {
			Options: Options{SessionURL: _testSessionURL, ResourceURL: _testResourceURL},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			man := &ManagerMock{}
			db := &DBMock{}

			hdl, err := NewHandler(slog.New(slog.DiscardHandler), man, db, http.DefaultClient, c.Options)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				assert.Nil(t, hdl)

				return
			}

			require.NotNil(t, hdl)

			assert.NotNil(t, hdl.log)
			assert.Same(t, man, hdl.man)
			assert.Same(t, db, hdl.db)
			assert.NotNil(t, hdl.handler)
			assert.Equal(t, c.Options.Version, hdl.version)
		})
	}
}

func Test_Handler_ServeHTTP(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Session                httpmock.Responder
		Header                 http.Header
		Body                   string
		LocalAddr              net.Addr
		Code                   int
		Check                  func(t *testing.T, rec *httptest.ResponseRecorder)
		SessionCalls           int
		ToolSetCalls           int
		FetchDocumentTreeCalls int
		FetchAccessIndexCalls  int
	}{
		"Missing bearer token": {
			Session: stubSession(),
			Body:    "{}",
			Code:    http.StatusUnauthorized,
			Check: func(t *testing.T, rec *httptest.ResponseRecorder) {
				t.Helper()

				assert.Contains(
					t,
					rec.Header().Get("WWW-Authenticate"),
					`resource_metadata="http://front.test/.well-known/oauth-protected-resource/core/api/mcp"`,
				)
			},
		},
		"Rejected bearer token": {
			Session: httpmock.NewStringResponder(http.StatusUnauthorized, ""),
			Header:  http.Header{"Authorization": {"Bearer tok"}},
			Body:    "{}",
			Code:    http.StatusUnauthorized,
			Check: func(t *testing.T, rec *httptest.ResponseRecorder) {
				t.Helper()

				assert.Contains(t, rec.Header().Get("WWW-Authenticate"), "resource_metadata")
			},
			SessionCalls: 1,
		},
		// the resource list answers only a caller with a valid token.
		"Resource list without a bearer token": {
			Session: stubSession(),
			Header: http.Header{
				"Content-Type": {"application/json"},
				"Accept":       {"application/json, text/event-stream"},
			},
			Body: `{"jsonrpc":"2.0","id":1,"method":"resources/list","params":{}}`,
			Code: http.StatusUnauthorized,
			Check: func(t *testing.T, rec *httptest.ResponseRecorder) {
				t.Helper()

				assert.NotContains(t, rec.Body.String(), "resources")
			},
		},
		"Resource list with a rejected bearer token": {
			Session: httpmock.NewStringResponder(http.StatusUnauthorized, ""),
			Header: http.Header{
				"Content-Type":  {"application/json"},
				"Accept":        {"application/json, text/event-stream"},
				"Authorization": {"Bearer tok"},
			},
			Body: `{"jsonrpc":"2.0","id":1,"method":"resources/list","params":{}}`,
			Code: http.StatusUnauthorized,
			Check: func(t *testing.T, rec *httptest.ResponseRecorder) {
				t.Helper()

				assert.NotContains(t, rec.Body.String(), "resources")
			},
			SessionCalls: 1,
		},
		"Successful initialize": {
			Session: stubSession(),
			Header: http.Header{
				"Content-Type":  {"application/json"},
				"Accept":        {"application/json, text/event-stream"},
				"Authorization": {"Bearer tok"},
			},
			Body: `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`,
			Code: http.StatusOK,
			Check: func(t *testing.T, rec *httptest.ResponseRecorder) {
				t.Helper()

				payload := ssePayload(t, rec.Body.String())
				require.NotNil(t, payload)

				result, ok := payload["result"].(map[string]any)
				require.True(t, ok, "payload: %v", payload)

				info, ok := result["serverInfo"].(map[string]any)
				require.True(t, ok)
				assert.Equal(t, "oxynote", info["name"])

				// the instructions are how a connecting agent learns what it is
				// working with; an initialize without them leaves the client
				// with bare tool descriptions.
				instructions, ok := result["instructions"].(string)
				require.True(t, ok, "instructions: %v", result["instructions"])
				assert.Contains(t, instructions, "Oxynote")
				assert.Contains(t, instructions, "## Content")

				capabilities, ok := result["capabilities"].(map[string]any)
				require.True(t, ok)
				assert.Equal(t, map[string]any{}, capabilities["resources"])
				assert.Equal(t, map[string]any{}, capabilities["tools"])
			},
			SessionCalls: 1,
			ToolSetCalls: 1,
		},
		"Successful initialize on a loopback listener behind a proxy": {
			Session: stubSession(),
			Header: http.Header{
				"Content-Type":  {"application/json"},
				"Accept":        {"application/json, text/event-stream"},
				"Authorization": {"Bearer tok"},
			},
			Body:      `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`,
			LocalAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 8180},
			Code:      http.StatusOK,
			Check: func(t *testing.T, rec *httptest.ResponseRecorder) {
				t.Helper()

				payload := ssePayload(t, rec.Body.String())
				require.NotNil(t, payload)

				result, ok := payload["result"].(map[string]any)
				require.True(t, ok, "payload: %v", payload)

				info, ok := result["serverInfo"].(map[string]any)
				require.True(t, ok)
				assert.Equal(t, "oxynote", info["name"])
			},
			SessionCalls: 1,
			ToolSetCalls: 1,
		},
		// only the resource list reads the document tree.
		"Successful resource list": {
			Session: stubSession(),
			Header: http.Header{
				"Content-Type":  {"application/json"},
				"Accept":        {"application/json, text/event-stream"},
				"Authorization": {"Bearer tok"},
			},
			Body: `{"jsonrpc":"2.0","id":1,"method":"resources/list","params":{}}`,
			Code: http.StatusOK,
			Check: func(t *testing.T, rec *httptest.ResponseRecorder) {
				t.Helper()

				payload := ssePayload(t, rec.Body.String())
				require.NotNil(t, payload)

				result, ok := payload["result"].(map[string]any)
				require.True(t, ok, "payload: %v", payload)
				assert.Contains(t, result, "resources")
			},
			SessionCalls:           1,
			ToolSetCalls:           1,
			FetchDocumentTreeCalls: 1,
			FetchAccessIndexCalls:  1,
		},
		"Successful tool list": {
			Session: stubSession(),
			Header: http.Header{
				"Content-Type":  {"application/json"},
				"Accept":        {"application/json, text/event-stream"},
				"Authorization": {"Bearer tok"},
			},
			Body: `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`,
			Code: http.StatusOK,
			Check: func(t *testing.T, rec *httptest.ResponseRecorder) {
				t.Helper()

				payload := ssePayload(t, rec.Body.String())
				require.NotNil(t, payload)

				result, ok := payload["result"].(map[string]any)
				require.True(t, ok, "payload: %v", payload)
				assert.Contains(t, result, "tools")
			},
			SessionCalls: 1,
			ToolSetCalls: 1,
		},
		// the server announces no list changes, so the stream ends at once.
		"Successful subscription to list changes": {
			Session: stubSession(),
			Header: http.Header{
				"Content-Type":         {"application/json"},
				"Accept":               {"application/json, text/event-stream"},
				"Authorization":        {"Bearer tok"},
				"Mcp-Protocol-Version": {"2026-07-28"},
				"Mcp-Method":           {"subscriptions/listen"},
			},
			Body: `{"jsonrpc":"2.0","id":1,"method":"subscriptions/listen","params":{"notifications":{"toolsListChanged":true,"resourcesListChanged":true},"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientInfo":{"name":"test","version":"1"},"io.modelcontextprotocol/clientCapabilities":{}}}}`,
			Code: http.StatusOK,
			Check: func(t *testing.T, rec *httptest.ResponseRecorder) {
				t.Helper()

				payload := ssePayload(t, rec.Body.String())
				require.NotNil(t, payload)

				params, ok := payload["params"].(map[string]any)
				require.True(t, ok, "payload: %v", payload)
				assert.Equal(t, map[string]any{}, params["notifications"])

				assert.Contains(t, rec.Body.String(), `"result":`)
			},
			SessionCalls: 1,
			ToolSetCalls: 1,
		},
		// the template is registered on every request and lists without
		// the document tree.
		"Successful resource template list": {
			Session: stubSession(),
			Header: http.Header{
				"Content-Type":  {"application/json"},
				"Accept":        {"application/json, text/event-stream"},
				"Authorization": {"Bearer tok"},
			},
			Body: `{"jsonrpc":"2.0","id":1,"method":"resources/templates/list","params":{}}`,
			Code: http.StatusOK,
			Check: func(t *testing.T, rec *httptest.ResponseRecorder) {
				t.Helper()

				payload := ssePayload(t, rec.Body.String())
				require.NotNil(t, payload)

				result, ok := payload["result"].(map[string]any)
				require.True(t, ok, "payload: %v", payload)

				templates, ok := result["resourceTemplates"].([]any)
				require.True(t, ok, "result: %v", result)
				require.Len(t, templates, 1)

				template, ok := templates[0].(map[string]any)
				require.True(t, ok)
				assert.Equal(t, _resourceURITemplate, template["uriTemplate"])
			},
			SessionCalls: 1,
			ToolSetCalls: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			man := &ManagerMock{
				ToolSetFunc: func(string, document.Actor) *tools.Set {
					return stubSet(&toolsMock.DB{})
				},
			}
			db := &DBMock{}

			var sessionCalls atomic.Int32

			hdl := prepHandler(t, func(r *http.Request) (*http.Response, error) {
				sessionCalls.Add(1)

				return c.Session(r)
			}, man, db)

			// a stream that stays open fails its case instead of hanging.
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)

			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "http://test.com/", strings.NewReader(c.Body))
			maps.Copy(req.Header, c.Header)

			if c.LocalAddr != nil {
				req = req.WithContext(context.WithValue(req.Context(), http.LocalAddrContextKey, c.LocalAddr))
			}

			rec := httptest.NewRecorder()
			hdl.ServeHTTP(rec, req)
			cancel()

			require.Equal(t, c.Code, rec.Code)
			c.Check(t, rec)

			assert.EqualValues(t, c.SessionCalls, sessionCalls.Load())

			toolSetCalls := man.ToolSetCalls()
			require.Len(t, toolSetCalls, c.ToolSetCalls)

			for _, call := range toolSetCalls {
				assert.Equal(t, "org1", call.OrgID)
				assert.Equal(t, document.MCPActor("user1", "client1"), call.Actor)
			}

			assert.Len(t, db.FetchDocumentTreeCalls(), c.FetchDocumentTreeCalls)
			assert.Len(t, db.FetchAccessIndexCalls(), c.FetchAccessIndexCalls)
		})
	}
}

func Test_resourceMetadataURL(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Resource string
		Result   string
		Err      error
	}{
		"Malformed url": {
			Resource: "://bad",
			Err:      assert.AnError,
		},
		"Relative url": {
			Resource: "/core/api/mcp",
			Err:      assert.AnError,
		},
		"Resource with a path": {
			Resource: "http://front.test/core/api/mcp",
			Result:   "http://front.test/.well-known/oauth-protected-resource/core/api/mcp",
		},
		"Resource at the origin root": {
			Resource: "http://front.test",
			Result:   "http://front.test/.well-known/oauth-protected-resource",
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			got, err := resourceMetadataURL(c.Resource)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, got)
		})
	}
}
