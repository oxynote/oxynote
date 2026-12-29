package comment

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/pkg/strutil"
	"github.com/rs/xid"
)

// _anchorLength is the most runes an anchor keeps of a text.
const _anchorLength = 200

// Anchor is what a comment is on.
type Anchor struct {
	// Text specifies the commented text, or the text of the commented block.
	Text string `json:"text"`

	// BlockType specifies the type of the commented block. It is null for a
	// comment on text.
	BlockType null.Value[document.BlockNodeType] `json:"blockType"`

	// Section specifies the closest heading above. It is null when there is
	// none.
	Section null.String `json:"section"`
}

// shorten returns the anchor with its texts cut to _anchorLength, each on
// one line.
func (a Anchor) shorten() Anchor {
	a.Text = strutil.Preview(strings.Join(strings.Fields(a.Text), " "), _anchorLength)
	a.Section.String = strutil.Preview(a.Section.String, _anchorLength)

	return a
}

// Value transforms the anchor into a database entry.
func (a Anchor) Value() (driver.Value, error) {
	return json.Marshal(a)
}

// Scan transforms a database entry into an anchor.
func (a *Anchor) Scan(src any) error {
	return scanJSON(src, a)
}

// LostEdit is a saved edit that took a comment's place out of the document.
type LostEdit struct {
	// EditID specifies the content edit entry of the activity log it belongs
	// to. It is null when no one edited the text itself.
	EditID null.Value[xid.ID] `json:"editId"`

	// Editors specifies everyone whose edits were saved with it.
	Editors []document.Actor `json:"editors"`

	// At specifies when it was saved.
	At time.Time `json:"at"`
}

// Value transforms the edit into a database entry.
func (le LostEdit) Value() (driver.Value, error) {
	return json.Marshal(le)
}

// Scan transforms a database entry into an edit.
func (le *LostEdit) Scan(src any) error {
	return scanJSON(src, le)
}

// FindAnchor returns what the comment is on in the content, and false when
// the comment has no place in it.
func FindAnchor(content document.RootBlock, commentID xid.ID) (Anchor, bool) {
	var (
		section null.String
		text    strings.Builder
		found   bool

		// between is the text since the last commented one, in the same
		// block.
		between strings.Builder
	)

	for b := range content.Blocks() {
		commented := slices.Contains(b.CommentIDs(), commentID.String())

		if commented && b.Type != document.BlockNodeText {
			return Anchor{
				Text:      blockText(b),
				BlockType: null.ValueFrom(b.Type),
				Section:   section,
			}.shorten(), true
		}

		if commented {
			if found {
				text.WriteString(between.String())
			}

			between.Reset()
			text.WriteString(b.Text)

			found = true

			continue
		}

		if b.Type == document.BlockNodeText {
			between.WriteString(b.Text)

			continue
		}

		// the commented text can go on in the next block.
		between.Reset()
		between.WriteByte(' ')

		if b.Type == document.BlockNodeHeading && !found {
			section = null.StringFrom(b.PlainText())
		}
	}

	return Anchor{
		Text:    text.String(),
		Section: section,
	}.shorten(), found
}

// blockText returns the text of the block and every block below it.
func blockText(b document.Block) string {
	var text strings.Builder

	for cb := range b.Blocks() {
		text.WriteString(cb.Text)

		if cb.Type != document.BlockNodeText {
			text.WriteByte(' ')
		}
	}

	return text.String()
}

// LostAndFound returns first the ids of the comments that lost their place
// between two versions of a content, then the ids of the ones that got one.
func LostAndFound(before, after document.RootBlock) ([]string, []string) {
	var lost, found []string

	old, current := commentIDs(before), commentIDs(after)

	for id := range old {
		if !current[id] {
			lost = append(lost, id)
		}
	}

	for id := range current {
		if !old[id] {
			found = append(found, id)
		}
	}

	return lost, found
}

// commentIDs returns the ids of the comments that have a place in the
// content.
func commentIDs(content document.RootBlock) map[string]bool {
	ids := make(map[string]bool)

	for b := range content.Blocks() {
		for _, id := range b.CommentIDs() {
			ids[id] = true
		}
	}

	return ids
}

// scanJSON decodes a JSON database entry into v.
func scanJSON(src, v any) error {
	switch raw := src.(type) {
	case []byte:
		return json.Unmarshal(raw, v)
	case string:
		return json.Unmarshal([]byte(raw), v)
	default:
		return errors.New("invalid json type")
	}
}

// Attached reports whether the comment still has a place to be shown at.
// branch is the content of the comment's branch, and base is the content of
// the default branch.
//
// A comment on deleted content has no mark in the branch. It is attached
// while the base has the content and the branch does not.
//
// NOTE: the editor shows a moved block as removed and added, and keeps
// drawing a comment on the removed copy. Such a comment counts as detached
// here, because finding moved blocks needs the editor's diff.
func (c Comment) Attached(branch, base document.RootBlock) (bool, error) {
	if branch.HasComment(c.ID.String()) {
		return true, nil
	}

	if !c.DiffDeletionContext.Valid {
		return false, nil
	}

	var dc diffDeletionContext

	if err := json.Unmarshal(c.DiffDeletionContext.V, &dc); err != nil {
		return false, fmt.Errorf("decoding diff deletion context: %w", err)
	}

	if len(dc.TextAnchors) == 0 {
		uid := c.AnchorBlockID.String

		return base.HasBlock(uid) && !branch.HasBlock(uid), nil
	}

	// a block with several deleted texts is listed once per text.
	checked := make(map[string]bool)

	for _, ta := range dc.TextAnchors {
		if checked[ta.NodeUID] {
			continue
		}

		checked[ta.NodeUID] = true

		if ta.attached(branch, base) {
			return true, nil
		}
	}

	return false, nil
}

// diffDeletionContext is what the editor stores with a comment on deleted
// content.
type diffDeletionContext struct {
	// TextAnchors specifies the deleted texts the comment is on. It is
	// empty when the comment is on a whole block.
	TextAnchors []textAnchor `json:"textAnchors"`
}

// textAnchor names a block with deleted text.
type textAnchor struct {
	// NodeUID specifies the uid of the block in the default branch.
	NodeUID string `json:"nodeUid"`
}

// attached reports whether the block is in the base, and is missing from
// the branch or has different text there. Its attributes are not compared,
// because changing them deletes no text.
func (ta textAnchor) attached(branch, base document.RootBlock) bool {
	old, ok := base.FindByUID(ta.NodeUID)
	if !ok {
		return false
	}

	current, ok := branch.FindByUID(ta.NodeUID)
	if !ok {
		return true
	}

	return !document.RootBlock{Content: old.Content}.
		EqualIgnoringComments(document.RootBlock{Content: current.Content})
}
