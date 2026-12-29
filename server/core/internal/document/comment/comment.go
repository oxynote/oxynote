// Package comment provides structures and methods for handling document comments and replies.
package comment

import (
	"database/sql/driver"
	"encoding/json"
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

var (
	// ErrMissingContent is returned when a comment or reply carries no content.
	ErrMissingContent = errutil.New(http.StatusBadRequest, "comment.missing_content", "comment content is required")

	// ErrMissingStatus is returned when a status update carries no resolved flag.
	ErrMissingStatus = errutil.New(http.StatusBadRequest, "comment.missing_status", "comment resolved status is required")

	// ErrDeleted is returned when a deleted comment is edited or deleted
	// again.
	ErrDeleted = errutil.New(http.StatusNotFound, "comment.deleted", "comment is deleted")
)

// _excerptLength is the most runes an excerpt keeps of a comment's text.
const _excerptLength = 120

// Comment represents a comment on a document.
type Comment struct {
	// ID is the unique identifier for the comment.
	ID xid.ID `json:"id" db:"id"`

	// DocumentID is the identifier for the document this comment belongs to.
	DocumentID xid.ID `json:"documentId" db:"fk_document_id"`

	// OrganizationID is the identifier for the organization this comment belongs to.
	OrganizationID string `json:"organizationId" db:"fk_organization_id"`

	// BranchID is the ID of the document branch on which this comment was created.
	BranchID xid.ID `json:"branchId" db:"fk_branch_id"`

	// AnchorBlockID is the optional block ID.
	AnchorBlockID null.String `json:"anchorBlockId" db:"anchor_block_id"`

	// UserID is the identifier for the user who created this comment.
	UserID null.String `json:"userId" db:"fk_user_id"`

	// Resolved indicates whether this comment has been resolved.
	Resolved bool `json:"resolved" db:"resolved"`

	// ResolvedBy is the identifier for the user who resolved this comment.
	ResolvedBy null.String `json:"resolvedBy" db:"fk_resolved_by"`

	// ResolvedAt is the timestamp when the comment was resolved.
	ResolvedAt null.Time `json:"resolvedAt" db:"resolved_at"`

	// Content is the content of the comment. It is nil once the comment is
	// deleted, and the text lives on in its revisions.
	Content Content `json:"content" db:"content"`

	// DiffDeletionContext stores contextual information when comment is in deleted content diff.
	DiffDeletionContext null.Value[json.RawMessage] `json:"diffDeletionContext" db:"diff_deletion_context"`

	// DetachedAt is the timestamp when the comment was found to have no
	// place left in the document. It is null while the comment has one.
	DetachedAt null.Time `json:"detachedAt" db:"detached_at"`

	// Anchor is what the comment is on, as it last was in the document.
	Anchor null.Value[Anchor] `json:"anchor" db:"anchor"`

	// LostEdit is the edit that took the comment's place out of the
	// document. It is null until the comment is found detached.
	LostEdit null.Value[LostEdit] `json:"lostEdit" db:"lost_edit"`

	// CreatedAt is the timestamp when the comment was created.
	CreatedAt time.Time `json:"createdAt" db:"created_at"`

	// UpdatedAt is the timestamp when the comment was last updated.
	UpdatedAt null.Time `json:"updatedAt" db:"updated_at"`

	// DeletedAt is the timestamp when the comment was deleted. A deleted
	// comment is still listed while its thread has replies.
	DeletedAt null.Time `json:"deletedAt" db:"deleted_at"`

	// Replies contains all replies to this comment (not included in database queries by default).
	Replies []Reply `json:"replies" db:"-"`
}

// Reply represents a reply to a comment.
type Reply struct {
	// ID is the unique identifier for the reply.
	ID xid.ID `json:"id" db:"id"`

	// CommentID is the identifier for the comment this reply belongs to.
	CommentID xid.ID `json:"commentId" db:"fk_document_comment_id"`

	// OrganizationID is the identifier for the organization this comment belongs to.
	OrganizationID string `json:"organizationId" db:"fk_organization_id"`

	// UserID is the identifier for the user who created this reply.
	UserID null.String `json:"userId" db:"fk_user_id"`

	// Content is the content of the reply. It is nil once the reply is
	// deleted, and the text lives on in its revisions.
	Content Content `json:"content" db:"content"`

	// CreatedAt is the timestamp when the reply was created.
	CreatedAt time.Time `json:"createdAt" db:"created_at"`

	// UpdatedAt is the timestamp when the reply was last updated.
	UpdatedAt null.Time `json:"updatedAt" db:"updated_at"`

	// DeletedAt is the timestamp when the reply was deleted.
	DeletedAt null.Time `json:"deletedAt" db:"deleted_at"`
}

// Content represents the structured content of a comment or reply.
type Content map[string]any

// Value implements the driver.Valuer interface for database storage.
// It converts the Content to JSON for storage in the database.
func (c Content) Value() (driver.Value, error) {
	if c == nil {
		return nil, nil //nolint:nilnil // a nil driver.Value stores SQL NULL
	}

	return json.Marshal(c)
}

// Scan implements the sql.Scanner interface for database retrieval.
// It converts JSON data from the database back to Content.
func (c *Content) Scan(value any) error {
	if value == nil {
		*c = nil
		return nil
	}

	var data []byte

	switch v := value.(type) {
	case []byte:
		data = v
	case string:
		data = []byte(v)
	default:
		return fmt.Errorf("cannot scan %T into Content", value)
	}

	// unmarshal into a fresh map: json.Unmarshal merges into an existing
	// one, which would keep stale keys when scanning into a reused value.
	var nc Content

	if err := json.Unmarshal(data, &nc); err != nil {
		return err
	}

	*c = nc

	return nil
}

// Excerpt returns the start of the content's text on a single line.
func (c Content) Excerpt() string {
	var sb strings.Builder

	writeText(&sb, c)

	return strutil.Preview(strings.Join(strings.Fields(sb.String()), " "), _excerptLength)
}

// writeText appends the text of a node of the content and of its children.
// Text runs within a node join as written, and a space follows every other
// node.
func writeText(sb *strings.Builder, node map[string]any) {
	if text, ok := node["text"].(string); ok {
		sb.WriteString(text)

		return
	}

	children, ok := node["content"].([]any)
	if ok {
		for _, child := range children {
			if n, ok := child.(map[string]any); ok {
				writeText(sb, n)
			}
		}
	}

	sb.WriteByte(' ')
}

// NewComment creates a new comment instance with the provided input. It
// fails on an input Validate refuses.
func NewComment(inp Input, documentID, branchID xid.ID, userID, organizationID string) (Comment, error) {
	if err := inp.Validate(); err != nil {
		return Comment{}, err
	}

	return Comment{
		ID:                  xid.New(),
		DocumentID:          documentID,
		OrganizationID:      organizationID,
		BranchID:            branchID,
		AnchorBlockID:       inp.AnchorBlockID,
		UserID:              null.StringFrom(userID),
		Resolved:            false,
		Content:             inp.Content,
		DiffDeletionContext: inp.DiffDeletionContext,
		Anchor:              null.NewValue(inp.Anchor.V.shorten(), inp.Anchor.Valid),
		CreatedAt:           timeutil.Now(),
	}, nil
}

// ApplyUpdate returns the comment with the input's anchor block and
// content. It fails on a deleted comment and on an input Validate refuses.
func (c Comment) ApplyUpdate(inp Input) (Comment, error) {
	if c.DeletedAt.Valid {
		return Comment{}, ErrDeleted
	}

	if err := inp.Validate(); err != nil {
		return Comment{}, err
	}

	nc := c
	nc.AnchorBlockID = inp.AnchorBlockID
	nc.Content = inp.Content
	nc.UpdatedAt = null.TimeFrom(timeutil.Now())

	return nc, nil
}

// Resolve marks the comment as resolved.
func (c Comment) Resolve(resolvedBy string) Comment {
	nc := c
	nc.Resolved = true
	nc.ResolvedBy = null.StringFrom(resolvedBy)
	nc.ResolvedAt = null.TimeFrom(timeutil.Now())

	return nc
}

// Unresolve marks the comment as unresolved.
func (c Comment) Unresolve() Comment {
	nc := c
	nc.Resolved = false
	nc.ResolvedBy = null.String{}
	nc.ResolvedAt = null.Time{}

	return nc
}

// Excerpt returns the start of the thread's text. Once the comment is
// deleted, the text comes from its first reply.
func (c Comment) Excerpt() string {
	if c.DeletedAt.Valid && len(c.Replies) > 0 {
		return c.Replies[0].Content.Excerpt()
	}

	return c.Content.Excerpt()
}

// Participants returns the users who wrote the comment or a reply to it,
// in that order, each once. The author of a deleted comment is left out.
func (c Comment) Participants() []string {
	var ids []string

	if c.UserID.Valid && !c.DeletedAt.Valid {
		ids = append(ids, c.UserID.String)
	}

	for _, r := range c.Replies {
		if r.UserID.Valid && !slices.Contains(ids, r.UserID.String) {
			ids = append(ids, r.UserID.String)
		}
	}

	return ids
}

// Recipients reduces the candidate user ids to the ones a notification
// about the actor's change goes to: the actor is dropped, and so is
// every repeat.
func Recipients(userIDs []string, actor string) []string {
	var out []string

	for _, id := range userIDs {
		if id == actor || slices.Contains(out, id) {
			continue
		}

		out = append(out, id)
	}

	return out
}

// NewReply creates a new reply instance with the provided input. It fails
// on an input Validate refuses.
func NewReply(inp ReplyInput, commentID xid.ID, userID, organizationID string) (Reply, error) {
	if err := inp.Validate(); err != nil {
		return Reply{}, err
	}

	return Reply{
		ID:             xid.New(),
		CommentID:      commentID,
		OrganizationID: organizationID,
		UserID:         null.StringFrom(userID),
		Content:        inp.Content,
		CreatedAt:      timeutil.Now(),
	}, nil
}

// ApplyUpdate returns the reply with the input's content. It fails on an
// input Validate refuses.
func (r Reply) ApplyUpdate(inp ReplyInput) (Reply, error) {
	if err := inp.Validate(); err != nil {
		return Reply{}, err
	}

	nr := r
	nr.Content = inp.Content
	nr.UpdatedAt = null.TimeFrom(timeutil.Now())

	return nr, nil
}

// Input is the input structure for a comment.
type Input struct {
	// Content is the content of the comment.
	Content Content `json:"content"`

	// AnchorBlockID is the optional block ID to anchor the comment to
	// a specific part of the document. Used for scroll
	// positioning in the UI.
	AnchorBlockID null.String `json:"anchorBlockId"`

	// DiffDeletionContext stores contextual information when comment is in deleted content diff.
	DiffDeletionContext null.Value[json.RawMessage] `json:"diffDeletionContext"`

	// Anchor is what a new comment is put on.
	Anchor null.Value[Anchor] `json:"anchor"`

	// BranchID is the ID of the document branch on which the comment is to be created.
	BranchID xid.ID `json:"branchId"`
}

// Validate checks whether the input carries the content a comment cannot
// exist without. A comment without content reads as deleted, and no
// revision records it.
func (inp Input) Validate() error {
	if len(inp.Content) == 0 {
		return ErrMissingContent
	}

	return nil
}

// StatusInput is the input structure for a comment status change.
type StatusInput struct {
	// Resolved is the resolved state to store.
	Resolved null.Bool `json:"resolved"`
}

// Validate checks whether the input carries the resolved flag.
func (inp StatusInput) Validate() error {
	if !inp.Resolved.Valid {
		return ErrMissingStatus
	}

	return nil
}

// ReplyInput is the input structure for a reply.
type ReplyInput struct {
	// Content is the content of the reply.
	Content Content `json:"content"`
}

// Validate checks whether the input carries the content a reply cannot exist
// without.
func (inp ReplyInput) Validate() error {
	if len(inp.Content) == 0 {
		return ErrMissingContent
	}

	return nil
}
