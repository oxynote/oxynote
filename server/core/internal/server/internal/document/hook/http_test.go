package hook

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	hookCore "github.com/oxynote/oxynote/server/core/internal/document/hook"
	"github.com/oxynote/oxynote/server/core/internal/document/hook/processor"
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

// fixed IDs used across test requests.
var (
	_documentID = xid.New()
	_branchID   = xid.New()
	_hookID     = xid.New()
)

func Test_NewHandler(t *testing.T) {
	t.Parallel()

	db := &DBMock{}
	am := &AccessManagerMock{}
	man := &ManagerMock{}

	hdl := NewHandler(slog.New(slog.DiscardHandler), db, am, man)
	require.NotNil(t, hdl)
	assert.NotNil(t, hdl.log)
	assert.Same(t, db, hdl.db)
	assert.Same(t, am, hdl.access)
	assert.Same(t, man, hdl.hookMan)
}

func Test_Handler_FetchDocumentHooks(t *testing.T) {
	type check func(*testing.T, *DBMock, *httptest.ResponseRecorder)

	checks := func(cc ...check) []check { return cc }

	hasResp := func(code int, body string) check {
		return func(t *testing.T, _ *DBMock, rec *httptest.ResponseRecorder) {
			testutil.AssertResponse(t, rec, code, body)
		}
	}

	wasFetchDocumentCalled := func(count int) check {
		return func(t *testing.T, db *DBMock, _ *httptest.ResponseRecorder) {
			ff := db.FetchDocumentByBranchIDCalls()
			require.Len(t, ff, count)

			if count == 0 {
				return
			}

			assert.Equal(t, _branchID, ff[0].BranchID)
			assert.Equal(t, "org1", ff[0].OrganizationID)
		}
	}

	wasFetchCalled := func(count int) check {
		return func(t *testing.T, db *DBMock, _ *httptest.ResponseRecorder) {
			ff := db.FetchDocumentHooksByBranchIDCalls()
			require.Len(t, ff, count)

			if count == 0 {
				return
			}

			assert.Equal(t, _branchID, ff[0].BranchID)
			assert.Equal(t, "org1", ff[0].OrganizationID)
		}
	}

	cc := map[string]struct {
		DB        *DBMock
		NoSession bool
		OmitID    bool
		Query     string
		Checks    []check
	}{
		"No session in context": {
			DB:        &DBMock{},
			NoSession: true,
			Query:     "?branchId=" + _branchID.String(),
			Checks: checks(
				hasResp(http.StatusUnauthorized, `{"code":"account.not_authenticated","message":"not authenticated"}`),
				wasFetchDocumentCalled(0),
				wasFetchCalled(0),
			),
		},
		"Missing document ID parameter": {
			DB:     &DBMock{},
			OmitID: true,
			Query:  "?branchId=" + _branchID.String(),
			Checks: checks(
				hasResp(http.StatusNotFound, `{"code":"general","message":"not found"}`),
				wasFetchDocumentCalled(0),
				wasFetchCalled(0),
			),
		},
		"Invalid branch ID query parameter": {
			DB:    &DBMock{},
			Query: "?branchId=bogus",
			Checks: checks(
				hasResp(http.StatusBadRequest, `{"code":"request.invalid_form","message":"invalid form data"}`),
				wasFetchDocumentCalled(0),
				wasFetchCalled(0),
			),
		},
		"Error returned by DB.FetchDocumentByBranchID": {
			DB: &DBMock{
				FetchDocumentByBranchIDFunc: func(context.Context, xid.ID, string) (*document.Document, error) {
					return nil, errors.New("boom")
				},
			},
			Query: "?branchId=" + _branchID.String(),
			Checks: checks(
				hasResp(http.StatusInternalServerError, `{"code":"general","message":"internal server error"}`),
				wasFetchDocumentCalled(1),
				wasFetchCalled(0),
			),
		},
		"Branch belongs to another document": {
			DB: &DBMock{
				FetchDocumentByBranchIDFunc: func(context.Context, xid.ID, string) (*document.Document, error) {
					return &document.Document{ID: xid.New()}, nil
				},
			},
			Query: "?branchId=" + _branchID.String(),
			Checks: checks(
				hasResp(http.StatusNotFound, `{"code":"document.branch_mismatch","message":"branch does not belong to the document"}`),
				wasFetchDocumentCalled(1),
				wasFetchCalled(0),
			),
		},
		"Error returned by DB.FetchDocumentHooksByBranchID": {
			DB: &DBMock{
				FetchDocumentByBranchIDFunc: func(context.Context, xid.ID, string) (*document.Document, error) {
					return &document.Document{ID: _documentID}, nil
				},
				FetchDocumentHooksByBranchIDFunc: func(context.Context, xid.ID, string) ([]hookCore.Hook, error) {
					return nil, errors.New("boom")
				},
			},
			Query: "?branchId=" + _branchID.String(),
			Checks: checks(
				hasResp(http.StatusInternalServerError, `{"code":"general","message":"internal server error"}`),
				wasFetchDocumentCalled(1),
				wasFetchCalled(1),
			),
		},
		"Successful fetch": {
			DB: &DBMock{
				FetchDocumentByBranchIDFunc: func(context.Context, xid.ID, string) (*document.Document, error) {
					return &document.Document{ID: _documentID}, nil
				},
				FetchDocumentHooksByBranchIDFunc: func(context.Context, xid.ID, string) ([]hookCore.Hook, error) {
					return []hookCore.Hook{
						{
							ID:             _hookID,
							Type:           hookCore.TypeScheduledReminder,
							DocumentID:     null.ValueFrom(_documentID),
							OrganizationID: null.StringFrom("org1"),
							BranchID:       null.ValueFrom(_branchID),
							Settings:       processor.Settings(`{"duration":"24h"}`),
						},
					}, nil
				},
			},
			Query: "?branchId=" + _branchID.String(),
			Checks: checks(
				func(t *testing.T, _ *DBMock, rec *httptest.ResponseRecorder) {
					assert.Equal(t, http.StatusOK, rec.Code)
					assert.Contains(t, rec.Body.String(), _hookID.String())
				},
				wasFetchDocumentCalled(1),
				wasFetchCalled(1),
			),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			hdl := Handler{
				log: slog.New(slog.DiscardHandler),
				db:  c.DB,
			}

			req := httptest.NewRequest(http.MethodGet, "http://test.com/"+c.Query, http.NoBody)

			ctx := req.Context()

			if !c.NoSession {
				ctx = auth.AddSessionToContext(ctx, auth.Session{
					UserID:               "u1",
					ActiveOrganizationID: "org1",
				})
			}

			if !c.OmitID {
				ctx = testutil.AddChiCtx(ctx, "documentId", _documentID.String())
			}

			rec := httptest.NewRecorder()

			hdl.FetchDocumentHooks(rec, req.WithContext(ctx))

			for _, ch := range c.Checks {
				ch(t, c.DB, rec)
			}
		})
	}
}

// hookRequest builds a request carrying a session and the path parameters
// a hook route reads, unless the respective omit flags are set.
func hookRequest(method, body string, noSession, omitDoc, omitHook bool) *http.Request {
	req := httptest.NewRequest(method, "http://test.com/", strings.NewReader(body))

	ctx := req.Context()

	if !noSession {
		ctx = auth.AddSessionToContext(ctx, auth.Session{
			UserID:               "u1",
			ActiveOrganizationID: "org1",
		})
	}

	if !omitDoc {
		ctx = testutil.AddChiCtx(ctx, "documentId", _documentID.String())
	}

	if !omitHook {
		ctx = testutil.AddChiCtx(ctx, "hookId", _hookID.String())
	}

	return req.WithContext(ctx)
}

func Test_Handler_CreateDocumentHook(t *testing.T) {
	validBody := `{"type":"scheduled-reminder","branchId":"` + _branchID.String() + `","settings":{"duration":"24h"}}`

	cc := map[string]struct {
		Man       *ManagerMock
		NoSession bool
		OmitDoc   bool
		Body      string
		RespCode  int
		RespBody  string
		Creates   int
	}{
		"No session in context": {
			Man:       &ManagerMock{},
			NoSession: true,
			Body:      validBody,
			RespCode:  http.StatusUnauthorized,
			RespBody:  `{"code":"account.not_authenticated","message":"not authenticated"}`,
		},
		"Missing document ID parameter": {
			Man:      &ManagerMock{},
			OmitDoc:  true,
			Body:     validBody,
			RespCode: http.StatusNotFound,
		},
		"Invalid JSON body": {
			Man:      &ManagerMock{},
			Body:     "{",
			RespCode: http.StatusBadRequest,
			RespBody: `{"code":"request.invalid_json","message":"invalid JSON body"}`,
		},
		"Invalid hook type": {
			Man:      &ManagerMock{},
			Body:     `{"type":"bogus","branchId":"` + _branchID.String() + `","settings":{}}`,
			RespCode: http.StatusBadRequest,
			RespBody: `{"code":"document_hook.invalid_type","message":"invalid hook type"}`,
		},
		"Error returned by Manager.CreateHook": {
			Man: &ManagerMock{
				CreateHookFunc: func(context.Context, hookCore.CreateInput, xid.ID, string, activity.Actor) (*hookCore.Hook, error) {
					return nil, errors.New("boom")
				},
			},
			Body:     validBody,
			RespCode: http.StatusInternalServerError,
			Creates:  1,
		},
		"Successful creation on a block": {
			Man: &ManagerMock{
				CreateHookFunc: func(context.Context, hookCore.CreateInput, xid.ID, string, activity.Actor) (*hookCore.Hook, error) {
					return &hookCore.Hook{
						ID:             _hookID,
						Type:           hookCore.TypeScheduledReminder,
						DocumentID:     null.ValueFrom(_documentID),
						OrganizationID: null.StringFrom("org1"),
						BranchID:       null.ValueFrom(_branchID),
						Settings:       processor.Settings(`{"duration":"24h"}`),
					}, nil
				},
			},
			Body:     `{"type":"scheduled-reminder","branchId":"` + _branchID.String() + `","blockId":"b1","settings":{"duration":"24h"}}`,
			RespCode: http.StatusCreated,
			Creates:  1,
		},
		"Successful creation": {
			Man: &ManagerMock{
				CreateHookFunc: func(context.Context, hookCore.CreateInput, xid.ID, string, activity.Actor) (*hookCore.Hook, error) {
					return &hookCore.Hook{
						ID:             _hookID,
						Type:           hookCore.TypeScheduledReminder,
						DocumentID:     null.ValueFrom(_documentID),
						OrganizationID: null.StringFrom("org1"),
						BranchID:       null.ValueFrom(_branchID),
						Settings:       processor.Settings(`{"duration":"24h"}`),
					}, nil
				},
			},
			Body:     validBody,
			RespCode: http.StatusCreated,
			Creates:  1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			hdl := NewHandler(slog.New(slog.DiscardHandler), &DBMock{}, &AccessManagerMock{}, c.Man)

			rec := httptest.NewRecorder()

			hdl.CreateDocumentHook(rec, hookRequest(http.MethodPost, c.Body, c.NoSession, c.OmitDoc, true))

			assert.Equal(t, c.RespCode, rec.Code)

			if c.RespBody != "" {
				assert.JSONEq(t, c.RespBody, rec.Body.String())
			}

			ff := c.Man.CreateHookCalls()
			require.Len(t, ff, c.Creates)

			if c.Creates > 0 {
				assert.Equal(t, _branchID, ff[0].Ci.BranchID)
				assert.Equal(t, hookCore.TypeScheduledReminder, ff[0].Ci.Type)
				assert.Equal(t, _documentID, ff[0].DocumentID)
				assert.Equal(t, "org1", ff[0].OrganizationID)
				assert.Equal(t, activity.UserActor("u1"), ff[0].Actor)
			}
		})
	}
}

func Test_Handler_UpdateDocumentHook(t *testing.T) {
	validBody := `{"settings":{"duration":"48h"}}`

	cc := map[string]struct {
		Man       *ManagerMock
		NoSession bool
		OmitDoc   bool
		OmitHook  bool
		Body      string
		RespCode  int
		RespBody  string
		Updates   int
	}{
		"No session in context": {
			Man:       &ManagerMock{},
			NoSession: true,
			Body:      validBody,
			RespCode:  http.StatusUnauthorized,
		},
		"Missing document ID parameter": {
			Man:      &ManagerMock{},
			OmitDoc:  true,
			Body:     validBody,
			RespCode: http.StatusNotFound,
		},
		"Missing hook ID parameter": {
			Man:      &ManagerMock{},
			OmitHook: true,
			Body:     validBody,
			RespCode: http.StatusNotFound,
		},
		"Hook of another document": {
			Man: &ManagerMock{
				UpdateHookFunc: func(context.Context, xid.ID, xid.ID, string, hookCore.UpdateInput, activity.Actor) (*hookCore.Hook, error) {
					return nil, hookCore.ErrHookMismatch
				},
			},
			Body:     validBody,
			RespCode: http.StatusNotFound,
			RespBody: `{"code":"document.hook_mismatch","message":"hook does not belong to the document"}`,
			Updates:  1,
		},
		"Invalid JSON body": {
			Man:      &ManagerMock{},
			Body:     "{",
			RespCode: http.StatusBadRequest,
		},
		"Error returned by Manager.UpdateHook": {
			Man: &ManagerMock{
				UpdateHookFunc: func(context.Context, xid.ID, xid.ID, string, hookCore.UpdateInput, activity.Actor) (*hookCore.Hook, error) {
					return nil, hookCore.ErrUpstreamUnavailable
				},
			},
			Body:     validBody,
			RespCode: http.StatusFailedDependency,
			RespBody: `{"code":"document_hook.upstream_unavailable","message":"the service the hook checks is unavailable"}`,
			Updates:  1,
		},
		"Successful update": {
			Man: &ManagerMock{
				UpdateHookFunc: func(context.Context, xid.ID, xid.ID, string, hookCore.UpdateInput, activity.Actor) (*hookCore.Hook, error) {
					return &hookCore.Hook{
						ID:             _hookID,
						Type:           hookCore.TypeScheduledReminder,
						DocumentID:     null.ValueFrom(_documentID),
						OrganizationID: null.StringFrom("org1"),
						BranchID:       null.ValueFrom(_branchID),
						Settings:       processor.Settings(`{"duration":"24h"}`),
					}, nil
				},
			},
			Body:     validBody,
			RespCode: http.StatusOK,
			Updates:  1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			hdl := NewHandler(slog.New(slog.DiscardHandler), &DBMock{}, &AccessManagerMock{}, c.Man)

			rec := httptest.NewRecorder()

			hdl.UpdateDocumentHook(rec, hookRequest(http.MethodPut, c.Body, c.NoSession, c.OmitDoc, c.OmitHook))

			assert.Equal(t, c.RespCode, rec.Code)

			if c.RespBody != "" {
				assert.JSONEq(t, c.RespBody, rec.Body.String())
			}

			ff := c.Man.UpdateHookCalls()
			require.Len(t, ff, c.Updates)

			if c.Updates > 0 {
				assert.Equal(t, _hookID, ff[0].ID)
				assert.Equal(t, _documentID, ff[0].DocumentID)
				assert.Equal(t, "org1", ff[0].OrganizationID)
				assert.JSONEq(t, `{"duration":"48h"}`, string(ff[0].UI.Settings))
				assert.Equal(t, activity.UserActor("u1"), ff[0].Actor)
			}
		})
	}
}

func Test_Handler_ResetDocumentHook(t *testing.T) {
	cc := map[string]struct {
		Man       *ManagerMock
		NoSession bool
		OmitDoc   bool
		OmitHook  bool
		RespCode  int
		Resets    int
	}{
		"No session in context": {
			Man:       &ManagerMock{},
			NoSession: true,
			RespCode:  http.StatusUnauthorized,
		},
		"Missing document ID parameter": {
			Man:      &ManagerMock{},
			OmitDoc:  true,
			RespCode: http.StatusNotFound,
		},
		"Missing hook ID parameter": {
			Man:      &ManagerMock{},
			OmitHook: true,
			RespCode: http.StatusNotFound,
		},
		"Hook of another document": {
			Man: &ManagerMock{
				ResetHookFunc: func(context.Context, xid.ID, xid.ID, string, activity.Actor) (*hookCore.Hook, error) {
					return nil, hookCore.ErrHookMismatch
				},
			},
			RespCode: http.StatusNotFound,
			Resets:   1,
		},
		"Error returned by Manager.ResetHook": {
			Man: &ManagerMock{
				ResetHookFunc: func(context.Context, xid.ID, xid.ID, string, activity.Actor) (*hookCore.Hook, error) {
					return nil, errors.New("boom")
				},
			},
			RespCode: http.StatusInternalServerError,
			Resets:   1,
		},
		"Successful reset": {
			Man: &ManagerMock{
				ResetHookFunc: func(context.Context, xid.ID, xid.ID, string, activity.Actor) (*hookCore.Hook, error) {
					return &hookCore.Hook{
						ID:             _hookID,
						Type:           hookCore.TypeScheduledReminder,
						DocumentID:     null.ValueFrom(_documentID),
						OrganizationID: null.StringFrom("org1"),
						BranchID:       null.ValueFrom(_branchID),
						Settings:       processor.Settings(`{"duration":"24h"}`),
					}, nil
				},
			},
			RespCode: http.StatusOK,
			Resets:   1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			hdl := NewHandler(slog.New(slog.DiscardHandler), &DBMock{}, &AccessManagerMock{}, c.Man)

			rec := httptest.NewRecorder()

			hdl.ResetDocumentHook(rec, hookRequest(http.MethodPut, "", c.NoSession, c.OmitDoc, c.OmitHook))

			assert.Equal(t, c.RespCode, rec.Code)

			ff := c.Man.ResetHookCalls()
			require.Len(t, ff, c.Resets)

			if c.Resets > 0 {
				assert.Equal(t, _hookID, ff[0].ID)
				assert.Equal(t, _documentID, ff[0].DocumentID)
				assert.Equal(t, "org1", ff[0].OrganizationID)
				assert.Equal(t, activity.UserActor("u1"), ff[0].Actor)
			}
		})
	}
}

func Test_Handler_DeleteDocumentHook(t *testing.T) {
	cc := map[string]struct {
		Man       *ManagerMock
		NoSession bool
		OmitDoc   bool
		OmitHook  bool
		RespCode  int
		Deletes   int
	}{
		"No session in context": {
			Man:       &ManagerMock{},
			NoSession: true,
			RespCode:  http.StatusUnauthorized,
		},
		"Missing document ID parameter": {
			Man:      &ManagerMock{},
			OmitDoc:  true,
			RespCode: http.StatusNotFound,
		},
		"Missing hook ID parameter": {
			Man:      &ManagerMock{},
			OmitHook: true,
			RespCode: http.StatusNotFound,
		},
		"Hook of another document": {
			Man: &ManagerMock{
				DeleteHookFunc: func(context.Context, xid.ID, xid.ID, string, activity.Actor) error {
					return hookCore.ErrHookMismatch
				},
			},
			RespCode: http.StatusNotFound,
			Deletes:  1,
		},
		"Error returned by Manager.DeleteHook": {
			Man: &ManagerMock{
				DeleteHookFunc: func(context.Context, xid.ID, xid.ID, string, activity.Actor) error {
					return errors.New("boom")
				},
			},
			RespCode: http.StatusInternalServerError,
			Deletes:  1,
		},
		"Successful deletion": {
			Man:      &ManagerMock{},
			RespCode: http.StatusNoContent,
			Deletes:  1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			hdl := NewHandler(slog.New(slog.DiscardHandler), &DBMock{}, &AccessManagerMock{}, c.Man)

			rec := httptest.NewRecorder()

			hdl.DeleteDocumentHook(rec, hookRequest(http.MethodDelete, "", c.NoSession, c.OmitDoc, c.OmitHook))

			assert.Equal(t, c.RespCode, rec.Code)

			ff := c.Man.DeleteHookCalls()
			require.Len(t, ff, c.Deletes)

			if c.Deletes > 0 {
				assert.Equal(t, _hookID, ff[0].ID)
				assert.Equal(t, _documentID, ff[0].DocumentID)
				assert.Equal(t, "org1", ff[0].OrganizationID)
				assert.Equal(t, activity.UserActor("u1"), ff[0].Actor)
			}
		})
	}
}
