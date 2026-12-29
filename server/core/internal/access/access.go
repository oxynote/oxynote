// Package access provides the rules that decide what a member may do with
// a document or an organization-wide resource.
package access

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/guregu/null/v5"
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

	// ErrGroupMaintainers is returned when a grant has the options of
	// another subject type, lists maintainers next to the whole group's
	// maintainer flag, or lists one person twice.
	ErrGroupMaintainers = errutil.New(http.StatusBadRequest, "document_access.group_maintainers", "only a group grant without the maintainer flag lists maintainers, each once")

	// ErrNoOptions is returned when a grant whose subject type has no
	// options is decoded with some.
	ErrNoOptions = errors.New("the subject type has no options")

	// ErrUnknownMaintainer is returned when a group grant lists a
	// maintainer who is not in the group.
	ErrUnknownMaintainer = errutil.New(http.StatusBadRequest, "document_access.unknown_maintainer", "listed maintainers must be members of their group")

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

	// ErrInsufficientRole is returned when a member's role on a document
	// is too low for an action.
	ErrInsufficientRole = errutil.New(http.StatusForbidden, "document_access.insufficient_role", "your role on this document does not allow this")

	// ErrRestrictedSubtree is returned when a member deletes a document
	// together with everything below it, without being an admin of every
	// one or their creator who can still edit them all.
	ErrRestrictedSubtree = errutil.New(http.StatusForbidden, "document_access.restricted_subtree", "only admins of every document below, or the person who created them all and can still edit them, can delete this document")

	// ErrReviewerNoAccess is returned when a review is requested from a
	// member who cannot see the document.
	ErrReviewerNoAccess = errutil.New(http.StatusBadRequest, "document_access.reviewer_no_access", "the reviewer cannot see this document")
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

// Allows checks that the role may do what the given least role may do. A
// hidden document is not found, so its existence stays unknown.
func (r Role) Allows(least Role) error {
	if r == RoleHidden {
		return errutil.ErrNotFound
	}

	if slices.Index(_roleOrder, r) < slices.Index(_roleOrder, least) {
		return ErrInsufficientRole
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

	// Maintainer indicates whether the subject maintains the document. On
	// a group grant it covers every member of the group.
	Maintainer bool `json:"maintainer" db:"maintainer"`

	// Options holds the data only the subject's type has, or nil.
	Options Options `json:"options,omitzero" db:"-"`
}

// UnmarshalJSON decodes the grant with the options of its subject type.
func (g *Grant) UnmarshalJSON(data []byte) error {
	type grant Grant

	var raw struct {
		grant

		Options *json.RawMessage `json:"options"`
	}

	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}

	*g = Grant(raw.grant)

	if raw.Options == nil {
		return nil
	}

	switch g.Subject.Type {
	case SubjectGroup:
		var o GroupOptions
		if err := json.Unmarshal(*raw.Options, &o); err != nil {
			return err
		}

		g.Options = o

		return nil
	default:
		return ErrNoOptions
	}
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

	if g.Options == nil {
		return nil
	}

	if g.Options.Type() != g.Subject.Type {
		return ErrGroupMaintainers
	}

	return g.Options.Validate(g)
}

// hasMaintainer reports whether the grant makes anyone a maintainer.
func (g Grant) hasMaintainer() bool {
	return g.Maintainer || g.Options != nil && g.Options.HasMaintainers()
}

// isHeld reports whether the grant gives its role to anyone. A group grant
// does only while its group is populated.
func (g Grant) isHeld(populated map[string]bool) bool {
	return g.Subject.Type != SubjectGroup || populated[g.Subject.ID]
}

// GroupOptions represents the options of a group grant.
type GroupOptions struct {
	// MaintainerIDs specifies the users of the group who maintain the
	// document when the whole group does not.
	MaintainerIDs []string `json:"maintainerIds"`
}

// Type returns SubjectGroup.
func (o GroupOptions) Type() SubjectType {
	return SubjectGroup
}

// Validate reports whether the listed maintainers fit the grant: no whole
// group maintainer flag, no viewer role and no user listed twice.
func (o GroupOptions) Validate(g Grant) error {
	if len(o.MaintainerIDs) == 0 {
		return nil
	}

	if g.Maintainer {
		return ErrGroupMaintainers
	}

	if g.Role == RoleViewer {
		return ErrViewerMaintainer
	}

	ids := slices.Clone(o.MaintainerIDs)
	slices.Sort(ids)

	if len(slices.Compact(ids)) != len(o.MaintainerIDs) {
		return ErrGroupMaintainers
	}

	return nil
}

// HasMaintainers reports whether the group grant lists any maintainer.
func (o GroupOptions) HasMaintainers() bool {
	return len(o.MaintainerIDs) > 0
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

// RoleFor returns the role the caller holds: the highest of Everyone and
// every grant that names the caller or one of their groups. An owner is an
// admin everywhere.
func (r Rules) RoleFor(c Caller) Role {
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

// HasAdmin reports whether a grant makes anyone an admin. populated holds
// the ids of the groups that have members.
func (r Rules) HasAdmin(populated map[string]bool) bool {
	return slices.ContainsFunc(r.Grants, func(g Grant) bool {
		return g.Role == RoleAdmin && g.isHeld(populated)
	})
}

// HasMaintainer reports whether a grant makes anyone a maintainer. populated
// holds the ids of the groups that have members.
func (r Rules) HasMaintainer(populated map[string]bool) bool {
	return slices.ContainsFunc(r.Grants, func(g Grant) bool {
		return g.hasMaintainer() && g.isHeld(populated)
	})
}

// AllowsView reports whether the caller may see the document.
func (r Rules) AllowsView(c Caller) error {
	return r.RoleFor(c).Allows(RoleViewer)
}

// CanManage reports whether the caller is an admin of the document.
func (r Rules) CanManage(c Caller) bool {
	return r.RoleFor(c) == RoleAdmin
}

// Subtree represents what decides who may delete a document together with
// every document below it.
type Subtree struct {
	// CreatorIDs specifies the user who created each document. It is
	// invalid for a document whose creator is unknown.
	CreatorIDs []null.String

	// Rules specifies the rules of the root document and of every
	// document below it that owns rules.
	Rules []Rules
}

// AllowsDelete reports whether the caller may delete the subtree: an admin
// of every document in it, or the creator of them all who can still edit
// each of them.
func (s Subtree) AllowsDelete(c Caller) error {
	created := !slices.ContainsFunc(s.CreatorIDs, func(id null.String) bool {
		return id.ValueOrZero() != c.UserID
	})

	for _, r := range s.Rules {
		role := r.RoleFor(c)
		if role == RoleAdmin || (created && role == RoleEditor) {
			continue
		}

		return ErrRestrictedSubtree
	}

	return nil
}

// Index represents the access rules of every document in an
// organization.
type Index struct {
	// Parents specifies the parent of each document, invalid for a
	// top-level one.
	Parents map[xid.ID]null.Value[xid.ID]

	// Rules specifies the rules of each document that owns them, keyed by
	// the document's id.
	Rules map[xid.ID]Rules
}

// RoleFor returns the role the caller holds on a document. The rules of
// the document or of its nearest ancestor with rules decide. Without any,
// the document is hidden from everyone but owners, as FetchDocumentRules
// has it. A document outside the index is hidden, and so is one in a
// parent cycle that holds no rules.
func (ix Index) RoleFor(id xid.ID, c Caller) Role {
	// a cycle never reaches a top-level document, so the walk stops once
	// it has taken more steps than there are documents.
	for range len(ix.Parents) {
		parentID, ok := ix.Parents[id]
		if !ok {
			return RoleHidden
		}

		if rules, ok := ix.Rules[id]; ok {
			return rules.RoleFor(c)
		}

		if !parentID.Valid {
			return Rules{Everyone: RoleHidden}.RoleFor(c)
		}

		id = parentID.V
	}

	return RoleHidden
}

// Viewable returns the documents the caller can view and the ones hidden
// from them.
func (ix Index) Viewable(c Caller) ([]xid.ID, []xid.ID) {
	var visible, hidden []xid.ID

	for id := range ix.Parents {
		if ix.RoleFor(id, c) == RoleHidden {
			hidden = append(hidden, id)
			continue
		}

		visible = append(visible, id)
	}

	return visible, hidden
}

// Shown returns the role of every document the caller is shown: each one
// they can view, and each hidden ancestor of those as RoleHidden, so a
// tree can still place them.
func (ix Index) Shown(c Caller) map[xid.ID]Role {
	res := make(map[xid.ID]Role, len(ix.Parents))

	for id := range ix.Parents {
		role := ix.RoleFor(id, c)
		if role == RoleHidden {
			continue
		}

		res[id] = role

		// an ancestor already in the result has its own ancestors there
		// too, so the walk stops at it.
		for parentID := ix.Parents[id]; parentID.Valid; parentID = ix.Parents[parentID.V] {
			if _, ok := res[parentID.V]; ok {
				break
			}

			res[parentID.V] = RoleHidden
		}
	}

	return res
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
// organization.
func NewCaller(userID string, groupIDs []xid.ID, role org.Role) Caller {
	return Caller{
		UserID:   userID,
		GroupIDs: groupIDs,
		Owner:    role == org.RoleOwner,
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
		maintainer = maintainer || g.hasMaintainer()
	}

	if !admin {
		return ErrNoAdmin
	}

	if !maintainer {
		return ErrNoMaintainer
	}

	return nil
}

// Options represents the grant data only one subject type has.
type Options interface {
	// Type returns the subject type the options belong to.
	Type() SubjectType

	// Validate reports whether the options fit the grant.
	Validate(g Grant) error

	// HasMaintainers reports whether the options name any maintainer.
	HasMaintainers() bool
}
