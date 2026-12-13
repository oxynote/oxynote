package access

import (
	"net/http"
	"slices"
	"strings"

	"github.com/oxynote/oxynote/server/core/pkg/errutil"
)

// All available Resource constants.
const (
	// ResourceTags is the organization's tags.
	ResourceTags Resource = "tags"

	// ResourceVariables is the organization's variables.
	ResourceVariables Resource = "variables"

	// ResourceDataSources is the organization's data sources.
	ResourceDataSources Resource = "data-sources"
)

var (
	// ErrInvalidResource is returned when a resource is unknown.
	ErrInvalidResource = errutil.New(http.StatusNotFound, "resource_access.invalid_resource", "the resource must be tags, variables or data-sources")

	// ErrInvalidManager is returned when a manager names neither a user
	// nor a valid group id.
	ErrInvalidManager = errutil.New(http.StatusBadRequest, "resource_access.invalid_manager", "a manager must name a user or a group")

	// ErrDuplicateManager is returned when one subject is listed twice.
	ErrDuplicateManager = errutil.New(http.StatusBadRequest, "resource_access.duplicate_manager", "a user or a group can be listed only once")

	// ErrUnknownManager is returned when a manager is a user or a group
	// outside the organization.
	ErrUnknownManager = errutil.New(http.StatusBadRequest, "resource_access.unknown_manager", "managers must be members and groups of the organization")

	// ErrForbiddenResource is returned when a member who neither owns the
	// organization nor manages a resource changes it.
	ErrForbiddenResource = errutil.New(http.StatusForbidden, "resource_access.forbidden", "only owners and managers can change this")
)

// Resource represents a kind of organization-wide item that members
// manage.
type Resource string

// Resources returns every resource, in a fixed order.
func Resources() []Resource {
	return []Resource{ResourceTags, ResourceVariables, ResourceDataSources}
}

// Validate reports whether the resource is a known one.
func (r Resource) Validate() error {
	if !slices.Contains(Resources(), r) {
		return ErrInvalidResource
	}

	return nil
}

// MarshalText returns the resource as text.
func (r Resource) MarshalText() ([]byte, error) {
	return []byte(r), nil
}

// UnmarshalText parses a resource, trimmed and lowercased. An unknown
// resource is kept, so Validate reports it with its error code.
func (r *Resource) UnmarshalText(text []byte) error {
	*r = Resource(strings.ToLower(strings.TrimSpace(string(text))))

	return nil
}

// Managers represents who may manage a resource besides the owners.
type Managers struct {
	// Resource specifies the resource that is managed.
	Resource Resource `json:"resource"`

	// Subjects specifies the members and groups that manage it.
	Subjects []Subject `json:"managers"`
}

// NewManagers creates the managers of a resource from the given input. It
// fails on an unknown resource or an input Validate refuses.
func NewManagers(inp ManagersInput, resource Resource) (Managers, error) {
	if err := resource.Validate(); err != nil {
		return Managers{}, err
	}

	if err := inp.Validate(); err != nil {
		return Managers{}, err
	}

	return Managers{
		Resource: resource,
		Subjects: inp.Managers,
	}, nil
}

// CanEdit reports whether the caller may edit the resource: they own the
// organization or are one of the managers, directly or through a group.
func (m Managers) CanEdit(c Caller) bool {
	return c.Owner || slices.ContainsFunc(m.Subjects, c.isSubject)
}

// ManagersInput is the input for setting who manages a resource.
type ManagersInput struct {
	// Managers specifies the members and groups that manage it. An empty
	// list leaves it to the owners.
	Managers []Subject `json:"managers"`
}

// Validate reports whether every manager is a valid subject, listed once.
func (inp ManagersInput) Validate() error {
	seen := make(map[Subject]bool, len(inp.Managers))

	for _, s := range inp.Managers {
		if err := s.validate(); err != nil {
			return ErrInvalidManager
		}

		if seen[s] {
			return ErrDuplicateManager
		}

		seen[s] = true
	}

	return nil
}
