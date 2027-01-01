package client

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/assistant/tools"
	"github.com/oxynote/oxynote/server/core/internal/document"
	mcpCore "github.com/oxynote/oxynote/server/core/internal/mcp"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m, testutil.IgnoreBleveWorkers())
}

// stubClient returns a renamed client that was never used.
func stubClient() mcpCore.Client {
	return mcpCore.Client{
		ID:             "https://client.test/id",
		ConsentID:      "consent1",
		Name:           null.StringFrom("Laptop"),
		RegisteredName: null.StringFrom("Claude Code"),
		Permissions: mcpCore.Permissions{
			Documents:   mcpCore.AccessRead,
			Tags:        mcpCore.AccessRead,
			Variables:   mcpCore.AccessRead,
			Hooks:       mcpCore.AccessRead,
			DataSources: mcpCore.AccessOff,
		},
		AuthorizedAt: time.Date(2027, time.January, 1, 12, 0, 0, 0, time.UTC),
	}
}

func Test_NewHandler(t *testing.T) {
	t.Parallel()

	db := &DBMock{}

	man := &ManagerMock{}

	hdl := NewHandler(slog.New(slog.DiscardHandler), db, man)
	require.NotNil(t, hdl)
	assert.NotNil(t, hdl.log)
	assert.Same(t, db, hdl.db)
	assert.Same(t, man, hdl.man)
}

func Test_Handler_FetchMCPClients(t *testing.T) {
	t.Parallel()

	stubDB := func(clients []mcpCore.Client, err error) *DBMock {
		return &DBMock{
			FetchMCPClientsFunc: func(context.Context, string) ([]mcpCore.Client, error) {
				return clients, err
			},
		}
	}

	cc := map[string]struct {
		DB         *DBMock
		NoSession  bool
		FetchCalls int
		RespCode   int
		RespJSON   string
	}{
		"No session in context": {
			DB:        stubDB(nil, nil),
			NoSession: true,
			RespCode:  http.StatusUnauthorized,
			RespJSON:  `{"code":"account.not_authenticated","message":"not authenticated"}`,
		},
		"Error returned by DB.FetchMCPClients": {
			DB:         stubDB(nil, assert.AnError),
			FetchCalls: 1,
			RespCode:   http.StatusInternalServerError,
			RespJSON:   `{"code":"general","message":"internal server error"}`,
		},
		"Successful fetch without clients": {
			DB:         stubDB([]mcpCore.Client{}, nil),
			FetchCalls: 1,
			RespCode:   http.StatusOK,
			RespJSON:   `[]`,
		},
		"Successful fetch": {
			DB:         stubDB([]mcpCore.Client{stubClient()}, nil),
			FetchCalls: 1,
			RespCode:   http.StatusOK,
			RespJSON: `[{
				"id": "https://client.test/id",
				"consentId": "consent1",
				"name": "Laptop",
				"registeredName": "Claude Code",
				"permissions": {
					"documents": "read",
					"tags": "read",
					"variables": "read",
					"hooks": "read",
					"dataSources": "off"
				},
				"authorizedAt": "2027-01-01T12:00:00Z",
				"lastUsedAt": null
			}]`,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			req := httptest.NewRequest(http.MethodGet, "http://test.com/", http.NoBody)

			if !c.NoSession {
				req = req.WithContext(auth.AddSessionToContext(req.Context(), auth.Session{
					UserID:               "user1",
					ActiveOrganizationID: "org1",
				}))
			}

			rec := httptest.NewRecorder()
			NewHandler(slog.New(slog.DiscardHandler), c.DB, nil).FetchMCPClients(rec, req)

			testutil.AssertResponse(t, rec, c.RespCode, c.RespJSON)

			calls := c.DB.FetchMCPClientsCalls()
			require.Len(t, calls, c.FetchCalls)

			for _, call := range calls {
				assert.Equal(t, "user1", call.UserID)
			}
		})
	}
}

func Test_Handler_UpdateMCPClient(t *testing.T) {
	t.Parallel()

	const validJSON = `{
		"name": "Work",
		"permissions": {
			"documents": "write",
			"tags": "write",
			"variables": "read",
			"hooks": "read",
			"dataSources": "read"
		}
	}`

	updated := stubClient()
	updated.Name = null.StringFrom("Work")
	updated.Permissions = mcpCore.Permissions{
		Documents:   mcpCore.AccessWrite,
		Tags:        mcpCore.AccessWrite,
		Variables:   mcpCore.AccessRead,
		Hooks:       mcpCore.AccessRead,
		DataSources: mcpCore.AccessRead,
	}

	stubDB := func(fetchErr, updateErr error) *DBMock {
		return &DBMock{
			FetchMCPClientFunc: func(context.Context, string, string) (*mcpCore.Client, error) {
				if fetchErr != nil {
					return nil, fetchErr
				}

				c := stubClient()

				return &c, nil
			},
			UpdateMCPClientFunc: func(context.Context, string, mcpCore.Client) error {
				return updateErr
			},
		}
	}

	cc := map[string]struct {
		DB          *DBMock
		NoSession   bool
		NoClientID  bool
		JSON        string
		FetchCalls  int
		UpdateCalls int
		RespCode    int
		RespJSON    string
	}{
		"No session in context": {
			DB:        stubDB(nil, nil),
			NoSession: true,
			JSON:      validJSON,
			RespCode:  http.StatusUnauthorized,
			RespJSON:  `{"code":"account.not_authenticated","message":"not authenticated"}`,
		},
		"Missing client id": {
			DB:         stubDB(nil, nil),
			NoClientID: true,
			JSON:       validJSON,
			RespCode:   http.StatusNotFound,
			RespJSON:   `{"code":"general","message":"not found"}`,
		},
		"Malformed payload": {
			DB:       stubDB(nil, nil),
			JSON:     `{`,
			RespCode: http.StatusBadRequest,
			RespJSON: `{"code":"request.invalid_json","message":"invalid JSON body"}`,
		},
		"Client is not approved": {
			DB:         stubDB(sql.ErrNoRows, nil),
			JSON:       validJSON,
			FetchCalls: 1,
			RespCode:   http.StatusNotFound,
			RespJSON:   `{"code":"general","message":"not found"}`,
		},
		"Invalid input": {
			DB:         stubDB(nil, nil),
			JSON:       `{"name":"Work"}`,
			FetchCalls: 1,
			RespCode:   http.StatusBadRequest,
			RespJSON:   `{"code":"mcp.invalid_access","message":"invalid access"}`,
		},
		"Client removed before the update": {
			DB:          stubDB(nil, errutil.ErrNotFound),
			JSON:        validJSON,
			FetchCalls:  1,
			UpdateCalls: 1,
			RespCode:    http.StatusNotFound,
			RespJSON:    `{"code":"general","message":"not found"}`,
		},
		"Successful update": {
			DB:          stubDB(nil, nil),
			JSON:        validJSON,
			FetchCalls:  1,
			UpdateCalls: 1,
			RespCode:    http.StatusNoContent,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			// some clients use a URL as their id.
			req := httptest.NewRequest(
				http.MethodPut,
				"http://test.com/https%3A%2F%2Fclient.test%2Fid",
				strings.NewReader(c.JSON),
			)

			if !c.NoSession {
				req = req.WithContext(auth.AddSessionToContext(req.Context(), auth.Session{
					UserID:               "user1",
					ActiveOrganizationID: "org1",
				}))
			}

			if !c.NoClientID {
				req = req.WithContext(testutil.AddChiCtx(
					req.Context(),
					"clientId",
					"https%3A%2F%2Fclient.test%2Fid",
				))
			}

			rec := httptest.NewRecorder()
			NewHandler(slog.New(slog.DiscardHandler), c.DB, nil).UpdateMCPClient(rec, req)

			testutil.AssertResponse(t, rec, c.RespCode, c.RespJSON)

			fetchCalls := c.DB.FetchMCPClientCalls()
			require.Len(t, fetchCalls, c.FetchCalls)

			for _, call := range fetchCalls {
				assert.Equal(t, "user1", call.UserID)
				assert.Equal(t, "https://client.test/id", call.ClientID)
			}

			updateCalls := c.DB.UpdateMCPClientCalls()
			require.Len(t, updateCalls, c.UpdateCalls)

			for _, call := range updateCalls {
				assert.Equal(t, "user1", call.UserID)
				assert.Equal(t, updated, call.C)
			}
		})
	}
}

func Test_Handler_FetchMCPTools(t *testing.T) {
	t.Parallel()

	man := &ManagerMock{
		ToolSetFunc: func(string, document.Actor) *tools.Set {
			return tools.New(nil)
		},
	}
	hdl := NewHandler(slog.New(slog.DiscardHandler), nil, man)

	// error
	rec := httptest.NewRecorder()
	hdl.FetchMCPTools(rec, httptest.NewRequest(http.MethodGet, "http://test.com/", http.NoBody))
	testutil.AssertResponse(
		t,
		rec,
		http.StatusUnauthorized,
		`{"code":"account.not_authenticated","message":"not authenticated"}`,
	)
	assert.Empty(t, man.ToolSetCalls())

	// success
	req := httptest.NewRequest(http.MethodGet, "http://test.com/", http.NoBody)
	req = req.WithContext(auth.AddSessionToContext(req.Context(), auth.Session{
		UserID:               "user1",
		ActiveOrganizationID: "org1",
	}))
	rec = httptest.NewRecorder()
	hdl.FetchMCPTools(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var got []map[string]any

	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))

	// the registry holds one internal tool, which is left out.
	assert.Len(t, got, len(tools.New(nil).Entries())-1)
	assert.Contains(t, got, map[string]any{"name": "get_document", "category": "documents", "write": false})
	assert.Contains(t, got, map[string]any{"name": "create_tag", "category": "tags", "write": true})
	assert.Contains(t, got, map[string]any{"name": "query_data_source", "category": "dataSources", "write": false})

	calls := man.ToolSetCalls()
	require.Len(t, calls, 1)
	assert.Equal(t, "org1", calls[0].OrgID)
	assert.Equal(t, document.UserActor("user1"), calls[0].Actor)
}
