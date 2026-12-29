package document

import (
	"encoding/json"
	"testing"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_UserActor(t *testing.T) {
	t.Parallel()

	assert.Equal(t, Actor{Kind: ActorKindUser, UserID: null.StringFrom("user1")}, UserActor("user1"))
}

func Test_AssistantActor(t *testing.T) {
	t.Parallel()

	assert.Equal(t, Actor{Kind: ActorKindAssistant, UserID: null.StringFrom("user1")}, AssistantActor("user1"))
}

func Test_MCPActor(t *testing.T) {
	t.Parallel()

	assert.Equal(
		t,
		Actor{Kind: ActorKindMCP, UserID: null.StringFrom("user1"), ClientID: null.StringFrom("client1")},
		MCPActor("user1", "client1"),
	)
}

func Test_SystemActor(t *testing.T) {
	t.Parallel()

	assert.Equal(t, Actor{Kind: ActorKindSystem}, SystemActor())
}

func Test_ActorKind_Validate(t *testing.T) {
	cc := map[string]struct {
		Kind ActorKind
		Err  error
	}{
		"Empty":     {Err: ErrInvalidActorKind},
		"Unknown":   {Kind: "robot", Err: ErrInvalidActorKind},
		"User":      {Kind: ActorKindUser},
		"Assistant": {Kind: ActorKindAssistant},
		"MCP":       {Kind: ActorKindMCP},
		"System":    {Kind: ActorKindSystem},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Kind.Validate())
		})
	}
}

func Test_ActorKind_MarshalText(t *testing.T) {
	t.Parallel()

	text, err := ActorKindMCP.MarshalText()
	require.NoError(t, err)
	assert.Equal(t, "mcp", string(text))
}

func Test_ActorKind_UnmarshalText(t *testing.T) {
	t.Parallel()

	var k ActorKind

	require.NoError(t, k.UnmarshalText([]byte(" MCP ")))
	assert.Equal(t, ActorKindMCP, k)
}

func Test_Actor_UnmarshalJSON(t *testing.T) {
	cc := map[string]struct {
		JSON   string
		Result Actor
		Err    error
	}{
		"Malformed actor": {JSON: `[]`, Err: assert.AnError},
		"User": {
			JSON:   `{"kind":"user","userId":"user1","clientId":null}`,
			Result: UserActor("user1"),
		},
		"MCP client": {
			JSON:   `{"kind":"mcp","userId":"user1","clientId":"client1"}`,
			Result: MCPActor("user1", "client1"),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var a Actor

			err := json.Unmarshal([]byte(c.JSON), &a)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, a)
		})
	}
}

func Test_Actor_MarshalJSON(t *testing.T) {
	t.Parallel()

	b, err := json.Marshal(MCPActor("user1", "client1"))
	require.NoError(t, err)
	assert.JSONEq(t, `{"kind":"mcp","userId":"user1"}`, string(b))
}
