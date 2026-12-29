package activity

import (
	"reflect"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/comment"
	"github.com/oxynote/oxynote/server/core/internal/document/history"
	"github.com/oxynote/oxynote/server/core/internal/document/hook"
	"github.com/oxynote/oxynote/server/core/internal/document/hook/processor"
	"github.com/rs/xid"
)

// NoData is the data of a change its type says everything about.
type NoData struct{}

// ValueChange is the data of a new name or icon.
type ValueChange struct {
	// From specifies the value before the change.
	From string `json:"from"`

	// To specifies the value after the change.
	To string `json:"to"`
}

// DocumentDuplicated is the data of a document made from another.
type DocumentDuplicated struct {
	// Source specifies the document that was copied.
	Source null.Value[DocumentRef] `json:"source"`
}

// DocumentMoved is the data of a document's new place in the tree.
type DocumentMoved struct {
	// TopLevel indicates whether the document has no parent now.
	TopLevel bool `json:"topLevel"`

	// Parent specifies the new parent.
	Parent null.Value[DocumentRef] `json:"parent"`
}

// ContentEdited is the saved data of an editor's edits. It is read as
// ContentDiff.
type ContentEdited struct {
	// FirstVersionID specifies the history entry that holds the first edit.
	FirstVersionID xid.ID `json:"firstVersionId"`

	// LastVersionID specifies the history entry that holds the last edit.
	LastVersionID xid.ID `json:"lastVersionId"`
}

// ContentDiff is what ContentEdited is read as.
type ContentDiff struct {
	// Changes specifies how many blocks were removed and added.
	//
	// TODO: count them in a background job that compares the two snapshots,
	// once the diff code is in the shared packages. It is null until then.
	Changes null.Value[ChangeCount] `json:"changes"`

	// Snapshots specifies the versions around the edits. It is null when one
	// of them is no longer kept.
	Snapshots null.Value[history.Range] `json:"snapshots"`
}

// ChangeCount is the size of a content change, in blocks.
type ChangeCount struct {
	// Removed specifies how many blocks were removed.
	Removed int `json:"removed"`

	// Added specifies how many blocks were added.
	Added int `json:"added"`
}

// BranchForked is the data of a new branch.
type BranchForked struct {
	// Source specifies the branch it was made from.
	Source BranchRef `json:"source"`
}

// BranchMerged is the data of a merge, on the branch that received it.
type BranchMerged struct {
	// Source specifies the branch that was merged.
	Source BranchRef `json:"source"`

	// ApprovedBy specifies the users who had approved the source.
	ApprovedBy []string `json:"approvedBy"`

	// CommentsCleared specifies how many threads the merge deleted.
	CommentsCleared int `json:"commentsCleared"`

	// Hooks specifies what the merge did to the hooks.
	Hooks HookCount `json:"hooks"`
}

// HookCount is how many hooks a merge changed.
type HookCount struct {
	// Added specifies how many hooks are new.
	Added int `json:"added"`

	// Updated specifies how many hooks have other settings.
	Updated int `json:"updated"`

	// Removed specifies how many hooks are gone.
	Removed int `json:"removed"`
}

// newHookCount compares the hooks of a branch before and after a merge.
func newHookCount(before, after []hook.Hook) HookCount {
	old := make(map[xid.ID]hook.Hook, len(before))
	for _, h := range before {
		old[h.CrossBranchID] = h
	}

	var hc HookCount

	for _, h := range after {
		prev, ok := old[h.CrossBranchID]
		delete(old, h.CrossBranchID)

		switch {
		case !ok:
			hc.Added++
		case !h.Settings.Equal(prev.Settings):
			hc.Updated++
		}
	}

	hc.Removed = len(old)

	return hc
}

// BranchDeleted is the data of a deleted branch.
type BranchDeleted struct {
	// Name specifies the name it had. Every entry of the branch shows it.
	Name string `json:"name"`
}

// ReviewerChange is the data of a review requested or withdrawn.
type ReviewerChange struct {
	// ReviewerID specifies the reviewer.
	ReviewerID string `json:"reviewerId"`

	// ApprovalReset indicates whether the reviewer had approved.
	ApprovalReset bool `json:"approvalReset"`
}

// CommentCreated is the data of a new comment.
type CommentCreated struct {
	// Comment specifies the comment the thread starts with.
	Comment CommentRef `json:"comment"`

	// Thread specifies the live comment and all its replies. It is only set
	// on a read.
	Thread *comment.Comment `json:"thread"`
}

// CommentChange is the data of a comment resolved or reopened.
type CommentChange struct {
	// Comment specifies the comment the thread starts with.
	Comment CommentRef `json:"comment"`
}

// CommentReplied is the data of a new reply.
type CommentReplied struct {
	// Comment specifies the comment the thread starts with.
	Comment CommentRef `json:"comment"`

	// ReplyID specifies the reply.
	ReplyID xid.ID `json:"replyId"`
}

// CommentDetached is the data of a thread whose text or block was deleted.
type CommentDetached struct {
	// Comment specifies the comment the thread starts with.
	Comment CommentRef `json:"comment"`

	// EditID specifies the content edit entry that deleted it.
	EditID null.Value[xid.ID] `json:"editId"`

	// Editors specifies everyone whose edits were saved with it.
	Editors []document.Actor `json:"editors"`
}

// HookRef is a hook as it was when the change was made.
type HookRef struct {
	// ID specifies the hook.
	ID xid.ID `json:"id"`

	// Type specifies the type of the hook.
	Type hook.Type `json:"type"`

	// Settings specifies the settings the hook had.
	Settings processor.Settings `json:"settings"`
}

// newHookRef returns the hook as it is now.
func newHookRef(h hook.Hook) HookRef {
	return HookRef{
		ID:       h.ID,
		Type:     h.Type,
		Settings: h.Settings,
	}
}

// HookChange is the data of a hook created, deleted or reset.
type HookChange struct {
	// Hook specifies the hook.
	Hook HookRef `json:"hook"`
}

// HookUpdated is the data of a hook's new settings.
type HookUpdated struct {
	// Hook specifies the hook with its new settings.
	Hook HookRef `json:"hook"`

	// PreviousSettings specifies the settings before the change.
	PreviousSettings processor.Settings `json:"previousSettings"`
}

// HookTriggered is the data of a hook that found a change.
type HookTriggered struct {
	// Hook specifies the hook.
	Hook HookRef `json:"hook"`

	// Summary specifies what the hook found, in a shape its type defines. It
	// is nil for a type that records nothing.
	Summary any `json:"summary"`
}

// HookNeedsAttention is the data of a hook that cannot check its target.
type HookNeedsAttention struct {
	// Hook specifies the hook.
	Hook HookRef `json:"hook"`

	// Status specifies why it cannot.
	Status processor.Status `json:"status"`
}

// TagChange is the data of a tag assigned or unassigned.
type TagChange struct {
	// Tag specifies the tag.
	Tag TagRef `json:"tag"`
}

// AccessChange is the data of a change to a document's own access rules.
type AccessChange struct {
	// Everyone specifies the change of the everyone role. It is null when
	// the role is the same.
	Everyone null.Value[EveryoneChange] `json:"everyone"`

	// Added specifies the new grants.
	Added []Grant `json:"added"`

	// Removed specifies the grants that are gone.
	Removed []Grant `json:"removed"`

	// Changed specifies the grants that give something else now.
	Changed []GrantChange `json:"changed"`
}

// EveryoneChange is a change of the everyone role. A null side is a
// document without rules of its own.
type EveryoneChange struct {
	// From specifies the role before the change.
	From null.Value[access.Role] `json:"from"`

	// To specifies the role after the change.
	To null.Value[access.Role] `json:"to"`
}

// GrantChange is a grant before and after a change.
type GrantChange struct {
	// From specifies the grant before the change.
	From Grant `json:"from"`

	// To specifies the grant after the change.
	To Grant `json:"to"`
}

// Grant is an access grant with the name of its team.
type Grant struct {
	// Subject specifies who the grant is for.
	Subject SubjectRef `json:"subject"`

	// Role specifies the role the grant gives.
	Role access.Role `json:"role"`

	// Maintainer indicates whether the subject maintains the document.
	Maintainer bool `json:"maintainer"`

	// MaintainerIDs specifies the users of a team who maintain the document
	// when the whole team does not.
	MaintainerIDs []string `json:"maintainerIds"`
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

// newData returns a pointer to an empty struct of the type's data.
func newData(tp Type) any {
	switch tp {
	case TypeDocumentCreated,
		TypeBranchProtected,
		TypeBranchUnprotected,
		TypeReviewApproved,
		TypeReviewUnapproved:
		return &NoData{}
	case TypeDocumentRenamed,
		TypeDocumentIconChanged,
		TypeBranchRenamed:
		return &ValueChange{}
	case TypeDocumentDuplicated:
		return &DocumentDuplicated{}
	case TypeDocumentMoved:
		return &DocumentMoved{}
	case TypeContentEdited:
		return &ContentEdited{}
	case TypeBranchForked:
		return &BranchForked{}
	case TypeBranchMerged:
		return &BranchMerged{}
	case TypeBranchDeleted:
		return &BranchDeleted{}
	case TypeReviewRequested, TypeReviewWithdrawn:
		return &ReviewerChange{}
	case TypeCommentCreated:
		return &CommentCreated{}
	case TypeCommentReplied:
		return &CommentReplied{}
	case TypeCommentResolved, TypeCommentReopened:
		return &CommentChange{}
	case TypeCommentDetached:
		return &CommentDetached{}
	case TypeHookCreated, TypeHookDeleted, TypeHookReset:
		return &HookChange{}
	case TypeHookUpdated:
		return &HookUpdated{}
	case TypeHookTriggered:
		return &HookTriggered{}
	case TypeHookNeedsAttention:
		return &HookNeedsAttention{}
	case TypeTagAssigned, TypeTagUnassigned:
		return &TagChange{}
	case TypeAccessRulesChanged, TypeAccessRulesInherited:
		return &AccessChange{}
	}

	return &NoData{}
}
