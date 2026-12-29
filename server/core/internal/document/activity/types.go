package activity

import (
	"net/http"
	"reflect"
	"strings"
	"time"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/comment"
	"github.com/oxynote/oxynote/server/core/internal/document/hook"
	"github.com/oxynote/oxynote/server/core/internal/tag"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/timeutil"
	"github.com/rs/xid"
)

// All available Category constants.
const (
	CategoryDocument Category = "document"
	CategoryContent  Category = "content"
	CategoryBranch   Category = "branch"
	CategoryReview   Category = "review"
	CategoryComment  Category = "comment"
	CategoryHook     Category = "hook"
	CategoryTag      Category = "tag"
	CategoryAccess   Category = "access"
)

// All available Type constants.
const (
	TypeDocumentCreated     Type = "document.created"
	TypeDocumentDuplicated  Type = "document.duplicated"
	TypeDocumentRenamed     Type = "document.renamed"
	TypeDocumentIconChanged Type = "document.icon-changed"
	TypeDocumentMoved       Type = "document.moved"

	TypeContentEdited Type = "content.edited"

	TypeBranchForked      Type = "branch.forked"
	TypeBranchRenamed     Type = "branch.renamed"
	TypeBranchProtected   Type = "branch.protected"
	TypeBranchUnprotected Type = "branch.unprotected"
	TypeBranchMerged      Type = "branch.merged"
	TypeBranchDeleted     Type = "branch.deleted"

	TypeReviewRequested  Type = "review.requested"
	TypeReviewWithdrawn  Type = "review.withdrawn"
	TypeReviewApproved   Type = "review.approved"
	TypeReviewUnapproved Type = "review.unapproved"

	TypeCommentCreated  Type = "comment.created"
	TypeCommentReplied  Type = "comment.replied"
	TypeCommentResolved Type = "comment.resolved"
	TypeCommentReopened Type = "comment.reopened"
	TypeCommentDetached Type = "comment.detached"

	TypeHookCreated        Type = "hook.created"
	TypeHookUpdated        Type = "hook.updated"
	TypeHookDeleted        Type = "hook.deleted"
	TypeHookReset          Type = "hook.reset"
	TypeHookTriggered      Type = "hook.triggered"
	TypeHookNeedsAttention Type = "hook.needs-attention"

	TypeTagAssigned   Type = "tag.assigned"
	TypeTagUnassigned Type = "tag.unassigned"

	TypeAccessRulesChanged   Type = "access.rules-changed"
	TypeAccessRulesInherited Type = "access.rules-inherited"
)

// ErrInvalidCategory is returned when a query names an unknown category.
var ErrInvalidCategory = errutil.New(http.StatusBadRequest, "activity.invalid_category", "invalid category")

// Category specifies a group of entry types.
type Category string

// Validate reports whether the category is a known one.
func (c Category) Validate() error {
	switch c {
	case CategoryDocument,
		CategoryContent,
		CategoryBranch,
		CategoryReview,
		CategoryComment,
		CategoryHook,
		CategoryTag,
		CategoryAccess:
		return nil
	default:
		return ErrInvalidCategory
	}
}

// MarshalText returns the category as text.
func (c Category) MarshalText() ([]byte, error) {
	return []byte(c), nil
}

// UnmarshalText parses a category.
func (c *Category) UnmarshalText(text []byte) error {
	*c = Category(strings.ToLower(strings.TrimSpace(string(text))))

	return nil
}

// Type specifies what changed.
type Type string

// Category returns the group the type is filtered by.
func (t Type) Category() Category {
	switch t {
	case TypeDocumentCreated,
		TypeDocumentDuplicated,
		TypeDocumentRenamed,
		TypeDocumentIconChanged,
		TypeDocumentMoved:
		return CategoryDocument
	case TypeContentEdited:
		return CategoryContent
	case TypeBranchForked,
		TypeBranchRenamed,
		TypeBranchProtected,
		TypeBranchUnprotected,
		TypeBranchMerged,
		TypeBranchDeleted:
		return CategoryBranch
	case TypeReviewRequested,
		TypeReviewWithdrawn,
		TypeReviewApproved,
		TypeReviewUnapproved:
		return CategoryReview
	case TypeCommentCreated,
		TypeCommentReplied,
		TypeCommentResolved,
		TypeCommentReopened,
		TypeCommentDetached:
		return CategoryComment
	case TypeHookCreated,
		TypeHookUpdated,
		TypeHookDeleted,
		TypeHookReset,
		TypeHookTriggered,
		TypeHookNeedsAttention:
		return CategoryHook
	case TypeTagAssigned, TypeTagUnassigned:
		return CategoryTag
	case TypeAccessRulesChanged, TypeAccessRulesInherited:
		return CategoryAccess
	}

	return ""
}

// NewContentEdited creates the entry of an editor's edits to the branch,
// starting at the given time in the given history entry.
func NewContentEdited(actor document.Actor, doc document.Document, historyEntryID xid.ID, at time.Time) Entry {
	return newEntry(
		actor,
		doc.OrganizationID,
		doc.ID,
		null.ValueFrom(doc.BranchID),
		TypeContentEdited,
		&ContentEdited{
			FirstVersionID: historyEntryID,
			LastVersionID:  historyEntryID,
		},
		at,
	)
}

// NewDocumentCreated creates the entry of a new document.
func NewDocumentCreated(actor document.Actor, doc document.Document) Entry {
	return newDocumentEntry(actor, doc.OrganizationID, doc.ID, TypeDocumentCreated, &NoData{})
}

// NewDocumentDuplicated creates the entry of a document duplicated from
// another.
func NewDocumentDuplicated(actor document.Actor, doc document.Document, sourceID xid.ID) Entry {
	return newDocumentEntry(actor, doc.OrganizationID, doc.ID, TypeDocumentDuplicated, &DocumentDuplicated{
		Source: null.ValueFrom(DocumentRef{ID: sourceID}),
	})
}

// NewDocumentMoved creates the entry of a document moved to a new parent. A
// null parent is the top level.
func NewDocumentMoved(actor document.Actor, organizationID string, documentID xid.ID, parentID null.Value[xid.ID]) Entry {
	return newDocumentEntry(actor, organizationID, documentID, TypeDocumentMoved, &DocumentMoved{
		TopLevel: !parentID.Valid,
		Parent:   null.NewValue(DocumentRef{ID: parentID.V}, parentID.Valid),
	})
}

// NewPersistActivity returns what a persist of the branch adds to its
// log: the editors its content edit is credited to, and its rename and icon
// change. A system write adds nothing.
func NewPersistActivity(before, after document.Document, ui document.UpdateInput) ([]document.Actor, []Entry) {
	if ui.System {
		return nil, nil
	}

	var editors []document.Actor

	if after.ContentEdited(before) {
		editors = ui.Editors
	}

	var changes []Entry

	// a persist after a failed one can carry a rename or an icon change
	// with no one who made it, and that change is not recorded.
	if after.DocumentName != before.DocumentName && ui.Renamer.Valid {
		changes = append(changes, newBranchEntry(ui.Renamer.V, after, TypeDocumentRenamed, &ValueChange{
			From: before.DocumentName,
			To:   after.DocumentName,
		}))
	}

	if after.Icon != before.Icon && ui.IconChanger.Valid {
		changes = append(changes, newBranchEntry(ui.IconChanger.V, after, TypeDocumentIconChanged, &ValueChange{
			From: before.Icon,
			To:   after.Icon,
		}))
	}

	return editors, changes
}

// NewBranchForked creates the entry of a new branch, on that branch.
func NewBranchForked(actor document.Actor, source, fork document.Document) Entry {
	return newBranchEntry(actor, fork, TypeBranchForked, &BranchForked{
		Source: BranchRef{ID: source.BranchID},
	})
}

// Merge holds what a merge replaced on the target branch.
type Merge struct {
	// Reviewers specifies the reviewers of the source branch.
	Reviewers []document.BranchReviewer

	// CommentsCleared specifies how many threads the merge deleted.
	CommentsCleared int

	// HooksBefore specifies the hooks the target branch had.
	HooksBefore []hook.Hook

	// HooksAfter specifies the hooks the target branch has now.
	HooksAfter []hook.Hook
}

// NewBranchMerged creates the entry of a merge, on the target branch.
func NewBranchMerged(actor document.Actor, source, target document.Document, m Merge) Entry {
	approvedBy := []string{}

	for _, r := range m.Reviewers {
		if r.CurrentlyApproved {
			approvedBy = append(approvedBy, r.UserID)
		}
	}

	return newBranchEntry(actor, target, TypeBranchMerged, &BranchMerged{
		Source:          BranchRef{ID: source.BranchID},
		ApprovedBy:      approvedBy,
		CommentsCleared: m.CommentsCleared,
		Hooks:           newHookCount(m.HooksBefore, m.HooksAfter),
	})
}

// NewBranchUpdated creates an entry for each branch setting the update
// changed: its name and its protection.
func NewBranchUpdated(actor document.Actor, before, after document.Document) []Entry {
	var entries []Entry

	if before.BranchName != after.BranchName {
		entries = append(entries, newBranchEntry(actor, after, TypeBranchRenamed, &ValueChange{
			From: before.BranchName,
			To:   after.BranchName,
		}))
	}

	if before.Protected != after.Protected {
		tp := TypeBranchUnprotected
		if after.Protected {
			tp = TypeBranchProtected
		}

		entries = append(entries, newBranchEntry(actor, after, tp, &NoData{}))
	}

	return entries
}

// NewBranchDeleted creates the entry of a deleted branch.
func NewBranchDeleted(actor document.Actor, doc document.Document) Entry {
	return newBranchEntry(actor, doc, TypeBranchDeleted, &BranchDeleted{Name: doc.BranchName})
}

// NewReviewerEntry creates the entry of a review requested from a reviewer
// or withdrawn. Both take back the reviewer's approval, and approvalReset
// says whether there was one.
func NewReviewerEntry(actor document.Actor, tp Type, doc document.Document, reviewerID string, approvalReset bool) Entry {
	return newBranchEntry(actor, doc, tp, &ReviewerChange{
		ReviewerID:    reviewerID,
		ApprovalReset: approvalReset,
	})
}

// NewReviewEntry creates the entry of a review given or taken back on the
// branch.
func NewReviewEntry(actor document.Actor, tp Type, doc document.Document) Entry {
	return newBranchEntry(actor, doc, tp, &NoData{})
}

// NewCommentEntry creates the entry of a comment created, resolved or
// reopened.
func NewCommentEntry(actor document.Actor, tp Type, c comment.Comment) Entry {
	return newCommentEntry(actor, tp, c, &CommentChange{
		Comment: CommentRef{ID: c.ID},
	}, timeutil.Now())
}

// NewCommentReplied creates the entry of a new reply to the comment.
func NewCommentReplied(actor document.Actor, c comment.Comment, r comment.Reply) Entry {
	return newCommentEntry(actor, TypeCommentReplied, c, &CommentReplied{
		Comment: CommentRef{ID: c.ID},
		ReplyID: r.ID,
	}, timeutil.Now())
}

// NewCommentDetached creates the entry of a thread whose text or block was
// deleted by the given edit, made at the time of the edit. The system is
// the actor, because the edit does not tell which of its editors did it.
func NewCommentDetached(c comment.Comment, le comment.LostEdit) Entry {
	return newCommentEntry(document.SystemActor(), TypeCommentDetached, c, &CommentDetached{
		Comment: CommentRef{ID: c.ID},
		EditID:  le.EditID,
		Editors: le.Editors,
	}, le.At)
}

// newCommentEntry creates an entry on the comment's branch.
func newCommentEntry(actor document.Actor, tp Type, c comment.Comment, data any, at time.Time) Entry {
	return newEntry(actor, c.OrganizationID, c.DocumentID, null.ValueFrom(c.BranchID), tp, data, at)
}

// NewTagEntry creates the entry of a tag assigned to or unassigned from
// the branch.
func NewTagEntry(actor document.Actor, tp Type, doc document.Document, t tag.Tag) Entry {
	return newBranchEntry(actor, doc, tp, &TagChange{
		Tag: TagRef{
			ID:    t.ID,
			Name:  t.TagName,
			Color: t.Color,
		},
	})
}

// NewHookCreated creates the entries of a new hook, which can trigger right
// away. The summary is what it found then, or nil.
func NewHookCreated(actor document.Actor, h hook.Hook, summary any) []Entry {
	return append(
		[]Entry{newHookChange(actor, TypeHookCreated, h)},
		newHookTransition(hook.Hook{}, h, summary)...,
	)
}

// NewHookUpdated creates the entries of a stored hook: what a person
// changed, and what became of the hook. Saving the same settings only resets
// the hook, so the entry says that. The summary is what a triggered hook
// found, or nil.
func NewHookUpdated(actor document.Actor, before, after hook.Hook, summary any) []Entry {
	var entries []Entry

	switch {
	case actor.Kind == document.ActorKindSystem:
		// a run changes no settings.
	case after.Settings.Equal(before.Settings):
		entries = append(entries, newHookChange(actor, TypeHookReset, after))
	default:
		entries = append(entries, newHookEntry(actor, TypeHookUpdated, after, &HookUpdated{
			Hook:             newHookRef(after),
			PreviousSettings: before.Settings,
		}))
	}

	return append(entries, newHookTransition(before, after, summary)...)
}

// NewHookDeleted creates the entry of a hook deleted by a user.
func NewHookDeleted(actor document.Actor, h hook.Hook) Entry {
	return newHookChange(actor, TypeHookDeleted, h)
}

// newHookChange creates the entry of a hook created, deleted or reset.
func newHookChange(actor document.Actor, tp Type, h hook.Hook) Entry {
	return newHookEntry(actor, tp, h, &HookChange{Hook: newHookRef(h)})
}

// newHookTransition creates the entry of a hook that triggered, or that can
// no longer check its target. Any other change has none.
func newHookTransition(before, after hook.Hook, summary any) []Entry {
	switch after.TransitionFrom(before) {
	case hook.TransitionTriggered:
		return []Entry{newHookEntry(document.SystemActor(), TypeHookTriggered, after, &HookTriggered{
			Hook:    newHookRef(after),
			Summary: summary,
		})}
	case hook.TransitionNeedsAttention:
		return []Entry{newHookEntry(document.SystemActor(), TypeHookNeedsAttention, after, &HookNeedsAttention{
			Hook:   newHookRef(after),
			Status: after.Status,
		})}
	case hook.TransitionNone:
	}

	return nil
}

// newHookEntry creates an entry on the hook's branch, made now.
func newHookEntry(actor document.Actor, tp Type, h hook.Hook, data any) Entry {
	return newEntry(actor, h.OrganizationID.String, h.DocumentID.V, h.BranchID, tp, data, timeutil.Now())
}

// NewRulesChanged creates the entry of a document's own access rules
// changing from before to after. A zero Rules is a document that owns
// none, so after being zero means the document inherits its rules again.
// teamNames names the teams either side grants. It returns false when
// nothing changed.
func NewRulesChanged(actor document.Actor, organizationID string, documentID xid.ID, before, after access.Rules, teamNames map[string]string) (Entry, bool) {
	ac := newAccessChange(before, after, teamNames)
	if !ac.Everyone.Valid && len(ac.Added)+len(ac.Removed)+len(ac.Changed) == 0 {
		return Entry{}, false
	}

	tp := TypeAccessRulesChanged
	if after.Everyone == "" {
		tp = TypeAccessRulesInherited
	}

	return newDocumentEntry(actor, organizationID, documentID, tp, ac), true
}

// newAccessChange compares two sets of rules.
func newAccessChange(before, after access.Rules, teamNames map[string]string) *AccessChange {
	ac := &AccessChange{
		Added:   []Grant{},
		Removed: []Grant{},
		Changed: []GrantChange{},
	}

	if before.Everyone != after.Everyone {
		ac.Everyone = null.ValueFrom(EveryoneChange{
			From: null.NewValue(before.Everyone, before.Everyone != ""),
			To:   null.NewValue(after.Everyone, after.Everyone != ""),
		})
	}

	old := make(map[access.Subject]access.Grant, len(before.Grants))
	for _, g := range before.Grants {
		old[g.Subject] = g
	}

	for _, g := range after.Grants {
		prev, ok := old[g.Subject]
		delete(old, g.Subject)

		switch {
		case !ok:
			ac.Added = append(ac.Added, newGrant(g, teamNames))
		case !reflect.DeepEqual(prev, g):
			ac.Changed = append(ac.Changed, GrantChange{
				From: newGrant(prev, teamNames),
				To:   newGrant(g, teamNames),
			})
		}
	}

	for _, g := range before.Grants {
		if _, ok := old[g.Subject]; ok {
			ac.Removed = append(ac.Removed, newGrant(g, teamNames))
		}
	}

	return ac
}

// newGrant returns the access grant with the name of its team.
func newGrant(g access.Grant, teamNames map[string]string) Grant {
	ng := Grant{
		Subject: SubjectRef{
			Type: g.Subject.Type,
			ID:   g.Subject.ID,
		},
		Role:          g.Role,
		Maintainer:    g.Maintainer,
		MaintainerIDs: []string{},
	}

	if g.Subject.Type == access.SubjectGroup {
		ng.Subject.Name = null.StringFrom(teamNames[g.Subject.ID])
	}

	if o, ok := g.Options.(access.GroupOptions); ok {
		ng.MaintainerIDs = append(ng.MaintainerIDs, o.MaintainerIDs...)
	}

	return ng
}

// newBranchEntry creates an entry on the document's branch, made now.
func newBranchEntry(actor document.Actor, doc document.Document, tp Type, data any) Entry {
	return newEntry(actor, doc.OrganizationID, doc.ID, null.ValueFrom(doc.BranchID), tp, data, timeutil.Now())
}

// newDocumentEntry creates an entry about the whole document, made now.
func newDocumentEntry(actor document.Actor, organizationID string, documentID xid.ID, tp Type, data any) Entry {
	return newEntry(actor, organizationID, documentID, null.Value[xid.ID]{}, tp, data, timeutil.Now())
}
