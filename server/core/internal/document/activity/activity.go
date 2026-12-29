// Package activity defines the entries of a document's activity log.
package activity

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/rs/xid"
)

// _openFor is how long after it was made an entry takes later changes.
const _openFor = 30 * time.Minute

// Entry is a change to a document in its log. The names of what it points at
// are only set on a read.
type Entry struct {
	// ID is the unique identifier of the entry.
	ID xid.ID `json:"id" db:"id"`

	// OrganizationID specifies the organization of the document.
	OrganizationID string `json:"-" db:"fk_organization_id"`

	// DocumentID specifies the document the change was made to.
	DocumentID xid.ID `json:"-" db:"fk_document_id"`

	// Type specifies what changed, and which struct Data holds.
	Type Type `json:"type" db:"type"`

	// Actor specifies who made the change.
	Actor document.Actor `json:"actor" db:"actor"`

	// Branch specifies the branch the change was made on. It is null when
	// the change is about the whole document.
	Branch null.Value[BranchRef] `json:"branch" db:"-"`

	// Data specifies the details of the change.
	Data any `json:"data" db:"-"`

	// CreatedAt is when the change was made.
	CreatedAt time.Time `json:"createdAt" db:"created_at"`

	// UpdatedAt is when an entry that takes later changes last took one. It
	// equals CreatedAt for every other entry.
	UpdatedAt time.Time `json:"updatedAt" db:"updated_at"`
}

// newEntry creates an entry of the given type.
func newEntry(
	actor document.Actor,
	organizationID string,
	documentID xid.ID,
	branchID null.Value[xid.ID],
	tp Type,
	data any,
	at time.Time,
) Entry {
	return Entry{
		ID:             xid.NewWithTime(at),
		OrganizationID: organizationID,
		DocumentID:     documentID,
		Type:           tp,
		Actor:          actor,
		Branch:         null.NewValue(BranchRef{ID: branchID.V}, branchID.Valid),
		Data:           data,
		CreatedAt:      at,
		UpdatedAt:      at,
	}
}

// Decode sets Data from its saved form, to the struct of the entry's type.
func (e *Entry) Decode(rawData []byte) error {
	data := newData(e.Type)

	if err := json.Unmarshal(rawData, data); err != nil {
		return fmt.Errorf("decoding the data of %s entry %s: %w", e.Type, e.ID, err)
	}

	e.Data = data

	return nil
}

// Takes reports whether a later change joins the entry: the same actor made
// it soon after, the branch was not merged in between, and it starts where
// the entry ends.
func (e *Entry) Takes(later Entry, lastMerge time.Time) bool {
	return e.Actor == later.Actor &&
		later.CreatedAt.Sub(e.CreatedAt) < _openFor &&
		!lastMerge.After(e.UpdatedAt) &&
		e.leadsTo(later)
}

// leadsTo reports whether a later value change starts at the entry's value.
// It does not when another change came in between.
func (e *Entry) leadsTo(later Entry) bool {
	d, ok := e.Data.(*ValueChange)
	if !ok {
		return true
	}

	l, ok := later.Data.(*ValueChange)

	return ok && d.To == l.From
}

// Extend moves the end of the entry's change to the end of the later one.
func (e *Entry) Extend(later Entry) {
	switch d := e.Data.(type) {
	case *ContentEdited:
		if l, ok := later.Data.(*ContentEdited); ok {
			d.LastVersionID = l.LastVersionID
		}
	case *ValueChange:
		if l, ok := later.Data.(*ValueChange); ok {
			d.To = l.To
		}
	}

	e.UpdatedAt = later.CreatedAt
}

// Undone reports whether the entry is a value that is back where it started.
func (e *Entry) Undone() bool {
	d, ok := e.Data.(*ValueChange)

	return ok && d.From == d.To
}
