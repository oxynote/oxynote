package activity

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/comment"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/rs/xid"
)

const (
	// _defaultLimit is the number of entries a page holds when the query
	// sets no limit.
	_defaultLimit = 50

	// _maxLimit caps the number of entries one page holds.
	_maxLimit = 100
)

// All available Sort constants.
const (
	SortNewest Sort = "newest"
	SortOldest Sort = "oldest"
)

const (
	// CommentStatusOpen keeps the threads that are not resolved.
	CommentStatusOpen CommentStatus = "open"

	// CommentStatusResolved keeps the resolved threads.
	CommentStatusResolved CommentStatus = "resolved"

	// CommentStatusDetached keeps the threads whose text or block is gone,
	// open or resolved.
	CommentStatusDetached CommentStatus = "detached"
)

var (
	// ErrInvalidLimit is returned when a query asks for more entries than a
	// page holds.
	ErrInvalidLimit = errutil.New(http.StatusBadRequest, "activity.invalid_limit", "limit must be between 1 and 100")

	// ErrInvalidSort is returned when a query names an unknown order.
	ErrInvalidSort = errutil.New(http.StatusBadRequest, "activity.invalid_sort", "sort must be newest or oldest")

	// ErrInvalidCommentStatus is returned when a query names an unknown
	// comment status.
	ErrInvalidCommentStatus = errutil.New(http.StatusBadRequest, "activity.invalid_comment_status", "invalid comment status")

	// ErrInvalidCursor is returned when a cursor was not produced by a page.
	ErrInvalidCursor = errutil.New(http.StatusBadRequest, "activity.invalid_cursor", "cursor must come from a previous page")
)

// Sort specifies the order of a page's entries.
type Sort string

// Validate reports whether the order is a known one.
func (s Sort) Validate() error {
	switch s {
	case SortNewest, SortOldest:
		return nil
	default:
		return ErrInvalidSort
	}
}

// MarshalText returns the order as text.
func (s Sort) MarshalText() ([]byte, error) {
	return []byte(s), nil
}

// UnmarshalText parses an order.
func (s *Sort) UnmarshalText(text []byte) error {
	*s = Sort(strings.ToLower(strings.TrimSpace(string(text))))

	return nil
}

// CommentStatus specifies the state of a comment thread.
type CommentStatus string

// Validate reports whether the status is a known one.
func (cs CommentStatus) Validate() error {
	switch cs {
	case CommentStatusOpen, CommentStatusResolved, CommentStatusDetached:
		return nil
	default:
		return ErrInvalidCommentStatus
	}
}

// MarshalText returns the status as text.
func (cs CommentStatus) MarshalText() ([]byte, error) {
	return []byte(cs), nil
}

// UnmarshalText parses a comment status.
func (cs *CommentStatus) UnmarshalText(text []byte) error {
	*cs = CommentStatus(strings.ToLower(strings.TrimSpace(string(text))))

	return nil
}

// Cursor is the place of an entry in the log. It holds the entry's time, so
// it stays valid once the entry is deleted.
type Cursor struct {
	// CreatedAt specifies when the entry was made.
	CreatedAt time.Time

	// ID specifies the entry.
	ID xid.ID
}

// MarshalText returns the cursor as "<microseconds>:<id>", in the precision
// the database keeps.
func (c Cursor) MarshalText() ([]byte, error) {
	return []byte(strconv.FormatInt(c.CreatedAt.UnixMicro(), 10) + ":" + c.ID.String()), nil
}

// UnmarshalText parses a cursor.
func (c *Cursor) UnmarshalText(text []byte) error {
	rawAt, rawID, ok := strings.Cut(string(text), ":")
	if !ok {
		return ErrInvalidCursor
	}

	at, err := strconv.ParseInt(rawAt, 10, 64)
	if err != nil {
		return ErrInvalidCursor
	}

	id, err := xid.FromString(rawID)
	if err != nil {
		return ErrInvalidCursor
	}

	*c = Cursor{
		CreatedAt: time.UnixMicro(at).UTC(),
		ID:        id,
	}

	return nil
}

// Query selects a page of a document's log. An empty filter keeps every
// entry.
type Query struct {
	// Categories specifies the categories to keep.
	Categories []Category `schema:"category"`

	// BranchIDs specifies the branches whose entries to keep. A merge belongs
	// to both of its branches.
	BranchIDs []xid.ID `schema:"branchId"`

	// UserIDs specifies the users whose changes to keep, with the ones an
	// agent made for them and the threads they replied in.
	UserIDs []string `schema:"userId"`

	// ActorKinds specifies what the changes to keep were made through.
	ActorKinds []document.ActorKind `schema:"actorKind"`

	// From specifies the time of the oldest entry to keep.
	From time.Time `schema:"from"`

	// To specifies the time all entries to keep are before.
	To time.Time `schema:"to"`

	// CommentStatuses specifies the states of the threads to keep. It leaves
	// out everything but threads.
	CommentStatuses []CommentStatus `schema:"commentStatus"`

	// CommentID specifies the one thread to keep, with its replies and
	// status changes.
	CommentID xid.ID `schema:"commentId"`

	// Sort specifies the order, newest first by default.
	Sort Sort `schema:"sort"`

	// Cursor specifies the entry the page starts after.
	Cursor Cursor `schema:"cursor"`

	// Limit specifies the number of entries the page holds, see PageSize.
	Limit uint64 `schema:"limit"`
}

// Validate reports whether the query names known values and a limit a page
// can hold.
func (qr Query) Validate() error {
	for _, c := range qr.Categories {
		if err := c.Validate(); err != nil {
			return err
		}
	}

	for _, k := range qr.ActorKinds {
		if err := k.Validate(); err != nil {
			return err
		}
	}

	for _, cs := range qr.CommentStatuses {
		if err := cs.Validate(); err != nil {
			return err
		}
	}

	if qr.Sort != "" {
		if err := qr.Sort.Validate(); err != nil {
			return err
		}
	}

	if qr.Limit > _maxLimit {
		return ErrInvalidLimit
	}

	return nil
}

// PageSize returns the number of entries the page holds, or the default
// when the query sets no limit.
func (qr Query) PageSize() uint64 {
	if qr.Limit == 0 {
		return _defaultLimit
	}

	return qr.Limit
}

// Page is a page of a document's log.
type Page struct {
	// Entries specifies the entries on the page.
	Entries []Entry `json:"entries"`

	// Next specifies the cursor of the following page. It is null on the
	// last page.
	Next null.Value[Cursor] `json:"next"`
}

// Refs returns what the decoded entries of the page point at.
func (p Page) Refs() Refs {
	var refs Refs

	for i := range p.Entries {
		e := &p.Entries[i]

		if e.Branch.Valid {
			refs.Branches = append(refs.Branches, &e.Branch.V)
		}

		refs.addData(e.Data)
	}

	return refs
}

// CommentRefs returns the comments that the decoded entries of the page point
// at.
func (p Page) CommentRefs() []*CommentRef {
	var refs []*CommentRef

	for _, e := range p.Entries {
		switch d := e.Data.(type) {
		case *Thread:
			refs = append(refs, &d.Comment)
		case *CommentChange:
			refs = append(refs, &d.Comment)
		case *CommentReplied:
			refs = append(refs, &d.Comment)
		case *CommentDetached:
			refs = append(refs, &d.Comment)
		}
	}

	return refs
}

// SetComments sets the comments of the page's entries from the live ones.
func (p Page) SetComments(comments map[xid.ID]comment.Comment) {
	for _, ref := range p.CommentRefs() {
		ref.AuthorID = comments[ref.ID].UserID
		ref.Anchor = comments[ref.ID].Anchor
	}

	for _, e := range p.Entries {
		th, ok := e.Data.(*Thread)
		if !ok {
			continue
		}

		if c, ok := comments[th.Comment.ID]; ok {
			th.Thread = &c
		}
	}
}
