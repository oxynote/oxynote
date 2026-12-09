// Package access provides the rules that decide what a member may do with
// a document or an organization-wide resource.
package access

import (
	"net/http"
	"slices"
	"strings"

	"github.com/oxynote/oxynote/server/core/internal/org"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/rs/xid"
)

// All available Role constants.
const (
	// RoleHidden is a member who cannot see the document.
	RoleHidden Role = "hidden"

	// RoleViewer is a member who reads the document.
	RoleViewer Role = "viewer"

	// RoleEditor is a member who changes the document.
	RoleEditor Role = "editor"

	// RoleAdmin is a member who also manages who may access the
	// document.
	RoleAdmin Role = "admin"
)

// All available SubjectType constants.
const (
	// SubjectUser is a grant to one member, named by their user id.
	SubjectUser SubjectType = "user"

	// SubjectGroup is a grant to every member of an access group.
	SubjectGroup SubjectType = "group"
)

var (
	// ErrInvalidRole is returned when a role is unknown or not allowed in
	// its place.
	ErrInvalidRole = errutil.New(http.StatusBadRequest, "document_access.invalid_role", "everyone must be hidden, viewer or editor and a grant must be viewer, editor or admin")

	// ErrInvalidSubject is returned when a grant names neither a user nor
	// a valid group id.
	ErrInvalidSubject = errutil.New(http.StatusBadRequest, "document_access.invalid_subject", "a grant must name a user or a group")

	// ErrDuplicateSubject is returned when one subject is granted twice.
	ErrDuplicateSubject = errutil.New(http.StatusBadRequest, "document_access.duplicate_subject", "a user or a group can be granted only once")

	// ErrViewerMaintainer is returned when a viewer grant is marked as
	// maintainer.
	ErrViewerMaintainer = errutil.New(http.StatusBadRequest, "document_access.viewer_maintainer", "only editors and admins can be maintainers")

	// ErrNoAdmin is returned when the grants hold no admin.
	ErrNoAdmin = errutil.New(http.StatusBadRequest, "document_access.no_admin", "a document needs at least one admin")

	// ErrNoMaintainer is returned when the grants hold no maintainer.
	ErrNoMaintainer = errutil.New(http.StatusBadRequest, "document_access.no_maintainer", "a document needs at least one maintainer")

	// ErrUnknownSubject is returned when a grant names a user or a group
	// outside the organization.
	ErrUnknownSubject = errutil.New(http.StatusBadRequest, "document_access.unknown_subject", "grants must name members and groups of the organization")

	// ErrTopLevelRules is returned when a top-level document is asked to
	// inherit, since there is nothing to inherit from.
	ErrTopLevelRules = errutil.New(http.StatusConflict, "document_access.top_level_rules", "a top-level document must keep its own rules")

	// ErrRulesChanged is returned when the rules a moved document follows
	// keep changing while the move copies them.
	ErrRulesChanged = errutil.New(http.StatusConflict, "document_access.rules_changed", "the access rules changed during the move, try again")

	// ErrForbidden is returned when a member who is not an admin of the
	// document changes its rules.
	ErrForbidden = errutil.New(http.StatusForbidden, "document_access.forbidden", "only admins can change the access rules")
)

// _roleOrder lists the roles from least to most permitted.
var _roleOrder = []Role{RoleHidden, RoleViewer, RoleEditor, RoleAdmin}

// Role represents what a member may do with a document.
type Role string

// Validate reports whether the role is a known one.
func (r Role) Validate() error {
	if !slices.Contains(_roleOrder, r) {
		return ErrInvalidRole
	}

	return nil
}

// MarshalText returns the role as text.
func (r Role) MarshalText() ([]byte, error) {
	return []byte(r), nil
}

// UnmarshalText parses a role, trimmed and lowercased. An unknown role is
// kept, so Validate reports it with its error code.
func (r *Role) UnmarshalText(text []byte) error {
	*r = Role(strings.ToLower(strings.TrimSpace(string(text))))

	return nil
}

// SubjectType represents the kind of subject a grant names.
type SubjectType string

// Validate reports whether the subject type is a known one.
func (st SubjectType) Validate() error {
	switch st {
	case SubjectUser, SubjectGroup:
		return nil
	default:
		return ErrInvalidSubject
	}
}

// MarshalText returns the subject type as text.
func (st SubjectType) MarshalText() ([]byte, error) {
	return []byte(st), nil
}

// UnmarshalText parses a subject type, trimmed and lowercased. An unknown
// type is kept, so Validate reports it with its error code.
func (st *SubjectType) UnmarshalText(text []byte) error {
	*st = SubjectType(strings.ToLower(strings.TrimSpace(string(text))))

	return nil
}

// Subject represents who a grant is for.
type Subject struct {
	// Type specifies whether the subject is a user or a group.
	Type SubjectType `json:"type" db:"type"`

	// ID specifies the user id or the group id.
	ID string `json:"id" db:"id"`
}

// validate reports whether the subject names a user or a valid group id.
func (s Subject) validate() error {
	if err := s.Type.Validate(); err != nil {
		return err
	}

	if s.ID == "" {
		return ErrInvalidSubject
	}

	if s.Type == SubjectGroup {
		if _, err := xid.FromString(s.ID); err != nil {
			return ErrInvalidSubject
		}
	}

	return nil
}

// Grant represents the role one subject holds on a document.
type Grant struct {
	// Subject specifies who the grant is for.
	Subject Subject `json:"subject" db:"subject"`

	// Role specifies the role the grant gives.
	Role Role `json:"role" db:"role"`

	// Maintainer indicates whether the subject maintains the document.
	Maintainer bool `json:"maintainer" db:"maintainer"`
}

// validate reports whether the grant gives a grant role to a valid subject.
func (g Grant) validate() error {
	if err := g.Role.Validate(); err != nil {
		return err
	}

	if g.Role == RoleHidden {
		return ErrInvalidRole
	}

	if err := g.Subject.validate(); err != nil {
		return err
	}

	if g.Maintainer && g.Role == RoleViewer {
		return ErrViewerMaintainer
	}

	return nil
}

// Rules represents the access rules a document follows.
type Rules struct {
	// SourceDocumentID specifies the document that owns the rules: the
	// document itself or its nearest ancestor with rules. It is zero when
	// none has them; then the document is hidden from everyone but owners.
	SourceDocumentID xid.ID `json:"sourceDocumentId"`

	// Everyone specifies the role every member of the organization holds.
	Everyone Role `json:"everyone"`

	// Grants specifies the roles given to single members and groups on
	// top of Everyone.
	Grants []Grant `json:"grants"`
}

// NewRules creates the rules a document owns from the given input. It
// fails on an input Validate refuses.
func NewRules(inp RulesInput, documentID xid.ID) (Rules, error) {
	if err := inp.Validate(); err != nil {
		return Rules{}, err
	}

	return Rules{
		SourceDocumentID: documentID,
		Everyone:         inp.Everyone,
		Grants:           inp.Grants,
	}, nil
}

// CreatorRules returns the rules a new top-level document starts with:
// everyone is an editor, and its creator is admin and maintainer.
func CreatorRules(documentID xid.ID, creatorID string) Rules {
	return Rules{
		SourceDocumentID: documentID,
		Everyone:         RoleEditor,
		Grants: []Grant{{
			Subject:    Subject{Type: SubjectUser, ID: creatorID},
			Role:       RoleAdmin,
			Maintainer: true,
		}},
	}
}

// roleFor returns the role the caller holds: the highest of Everyone and
// every grant that names the caller or one of their groups. An owner is an
// admin everywhere.
func (r Rules) roleFor(c Caller) Role {
	if c.Owner {
		return RoleAdmin
	}

	role := r.Everyone

	for _, g := range r.Grants {
		if !c.isSubject(g.Subject) {
			continue
		}

		if slices.Index(_roleOrder, g.Role) > slices.Index(_roleOrder, role) {
			role = g.Role
		}
	}

	return role
}

// AllowsView reports whether the caller may see the document. A hidden
// document is not found, so its existence stays unknown.
func (r Rules) AllowsView(c Caller) error {
	if r.roleFor(c) == RoleHidden {
		return errutil.ErrNotFound
	}

	return nil
}

// AllowsManage reports whether the caller may change the rules. A document
// hidden from the caller is not found, as in AllowsView.
func (r Rules) AllowsManage(c Caller) error {
	switch r.roleFor(c) {
	case RoleAdmin:
		return nil
	case RoleHidden:
		return errutil.ErrNotFound
	default:
		return ErrForbidden
	}
}

// CanManage reports whether the caller is an admin of the document.
func (r Rules) CanManage(c Caller) bool {
	return r.roleFor(c) == RoleAdmin
}

// Caller represents the member whose access is decided.
type Caller struct {
	// UserID specifies the member's user id.
	UserID string

	// GroupIDs specifies the access groups the member is in.
	GroupIDs []xid.ID

	// Owner indicates whether the member owns the organization.
	Owner bool
}

// NewCaller creates the caller for a member with the given role in the
// organization. An admin of the organization owns it.
func NewCaller(userID string, groupIDs []xid.ID, role org.Role) Caller {
	return Caller{
		UserID:   userID,
		GroupIDs: groupIDs,
		Owner:    role == org.RoleAdmin,
	}
}

// isSubject reports whether a grant to the subject applies to the caller.
func (c Caller) isSubject(s Subject) bool {
	switch s.Type {
	case SubjectUser:
		return s.ID == c.UserID
	case SubjectGroup:
		return slices.ContainsFunc(c.GroupIDs, func(id xid.ID) bool {
			return id.String() == s.ID
		})
	default:
		return false
	}
}

// Departure lists the documents whose rules lost a member who left the
// organization.
type Departure struct {
	// MaintainedIDs specifies the documents the member maintained.
	MaintainedIDs []xid.ID

	// NoMaintainerIDs specifies the documents left without a maintainer.
	NoMaintainerIDs []xid.ID

	// NoAdminIDs specifies the documents left without an admin.
	NoAdminIDs []xid.ID
}

// RulesInput is the input for giving a document its own rules.
type RulesInput struct {
	// Everyone specifies the role every member of the organization holds.
	Everyone Role `json:"everyone"`

	// Grants specifies the roles given to single members and groups.
	Grants []Grant `json:"grants"`
}

// Validate reports whether the input gives everyone a role they may hold
// and holds valid grants, each subject once, with at least one admin and
// one maintainer.
func (inp RulesInput) Validate() error {
	if err := inp.Everyone.Validate(); err != nil {
		return err
	}

	if inp.Everyone == RoleAdmin {
		return ErrInvalidRole
	}

	seen := make(map[Subject]bool, len(inp.Grants))

	var admin, maintainer bool

	for _, g := range inp.Grants {
		if err := g.validate(); err != nil {
			return err
		}

		if seen[g.Subject] {
			return ErrDuplicateSubject
		}

		seen[g.Subject] = true
		admin = admin || g.Role == RoleAdmin
		maintainer = maintainer || g.Maintainer
	}

	if !admin {
		return ErrNoAdmin
	}

	if !maintainer {
		return ErrNoMaintainer
	}

	return nil
}
