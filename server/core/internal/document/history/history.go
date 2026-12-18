// Package history defines the restorable history entries of a document branch.
package history

import (
	"crypto/sha256"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/hook"
	"github.com/oxynote/oxynote/server/core/internal/document/hook/processor"
	"github.com/rs/xid"
)

// Entry is a snapshot of a branch that a restore can put back.
type Entry struct {
	// ID is the unique identifier for the entry.
	ID xid.ID `json:"id" db:"id"`

	// DocumentID is the identifier of the document the entry belongs to.
	DocumentID xid.ID `json:"documentId" db:"fk_document_id"`

	// BranchID is the identifier of the branch the entry belongs to.
	BranchID xid.ID `json:"branchId" db:"fk_branch_id"`

	// DocumentName is the name of the document at the time of the entry.
	DocumentName string `json:"documentName" db:"document_name"`

	// Icon is the icon of the document at the time of the entry.
	Icon string `json:"icon" db:"icon"`

	// Content is the content of the branch at the time of the entry.
	Content document.RootBlock `json:"content" db:"content"`

	// Hooks are the hooks the branch carried at the time of the entry.
	Hooks Hooks `json:"hooks" db:"hooks"`

	// LastUpdatedBy is the user whose change the entry records. Null
	// for a system write, which no user made.
	LastUpdatedBy null.String `json:"lastUpdatedBy" db:"fk_last_updated_by"`

	// Boundary indicates whether the entry was written by an operation
	// that replaced the whole content and therefore never aggregates.
	Boundary bool `json:"boundary" db:"boundary"`

	// CreatedAt is the timestamp when the entry was taken.
	CreatedAt time.Time `json:"createdAt" db:"created_at"`

	// UpdatedAt is the timestamp of the last edit folded into the entry.
	UpdatedAt time.Time `json:"updatedAt" db:"updated_at"`

	// Checksum is the Sum stored with the entry. Unset on a new entry.
	Checksum string `json:"-" db:"checksum"`
}

// NewEntry takes a snapshot of the branch as it is now, at the given time.
// Aggregation into time buckets is decided where the entry is stored, so
// every call mints a fresh id. A boundary entry is one written by an
// operation that replaced the whole content (merge, fork); it never joins
// a bucket and closes the one it lands in.
func NewEntry(doc document.Document, at time.Time, by null.String, hooks Hooks, boundary bool) Entry {
	return Entry{
		ID:            xid.New(),
		DocumentID:    doc.ID,
		BranchID:      doc.BranchID,
		DocumentName:  doc.DocumentName,
		Icon:          doc.Icon,
		Content:       doc.Content,
		Hooks:         hooks,
		LastUpdatedBy: by,
		Boundary:      boundary,
		CreatedAt:     at,
		UpdatedAt:     at,
	}
}

// Sum sums what the entry records: name, icon, content and hooks. Two
// entries with the same sum restore the same branch.
func (e Entry) Sum() (string, error) {
	raw, err := json.Marshal(struct {
		DocumentName string             `json:"documentName"`
		Icon         string             `json:"icon"`
		Content      document.RootBlock `json:"content"`
		Hooks        Hooks              `json:"hooks"`
	}{e.DocumentName, e.Icon, e.Content, e.Hooks})
	if err != nil {
		return "", fmt.Errorf("marshaling history entry: %w", err)
	}

	sum := sha256.Sum256(raw)

	return hex.EncodeToString(sum[:]), nil
}

// Range is the pair of snapshots on each side of a change. Snapshots are
// shared by everyone who edits the branch, so a range can also hold other
// people's edits from the same period. A side is null when no such
// snapshot is kept.
type Range struct {
	// Before specifies the snapshot the change started from.
	Before null.String `json:"before"`

	// After specifies the newest snapshot that holds the change.
	After null.String `json:"after"`
}

// Hook is what it takes to re-create a hook: its type, the block it is
// anchored to and its settings. Watcher state is not part of it.
type Hook struct {
	// Type is the type of the hook.
	Type hook.Type `json:"type"`

	// BlockID is the block the hook is anchored to; null for a document
	// level hook.
	BlockID null.String `json:"blockId"`

	// Settings are the hook's settings in JSON format.
	Settings processor.Settings `json:"settings"`
}

// Hooks is the list of hooks stored on a history entry.
type Hooks []Hook

// NewHooks keeps what a history entry of doc records: document-level hooks
// and those whose block doc's content holds, soft-deleted or not.
func NewHooks(doc document.Document, hooks []hook.Hook) Hooks {
	res := make(Hooks, 0, len(hooks))

	for _, hk := range hooks {
		if hk.BlockID.Valid {
			if !doc.Content.HasBlock(hk.BlockID.String) {
				continue
			}
		}

		res = append(res, Hook{
			Type:     hk.Type,
			BlockID:  hk.BlockID,
			Settings: hk.Settings,
		})
	}

	return res
}

// Value transforms the hooks into a database entry.
func (hh Hooks) Value() (driver.Value, error) {
	if hh == nil {
		return json.Marshal(Hooks{})
	}

	return json.Marshal(hh)
}

// Scan transforms a database entry into hooks.
func (hh *Hooks) Scan(src any) error {
	var pv []byte

	switch v := src.(type) {
	case []byte:
		pv = v
	case string:
		pv = []byte(v)
	default:
		return errors.New("invalid hooks type")
	}

	data := Hooks{}
	if err := json.Unmarshal(pv, &data); err != nil {
		return err
	}

	*hh = data

	return nil
}
