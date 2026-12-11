package group

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/guregu/null/v5"
	groupCore "github.com/oxynote/oxynote/server/core/internal/access/group"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	"github.com/oxynote/oxynote/server/core/internal/storage"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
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

// _testPNG is a data prefix carrying the PNG magic bytes so content
// sniffing classifies it as an image.
var _testPNG = append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{1}, 1024)...)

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
	storer := &StorerMock{}
	realtime := &ConnectionResetterMock{}
	tree := &TreeNotifierMock{}
	tags := &TagNotifierMock{}
	maintainers := &MaintainersNotifierMock{}
	hdl := NewHandler(slog.New(slog.DiscardHandler), db, storer, realtime, tree, tags, maintainers, "loc")

	require.NotNil(t, hdl)
	assert.NotNil(t, hdl.log)
	assert.Equal(t, db, hdl.db)
	assert.Equal(t, storer, hdl.storer)
	assert.Equal(t, realtime, hdl.realtime)
	assert.Equal(t, tree, hdl.tree)
	assert.Equal(t, tags, hdl.tags)
	assert.Equal(t, maintainers, hdl.maintainers)
	assert.Equal(t, "loc", hdl.publicURL)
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
						Image:          null.StringFrom("loc/image"),
						UserIDs:        []string{"u1", "u2"},
						CreatedAt:      time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
						UpdatedAt:      time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
					}}, nil
				},
			},
			RespCode: http.StatusOK,
			RespJSON: `[{"id":"` + _groupID.String() + `","organizationId":"org1","name":"Writers","image":"loc/image","userIds":["u1","u2"],` +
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

// withImage makes the fetched group carry an image.
func withImage(db *DBMock) *DBMock {
	fetch := db.FetchAccessGroupFunc
	db.FetchAccessGroupFunc = func(ctx context.Context, id xid.ID, organizationID string) (*groupCore.Group, error) {
		g, err := fetch(ctx, id, organizationID)
		if err != nil {
			return nil, err
		}

		g.Image = null.StringFrom("loc/image")

		return g, nil
	}

	return db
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
		DB           *DBMock
		Storer       *StorerMock
		NoSession    bool
		GroupID      string
		RespCode     int
		RespJSON     string
		Fetches      int
		Deletes      int
		ImageDeletes int
		Resets       int
		Notifies     int
		Log          string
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
		"Error returned by Storer.Delete": {
			DB: withImage(stubGroupDB(nil)),
			Storer: &StorerMock{
				DeleteFunc: func(context.Context, string, string) error {
					return assert.AnError
				},
			},
			GroupID:      _groupID.String(),
			RespCode:     http.StatusNoContent,
			Fetches:      1,
			Deletes:      1,
			ImageDeletes: 1,
			Resets:       1,
			Notifies:     1,
			Log:          "cannot delete access group image",
		},
		"Successful deletion of a group with an image": {
			DB:           withImage(stubGroupDB(nil)),
			GroupID:      _groupID.String(),
			RespCode:     http.StatusNoContent,
			Fetches:      1,
			Deletes:      1,
			ImageDeletes: 1,
			Resets:       1,
			Notifies:     1,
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

			var buf bytes.Buffer

			storer := c.Storer
			if storer == nil {
				storer = &StorerMock{}
			}

			realtime := &ConnectionResetterMock{}
			tree := &TreeNotifierMock{}
			tags := &TagNotifierMock{}
			maintainers := &MaintainersNotifierMock{}
			hdl := Handler{
				log:         slog.New(slog.NewTextHandler(&buf, nil)),
				db:          c.DB,
				storer:      storer,
				realtime:    realtime,
				tree:        tree,
				tags:        tags,
				maintainers: maintainers,
			}
			rec := serve(hdl.DeleteAccessGroup, "", c.GroupID, c.NoSession)

			assert.Equal(t, c.RespCode, rec.Code)

			if c.Log != "" {
				assert.Contains(t, buf.String(), c.Log)
			}

			dd := storer.DeleteCalls()
			require.Len(t, dd, c.ImageDeletes)

			if c.ImageDeletes > 0 {
				assert.Equal(t, "organizations/org1/access-groups/images", dd[0].Folder)
				assert.Equal(t, _groupID.String(), dd[0].ID)
			}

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
			assert.Equal(t, "org1", tg[0].OrganizationID)
			assert.Equal(t, _groupID, ff[0].ID)
			assert.Equal(t, "org1", ff[0].OrganizationID)
			assert.Empty(t, rr[0].DocumentIDs)
			assert.Equal(t, []string{"u3"}, rr[0].UserIDs)
		})
	}
}

func Test_Handler_UploadAccessGroupImage(t *testing.T) {
	type check func(*testing.T, *DBMock, *StorerMock, *httptest.ResponseRecorder, string)

	checks := func(cc ...check) []check { return cc }

	hasResp := func(code int, body string) check {
		return func(t *testing.T, _ *DBMock, _ *StorerMock, rec *httptest.ResponseRecorder, _ string) {
			testutil.AssertResponse(t, rec, code, body)
		}
	}

	hasLog := func(msg string) check {
		return func(t *testing.T, _ *DBMock, _ *StorerMock, _ *httptest.ResponseRecorder, log string) {
			assert.Contains(t, log, msg)
		}
	}

	wasFetchAccessGroupCalled := func(count int) check {
		return func(t *testing.T, db *DBMock, _ *StorerMock, _ *httptest.ResponseRecorder, _ string) {
			ff := db.FetchAccessGroupCalls()
			require.Len(t, ff, count)

			if count == 0 {
				return
			}

			assert.Equal(t, _groupID, ff[0].ID)
			assert.Equal(t, "org1", ff[0].OrganizationID)
		}
	}

	wasUploadCalled := func(count int) check {
		return func(t *testing.T, _ *DBMock, storer *StorerMock, _ *httptest.ResponseRecorder, _ string) {
			ff := storer.UploadCalls()
			require.Len(t, ff, count)

			if count == 0 {
				return
			}

			assert.Equal(t, "organizations/org1/access-groups/images", ff[0].Folder)
			assert.Equal(t, _groupID.String(), ff[0].ID)
			assert.Equal(t, _testPNG, ff[0].Data)
			assert.Equal(t, "image/png", ff[0].ContentType)
		}
	}

	wasUpdateAccessGroupImageCalled := func(count int) check {
		return func(t *testing.T, db *DBMock, _ *StorerMock, _ *httptest.ResponseRecorder, _ string) {
			ff := db.UpdateAccessGroupImageCalls()
			require.Len(t, ff, count)

			if count == 0 {
				return
			}

			assert.Equal(t, _groupID, ff[0].ID)
			assert.Equal(t, "org1", ff[0].OrganizationID)
			assert.Regexp(t, `^loc/api/access-groups/`+_groupID.String()+`/image\?v=\d{14}$`, ff[0].Image)
		}
	}

	wasDeleteCalled := func(count int) check {
		return func(t *testing.T, _ *DBMock, storer *StorerMock, _ *httptest.ResponseRecorder, _ string) {
			ff := storer.DeleteCalls()
			require.Len(t, ff, count)

			if count == 0 {
				return
			}

			assert.Equal(t, "organizations/org1/access-groups/images", ff[0].Folder)
			assert.Equal(t, _groupID.String(), ff[0].ID)
		}
	}

	cc := map[string]struct {
		DB        *DBMock
		Storer    *StorerMock
		NoSession bool
		GroupID   string
		NoFile    bool
		// Content is the multipart file's bytes; nil sends a PNG.
		Content []byte
		Checks  []check
	}{
		"No session in context": {
			DB:        &DBMock{},
			Storer:    &StorerMock{},
			NoSession: true,
			GroupID:   _groupID.String(),
			Checks: checks(
				hasResp(http.StatusUnauthorized, `{"code":"account.not_authenticated","message":"not authenticated"}`),
				wasFetchAccessGroupCalled(0),
				wasUploadCalled(0),
			),
		},
		"Malformed group id": {
			DB:      &DBMock{},
			Storer:  &StorerMock{},
			GroupID: "not-an-xid",
			Checks: checks(
				hasResp(http.StatusNotFound, `{"code":"general","message":"not found"}`),
				wasFetchAccessGroupCalled(0),
				wasUploadCalled(0),
			),
		},
		"Error returned by DB.FetchAccessGroup": {
			DB:      stubGroupDB(errutil.ErrNotFound),
			Storer:  &StorerMock{},
			GroupID: _groupID.String(),
			Checks: checks(
				hasResp(http.StatusNotFound, `{"code":"general","message":"not found"}`),
				wasFetchAccessGroupCalled(1),
				wasUploadCalled(0),
				wasUpdateAccessGroupImageCalled(0),
			),
		},
		"Missing multipart image field": {
			DB:      stubGroupDB(nil),
			Storer:  &StorerMock{},
			GroupID: _groupID.String(),
			NoFile:  true,
			Checks: checks(
				hasResp(http.StatusBadRequest, `{"code":"request.invalid_form","message":"invalid form data"}`),
				wasUploadCalled(0),
				wasUpdateAccessGroupImageCalled(0),
			),
		},
		"Error returned by storage.ReadObject": {
			DB:      stubGroupDB(nil),
			Storer:  &StorerMock{},
			GroupID: _groupID.String(),
			Content: []byte("plain text data"),
			Checks: checks(
				hasResp(http.StatusBadRequest, `{"code":"storage.invalid_content_type","message":"invalid content type"}`),
				wasUploadCalled(0),
				wasUpdateAccessGroupImageCalled(0),
			),
		},
		"Error returned by Storer.Upload": {
			DB: stubGroupDB(nil),
			Storer: &StorerMock{
				UploadFunc: func(context.Context, string, string, []byte, string) error {
					return assert.AnError
				},
			},
			GroupID: _groupID.String(),
			Checks: checks(
				hasResp(http.StatusInternalServerError, `{"code":"general","message":"internal server error"}`),
				wasUploadCalled(1),
				wasUpdateAccessGroupImageCalled(0),
				wasDeleteCalled(0),
			),
		},
		"Error returned by DB.UpdateAccessGroupImage": {
			DB: func() *DBMock {
				db := stubGroupDB(nil)
				db.UpdateAccessGroupImageFunc = func(context.Context, xid.ID, string, string) error {
					return assert.AnError
				}

				return db
			}(),
			Storer:  &StorerMock{},
			GroupID: _groupID.String(),
			Checks: checks(
				hasResp(http.StatusInternalServerError, `{"code":"general","message":"internal server error"}`),
				wasUploadCalled(1),
				wasUpdateAccessGroupImageCalled(1),
				wasDeleteCalled(1),
			),
		},
		"Error returned by Storer.Delete": {
			DB: func() *DBMock {
				db := stubGroupDB(nil)
				db.UpdateAccessGroupImageFunc = func(context.Context, xid.ID, string, string) error {
					return assert.AnError
				}

				return db
			}(),
			Storer: &StorerMock{
				DeleteFunc: func(context.Context, string, string) error {
					return assert.AnError
				},
			},
			GroupID: _groupID.String(),
			Checks: checks(
				hasResp(http.StatusInternalServerError, `{"code":"general","message":"internal server error"}`),
				hasLog("deleting object after DB failure"),
				wasUploadCalled(1),
				wasUpdateAccessGroupImageCalled(1),
				wasDeleteCalled(1),
			),
		},
		"Successful upload": {
			DB:      stubGroupDB(nil),
			Storer:  &StorerMock{},
			GroupID: _groupID.String(),
			Checks: checks(
				func(t *testing.T, _ *DBMock, _ *StorerMock, rec *httptest.ResponseRecorder, _ string) {
					assert.Equal(t, http.StatusCreated, rec.Code)
					assert.Zero(t, rec.Body.Len(), rec.Body.String())
					assert.Regexp(t, `^loc/api/access-groups/`+_groupID.String()+`/image\?v=\d{14}$`, rec.Header().Get("Location"))
				},
				wasFetchAccessGroupCalled(1),
				wasUploadCalled(1),
				wasUpdateAccessGroupImageCalled(1),
				wasDeleteCalled(0),
			),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer

			hdl := Handler{
				log:       slog.New(slog.NewTextHandler(&buf, nil)),
				db:        c.DB,
				storer:    c.Storer,
				publicURL: "loc",
			}

			var (
				body        io.Reader = http.NoBody
				contentType string
			)

			if !c.NoFile {
				content := c.Content
				if content == nil {
					content = _testPNG
				}

				body, contentType = testutil.MultipartBody(t, "image", "img.png", content)
			}

			req := httptest.NewRequest(http.MethodPut, "http://test.com/", body)

			if contentType != "" {
				req.Header.Set("Content-Type", contentType)
			}

			ctx := testutil.AddChiCtx(req.Context(), "groupId", c.GroupID)

			if !c.NoSession {
				ctx = auth.AddSessionToContext(ctx, auth.Session{
					UserID:               "u1",
					ActiveOrganizationID: "org1",
				})
			}

			rec := httptest.NewRecorder()

			hdl.UploadAccessGroupImage(rec, req.WithContext(ctx))

			for _, ch := range c.Checks {
				ch(t, c.DB, c.Storer, rec, buf.String())
			}
		})
	}
}

func Test_Handler_RetrieveAccessGroupImage(t *testing.T) {
	type check func(*testing.T, *DBMock, *StorerMock, *httptest.ResponseRecorder)

	checks := func(cc ...check) []check { return cc }

	hasResp := func(code int, body string) check {
		return func(t *testing.T, _ *DBMock, _ *StorerMock, rec *httptest.ResponseRecorder) {
			testutil.AssertResponse(t, rec, code, body)
		}
	}

	wasFetchAccessGroupCalled := func(count int) check {
		return func(t *testing.T, db *DBMock, _ *StorerMock, _ *httptest.ResponseRecorder) {
			ff := db.FetchAccessGroupCalls()
			require.Len(t, ff, count)

			if count == 0 {
				return
			}

			assert.Equal(t, _groupID, ff[0].ID)
			assert.Equal(t, "org1", ff[0].OrganizationID)
		}
	}

	wasRetrieveCalled := func(count int) check {
		return func(t *testing.T, _ *DBMock, storer *StorerMock, _ *httptest.ResponseRecorder) {
			ff := storer.RetrieveCalls()
			require.Len(t, ff, count)

			if count == 0 {
				return
			}

			assert.Equal(t, "organizations/org1/access-groups/images", ff[0].Folder)
			assert.Equal(t, _groupID.String(), ff[0].ID)
		}
	}

	cc := map[string]struct {
		DB        *DBMock
		Storer    *StorerMock
		NoSession bool
		GroupID   string
		Checks    []check
	}{
		"No session in context": {
			DB:        &DBMock{},
			Storer:    &StorerMock{},
			NoSession: true,
			GroupID:   _groupID.String(),
			Checks: checks(
				hasResp(http.StatusUnauthorized, `{"code":"account.not_authenticated","message":"not authenticated"}`),
				wasFetchAccessGroupCalled(0),
				wasRetrieveCalled(0),
			),
		},
		"Malformed group id": {
			DB:      &DBMock{},
			Storer:  &StorerMock{},
			GroupID: "not-an-xid",
			Checks: checks(
				hasResp(http.StatusNotFound, `{"code":"general","message":"not found"}`),
				wasFetchAccessGroupCalled(0),
				wasRetrieveCalled(0),
			),
		},
		"Error returned by DB.FetchAccessGroup": {
			DB:      stubGroupDB(errutil.ErrNotFound),
			Storer:  &StorerMock{},
			GroupID: _groupID.String(),
			Checks: checks(
				hasResp(http.StatusNotFound, `{"code":"general","message":"not found"}`),
				wasFetchAccessGroupCalled(1),
				wasRetrieveCalled(0),
			),
		},
		"Error returned by Storer.Retrieve": {
			DB: stubGroupDB(nil),
			Storer: &StorerMock{
				RetrieveFunc: func(context.Context, string, string) (*storage.ObjectInfo, bool, error) {
					return nil, false, assert.AnError
				},
			},
			GroupID: _groupID.String(),
			Checks: checks(
				hasResp(http.StatusInternalServerError, `{"code":"general","message":"internal server error"}`),
				wasRetrieveCalled(1),
			),
		},
		"Image not found": {
			DB: stubGroupDB(nil),
			Storer: &StorerMock{
				RetrieveFunc: func(context.Context, string, string) (*storage.ObjectInfo, bool, error) {
					return nil, false, nil
				},
			},
			GroupID: _groupID.String(),
			Checks: checks(
				hasResp(http.StatusNotFound, `{"code":"general","message":"not found"}`),
				wasRetrieveCalled(1),
			),
		},
		"Successful retrieval": {
			DB: stubGroupDB(nil),
			Storer: &StorerMock{
				RetrieveFunc: func(context.Context, string, string) (*storage.ObjectInfo, bool, error) {
					return &storage.ObjectInfo{
						Body:        io.NopCloser(strings.NewReader("img-data")),
						ETag:        "etag1",
						ContentType: "image/png",
					}, true, nil
				},
			},
			GroupID: _groupID.String(),
			Checks: checks(
				func(t *testing.T, _ *DBMock, _ *StorerMock, rec *httptest.ResponseRecorder) {
					assert.Equal(t, http.StatusOK, rec.Code)
					assert.Equal(t, "img-data", rec.Body.String())
					assert.Equal(t, "etag1", rec.Header().Get("ETag"))
					assert.Equal(t, "image/png", rec.Header().Get("Content-Type"))
				},
				wasFetchAccessGroupCalled(1),
				wasRetrieveCalled(1),
			),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			hdl := Handler{
				log:    slog.New(slog.DiscardHandler),
				db:     c.DB,
				storer: c.Storer,
			}

			req := httptest.NewRequest(http.MethodGet, "http://test.com/", http.NoBody)
			ctx := testutil.AddChiCtx(req.Context(), "groupId", c.GroupID)

			if !c.NoSession {
				ctx = auth.AddSessionToContext(ctx, auth.Session{
					UserID:               "u1",
					ActiveOrganizationID: "org1",
				})
			}

			rec := httptest.NewRecorder()

			hdl.RetrieveAccessGroupImage(rec, req.WithContext(ctx))

			for _, ch := range c.Checks {
				ch(t, c.DB, c.Storer, rec)
			}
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

	tg := tags.NotifyTreeChangeCalls()
	require.Len(t, tg, 1)
	assert.Equal(t, "org1", tg[0].OrganizationID)
}
