package access

import (
	"context"
	"testing"

	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	"github.com/oxynote/wetsocks/wsserver"
	wsMock "github.com/oxynote/wetsocks/wsserver/_mock"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_Handler_BindMaintainersChange(t *testing.T) {
	t.Parallel()

	topicCtx := func(orgID string, documentID xid.ID) context.Context {
		return wsserver.NewTopicParamsContext(
			auth.AddSessionToContext(t.Context(), auth.Session{
				UserID:               "u1",
				ActiveOrganizationID: orgID,
			}),
			map[string]string{"documentId": documentID.String()},
		)
	}

	hdl := &Handler{}
	tpc := &wsMock.Topic{}

	hdl.BindMaintainersChange(tpc)
	require.NotNil(t, hdl.maintainers.changeCallback)

	hdl.maintainers.changeCallback("org1", _documentID)

	pubs := tpc.PublishManyCalls()
	require.Len(t, pubs, 1)
	assert.Equal(t, struct{}{}, pubs[0].Payload)

	assert.True(t, pubs[0].Filter(topicCtx("org1", _documentID), "topic"))
	assert.False(t, pubs[0].Filter(topicCtx("org1", xid.New()), "topic"))
	assert.False(t, pubs[0].Filter(topicCtx("org2", _documentID), "topic"))
}
