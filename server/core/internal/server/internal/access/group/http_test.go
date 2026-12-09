package group

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	groupCore "github.com/oxynote/oxynote/server/core/internal/access/group"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

// _groupID is the group the path-addressed tests operate on.
var _groupID = xid.New()

// serve runs a handler method on a request carrying the body, the group id
// path parameter and, unless noSession is set, a session in org1.
func serve(handle http.HandlerFunc, body, groupID string, noSession bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "http://test.com/", strings.NewReader(body))
	ctx := testutil.AddChiCtx(req.Context(), "groupId", groupID)

	if !noSession {
		ctx = auth.AddSessionToContext(ctx, auth.Session{
			UserID:               "u1",
			ActiveOrganizationID: "org1",
		})
	}

	rec := httptest.NewRecorder()
	handle(rec, req.WithContext(ctx))

	return rec
}

func Test_NewHandler(t *testing.T) {
	db := &DBMock{}
	realtime := &ConnectionResetterMock{}
	tree := &TreeNotifierMock{}
	tags := &TagNotifierMock{}
	maintainers := &MaintainersNotifierMock{}
	hdl := NewHandler(slog.New(slog.DiscardHandler), db, realtime, tree, tags, maintainers)

	require.NotNil(t, hdl)
	assert.NotNil(t, hdl.log)
	assert.Equal(t, db, hdl.db)
	assert.Equal(t, realtime, hdl.realtime)
	assert.Equal(t, tree, hdl.tree)
	assert.Equal(t, tags, hdl.tags)
	assert.Equal(t, maintainers, hdl.maintainers)
}

func Test_Handler_FetchAccessGroups(t *testing.T) {
	cc := map[string]struct {
		DB        *DBMock
		NoSession bool
		RespCode  int
		RespJSON  string
		Fetches   int
	}{
		"No session in context": {
			DB:        &DBMock{},
			NoSession: true,
			RespCode:  http.StatusUnauthorized,
			RespJSON:  `{"code":"account.not_authenticated","message":"not authenticated"}`,
		},
		"Error returned by DB.FetchAccessGroups": {
			DB: &DBMock{
				FetchAccessGroupsFunc: func(context.Context, string) ([]groupCore.Group, error) {
					return nil, assert.AnError
				},
			},
			RespCode: http.StatusInternalServerError,
			RespJSON: `{"code":"general","message":"internal server error"}`,
			Fetches:  1,
		},
		"Successful fetch": {
			DB: &DBMock{
				FetchAccessGroupsFunc: func(context.Context, string) ([]groupCore.Group, error) {
					return []groupCore.Group{{
						ID:             _groupID,
						OrganizationID: "org1",
						Name:           "Writers",
						UserIDs:        []string{"u1", "u2"},
						CreatedAt:      time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
						UpdatedAt:      time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
					}}, nil
				},
			},
			RespCode: http.StatusOK,
			RespJSON: `[{"id":"` + _groupID.String() + `","organizationId":"org1","name":"Writers","userIds":["u1","u2"],` +
				`"createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-02T00:00:00Z"}]`,
			Fetches: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			hdl := Handler{log: slog.New(slog.DiscardHandler), db: c.DB}
			rec := serve(hdl.FetchAccessGroups, "", "", c.NoSession)

			assert.Equal(t, c.RespCode, rec.Code)
			assert.JSONEq(t, c.RespJSON, rec.Body.String())

			ff := c.DB.FetchAccessGroupsCalls()
			require.Len(t, ff, c.Fetches)

			if c.Fetches > 0 {
				assert.Equal(t, "org1", ff[0].OrganizationID)
			}
		})
	}
}

func Test_Handler_CreateAccessGroup(t *testing.T) {
	cc := map[string]struct {
		DB        *DBMock
		NoSession bool
		JSON      string
		RespCode  int
		RespJSON  string
		Inserts   int
	}{
		"No session in context": {
			DB:        &DBMock{},
			NoSession: true,
			JSON:      `{"name":"Writers"}`,
			RespCode:  http.StatusUnauthorized,
			RespJSON:  `{"code":"account.not_authenticated","message":"not authenticated"}`,
		},
		"Malformed body": {
			DB:       &DBMock{},
			JSON:     `{`,
			RespCode: http.StatusBadRequest,
		},
		"Invalid name": {
			DB:       &DBMock{},
			JSON:     `{"name":" "}`,
			RespCode: http.StatusBadRequest,
			RespJSON: `{"code":"access_group.invalid_name","message":"group name cannot be empty"}`,
		},
		"Error returned by DB.InsertAccessGroup": {
			DB: &DBMock{
				InsertAccessGroupFunc: func(context.Context, groupCore.Group) error {
					return groupCore.ErrDuplicateGroupName
				},
			},
			JSON:     `{"name":"Writers"}`,
			RespCode: http.StatusConflict,
			RespJSON: `{"code":"access_group.duplicate_name","message":"group name is already in use"}`,
			Inserts:  1,
		},
		"Successful creation": {
			DB:       &DBMock{},
			JSON:     `{"name":" Writers "}`,
			RespCode: http.StatusCreated,
			Inserts:  1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			hdl := Handler{log: slog.New(slog.DiscardHandler), db: c.DB}
			rec := serve(hdl.CreateAccessGroup, c.JSON, "", c.NoSession)

			assert.Equal(t, c.RespCode, rec.Code)

			ff := c.DB.InsertAccessGroupCalls()
			require.Len(t, ff, c.Inserts)

			if c.RespCode != http.StatusCreated {
				if c.RespJSON != "" {
					assert.JSONEq(t, c.RespJSON, rec.Body.String())
				}

				return
			}

			assert.Equal(t, "org1", ff[0].G.OrganizationID)
			assert.Equal(t, "Writers", ff[0].G.Name)
			assert.Equal(t, []string{}, ff[0].G.UserIDs)
			assert.Contains(t, rec.Body.String(), `"id":"`+ff[0].G.ID.String()+`"`)
		})
	}
}

func Test_Handler_UpdateAccessGroup(t *testing.T) {
	stored := &groupCore.Group{
		ID:             _groupID,
		OrganizationID: "org1",
		Name:           "Writers",
		UserIDs:        []string{"u1"},
	}
	fetched := func(context.Context, xid.ID, string) (*groupCore.Group, error) {
		return stored, nil
	}

	cc := map[string]struct {
		DB        *DBMock
		NoSession bool
		GroupID   string
		JSON      string
		RespCode  int
		RespJSON  string
		Fetches   int
		Updates   int
	}{
		"No session in context": {
			DB:        &DBMock{},
			NoSession: true,
			GroupID:   _groupID.String(),
			JSON:      `{"name":"Editors"}`,
			RespCode:  http.StatusUnauthorized,
			RespJSON:  `{"code":"account.not_authenticated","message":"not authenticated"}`,
		},
		"Malformed group id": {
			DB:       &DBMock{},
			GroupID:  "not-an-xid",
			JSON:     `{"name":"Editors"}`,
			RespCode: http.StatusNotFound,
			RespJSON: `{"code":"general","message":"not found"}`,
		},
		"Malformed body": {
			DB:       &DBMock{},
			GroupID:  _groupID.String(),
			JSON:     `{`,
			RespCode: http.StatusBadRequest,
		},
		"Error returned by DB.FetchAccessGroup": {
			DB: &DBMock{
				FetchAccessGroupFunc: func(context.Context, xid.ID, string) (*groupCore.Group, error) {
					return nil, assert.AnError
				},
			},
			GroupID:  _groupID.String(),
			JSON:     `{"name":"Editors"}`,
			RespCode: http.StatusInternalServerError,
			RespJSON: `{"code":"general","message":"internal server error"}`,
			Fetches:  1,
		},
		"Invalid name": {
			DB:       &DBMock{FetchAccessGroupFunc: fetched},
			GroupID:  _groupID.String(),
			JSON:     `{"name":""}`,
			RespCode: http.StatusBadRequest,
			RespJSON: `{"code":"access_group.invalid_name","message":"group name cannot be empty"}`,
			Fetches:  1,
		},
		"Error returned by DB.UpdateAccessGroup": {
			DB: &DBMock{
				FetchAccessGroupFunc: fetched,
				UpdateAccessGroupFunc: func(context.Context, groupCore.Group) error {
					return assert.AnError
				},
			},
			GroupID:  _groupID.String(),
			JSON:     `{"name":"Editors"}`,
			RespCode: http.StatusInternalServerError,
			RespJSON: `{"code":"general","message":"internal server error"}`,
			Fetches:  1,
			Updates:  1,
		},
		"Successful rename": {
			DB:       &DBMock{FetchAccessGroupFunc: fetched},
			GroupID:  _groupID.String(),
			JSON:     `{"name":"Editors"}`,
			RespCode: http.StatusNoContent,
			Fetches:  1,
			Updates:  1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			hdl := Handler{log: slog.New(slog.DiscardHandler), db: c.DB}
			rec := serve(hdl.UpdateAccessGroup, c.JSON, c.GroupID, c.NoSession)

			assert.Equal(t, c.RespCode, rec.Code)
			assert.Len(t, c.DB.UpdateAccessGroupCalls(), c.Updates)

			ff := c.DB.FetchAccessGroupCalls()
			require.Len(t, ff, c.Fetches)

			if c.Fetches > 0 {
				assert.Equal(t, _groupID, ff[0].ID)
				assert.Equal(t, "org1", ff[0].OrganizationID)
			}

			if c.RespCode != http.StatusNoContent {
				if c.RespJSON != "" {
					assert.JSONEq(t, c.RespJSON, rec.Body.String())
				}

				return
			}

			assert.Zero(t, rec.Body.Len())
			assert.Equal(t, "Editors", c.DB.UpdateAccessGroupCalls()[0].G.Name)
			assert.Equal(t, _groupID, c.DB.UpdateAccessGroupCalls()[0].G.ID)
		})
	}
}

// stubGroupDB returns a database holding the group with u3 as its only
// member, or failing to fetch it with fetchErr.
func stubGroupDB(fetchErr error) *DBMock {
	return &DBMock{
		FetchAccessGroupFunc: func(context.Context, xid.ID, string) (*groupCore.Group, error) {
			if fetchErr != nil {
				return nil, fetchErr
			}

			return &groupCore.Group{ID: _groupID, UserIDs: []string{"u3"}}, nil
		},
		FetchGroupMaintainedDocumentIDsFunc: func(context.Context, xid.ID, string) ([]xid.ID, error) {
			return []xid.ID{_maintainedID}, nil
		},
	}
}

// _maintainedID is a document _groupID maintains.
var _maintainedID = xid.New()

// maintainedFails makes the lookup of the documents the group maintains
// fail.
func maintainedFails(db *DBMock) *DBMock {
	db.FetchGroupMaintainedDocumentIDsFunc = func(context.Context, xid.ID, string) ([]xid.ID, error) {
		return nil, assert.AnError
	}

	return db
}

// assertMaintainersNotified checks that _maintainedID was announced once,
// or nothing when notified is false.
func assertMaintainersNotified(t *testing.T, db *DBMock, maintainers *MaintainersNotifierMock, notified bool) {
	t.Helper()

	nn := maintainers.NotifyMaintainersChangeCalls()

	if !notified {
		assert.Empty(t, nn)
		return
	}

	ff := db.FetchGroupMaintainedDocumentIDsCalls()
	require.Len(t, ff, 1)
	assert.Equal(t, _groupID, ff[0].ID)
	assert.Equal(t, "org1", ff[0].OrganizationID)

	require.Len(t, nn, 1)
	assert.Equal(t, "org1", nn[0].OrganizationID)
	assert.Equal(t, []xid.ID{_maintainedID}, nn[0].DocumentIDs)
}

func Test_Handler_UpdateAccessGroupMembers(t *testing.T) {
	cc := map[string]struct {
		DB        *DBMock
		NoSession bool
		GroupID   string
		JSON      string
		RespCode  int
		RespJSON  string
		Fetches   int
		Replaces  int
		Resets    int
		Notifies  int
	}{
		"No session in context": {
			DB:        &DBMock{},
			NoSession: true,
			GroupID:   _groupID.String(),
			JSON:      `{"userIds":["u1"]}`,
			RespCode:  http.StatusUnauthorized,
			RespJSON:  `{"code":"account.not_authenticated","message":"not authenticated"}`,
		},
		"Malformed group id": {
			DB:       &DBMock{},
			GroupID:  "not-an-xid",
			JSON:     `{"userIds":["u1"]}`,
			RespCode: http.StatusNotFound,
			RespJSON: `{"code":"general","message":"not found"}`,
		},
		"Malformed body": {
			DB:       &DBMock{},
			GroupID:  _groupID.String(),
			JSON:     `{`,
			RespCode: http.StatusBadRequest,
		},
		"Error returned by DB.FetchAccessGroup": {
			DB:       stubGroupDB(assert.AnError),
			GroupID:  _groupID.String(),
			JSON:     `{"userIds":["u1"]}`,
			RespCode: http.StatusInternalServerError,
			RespJSON: `{"code":"general","message":"internal server error"}`,
			Fetches:  1,
		},
		"Error returned by DB.FetchGroupMaintainedDocumentIDs": {
			DB:       maintainedFails(stubGroupDB(nil)),
			GroupID:  _groupID.String(),
			JSON:     `{"userIds":["u1"]}`,
			RespCode: http.StatusInternalServerError,
			RespJSON: `{"code":"general","message":"internal server error"}`,
			Fetches:  1,
		},
		"Error returned by DB.ReplaceAccessGroupMembers": {
			DB: func() *DBMock {
				db := stubGroupDB(nil)
				db.ReplaceAccessGroupMembersFunc = func(context.Context, xid.ID, string, []string) error {
					return groupCore.ErrUnknownMember
				}

				return db
			}(),
			GroupID:  _groupID.String(),
			JSON:     `{"userIds":["u1"]}`,
			RespCode: http.StatusBadRequest,
			RespJSON: `{"code":"access_group.unknown_member","message":"group members must belong to the organization"}`,
			Fetches:  1,
			Replaces: 1,
		},
		"Successful replacement": {
			DB:       stubGroupDB(nil),
			GroupID:  _groupID.String(),
			JSON:     `{"userIds":["u2","u1","u2"]}`,
			RespCode: http.StatusNoContent,
			Fetches:  1,
			Replaces: 1,
			Resets:   1,
			Notifies: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			realtime := &ConnectionResetterMock{}
			tree := &TreeNotifierMock{}
			tags := &TagNotifierMock{}
			maintainers := &MaintainersNotifierMock{}
			hdl := Handler{
				log:         slog.New(slog.DiscardHandler),
				db:          c.DB,
				realtime:    realtime,
				tree:        tree,
				tags:        tags,
				maintainers: maintainers,
			}
			rec := serve(hdl.UpdateAccessGroupMembers, c.JSON, c.GroupID, c.NoSession)

			assert.Equal(t, c.RespCode, rec.Code)
			assertMaintainersNotified(t, c.DB, maintainers, c.RespCode == http.StatusNoContent)

			gg := c.DB.FetchAccessGroupCalls()
			require.Len(t, gg, c.Fetches)

			if c.Fetches > 0 {
				assert.Equal(t, _groupID, gg[0].ID)
				assert.Equal(t, "org1", gg[0].OrganizationID)
			}

			ff := c.DB.ReplaceAccessGroupMembersCalls()
			require.Len(t, ff, c.Replaces)

			rr := realtime.ResetConnectionsCalls()
			require.Len(t, rr, c.Resets)

			tt := tree.NotifyTreeChangeCalls()
			require.Len(t, tt, c.Notifies)

			tg := tags.NotifyTreeChangeCalls()
			require.Len(t, tg, c.Notifies)

			if c.RespCode != http.StatusNoContent {
				if c.RespJSON != "" {
					assert.JSONEq(t, c.RespJSON, rec.Body.String())
				}

				return
			}

			assert.Zero(t, rec.Body.Len())
			assert.Equal(t, "org1", tt[0].OrganizationID)
			assert.False(t, tt[0].ParentID.Valid)
			assert.Equal(t, "org1", tg[0].OrganizationID)
			assert.Equal(t, _groupID, ff[0].ID)
			assert.Equal(t, "org1", ff[0].OrganizationID)
			assert.Equal(t, []string{"u1", "u2"}, ff[0].UserIDs)

			// the removed member loses access and the added ones gain it,
			// so both are reset.
			assert.Empty(t, rr[0].DocumentIDs)
			assert.Equal(t, []string{"u3", "u1", "u2"}, rr[0].UserIDs)
		})
	}
}

func Test_Handler_DeleteAccessGroup(t *testing.T) {
	cc := map[string]struct {
		DB        *DBMock
		NoSession bool
		GroupID   string
		RespCode  int
		RespJSON  string
		Fetches   int
		Deletes   int
		Resets    int
		Notifies  int
	}{
		"No session in context": {
			DB:        &DBMock{},
			NoSession: true,
			GroupID:   _groupID.String(),
			RespCode:  http.StatusUnauthorized,
			RespJSON:  `{"code":"account.not_authenticated","message":"not authenticated"}`,
		},
		"Malformed group id": {
			DB:       &DBMock{},
			GroupID:  "not-an-xid",
			RespCode: http.StatusNotFound,
			RespJSON: `{"code":"general","message":"not found"}`,
		},
		"Error returned by DB.FetchAccessGroup": {
			DB:       stubGroupDB(assert.AnError),
			GroupID:  _groupID.String(),
			RespCode: http.StatusInternalServerError,
			RespJSON: `{"code":"general","message":"internal server error"}`,
			Fetches:  1,
		},
		"Error returned by DB.FetchGroupMaintainedDocumentIDs": {
			DB:       maintainedFails(stubGroupDB(nil)),
			GroupID:  _groupID.String(),
			RespCode: http.StatusInternalServerError,
			RespJSON: `{"code":"general","message":"internal server error"}`,
			Fetches:  1,
		},
		"Error returned by DB.DeleteAccessGroup": {
			DB: func() *DBMock {
				db := stubGroupDB(nil)
				db.DeleteAccessGroupFunc = func(context.Context, xid.ID, string) error {
					return assert.AnError
				}

				return db
			}(),
			GroupID:  _groupID.String(),
			RespCode: http.StatusInternalServerError,
			RespJSON: `{"code":"general","message":"internal server error"}`,
			Fetches:  1,
			Deletes:  1,
		},
		"Successful deletion": {
			DB:       stubGroupDB(nil),
			GroupID:  _groupID.String(),
			RespCode: http.StatusNoContent,
			Fetches:  1,
			Deletes:  1,
			Resets:   1,
			Notifies: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			realtime := &ConnectionResetterMock{}
			tree := &TreeNotifierMock{}
			tags := &TagNotifierMock{}
			maintainers := &MaintainersNotifierMock{}
			hdl := Handler{
				log:         slog.New(slog.DiscardHandler),
				db:          c.DB,
				realtime:    realtime,
				tree:        tree,
				tags:        tags,
				maintainers: maintainers,
			}
			rec := serve(hdl.DeleteAccessGroup, "", c.GroupID, c.NoSession)

			assert.Equal(t, c.RespCode, rec.Code)
			assertMaintainersNotified(t, c.DB, maintainers, c.RespCode == http.StatusNoContent)

			gg := c.DB.FetchAccessGroupCalls()
			require.Len(t, gg, c.Fetches)

			if c.Fetches > 0 {
				assert.Equal(t, _groupID, gg[0].ID)
				assert.Equal(t, "org1", gg[0].OrganizationID)
			}

			ff := c.DB.DeleteAccessGroupCalls()
			require.Len(t, ff, c.Deletes)

			rr := realtime.ResetConnectionsCalls()
			require.Len(t, rr, c.Resets)

			tt := tree.NotifyTreeChangeCalls()
			require.Len(t, tt, c.Notifies)

			tg := tags.NotifyTreeChangeCalls()
			require.Len(t, tg, c.Notifies)

			if c.RespJSON != "" {
				assert.JSONEq(t, c.RespJSON, rec.Body.String())

				return
			}

			assert.Zero(t, rec.Body.Len())
			assert.Equal(t, "org1", tt[0].OrganizationID)
			assert.False(t, tt[0].ParentID.Valid)
			assert.Equal(t, "org1", tg[0].OrganizationID)
			assert.Equal(t, _groupID, ff[0].ID)
			assert.Equal(t, "org1", ff[0].OrganizationID)
			assert.Empty(t, rr[0].DocumentIDs)
			assert.Equal(t, []string{"u3"}, rr[0].UserIDs)
		})
	}
}

func Test_Handler_resetUserConnections(t *testing.T) {
	cc := map[string]struct {
		ResetErr error
		Log      string
	}{
		"Error returned by ConnectionResetter.ResetConnections": {
			ResetErr: assert.AnError,
			Log:      "cannot reset user connections",
		},
		"Successful reset": {},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer

			realtime := &ConnectionResetterMock{
				ResetConnectionsFunc: func(context.Context, []xid.ID, []string) error {
					return c.ResetErr
				},
			}
			hdl := Handler{log: slog.New(slog.NewTextHandler(&buf, nil)), realtime: realtime}

			// the request is gone, but the reset still runs.
			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			hdl.resetUserConnections(ctx, []string{"u1"})

			rr := realtime.ResetConnectionsCalls()
			require.Len(t, rr, 1)
			assert.NoError(t, rr[0].Ctx.Err())
			assert.Empty(t, rr[0].DocumentIDs)
			assert.Equal(t, []string{"u1"}, rr[0].UserIDs)

			if c.Log == "" {
				assert.Empty(t, buf.String())
				return
			}

			assert.Contains(t, buf.String(), c.Log)
		})
	}
}

func Test_Handler_notifyListChange(t *testing.T) {
	tree := &TreeNotifierMock{}
	tags := &TagNotifierMock{}
	hdl := Handler{tree: tree, tags: tags}

	hdl.notifyListChange("org1")

	tt := tree.NotifyTreeChangeCalls()
	require.Len(t, tt, 1)
	assert.Equal(t, "org1", tt[0].OrganizationID)
	assert.False(t, tt[0].ParentID.Valid)

	tg := tags.NotifyTreeChangeCalls()
	require.Len(t, tg, 1)
	assert.Equal(t, "org1", tg[0].OrganizationID)
}
