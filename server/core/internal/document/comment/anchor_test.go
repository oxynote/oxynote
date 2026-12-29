package comment

import (
	"encoding/json"
	"testing"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
)

// stubParagraph builds a paragraph with one text.
func stubParagraph(uid, text string, marks ...document.Mark) document.Block {
	return document.Block{
		Type:  document.BlockNodeParagraph,
		Attrs: document.Attributes{"uid": uid},
		Content: []document.Block{
			{Type: document.BlockNodeText, Text: text, Marks: marks},
		},
	}
}

// stubCommentMark builds the mark of a comment on a text.
func stubCommentMark(id xid.ID) document.Mark {
	return document.Mark{
		Type:  document.MarkComment,
		Attrs: document.Attributes{document.MarkAttrCommentID: id.String()},
	}
}

func Test_Comment_Attached(t *testing.T) {
	t.Parallel()

	id := xid.New()
	mark := stubCommentMark(id)

	content := func(bb ...document.Block) document.RootBlock {
		return document.RootBlock{Type: document.BlockNodeDoc, Content: bb}
	}

	onBlock := stubParagraph("p1", "hello")
	onBlock.Attrs[document.AttrCommentID] = id.String()

	const (
		wholeBlock = `{}`
		text       = `{"textAnchors":[{"nodeUid":"p1","fromOffset":0,"toOffset":2}]}`
		texts      = `{"textAnchors":[{"nodeUid":"p1"},{"nodeUid":"p2"}]}`
	)

	cc := map[string]struct {
		Context string
		Branch  document.RootBlock
		Base    document.RootBlock
		Result  bool
		Err     error
	}{
		"Mark on a text": {
			Branch: content(stubParagraph("p1", "hello", mark)),
			Result: true,
		},
		"Mark moved to another block": {
			Branch: content(stubParagraph("p2", "hello", mark)),
			Result: true,
		},
		"Comment on a block": {
			Branch: content(onBlock),
			Result: true,
		},
		"Mark of another comment": {
			Branch: content(stubParagraph("p1", "hello", stubCommentMark(xid.New()))),
		},
		"Mark only in the default branch": {
			Branch: content(stubParagraph("p1", "hello")),
			Base:   content(stubParagraph("p1", "hello", mark)),
		},
		"Invalid diff deletion context": {
			Context: `[]`,
			Err:     assert.AnError,
		},
		"Deleted block": {
			Context: wholeBlock,
			Branch:  content(stubParagraph("p2", "other")),
			Base:    content(stubParagraph("p1", "hello"), stubParagraph("p2", "other")),
			Result:  true,
		},
		"Deleted block restored": {
			Context: wholeBlock,
			Branch:  content(stubParagraph("p1", "hello")),
			Base:    content(stubParagraph("p1", "hello")),
		},
		"Deletion of the block merged": {
			Context: wholeBlock,
			Branch:  content(stubParagraph("p2", "other")),
			Base:    content(stubParagraph("p2", "other")),
		},
		// the editor still draws this comment on the removed copy of the
		// block, but the check does not look for moved blocks.
		"Block moved in the branch": {
			Context: wholeBlock,
			Branch:  content(stubParagraph("p2", "other"), stubParagraph("p1", "hello")),
			Base:    content(stubParagraph("p1", "hello"), stubParagraph("p2", "other")),
		},
		"Deleted text": {
			Context: text,
			Branch:  content(stubParagraph("p1", "llo")),
			Base:    content(stubParagraph("p1", "hello")),
			Result:  true,
		},
		"Deleted text whose block is deleted too": {
			Context: text,
			Base:    content(stubParagraph("p1", "hello")),
			Result:  true,
		},
		"Deleted text restored": {
			Context: text,
			Branch:  content(stubParagraph("p1", "hello")),
			Base:    content(stubParagraph("p1", "hello")),
		},
		"Deleted bold text restored by the editor": {
			Context: text,
			Branch: content(stubParagraph("p1", "hello", document.Mark{
				Type:  "bold",
				Attrs: document.Attributes{document.AttrCommentID: nil},
			})),
			Base: content(stubParagraph("p1", "hello", document.Mark{Type: "bold"})),
		},
		"Deleted text restored under another comment": {
			Context: text,
			Branch:  content(stubParagraph("p1", "hello", stubCommentMark(xid.New()))),
			Base:    content(stubParagraph("p1", "hello")),
		},
		"Deletion of the text merged": {
			Context: text,
			Branch:  content(stubParagraph("p1", "llo")),
			Base:    content(stubParagraph("p1", "llo")),
		},
		"Block of the deleted text removed from the default branch": {
			Context: text,
			Branch:  content(stubParagraph("p1", "llo")),
			Base:    content(stubParagraph("p2", "other")),
		},
		"One of two deleted texts restored": {
			Context: texts,
			Branch:  content(stubParagraph("p1", "hello"), stubParagraph("p2", "ot")),
			Base:    content(stubParagraph("p1", "hello"), stubParagraph("p2", "other")),
			Result:  true,
		},
		"Two deleted texts of one block restored": {
			Context: `{"textAnchors":[{"nodeUid":"p1"},{"nodeUid":"p1"}]}`,
			Branch:  content(stubParagraph("p1", "hello")),
			Base:    content(stubParagraph("p1", "hello")),
		},
		"Kept text of a comment on kept and deleted text": {
			Context: text,
			Branch:  content(stubParagraph("p1", "hello", mark)),
			Base:    content(stubParagraph("p1", "hello")),
			Result:  true,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			cmt := Comment{ID: id, AnchorBlockID: null.StringFrom("p1")}
			if c.Context != "" {
				cmt.DiffDeletionContext = null.ValueFrom(json.RawMessage(c.Context))
			}

			res, err := cmt.Attached(c.Branch, c.Base)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_textAnchor_attached(t *testing.T) {
	t.Parallel()

	original := document.RootBlock{Content: []document.Block{stubParagraph("p1", "hello")}}
	edited := document.RootBlock{Content: []document.Block{stubParagraph("p1", "llo")}}

	withAttr := document.RootBlock{Content: []document.Block{stubParagraph("p1", "hello")}}
	withAttr.Content[0].Attrs["auto"] = false

	bold := document.RootBlock{Content: []document.Block{
		stubParagraph("p1", "hello", document.Mark{Type: "bold"}),
	}}

	cc := map[string]struct {
		Branch document.RootBlock
		Base   document.RootBlock
		Result bool
	}{
		"Block missing from the base": {
			Branch: edited,
		},
		"Block missing from the branch": {
			Base:   original,
			Result: true,
		},
		"Block differs in the branch": {
			Branch: edited,
			Base:   original,
			Result: true,
		},
		"Marks differ in the branch": {
			Branch: bold,
			Base:   original,
			Result: true,
		},
		"Only attributes differ in the branch": {
			Branch: withAttr,
			Base:   original,
		},
		"Block is the same in both": {
			Branch: original,
			Base:   original,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, textAnchor{NodeUID: "p1"}.attached(c.Branch, c.Base))
		})
	}
}
