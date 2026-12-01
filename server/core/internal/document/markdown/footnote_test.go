package markdown

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
)

func Test_definitionParser_Trigger(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []byte{'['}, definitionParser{}.Trigger())
}

func Test_definitionParser_Open(t *testing.T) {
	cc := map[string]struct {
		Src     string
		Offsets any
	}{
		"Definition":          {Src: "a\n\n[^1]: n\n[^x y]: m", Offsets: []int{3, 11}},
		"Indented definition": {Src: "  [^1]: n", Offsets: []int{2}},
		"Blank label":         {Src: "[^ ]: n"},
		"Reference":           {Src: "[^1] n"},
		"Link":                {Src: "[a]: /u"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			pc := parser.NewContext()

			_parser.Parse(text.NewReader([]byte(c.Src)), parser.WithContext(pc))

			assert.Equal(t, c.Offsets, pc.Get(_definitionsKey))
		})
	}
}

func Test_definitionParser_Continue(t *testing.T) {
	t.Parallel()

	assert.Equal(t, parser.Close, definitionParser{}.Continue(nil, text.NewReader(nil), parser.NewContext()))
}

func Test_definitionParser_Close(t *testing.T) {
	t.Parallel()

	pc := parser.NewContext()

	definitionParser{}.Close(nil, text.NewReader(nil), pc)
	assert.Nil(t, pc.Get(_definitionsKey))
}

func Test_definitionParser_CanInterruptParagraph(t *testing.T) {
	t.Parallel()

	assert.True(t, definitionParser{}.CanInterruptParagraph())
}

func Test_definitionParser_CanAcceptIndentedLine(t *testing.T) {
	t.Parallel()

	assert.False(t, definitionParser{}.CanAcceptIndentedLine())
}

func Test_footnoteDefinitions_Extend(t *testing.T) {
	t.Parallel()

	md := goldmark.New()
	footnoteDefinitions{}.Extend(md)

	pc := parser.NewContext()

	md.Parser().Parse(text.NewReader([]byte("[^1]: n")), parser.WithContext(pc))
	assert.Equal(t, []int{0}, pc.Get(_definitionsKey))
}

func Test_converter_reportDroppedFootnotes(t *testing.T) {
	cc := map[string]struct {
		Src    string
		Losses []loss
	}{
		"No footnotes":          {Src: "a"},
		"Every definition used": {Src: "a[^1]\n\n[^1]: n"},
		"Unused definition":     {Src: "a[^1]\n\n[^1]: n\n[^2]: m", Losses: []loss{{Kind: LossFootnote, Line: 4}}},
		"No definition used":    {Src: "a\n\n[^1]: n", Losses: []loss{{Kind: LossFootnote, Line: 3}}},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			conv := &converter{src: []byte(c.Src), lineStarts: lineStarts([]byte(c.Src))}
			pc := parser.NewContext()

			root := _parser.Parse(text.NewReader(conv.src), parser.WithContext(pc))

			conv.reportDroppedFootnotes(root, pc)
			assert.Equal(t, c.Losses, conv.losses)
		})
	}
}
