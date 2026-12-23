package markdown

import (
	"cmp"
	"strings"
	"testing"

	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
)

func Test_component_Kind(t *testing.T) {
	t.Parallel()

	assert.Equal(t, _kindComponent, (&component{}).Kind())
}

func Test_component_Dump(t *testing.T) {
	assert.Contains(t, captureStdout(t, func() {
		(&component{name: "Note"}).Dump(nil, 0)
	}), "Name: Note")
}

func Test_component_attribute(t *testing.T) {
	n := &component{attributes: ` title="A > B" label='L' value={"v"} cols={2} required`}

	cc := map[string]struct {
		Name   string
		Result string
	}{
		"Double quotes":           {Name: "title", Result: "A > B"},
		"Single quotes":           {Name: "label", Result: "L"},
		"String expression":       {Name: "value", Result: "v"},
		"Other expression":        {Name: "cols"},
		"Attribute with no value": {Name: "required"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, n.attribute(c.Name))
		})
	}
}

func Test_component_argument(t *testing.T) {
	cc := map[string]struct {
		Attributes string
		Result     string
	}{
		"Quoted argument":   {Attributes: ` "Mac OS" open`, Result: "Mac OS"},
		"Bare argument":     {Attributes: ` info`, Result: "info"},
		"Named argument":    {Attributes: ` type="info"`},
		"Spread expression": {Attributes: ` {...props}`},
		"No arguments":      {},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, (&component{attributes: c.Attributes}).argument())
		})
	}
}

func Test_component_closer(t *testing.T) {
	cc := map[string]struct {
		Component component
		Result    string
	}{
		"Component": {Component: component{name: "Tabs.Tab"}, Result: "</Tabs.Tab>"},
		"Shortcode": {Component: component{name: "tab", shortcode: true}, Result: "{{/tab}}"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, c.Component.closer())
		})
	}
}

func Test_shortcode_Kind(t *testing.T) {
	t.Parallel()

	assert.Equal(t, _kindShortcode, (&shortcode{}).Kind())
}

func Test_shortcode_Dump(t *testing.T) {
	assert.Contains(t, captureStdout(t, func() {
		(&shortcode{tag: component{name: "param"}}).Dump(nil, 0)
	}), "Name: param")
}

func Test_componentParser_Trigger(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []byte{'<', '{'}, componentParser{}.Trigger())
}

func Test_componentParser_Open(t *testing.T) {
	cc := map[string]struct {
		Deep      bool
		Src       string
		Component *component
		Closed    bool
		Advance   int
	}{
		"Component": {
			Src:       "<Note title=\"T\">\na\n</Note>",
			Component: &component{name: "Note", attributes: ` title="T"`},
			Advance:   len("<Note title=\"T\">"),
		},
		"Component on one line": {
			Src:       "<Tip>a</Tip>",
			Component: &component{name: "Tip"},
			Closed:    true,
			Advance:   len("<Tip>"),
		},
		"Self-closing component": {
			Src:       "<Snippet file=\"a\" />",
			Component: &component{name: "Snippet", attributes: ` file="a" `},
			Closed:    true,
			Advance:   len("<Snippet file=\"a\" />"),
		},
		"Opening tag over several lines": {
			Src:       "<Card\n  title=\"T\"\n>\na\n</Card>",
			Component: &component{name: "Card", attributes: "\n  title=\"T\"\n"},
			Advance:   len("<Card"),
		},
		"Shortcode": {
			Src:       "{{< hint info >}}\na\n{{< /hint >}}",
			Component: &component{name: "hint", attributes: " info", shortcode: true},
			Advance:   len("{{< hint info >}}"),
		},
		"Shortcode on one line": {
			Src:       "{{% tab \"A\" %}}a{{% /tab %}}",
			Component: &component{name: "tab", attributes: ` "A"`, shortcode: true},
			Closed:    true,
			Advance:   len("{{% tab \"A\" %}}"),
		},
		"Shortcode with no closing tag": {
			Src:       "{{< card link=\"/a\" >}}\na",
			Component: &component{name: "card", attributes: ` link="/a"`, shortcode: true},
			Closed:    true,
			Advance:   len("{{< card link=\"/a\" >}}"),
		},
		"Self-closing component with text after it":       {Src: "<Badge text=\"New\" /> is here"},
		"Shortcode with no closing tag and text after it": {Src: "{{< param \"v\" >}} is the version"},
		"Closing shortcode":                               {Src: "{{< /tab >}}"},
		"Escaped shortcode":                               {Src: "{{</* tab */>}}"},
		"Component that never closes":                     {Src: "<Note>\na"},
		"Tag that never ends":                             {Src: "<Note title=\"a"},
		"Indented line":                                   {Src: "    <Note>\n</Note>"},
		"HTML element":                                    {Src: "<div>\n</div>"},
		"Component nested too deep":                       {Deep: true, Src: "<Note>\na\n</Note>"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			pc := parser.NewContext()
			reader := text.NewReader([]byte(c.Src))

			var parent ast.Node
			if c.Deep {
				parent = nestedNode(_maxNesting + 1)
			}

			n, state := componentParser{}.Open(parent, reader, pc)
			if c.Component == nil {
				assert.Nil(t, n)
				assert.Equal(t, parser.NoChildren, state)

				return
			}

			assert.Equal(t, parser.HasChildren, state)
			assert.Equal(t, c.Component.name, n.(*component).name)
			assert.Equal(t, c.Component.attributes, n.(*component).attributes)
			assert.Equal(t, c.Component.shortcode, n.(*component).shortcode)
			assert.Equal(t, c.Closed, fenceState(pc, nil).components[n].closed)

			_, pos := reader.Position()
			assert.Equal(t, c.Advance, pos.Start)
		})
	}
}

func Test_componentParser_Continue(t *testing.T) {
	cc := map[string]struct {
		Open    openComponent
		Closer  string
		Src     string
		State   parser.State
		Advance int
		Indent  int
		Nested  int
		Code    string
	}{
		"Line of the opening tag": {
			Open:    openComponent{tagEnd: len("  title=\"T\">\n"), indent: -1},
			Src:     "  title=\"T\">\n",
			State:   parser.Continue | parser.HasChildren,
			Advance: len("  title=\"T\">"),
			Indent:  -1,
		},
		"Last line of the opening tag with content after it": {
			Open:    openComponent{tagEnd: len("  title=\"T\">"), indent: -1},
			Src:     "  title=\"T\">a\n",
			State:   parser.Continue | parser.HasChildren,
			Advance: len("  title=\"T\">"),
			Indent:  -1,
		},
		"Last line of a self-closing tag": {
			Open:    openComponent{openFence: openFence{closed: true}, tagEnd: 3, indent: -1},
			Src:     "/>\n",
			State:   parser.Continue | parser.HasChildren,
			Advance: len("/>"),
			Indent:  -1,
		},
		"Line after a component on one line": {
			Open:   openComponent{openFence: openFence{closed: true}, indent: -1},
			Src:    "a\n",
			State:  parser.Close,
			Indent: -1,
		},
		"Blank line": {
			Open:   openComponent{indent: -1},
			Src:    "\n",
			State:  parser.Continue | parser.HasChildren,
			Indent: -1,
		},
		"First body line": {
			Open:    openComponent{indent: -1},
			Src:     "    a\n",
			State:   parser.Continue | parser.HasChildren,
			Advance: 4,
			Indent:  4,
		},
		"Body line indented further": {
			Open:    openComponent{indent: 2},
			Src:     "      a\n",
			State:   parser.Continue | parser.HasChildren,
			Advance: 2,
			Indent:  2,
		},
		"Body line indented less": {
			Open:    openComponent{indent: 4},
			Src:     "  a\n",
			State:   parser.Continue | parser.HasChildren,
			Advance: 2,
			Indent:  4,
		},
		"Closing line": {
			Open:    openComponent{indent: 2},
			Src:     "</Note>\n",
			State:   parser.Close,
			Advance: len("</Note>"),
			Indent:  2,
		},
		"Closing line of a nested component": {
			Open:    openComponent{openFence: openFence{nested: 1}, indent: 2},
			Src:     "  </Note>\n",
			State:   parser.Continue | parser.HasChildren,
			Advance: 2,
			Indent:  2,
		},
		"Nested opening line": {
			Open:    openComponent{indent: 2},
			Src:     "  <Note>\n",
			State:   parser.Continue | parser.HasChildren,
			Advance: 2,
			Indent:  2,
			Nested:  1,
		},
		"Nested component on one line": {
			Open:    openComponent{indent: 2},
			Src:     "  <Note>a</Note>\n",
			State:   parser.Continue | parser.HasChildren,
			Advance: 2,
			Indent:  2,
		},
		"Nested shortcode": {
			Open:   openComponent{indent: 0},
			Closer: "{{/tab}}",
			Src:    "{{< tab \"B\" >}}\n",
			State:  parser.Continue | parser.HasChildren,
			Indent: 0,
			Nested: 1,
		},
		"Closing line of a shortcode": {
			Open:    openComponent{indent: 0},
			Closer:  "{{/tab}}",
			Src:     "{{< /tab >}}\n",
			State:   parser.Close,
			Advance: len("{{< /tab >}}"),
			Indent:  0,
		},
		"Code fence opens": {
			Open:    openComponent{indent: 4},
			Src:     "    ```js\n",
			State:   parser.Continue | parser.HasChildren,
			Advance: 4,
			Indent:  4,
			Code:    "```",
		},
		"Closing line inside code": {
			Open:   openComponent{openFence: openFence{code: "```"}, indent: 0},
			Src:    "</Note>\n",
			State:  parser.Continue | parser.HasChildren,
			Indent: 0,
			Code:   "```",
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			pc := parser.NewContext()
			n := &component{}
			open := c.Open
			open.closer = cmp.Or(c.Closer, "</Note>")

			fenceState(pc, nil).components[n] = &open

			reader := text.NewReader([]byte(c.Src))

			assert.Equal(t, c.State, componentParser{}.Continue(n, reader, pc))

			_, pos := reader.Position()
			assert.Equal(t, c.Advance, pos.Start)
			assert.Equal(t, c.Indent, open.indent)
			assert.Equal(t, c.Nested, open.nested)
			assert.Equal(t, c.Code, open.code)
		})
	}
}

func Test_componentParser_Close(t *testing.T) {
	t.Parallel()

	pc := parser.NewContext()
	n := &component{}

	fenceState(pc, nil).components[n] = &openComponent{}

	componentParser{}.Close(n, text.NewReader(nil), pc)
	assert.Empty(t, fenceState(pc, nil).components)
}

func Test_componentParser_CanInterruptParagraph(t *testing.T) {
	t.Parallel()

	assert.True(t, componentParser{}.CanInterruptParagraph())
}

func Test_componentParser_CanAcceptIndentedLine(t *testing.T) {
	t.Parallel()

	assert.False(t, componentParser{}.CanAcceptIndentedLine())
}

func Test_element_Kind(t *testing.T) {
	t.Parallel()

	assert.Equal(t, _kindElement, (&element{}).Kind())
}

func Test_element_Dump(t *testing.T) {
	assert.Contains(t, captureStdout(t, func() {
		(&element{name: "svg"}).Dump(nil, 0)
	}), "Name: svg")
}

func Test_element_closer(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "</svg>", (&element{name: "svg"}).closer())
}

func Test_elementParser_Trigger(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []byte{'<'}, elementParser{}.Trigger())
}

func Test_elementParser_Open(t *testing.T) {
	cc := map[string]struct {
		Deep    bool
		NoMDX   bool
		Src     string
		Element *element
		Advance int
	}{
		"Element": {
			Src:     "<svg>\n\n  <rect/>\n</svg>",
			Element: &element{name: "svg"},
			Advance: len("<svg>"),
		},
		"Element with text on its opening line": {
			Src:     "<svg>hi\n</svg>",
			Element: &element{name: "svg"},
			Advance: len("<svg>hi"),
		},
		"Element on one line": {
			Src:     "<svg>a</svg>",
			Element: &element{name: "svg", closed: true},
			Advance: len("<svg>a</svg>"),
		},
		"Element with nested opening on its opening line": {
			Src:     "<svg><svg>\n</svg>\n</svg>",
			Element: &element{name: "svg", nested: 1},
			Advance: len("<svg><svg>"),
		},
		"Element that closes after body text": {
			Src:     "<svg>\n<g/></svg>",
			Element: &element{name: "svg"},
			Advance: len("<svg>"),
		},
		"Converted HTML element stays on the HTML path": {
			Src: "<div>hi\n</div>",
		},
		"Self-closing element": {
			Src:     "<svg/>",
			Element: &element{name: "svg", closed: true},
			Advance: len("<svg/>"),
		},
		"Brackets in attributes": {
			Src:     `<svg data-x=">">` + "\n</svg>",
			Element: &element{name: "svg"},
			Advance: len(`<svg data-x=">">`),
		},
		"Self-closing element with text after it": {Src: "<br/> a"},
		"Element that never closes":               {Src: "<svg>\na"},
		"Unclosed element with a balanced pair later": {
			Src: "<svg>\n\n<svg>x</svg>\n\nAfter",
		},
		"Closing tag":         {Src: "</svg>"},
		"Uppercase component": {Src: "<Note>\na\n</Note>"},
		"Tag that never ends": {Src: `<svg title="a`},
		"Opening tag over several lines": {
			Src: "<svg\n  viewBox=\"0 0 1 1\">\n</svg>",
		},
		"Indented line":           {Src: "    <svg>\n</svg>"},
		"Element nested too deep": {Deep: true, Src: "<svg>\n</svg>"},
		"Element outside MDX":     {NoMDX: true, Src: "<svg>\n</svg>"},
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

			reader := text.NewReader([]byte(c.Src))

			n, state := elementParser{}.Open(parent, reader, pc)
			assert.Equal(t, parser.NoChildren, state)

			if c.Element == nil {
				assert.Nil(t, n)

				return
			}

			require.NotNil(t, n)

			el := n.(*element)
			assert.Equal(t, c.Element.name, el.name)
			assert.Equal(t, c.Element.closed, el.closed)
			assert.Equal(t, c.Element.nested, el.nested)

			_, pos := reader.Position()
			assert.Equal(t, c.Advance, pos.Start)
		})
	}
}

func Test_elementParser_Continue(t *testing.T) {
	cc := map[string]struct {
		Open    element
		Src     string
		State   parser.State
		Advance int
		Nested  int
	}{
		"Closed element": {
			Open:  element{name: "svg", closed: true},
			Src:   "a\n",
			State: parser.Close,
		},
		"Closing line": {
			Open:    element{name: "svg"},
			Src:     "</svg>\n",
			State:   parser.Close,
			Advance: len("</svg>"),
		},
		"Closing tag after body text": {
			Open:    element{name: "svg"},
			Src:     "<g/></svg>\n",
			State:   parser.Close,
			Advance: len("<g/></svg>"),
		},
		"Closing line of a nested element": {
			Open:    element{name: "svg", nested: 1},
			Src:     "  </svg>\n",
			State:   parser.Continue | parser.NoChildren,
			Advance: len("  </svg>"),
		},
		"Nested opening line": {
			Open:    element{name: "svg"},
			Src:     "<svg>\n",
			State:   parser.Continue | parser.NoChildren,
			Advance: len("<svg>"),
			Nested:  1,
		},
		"Two nested openings on one line": {
			Open:    element{name: "svg"},
			Src:     "<svg><svg>\n",
			State:   parser.Continue | parser.NoChildren,
			Advance: len("<svg><svg>"),
			Nested:  2,
		},
		"Nested opening after another tag": {
			Open:    element{name: "svg"},
			Src:     "<g><svg>\n",
			State:   parser.Continue | parser.NoChildren,
			Advance: len("<g><svg>"),
			Nested:  1,
		},
		"Nested self-closing line": {
			Open:    element{name: "svg", nested: 2},
			Src:     "<svg/>\n",
			State:   parser.Continue | parser.NoChildren,
			Advance: len("<svg/>"),
			Nested:  2,
		},
		"Nested element on one line": {
			Open:    element{name: "svg"},
			Src:     "<svg>a</svg>\n",
			State:   parser.Continue | parser.NoChildren,
			Advance: len("<svg>a</svg>"),
		},
		"Nested element of another name": {
			Open:    element{name: "svg"},
			Src:     "<g>\n",
			State:   parser.Continue | parser.NoChildren,
			Advance: len("<g>"),
		},
		"Blank line": {
			Open:  element{name: "svg"},
			Src:   "\n",
			State: parser.Continue | parser.NoChildren,
		},
		"Body line": {
			Open:    element{name: "svg"},
			Src:     "  <rect/>\n",
			State:   parser.Continue | parser.NoChildren,
			Advance: len("  <rect/>"),
		},
		"Closing tag inside a code fence": {
			Open:    element{name: "svg", scan: elementScan{fence: openFence{code: "```"}}},
			Src:     "</svg>\n",
			State:   parser.Continue | parser.NoChildren,
			Advance: len("</svg>"),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			n := c.Open
			reader := text.NewReader([]byte(c.Src))

			assert.Equal(t, c.State, elementParser{}.Continue(&n, reader, parser.NewContext()))

			_, pos := reader.Position()
			assert.Equal(t, c.Advance, pos.Start)
			assert.Equal(t, c.Nested, n.nested)
		})
	}
}

func Test_elementScan_scanLine(t *testing.T) {
	cc := map[string]struct {
		Line   string
		Name   string
		Depth  int
		Result int
		Closed bool
	}{
		"Nested opening": {
			Line:   "<svg>\n",
			Name:   "svg",
			Depth:  1,
			Result: 2,
		},
		"Nested opening with indent": {
			Line:   "  <svg>\n",
			Name:   "svg",
			Depth:  1,
			Result: 2,
		},
		"Two nested openings on one line": {
			Line:   "<svg><svg>\n",
			Name:   "svg",
			Depth:  1,
			Result: 3,
		},
		"Nested opening after another tag": {
			Line:   "<g><svg>\n",
			Name:   "svg",
			Depth:  1,
			Result: 2,
		},
		"Nested self-closing": {
			Line:   "<svg/>\n",
			Name:   "svg",
			Depth:  1,
			Result: 1,
		},
		"Nested element on one line": {
			Line:   "<svg>a</svg>\n",
			Name:   "svg",
			Depth:  1,
			Result: 1,
		},
		"Closing tag after body text": {
			Line:   "<g/></svg>\n",
			Name:   "svg",
			Depth:  1,
			Closed: true,
		},
		"Nested closing tag": {
			Line:   "</svg>\n",
			Name:   "svg",
			Depth:  2,
			Result: 1,
		},
		"Closing tag with spaces": {
			Line:   "</svg >\n",
			Name:   "svg",
			Depth:  1,
			Closed: true,
		},
		"Other element": {
			Line:   "<g>\n",
			Name:   "svg",
			Depth:  1,
			Result: 1,
		},
		"Text": {
			Line:   "a\n",
			Name:   "svg",
			Depth:  1,
			Result: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var scan elementScan

			depth, closed, _ := scan.scanLine([]byte(c.Line), c.Name, c.Depth, 0, nil, true, nil)
			assert.Equal(t, c.Result, depth)
			assert.Equal(t, c.Closed, closed)
		})
	}
}

func Test_elementParser_bodyWithManyUnclosedTags(t *testing.T) {
	t.Parallel()

	body := strings.Repeat("<a ", 10_000)
	result := convert([]byte("<svg>\n"+body+"\n</svg>\n\nAfter"), true)

	require.Len(t, result.Content.Content, 2)
	assert.Equal(t, []loss{{Kind: LossHTMLBlock, Line: 1}}, result.Losses)
	require.Len(t, result.Content.Content[0].Content, 1)
	assert.Equal(t, "<svg>\n"+body+"\n</svg>", result.Content.Content[0].Content[0].Text)
}

func Test_elementParser_Close(t *testing.T) {
	t.Parallel()

	elementParser{}.Close(&element{}, text.NewReader(nil), parser.NewContext())
}

func Test_elementParser_CanInterruptParagraph(t *testing.T) {
	t.Parallel()

	assert.True(t, elementParser{}.CanInterruptParagraph())
}

func Test_elementParser_CanAcceptIndentedLine(t *testing.T) {
	t.Parallel()

	assert.False(t, elementParser{}.CanAcceptIndentedLine())
}

func Test_components_Extend(t *testing.T) {
	t.Parallel()

	md := goldmark.New()
	components{}.Extend(md)

	root := md.Parser().Parse(text.NewReader([]byte("<Note>\na\n</Note>\n\na {{< param x >}}")))
	assert.Equal(t, _kindComponent, root.FirstChild().Kind())
	assert.Equal(t, _kindShortcode, root.LastChild().LastChild().Kind())
}

func Test_shortcodeParser_Trigger(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []byte{'{'}, shortcodeParser{}.Trigger())
}

func Test_shortcodeParser_Parse(t *testing.T) {
	cc := map[string]struct {
		Src     string
		Result  *component
		Advance int
	}{
		"Shortcode": {
			Src:     "{{< param \"v\" >}} rest",
			Result:  &component{name: "param", attributes: ` "v"`, shortcode: true},
			Advance: len("{{< param \"v\" >}}"),
		},
		"Closing shortcode": {
			Src:     "{{% /tab %}}",
			Result:  &component{name: "/tab", shortcode: true},
			Advance: len("{{% /tab %}}"),
		},
		"Shortcode over two lines": {
			Src:     "{{< a b=\"1\"\nc=\"2\" >}} rest",
			Result:  &component{name: "a", attributes: " b=\"1\"\nc=\"2\"", shortcode: true},
			Advance: len("{{< a b=\"1\"\nc=\"2\" >}}"),
		},
		"Template expression":          {Src: "{{ .Title }}"},
		"Shortcode with no end nearby": {Src: "{{< a " + strings.Repeat("b", _maxTagBytes) + " >}}"},
		"Escaped shortcode":            {Src: "{{</* a */>}}"},
		"Shortcode that never ends":    {Src: "{{< a"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			lines := text.NewSegments()

			offset := 0
			for line := range strings.Lines(c.Src) {
				lines.Append(text.NewSegment(offset, offset+len(line)))
				offset += len(line)
			}

			reader := text.NewBlockReader([]byte(c.Src), lines)

			n := shortcodeParser{}.Parse(nil, reader, parser.NewContext())
			if c.Result == nil {
				assert.Nil(t, n)

				return
			}

			assert.Equal(t, *c.Result, n.(*shortcode).tag)

			_, pos := reader.Position()
			assert.Equal(t, c.Advance, pos.Start)
		})
	}
}

func Test_converter_component(t *testing.T) {
	cc := map[string]struct {
		Src    string
		Result string
		Losses []loss
	}{
		"Callout component": {
			Src:    "<Warning title=\"T\">\na\n</Warning>",
			Result: `[{"type":"calloutBlock","attrs":{"icon":"mingcute:warning-fill"},"content":[{"type":"paragraph","content":[{"type":"text","text":"T","marks":[{"type":"bold"}]}]},{"type":"paragraph","content":[{"type":"text","text":"a"}]}]}]`,
			Losses: []loss{{Kind: LossCalloutTitle, Line: 1}},
		},
		"Callout with a type": {
			Src:    "<Callout type=\"Danger\">a</Callout>",
			Result: `[{"type":"calloutBlock","attrs":{"icon":"mingcute:alert-octagon-fill"},"content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]}]`,
		},
		"Callout with the default type": {
			Src:    "<Callout type=\"default\">a</Callout>",
			Result: `[{"type":"calloutBlock","attrs":{"icon":"mingcute:information-fill"},"content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]}]`,
		},
		"Tab with a value": {
			Src:    "<Tabs.Tab value=\"npm\">a</Tabs.Tab>",
			Result: `[{"type":"paragraph","content":[{"type":"text","text":"npm","marks":[{"type":"bold"}]}]},{"type":"paragraph","content":[{"type":"text","text":"a"}]}]`,
			Losses: []loss{{Kind: LossContentTab, Line: 1}},
		},
		"Hint with a type": {
			Src:    "{{< hint warning >}}\na\n{{< /hint >}}",
			Result: `[{"type":"calloutBlock","attrs":{"icon":"mingcute:warning-fill"},"content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]}]`,
		},
		"Alert with a color": {
			Src:    "{{% alert title=\"T\" color=\"danger\" %}}\na\n{{% /alert %}}",
			Result: `[{"type":"calloutBlock","attrs":{"icon":"mingcute:alert-octagon-fill"},"content":[{"type":"paragraph","content":[{"type":"text","text":"T","marks":[{"type":"bold"}]}]},{"type":"paragraph","content":[{"type":"text","text":"a"}]}]}]`,
			Losses: []loss{{Kind: LossCalloutTitle, Line: 1}},
		},
		"Callout component with a color": {
			Src:    "<Callout color=\"#FFC107\">a</Callout>",
			Result: `[{"type":"calloutBlock","attrs":{"icon":"mingcute:information-fill"},"content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]}]`,
		},
		"Note shortcode": {
			Src:    "{{< note >}}\na\n{{< /note >}}",
			Result: `[{"type":"calloutBlock","attrs":{"icon":"mingcute:information-fill"},"content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]}]`,
		},
		"Tab with a name": {
			Src:    "{{% tab name=\"Linux\" %}}\na\n{{% /tab %}}",
			Result: `[{"type":"paragraph","content":[{"type":"text","text":"Linux","marks":[{"type":"bold"}]}]},{"type":"paragraph","content":[{"type":"text","text":"a"}]}]`,
			Losses: []loss{{Kind: LossContentTab, Line: 1}},
		},
		"Details with a title argument": {
			Src:    "{{% details \"Q\" open %}}\na\n{{% /details %}}",
			Result: `[{"type":"paragraph","content":[{"type":"text","text":"Q","marks":[{"type":"bold"}]}]},{"type":"paragraph","content":[{"type":"text","text":"a"}]}]`,
			Losses: []loss{{Kind: LossDetails, Line: 1}},
		},
		"Comment": {
			Src:    "{{< comment >}}\na\n{{< /comment >}}",
			Result: `[]`,
			Losses: []loss{{Kind: LossComment, Line: 1}},
		},
		"Other shortcode": {
			Src:    "{{< card title=\"T\" link=\"/t\" >}}",
			Result: `[{"type":"paragraph","content":[{"type":"text","text":"T","marks":[{"type":"bold"},{"type":"link","attrs":{"href":"/t"}}]}]}]`,
			Losses: []loss{{Kind: LossTemplateTag, Line: 1}},
		},
		"Accordion": {
			Src:    "<Accordion title=\"Q\">\na\n</Accordion>",
			Result: `[{"type":"paragraph","content":[{"type":"text","text":"Q","marks":[{"type":"bold"}]}]},{"type":"paragraph","content":[{"type":"text","text":"a"}]}]`,
			Losses: []loss{{Kind: LossDetails, Line: 1}},
		},
		"Group": {
			Src:    "<CodeGroup>\na\n</CodeGroup>",
			Result: `[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]`,
		},
		"Steps": {
			Src: "<Steps>\n<Step title=\"Go\">\na\n</Step>\n<Step>\nb\n</Step>\nc\n</Steps>",
			Result: `[
				{"type":"paragraph","content":[{"type":"text","text":"1. Go","marks":[{"type":"bold"}]}]},
				{"type":"paragraph","content":[{"type":"text","text":"a"}]},
				{"type":"paragraph","content":[{"type":"text","text":"2.","marks":[{"type":"bold"}]}]},
				{"type":"paragraph","content":[{"type":"text","text":"b"}]},
				{"type":"paragraph","content":[{"type":"text","text":"c"}]}
			]`,
			Losses: []loss{{Kind: LossComponent, Line: 2}, {Kind: LossComponent, Line: 5}},
		},
		"Card with a link and a description": {
			Src:    "<LinkCard title=\"T\" href=\"/t\" description=\"D\" />",
			Result: `[{"type":"paragraph","content":[{"type":"text","text":"T","marks":[{"type":"bold"},{"type":"link","attrs":{"href":"/t"}}]}]},{"type":"paragraph","content":[{"type":"text","text":"D"}]}]`,
			Losses: []loss{{Kind: LossComponent, Line: 1}},
		},
		"Field": {
			Src:    "<ParamField name=\"id\">\na\n</ParamField>",
			Result: `[{"type":"paragraph","content":[{"type":"text","text":"id","marks":[{"type":"bold"}]}]},{"type":"paragraph","content":[{"type":"text","text":"a"}]}]`,
			Losses: []loss{{Kind: LossComponent, Line: 1}},
		},
		"Other component": {
			Src:    "<Snippet />",
			Result: `[]`,
			Losses: []loss{{Kind: LossComponent, Line: 1}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			conv, root := parse(c.Src)

			assert.JSONEq(t, c.Result, blocksJSON(t, orNoBlocks(conv.component(find[*component](t, root)))))
			assert.Equal(t, c.Losses, conv.losses)
		})
	}
}

func Test_converter_body(t *testing.T) {
	cc := map[string]struct {
		Src    string
		Result string
	}{
		"Component on one line": {
			Src:    "<Tabs.Tab>a </Tabs.Tab>",
			Result: `[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]`,
		},
		"Closing tag alone": {
			Src:    "<Tabs.Tab>*a* </Tabs.Tab>",
			Result: `[{"type":"paragraph","content":[{"type":"text","text":"a","marks":[{"type":"italic"}]}]}]`,
		},
		"Component over several lines": {
			Src:    "<Tabs.Tab>\na </Tabs.Tab>\n</Tabs.Tab>",
			Result: `[{"type":"paragraph","content":[{"type":"text","text":"a </Tabs.Tab>"}]}]`,
		},
		"Component ending in a list": {
			Src:    "<Tabs.Tab>- a </Tabs.Tab>",
			Result: `[{"type":"bulletList","content":[{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"a </Tabs.Tab>"}]}]}]}]`,
		},
		"Empty component": {
			Src:    "<Tabs.Tab></Tabs.Tab>",
			Result: `[]`,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			conv, root := parse(c.Src)

			assert.JSONEq(t, c.Result, blocksJSON(t, orNoBlocks(conv.body(find[*component](t, root)))))
		})
	}
}

func Test_converter_steps(t *testing.T) {
	t.Parallel()

	conv, root := parse("<Steps>\n<Step title=\"A\">\na\n</Step>\n</Steps>")

	assert.JSONEq(t, `[
		{"type":"paragraph","content":[{"type":"text","text":"1. A","marks":[{"type":"bold"}]}]},
		{"type":"paragraph","content":[{"type":"text","text":"a"}]}
	]`, blocksJSON(t, conv.steps(find[*component](t, root))))
}

func Test_converter_shortcode(t *testing.T) {
	bold := []document.Mark{{Type: _markBold}}

	cc := map[string]struct {
		Src    string
		Result []run
		Losses []loss
	}{
		"Shortcode with text": {
			Src:    "a {{< glossary_tooltip text=\"Pods\" term_id=\"pod\" >}}",
			Result: []run{{text: "Pods", marks: bold}},
		},
		"Other shortcode": {
			Src:    "a {{< param \"version\" >}}",
			Losses: []loss{{Kind: LossTemplateTag, Line: 1}},
		},
		"Closing shortcode": {Src: "a {{< /tab >}}"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			conv, root := parse(c.Src)

			assert.Equal(t, c.Result, conv.shortcode(find[*shortcode](t, root), bold))
			assert.Equal(t, c.Losses, conv.losses)
		})
	}
}

func Test_converter_titled(t *testing.T) {
	body := []document.Block{newBlock(document.BlockNodeParagraph, nil, newTextContent("a", nil))}

	cc := map[string]struct {
		Title  string
		Href   string
		Result string
	}{
		"No title": {Result: `[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]`},
		"Title": {
			Title:  "T",
			Result: `[{"type":"paragraph","content":[{"type":"text","text":"T","marks":[{"type":"bold"}]}]},{"type":"paragraph","content":[{"type":"text","text":"a"}]}]`,
		},
		"Title with an unsafe link": {
			Title:  "T",
			Href:   "javascript:x",
			Result: `[{"type":"paragraph","content":[{"type":"text","text":"T","marks":[{"type":"bold"}]}]},{"type":"paragraph","content":[{"type":"text","text":"a"}]}]`,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.JSONEq(t, c.Result, blocksJSON(t, (&converter{}).titled(c.Title, c.Href, body)))
		})
	}
}

func Test_openingTag(t *testing.T) {
	cc := map[string]struct {
		Src    string
		Result *component
		End    int
	}{
		"Component": {
			Src:    "<Note title=\"T\" />rest",
			Result: &component{name: "Note", attributes: ` title="T" `},
			End:    len("<Note title=\"T\" />"),
		},
		"Shortcode": {
			Src:    "{{< youtube id />}}rest",
			Result: &component{name: "youtube", attributes: " id", shortcode: true},
			End:    len("{{< youtube id />}}"),
		},
		"Shortcode in a folder": {
			Src:    "{{% blocks/lead %}}",
			Result: &component{name: "blocks/lead", shortcode: true},
			End:    len("{{% blocks/lead %}}"),
		},
		"Closing shortcode":         {Src: "{{< /tab >}}"},
		"Component that never ends": {Src: "<Note title=\"a"},
		"HTML element":              {Src: "<div>"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			n, end := openingTag([]byte(c.Src))
			assert.Equal(t, c.End, end)

			if c.Result == nil {
				assert.Nil(t, n)

				return
			}

			assert.Equal(t, *c.Result, *n)
		})
	}
}

func Test_openingElement(t *testing.T) {
	cc := map[string]struct {
		Src  string
		Name string
		End  int
	}{
		"Element": {
			Src:  `<svg viewBox="0 0 1 1"/>rest`,
			Name: "svg",
			End:  len(`<svg viewBox="0 0 1 1"/>`),
		},
		"Element with a hyphen": {
			Src:  "<my-element>rest",
			Name: "my-element",
			End:  len("<my-element>"),
		},
		"Closing tag":         {Src: "</svg>"},
		"Uppercase component": {Src: "<Note>"},
		"Tag that never ends": {Src: `<svg title="a`},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			name, end := openingElement([]byte(c.Src))
			assert.Equal(t, c.Name, name)
			assert.Equal(t, c.End, end)
		})
	}
}

func Test_closesItself(t *testing.T) {
	cc := map[string]struct {
		Tag    string
		Result bool
	}{
		"Self-closing component": {Tag: "<Icon />", Result: true},
		"Self-closing shortcode": {Tag: "{{< youtube id />}}", Result: true},
		"Opening component":      {Tag: "<Note title=\"a/b\">"},
		"Opening shortcode":      {Tag: "{{% tab %}}"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, closesItself([]byte(c.Tag)))
		})
	}
}

func Test_closesLine(t *testing.T) {
	cc := map[string]struct {
		Line   string
		Closer string
		Result bool
	}{
		"Component":            {Line: "a</Note>", Closer: "</Note>", Result: true},
		"Shortcode":            {Line: "a {{% /tab %}}", Closer: "{{/tab}}", Result: true},
		"Other closing tag":    {Line: "a</Tip>", Closer: "</Note>"},
		"Closing tag mid-line": {Line: "a</Note> b", Closer: "</Note>"},
		"No closing tag":       {Line: "a", Closer: "</Note>"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, closesLine(c.Line, c.Closer))
		})
	}
}

func Test_refLinks(t *testing.T) {
	cc := map[string]struct {
		Src    string
		Result string
	}{
		"Ref":                {Src: `[a]({{< ref "pods.md" >}})`, Result: `[a](<pods.md>)`},
		"Relref with a path": {Src: `[a]({{% relref path="/docs/my page" lang="en" %}})`, Result: `[a](</docs/my page>)`},
		"Anchor after it":    {Src: `[a]({{< ref "pods" >}}#init)`, Result: `[a](<pods#init>)`},
		"Other shortcode":    {Src: `[a]({{< param "repo" >}}/x)`, Result: `[a]({{< param "repo" >}}/x)`},
		"Ref outside a link": {Src: `{{< ref "pods" >}}`, Result: `{{< ref "pods" >}}`},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, refLinks(c.Src))
		})
	}
}

func Test_endsNearby(t *testing.T) {
	cc := map[string]struct {
		Src    string
		Lines  int
		Result bool
	}{
		"End on the line":         {Src: "a b */}", Lines: 1, Result: true},
		"End on a later line":     {Src: "a\nb */}", Lines: 2, Result: true},
		"End after the paragraph": {Src: "a\n\n*/}", Lines: 1},
		"End too far away":        {Src: strings.Repeat("a", _maxTagBytes) + "*/}", Lines: 1},
		"No end":                  {Src: "a\nb", Lines: 2},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			lines := text.NewSegments()
			offset := 0

			for line := range strings.Lines(c.Src) {
				if lines.Len() < c.Lines {
					lines.Append(text.NewSegment(offset, offset+len(line)))
				}

				offset += len(line)
			}

			reader := text.NewBlockReader([]byte(c.Src), lines)

			assert.Equal(t, c.Result, endsNearby(reader, "*/}", "%}}"))

			line, pos := reader.Position()
			assert.Equal(t, 0, line)
			assert.Equal(t, 0, pos.Start)
		})
	}
}

func Test_tooDeep(t *testing.T) {
	cc := map[string]struct {
		Parent ast.Node
		Result bool
	}{
		"No parent":                   {},
		"Parent at the deepest level": {Parent: nestedNode(_maxNesting)},
		"Parent below the deepest level": {
			Parent: nestedNode(_maxNesting + 1),
			Result: true,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, tooDeep(c.Parent))
		})
	}
}

func Test_sourceOffset(t *testing.T) {
	cc := map[string]struct {
		Seg    text.Segment
		Pos    int
		Result int
	}{
		"Line":             {Seg: text.NewSegment(10, 20), Pos: 2, Result: 12},
		"Line after a tab": {Seg: text.NewSegmentPadding(10, 20, 2), Pos: 2, Result: 10},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, sourceOffset(c.Seg, c.Pos))
		})
	}
}

func Test_tagEnd(t *testing.T) {
	cc := map[string]struct {
		Src    string
		Result int
		OK     bool
	}{
		"Tag":                 {Src: "<A b=\"1\">rest", Result: len("<A b=\"1\">"), OK: true},
		"Brackets in values":  {Src: "<A b='>' c=`>` d={x > 1 ? {a} : 2}>", Result: len("<A b='>' c=`>` d={x > 1 ? {a} : 2}>"), OK: true},
		"Stray closing brace": {Src: "<A }>", Result: len("<A }>"), OK: true},
		"Tag that never ends": {Src: "<A b=\">\""},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			end, ok := tagEnd([]byte(c.Src))
			assert.Equal(t, c.OK, ok)
			assert.Equal(t, c.Result, end)
		})
	}
}

func Test_lineRest(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "b", lineRest([]byte("ab\nc"), 1))
	assert.Equal(t, "c", lineRest([]byte("ab\nc"), 3))
}

// nestedNode returns the innermost of depth blockquotes, each inside the
// one before.
func nestedNode(depth int) ast.Node {
	var n ast.Node = ast.NewBlockquote()

	for range depth - 1 {
		child := ast.NewBlockquote()
		n.AppendChild(n, child)
		n = child
	}

	return n
}
