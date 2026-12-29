package comment

import (
	"encoding/json"
	"fmt"

	"github.com/oxynote/oxynote/server/core/internal/document"
)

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
