package document

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
)

// All available ActorKind constants.
const (
	ActorKindUser      ActorKind = "user"
	ActorKindAssistant ActorKind = "assistant"
	ActorKindMCP       ActorKind = "mcp"
	ActorKindSystem    ActorKind = "system"
)

// ErrInvalidActorKind is returned when a query names an unknown actor kind.
var ErrInvalidActorKind = errutil.New(http.StatusBadRequest, "activity.invalid_actor_kind", "invalid actor kind")

// ActorKind specifies who made a change.
type ActorKind string

// Validate reports whether the kind is a known one.
func (k ActorKind) Validate() error {
	switch k {
	case ActorKindUser,
		ActorKindAssistant,
		ActorKindMCP,
		ActorKindSystem:
		return nil
	default:
		return ErrInvalidActorKind
	}
}

// MarshalText returns the kind as text.
func (k ActorKind) MarshalText() ([]byte, error) {
	return []byte(k), nil
}

// UnmarshalText parses a kind.
func (k *ActorKind) UnmarshalText(text []byte) error {
	*k = ActorKind(strings.ToLower(strings.TrimSpace(string(text))))

	return nil
}

// Actor is who made a change.
type Actor struct {
	// Kind specifies who made the change.
	Kind ActorKind `json:"kind" db:"actor_kind"`

	// UserID specifies the user, or the user an agent acted for. It is
	// null for the system and after the user is deleted.
	UserID null.String `json:"userId" db:"fk_actor_id"`

	// ClientID specifies the OAuth client of an MCP actor. No response
	// carries it.
	ClientID null.String `json:"-" db:"actor_client_id"`
}

// UnmarshalJSON parses an actor along with its client.
func (a *Actor) UnmarshalJSON(data []byte) error {
	type actor Actor

	var inp struct {
		actor

		ClientID null.String `json:"clientId"`
	}

	if err := json.Unmarshal(data, &inp); err != nil {
		return err
	}

	*a = Actor(inp.actor)
	a.ClientID = inp.ClientID

	return nil
}

// UserActor returns the actor of a change the user made.
func UserActor(userID string) Actor {
	return Actor{
		Kind:   ActorKindUser,
		UserID: null.StringFrom(userID),
	}
}

// AssistantActor returns the actor of a change the in-app assistant made
// for the user.
func AssistantActor(userID string) Actor {
	return Actor{
		Kind:   ActorKindAssistant,
		UserID: null.StringFrom(userID),
	}
}

// MCPActor returns the actor of a change an MCP client made for the
// user.
func MCPActor(userID, clientID string) Actor {
	return Actor{
		Kind:     ActorKindMCP,
		UserID:   null.StringFrom(userID),
		ClientID: null.StringFrom(clientID),
	}
}

// SystemActor returns the actor of a change no person made.
func SystemActor() Actor {
	return Actor{Kind: ActorKindSystem}
}
