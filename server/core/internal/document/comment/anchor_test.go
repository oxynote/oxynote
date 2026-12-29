package comment

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

func Test_FindAnchor(t *testing.T) {
	id := xid.New()
	mark := stubCommentMark(id)
	heading := func(text string) document.Block {
		b := stubParagraph("h", text)
		b.Type = document.BlockNodeHeading

		return b
	}

	cc := map[string]struct {
		Content []document.Block
		Result  Anchor
		Found   bool
	}{
		"No place": {
			Content: []document.Block{heading("Intro"), stubParagraph("p1", "text", stubCommentMark(xid.New()))},
		},
		"Text under the closest heading": {
			Content: []document.Block{
				heading("Intro"),
				heading("Setup"),
				stubParagraph("p1", "text", mark),
				heading("Usage"),
			},
			Result: Anchor{Text: "text", Section: null.StringFrom("Setup")},
			Found:  true,
		},
		"Text over two blocks": {
			Content: []document.Block{
				stubParagraph("p1", "one", mark),
				heading("Between"),
				stubParagraph("p2", "two", mark),
			},
			Result: Anchor{Text: "one two"},
			Found:  true,
		},
		"Text split by another mark": {
			Content: []document.Block{{
				Type: document.BlockNodeParagraph,
				Content: []document.Block{
					{Type: document.BlockNodeText, Text: "not "},
					{Type: document.BlockNodeText, Text: "bo", Marks: []document.Mark{mark}},
					{Type: document.BlockNodeText, Text: "ld", Marks: []document.Mark{mark, {Type: "bold"}}},
				},
			}},
			Result: Anchor{Text: "bold"},
			Found:  true,
		},
		"Text added inside the commented text": {
			Content: []document.Block{{
				Type: document.BlockNodeParagraph,
				Content: []document.Block{
					{Type: document.BlockNodeText, Text: "say "},
					{Type: document.BlockNodeText, Text: "hello", Marks: []document.Mark{mark}},
					{Type: document.BlockNodeText, Text: " big "},
					{Type: document.BlockNodeText, Text: "world", Marks: []document.Mark{mark}},
					{Type: document.BlockNodeText, Text: " again"},
				},
			}},
			Result: Anchor{Text: "hello big world"},
			Found:  true,
		},
		"Block": {
			Content: []document.Block{
				heading("Intro"),
				{
					Type:  document.BlockNodeBulletList,
					Attrs: document.Attributes{document.AttrCommentID: id.String()},
					Content: []document.Block{
						stubParagraph("p1", "one"),
						stubParagraph("p2", "two"),
					},
				},
			},
			Result: Anchor{
				Text:      "one two",
				BlockType: null.ValueFrom(document.BlockNodeBulletList),
				Section:   null.StringFrom("Intro"),
			},
			Found: true,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			a, found := FindAnchor(document.RootBlock{Content: c.Content}, id)
			assert.Equal(t, c.Found, found)

			if found {
				assert.Equal(t, c.Result, a)
			}
		})
	}
}

func Test_blockText(t *testing.T) {
	t.Parallel()

	b := document.Block{Content: []document.Block{stubParagraph("p1", "one"), stubParagraph("p2", "two")}}

	assert.Equal(t, []string{"one", "two"}, strings.Fields(blockText(b)))
}

func Test_LostAndFound(t *testing.T) {
	t.Parallel()

	kept, removed, added := xid.New(), xid.New(), xid.New()
	content := func(ids ...xid.ID) document.RootBlock {
		var rb document.RootBlock
		for _, id := range ids {
			rb.Content = append(rb.Content, stubParagraph("p", "text", stubCommentMark(id)))
		}

		return rb
	}

	lost, found := LostAndFound(content(kept, removed), content(added, kept))
	assert.Equal(t, []string{removed.String()}, lost)
	assert.Equal(t, []string{added.String()}, found)

	lost, found = LostAndFound(content(kept), content(kept, kept))
	assert.Empty(t, lost)
	assert.Empty(t, found)
}

func Test_commentIDs(t *testing.T) {
	t.Parallel()

	id := xid.New()
	content := document.RootBlock{Content: []document.Block{
		stubParagraph("p1", "text", stubCommentMark(id)),
		{Type: document.BlockNodeParagraph, Attrs: document.Attributes{document.AttrCommentID: "c2"}},
	}}

	assert.Equal(t, map[string]bool{id.String(): true, "c2": true}, commentIDs(content))
}

func Test_Anchor_shorten(t *testing.T) {
	t.Parallel()

	long := strings.Repeat("a", _anchorLength+50)

	a := Anchor{Text: long, Section: null.StringFrom(long)}.shorten()
	assert.Less(t, len(a.Text), len(long))
	assert.Less(t, len(a.Section.String), len(long))

	assert.Equal(t, Anchor{Text: "a b"}, Anchor{Text: " a\n b "}.shorten())
}

func Test_Anchor_Value(t *testing.T) {
	t.Parallel()

	v, err := Anchor{Text: "text", BlockType: null.ValueFrom(document.BlockNodeHeading)}.Value()
	require.NoError(t, err)
	assert.JSONEq(t, `{"text":"text","blockType":"heading","section":null}`, string(v.([]byte)))
}

func Test_Anchor_Scan(t *testing.T) {
	t.Parallel()

	var a Anchor

	require.NoError(t, a.Scan([]byte(`{"text":"text","blockType":null,"section":"Intro"}`)))
	assert.Equal(t, Anchor{Text: "text", Section: null.StringFrom("Intro")}, a)
}

func Test_LostEdit_Value(t *testing.T) {
	t.Parallel()

	id := xid.New()

	v, err := LostEdit{
		EditID:  null.ValueFrom(id),
		Editors: []document.Actor{},
		At:      time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	}.Value()
	require.NoError(t, err)
	assert.JSONEq(t, `{"editId":"`+id.String()+`","editors":[],"at":"2026-01-02T03:04:05Z"}`, string(v.([]byte)))
}

func Test_LostEdit_Scan(t *testing.T) {
	t.Parallel()

	var le LostEdit

	require.NoError(t, le.Scan([]byte(`{"editId":null,"editors":[],"at":"2026-01-02T03:04:05Z"}`)))
	assert.Equal(t, LostEdit{Editors: []document.Actor{}, At: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}, le)
}

func Test_scanJSON(t *testing.T) {
	cc := map[string]struct {
		Src    any
		Result string
		Err    error
	}{
		"Invalid type":   {Src: 1, Err: errors.New("invalid json type")},
		"Malformed JSON": {Src: []byte(`{`), Err: assert.AnError},
		"Bytes":          {Src: []byte(`"a"`), Result: "a"},
		"String":         {Src: `"a"`, Result: "a"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var res string

			err := scanJSON(c.Src, &res)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}
