// Package mcp provides the domain types for the MCP clients users approve.
package mcp

import (
	"net/http"
	"strings"
	"time"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/strutil"
)

const (
	// LastUsedInterval is how far behind a client's last used time may be,
	// so that not every request writes it.
	LastUsedInterval = 5 * time.Minute

	// _maxNameLength is the most characters a client name holds.
	_maxNameLength = 128
)

var (
	// ErrInvalidName is returned when a client is given a name that is empty
	// or only white space.
	ErrInvalidName = errutil.New(http.StatusBadRequest, "mcp.invalid_client_name", "client name cannot be empty")

	// ErrNameTooLong is returned when a client name holds more than
	// _maxNameLength characters.
	ErrNameTooLong = errutil.New(http.StatusBadRequest, "mcp.client_name_too_long", "client name cannot be longer than 128 characters")
)

// Client represents an MCP client as one user approved it.
type Client struct {
	// ID is the OAuth client id.
	ID string `json:"id" db:"id"`

	// ConsentID is the id of the user's approval. Better Auth removes the
	// client by it.
	ConsentID string `json:"consentId" db:"consent_id"`

	// Name is the name the user gave the client, null until they do.
	Name null.String `json:"name" db:"name"`

	// RegisteredName is the name the client registered with.
	RegisteredName null.String `json:"registeredName" db:"registered_name"`

	// Permissions specifies what the client may do.
	Permissions Permissions `json:"permissions" db:"permissions"`

	// AuthorizedAt is the moment the user first approved the client.
	AuthorizedAt time.Time `json:"authorizedAt" db:"authorized_at"`

	// LastUsedAt is the moment of the client's last request, null when it
	// made none. It may be LastUsedInterval behind.
	LastUsedAt null.Time `json:"lastUsedAt" db:"last_used_at"`
}

// ApplyUpdate returns the client with the input's permissions and, when
// set, its name. It fails on an input Validate refuses.
func (c Client) ApplyUpdate(inp UpdateInput) (Client, error) {
	inp = inp.sanitize()

	if err := inp.Validate(); err != nil {
		return Client{}, err
	}

	if inp.Name.Valid {
		c.Name = inp.Name
	}

	c.Permissions = inp.Permissions

	return c, nil
}

// UpdateInput is the input for changing a client.
type UpdateInput struct {
	// Name is the new name of the client. Null keeps the current one.
	Name null.String `json:"name"`

	// Permissions specifies what the client may do.
	Permissions Permissions `json:"permissions"`
}

// Validate reports whether the input, once sanitized, can change a client.
func (ui UpdateInput) Validate() error {
	sanitized := ui.sanitize()

	if sanitized.Name.Valid {
		err := strutil.ValidateName(sanitized.Name.String, _maxNameLength, ErrInvalidName, ErrNameTooLong)
		if err != nil {
			return err
		}
	}

	return sanitized.Permissions.Validate()
}

// sanitize returns the input with the white space around its name removed.
func (ui UpdateInput) sanitize() UpdateInput {
	ui.Name.String = strings.TrimSpace(ui.Name.String)

	return ui
}
