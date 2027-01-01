package mcp

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jarcoal/httpmock"
	sdkauth "github.com/modelcontextprotocol/go-sdk/auth"
	mcpCore "github.com/oxynote/oxynote/server/core/internal/mcp"
	"github.com/oxynote/oxynote/server/core/pkg/httpserver"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// _stubSessionJSON is a full internal-endpoint payload for the
// success paths.
const _stubSessionJSON = `{
	"userId": "user1",
	"organizationId": "org1",
	"role": " Member ",
	"clientId": "client1",
	"scopes": ["documents:read", "documents:write"],
	"expiresAt": 1755772800
}`

func Test_newVerifier(t *testing.T) {
	t.Parallel()

	permissions := mcpCore.Permissions{
		Documents:   mcpCore.AccessWrite,
		Tags:        mcpCore.AccessRead,
		Variables:   mcpCore.AccessRead,
		Hooks:       mcpCore.AccessRead,
		DataSources: mcpCore.AccessOff,
	}

	stubDB := func(fetchErr, markErr error) *DBMock {
		return &DBMock{
			FetchMCPClientFunc: func(context.Context, string, string) (*mcpCore.Client, error) {
				if fetchErr != nil {
					return nil, fetchErr
				}

				return &mcpCore.Client{Permissions: permissions}, nil
			},
			MarkMCPClientUsedFunc: func(context.Context, string, string, time.Time) error {
				return markErr
			},
		}
	}

	cc := map[string]struct {
		DB         *DBMock
		Resp       httpmock.Responder
		FetchCalls int
		MarkCalls  int
		Log        string
		Err        error
	}{
		"Error returned by fetchSession": {
			DB:   stubDB(nil, nil),
			Resp: httpmock.NewStringResponder(http.StatusUnauthorized, ""),
			Err:  fmt.Errorf("%w: rejected by auth service", sdkauth.ErrInvalidToken),
		},
		"Client is not approved": {
			DB:         stubDB(sql.ErrNoRows, nil),
			Resp:       httpmock.NewStringResponder(http.StatusOK, _stubSessionJSON),
			FetchCalls: 1,
			Err:        fmt.Errorf("%w: client not approved", sdkauth.ErrInvalidToken),
		},
		"Error returned by DB.FetchMCPClient": {
			DB:         stubDB(assert.AnError, nil),
			Resp:       httpmock.NewStringResponder(http.StatusOK, _stubSessionJSON),
			FetchCalls: 1,
			Log:        "cannot fetch mcp client",
			Err:        errors.New("internal error"),
		},
		"Error returned by DB.MarkMCPClientUsed": {
			DB:         stubDB(nil, assert.AnError),
			Resp:       httpmock.NewStringResponder(http.StatusOK, _stubSessionJSON),
			FetchCalls: 1,
			MarkCalls:  1,
			Log:        "cannot mark mcp client as used",
		},
		"Successful verification": {
			DB:         stubDB(nil, nil),
			Resp:       httpmock.NewStringResponder(http.StatusOK, _stubSessionJSON),
			FetchCalls: 1,
			MarkCalls:  1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			client, mt := testutil.MockHTTP()
			mt.RegisterResponder(http.MethodGet, _testSessionURL, c.Resp)

			var logs bytes.Buffer

			verifier := newVerifier(slog.New(slog.NewTextHandler(&logs, nil)), c.DB, client, _testSessionURL)

			info, err := verifier(t.Context(), "tok", nil)
			testutil.AssertEqualError(t, c.Err, err)

			if c.Log == "" {
				assert.Empty(t, logs.String())
			} else {
				assert.Contains(t, logs.String(), c.Log)
			}

			fetchCalls := c.DB.FetchMCPClientCalls()
			require.Len(t, fetchCalls, c.FetchCalls)

			for _, call := range fetchCalls {
				assert.Equal(t, "user1", call.UserID)
				assert.Equal(t, "client1", call.ClientID)
			}

			markCalls := c.DB.MarkMCPClientUsedCalls()
			require.Len(t, markCalls, c.MarkCalls)

			for _, call := range markCalls {
				assert.Equal(t, "user1", call.UserID)
				assert.Equal(t, "client1", call.ClientID)
				assert.WithinDuration(t, time.Now(), call.UsedAt, time.Minute)
			}

			if err != nil {
				assert.Nil(t, info)
				return
			}

			require.NotNil(t, info)
			assert.Equal(t, []string{"documents:read", "documents:write"}, info.Scopes)
			assert.Equal(t, time.Unix(1755772800, 0), info.Expiration)
			assert.Equal(t, "user1", info.UserID)
			assert.Equal(t, Session{
				UserID:         "user1",
				OrganizationID: "org1",
				ClientID:       "client1",
				Scopes:         []string{"documents:read", "documents:write"},
				ExpiresAt:      1755772800,
				Permissions:    permissions,
			}, info.Extra[_sessionExtraKey])
		})
	}
}

func Test_reportError(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer

	log := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

	reportError(log, fmt.Errorf("querying: %w", context.Canceled), "cannot query")
	assert.Contains(t, logs.String(), "level=DEBUG")
	assert.NotContains(t, logs.String(), "cannot query")

	logs.Reset()
	reportError(log, assert.AnError, "cannot query")
	assert.Contains(t, logs.String(), "level=ERROR")
	assert.Contains(t, logs.String(), "cannot query")
}

func Test_sessionFromContext(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Context context.Context //nolint:containedctx // table input
		Info    *sdkauth.TokenInfo
		Result  Session
		Err     error
	}{
		"No token info in context": {
			Context: t.Context(),
			Err:     httpserver.ErrNotAuthenticated,
		},
		"Token info without an mcp session": {
			Info: &sdkauth.TokenInfo{
				Expiration: time.Now().Add(time.Hour),
			},
			Err: httpserver.ErrNotAuthenticated,
		},
		"Session present": {
			Info: &sdkauth.TokenInfo{
				Expiration: time.Now().Add(time.Hour),
				Extra: map[string]any{
					_sessionExtraKey: Session{
						UserID:         "user1",
						OrganizationID: "org1",
					},
				},
			},
			Result: Session{
				UserID:         "user1",
				OrganizationID: "org1",
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var (
				session Session
				err     error
			)

			if c.Context != nil {
				session, err = sessionFromContext(c.Context)
			} else {
				// the go-sdk bearer middleware is the only writer of its
				// private context key, so the token info goes in through it.
				mw := sdkauth.RequireBearerToken(
					func(context.Context, string, *http.Request) (*sdkauth.TokenInfo, error) {
						return c.Info, nil
					},
					nil,
				)

				hdl := mw(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
					session, err = sessionFromContext(r.Context())
				}))

				req := httptest.NewRequest(http.MethodPost, "http://test.com/", http.NoBody)
				req.Header.Set("Authorization", "Bearer tok")

				hdl.ServeHTTP(httptest.NewRecorder(), req)
			}

			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, session)
		})
	}
}

func Test_fetchSession(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		URL    string
		Resp   httpmock.Responder
		Result Session
		Err    error
	}{
		"Error building the request": {
			URL: "://bad",
			Err: assert.AnError,
		},
		"Error returned by client.Do": {
			URL: _testSessionURL,
			Resp: httpmock.NewErrorResponder(
				assert.AnError,
			),
			Err: assert.AnError,
		},
		"Unauthorized response": {
			URL:  _testSessionURL,
			Resp: httpmock.NewStringResponder(http.StatusUnauthorized, ""),
			Err:  fmt.Errorf("%w: rejected by auth service", sdkauth.ErrInvalidToken),
		},
		"Unexpected status": {
			URL:  _testSessionURL,
			Resp: httpmock.NewStringResponder(http.StatusInternalServerError, ""),
			Err:  fmt.Errorf("mcp session endpoint returned status %d", http.StatusInternalServerError),
		},
		"Malformed JSON": {
			URL:  _testSessionURL,
			Resp: httpmock.NewStringResponder(http.StatusOK, "{"),
			Err:  assert.AnError,
		},
		"Incomplete session payload": {
			URL:  _testSessionURL,
			Resp: httpmock.NewStringResponder(http.StatusOK, `{"userId":"user1"}`),
			Err:  fmt.Errorf("%w: incomplete session payload", sdkauth.ErrInvalidToken),
		},
		"Successful validation": {
			URL: _testSessionURL,
			Resp: func(req *http.Request) (*http.Response, error) {
				if req.Header.Get("Authorization") != "Bearer tok" {
					return httpmock.NewStringResponse(http.StatusBadRequest, ""), nil
				}

				return httpmock.NewStringResponse(http.StatusOK, _stubSessionJSON), nil
			},
			Result: Session{
				UserID:         "user1",
				OrganizationID: "org1",
				ClientID:       "client1",
				Scopes:         []string{"documents:read", "documents:write"},
				ExpiresAt:      1755772800,
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			client, mt := testutil.MockHTTP()

			if c.Resp != nil {
				mt.RegisterResponder(http.MethodGet, c.URL, c.Resp)
			}

			session, err := fetchSession(t.Context(), client, c.URL, "tok")
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, session)
		})
	}
}
