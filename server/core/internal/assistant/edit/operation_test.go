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

	assert.Equal(t, Operation{Kind: "replace", BlockUID: "target", Block: &b, Base: &b}, Replace("target", paragraph(), paragraph()))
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
