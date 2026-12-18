package activity

import (
	"net/http"
	"reflect"
	"slices"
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

	TypeReviewRequested  Type = "review.requested"
	TypeReviewWithdrawn  Type = "review.withdrawn"
	TypeReviewApproved   Type = "review.approved"
	TypeReviewUnapproved Type = "review.unapproved"

	TypeCommentCreated      Type = "comment.created"
	TypeCommentEdited       Type = "comment.edited"
	TypeCommentResolved     Type = "comment.resolved"
	TypeCommentReopened     Type = "comment.reopened"
	TypeCommentDeleted      Type = "comment.deleted"
	TypeCommentReplied      Type = "comment.replied"
	TypeCommentReplyEdited  Type = "comment.reply-edited"
	TypeCommentReplyDeleted Type = "comment.reply-deleted"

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
		TypeBranchMerged:
		return CategoryBranch
	case TypeReviewRequested,
		TypeReviewWithdrawn,
		TypeReviewApproved,
		TypeReviewUnapproved:
		return CategoryReview
	case TypeCommentCreated,
		TypeCommentEdited,
		TypeCommentResolved,
		TypeCommentReopened,
		TypeCommentDeleted,
		TypeCommentReplied,
		TypeCommentReplyEdited,
		TypeCommentReplyDeleted:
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
func NewContentEdited(actor Actor, doc document.Document, historyEntryID xid.ID, at time.Time) Entry {
	return newEntry(
		actor,
		doc.OrganizationID,
		doc.ID,
		null.ValueFrom(doc.BranchID),
		TypeContentEdited,
		NewTarget(TargetKindHistoryEntry, historyEntryID.String()),
		Metadata{MetaKeyFromHistoryEntryID: historyEntryID.String()},
		at,
	)
}

// NewDocumentCreated creates the entry of a new document, on its default
// branch.
func NewDocumentCreated(actor Actor, doc document.Document) Entry {
	return newBranchEntry(actor, doc, TypeDocumentCreated, Target{}, Metadata{})
}

// NewDocumentDuplicated creates the entry of a document duplicated from
// another, on the new document's default branch.
func NewDocumentDuplicated(actor Actor, doc document.Document, sourceID xid.ID) Entry {
	return newBranchEntry(
		actor,
		doc,
		TypeDocumentDuplicated,
		NewTarget(TargetKindDocument, sourceID.String()),
		Metadata{},
	)
}

// newDocumentRenamed creates the entry of a document renamed on the
// branch.
func newDocumentRenamed(actor Actor, before, after document.Document) Entry {
	return newBranchEntry(actor, after, TypeDocumentRenamed, Target{}, Metadata{
		MetaKeyFrom: before.DocumentName,
		MetaKeyTo:   after.DocumentName,
	})
}

// newDocumentIconChanged creates the entry of a document's icon changed
// on the branch.
func newDocumentIconChanged(actor Actor, before, after document.Document) Entry {
	return newBranchEntry(actor, after, TypeDocumentIconChanged, Target{}, Metadata{
		MetaKeyFrom: before.Icon,
		MetaKeyTo:   after.Icon,
	})
}

// NewDocumentMoved creates the entry of a document moved from one parent
// to another. A null parent is the top level.
func NewDocumentMoved(actor Actor, organizationID string, documentID xid.ID, from, to null.Value[xid.ID]) Entry {
	return newDocumentEntry(actor, organizationID, documentID, TypeDocumentMoved, Metadata{
		MetaKeyFrom: from,
		MetaKeyTo:   to,
	})
}

// NewPersistActivity returns what a persist of the branch adds to its
// log: the editors its content edit is credited to, and its other
// entries. A system write adds nothing.
func NewPersistActivity(before, after document.Document, ui document.UpdateInput) ([]Actor, []Entry) {
	if ui.System {
		return nil, nil
	}

	var editors []Actor

	if after.ContentEdited(before) {
		for _, ed := range ui.Editors {
			editors = append(editors, newEditorActor(ed))
		}
	}

	var entries []Entry

	// a persist after a failed one can carry a rename or an icon change
	// with no one who made it, and that change is not recorded.
	if after.DocumentName != before.DocumentName && ui.Renamer.Valid {
		entries = append(entries, newDocumentRenamed(newEditorActor(ui.Renamer.V), before, after))
	}

	if after.Icon != before.Icon && ui.IconChanger.Valid {
		entries = append(entries, newDocumentIconChanged(newEditorActor(ui.IconChanger.V), before, after))
	}

	return editors, entries
}

// newEditorActor returns the actor of a persist's editor. A kind this
// package does not know reads as the user's own edit, so a persist is
// never refused over it.
func newEditorActor(ed document.Editor) Actor {
	switch ActorKind(ed.Kind) {
	case ActorKindAssistant:
		return AssistantActor(ed.UserID)
	case ActorKindMCP:
		return MCPActor(ed.UserID, ed.ClientID.String)
	default:
		return UserActor(ed.UserID)
	}
}

// NewBranchForked creates the entries of a fork, one on each branch, each
// pointing at the other.
func NewBranchForked(actor Actor, source, fork document.Document) []Entry {
	return newBranchPair(actor, TypeBranchForked, source, fork)
}

// NewBranchMerged creates the entries of a merge, one on each branch. The
// source's entry points at the target branch. The target's entry points
// at the history entry the merge wrote, and its metadata names both
// branches.
func NewBranchMerged(actor Actor, source, target document.Document, historyEntryID xid.ID) []Entry {
	return []Entry{
		newBranchEntry(actor, source, TypeBranchMerged, NewTarget(TargetKindBranch, target.BranchID.String()), Metadata{
			MetaKeyFromBranchID: source.BranchID.String(),
			MetaKeyToBranchID:   target.BranchID.String(),
		}),
		newBranchEntry(actor, target, TypeBranchMerged, NewTarget(TargetKindHistoryEntry, historyEntryID.String()), Metadata{
			MetaKeyFromBranchID:       source.BranchID.String(),
			MetaKeyToBranchID:         target.BranchID.String(),
			MetaKeyFromHistoryEntryID: historyEntryID.String(),
		}),
	}
}

// NewBranchUpdated creates an entry for each branch setting the update
// changed: its name and its protection.
func NewBranchUpdated(actor Actor, before, after document.Document) []Entry {
	var entries []Entry

	if before.BranchName != after.BranchName {
		entries = append(entries, newBranchEntry(actor, after, TypeBranchRenamed, Target{}, Metadata{
			MetaKeyFrom: before.BranchName,
			MetaKeyTo:   after.BranchName,
		}))
	}

	if before.Protected != after.Protected {
		tp := TypeBranchUnprotected
		if after.Protected {
			tp = TypeBranchProtected
		}

		entries = append(entries, newBranchEntry(actor, after, tp, Target{}, Metadata{}))
	}

	return entries
}

// NewReviewRequested creates the entry of a reviewer requested on the
// branch. A request clears the reviewer's approval, and the entry says so
// when there was one.
func NewReviewRequested(actor Actor, doc document.Document, reviewerID string, approvalReset bool) Entry {
	md := Metadata{}
	if approvalReset {
		md[MetaKeyApprovalReset] = true
	}

	return newBranchEntry(actor, doc, TypeReviewRequested, NewTarget(TargetKindUser, reviewerID), md)
}

// NewReviewWithdrawn creates the entry of a reviewer removed from the
// branch.
func NewReviewWithdrawn(actor Actor, doc document.Document, reviewerID string) Entry {
	return newBranchEntry(actor, doc, TypeReviewWithdrawn, NewTarget(TargetKindUser, reviewerID), Metadata{})
}

// NewReviewEntry creates the entry of a review given or taken back on the
// branch.
func NewReviewEntry(actor Actor, tp Type, doc document.Document) Entry {
	return newBranchEntry(actor, doc, tp, Target{}, Metadata{})
}

// NewCommentEntry creates the entry of a change to a comment, pointing at
// the revision of its text the change left.
func NewCommentEntry(actor Actor, tp Type, c comment.Comment, rev comment.Revision) Entry {
	return newEntry(
		actor,
		c.OrganizationID,
		c.DocumentID,
		null.ValueFrom(c.BranchID),
		tp,
		NewTarget(TargetKindCommentRevision, rev.ID.String()),
		Metadata{MetaKeyCommentID: c.ID.String()},
		timeutil.Now(),
	)
}

// NewReplyEntry creates the entry of a change to a reply, pointing at the
// revision of its text the change left.
func NewReplyEntry(actor Actor, tp Type, c comment.Comment, rev comment.ReplyRevision) Entry {
	return newEntry(
		actor,
		c.OrganizationID,
		c.DocumentID,
		null.ValueFrom(c.BranchID),
		tp,
		NewTarget(TargetKindReplyRevision, rev.ID.String()),
		Metadata{
			MetaKeyCommentID: c.ID.String(),
			MetaKeyReplyID:   rev.ReplyID.String(),
		},
		timeutil.Now(),
	)
}

// NewTagEntry creates the entry of a tag assigned to or unassigned from
// the branch. The tag's name is kept, so the entry reads after the tag is
// deleted.
func NewTagEntry(actor Actor, tp Type, doc document.Document, t tag.Tag) Entry {
	return newBranchEntry(
		actor,
		doc,
		tp,
		NewTarget(TargetKindTag, t.ID.String()),
		Metadata{MetaKeyTagName: t.TagName},
	)
}

// NewHookEntry creates the entry of a change to a hook on its branch. The
// hook's type is kept, so the entry reads after the hook is deleted.
func NewHookEntry(actor Actor, tp Type, h hook.Hook) Entry {
	return newEntry(
		actor,
		h.OrganizationID.String,
		h.DocumentID.V,
		h.BranchID,
		tp,
		NewTarget(TargetKindHook, h.ID.String()),
		Metadata{MetaKeyHookType: h.Type},
		timeutil.Now(),
	)
}

// newBranchEntry creates an entry on the document's branch, made now.
func newBranchEntry(actor Actor, doc document.Document, tp Type, target Target, md Metadata) Entry {
	return newEntry(actor, doc.OrganizationID, doc.ID, null.ValueFrom(doc.BranchID), tp, target, md, timeutil.Now())
}

// newBranchPair creates the two entries of a change between two branches
// of a document, one on each branch, each pointing at the other.
func newBranchPair(actor Actor, tp Type, from, to document.Document) []Entry {
	md := Metadata{
		MetaKeyFromBranchID: from.BranchID.String(),
		MetaKeyToBranchID:   to.BranchID.String(),
	}

	return []Entry{
		newBranchEntry(actor, from, tp, NewTarget(TargetKindBranch, to.BranchID.String()), md),
		newBranchEntry(actor, to, tp, NewTarget(TargetKindBranch, from.BranchID.String()), md),
	}
}

// NewRulesChanged creates the entry of a document's own access rules
// changing from before to after. A zero Rules is a document that owns
// none, so after being zero means the document inherits its rules again.
// groupNames names the groups either side grants, so the entry still reads
// after a group is gone. It returns false when nothing changed.
func NewRulesChanged(actor Actor, organizationID string, documentID xid.ID, before, after access.Rules, groupNames map[string]string) (Entry, bool) {
	md := rulesDiff(before, after)
	if len(md) == 0 {
		return Entry{}, false
	}

	names := map[string]string{}

	for _, g := range slices.Concat(before.Grants, after.Grants) {
		if g.Subject.Type == access.SubjectGroup {
			names[g.Subject.ID] = groupNames[g.Subject.ID]
		}
	}

	if len(names) > 0 {
		md[MetaKeyGroupNames] = names
	}

	tp := TypeAccessRulesChanged
	if after.Everyone == "" {
		tp = TypeAccessRulesInherited
	}

	return newDocumentEntry(actor, organizationID, documentID, tp, md), true
}

// newDocumentEntry creates an entry about the whole document, which every
// branch's log holds.
func newDocumentEntry(actor Actor, organizationID string, documentID xid.ID, tp Type, md Metadata) Entry {
	return newEntry(actor, organizationID, documentID, null.Value[xid.ID]{}, tp, Target{}, md, timeutil.Now())
}

// rulesDiff describes what changed between two sets of rules: the everyone
// role, and the grants added, removed and changed.
func rulesDiff(before, after access.Rules) Metadata {
	md := Metadata{}

	if before.Everyone != after.Everyone {
		md[MetaKeyEveryone] = Metadata{
			MetaKeyFrom: before.Everyone,
			MetaKeyTo:   after.Everyone,
		}
	}

	old := make(map[access.Subject]access.Grant, len(before.Grants))
	for _, g := range before.Grants {
		old[g.Subject] = g
	}

	var (
		added   []access.Grant
		removed []access.Grant
		changed []Metadata
	)

	for _, g := range after.Grants {
		o, ok := old[g.Subject]
		delete(old, g.Subject)

		switch {
		case !ok:
			added = append(added, g)
		case !reflect.DeepEqual(o, g):
			changed = append(changed, Metadata{
				MetaKeyFrom: o,
				MetaKeyTo:   g,
			})
		}
	}

	for _, g := range before.Grants {
		if _, ok := old[g.Subject]; ok {
			removed = append(removed, g)
		}
	}

	if len(added) > 0 {
		md[MetaKeyAdded] = added
	}

	if len(removed) > 0 {
		md[MetaKeyRemoved] = removed
	}

	if len(changed) > 0 {
		md[MetaKeyChanged] = changed
	}

	return md
}
