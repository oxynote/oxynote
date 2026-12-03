package edit

import (
	"testing"

	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/stretchr/testify/assert"
)

// paragraph is the block every operation that carries one is built with,
// expanded the way a tool hands it over.
func paragraph() document.Block {
	return document.Block{
		Type:    document.BlockNodeParagraph,
		Attrs:   document.Attributes{document.AttrUID: "p"},
		Content: []document.Block{{Type: document.BlockNodeText, Text: "hi"}},
	}
}

// stubParagraph returns a paragraph carrying uid.
func stubParagraph(uid string) document.Block {
	return document.Block{Type: document.BlockNodeParagraph, Attrs: document.Attributes{document.AttrUID: uid}}
}

// stubBlockquote returns a blockquote carrying uid and holding children.
func stubBlockquote(uid string, children ...document.Block) document.Block {
	return document.Block{Type: document.BlockNodeBlockquote, Attrs: document.Attributes{document.AttrUID: uid}, Content: children}
}

// stubRoot returns a document holding blocks.
func stubRoot(blocks ...document.Block) document.RootBlock {
	return document.RootBlock{Type: document.BlockNodeDoc, Content: blocks}
}

func Test_Operation_Replay(t *testing.T) {
	t.Parallel()

	content := stubRoot(stubParagraph("x"), stubBlockquote("q", stubParagraph("a"), stubParagraph("b")))

	cc := map[string]struct {
		Op     Operation
		Result document.RootBlock
	}{
		"Insert before a nested block": {
			Op:     Insert(PositionBefore, "b", stubParagraph("n")),
			Result: stubRoot(stubParagraph("x"), stubBlockquote("q", stubParagraph("a"), stubParagraph("n"), stubParagraph("b"))),
		},
		"Insert above a block": {
			Op:     Insert(PositionAbove, "x", stubParagraph("n")),
			Result: stubRoot(stubParagraph("n"), stubParagraph("x"), stubBlockquote("q", stubParagraph("a"), stubParagraph("b"))),
		},
		"Insert after a nested block": {
			Op:     Insert(PositionAfter, "a", stubParagraph("n")),
			Result: stubRoot(stubParagraph("x"), stubBlockquote("q", stubParagraph("a"), stubParagraph("n"), stubParagraph("b"))),
		},
		"Insert below a block": {
			Op:     Insert(PositionBelow, "x", stubParagraph("n")),
			Result: stubRoot(stubParagraph("x"), stubParagraph("n"), stubBlockquote("q", stubParagraph("a"), stubParagraph("b"))),
		},
		"Insert beside an unknown block": {
			Op:     Insert(PositionAfter, "z", stubParagraph("n")),
			Result: stubRoot(stubParagraph("x"), stubBlockquote("q", stubParagraph("a"), stubParagraph("b")), stubParagraph("n")),
		},
		"Append": {
			Op:     Append(stubParagraph("n")),
			Result: stubRoot(stubParagraph("x"), stubBlockquote("q", stubParagraph("a"), stubParagraph("b")), stubParagraph("n")),
		},
		"Prepend": {
			Op:     Prepend(stubParagraph("n")),
			Result: stubRoot(stubParagraph("n"), stubParagraph("x"), stubBlockquote("q", stubParagraph("a"), stubParagraph("b"))),
		},
		"Replace a nested block": {
			Op:     Replace("a", stubBlockquote("a", stubParagraph("n")), stubParagraph("a")),
			Result: stubRoot(stubParagraph("x"), stubBlockquote("q", stubBlockquote("a", stubParagraph("n")), stubParagraph("b"))),
		},
		"Delete a nested block": {
			Op:     Delete("b"),
			Result: stubRoot(stubParagraph("x"), stubBlockquote("q", stubParagraph("a"))),
		},
		"Move a block into another": {
			Op:     Move("x", PositionAfter, "b"),
			Result: stubRoot(stubBlockquote("q", stubParagraph("a"), stubParagraph("b"), stubParagraph("x"))),
		},
		"Move a block beside an unknown one": {
			Op:     Move("x", PositionAfter, "z"),
			Result: stubRoot(stubBlockquote("q", stubParagraph("a"), stubParagraph("b")), stubParagraph("x")),
		},
		"Move an unknown block": {
			Op:     Move("z", PositionAfter, "b"),
			Result: content,
		},
		"Set the name": {
			Op:     SetName("n"),
			Result: content,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, c.Op.Replay(content))
		})
	}
}

func Test_Insert(t *testing.T) {
	t.Parallel()

	b := paragraph()

	// the block ships as handed over, uids included, so what the caller
	// reported is what lands.
	assert.Equal(t, Operation{Kind: "insert", Position: "below", ReferenceUID: "ref", Block: &b}, Insert("below", "ref", paragraph()))
}

func Test_Append(t *testing.T) {
	t.Parallel()

	b := paragraph()

	assert.Equal(t, Operation{Kind: "append", Block: &b}, Append(paragraph()))
}

func Test_Prepend(t *testing.T) {
	t.Parallel()

	b := paragraph()

	assert.Equal(t, Operation{Kind: "prepend", Block: &b}, Prepend(paragraph()))
}

func Test_Replace(t *testing.T) {
	t.Parallel()

	b := paragraph()
	base := document.Block{Type: document.BlockNodeParagraph}

	assert.Equal(t, Operation{Kind: "replace", BlockUID: "target", Block: &b, Base: &base}, Replace("target", paragraph(), base))
}

func Test_UpdateAttrs(t *testing.T) {
	t.Parallel()

	assert.Equal(t, Operation{Kind: "update_attrs", BlockUID: "target", Attrs: map[string]any{"level": 3}}, UpdateAttrs("target", map[string]any{"level": 3}))
}

func Test_Delete(t *testing.T) {
	t.Parallel()

	assert.Equal(t, Operation{Kind: "delete", BlockUID: "target"}, Delete("target"))
}

func Test_Move(t *testing.T) {
	t.Parallel()

	assert.Equal(t, Operation{Kind: "move", Position: "above", BlockUID: "target", ReferenceUID: "ref"}, Move("target", "above", "ref"))
}

func Test_MoveStacked(t *testing.T) {
	t.Parallel()

	assert.Equal(t, Operation{Kind: "move", Position: "below", BlockUID: "target", ReferenceUID: "ref", Layout: "stacked"}, MoveStacked("target", "below", "ref"))
}

func Test_SetName(t *testing.T) {
	t.Parallel()

	assert.Equal(t, Operation{Kind: "set_name", Name: "New title"}, SetName("New title"))
}

func Test_SetIcon(t *testing.T) {
	t.Parallel()

	assert.Equal(t, Operation{Kind: "set_icon", Icon: "lucide:file-text"}, SetIcon("lucide:file-text"))
}

func Test_rewrite(t *testing.T) {
	t.Parallel()

	text := document.Block{Type: document.BlockNodeText, Text: "t"}
	twice := func(b document.Block) []document.Block { return []document.Block{b, b} }

	cc := map[string]struct {
		Blocks []document.Block
		UID    string
		Result []document.Block
	}{
		"Nested block": {
			Blocks: []document.Block{stubBlockquote("q", stubParagraph("a"))},
			UID:    "a",
			Result: []document.Block{stubBlockquote("q", stubParagraph("a"), stubParagraph("a"))},
		},
		"Block without children keeps nil content": {
			Blocks: []document.Block{stubParagraph("a")},
			UID:    "z",
			Result: []document.Block{stubParagraph("a")},
		},
		"Empty uid leaves text alone": {
			Blocks: []document.Block{text},
			UID:    "",
			Result: []document.Block{text},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, rewrite(c.Blocks, c.UID, twice))
		})
	}
}
