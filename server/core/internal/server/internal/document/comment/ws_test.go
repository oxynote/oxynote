package comment

import (
	"context"
	"log/slog"
	"testing"

	"github.com/oxynote/oxynote/server/core/internal/access"
	commentCore "github.com/oxynote/oxynote/server/core/internal/document/comment"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	"github.com/oxynote/wetsocks/wsserver"
	wsMock "github.com/oxynote/wetsocks/wsserver/_mock"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stubViewerDB returns a database in which only u1 can view a document.
func stubViewerDB() *DBMock {
	return &DBMock{
		FetchDocumentRulesFunc: func(context.Context, xid.ID, string) (access.Rules, error) {
			return access.Rules{
				Everyone: access.RoleHidden,
				Grants: []access.Grant{{
					Subject: access.Subject{Type: access.SubjectUser, ID: "u1"},
					Role:    access.RoleViewer,
				}},
			}, nil
		},
	}
}

func Test_Handler_BindCommentsChange(t *testing.T) {
	t.Parallel()

	hdl := &Handler{log: slog.New(slog.DiscardHandler), db: stubViewerDB()}

	tpc := &wsMock.Topic{}

	hdl.BindCommentsChange(tpc)
	require.NotNil(t, hdl.comments.changeCallback)

	msg := ChangeMessage{
		Type:      ChangeTypeCreated,
		CommentID: _commentID,
	}

	hdl.comments.changeCallback("org1", _documentID, msg)

	pubs := tpc.PublishManyCalls()
	require.Len(t, pubs, 1)
	assert.Equal(t, msg, pubs[0].Payload)

	session := auth.Session{
		UserID:               "u1",
		ActiveOrganizationID: "org1",
	}

	// subscriber viewing the right document in the right organization.
	match := wsserver.NewTopicParamsContext(
		auth.AddSessionToContext(t.Context(), session),
		map[string]string{"documentId": _documentID.String()},
	)
	assert.True(t, pubs[0].Filter(match, "topic"))

	// member the document is hidden from.
	hidden := wsserver.NewTopicParamsContext(
		auth.AddSessionToContext(t.Context(), auth.Session{
			UserID:               "u2",
			ActiveOrganizationID: "org1",
		}),
		map[string]string{"documentId": _documentID.String()},
	)
	assert.False(t, pubs[0].Filter(hidden, "topic"))

	// subscriber viewing a different document.
	wrongDoc := wsserver.NewTopicParamsContext(
		auth.AddSessionToContext(t.Context(), session),
		map[string]string{"documentId": _commentID.String()},
	)
	assert.False(t, pubs[0].Filter(wrongDoc, "topic"))

	// subscriber from another organization.
	wrongOrg := wsserver.NewTopicParamsContext(
		auth.AddSessionToContext(t.Context(), auth.Session{
			UserID:               "u1",
			ActiveOrganizationID: "org2",
		}),
		map[string]string{"documentId": _documentID.String()},
	)
	assert.False(t, pubs[0].Filter(wrongOrg, "topic"))
}

func Test_Handler_NotifyCommentChange(t *testing.T) {
	t.Parallel()

	c := commentCore.Comment{
		ID:             _commentID,
		DocumentID:     _documentID,
		OrganizationID: "org1",
	}

	hdl := &Handler{}

	// nothing is bound yet
	hdl.NotifyCommentChange(c)

	// success
	hdl.log = slog.New(slog.DiscardHandler)
	hdl.db = stubViewerDB()

	tpc := &wsMock.Topic{}
	hdl.BindCommentsChange(tpc)
	hdl.NotifyCommentChange(c)

	pubs := tpc.PublishManyCalls()
	require.Len(t, pubs, 1)
	assert.Equal(t, ChangeMessage{Type: ChangeTypeUpdated, CommentID: _commentID}, pubs[0].Payload)

	// a member viewing the document receives it.
	viewer := wsserver.NewTopicParamsContext(
		auth.AddSessionToContext(t.Context(), auth.Session{UserID: "u1", ActiveOrganizationID: "org1"}),
		map[string]string{"documentId": _documentID.String()},
	)
	assert.True(t, pubs[0].Filter(viewer, "topic"))
}
