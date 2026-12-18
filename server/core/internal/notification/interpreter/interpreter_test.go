package interpreter

import (
	"context"
	"fmt"
	"testing"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/hook"
	"github.com/oxynote/oxynote/server/core/internal/document/hook/processor"
	"github.com/oxynote/oxynote/server/core/internal/notification"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

// _testDocID identifies the stub document in tests.
var _testDocID = xid.New()

// _testBranchID identifies the stub branch in tests.
var _testBranchID = xid.New()

// _testDocURL is the expected URL of the stub document.
var _testDocURL = fmt.Sprintf("https://app.test/acme/my-doc-%s", _testDocID)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

// stubDB creates a database mock whose calls all succeed.
func stubDB() *DBMock {
	return &DBMock{
		FetchDocumentByBranchIDFunc: func(_ context.Context, _ xid.ID, _ string) (*document.Document, error) {
			return &document.Document{
				BranchName:   "main",
				DocumentName: "My Doc",
				ID:           _testDocID,
			}, nil
		},
		FetchOrganizationSlugFunc: func(_ context.Context, _ string) (string, error) {
			return "acme", nil
		},
		FetchUserNameFunc: func(_ context.Context, _ string) (string, error) {
			return "Alice", nil
		},
	}
}

func Test_NewInterpreter(t *testing.T) {
	t.Parallel()

	db := &DBMock{}

	i := NewInterpreter(db, NewSlackFormatter(), "https://app.test")

	require.NotNil(t, i)
	assert.Equal(t, db, i.db)
	assert.Equal(t, NewSlackFormatter(), i.fm)
	assert.Equal(t, "https://app.test", i.appURL)
}

func Test_Interpreter_InterpretNotification(t *testing.T) {
	cc := map[string]struct {
		Core            notification.Core
		Result          *Message
		DocumentFetches int
		SlugFetches     int
		NameFetches     int
		Err             error
	}{
		"Unknown notification code": {
			Core: notification.Core{
				Code: notification.Code("bogus"),
			},
			Err: ErrUnknownNotificationCode,
		},
		"Document review request": {
			Core: notification.NewDocumentReviewRequestNotification(
				"user1",
				_testDocID,
				_testBranchID,
			),
			Result: &Message{
				Text: fmt.Sprintf("Your review was requested on the main branch of <%s|My Doc>", _testDocURL),
			},
			DocumentFetches: 1,
			SlugFetches:     1,
		},
		"Document hook triggered": {
			Core: notification.NewDocumentHookTriggeredNotification(
				_testDocID,
				hook.TypeScheduledReminder,
				null.String{},
				_testBranchID,
				nil,
				null.Int{},
			),
			Result: &Message{
				Text: fmt.Sprintf("<%s|My Doc> may be outdated — Scheduled Reminder", _testDocURL),
			},
			DocumentFetches: 1,
			SlugFetches:     1,
		},
		"Document hook needs attention": {
			Core: notification.NewDocumentHookNeedsAttentionNotification(
				_testDocID,
				hook.TypeGithubTracking,
				null.String{},
				_testBranchID,
				processor.StatusMissingRepository,
				nil,
			),
			Result: &Message{
				Text: fmt.Sprintf("<%s|My Doc> can no longer be checked — GitHub Tracking", _testDocURL),
			},
			DocumentFetches: 1,
			SlugFetches:     1,
		},
		"Document new comment": {
			Core: notification.NewDocumentNewCommentNotification(
				"user1",
				_testDocID,
				xid.New(),
				null.String{},
				_testBranchID,
				"",
			),
			Result: &Message{
				Text: fmt.Sprintf("Alice left a comment on <%s|My Doc>", _testDocURL),
			},
			DocumentFetches: 1,
			SlugFetches:     1,
			NameFetches:     1,
		},
		"Document new comment reply": {
			Core: notification.NewDocumentNewCommentReplyNotification(
				"user1",
				_testDocID,
				xid.New(),
				xid.New(),
				null.String{},
				_testBranchID,
				"",
			),
			Result: &Message{
				Text: fmt.Sprintf("Alice replied to a comment on <%s|My Doc>", _testDocURL),
			},
			DocumentFetches: 1,
			SlugFetches:     1,
			NameFetches:     1,
		},
		"Document comment resolved": {
			Core: notification.NewDocumentCommentResolvedNotification(
				"user1",
				_testDocID,
				xid.New(),
				null.String{},
				_testBranchID,
				"",
			),
			Result: &Message{
				Text: fmt.Sprintf("Alice resolved a comment on <%s|My Doc>", _testDocURL),
			},
			DocumentFetches: 1,
			SlugFetches:     1,
			NameFetches:     1,
		},
		"Document maintainer missing": {
			Core: notification.NewDocumentMaintainerMissingNotification(_testDocID, _testBranchID),
			Result: &Message{
				Text: fmt.Sprintf("<%s|My Doc> has no maintainer left", _testDocURL),
			},
			DocumentFetches: 1,
			SlugFetches:     1,
		},
		"Document admin missing": {
			Core: notification.NewDocumentAdminMissingNotification(_testDocID, _testBranchID),
			Result: &Message{
				Text: fmt.Sprintf("<%s|My Doc> has no admin left", _testDocURL),
			},
			DocumentFetches: 1,
			SlugFetches:     1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := stubDB()
			i := NewInterpreter(db, NewSlackFormatter(), "https://app.test")

			res, err := i.InterpretNotification(
				t.Context(),
				notification.Notification{
					Core:           c.Core,
					OrganizationID: "org1",
				},
			)
			testutil.AssertEqualError(t, c.Err, err)
			assert.Len(t, db.FetchDocumentByBranchIDCalls(), c.DocumentFetches)
			assert.Len(t, db.FetchOrganizationSlugCalls(), c.SlugFetches)
			assert.Len(t, db.FetchUserNameCalls(), c.NameFetches)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_Interpreter_interpretDocumentReviewRequestNotification(t *testing.T) {
	cc := map[string]struct {
		DB              *DBMock
		Core            notification.Core
		Result          *Message
		DocumentFetches int
		SlugFetches     int
		Err             error
	}{
		"Invalid branch metadata": {
			DB: stubDB(),
			Core: notification.Core{
				Code:     notification.NotificationDocumentReviewRequest,
				Metadata: notification.Metadata{},
			},
			Err: ErrInvalidNotificationMetadata,
		},
		"Error returned by db.FetchDocumentByBranchID": {
			DB: func() *DBMock {
				db := stubDB()
				db.FetchDocumentByBranchIDFunc = func(_ context.Context, _ xid.ID, _ string) (*document.Document, error) {
					return nil, assert.AnError
				}

				return db
			}(),
			Core: notification.NewDocumentReviewRequestNotification(
				"user1",
				_testDocID,
				_testBranchID,
			),
			DocumentFetches: 1,
			Err:             assert.AnError,
		},
		"Error returned by db.FetchOrganizationSlug": {
			DB: func() *DBMock {
				db := stubDB()
				db.FetchOrganizationSlugFunc = func(_ context.Context, _ string) (string, error) {
					return "", assert.AnError
				}

				return db
			}(),
			Core: notification.NewDocumentReviewRequestNotification(
				"user1",
				_testDocID,
				_testBranchID,
			),
			DocumentFetches: 1,
			SlugFetches:     1,
			Err:             assert.AnError,
		},
		"Successful interpretation": {
			DB: stubDB(),
			Core: notification.NewDocumentReviewRequestNotification(
				"user1",
				_testDocID,
				_testBranchID,
			),
			Result: &Message{
				Text: fmt.Sprintf("Your review was requested on the main branch of <%s|My Doc>", _testDocURL),
			},
			DocumentFetches: 1,
			SlugFetches:     1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			i := NewInterpreter(c.DB, NewSlackFormatter(), "https://app.test")

			res, err := i.interpretDocumentReviewRequestNotification(
				t.Context(),
				notification.Notification{
					Core:           c.Core,
					OrganizationID: "org1",
				},
			)
			testutil.AssertEqualError(t, c.Err, err)
			assert.Len(t, c.DB.FetchDocumentByBranchIDCalls(), c.DocumentFetches)
			assert.Len(t, c.DB.FetchOrganizationSlugCalls(), c.SlugFetches)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)

			ff := c.DB.FetchDocumentByBranchIDCalls()
			require.Len(t, ff, 1)
			assert.Equal(t, _testBranchID, ff[0].BranchID)
			assert.Equal(t, "org1", ff[0].OrganizationID)
		})
	}
}

func Test_Interpreter_interpretDocumentMissingNotification(t *testing.T) {
	cc := map[string]struct {
		DB              *DBMock
		Core            notification.Core
		Result          *Message
		DocumentFetches int
		SlugFetches     int
		Err             error
	}{
		"Invalid branch metadata": {
			DB: stubDB(),
			Core: notification.Core{
				Code:     notification.NotificationDocumentMaintainerMissing,
				Metadata: notification.Metadata{},
			},
			Err: ErrInvalidNotificationMetadata,
		},
		"Error returned by db.FetchDocumentByBranchID": {
			DB: func() *DBMock {
				db := stubDB()
				db.FetchDocumentByBranchIDFunc = func(_ context.Context, _ xid.ID, _ string) (*document.Document, error) {
					return nil, assert.AnError
				}

				return db
			}(),
			Core:            notification.NewDocumentMaintainerMissingNotification(_testDocID, _testBranchID),
			DocumentFetches: 1,
			Err:             assert.AnError,
		},
		"Error returned by db.FetchOrganizationSlug": {
			DB: func() *DBMock {
				db := stubDB()
				db.FetchOrganizationSlugFunc = func(_ context.Context, _ string) (string, error) {
					return "", assert.AnError
				}

				return db
			}(),
			Core:            notification.NewDocumentMaintainerMissingNotification(_testDocID, _testBranchID),
			DocumentFetches: 1,
			SlugFetches:     1,
			Err:             assert.AnError,
		},
		"Successful interpretation": {
			DB:   stubDB(),
			Core: notification.NewDocumentMaintainerMissingNotification(_testDocID, _testBranchID),
			Result: &Message{
				Text: fmt.Sprintf("<%s|My Doc> has no maintainer left", _testDocURL),
			},
			DocumentFetches: 1,
			SlugFetches:     1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			i := NewInterpreter(c.DB, NewSlackFormatter(), "https://app.test")

			res, err := i.interpretDocumentMissingNotification(
				t.Context(),
				notification.Notification{
					Core:           c.Core,
					OrganizationID: "org1",
				},
				"maintainer",
			)
			testutil.AssertEqualError(t, c.Err, err)
			assert.Len(t, c.DB.FetchDocumentByBranchIDCalls(), c.DocumentFetches)
			assert.Len(t, c.DB.FetchOrganizationSlugCalls(), c.SlugFetches)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)

			ff := c.DB.FetchDocumentByBranchIDCalls()
			require.Len(t, ff, 1)
			assert.Equal(t, _testBranchID, ff[0].BranchID)
			assert.Equal(t, "org1", ff[0].OrganizationID)
		})
	}
}

func Test_Interpreter_interpretDocumentHookNotification(t *testing.T) {
	cc := map[string]struct {
		DB   *DBMock
		Core notification.Core
		// Format defaults to _hookTriggeredFormat.
		Format          string
		Result          *Message
		DocumentFetches int
		SlugFetches     int
		Err             error
	}{
		"Invalid type metadata": {
			DB: stubDB(),
			Core: notification.Core{
				Code: notification.NotificationDocumentHookTriggered,
				Metadata: notification.Metadata{
					"type": "not-a-hook-type",
				},
			},
			Err: ErrInvalidNotificationMetadata,
		},
		"Invalid block metadata": {
			DB: stubDB(),
			Core: notification.Core{
				Code: notification.NotificationDocumentHookTriggered,
				Metadata: notification.Metadata{
					"type":    hook.TypeScheduledReminder,
					"blockId": 42,
				},
			},
			Err: ErrInvalidNotificationMetadata,
		},
		"Invalid branch metadata": {
			DB: stubDB(),
			Core: notification.Core{
				Code: notification.NotificationDocumentHookTriggered,
				Metadata: notification.Metadata{
					"type":    hook.TypeScheduledReminder,
					"blockId": null.String{},
				},
			},
			Err: ErrInvalidNotificationMetadata,
		},
		"Error returned by db.FetchDocumentByBranchID": {
			DB: func() *DBMock {
				db := stubDB()
				db.FetchDocumentByBranchIDFunc = func(_ context.Context, _ xid.ID, _ string) (*document.Document, error) {
					return nil, assert.AnError
				}

				return db
			}(),
			Core: notification.NewDocumentHookTriggeredNotification(
				_testDocID,
				hook.TypeScheduledReminder,
				null.String{},
				_testBranchID,
				nil,
				null.Int{},
			),
			DocumentFetches: 1,
			Err:             assert.AnError,
		},
		"Error returned by db.FetchOrganizationSlug": {
			DB: func() *DBMock {
				db := stubDB()
				db.FetchOrganizationSlugFunc = func(_ context.Context, _ string) (string, error) {
					return "", assert.AnError
				}

				return db
			}(),
			Core: notification.NewDocumentHookTriggeredNotification(
				_testDocID,
				hook.TypeScheduledReminder,
				null.String{},
				_testBranchID,
				nil,
				null.Int{},
			),
			DocumentFetches: 1,
			SlugFetches:     1,
			Err:             assert.AnError,
		},
		"Successful interpretation": {
			DB: stubDB(),
			Core: notification.NewDocumentHookTriggeredNotification(
				_testDocID,
				hook.TypeScheduledReminder,
				null.String{},
				_testBranchID,
				nil,
				null.Int{},
			),
			Result: &Message{
				Text: fmt.Sprintf("<%s|My Doc> may be outdated — Scheduled Reminder", _testDocURL),
			},
			DocumentFetches: 1,
			SlugFetches:     1,
		},
		// a stored notification decodes into plain strings, which the
		// readers must accept as well as typed values.
		"Successful interpretation of a stored notification": {
			DB: stubDB(),
			Core: notification.Core{
				Code: notification.NotificationDocumentHookTriggered,
				Metadata: notification.Metadata{
					"type":       string(hook.TypeScheduledReminder),
					"blockId":    "blk1",
					"branchId":   _testBranchID.String(),
					"documentId": _testDocID.String(),
				},
			},
			Result: &Message{
				Text: fmt.Sprintf("<%s#blk1|a block in My Doc> may be outdated — Scheduled Reminder", _testDocURL),
			},
			DocumentFetches: 1,
			SlugFetches:     1,
		},
		"Successful interpretation with block": {
			DB: stubDB(),
			Core: notification.NewDocumentHookTriggeredNotification(
				_testDocID,
				hook.TypeScheduledReminder,
				null.StringFrom("blk1"),
				_testBranchID,
				nil,
				null.Int{},
			),
			Result: &Message{
				Text: fmt.Sprintf("<%s#blk1|a block in My Doc> may be outdated — Scheduled Reminder", _testDocURL),
			},
			DocumentFetches: 1,
			SlugFetches:     1,
		},
		"Successful interpretation with the needs attention format": {
			DB: stubDB(),
			Core: notification.NewDocumentHookNeedsAttentionNotification(
				_testDocID,
				hook.TypeURLWatcher,
				null.StringFrom("blk1"),
				_testBranchID,
				processor.StatusUnreachableURL,
				nil,
			),
			Format: _hookNeedsAttentionFormat,
			Result: &Message{
				Text: fmt.Sprintf("<%s#blk1|a block in My Doc> can no longer be checked — Website Changes", _testDocURL),
			},
			DocumentFetches: 1,
			SlugFetches:     1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			i := NewInterpreter(c.DB, NewSlackFormatter(), "https://app.test")

			format := c.Format
			if format == "" {
				format = _hookTriggeredFormat
			}

			res, err := i.interpretDocumentHookNotification(
				t.Context(),
				notification.Notification{
					Core:           c.Core,
					OrganizationID: "org1",
				},
				format,
			)
			testutil.AssertEqualError(t, c.Err, err)
			assert.Len(t, c.DB.FetchDocumentByBranchIDCalls(), c.DocumentFetches)
			assert.Len(t, c.DB.FetchOrganizationSlugCalls(), c.SlugFetches)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_Interpreter_interpretDocumentCommentNotification(t *testing.T) {
	cc := map[string]struct {
		DB              *DBMock
		Core            notification.Core
		Verb            string
		Result          *Message
		DocumentFetches int
		SlugFetches     int
		NameFetches     int
		Err             error
	}{
		"Invalid user metadata": {
			DB: stubDB(),
			Core: notification.Core{
				Code:     notification.NotificationDocumentNewComment,
				Metadata: notification.Metadata{},
			},
			Verb: _commentVerb,
			Err:  ErrInvalidNotificationMetadata,
		},
		"Invalid anchor block metadata": {
			DB: stubDB(),
			Core: notification.Core{
				Code: notification.NotificationDocumentNewComment,
				Metadata: notification.Metadata{
					"userId":        "user1",
					"anchorBlockId": "not-a-null-string",
				},
			},
			Verb: _commentVerb,
			Err:  ErrInvalidNotificationMetadata,
		},
		"Invalid branch metadata": {
			DB: stubDB(),
			Core: notification.Core{
				Code: notification.NotificationDocumentNewComment,
				Metadata: notification.Metadata{
					"userId":        "user1",
					"anchorBlockId": null.String{},
				},
			},
			Verb: _commentVerb,
			Err:  ErrInvalidNotificationMetadata,
		},
		"Error returned by db.FetchDocumentByBranchID": {
			DB: func() *DBMock {
				db := stubDB()
				db.FetchDocumentByBranchIDFunc = func(_ context.Context, _ xid.ID, _ string) (*document.Document, error) {
					return nil, assert.AnError
				}

				return db
			}(),
			Core: notification.NewDocumentNewCommentNotification(
				"user1",
				_testDocID,
				xid.New(),
				null.String{},
				_testBranchID,
				"",
			),
			Verb:            _commentVerb,
			DocumentFetches: 1,
			Err:             assert.AnError,
		},
		"Error returned by db.FetchOrganizationSlug": {
			DB: func() *DBMock {
				db := stubDB()
				db.FetchOrganizationSlugFunc = func(_ context.Context, _ string) (string, error) {
					return "", assert.AnError
				}

				return db
			}(),
			Core: notification.NewDocumentNewCommentNotification(
				"user1",
				_testDocID,
				xid.New(),
				null.String{},
				_testBranchID,
				"",
			),
			Verb:            _commentVerb,
			DocumentFetches: 1,
			SlugFetches:     1,
			Err:             assert.AnError,
		},
		"Error returned by db.FetchUserName": {
			DB: func() *DBMock {
				db := stubDB()
				db.FetchUserNameFunc = func(_ context.Context, _ string) (string, error) {
					return "", assert.AnError
				}

				return db
			}(),
			Core: notification.NewDocumentNewCommentNotification(
				"user1",
				_testDocID,
				xid.New(),
				null.String{},
				_testBranchID,
				"",
			),
			Verb:            _commentVerb,
			DocumentFetches: 1,
			SlugFetches:     1,
			NameFetches:     1,
			Err:             assert.AnError,
		},
		"Successful comment interpretation": {
			DB: stubDB(),
			Core: notification.NewDocumentNewCommentNotification(
				"user1",
				_testDocID,
				xid.New(),
				null.String{},
				_testBranchID,
				"",
			),
			Verb: _commentVerb,
			Result: &Message{
				Text: fmt.Sprintf("Alice left a comment on <%s|My Doc>", _testDocURL),
			},
			DocumentFetches: 1,
			SlugFetches:     1,
			NameFetches:     1,
		},
		"Successful comment interpretation with anchor block": {
			DB: stubDB(),
			Core: notification.NewDocumentNewCommentNotification(
				"user1",
				_testDocID,
				xid.New(),
				null.StringFrom("blk1"),
				_testBranchID,
				"",
			),
			Verb: _commentVerb,
			Result: &Message{
				Text: fmt.Sprintf("Alice left a comment on <%s#blk1|My Doc>", _testDocURL),
			},
			DocumentFetches: 1,
			SlugFetches:     1,
			NameFetches:     1,
		},
		"Successful reply interpretation": {
			DB: stubDB(),
			Core: notification.NewDocumentNewCommentReplyNotification(
				"user1",
				_testDocID,
				xid.New(),
				xid.New(),
				null.String{},
				_testBranchID,
				"",
			),
			Verb: _commentReplyVerb,
			Result: &Message{
				Text: fmt.Sprintf("Alice replied to a comment on <%s|My Doc>", _testDocURL),
			},
			DocumentFetches: 1,
			SlugFetches:     1,
			NameFetches:     1,
		},
		"Successful reply interpretation with anchor block": {
			DB: stubDB(),
			Core: notification.NewDocumentNewCommentReplyNotification(
				"user1",
				_testDocID,
				xid.New(),
				xid.New(),
				null.StringFrom("blk1"),
				_testBranchID,
				"",
			),
			Verb: _commentReplyVerb,
			Result: &Message{
				Text: fmt.Sprintf("Alice replied to a comment on <%s#blk1|My Doc>", _testDocURL),
			},
			DocumentFetches: 1,
			SlugFetches:     1,
			NameFetches:     1,
		},
		"Successful resolved interpretation": {
			DB: stubDB(),
			Core: notification.NewDocumentCommentResolvedNotification(
				"user1",
				_testDocID,
				xid.New(),
				null.String{},
				_testBranchID,
				"",
			),
			Verb: _commentResolvedVerb,
			Result: &Message{
				Text: fmt.Sprintf("Alice resolved a comment on <%s|My Doc>", _testDocURL),
			},
			DocumentFetches: 1,
			SlugFetches:     1,
			NameFetches:     1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			i := NewInterpreter(c.DB, NewSlackFormatter(), "https://app.test")

			res, err := i.interpretDocumentCommentNotification(
				t.Context(),
				notification.Notification{
					Core:           c.Core,
					OrganizationID: "org1",
				},
				c.Verb,
			)
			testutil.AssertEqualError(t, c.Err, err)
			assert.Len(t, c.DB.FetchDocumentByBranchIDCalls(), c.DocumentFetches)
			assert.Len(t, c.DB.FetchOrganizationSlugCalls(), c.SlugFetches)
			assert.Len(t, c.DB.FetchUserNameCalls(), c.NameFetches)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)

			ff := c.DB.FetchUserNameCalls()
			require.Len(t, ff, 1)
			assert.Equal(t, "user1", ff[0].UserID)
		})
	}
}

func Test_metaBranchID(t *testing.T) {
	cc := map[string]struct {
		Metadata notification.Metadata
		ID       xid.ID
		OK       bool
	}{
		"Typed branch ID": {
			Metadata: notification.Metadata{"branchId": _testBranchID},
			ID:       _testBranchID,
			OK:       true,
		},
		"String branch ID": {
			Metadata: notification.Metadata{"branchId": _testBranchID.String()},
			ID:       _testBranchID,
			OK:       true,
		},
		"Invalid string branch ID": {
			Metadata: notification.Metadata{"branchId": "not-an-id"},
		},
		"Unexpected branch ID type": {
			Metadata: notification.Metadata{"branchId": 123},
		},
		"Missing branch ID": {
			Metadata: notification.Metadata{},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			id, ok := metaBranchID(notification.Notification{
				Metadata: c.Metadata,
			})

			assert.Equal(t, c.OK, ok)
			assert.Equal(t, c.ID, id)
		})
	}
}
