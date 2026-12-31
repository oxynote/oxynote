package markdown

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
)

func Test_svg_Kind(t *testing.T) {
	t.Parallel()

	assert.Equal(t, _kindSVG, (&svg{}).Kind())
}

func Test_svg_Dump(t *testing.T) {
	assert.Contains(t, captureStdout(t, func() {
		(&svg{}).Dump(nil, 0)
	}), "SVG")
}

func Test_svgParser_Trigger(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []byte{'<'}, svgParser{}.Trigger())
}

func Test_svgParser_Open(t *testing.T) {
	cc := map[string]struct {
		Deep    bool
		NoMDX   bool
		Src     string
		End     int
		Advance int
		Text    string
	}{
		"SVG": {
			Src:     "<svg>\n</svg>",
			End:     len("<svg>\n</svg>"),
			Advance: len("<svg>"),
			Text:    "<svg>\n",
		},
		"SVG with a self-closing nested SVG": {
			Src:     "<svg>\n<svg/>\n</svg>",
			End:     len("<svg>\n<svg/>\n</svg>"),
			Advance: len("<svg>"),
			Text:    "<svg>\n",
		},
		"Opening tag over several lines": {
			Src:     "<svg\n  viewBox=\"0 0 1 1\">\n</svg>",
			End:     len("<svg\n  viewBox=\"0 0 1 1\">\n</svg>"),
			Advance: len("<svg"),
			Text:    "<svg\n",
		},
		"SVG on one line":       {Src: "<svg></svg>"},
		"SVG icon tag":          {Src: "<svgicon>\n</svgicon>"},
		"Indented line":         {Src: "    <svg>\n</svg>"},
		"Tab-indented line":     {Src: "\t<svg>\n</svg>"},
		"SVG nested too deep":   {Deep: true, Src: "<svg>\n</svg>"},
		"SVG outside MDX":       {NoMDX: true, Src: "<svg>\n</svg>"},
		"SVG that never closes": {Src: "<svg>\n<rect/>"},
		"Closing tag only":      {Src: "</svg>"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			pc := parser.NewContext()
			if !c.NoMDX {
				pc.Set(_mdxKey, true)
			}

			var parent ast.Node
			if c.Deep {
				parent = nestedNode(_maxNesting + 1)
			}

			src := []byte(c.Src)
			reader := text.NewReader(src)

			n, state := svgParser{}.Open(parent, reader, pc)
			assert.Equal(t, parser.NoChildren, state)

			if c.End == 0 {
				assert.Nil(t, n)

				return
			}

			assert.Equal(t, c.End, n.(*svg).end)
			assert.Equal(t, c.Text, blockText(n, src))

			_, pos := reader.Position()
			assert.Equal(t, c.Advance, pos.Start)
		})
	}
}

func Test_svgParser_Continue(t *testing.T) {
	cc := map[string]struct {
		End     int
		Skip    bool
		Src     string
		State   parser.State
		Advance int
		Text    string
	}{
		"Line after a single-line SVG": {
			End:     len("<svg></svg>"),
			Skip:    true,
			Src:     "<svg></svg>\nAfter\n",
			State:   parser.Close,
			Advance: len("<svg></svg>") + 1,
		},
		"Closing line": {
			End:     len("</svg>"),
			Src:     "</svg>\n",
			State:   parser.Close,
			Advance: len("</svg>"),
			Text:    "</svg>\n",
		},
		"Closing line with text after it": {
			End:     len("</svg>"),
			Src:     "</svg> after\n",
			State:   parser.Close,
			Advance: len("</svg> after"),
			Text:    "</svg> after\n",
		},
		"Body line": {
			End:     len("<svg>\n<rect/>\n</svg>"),
			Src:     "<rect/>\n",
			State:   parser.Continue | parser.NoChildren,
			Advance: len("<rect/>"),
			Text:    "<rect/>\n",
		},
		"Blank body line": {
			End:     len("<svg>\n\n</svg>"),
			Src:     "\n",
			State:   parser.Continue | parser.NoChildren,
			Advance: 0,
			Text:    "\n",
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			src := []byte(c.Src)
			reader := text.NewReader(src)

			if c.Skip {
				reader.AdvanceToEOL()
				reader.Advance(1)
			}

			n := &svg{end: c.End}
			state := svgParser{}.Continue(n, reader, parser.NewContext())
			assert.Equal(t, c.State, state)
			assert.Equal(t, c.Text, blockText(n, src))

			_, pos := reader.Position()
			assert.Equal(t, c.Advance, pos.Start)
		})
	}
}

func Test_svgParser_Close(t *testing.T) {
	t.Parallel()

	assert.NotPanics(t, func() {
		svgParser{}.Close(&svg{}, text.NewReader(nil), parser.NewContext())
	})
}

func Test_svgParser_CanInterruptParagraph(t *testing.T) {
	t.Parallel()

	assert.True(t, svgParser{}.CanInterruptParagraph())
}

func Test_svgParser_CanAcceptIndentedLine(t *testing.T) {
	t.Parallel()

	assert.False(t, svgParser{}.CanAcceptIndentedLine())
}

func Test_svgEndsFor(t *testing.T) {
	cc := map[string]struct {
		Src    string
		Result map[int]int
	}{
		"SVG": {
			Src:    "<svg>\n</svg>",
			Result: map[int]int{0: len("<svg>\n</svg>")},
		},
		"Nested SVG": {
			Src: "<svg>\n<svg>\n</svg>\n</svg>",
			Result: map[int]int{
				0:              len("<svg>\n<svg>\n</svg>\n</svg>"),
				len("<svg>\n"): len("<svg>\n<svg>\n</svg>"),
			},
		},
		"SVG icon tag": {
			Src:    "<svgicon>\n</svgicon>",
			Result: map[int]int{},
		},
		"Self-closing nested SVG": {
			Src:    "<svg>\n<svg/>\n</svg>",
			Result: map[int]int{0: len("<svg>\n<svg/>\n</svg>")},
		},
		"Self-closing SVG": {
			Src:    "<svg/>",
			Result: map[int]int{},
		},
		"Opening tag over several lines": {
			Src:    "<svg\n  viewBox=\"0 0 1 1\">\n</svg>",
			Result: map[int]int{0: len("<svg\n  viewBox=\"0 0 1 1\">\n</svg>")},
		},
		"SVG that never closes": {
			Src:    "<svg>\n<rect/>",
			Result: map[int]int{},
		},
		"Stray closing tag": {
			Src:    "</svg>\n<svg>\n</svg>",
			Result: map[int]int{len("</svg>\n"): len("</svg>\n<svg>\n</svg>")},
		},
		"Opening tag that never ends": {
			Src:    "<svg title=\"a",
			Result: map[int]int{},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			pc := parser.NewContext()
			src := []byte(c.Src)
			assert.Equal(t, c.Result, svgEndsFor(pc, src))
			assert.Equal(t, c.Result, svgEndsFor(pc, src))
		})
	}
}
