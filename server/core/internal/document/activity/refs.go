package activity

import (
	"slices"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/internal/document/comment"
	"github.com/oxynote/oxynote/server/core/internal/tag"
	"github.com/rs/xid"
)

// DocumentRef points at a document. Its name is never saved, because the
// reader may not be allowed to see the document.
type DocumentRef struct {
	// ID specifies the document.
	ID xid.ID `json:"id"`

	// Name specifies the current name.
	Name string `json:"name"`
}

// BranchRef points at a branch.
type BranchRef struct {
	// ID specifies the branch.
	ID xid.ID `json:"id"`

	// Name specifies the current name, or the last one of a deleted branch.
	Name string `json:"name"`
}

// CommentRef points at a comment. Only the id is saved, because the comment
// stays stored after it is resolved or deleted.
type CommentRef struct {
	// ID specifies the comment.
	ID xid.ID `json:"id"`

	// AuthorID specifies the user who wrote it.
	AuthorID null.String `json:"authorId"`

	// Anchor specifies what the comment is on, as it last was on the page.
	Anchor null.Value[comment.Anchor] `json:"anchor"`
}

// TagRef points at a tag. The saved name and color are shown once the tag
// is deleted.
type TagRef struct {
	// ID specifies the tag.
	ID xid.ID `json:"id"`

	// Name specifies the name of the tag.
	Name string `json:"name"`

	// Color specifies the color of the tag.
	Color string `json:"color"`
}

// newTagRef returns the tag as it is now.
func newTagRef(t tag.Tag) TagRef {
	return TagRef{
		ID:    t.ID,
		Name:  t.TagName,
		Color: t.Color,
	}
}

// SubjectRef points at the user or the team a grant is for.
type SubjectRef struct {
	// Type specifies whether the subject is a user or a team.
	Type access.SubjectType `json:"type"`

	// ID specifies the user or the team.
	ID string `json:"id"`

	// Name specifies the name of the team. The saved one is shown once the
	// team is deleted. It is null for a user.
	Name null.String `json:"name"`
}

// Refs lists what the entries of a page point at, so what they show is read
// once per kind and set in place.
type Refs struct {
	// Documents specifies the documents. One that is gone is set to null.
	Documents []*null.Value[DocumentRef]

	// Branches specifies the branches.
	Branches []*BranchRef

	// Tags specifies the tags.
	Tags []*TagRef

	// Teams specifies the teams.
	Teams []*SubjectRef

	// Comments specifies the comments.
	Comments []*CommentRef

	// Threads specifies the new comments, which show their whole thread.
	Threads []*CommentCreated
}

// addData adds what the data points at.
func (r *Refs) addData(data any) {
	switch d := data.(type) {
	case *DocumentDuplicated:
		r.addDocument(&d.Source)
	case *DocumentMoved:
		r.addDocument(&d.Parent)
	case *BranchForked:
		r.Branches = append(r.Branches, &d.Source)
	case *BranchMerged:
		r.Branches = append(r.Branches, &d.Source)
	case *CommentCreated:
		r.Comments = append(r.Comments, &d.Comment)
		r.Threads = append(r.Threads, d)
	case *CommentChange:
		r.Comments = append(r.Comments, &d.Comment)
	case *CommentReplied:
		r.Comments = append(r.Comments, &d.Comment)
	case *CommentDetached:
		r.Comments = append(r.Comments, &d.Comment)
	case *TagChange:
		r.Tags = append(r.Tags, &d.Tag)
	case *AccessChange:
		r.addGrants(d.Added)
		r.addGrants(d.Removed)

		for i := range d.Changed {
			r.addTeam(&d.Changed[i].From.Subject)
			r.addTeam(&d.Changed[i].To.Subject)
		}
	}
}

// addDocument adds the document unless it is null.
func (r *Refs) addDocument(ref *null.Value[DocumentRef]) {
	if ref.Valid {
		r.Documents = append(r.Documents, ref)
	}
}

// addGrants adds the teams of the grants.
func (r *Refs) addGrants(grants []Grant) {
	for i := range grants {
		r.addTeam(&grants[i].Subject)
	}
}

// addTeam adds the subject when it is a team.
func (r *Refs) addTeam(s *SubjectRef) {
	if s.Type == access.SubjectGroup {
		r.Teams = append(r.Teams, s)
	}
}

// HideDocuments sets every document that is not in visible to null.
func (r *Refs) HideDocuments(visible []xid.ID) {
	for _, ref := range r.Documents {
		if !slices.Contains(visible, ref.V.ID) {
			*ref = null.Value[DocumentRef]{}
		}
	}
}
