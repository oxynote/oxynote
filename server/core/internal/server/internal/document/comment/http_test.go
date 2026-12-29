package comment

import (
	"bytes"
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
	"github.com/oxynote/oxynote/server/core/internal/access"
	documentCore "github.com/oxynote/oxynote/server/core/internal/document"
	commentCore "github.com/oxynote/oxynote/server/core/internal/document/comment"
	"github.com/oxynote/oxynote/server/core/internal/notification"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	"github.com/oxynote/oxynote/server/core/pkg/sqlutil"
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
	_commentID  = xid.New()
	_replyID    = xid.New()
	_branchID   = xid.New()
)

// fakePublisher captures published notifications.
type fakePublisher struct {
	calls []struct {
		OrganizationID string
		Core           notification.Core
		UserIDs        []string
	}
}

func (p *fakePublisher) PublishNotifications(organizationID string, nc notification.Core, userIDs ...string) {
	p.calls = append(p.calls, struct {
		OrganizationID string
		Core           notification.Core
		UserIDs        []string
	}{organizationID, nc, userIDs})
}

// capturedChange records comment change callback invocations.
type capturedChange struct {
	calls []ChangeMessage
}

// newTestHandler builds a Handler with the callback capture attached.
func newTestHandler(db DB, pub *fakePublisher, cpt *capturedChange) *Handler {
	hdl := &Handler{
		log:      slog.New(slog.DiscardHandler),
		db:       db,
		notifPub: pub,
		man:      &ManagerMock{},
	}

	if cpt != nil {
		hdl.comments.changeCallback = func(_ string, _ xid.ID, msg ChangeMessage) {
			cpt.calls = append(cpt.calls, msg)
		}
	}

	return hdl
}

// newRequest builds a request carrying a session and the standard chi
// parameters unless the respective omit flags are set.
func newRequest(method, body string, noSession, omitDoc, omitComment, omitReply bool) *http.Request {
	req := httptest.NewRequest(method, "http://test.com/", http.NoBody)

	if body != "" {
		req = httptest.NewRequest(method, "http://test.com/", strings.NewReader(body))
	}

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

	if !omitComment {
		ctx = testutil.AddChiCtx(ctx, "commentId", _commentID.String())
	}

	if !omitReply {
		ctx = testutil.AddChiCtx(ctx, "replyId", _replyID.String())
	}

	return req.WithContext(ctx)
}

// _docContent is comment content in the editor's shape, reading "hello".
const _docContent = `{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"hello"}]}]}`

// storedComment builds a stored comment owned by the given user.
func storedComment(userID string, replies ...commentCore.Reply) *commentCore.Comment {
	return &commentCore.Comment{
		ID:             _commentID,
		DocumentID:     _documentID,
		OrganizationID: "org1",
		BranchID:       _branchID,
		AnchorBlockID:  null.StringFrom("block1"),
		UserID:         null.StringFrom(userID),
		Replies:        replies,
	}
}

// storedReply builds a stored reply owned by the given user.
func storedReply(userID string) commentCore.Reply {
	return commentCore.Reply{
		ID:             _replyID,
		CommentID:      _commentID,
		OrganizationID: "org1",
		UserID:         null.StringFrom(userID),
	}
}

// stubTx returns the transaction the database mock begins, an empty one
// when the case sets none.
func stubTx(db *DBMock, tx *TxMock, beginErr error) *TxMock {
	if tx == nil {
		tx = &TxMock{}
	}

	db.BeginTxFunc = testutil.StubBeginTx[sqlutil.Tx](tx, beginErr)

	return tx
}

// stubManager returns a manager that expects the check to be queued on the
// open transaction.
func stubManager(t *testing.T, tx *TxMock, err error) *ManagerMock {
	t.Helper()

	return &ManagerMock{
		ScheduleCheckFunc: func(_ context.Context, stx sqlutil.Tx, documentID xid.ID) error {
			assert.Same(t, tx, stx)
			assert.Equal(t, _documentID, documentID)
			assert.Empty(t, tx.CommitCalls())

			return err
		},
	}
}

func Test_NewHandler(t *testing.T) {
	t.Parallel()

	db := &DBMock{}
	pub := &fakePublisher{}

	man := &ManagerMock{}

	hdl := NewHandler(slog.New(slog.DiscardHandler), db, pub, man)
	require.NotNil(t, hdl)
	assert.NotNil(t, hdl.log)
	assert.Same(t, db, hdl.db)
	assert.Same(t, pub, hdl.notifPub)
	assert.Same(t, man, hdl.man)
}

func Test_Handler_CreateDocumentComment(t *testing.T) {
	validBody := `{"content":` + _docContent + `,"branchId":"` + _branchID.String() + `"}`

	stubBranch := func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
		return &documentCore.Document{ID: _documentID, BranchID: _branchID}, nil
	}

	cc := map[string]struct {
		DB                 *DBMock
		Tx                 *TxMock
		BeginErr           error
		NoSession          bool
		OmitDoc            bool
		Body               string
		RespCode           int
		BranchFetched      int
		Begun              int
		Inserted           int
		Committed          int
		RolledBack         int
		MaintainersFetched int
		Changes            []ChangeMessage
		NotifyUsers        [][]string
		Scheduled          int
		ScheduleErr        error
	}{
		"No session in context": {
			DB:        &DBMock{},
			NoSession: true,
			Body:      validBody,
			RespCode:  http.StatusUnauthorized,
		},
		"Missing document ID parameter": {
			DB:       &DBMock{},
			OmitDoc:  true,
			Body:     validBody,
			RespCode: http.StatusNotFound,
		},
		"Invalid JSON body": {
			DB:       &DBMock{},
			Body:     "{",
			RespCode: http.StatusBadRequest,
		},
		"Empty comment content": {
			DB:            &DBMock{FetchDocumentBranchFunc: stubBranch},
			Body:          `{"branchId":"` + _branchID.String() + `"}`,
			RespCode:      http.StatusBadRequest,
			BranchFetched: 1,
		},
		"Error returned by DB.FetchDocumentBranch": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
					return nil, assert.AnError
				},
			},
			Body:          validBody,
			RespCode:      http.StatusInternalServerError,
			BranchFetched: 1,
		},
		"Branch belongs to another document": {
			DB: &DBMock{
				FetchDocumentBranchFunc: func(context.Context, xid.ID, xid.ID, string) (*documentCore.Document, error) {
					return nil, sql.ErrNoRows
				},
			},
			Body:          validBody,
			RespCode:      http.StatusNotFound,
			BranchFetched: 1,
		},
		"Error returned by DB.BeginTx": {
			DB:            &DBMock{FetchDocumentBranchFunc: stubBranch},
			BeginErr:      assert.AnError,
			Body:          validBody,
			RespCode:      http.StatusInternalServerError,
			BranchFetched: 1,
			Begun:         1,
		},
		"Error returned by Tx.InsertDocumentComment": {
			DB: &DBMock{FetchDocumentBranchFunc: stubBranch},
			Tx: &TxMock{
				InsertDocumentCommentFunc: func(context.Context, documentCore.Actor, commentCore.Comment) error {
					return assert.AnError
				},
			},
			Body:          validBody,
			RespCode:      http.StatusInternalServerError,
			BranchFetched: 1,
			Begun:         1,
			Inserted:      1,
			RolledBack:    1,
		},
		"Error returned by Manager.ScheduleCheck": {
			DB:            &DBMock{FetchDocumentBranchFunc: stubBranch},
			Tx:            &TxMock{},
			Body:          validBody,
			RespCode:      http.StatusInternalServerError,
			BranchFetched: 1,
			Begun:         1,
			Inserted:      1,
			RolledBack:    1,
			Scheduled:     1,
			ScheduleErr:   assert.AnError,
		},
		"Error returned by Tx.Commit": {
			DB: &DBMock{FetchDocumentBranchFunc: stubBranch},
			Tx: &TxMock{
				CommitFunc: func() error {
					return assert.AnError
				},
			},
			Body:          validBody,
			RespCode:      http.StatusInternalServerError,
			BranchFetched: 1,
			Begun:         1,
			Inserted:      1,
			Committed:     1,
			Scheduled:     1,
			RolledBack:    1,
		},
		// the comment is already stored and announced by the time the
		// maintainers are read, so a failure there costs notifications, not
		// the request.
		"Error returned by DB.FetchDocumentMaintainers": {
			DB: &DBMock{
				FetchDocumentBranchFunc: stubBranch,
				FetchDocumentMaintainersFunc: func(context.Context, xid.ID, string) ([]string, error) {
					return nil, assert.AnError
				},
			},
			Tx:                 &TxMock{},
			Body:               validBody,
			RespCode:           http.StatusCreated,
			BranchFetched:      1,
			Begun:              1,
			Inserted:           1,
			Committed:          1,
			Scheduled:          1,
			RolledBack:         1,
			MaintainersFetched: 1,
			Changes:            []ChangeMessage{{Type: ChangeTypeCreated}},
		},
		"Successful creation notifies other maintainers": {
			DB: &DBMock{
				FetchDocumentBranchFunc: stubBranch,
				FetchDocumentMaintainersFunc: func(context.Context, xid.ID, string) ([]string, error) {
					return []string{"u1", "u2", "u2", "u3"}, nil
				},
			},
			Tx:                 &TxMock{},
			Body:               validBody,
			RespCode:           http.StatusCreated,
			BranchFetched:      1,
			Begun:              1,
			Inserted:           1,
			Committed:          1,
			Scheduled:          1,
			RolledBack:         1,
			MaintainersFetched: 1,
			Changes:            []ChangeMessage{{Type: ChangeTypeCreated}},
			NotifyUsers:        [][]string{{"u2", "u3"}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			tx := stubTx(c.DB, c.Tx, c.BeginErr)
			pub := &fakePublisher{}
			cpt := &capturedChange{}
			hdl := newTestHandler(c.DB, pub, cpt)

			man := stubManager(t, tx, c.ScheduleErr)
			hdl.man = man

			rec := httptest.NewRecorder()

			hdl.CreateDocumentComment(rec, newRequest(http.MethodPost, c.Body, c.NoSession, c.OmitDoc, true, true))

			assert.Equal(t, c.RespCode, rec.Code)
			assert.Len(t, c.DB.FetchDocumentBranchCalls(), c.BranchFetched)

			for _, f := range c.DB.FetchDocumentBranchCalls() {
				assert.Equal(t, _documentID, f.DocID)
				assert.Equal(t, _branchID, f.BranchID)
				assert.Equal(t, "org1", f.OrganizationID)
			}

			assert.Len(t, c.DB.BeginTxCalls(), c.Begun)
			require.Len(t, tx.InsertDocumentCommentCalls(), c.Inserted)

			for _, ins := range tx.InsertDocumentCommentCalls() {
				assert.Equal(t, documentCore.UserActor("u1"), ins.Actor)
				assert.Equal(t, _documentID, ins.C.DocumentID)
				assert.Equal(t, _branchID, ins.C.BranchID)
			}

			assert.Len(t, tx.CommitCalls(), c.Committed)
			assert.Len(t, tx.RollbackCalls(), c.RolledBack)
			assert.Len(t, man.ScheduleCheckCalls(), c.Scheduled)
			assert.Len(t, c.DB.FetchDocumentMaintainersCalls(), c.MaintainersFetched)
			require.Len(t, cpt.calls, len(c.Changes))

			for i, ch := range c.Changes {
				assert.Equal(t, ch.Type, cpt.calls[i].Type)
			}

			require.Len(t, pub.calls, len(c.NotifyUsers))

			for i, users := range c.NotifyUsers {
				assert.Equal(t, "org1", pub.calls[i].OrganizationID)
				assert.Equal(t, users, pub.calls[i].UserIDs)
				assert.Equal(t, notification.NotificationDocumentNewComment, pub.calls[i].Core.Code)
				assert.Equal(t, "hello", pub.calls[i].Core.Metadata[notification.MetaKeyCommentExcerpt])
			}
		})
	}
}

func Test_Handler_CreateDocumentCommentReply(t *testing.T) {
	validBody := `{"content":` + _docContent + `}`

	stubComment := func(context.Context, xid.ID, xid.ID, string) (*commentCore.Comment, error) {
		return storedComment("u2"), nil
	}

	cc := map[string]struct {
		DB          *DBMock
		NoSession   bool
		OmitDoc     bool
		OmitComment bool
		Body        string
		RespCode    int
		Fetched     int
		Inserted    int
		Changes     []ChangeMessage
		NotifyUsers [][]string
	}{
		"No session in context": {
			DB:        &DBMock{},
			NoSession: true,
			Body:      validBody,
			RespCode:  http.StatusUnauthorized,
		},
		"Missing document ID parameter": {
			DB:       &DBMock{},
			OmitDoc:  true,
			Body:     validBody,
			RespCode: http.StatusNotFound,
		},
		"Missing comment ID parameter": {
			DB:          &DBMock{},
			OmitComment: true,
			Body:        validBody,
			RespCode:    http.StatusNotFound,
		},
		"Error returned by DB.FetchDocumentComment": {
			DB: &DBMock{
				FetchDocumentCommentFunc: func(context.Context, xid.ID, xid.ID, string) (*commentCore.Comment, error) {
					return nil, assert.AnError
				},
			},
			Body:     validBody,
			RespCode: http.StatusInternalServerError,
			Fetched:  1,
		},
		"Invalid JSON body": {
			DB:       &DBMock{FetchDocumentCommentFunc: stubComment},
			Body:     "{",
			RespCode: http.StatusBadRequest,
			Fetched:  1,
		},
		"Empty reply content": {
			DB:       &DBMock{FetchDocumentCommentFunc: stubComment},
			Body:     `{"content":{}}`,
			RespCode: http.StatusBadRequest,
			Fetched:  1,
		},
		"Error returned by DB.InsertDocumentCommentReply": {
			DB: &DBMock{
				FetchDocumentCommentFunc: stubComment,
				InsertDocumentCommentReplyFunc: func(context.Context, documentCore.Actor, commentCore.Comment, commentCore.Reply) error {
					return assert.AnError
				},
			},
			Body:     validBody,
			RespCode: http.StatusInternalServerError,
			Fetched:  1,
			Inserted: 1,
		},
		"Successful reply notifies author and other repliers": {
			DB: &DBMock{
				FetchDocumentRulesFunc: func(context.Context, xid.ID, string) (access.Rules, error) {
					return access.Rules{Everyone: access.RoleViewer}, nil
				},
				FetchDocumentCommentFunc: func(context.Context, xid.ID, xid.ID, string) (*commentCore.Comment, error) {
					return storedComment("u2", storedReply("u1"), storedReply("u3")), nil
				},
			},
			Body:        validBody,
			RespCode:    http.StatusCreated,
			Fetched:     1,
			Inserted:    1,
			Changes:     []ChangeMessage{{Type: ChangeTypeUpdated}},
			NotifyUsers: [][]string{{"u2", "u3"}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			pub := &fakePublisher{}
			cpt := &capturedChange{}
			hdl := newTestHandler(c.DB, pub, cpt)

			rec := httptest.NewRecorder()

			hdl.CreateDocumentCommentReply(rec, newRequest(http.MethodPost, c.Body, c.NoSession, c.OmitDoc, c.OmitComment, true))

			assert.Equal(t, c.RespCode, rec.Code)
			assert.Len(t, c.DB.FetchDocumentCommentCalls(), c.Fetched)
			require.Len(t, c.DB.InsertDocumentCommentReplyCalls(), c.Inserted)

			for _, ins := range c.DB.InsertDocumentCommentReplyCalls() {
				assert.Equal(t, documentCore.UserActor("u1"), ins.Actor)
				assert.Equal(t, _commentID, ins.C.ID)
				assert.Equal(t, _commentID, ins.R.CommentID)
			}

			require.Len(t, cpt.calls, len(c.Changes))

			for i, ch := range c.Changes {
				assert.Equal(t, ch.Type, cpt.calls[i].Type)
				assert.Equal(t, _commentID, cpt.calls[i].CommentID)
			}

			require.Len(t, pub.calls, len(c.NotifyUsers))

			for i, users := range c.NotifyUsers {
				assert.Equal(t, users, pub.calls[i].UserIDs)
				assert.Equal(t, notification.NotificationDocumentNewCommentReply, pub.calls[i].Core.Code)
				assert.Equal(t, "hello", pub.calls[i].Core.Metadata[notification.MetaKeyCommentExcerpt])
			}
		})
	}
}

func Test_Handler_FetchDocumentComment(t *testing.T) {
	cc := map[string]struct {
		DB          *DBMock
		NoSession   bool
		OmitDoc     bool
		OmitComment bool
		RespCode    int
		Fetched     int
		// Contains are the parts the response holds.
		Contains []string
	}{
		"No session in context": {
			DB:        &DBMock{},
			NoSession: true,
			RespCode:  http.StatusUnauthorized,
		},
		"Missing document ID parameter": {
			DB:       &DBMock{},
			OmitDoc:  true,
			RespCode: http.StatusNotFound,
		},
		"Missing comment ID parameter": {
			DB:          &DBMock{},
			OmitComment: true,
			RespCode:    http.StatusNotFound,
		},
		"Error returned by DB.FetchDocumentComment": {
			DB: &DBMock{
				FetchDocumentCommentFunc: func(context.Context, xid.ID, xid.ID, string) (*commentCore.Comment, error) {
					return nil, assert.AnError
				},
			},
			RespCode: http.StatusInternalServerError,
			Fetched:  1,
		},
		"Successful fetch": {
			DB: &DBMock{
				FetchDocumentCommentFunc: func(context.Context, xid.ID, xid.ID, string) (*commentCore.Comment, error) {
					return storedComment("u2"), nil
				},
			},
			RespCode: http.StatusOK,
			Fetched:  1,
			Contains: []string{`"detachedAt":null`, `"anchor":null`, `"lostEdit":null`},
		},
		"Successful fetch of a detached comment": {
			DB: &DBMock{
				FetchDocumentCommentFunc: func(context.Context, xid.ID, xid.ID, string) (*commentCore.Comment, error) {
					cmt := storedComment("u2")
					cmt.DetachedAt = null.TimeFrom(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
					cmt.Anchor = null.ValueFrom(commentCore.Anchor{Text: "quote", Section: null.StringFrom("Intro")})
					cmt.LostEdit = null.ValueFrom(commentCore.LostEdit{
						Editors: []documentCore.Actor{documentCore.UserActor("u3")},
						At:      time.Date(2025, 12, 31, 0, 0, 0, 0, time.UTC),
					})

					return cmt, nil
				},
			},
			RespCode: http.StatusOK,
			Fetched:  1,
			Contains: []string{
				`"detachedAt":"2026-01-01T00:00:00Z"`,
				`"anchor":{"text":"quote","blockType":null,"section":"Intro"}`,
				`"lostEdit":{"editId":null,"editors":[{"kind":"user","userId":"u3"}],"at":"2025-12-31T00:00:00Z"}`,
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			hdl := newTestHandler(c.DB, &fakePublisher{}, nil)

			rec := httptest.NewRecorder()

			hdl.FetchDocumentComment(rec, newRequest(http.MethodGet, "", c.NoSession, c.OmitDoc, c.OmitComment, true))

			assert.Equal(t, c.RespCode, rec.Code)
			assert.Len(t, c.DB.FetchDocumentCommentCalls(), c.Fetched)

			if c.RespCode == http.StatusOK {
				assert.Contains(t, rec.Body.String(), _commentID.String())

				for _, part := range c.Contains {
					assert.Contains(t, rec.Body.String(), part)
				}

				ff := c.DB.FetchDocumentCommentCalls()
				require.Len(t, ff, 1)
				assert.Equal(t, _commentID, ff[0].ID)
				assert.Equal(t, _documentID, ff[0].DocumentID)
				assert.Equal(t, "org1", ff[0].OrganizationID)
			}
		})
	}
}

func Test_Handler_FetchDocumentComments(t *testing.T) {
	cc := map[string]struct {
		DB            *DBMock
		NoSession     bool
		OmitDoc       bool
		Query         string
		RespCode      int
		BranchFetched int
		Fetched       int
		Resolved      bool
	}{
		"No session in context": {
			DB:        &DBMock{},
			NoSession: true,
			Query:     "?branchId=" + _branchID.String(),
			RespCode:  http.StatusUnauthorized,
		},
		"Missing document ID parameter": {
			DB:       &DBMock{},
			OmitDoc:  true,
			Query:    "?branchId=" + _branchID.String(),
			RespCode: http.StatusNotFound,
		},
		"Invalid branch ID query parameter": {
			DB:       &DBMock{},
			Query:    "?branchId=bogus",
			RespCode: http.StatusBadRequest,
		},
		"Invalid resolved query parameter": {
			DB:       &DBMock{},
			Query:    "?branchId=" + _branchID.String() + "&resolved=bogus",
			RespCode: http.StatusBadRequest,
		},
		"Error returned by DB.CheckDocumentBranchExists": {
			DB: &DBMock{
				CheckDocumentBranchExistsFunc: func(context.Context, xid.ID, xid.ID, string) error {
					return assert.AnError
				},
			},
			Query:         "?branchId=" + _branchID.String(),
			RespCode:      http.StatusInternalServerError,
			BranchFetched: 1,
		},
		"Branch of another document": {
			DB: &DBMock{
				CheckDocumentBranchExistsFunc: func(context.Context, xid.ID, xid.ID, string) error {
					return sql.ErrNoRows
				},
			},
			Query:         "?branchId=" + _branchID.String(),
			RespCode:      http.StatusNotFound,
			BranchFetched: 1,
		},
		"Error returned by DB.FetchDocumentCommentsByBranchID": {
			DB: &DBMock{
				FetchDocumentCommentsByBranchIDFunc: func(context.Context, xid.ID, string, bool) ([]commentCore.Comment, error) {
					return nil, assert.AnError
				},
			},
			Query:         "?branchId=" + _branchID.String(),
			RespCode:      http.StatusInternalServerError,
			BranchFetched: 1,
			Fetched:       1,
		},
		"Successful fetch": {
			DB: &DBMock{
				FetchDocumentCommentsByBranchIDFunc: func(context.Context, xid.ID, string, bool) ([]commentCore.Comment, error) {
					return []commentCore.Comment{*storedComment("u2")}, nil
				},
			},
			Query:         "?branchId=" + _branchID.String(),
			RespCode:      http.StatusOK,
			BranchFetched: 1,
			Fetched:       1,
		},
		"Successful fetch of open comments": {
			DB: &DBMock{
				FetchDocumentCommentsByBranchIDFunc: func(context.Context, xid.ID, string, bool) ([]commentCore.Comment, error) {
					return []commentCore.Comment{*storedComment("u2")}, nil
				},
			},
			Query:         "?branchId=" + _branchID.String() + "&resolved=false",
			RespCode:      http.StatusOK,
			BranchFetched: 1,
			Fetched:       1,
		},
		"Successful fetch of resolved comments": {
			DB: &DBMock{
				FetchDocumentCommentsByBranchIDFunc: func(context.Context, xid.ID, string, bool) ([]commentCore.Comment, error) {
					return []commentCore.Comment{*storedComment("u2")}, nil
				},
			},
			Query:         "?branchId=" + _branchID.String() + "&resolved=true",
			RespCode:      http.StatusOK,
			BranchFetched: 1,
			Fetched:       1,
			Resolved:      true,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			if c.DB.CheckDocumentBranchExistsFunc == nil {
				c.DB.CheckDocumentBranchExistsFunc = func(context.Context, xid.ID, xid.ID, string) error {
					return nil
				}
			}

			hdl := newTestHandler(c.DB, &fakePublisher{}, nil)

			req := httptest.NewRequest(http.MethodGet, "http://test.com/"+c.Query, http.NoBody)

			ctx := req.Context()

			if !c.NoSession {
				ctx = auth.AddSessionToContext(ctx, auth.Session{
					UserID:               "u1",
					ActiveOrganizationID: "org1",
				})
			}

			if !c.OmitDoc {
				ctx = testutil.AddChiCtx(ctx, "documentId", _documentID.String())
			}

			rec := httptest.NewRecorder()

			hdl.FetchDocumentComments(rec, req.WithContext(ctx))

			assert.Equal(t, c.RespCode, rec.Code)
			assert.Len(t, c.DB.CheckDocumentBranchExistsCalls(), c.BranchFetched)

			for _, f := range c.DB.CheckDocumentBranchExistsCalls() {
				assert.Equal(t, _documentID, f.DocID)
				assert.Equal(t, _branchID, f.BranchID)
				assert.Equal(t, "org1", f.OrganizationID)
			}

			assert.Len(t, c.DB.FetchDocumentCommentsByBranchIDCalls(), c.Fetched)

			if c.RespCode == http.StatusOK {
				assert.Contains(t, rec.Body.String(), _commentID.String())

				ff := c.DB.FetchDocumentCommentsByBranchIDCalls()
				require.Len(t, ff, 1)
				assert.Equal(t, _branchID, ff[0].BranchID)
				assert.Equal(t, c.Resolved, ff[0].Resolved)
			}
		})
	}
}

func Test_Handler_UpdateDocumentComment(t *testing.T) {
	validBody := `{"content":{"text":"updated"}}`

	stubComment := func(context.Context, xid.ID, xid.ID, string) (*commentCore.Comment, error) {
		return storedComment("u1"), nil
	}

	cc := map[string]struct {
		DB        *DBMock
		NoSession bool
		OmitDoc   bool
		Body      string
		RespCode  int
		Fetched   int
		Updated   int
		Changes   int
	}{
		"No session in context": {
			DB:        &DBMock{},
			NoSession: true,
			Body:      validBody,
			RespCode:  http.StatusUnauthorized,
		},
		"Missing document ID parameter": {
			DB:       &DBMock{},
			OmitDoc:  true,
			Body:     validBody,
			RespCode: http.StatusNotFound,
		},
		"Error returned by DB.FetchDocumentComment": {
			DB: &DBMock{
				FetchDocumentCommentFunc: func(context.Context, xid.ID, xid.ID, string) (*commentCore.Comment, error) {
					return nil, assert.AnError
				},
			},
			Body:     validBody,
			RespCode: http.StatusInternalServerError,
			Fetched:  1,
		},
		"Not the comment author": {
			DB: &DBMock{
				FetchDocumentCommentFunc: func(context.Context, xid.ID, xid.ID, string) (*commentCore.Comment, error) {
					return storedComment("u2"), nil
				},
			},
			Body:     validBody,
			RespCode: http.StatusForbidden,
			Fetched:  1,
		},
		"Anonymous comment author": {
			DB: &DBMock{
				FetchDocumentCommentFunc: func(context.Context, xid.ID, xid.ID, string) (*commentCore.Comment, error) {
					c := storedComment("u1")
					c.UserID = null.String{}

					return c, nil
				},
			},
			Body:     validBody,
			RespCode: http.StatusForbidden,
			Fetched:  1,
		},
		"Invalid JSON body": {
			DB:       &DBMock{FetchDocumentCommentFunc: stubComment},
			Body:     "{",
			RespCode: http.StatusBadRequest,
			Fetched:  1,
		},

		"Error returned by DB.UpdateDocumentComment": {
			DB: &DBMock{
				FetchDocumentCommentFunc: stubComment,
				UpdateDocumentCommentFunc: func(context.Context, commentCore.Comment) error {
					return assert.AnError
				},
			},
			Body:     validBody,
			RespCode: http.StatusInternalServerError,
			Fetched:  1,
			Updated:  1,
		},

		"Successful update": {
			DB:       &DBMock{FetchDocumentCommentFunc: stubComment},
			Body:     validBody,
			RespCode: http.StatusOK,
			Fetched:  1,
			Updated:  1,
			Changes:  1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			cpt := &capturedChange{}
			hdl := newTestHandler(c.DB, &fakePublisher{}, cpt)

			rec := httptest.NewRecorder()

			hdl.UpdateDocumentComment(rec, newRequest(http.MethodPut, c.Body, c.NoSession, c.OmitDoc, false, true))

			assert.Equal(t, c.RespCode, rec.Code)
			assert.Len(t, c.DB.FetchDocumentCommentCalls(), c.Fetched)
			assert.Len(t, c.DB.UpdateDocumentCommentCalls(), c.Updated)
			assert.Len(t, cpt.calls, c.Changes)
		})
	}
}

func Test_Handler_UpdateDocumentCommentReply(t *testing.T) {
	validBody := `{"content":{"text":"updated"}}`

	stubComment := func(context.Context, xid.ID, xid.ID, string) (*commentCore.Comment, error) {
		return storedComment("u2"), nil
	}

	stubReply := func(userID string) func(context.Context, xid.ID, xid.ID, string) (*commentCore.Reply, error) {
		return func(context.Context, xid.ID, xid.ID, string) (*commentCore.Reply, error) {
			r := storedReply(userID)

			return &r, nil
		}
	}

	cc := map[string]struct {
		DB             *DBMock
		NoSession      bool
		OmitReply      bool
		Body           string
		RespCode       int
		CommentFetched int
		ReplyFetched   int
		Updated        int
		Changes        int
	}{
		"No session in context": {
			DB:        &DBMock{},
			NoSession: true,
			Body:      validBody,
			RespCode:  http.StatusUnauthorized,
		},
		"Missing reply ID parameter": {
			DB:        &DBMock{},
			OmitReply: true,
			Body:      validBody,
			RespCode:  http.StatusNotFound,
		},
		// the document-scoped comment fetch is what ties the reply to the
		// path document, so its failure ends the request before the reply
		// is ever read.
		"Error returned by DB.FetchDocumentComment": {
			DB: &DBMock{
				FetchDocumentCommentFunc: func(context.Context, xid.ID, xid.ID, string) (*commentCore.Comment, error) {
					return nil, assert.AnError
				},
			},
			Body:           validBody,
			RespCode:       http.StatusInternalServerError,
			CommentFetched: 1,
		},
		"Error returned by DB.FetchDocumentCommentReply": {
			DB: &DBMock{
				FetchDocumentCommentFunc: stubComment,
				FetchDocumentCommentReplyFunc: func(context.Context, xid.ID, xid.ID, string) (*commentCore.Reply, error) {
					return nil, assert.AnError
				},
			},
			Body:           validBody,
			RespCode:       http.StatusInternalServerError,
			CommentFetched: 1,
			ReplyFetched:   1,
		},
		"Not the reply author": {
			DB: &DBMock{
				FetchDocumentCommentFunc:      stubComment,
				FetchDocumentCommentReplyFunc: stubReply("u2"),
			},
			Body:           validBody,
			RespCode:       http.StatusForbidden,
			CommentFetched: 1,
			ReplyFetched:   1,
		},
		"Invalid JSON body": {
			DB: &DBMock{
				FetchDocumentCommentFunc:      stubComment,
				FetchDocumentCommentReplyFunc: stubReply("u1"),
			},
			Body:           "{",
			RespCode:       http.StatusBadRequest,
			CommentFetched: 1,
			ReplyFetched:   1,
		},

		"Error returned by DB.UpdateDocumentCommentReply": {
			DB: &DBMock{
				FetchDocumentCommentFunc:      stubComment,
				FetchDocumentCommentReplyFunc: stubReply("u1"),
				UpdateDocumentCommentReplyFunc: func(context.Context, commentCore.Reply) error {
					return assert.AnError
				},
			},
			Body:           validBody,
			RespCode:       http.StatusInternalServerError,
			CommentFetched: 1,
			ReplyFetched:   1,
			Updated:        1,
		},

		"Successful update": {
			DB: &DBMock{
				FetchDocumentCommentFunc:      stubComment,
				FetchDocumentCommentReplyFunc: stubReply("u1"),
			},
			Body:           validBody,
			RespCode:       http.StatusOK,
			CommentFetched: 1,
			ReplyFetched:   1,
			Updated:        1,
			Changes:        1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			cpt := &capturedChange{}
			hdl := newTestHandler(c.DB, &fakePublisher{}, cpt)

			rec := httptest.NewRecorder()

			hdl.UpdateDocumentCommentReply(rec, newRequest(http.MethodPut, c.Body, c.NoSession, false, false, c.OmitReply))

			assert.Equal(t, c.RespCode, rec.Code)
			assert.Len(t, c.DB.FetchDocumentCommentCalls(), c.CommentFetched)
			assert.Len(t, c.DB.FetchDocumentCommentReplyCalls(), c.ReplyFetched)
			assert.Len(t, c.DB.UpdateDocumentCommentReplyCalls(), c.Updated)
			assert.Len(t, cpt.calls, c.Changes)
		})
	}
}

func Test_Handler_UpdateDocumentCommentStatus(t *testing.T) {
	stubComment := func(context.Context, xid.ID, xid.ID, string) (*commentCore.Comment, error) {
		return storedComment("u2"), nil
	}

	// changed reports the status write as one that changed the comment.
	changed := func(context.Context, documentCore.Actor, commentCore.Comment) (bool, error) {
		return true, nil
	}

	stubResolved := func(context.Context, xid.ID, xid.ID, string) (*commentCore.Comment, error) {
		c := storedComment("u2")
		c.Resolved = true
		c.ResolvedBy = null.StringFrom("u2")
		c.ResolvedAt = null.TimeFrom(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))

		return c, nil
	}

	cc := map[string]struct {
		DB          *DBMock
		Tx          *TxMock
		BeginErr    error
		NoSession   bool
		OmitDoc     bool
		Body        string
		RespCode    int
		Fetched     int
		Begun       int
		Updated     int
		Committed   int
		RolledBack  int
		Changes     int
		NotifyUsers [][]string
		Check       func(t *testing.T, c commentCore.Comment)
		// Scheduled is how many comment checks are queued.
		Scheduled   int
		ScheduleErr error
		// Reread is how often the stored comment is read again.
		Reread int
		// RespResolvedBy is the resolver the response names.
		RespResolvedBy string
	}{
		"No session in context": {
			DB:        &DBMock{},
			NoSession: true,
			Body:      `{"resolved":true}`,
			RespCode:  http.StatusUnauthorized,
		},
		"Missing document ID parameter": {
			DB:       &DBMock{},
			OmitDoc:  true,
			Body:     `{"resolved":true}`,
			RespCode: http.StatusNotFound,
		},
		"Error returned by DB.FetchDocumentComment": {
			DB: &DBMock{
				FetchDocumentCommentFunc: func(context.Context, xid.ID, xid.ID, string) (*commentCore.Comment, error) {
					return nil, assert.AnError
				},
			},
			Body:     `{"resolved":true}`,
			RespCode: http.StatusInternalServerError,
			Fetched:  1,
		},
		"Invalid JSON body": {
			DB:       &DBMock{FetchDocumentCommentFunc: stubComment},
			Body:     "{",
			RespCode: http.StatusBadRequest,
			Fetched:  1,
		},
		"Missing resolved field": {
			DB:       &DBMock{FetchDocumentCommentFunc: stubComment},
			Body:     `{}`,
			RespCode: http.StatusBadRequest,
			Fetched:  1,
		},
		"Error returned by DB.BeginTx": {
			DB:       &DBMock{FetchDocumentCommentFunc: stubComment},
			BeginErr: assert.AnError,
			Body:     `{"resolved":true}`,
			RespCode: http.StatusInternalServerError,
			Fetched:  1,
			Begun:    1,
		},
		"Error returned by Tx.UpdateDocumentCommentStatus": {
			DB: &DBMock{FetchDocumentCommentFunc: stubComment},
			Tx: &TxMock{
				UpdateDocumentCommentStatusFunc: func(context.Context, documentCore.Actor, commentCore.Comment) (bool, error) {
					return false, assert.AnError
				},
			},
			Body:       `{"resolved":true}`,
			RespCode:   http.StatusInternalServerError,
			Fetched:    1,
			Begun:      1,
			Updated:    1,
			RolledBack: 1,
		},

		"Error returned by Tx.Commit": {
			DB: &DBMock{FetchDocumentCommentFunc: stubComment},
			Tx: &TxMock{
				UpdateDocumentCommentStatusFunc: changed,
				CommitFunc: func() error {
					return assert.AnError
				},
			},
			Body:       `{"resolved":true}`,
			RespCode:   http.StatusInternalServerError,
			Fetched:    1,
			Begun:      1,
			Updated:    1,
			Committed:  1,
			RolledBack: 1,
		},
		"Successful resolution notifies author and repliers": {
			DB: &DBMock{
				FetchDocumentRulesFunc: func(context.Context, xid.ID, string) (access.Rules, error) {
					return access.Rules{Everyone: access.RoleViewer}, nil
				},
				FetchDocumentCommentFunc: func(context.Context, xid.ID, xid.ID, string) (*commentCore.Comment, error) {
					c := storedComment("u2", storedReply("u1"), storedReply("u3"))

					if err := json.Unmarshal([]byte(_docContent), &c.Content); err != nil {
						return nil, err
					}

					return c, nil
				},
			},
			Tx:          &TxMock{UpdateDocumentCommentStatusFunc: changed},
			Body:        `{"resolved":true}`,
			RespCode:    http.StatusOK,
			Fetched:     1,
			Begun:       1,
			Updated:     1,
			Committed:   1,
			RolledBack:  1,
			Changes:     1,
			NotifyUsers: [][]string{{"u2", "u3"}},
			Check: func(t *testing.T, c commentCore.Comment) {
				assert.True(t, c.Resolved)
				assert.Equal(t, null.StringFrom("u1"), c.ResolvedBy)
				assert.True(t, c.ResolvedAt.Valid)
			},
		},
		"Error returned by Manager.ScheduleCheck": {
			DB:          &DBMock{FetchDocumentCommentFunc: stubResolved},
			Tx:          &TxMock{UpdateDocumentCommentStatusFunc: changed},
			Body:        `{"resolved":false}`,
			RespCode:    http.StatusInternalServerError,
			Fetched:     1,
			Begun:       1,
			Updated:     1,
			RolledBack:  1,
			Scheduled:   1,
			ScheduleErr: assert.AnError,
		},
		"Successful unresolution": {
			DB:         &DBMock{FetchDocumentCommentFunc: stubResolved},
			Tx:         &TxMock{UpdateDocumentCommentStatusFunc: changed},
			Body:       `{"resolved":false}`,
			RespCode:   http.StatusOK,
			Fetched:    1,
			Begun:      1,
			Updated:    1,
			Committed:  1,
			RolledBack: 1,
			Changes:    1,
			Scheduled:  1,
			Check: func(t *testing.T, c commentCore.Comment) {
				assert.False(t, c.Resolved)
				assert.False(t, c.ResolvedBy.Valid)
				assert.False(t, c.ResolvedAt.Valid)
			},
		},
		"Already resolved": {
			DB:       &DBMock{FetchDocumentCommentFunc: stubResolved},
			Body:     `{"resolved":true}`,
			RespCode: http.StatusOK,
			Fetched:  1,
		},
		"Error returned by Tx.FetchDocumentComment": {
			DB: &DBMock{FetchDocumentCommentFunc: stubComment},
			Tx: &TxMock{
				FetchDocumentCommentFunc: func(context.Context, xid.ID, xid.ID, string) (*commentCore.Comment, error) {
					return nil, assert.AnError
				},
			},
			Body:       `{"resolved":true}`,
			RespCode:   http.StatusInternalServerError,
			Fetched:    1,
			Begun:      1,
			Updated:    1,
			Reread:     1,
			RolledBack: 1,
		},
		"Status a concurrent request already set records nothing": {
			DB: &DBMock{FetchDocumentCommentFunc: stubComment},
			Tx: &TxMock{
				FetchDocumentCommentFunc: func(context.Context, xid.ID, xid.ID, string) (*commentCore.Comment, error) {
					c := storedComment("u2")
					c.Resolved = true
					c.ResolvedBy = null.StringFrom("u3")

					return c, nil
				},
			},
			Body:           `{"resolved":true}`,
			RespCode:       http.StatusOK,
			Fetched:        1,
			Begun:          1,
			Updated:        1,
			Reread:         1,
			RolledBack:     1,
			RespResolvedBy: "u3",
		},
		"Already unresolved": {
			DB:       &DBMock{FetchDocumentCommentFunc: stubComment},
			Body:     `{"resolved":false}`,
			RespCode: http.StatusOK,
			Fetched:  1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			tx := stubTx(c.DB, c.Tx, c.BeginErr)
			cpt := &capturedChange{}
			pub := &fakePublisher{}
			hdl := newTestHandler(c.DB, pub, cpt)

			man := stubManager(t, tx, c.ScheduleErr)
			hdl.man = man

			rec := httptest.NewRecorder()

			hdl.UpdateDocumentCommentStatus(rec, newRequest(http.MethodPut, c.Body, c.NoSession, c.OmitDoc, false, true))

			assert.Equal(t, c.RespCode, rec.Code)
			assert.Len(t, c.DB.FetchDocumentCommentCalls(), c.Fetched)
			assert.Len(t, c.DB.BeginTxCalls(), c.Begun)
			assert.Len(t, tx.CommitCalls(), c.Committed)
			assert.Len(t, tx.RollbackCalls(), c.RolledBack)
			assert.Len(t, man.ScheduleCheckCalls(), c.Scheduled)
			require.Len(t, pub.calls, len(c.NotifyUsers))

			for i, users := range c.NotifyUsers {
				assert.Equal(t, "org1", pub.calls[i].OrganizationID)
				assert.Equal(t, users, pub.calls[i].UserIDs)
				assert.Equal(t, notification.NotificationDocumentCommentResolved, pub.calls[i].Core.Code)
				assert.Equal(t, "u1", pub.calls[i].Core.Metadata[notification.MetaKeyUserID])
				assert.Equal(t, "hello", pub.calls[i].Core.Metadata[notification.MetaKeyCommentExcerpt])
			}

			uu := tx.UpdateDocumentCommentStatusCalls()
			require.Len(t, uu, c.Updated)

			for _, u := range uu {
				assert.Equal(t, documentCore.UserActor("u1"), u.Actor)
				assert.Equal(t, _commentID, u.C.ID)
			}

			require.Len(t, cpt.calls, c.Changes)

			if c.Changes > 0 {
				assert.Equal(t, ChangeTypeUpdated, cpt.calls[0].Type)
			}

			if c.Check != nil {
				c.Check(t, uu[0].C)
			}

			assert.Len(t, tx.FetchDocumentCommentCalls(), c.Reread)

			if c.RespResolvedBy != "" {
				assert.Contains(t, rec.Body.String(), `"resolvedBy":"`+c.RespResolvedBy+`"`)
			}

			if c.RespCode == http.StatusOK {
				assert.Contains(t, rec.Body.String(), _commentID.String())
			}
		})
	}
}

func Test_Handler_DeleteDocumentComment(t *testing.T) {
	stubComment := func(replies ...commentCore.Reply) func(context.Context, xid.ID, xid.ID, string) (*commentCore.Comment, error) {
		return func(context.Context, xid.ID, xid.ID, string) (*commentCore.Comment, error) {
			return storedComment("u1", replies...), nil
		}
	}

	cc := map[string]struct {
		DB         *DBMock
		NoSession  bool
		OmitDoc    bool
		RespCode   int
		Fetched    int
		Deleted    int
		ChangeType ChangeType
	}{
		"No session in context": {
			DB:        &DBMock{},
			NoSession: true,
			RespCode:  http.StatusUnauthorized,
		},
		"Missing document ID parameter": {
			DB:       &DBMock{},
			OmitDoc:  true,
			RespCode: http.StatusNotFound,
		},

		"Error returned by DB.FetchDocumentComment": {
			DB: &DBMock{
				FetchDocumentCommentFunc: func(context.Context, xid.ID, xid.ID, string) (*commentCore.Comment, error) {
					return nil, assert.AnError
				},
			},
			RespCode: http.StatusInternalServerError,
			Fetched:  1,
		},
		"Not the comment author": {
			DB: &DBMock{
				FetchDocumentCommentFunc: func(context.Context, xid.ID, xid.ID, string) (*commentCore.Comment, error) {
					return storedComment("u2"), nil
				},
			},
			RespCode: http.StatusForbidden,
			Fetched:  1,
		},
		"Already deleted comment": {
			DB: &DBMock{
				FetchDocumentCommentFunc: func(context.Context, xid.ID, xid.ID, string) (*commentCore.Comment, error) {
					c := storedComment("u1", storedReply("u2"))
					c.DeletedAt = null.TimeFrom(time.Now())

					return c, nil
				},
			},
			RespCode: http.StatusNotFound,
			Fetched:  1,
		},
		"Error returned by DB.DeleteDocumentComment": {
			DB: &DBMock{
				FetchDocumentCommentFunc: stubComment(),
				DeleteDocumentCommentFunc: func(context.Context, xid.ID, xid.ID, string) error {
					return assert.AnError
				},
			},
			RespCode: http.StatusInternalServerError,
			Fetched:  1,
			Deleted:  1,
		},

		"Successful deletion without replies": {
			DB: &DBMock{
				FetchDocumentCommentFunc: stubComment(),
			},
			RespCode:   http.StatusNoContent,
			Fetched:    1,
			Deleted:    1,
			ChangeType: ChangeTypeDeleted,
		},
		"Successful deletion keeps a thread with replies": {
			DB: &DBMock{
				FetchDocumentCommentFunc: stubComment(storedReply("u2")),
			},
			RespCode:   http.StatusNoContent,
			Fetched:    1,
			Deleted:    1,
			ChangeType: ChangeTypeUpdated,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			cpt := &capturedChange{}
			hdl := newTestHandler(c.DB, &fakePublisher{}, cpt)

			rec := httptest.NewRecorder()

			hdl.DeleteDocumentComment(rec, newRequest(http.MethodDelete, "", c.NoSession, c.OmitDoc, false, true))

			assert.Equal(t, c.RespCode, rec.Code)
			assert.Len(t, c.DB.FetchDocumentCommentCalls(), c.Fetched)
			require.Len(t, c.DB.DeleteDocumentCommentCalls(), c.Deleted)

			if c.Deleted > 0 {
				deleted := c.DB.DeleteDocumentCommentCalls()[0]
				assert.Equal(t, _commentID, deleted.ID)
				assert.Equal(t, _documentID, deleted.DocumentID)
				assert.Equal(t, "org1", deleted.OrganizationID)
			}

			if c.ChangeType == "" {
				assert.Empty(t, cpt.calls)
				return
			}

			require.Len(t, cpt.calls, 1)
			assert.Equal(t, c.ChangeType, cpt.calls[0].Type)
		})
	}
}

func Test_Handler_DeleteDocumentCommentReply(t *testing.T) {
	stubComment := func(context.Context, xid.ID, xid.ID, string) (*commentCore.Comment, error) {
		return storedComment("u2", storedReply("u1"), storedReply("u3")), nil
	}

	stubReply := func(userID string) func(context.Context, xid.ID, xid.ID, string) (*commentCore.Reply, error) {
		return func(context.Context, xid.ID, xid.ID, string) (*commentCore.Reply, error) {
			r := storedReply(userID)

			return &r, nil
		}
	}

	cc := map[string]struct {
		DB             *DBMock
		NoSession      bool
		OmitReply      bool
		RespCode       int
		CommentFetched int
		ReplyFetched   int
		Deleted        int
		ChangeType     ChangeType
	}{
		"No session in context": {
			DB:        &DBMock{},
			NoSession: true,
			RespCode:  http.StatusUnauthorized,
		},
		"Missing reply ID parameter": {
			DB:        &DBMock{},
			OmitReply: true,
			RespCode:  http.StatusNotFound,
		},
		// the document-scoped comment fetch is what ties the reply to the
		// path document, so its failure ends the request before the reply
		// is ever read.
		"Error returned by DB.FetchDocumentComment": {
			DB: &DBMock{
				FetchDocumentCommentFunc: func(context.Context, xid.ID, xid.ID, string) (*commentCore.Comment, error) {
					return nil, assert.AnError
				},
			},
			RespCode:       http.StatusInternalServerError,
			CommentFetched: 1,
		},
		"Error returned by DB.FetchDocumentCommentReply": {
			DB: &DBMock{
				FetchDocumentCommentFunc: stubComment,
				FetchDocumentCommentReplyFunc: func(context.Context, xid.ID, xid.ID, string) (*commentCore.Reply, error) {
					return nil, assert.AnError
				},
			},
			RespCode:       http.StatusInternalServerError,
			CommentFetched: 1,
			ReplyFetched:   1,
		},
		"Not the reply author": {
			DB: &DBMock{
				FetchDocumentCommentFunc:      stubComment,
				FetchDocumentCommentReplyFunc: stubReply("u2"),
			},
			RespCode:       http.StatusForbidden,
			CommentFetched: 1,
			ReplyFetched:   1,
		},

		"Error returned by DB.DeleteDocumentCommentReply": {
			DB: &DBMock{
				FetchDocumentCommentFunc:      stubComment,
				FetchDocumentCommentReplyFunc: stubReply("u1"),
				DeleteDocumentCommentReplyFunc: func(context.Context, xid.ID, xid.ID, string) error {
					return assert.AnError
				},
			},
			RespCode:       http.StatusInternalServerError,
			CommentFetched: 1,
			ReplyFetched:   1,
			Deleted:        1,
		},

		"Successful deletion": {
			DB: &DBMock{
				FetchDocumentCommentFunc:      stubComment,
				FetchDocumentCommentReplyFunc: stubReply("u1"),
			},
			RespCode:       http.StatusOK,
			CommentFetched: 1,
			ReplyFetched:   1,
			Deleted:        1,
			ChangeType:     ChangeTypeUpdated,
		},
		"Successful deletion of the last reply under a deleted comment": {
			DB: &DBMock{
				FetchDocumentCommentFunc: func(context.Context, xid.ID, xid.ID, string) (*commentCore.Comment, error) {
					c := storedComment("u2", storedReply("u1"))
					c.DeletedAt = null.TimeFrom(time.Now())

					return c, nil
				},
				FetchDocumentCommentReplyFunc: stubReply("u1"),
			},
			RespCode:       http.StatusOK,
			CommentFetched: 1,
			ReplyFetched:   1,
			Deleted:        1,
			ChangeType:     ChangeTypeDeleted,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			cpt := &capturedChange{}
			hdl := newTestHandler(c.DB, &fakePublisher{}, cpt)

			rec := httptest.NewRecorder()

			hdl.DeleteDocumentCommentReply(rec, newRequest(http.MethodDelete, "", c.NoSession, false, false, c.OmitReply))

			assert.Equal(t, c.RespCode, rec.Code)
			assert.Len(t, c.DB.FetchDocumentCommentCalls(), c.CommentFetched)
			assert.Len(t, c.DB.FetchDocumentCommentReplyCalls(), c.ReplyFetched)
			require.Len(t, c.DB.DeleteDocumentCommentReplyCalls(), c.Deleted)

			if c.Deleted > 0 {
				deleted := c.DB.DeleteDocumentCommentReplyCalls()[0]
				assert.Equal(t, _replyID, deleted.ID)
				assert.Equal(t, _commentID, deleted.CommentID)
				assert.Equal(t, "org1", deleted.OrganizationID)
			}

			if c.ChangeType == "" {
				assert.Empty(t, cpt.calls)
				return
			}

			require.Len(t, cpt.calls, 1)
			assert.Equal(t, c.ChangeType, cpt.calls[0].Type)
		})
	}
}

func Test_Handler_notifyViewers(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Err      error
		Notified []string
		Log      string
	}{
		"Error returned by DB.FetchDocumentRules": {
			Err: assert.AnError,
			Log: "cannot filter the viewers of a commented document",
		},
		"Only viewers are notified": {
			Notified: []string{"u1"},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer

			db := stubViewerDB()
			if c.Err != nil {
				db.FetchDocumentRulesFunc = func(context.Context, xid.ID, string) (access.Rules, error) {
					return access.Rules{}, c.Err
				}
			}

			pub := &fakePublisher{}
			hdl := Handler{
				log:      slog.New(slog.NewTextHandler(&buf, nil)),
				db:       db,
				notifPub: pub,
			}

			hdl.notifyViewers(
				t.Context(),
				"org1",
				_documentID,
				notification.Core{Code: notification.NotificationDocumentCommentResolved},
				[]string{"u1", "u2", "u3"},
			)

			ff := db.FetchDocumentRulesCalls()
			require.Len(t, ff, 1)
			assert.Equal(t, "org1", ff[0].OrganizationID)
			assert.Equal(t, _documentID, ff[0].DocumentID)

			if c.Log != "" {
				assert.Contains(t, buf.String(), c.Log)
				assert.Empty(t, pub.calls)

				return
			}

			assert.Empty(t, buf.String())
			require.Len(t, pub.calls, 1)
			assert.Equal(t, "org1", pub.calls[0].OrganizationID)
			assert.Equal(t, c.Notified, pub.calls[0].UserIDs)
		})
	}
}
