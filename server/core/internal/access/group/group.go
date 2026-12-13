// Package group provides the domain types for the access groups an
// organization sorts its members into.
package group

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/strutil"
	"github.com/oxynote/oxynote/server/core/pkg/timeutil"
	"github.com/rs/xid"
)

const (
	// _maxGroupNameLength is the most characters a group name holds.
	_maxGroupNameLength = 64

	// _imageFolderFormat is the storage folder format for the images of
	// an organization's groups.
	_imageFolderFormat = "organizations/%s/access-groups/images"

	// ImagePathFormat is the URL path format a group's image is served
	// under. The router mounts the image routes on it and the rows store
	// it, so the two must not drift apart.
	ImagePathFormat = "/api/access-groups/%s/image"
)

var (
	// ErrInvalidGroupName is returned when a group is given a name that is
	// empty or only white space.
	ErrInvalidGroupName = errutil.New(http.StatusBadRequest, "access_group.invalid_name", "group name cannot be empty")

	// ErrGroupNameTooLong is returned when a group name holds more than
	// _maxGroupNameLength characters.
	ErrGroupNameTooLong = errutil.New(http.StatusBadRequest, "access_group.name_too_long", "group name cannot be longer than 64 characters")

	// ErrDuplicateGroupName is returned when a group is given a name the
	// organization already uses.
	ErrDuplicateGroupName = errutil.New(http.StatusConflict, "access_group.duplicate_name", "group name is already in use")

	// ErrUnknownMember is returned when a group is given a user who is not
	// a member of its organization.
	ErrUnknownMember = errutil.New(http.StatusBadRequest, "access_group.unknown_member", "group members must belong to the organization")

	// ErrLastAdmin is returned when a group that is the only admin of a
	// document is deleted.
	ErrLastAdmin = errutil.New(http.StatusConflict, "access_group.last_admin", "group is the only admin of a document")

	// ErrLastMaintainer is returned when a group that is the only
	// maintainer of a document is deleted.
	ErrLastMaintainer = errutil.New(http.StatusConflict, "access_group.last_maintainer", "group is the only maintainer of a document")
)

// Group represents a named set of organization members that access is
// granted to. A member may be in many groups.
type Group struct {
	// ID specifies the unique identifier of the group.
	ID xid.ID `json:"id" db:"id"`

	// OrganizationID specifies the organization the group belongs to.
	OrganizationID string `json:"organizationId" db:"fk_organization_id"`

	// Name specifies the name of the group.
	Name string `json:"name" db:"name"`

	// Image specifies the URL the group's image is served under, if it
	// has one.
	Image null.String `json:"image" db:"image"`

	// UserIDs specifies the users in the group, in the order they joined
	// the organization.
	UserIDs []string `json:"userIds" db:"-"`

	// CreatedAt specifies when the group was created.
	CreatedAt time.Time `json:"createdAt" db:"created_at"`

	// UpdatedAt specifies when the group was last renamed.
	UpdatedAt time.Time `json:"updatedAt" db:"updated_at"`
}

// NewGroup creates a group with no members from the given input. It fails on
// an input Validate refuses.
func NewGroup(inp Input, organizationID string) (Group, error) {
	inp = inp.sanitize()

	if err := inp.Validate(); err != nil {
		return Group{}, err
	}

	tstamp := timeutil.Now()

	return Group{
		ID:             xid.New(),
		OrganizationID: organizationID,
		Name:           inp.Name,
		UserIDs:        []string{},
		CreatedAt:      tstamp,
		UpdatedAt:      tstamp,
	}, nil
}

// ApplyUpdate returns the group renamed as the input describes. It fails on
// an input Validate refuses. The receiver is left untouched.
func (g Group) ApplyUpdate(inp Input) (Group, error) {
	inp = inp.sanitize()

	if err := inp.Validate(); err != nil {
		return Group{}, err
	}

	g.Name = inp.Name
	g.UpdatedAt = timeutil.Now()

	return g, nil
}

// Input is the input for creating or renaming a group.
type Input struct {
	// Name specifies the name of the group.
	Name string `json:"name"`
}

// Validate reports whether the input, once sanitized, names a group.
func (inp Input) Validate() error {
	return strutil.ValidateName(inp.sanitize().Name, _maxGroupNameLength, ErrInvalidGroupName, ErrGroupNameTooLong)
}

// sanitize returns the input with the white space around its name
// removed.
func (inp Input) sanitize() Input {
	inp.Name = strings.TrimSpace(inp.Name)

	return inp
}

// MembersInput is the input for replacing the members of a group.
type MembersInput struct {
	// UserIDs specifies every user the group should hold.
	UserIDs []string `json:"userIds"`
}

// Users returns the requested users without repeats.
func (inp MembersInput) Users() []string {
	userIDs := slices.Clone(inp.UserIDs)
	slices.Sort(userIDs)

	return slices.Compact(userIDs)
}

// ImageFolder returns the storage folder holding the images of the given
// organization's groups, each stored under its group's id.
func ImageFolder(organizationID string) string {
	return fmt.Sprintf(_imageFolderFormat, organizationID)
}

// ImagePath returns the URL path the given group's image is served under.
func ImagePath(id xid.ID) string {
	return fmt.Sprintf(ImagePathFormat, id)
}
