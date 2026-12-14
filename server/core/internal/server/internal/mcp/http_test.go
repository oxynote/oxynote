package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/jarcoal/httpmock"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/oxynote/oxynote/server/core/internal/assistant/tools"
	toolsMock "github.com/oxynote/oxynote/server/core/internal/assistant/tools/_mock"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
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

// _testResourceURL is the canonical MCP resource URL used across tests.
const _testResourceURL = "http://front.test/core/api/mcp"

// stubSearchQueue satisfies the tools' SearchQueue. Its methods are never
// called.
type stubSearchQueue struct {
	tools.SearchQueue
}

// stubSet builds a real tool set over the given tools DB and access
// mocks, so the bridged tools behave exactly as the assistant's would.
func stubSet(db *toolsMock.DB, am *toolsMock.AccessManager) *tools.Set {
	return tools.New(tools.NewDeps(
		slog.New(slog.DiscardHandler),
		db,
		am,
		&toolsMock.Searcher{},
		stubSearchQueue{},
		nil,
		nil,
		nil,
		nil,
		nil,
		&toolsMock.EditApplier{},
		&toolsMock.ConnectionResetter{},
		nil,
		nil,
		nil,
		nil,
		memkit.NewValueStore[document.RootBlock](time.Hour),
		"org1",
		activity.MCPActor("user1", "client1"),
	))
}

// stubSession answers the session endpoint with a valid session holding
// the given scopes.
func stubSession(t *testing.T, scopes []string) httpmock.Responder {
	t.Helper()

	scopesJSON, err := json.Marshal(scopes)
	require.NoError(t, err)

	return httpmock.NewStringResponder(
		http.StatusOK,
		fmt.Sprintf(
			`{"userId":"user1","organizationId":"org1","clientId":"client1","scopes":%s,"expiresAt":32503680000}`,
			scopesJSON,
		),
	)
}

// prepHandler builds a Handler whose bearer middleware talks to a
// mocked session endpoint answering with the given responder.
func prepHandler(
	t *testing.T,
	session httpmock.Responder,
	man *ManagerMock,
	db *DBMock,
	am *AccessManagerMock,
) *Handler {
	t.Helper()

	client, mt := testutil.MockHTTP()
	mt.RegisterResponder(http.MethodGet, _testSessionURL, session)

	hdl, err := NewHandler(slog.New(slog.DiscardHandler), man, db, am, client, Options{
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
			am := &AccessManagerMock{}

			hdl, err := NewHandler(slog.New(slog.DiscardHandler), man, db, am, http.DefaultClient, c.Options)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				assert.Nil(t, hdl)

				return
			}

			require.NotNil(t, hdl)

			assert.NotNil(t, hdl.log)
			assert.Same(t, man, hdl.man)
			assert.Same(t, db, hdl.db)
			assert.Same(t, am, hdl.access)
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
		BodyRead               bool
	}{
		"Missing bearer token": {
			Session: stubSession(t, []string{ScopeDocumentRead}),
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
		"Successful initialize": {
			Session: stubSession(t, []string{ScopeDocumentRead}),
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
			},
			BodyRead:     true,
			SessionCalls: 1,
			ToolSetCalls: 1,
		},
		"Successful initialize on a loopback listener behind a proxy": {
			Session: stubSession(t, []string{ScopeDocumentRead}),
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
			BodyRead:     true,
			SessionCalls: 1,
			ToolSetCalls: 1,
		},
		// only the resource list reads the document tree.
		"Successful resource list": {
			Session: stubSession(t, []string{ScopeDocumentRead}),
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
			BodyRead:               true,
			SessionCalls:           1,
			ToolSetCalls:           1,
			FetchDocumentTreeCalls: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			man := &ManagerMock{
				ToolSetFunc: func(string, activity.Actor) *tools.Set {
					return stubSet(&toolsMock.DB{}, &toolsMock.AccessManager{})
				},
			}
			db := &DBMock{}

			var sessionCalls atomic.Int32

			hdl := prepHandler(t, func(r *http.Request) (*http.Response, error) {
				sessionCalls.Add(1)

				return c.Session(r)
			}, man, db, &AccessManagerMock{})

			ctx, cancel := context.WithCancel(t.Context())

			body := &readTracker{Reader: strings.NewReader(c.Body)}
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "http://test.com/", body)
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
				assert.Equal(t, activity.MCPActor("user1", "client1"), call.Actor)
			}

			assert.Len(t, db.FetchDocumentTreeCalls(), c.FetchDocumentTreeCalls)

			// a request without a valid token is refused before its body is read.
			assert.Equal(t, c.BodyRead, body.read.Load())
		})
	}
}

// readTracker records whether its reader was read.
type readTracker struct {
	io.Reader

	read atomic.Bool
}

func (r *readTracker) Read(p []byte) (int, error) {
	r.read.Store(true)

	return r.Reader.Read(p)
}

func Test_listsResources(t *testing.T) {
	t.Parallel()

	// the body is past the transport's limit with the method in reach,
	// so only the transport's own refusal answers it.
	large := `{"jsonrpc":"2.0","id":1,"method":"resources/list","params":{"pad":"` +
		strings.Repeat("a", int(mcp.DefaultMaxRequestBodyBytes)) + `"}}`

	cc := map[string]struct {
		Body   io.Reader
		Result bool
		Rest   string
		Err    error
	}{
		"Error returned by the body": {
			Body: iotest.ErrReader(assert.AnError),
			Err:  assert.AnError,
		},
		"Body that is not JSON": {
			Body: strings.NewReader("{"),
			Rest: "{",
		},
		"Tool call": {
			Body: strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{}}`),
			Rest: `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{}}`,
		},
		"Resource list": {
			Body:   strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"resources/list","params":{}}`),
			Result: true,
			Rest:   `{"jsonrpc":"2.0","id":1,"method":"resources/list","params":{}}`,
		},
		"Batch that lists the resources": {
			Body:   strings.NewReader(`[{"jsonrpc":"2.0","id":1,"method":"tools/list"},{"jsonrpc":"2.0","id":2,"method":"resources/list"}]`),
			Result: true,
			Rest:   `[{"jsonrpc":"2.0","id":1,"method":"tools/list"},{"jsonrpc":"2.0","id":2,"method":"resources/list"}]`,
		},
		"Body past the transport limit": {
			Body: strings.NewReader(large),
			Rest: large,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "http://test.com/", c.Body)

			assert.Equal(t, c.Result, listsResources(req))

			// the transport still reads the whole body.
			rest, err := io.ReadAll(req.Body)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Rest, string(rest))
			assert.NoError(t, req.Body.Close())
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
