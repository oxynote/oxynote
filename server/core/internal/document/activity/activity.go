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
