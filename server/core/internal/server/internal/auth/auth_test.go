package auth

import (
	"bytes"
	"context"
	"database/sql"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/guregu/null/v5"
	"github.com/jarcoal/httpmock"
	"github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/internal/org"
	"github.com/oxynote/oxynote/server/core/pkg/httpserver"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/oxynote/wetsocks/wsserver"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

func Test_Middleware(t *testing.T) {
	t.Parallel()

	type tcase struct {
		URL       string
		Resp      httpmock.Responder
		Cookies   []*http.Cookie
		Header    http.Header
		NextCode  int
		AuthCalls int
		RespCode  int
		RespJSON  string
		Session   Session

		// After runs once the response is asserted, for a case that has to
		// inspect what the middleware sent upstream.
		After func(t *testing.T)
	}

	cc := map[string]tcase{
		"Error returned by http.NewRequestWithContext": {
			URL:      "http://test.com/\x7f",
			RespCode: http.StatusInternalServerError,
			RespJSON: `{"code":"general","message":"internal server error"}`,
		},
		"Error returned by http.Client.Do": {
			URL:       "http://test.com/get-session",
			Resp:      httpmock.ConnectionFailure,
			AuthCalls: 1,
			RespCode:  http.StatusInternalServerError,
			RespJSON:  `{"code":"general","message":"internal server error"}`,
		},
		"Non-200 status returned by http.Client.Do": {
			URL:       "http://test.com/get-session",
			Resp:      httpmock.NewStringResponder(http.StatusUnauthorized, ""),
			AuthCalls: 1,
			RespCode:  http.StatusUnauthorized,
			RespJSON:  `{"code":"account.not_authenticated","message":"not authenticated"}`,
		},
		"Too many requests status returned by http.Client.Do": {
			URL:       "http://test.com/get-session",
			Resp:      httpmock.NewStringResponder(http.StatusTooManyRequests, ""),
			AuthCalls: 1,
			RespCode:  http.StatusUnauthorized,
			RespJSON:  `{"code":"account.not_authenticated","message":"not authenticated"}`,
		},
		"Error returned by io.ReadAll": {
			URL: "http://test.com/get-session",
			Resp: func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(iotest.ErrReader(assert.AnError)),
				}, nil
			},
			AuthCalls: 1,
			RespCode:  http.StatusInternalServerError,
			RespJSON:  `{"code":"general","message":"internal server error"}`,
		},
		"Error returned by json.Unmarshal": {
			URL:       "http://test.com/get-session",
			Resp:      httpmock.NewStringResponder(http.StatusOK, "{"),
			AuthCalls: 1,
			RespCode:  http.StatusInternalServerError,
			RespJSON:  `{"code":"general","message":"internal server error"}`,
		},
		"Empty user ID": {
			URL:       "http://test.com/get-session",
			Resp:      httpmock.NewStringResponder(http.StatusOK, `{"session":{"userId":"","activeOrganizationId":"org1"}}`),
			AuthCalls: 1,
			RespCode:  http.StatusUnauthorized,
			RespJSON:  `{"code":"account.not_authenticated","message":"not authenticated"}`,
		},
		// a session can lack an active organization before the user picks
		// one; every handler scopes by it, so it must read as unauthenticated.
		"Empty active organization ID": {
			URL:       "http://test.com/get-session",
			Resp:      httpmock.NewStringResponder(http.StatusOK, `{"session":{"userId":"u1","activeOrganizationId":""}}`),
			AuthCalls: 1,
			RespCode:  http.StatusUnauthorized,
			RespJSON:  `{"code":"account.not_authenticated","message":"not authenticated"}`,
		},
		"Successful authentication": {
			URL:       "http://test.com/get-session",
			Resp:      httpmock.NewStringResponder(http.StatusOK, `{"session":{"userId":"u1","activeOrganizationId":"org1"}}`),
			NextCode:  http.StatusNoContent,
			AuthCalls: 1,
			RespCode:  http.StatusNoContent,
			Session: Session{
				UserID:               "u1",
				ActiveOrganizationID: "org1",
			},
		},
		"Cookies are forwarded to the auth service": func() tcase {
			var gotCookies []*http.Cookie

			return tcase{
				URL: "http://test.com/get-session",
				Resp: func(r *http.Request) (*http.Response, error) {
					gotCookies = r.Cookies()

					return httpmock.NewStringResponse(
						http.StatusOK,
						`{"session":{"userId":"u1","activeOrganizationId":"org1"}}`,
					), nil
				},
				Cookies: []*http.Cookie{
					{Name: "session_token", Value: "tkn", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode},
					{Name: "other", Value: "val", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode},
				},
				NextCode:  http.StatusNoContent,
				AuthCalls: 1,
				RespCode:  http.StatusNoContent,
				Session: Session{
					UserID:               "u1",
					ActiveOrganizationID: "org1",
				},
				After: func(t *testing.T) {
					require.Len(t, gotCookies, 2)
					assert.Equal(t, "session_token", gotCookies[0].Name)
					assert.Equal(t, "tkn", gotCookies[0].Value)
					assert.Equal(t, "other", gotCookies[1].Name)
					assert.Equal(t, "val", gotCookies[1].Value)
				},
			}
		}(),
		"Client address header is not passed to the auth service": func() tcase {
			gotFor := "unset"

			return tcase{
				URL: "http://test.com/get-session",
				Resp: func(r *http.Request) (*http.Response, error) {
					gotFor = r.Header.Get("X-Forwarded-For")

					return httpmock.NewStringResponse(
						http.StatusOK,
						`{"session":{"userId":"u1","activeOrganizationId":"org1"}}`,
					), nil
				},
				Header:    http.Header{"X-Forwarded-For": {"203.0.113.7"}},
				NextCode:  http.StatusNoContent,
				AuthCalls: 1,
				RespCode:  http.StatusNoContent,
				Session: Session{
					UserID:               "u1",
					ActiveOrganizationID: "org1",
				},
				After: func(t *testing.T) {
					assert.Empty(t, gotFor)
				},
			}
		}(),
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			client, mt := testutil.MockHTTP()

			// httpmock counts only calls a responder handles. The fallback
			// makes a call to an unregistered URL count too.
			mt.RegisterNoResponder(httpmock.ConnectionFailure)

			if c.Resp != nil {
				mt.RegisterResponder(http.MethodGet, c.URL, c.Resp)
			}

			var (
				nextCalls  int
				gotSession Session
			)

			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				nextCalls++

				var err error

				gotSession, err = ExtractSessionFromContext(r.Context())
				assert.NoError(t, err)

				w.WriteHeader(c.NextCode)
			})

			hdl := Middleware(
				slog.New(slog.DiscardHandler),
				Options{BetterAuthURL: c.URL},
				client,
			)(next)

			req := httptest.NewRequest(http.MethodGet, "http://test.com/", http.NoBody)

			for _, ck := range c.Cookies {
				req.AddCookie(ck)
			}

			maps.Copy(req.Header, c.Header)

			rec := httptest.NewRecorder()

			hdl.ServeHTTP(rec, req)

			testutil.AssertResponse(t, rec, c.RespCode, c.RespJSON)
			assert.Equal(t, c.AuthCalls, mt.GetTotalCallCount())

			if c.NextCode == 0 {
				assert.Zero(t, nextCalls)
				return
			}

			assert.Equal(t, 1, nextCalls)
			assert.Equal(t, c.Session, gotSession)

			if c.After != nil {
				c.After(t)
			}
		})
	}
}

func Test_HasActiveOrganization(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		UserID         string
		OrganizationID string
		Result         bool
	}{
		"User and organization": {UserID: "u1", OrganizationID: "org1", Result: true},
		"Empty user":            {OrganizationID: "org1"},
		"Empty organization":    {UserID: "u1"},
		"Both empty":            {},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, HasActiveOrganization(c.UserID, c.OrganizationID))
		})
	}
}

func Test_FilterOrganization(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Ctx    context.Context
		Result bool
	}{
		"No session in context": {
			Ctx:    t.Context(),
			Result: false,
		},
		"Mismatched organization": {
			Ctx: AddSessionToContext(t.Context(), Session{
				UserID:               "u1",
				ActiveOrganizationID: "org2",
			}),
			Result: false,
		},
		"Matching organization": {
			Ctx: AddSessionToContext(t.Context(), Session{
				UserID:               "u1",
				ActiveOrganizationID: "org1",
			}),
			Result: true,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, FilterOrganization("org1")(c.Ctx, "topic"))
		})
	}
}

func Test_FilterDocumentViewer(t *testing.T) {
	t.Parallel()

	docID := xid.New()

	// subscriber builds a subscriber's context on the document's topic.
	subscriber := func(organizationID string) context.Context {
		return wsserver.NewTopicParamsContext(AddSessionToContext(t.Context(), Session{
			UserID:               "u1",
			ActiveOrganizationID: organizationID,
		}), map[string]string{"documentId": docID.String()})
	}

	cc := map[string]struct {
		Ctx        context.Context
		Role       org.Role
		RoleErr    error
		Rules      access.Rules
		RulesErr   error
		Result     bool
		SkipsRules bool
		Log        string
		Logged     int
	}{
		"No session in context": {
			Ctx:        wsserver.NewTopicParamsContext(t.Context(), map[string]string{"documentId": docID.String()}),
			SkipsRules: true,
		},
		"Another document": {
			Ctx: wsserver.NewTopicParamsContext(AddSessionToContext(t.Context(), Session{
				UserID:               "u1",
				ActiveOrganizationID: "org1",
			}), map[string]string{"documentId": xid.New().String()}),
			SkipsRules: true,
		},
		"Another organization": {
			Ctx:        subscriber("org2"),
			SkipsRules: true,
		},
		"Error returned by DB.FetchDocumentRules": {
			Ctx:      subscriber("org1"),
			RulesErr: assert.AnError,
			Log:      "cannot fetch document rules",
			Logged:   1,
		},
		"Document deleted since the change": {
			Ctx:      subscriber("org1"),
			RulesErr: sql.ErrNoRows,
		},
		"Error returned by DB.FetchOrganizationMemberRole": {
			Ctx:     subscriber("org1"),
			RoleErr: assert.AnError,
			Rules:   access.Rules{Everyone: access.RoleViewer},
			Log:     "cannot fetch subscriber",
			Logged:  2,
		},
		"Subscriber no longer a member": {
			Ctx:     subscriber("org1"),
			RoleErr: sql.ErrNoRows,
			Rules:   access.Rules{Everyone: access.RoleViewer},
		},
		"Subscriber the document is hidden from": {
			Ctx:   subscriber("org1"),
			Role:  org.RoleMember,
			Rules: access.Rules{Everyone: access.RoleHidden},
		},
		"Subscriber who can view the document": {
			Ctx:    subscriber("org1"),
			Role:   org.RoleMember,
			Rules:  access.Rules{Everyone: access.RoleViewer},
			Result: true,
		},
		"Owner of the organization": {
			Ctx:    subscriber("org1"),
			Role:   org.RoleOwner,
			Rules:  access.Rules{Everyone: access.RoleHidden},
			Result: true,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := &ViewerDBMock{
				FetchOrganizationMemberRoleFunc: func(context.Context, string, string) (org.Role, error) {
					return c.Role, c.RoleErr
				},
				FetchDocumentRulesFunc: func(context.Context, xid.ID, string) (access.Rules, error) {
					return c.Rules, c.RulesErr
				},
			}

			var buf bytes.Buffer

			filter := FilterDocumentViewer(t.Context(), slog.New(slog.NewTextHandler(&buf, nil)), db, "org1", docID)

			// two subscribers of one publish share a single rules fetch.
			assert.Equal(t, c.Result, filter(c.Ctx, "topic"))
			assert.Equal(t, c.Result, filter(c.Ctx, "topic"))

			rr := db.FetchDocumentRulesCalls()

			if c.SkipsRules {
				assert.Empty(t, rr)
			} else {
				require.Len(t, rr, 1)
				assert.Equal(t, docID, rr[0].DocumentID)
				assert.Equal(t, "org1", rr[0].OrganizationID)
			}

			if c.Log == "" {
				assert.Empty(t, buf.String())
				return
			}

			// the rules are logged once per publish, a subscriber once
			// per filter call.
			assert.Equal(t, c.Logged, strings.Count(buf.String(), c.Log))
		})
	}
}

func Test_FilterUser(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Ctx    context.Context
		Result bool
	}{
		"No session in context": {
			Ctx:    t.Context(),
			Result: false,
		},
		"Mismatched organization": {
			Ctx: AddSessionToContext(t.Context(), Session{
				UserID:               "u1",
				ActiveOrganizationID: "org2",
			}),
			Result: false,
		},
		"Mismatched user": {
			Ctx: AddSessionToContext(t.Context(), Session{
				UserID:               "u2",
				ActiveOrganizationID: "org1",
			}),
			Result: false,
		},
		"Matching organization and user": {
			Ctx: AddSessionToContext(t.Context(), Session{
				UserID:               "u1",
				ActiveOrganizationID: "org1",
			}),
			Result: true,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, FilterUser("org1", "u1")(c.Ctx, "topic"))
		})
	}
}

func Test_AddSessionToContext(t *testing.T) {
	t.Parallel()

	session := Session{
		UserID:               "u1",
		ActiveOrganizationID: "org1",
	}

	got, err := ExtractSessionFromContext(AddSessionToContext(t.Context(), session))
	require.NoError(t, err)
	assert.Equal(t, session, got)
}

func Test_RequireSession(t *testing.T) {
	t.Parallel()

	session := Session{
		UserID:               "u1",
		ActiveOrganizationID: "org1",
	}

	cc := map[string]struct {
		Ctx      context.Context
		Result   Session
		OK       bool
		RespCode int
		RespJSON string
	}{
		"No session in context": {
			Ctx:      t.Context(),
			RespCode: http.StatusUnauthorized,
			RespJSON: `{"code":"account.not_authenticated","message":"not authenticated"}`,
		},
		"Session present": {
			Ctx:      AddSessionToContext(t.Context(), session),
			Result:   session,
			OK:       true,
			RespCode: http.StatusOK,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			req := httptest.NewRequest(http.MethodGet, "http://test.com/", http.NoBody)
			req = req.WithContext(c.Ctx)
			rec := httptest.NewRecorder()

			got, ok := RequireSession(slog.New(slog.DiscardHandler), rec, req)
			assert.Equal(t, c.OK, ok)
			assert.Equal(t, c.Result, got)
			testutil.AssertResponse(t, rec, c.RespCode, c.RespJSON)
		})
	}
}

func Test_RequireRole(t *testing.T) {
	t.Parallel()

	session := Session{
		UserID:               "u1",
		ActiveOrganizationID: "org1",
	}

	stubDB := func(role org.Role, err error) *DBMock {
		return &DBMock{
			FetchOrganizationMemberRoleFunc: func(_ context.Context, _, _ string) (org.Role, error) {
				return role, err
			},
		}
	}

	cc := map[string]struct {
		Ctx       context.Context
		DB        *DBMock
		Least     org.Role
		Next      bool
		RoleCalls int
		RespCode  int
		RespJSON  string
	}{
		"No session in context": {
			Ctx:      t.Context(),
			DB:       stubDB(org.RoleOwner, nil),
			Least:    org.RoleMember,
			RespCode: http.StatusUnauthorized,
			RespJSON: `{"code":"account.not_authenticated","message":"not authenticated"}`,
		},
		"Error returned by DB.FetchOrganizationMemberRole": {
			Ctx:       AddSessionToContext(t.Context(), session),
			DB:        stubDB("", assert.AnError),
			Least:     org.RoleMember,
			RoleCalls: 1,
			RespCode:  http.StatusInternalServerError,
			RespJSON:  `{"code":"general","message":"internal server error"}`,
		},
		"User is no longer a member": {
			Ctx:       AddSessionToContext(t.Context(), session),
			DB:        stubDB("", sql.ErrNoRows),
			Least:     org.RoleMember,
			RoleCalls: 1,
			RespCode:  http.StatusForbidden,
			RespJSON:  `{"code":"member.forbidden","message":"forbidden"}`,
		},
		"Role below the least": {
			Ctx:       AddSessionToContext(t.Context(), session),
			DB:        stubDB(org.RoleMember, nil),
			Least:     org.RoleOwner,
			RoleCalls: 1,
			RespCode:  http.StatusForbidden,
			RespJSON:  `{"code":"member.forbidden","message":"forbidden"}`,
		},
		"Role at the least": {
			Ctx:       AddSessionToContext(t.Context(), session),
			DB:        stubDB(org.RoleOwner, nil),
			Least:     org.RoleOwner,
			Next:      true,
			RoleCalls: 1,
			RespCode:  http.StatusNoContent,
		},
		"Role above the least": {
			Ctx:       AddSessionToContext(t.Context(), session),
			DB:        stubDB(org.RoleOwner, nil),
			Least:     org.RoleMember,
			Next:      true,
			RoleCalls: 1,
			RespCode:  http.StatusNoContent,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var called bool

			next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				called = true

				w.WriteHeader(http.StatusNoContent)
			})

			req := httptest.NewRequest(http.MethodPut, "http://test.com/", http.NoBody)
			req = req.WithContext(c.Ctx)
			rec := httptest.NewRecorder()

			RequireRole(slog.New(slog.DiscardHandler), c.DB, c.Least)(next).ServeHTTP(rec, req)

			assert.Equal(t, c.Next, called)
			testutil.AssertResponse(t, rec, c.RespCode, c.RespJSON)

			calls := c.DB.FetchOrganizationMemberRoleCalls()
			require.Len(t, calls, c.RoleCalls)

			for _, call := range calls {
				assert.Equal(t, "org1", call.OrganizationID)
				assert.Equal(t, "u1", call.UserID)
			}
		})
	}
}

func Test_RequireResourceManager(t *testing.T) {
	t.Parallel()

	session := Session{
		UserID:               "u1",
		ActiveOrganizationID: "org1",
	}

	stubDB := func(role org.Role, roleErr error, manager bool, managerErr error) *DBMock {
		return &DBMock{
			FetchOrganizationMemberRoleFunc: func(_ context.Context, _, _ string) (org.Role, error) {
				return role, roleErr
			},
			CanManageResourceFunc: func(_ context.Context, _ access.Resource, _, _ string) (bool, error) {
				return manager, managerErr
			},
		}
	}

	cc := map[string]struct {
		Ctx          context.Context
		DB           *DBMock
		Next         bool
		ManagerCalls int
		RespCode     int
		RespJSON     string
	}{
		"No session in context": {
			Ctx:      t.Context(),
			DB:       stubDB(org.RoleOwner, nil, false, nil),
			RespCode: http.StatusUnauthorized,
			RespJSON: `{"code":"account.not_authenticated","message":"not authenticated"}`,
		},
		"Error returned by DB.FetchOrganizationMemberRole": {
			Ctx:      AddSessionToContext(t.Context(), session),
			DB:       stubDB("", assert.AnError, false, nil),
			RespCode: http.StatusInternalServerError,
			RespJSON: `{"code":"general","message":"internal server error"}`,
		},
		"Owner manages every resource": {
			Ctx:      AddSessionToContext(t.Context(), session),
			DB:       stubDB(org.RoleOwner, nil, false, nil),
			Next:     true,
			RespCode: http.StatusNoContent,
		},
		"Error returned by DB.CanManageResource": {
			Ctx:          AddSessionToContext(t.Context(), session),
			DB:           stubDB(org.RoleMember, nil, false, assert.AnError),
			ManagerCalls: 1,
			RespCode:     http.StatusInternalServerError,
			RespJSON:     `{"code":"general","message":"internal server error"}`,
		},
		"Member who does not manage the resource": {
			Ctx:          AddSessionToContext(t.Context(), session),
			DB:           stubDB(org.RoleMember, nil, false, nil),
			ManagerCalls: 1,
			RespCode:     http.StatusForbidden,
			RespJSON:     `{"code":"resource_access.forbidden","message":"only owners and managers can change this"}`,
		},
		"Member who manages the resource": {
			Ctx:          AddSessionToContext(t.Context(), session),
			DB:           stubDB(org.RoleMember, nil, true, nil),
			Next:         true,
			ManagerCalls: 1,
			RespCode:     http.StatusNoContent,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var called bool

			next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				called = true

				w.WriteHeader(http.StatusNoContent)
			})

			req := httptest.NewRequest(http.MethodPut, "http://test.com/", http.NoBody)
			req = req.WithContext(c.Ctx)
			rec := httptest.NewRecorder()

			RequireResourceManager(slog.New(slog.DiscardHandler), c.DB, access.ResourceTags)(next).ServeHTTP(rec, req)

			assert.Equal(t, c.Next, called)
			testutil.AssertResponse(t, rec, c.RespCode, c.RespJSON)

			calls := c.DB.CanManageResourceCalls()
			require.Len(t, calls, c.ManagerCalls)

			for _, call := range calls {
				assert.Equal(t, access.ResourceTags, call.Resource)
				assert.Equal(t, "u1", call.UserID)
				assert.Equal(t, "org1", call.OrganizationID)
			}
		})
	}
}

func Test_CanManageResource(t *testing.T) {
	t.Parallel()

	session := Session{
		UserID:               "u1",
		ActiveOrganizationID: "org1",
	}

	cc := map[string]struct {
		Role         org.Role
		RoleErr      error
		Manager      bool
		ManagerErr   error
		ManagerCalls int
		Result       bool
		Err          error
	}{
		"Error returned by DB.FetchOrganizationMemberRole": {
			RoleErr: assert.AnError,
			Err:     assert.AnError,
		},
		"Owner manages every resource": {
			Role:   org.RoleOwner,
			Result: true,
		},
		"Error returned by DB.CanManageResource": {
			Role:         org.RoleMember,
			ManagerErr:   assert.AnError,
			ManagerCalls: 1,
			Err:          assert.AnError,
		},
		"Member who does not manage the resource": {
			Role:         org.RoleMember,
			ManagerCalls: 1,
		},
		"Member who manages the resource": {
			Role:         org.RoleMember,
			Manager:      true,
			ManagerCalls: 1,
			Result:       true,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := &DBMock{
				FetchOrganizationMemberRoleFunc: func(_ context.Context, _, _ string) (org.Role, error) {
					return c.Role, c.RoleErr
				},
				CanManageResourceFunc: func(_ context.Context, _ access.Resource, _, _ string) (bool, error) {
					return c.Manager, c.ManagerErr
				},
			}

			res, err := CanManageResource(t.Context(), db, session, access.ResourceTags)
			testutil.AssertEqualError(t, c.Err, err)

			calls := db.CanManageResourceCalls()
			require.Len(t, calls, c.ManagerCalls)

			for _, call := range calls {
				assert.Equal(t, access.ResourceTags, call.Resource)
				assert.Equal(t, "u1", call.UserID)
				assert.Equal(t, "org1", call.OrganizationID)
			}

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_FetchCaller(t *testing.T) {
	t.Parallel()

	groupIDs := []xid.ID{xid.New()}

	cc := map[string]struct {
		RoleErr  error
		GroupErr error
		Result   access.Caller
		Err      error
	}{
		"Error returned by DB.FetchOrganizationMemberRole": {
			RoleErr: assert.AnError,
			Err:     assert.AnError,
		},
		"Error returned by DB.FetchUserAccessGroupIDs": {
			GroupErr: assert.AnError,
			Err:      assert.AnError,
		},
		"Successful fetch": {
			Result: access.Caller{UserID: "u1", GroupIDs: groupIDs, Owner: true},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := &CallerDBMock{
				FetchOrganizationMemberRoleFunc: func(_ context.Context, _, _ string) (org.Role, error) {
					return org.RoleOwner, c.RoleErr
				},
				FetchUserAccessGroupIDsFunc: func(_ context.Context, _, _ string) ([]xid.ID, error) {
					return groupIDs, c.GroupErr
				},
			}

			res, err := FetchCaller(t.Context(), db, "u1", "org1")
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)

			calls := db.FetchUserAccessGroupIDsCalls()
			require.Len(t, calls, 1)
			assert.Equal(t, "u1", calls[0].UserID)
			assert.Equal(t, "org1", calls[0].OrganizationID)
		})
	}
}

func Test_FetchViewableDocuments(t *testing.T) {
	t.Parallel()

	shown, hidden := xid.New(), xid.New()
	ix := access.Index{
		Parents: map[xid.ID]null.Value[xid.ID]{
			shown:  {},
			hidden: {},
		},
		Rules: map[xid.ID]access.Rules{
			shown:  {Everyone: access.RoleViewer},
			hidden: {Everyone: access.RoleHidden},
		},
	}

	cc := map[string]struct {
		RoleErr  error
		IndexErr error
		Visible  []xid.ID
		Hidden   []xid.ID
		Err      error
	}{
		"Error returned by DB.FetchOrganizationMemberRole": {
			RoleErr: assert.AnError,
			Err:     assert.AnError,
		},
		"Error returned by DB.FetchAccessIndex": {
			IndexErr: assert.AnError,
			Err:      assert.AnError,
		},
		"Successful fetch": {
			Visible: []xid.ID{shown},
			Hidden:  []xid.ID{hidden},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := &DocumentDBMock{
				FetchOrganizationMemberRoleFunc: func(_ context.Context, _, _ string) (org.Role, error) {
					return org.RoleMember, c.RoleErr
				},
				FetchAccessIndexFunc: func(context.Context, string) (access.Index, error) {
					return ix, c.IndexErr
				},
			}

			visible, hidden, err := FetchViewableDocuments(t.Context(), db, "u1", "org1")
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Visible, visible)
			assert.Equal(t, c.Hidden, hidden)

			calls := db.FetchAccessIndexCalls()
			require.Len(t, calls, 1)
			assert.Equal(t, "org1", calls[0].OrganizationID)
		})
	}
}

func Test_FetchDocumentRoles(t *testing.T) {
	t.Parallel()

	shown, hidden := xid.New(), xid.New()
	ix := access.Index{
		Parents: map[xid.ID]null.Value[xid.ID]{
			shown:  {},
			hidden: {},
		},
		Rules: map[xid.ID]access.Rules{
			shown:  {Everyone: access.RoleViewer},
			hidden: {Everyone: access.RoleHidden},
		},
	}

	cc := map[string]struct {
		RoleErr  error
		IndexErr error
		Result   map[xid.ID]access.Role
		Err      error
	}{
		"Error returned by DB.FetchOrganizationMemberRole": {
			RoleErr: assert.AnError,
			Err:     assert.AnError,
		},
		"Error returned by DB.FetchAccessIndex": {
			IndexErr: assert.AnError,
			Err:      assert.AnError,
		},
		"Successful fetch": {
			Result: map[xid.ID]access.Role{shown: access.RoleViewer},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := &DocumentDBMock{
				FetchOrganizationMemberRoleFunc: func(_ context.Context, _, _ string) (org.Role, error) {
					return org.RoleMember, c.RoleErr
				},
				FetchAccessIndexFunc: func(context.Context, string) (access.Index, error) {
					return ix, c.IndexErr
				},
			}

			res, err := FetchDocumentRoles(t.Context(), db, "u1", "org1")
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)

			calls := db.FetchAccessIndexCalls()
			require.Len(t, calls, 1)
			assert.Equal(t, "org1", calls[0].OrganizationID)
		})
	}
}

func Test_FetchRole(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Role    org.Role
		RoleErr error
		Result  org.Role
		Err     error
	}{
		"Error returned by DB.FetchOrganizationMemberRole": {
			RoleErr: assert.AnError,
			Err:     assert.AnError,
		},
		"User is no longer a member": {
			RoleErr: sql.ErrNoRows,
			Err:     org.ErrForbidden,
		},
		"Successful fetch": {
			Role:   org.RoleMember,
			Result: org.RoleMember,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := &DBMock{
				FetchOrganizationMemberRoleFunc: func(_ context.Context, _, _ string) (org.Role, error) {
					return c.Role, c.RoleErr
				},
			}

			res, err := FetchRole(t.Context(), db, "u1", "org1")
			testutil.AssertEqualError(t, c.Err, err)

			calls := db.FetchOrganizationMemberRoleCalls()
			require.Len(t, calls, 1)
			assert.Equal(t, "org1", calls[0].OrganizationID)
			assert.Equal(t, "u1", calls[0].UserID)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_ExtractSessionFromContext(t *testing.T) {
	t.Parallel()

	session := Session{
		UserID:               "u1",
		ActiveOrganizationID: "org1",
	}

	cc := map[string]struct {
		Ctx    context.Context
		Result Session
		Err    error
	}{
		"No session in context": {
			Ctx: t.Context(),
			Err: httpserver.ErrNotAuthenticated,
		},
		"Session present": {
			Ctx:    AddSessionToContext(t.Context(), session),
			Result: session,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			got, err := ExtractSessionFromContext(c.Ctx)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, got)
		})
	}
}
