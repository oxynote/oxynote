package mcp

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/oxynote/oxynote/server/core/pkg/errutil"
)

// All available Access constants.
const (
	// AccessOff offers no tool of a category.
	AccessOff Access = "off"

	// AccessRead offers the tools that change nothing.
	AccessRead Access = "read"

	// AccessWrite offers every tool of a category.
	AccessWrite Access = "write"
)

var (
	// ErrInvalidAccess is returned when a category is missing its access or
	// has one it does not offer.
	ErrInvalidAccess = errutil.New(http.StatusBadRequest, "mcp.invalid_access", "invalid access")

	// ErrDocumentWriteRequired is returned when a client may write tags,
	// variables or hooks but not documents.
	ErrDocumentWriteRequired = errutil.New(http.StatusBadRequest, "mcp.document_write_required", "write access to tags, variables and hooks requires write access to documents")
)

// Access names what a client may do in one category of tools.
type Access string

// Validate reports whether the access is a known one.
func (a Access) Validate() error {
	switch a {
	case AccessOff, AccessRead, AccessWrite:
		return nil
	default:
		return ErrInvalidAccess
	}
}

// MarshalText returns the access as text.
func (a Access) MarshalText() ([]byte, error) {
	return []byte(a), nil
}

// UnmarshalText parses an access, trimmed and lowercased. An unknown access
// is kept, so Validate reports it with its error code.
func (a *Access) UnmarshalText(text []byte) error {
	*a = Access(strings.ToLower(strings.TrimSpace(string(text))))

	return nil
}

// Permissions holds what a client may do in each category of tools.
type Permissions struct {
	// Documents specifies the access to documents: read or write.
	Documents Access `json:"documents"`

	// Tags specifies the access to tags: read or write.
	Tags Access `json:"tags"`

	// Variables specifies the access to variables: read or write.
	Variables Access `json:"variables"`

	// Hooks specifies the access to hooks: read or write.
	Hooks Access `json:"hooks"`

	// DataSources specifies the access to data sources: off or read.
	DataSources Access `json:"dataSources"`
}

// Validate reports whether every category has an access it offers, and
// whether write access comes with write access to documents.
func (p Permissions) Validate() error {
	writable := []Access{p.Documents, p.Tags, p.Variables, p.Hooks}

	for _, a := range append(writable, p.DataSources) {
		if err := a.Validate(); err != nil {
			return err
		}
	}

	if slices.Contains(writable, AccessOff) || p.DataSources == AccessWrite {
		return ErrInvalidAccess
	}

	if p.Documents != AccessWrite && slices.Contains(writable, AccessWrite) {
		return ErrDocumentWriteRequired
	}

	return nil
}

// Allows reports whether a client with the permissions may use the tool.
func (p Permissions) Allows(t Tool) bool {
	a := p.access(t.Category)

	return a == AccessWrite || a == AccessRead && !t.Write
}

// access returns the access to a category.
func (p Permissions) access(c Category) Access {
	switch c {
	case CategoryDocuments:
		return p.Documents
	case CategoryTags:
		return p.Tags
	case CategoryVariables:
		return p.Variables
	case CategoryHooks:
		return p.Hooks
	case CategoryDataSources:
		return p.DataSources
	default:
		return AccessOff
	}
}

// Value transforms the permissions into a database entry.
func (p Permissions) Value() (driver.Value, error) {
	// NOCOV: error case cannot happen since every field is text.
	return json.Marshal(p)
}

// Scan transforms a database entry into permissions. It fails on permissions
// Validate refuses, so a broken entry never gives access.
func (p *Permissions) Scan(src any) error {
	var (
		data        []byte
		permissions Permissions
	)

	switch v := src.(type) {
	case []byte:
		data = v
	case string:
		data = []byte(v)
	default:
		return errors.New("invalid permissions type")
	}

	if err := json.Unmarshal(data, &permissions); err != nil {
		return err
	}

	if err := permissions.Validate(); err != nil {
		return fmt.Errorf("validating permissions: %w", err)
	}

	*p = permissions

	return nil
}
