package markdown

import (
	"cmp"
	"io"
	"os"
	"testing"

	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
)

func Test_admonition_Kind(t *testing.T) {
	t.Parallel()

	assert.Equal(t, _kindAdmonition, (&admonition{}).Kind())
}

func Test_admonition_Dump(t *testing.T) {
	assert.Contains(t, captureStdout(t, func() {
		(&admonition{marker: marker{kind: "note", title: "T"}}).Dump(nil, 0)
	}), "Kind: note")
}

func Test_indentedParser_Trigger(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []byte{'!', '?', '='}, indentedParser{}.Trigger())
}

func Test_indentedParser_Open(t *testing.T) {
	cc := map[string]struct {
		Line   string
		Result *admonition
		State  parser.State
	}{
		"Admonition with a title": {
			Line:   `!!! Note extra "My title"`,
			Result: &admonition{marker: marker{kind: "note", title: "My title"}},
			State:  parser.HasChildren,
		},
		"Folded admonition": {
			Line:   "??? tip",
			Result: &admonition{marker: marker{kind: "tip", fold: "-"}},
			State:  parser.HasChildren,
		},
		"Open foldable admonition": {
			Line:   "???+ tip",
			Result: &admonition{marker: marker{kind: "tip", fold: "+"}},
			State:  parser.HasChildren,
		},
		"Content tab": {
			Line:   `=== "Tab"`,
			Result: &admonition{marker: marker{title: "Tab"}, tab: true},
			State:  parser.HasChildren,
		},
		"Indented line": {
			Line:  "    !!! note",
			State: parser.NoChildren,
		},
		"Other line": {
			Line:  "!!! ",
			State: parser.NoChildren,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			n, state := indentedParser{}.Open(nil, text.NewReader([]byte(c.Line+"\n")), parser.NewContext())
			assert.Equal(t, c.State, state)

			if c.Result == nil {
				assert.Nil(t, n)

				return
			}

			assert.Equal(t, c.Result.marker, n.(*admonition).marker)
			assert.Equal(t, c.Result.tab, n.(*admonition).tab)
		})
	}
}

func Test_indentedParser_Continue(t *testing.T) {
	cc := map[string]struct {
		Line  string
		State parser.State
	}{
		"Blank line":     {Line: "\n", State: parser.Continue | parser.HasChildren},
		"Indented line":  {Line: "    a\n", State: parser.Continue | parser.HasChildren},
		"Outdented line": {Line: "  a\n", State: parser.Close},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			state := indentedParser{}.Continue(&admonition{}, text.NewReader([]byte(c.Line)), parser.NewContext())
			assert.Equal(t, c.State, state)
		})
	}
}

func Test_indentedParser_Close(t *testing.T) {
	t.Parallel()

	n := &admonition{}

	indentedParser{}.Close(n, text.NewReader(nil), parser.NewContext())
	assert.Equal(t, &admonition{}, n)
}

func Test_indentedParser_CanInterruptParagraph(t *testing.T) {
	t.Parallel()

	assert.True(t, indentedParser{}.CanInterruptParagraph())
}

func Test_indentedParser_CanAcceptIndentedLine(t *testing.T) {
	t.Parallel()

	assert.False(t, indentedParser{}.CanAcceptIndentedLine())
}

func Test_fencedParser_Trigger(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []byte{':', '{', '<'}, fencedParser{}.Trigger())
}

func Test_fencedParser_Open(t *testing.T) {
	cc := map[string]struct {
		Deep   bool
		Src    string
		Marker *marker
		Closer string
		Closed bool
		State  parser.State
	}{
		"Docusaurus admonition with a bracket title": {
			Src:    ":::Warning[Careful]\na\n:::",
			Marker: &marker{kind: "warning", title: "Careful"},
			Closer: ":::",
			State:  parser.HasChildren,
		},
		"Docusaurus admonition with a spaced title": {
			Src:    "::::tip  Some title \n::::",
			Marker: &marker{kind: "tip", title: "Some title"},
			Closer: "::::",
			State:  parser.HasChildren,
		},
		"GitBook hint": {
			Src:    "{% hint style='danger' %}\n{% endhint %}",
			Marker: &marker{kind: "danger"},
			Closer: _gitbookCloser,
			State:  parser.HasChildren,
		},
		"Notion callout": {
			Src:    "<aside>\na\n</aside>",
			Marker: &marker{},
			Closer: _asideCloser,
			State:  parser.HasChildren,
		},
		"Notion callout with an emoji": {
			Src:    "<aside> 💡\n\na\n</aside>",
			Marker: &marker{},
			Closer: _asideCloser,
			State:  parser.HasChildren,
		},
		"Notion callout on one line": {
			Src:    "<aside> 💡 a </aside>",
			Marker: &marker{},
			Closed: true,
			State:  parser.HasChildren,
		},
		"Notion callout that never closes": {
			Src:   "<aside> 💡\na",
			State: parser.NoChildren,
		},
		"Details": {
			Src:    "<details open><summary>Why <b>not</b></summary>\na\n</details>",
			Marker: &marker{title: "Why not"},
			Closer: _detailsCloser,
			State:  parser.HasChildren,
		},
		"Admonition that never closes": {
			Src:   ":::tip\na\n::::",
			State: parser.NoChildren,
		},
		"Indented line": {
			Src:   "    :::tip\n:::",
			State: parser.NoChildren,
		},
		"Other line": {
			Src:   "{% raw %}\n{% endhint %}",
			State: parser.NoChildren,
		},
		"Admonition nested too deep": {
			Deep:  true,
			Src:   ":::note\na\n:::",
			State: parser.NoChildren,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			pc := parser.NewContext()

			var parent ast.Node
			if c.Deep {
				parent = nestedNode(_maxNesting + 1)
			}

			n, state := fencedParser{}.Open(parent, text.NewReader([]byte(c.Src)), pc)
			assert.Equal(t, c.State, state)

			if c.Marker == nil {
				assert.Nil(t, n)

				return
			}

			assert.Equal(t, *c.Marker, n.(*admonition).marker)
			assert.Equal(t, &openFence{closer: c.Closer, closed: c.Closed}, fenceState(pc, nil).open[n])
		})
	}
}

func Test_fencedParser_Continue(t *testing.T) {
	cc := map[string]struct {
		Closer      string
		Code        string
		Nested      int
		Closed      bool
		Line        string
		State       parser.State
		After       string
		NestedAfter int
	}{
		"Admonition closed on its opening line": {
			Closed: true,
			Line:   "a\n",
			State:  parser.Close,
		},
		"Nested opening line": {
			Line:        ":::note\n",
			State:       parser.Continue | parser.HasChildren,
			NestedAfter: 1,
		},
		"Nested Notion callout on one line": {
			Closer: _asideCloser,
			Line:   "<aside> a </aside>\n",
			State:  parser.Continue | parser.HasChildren,
		},
		"Closing line of a nested admonition": {
			Nested: 1,
			Line:   ":::\n",
			State:  parser.Continue | parser.HasChildren,
		},
		"Opening line that waits for another closer": {
			Line:  "::::note\n",
			State: parser.Continue | parser.HasChildren,
		},
		"Body line": {
			Line:  "a\n",
			State: parser.Continue | parser.HasChildren,
		},
		"Closing line": {
			Line:  " ::: \n",
			State: parser.Close,
		},
		"Longer fence": {
			Line:  "::::\n",
			State: parser.Continue | parser.HasChildren,
		},
		"Code fence opens": {
			Line:  "```go\n",
			State: parser.Continue | parser.HasChildren,
			After: "```",
		},
		"Closing line inside code": {
			Code:  "```",
			Line:  ":::\n",
			State: parser.Continue | parser.HasChildren,
			After: "```",
		},
		"Other code fence inside code": {
			Code:  "````",
			Line:  "~~~\n",
			State: parser.Continue | parser.HasChildren,
			After: "````",
		},
		"Shorter code fence inside code": {
			Code:  "````",
			Line:  "```\n",
			State: parser.Continue | parser.HasChildren,
			After: "````",
		},
		"Code fence closes": {
			Code:  "```",
			Line:  "````\n",
			State: parser.Continue | parser.HasChildren,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			pc := parser.NewContext()
			n := &admonition{}

			fenceState(pc, nil).open[n] = &openFence{closer: cmp.Or(c.Closer, ":::"), code: c.Code, nested: c.Nested, closed: c.Closed}

			assert.Equal(t, c.State, fencedParser{}.Continue(n, text.NewReader([]byte(c.Line)), pc))
			assert.Equal(t, c.After, fenceState(pc, nil).open[n].code)
			assert.Equal(t, c.NestedAfter, fenceState(pc, nil).open[n].nested)
		})
	}
}

func Test_fencedParser_Close(t *testing.T) {
	t.Parallel()

	pc := parser.NewContext()
	n := &admonition{}

	fenceState(pc, nil).open[n] = &openFence{closer: ":::"}

	fencedParser{}.Close(n, text.NewReader(nil), pc)
	assert.Empty(t, fenceState(pc, nil).open)
}

func Test_fencedParser_CanInterruptParagraph(t *testing.T) {
	t.Parallel()

	assert.True(t, fencedParser{}.CanInterruptParagraph())
}

func Test_fencedParser_CanAcceptIndentedLine(t *testing.T) {
	t.Parallel()

	assert.False(t, fencedParser{}.CanAcceptIndentedLine())
}

func Test_openFence_passCodeFence(t *testing.T) {
	cc := map[string]struct {
		Code   string
		Line   string
		Result bool
		After  string
	}{
		"Text line":                 {Line: "a\n", Result: false},
		"Code fence opens":          {Line: "```go\n", Result: true, After: "```"},
		"Indented code fence opens": {Line: "   ~~~\n", Result: true, After: "~~~"},
		"Code fence closes":         {Code: "```", Line: "````\n", Result: true},
		"Fence with info in code":   {Code: "```", Line: "```js\n", Result: true, After: "```"},
		"Shorter fence inside code": {Code: "````", Line: "```\n", Result: true, After: "````"},
		"Other fence inside code":   {Code: "```", Line: "~~~\n", Result: true, After: "```"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			o := &openFence{code: c.Code}

			assert.Equal(t, c.Result, o.passCodeFence(c.Line))
			assert.Equal(t, c.After, o.code)
		})
	}
}

func Test_openerOf(t *testing.T) {
	cc := map[string]struct {
		Line       string
		Admonition *admonition
		Closer     string
	}{
		"Docusaurus admonition": {Line: ":::tip[T]\n", Admonition: &admonition{marker: marker{kind: "tip", title: "T"}}, Closer: ":::"},
		"GitBook hint":          {Line: "{% hint style=\"info\" %}", Admonition: &admonition{marker: marker{kind: "info"}}, Closer: _gitbookCloser},
		"Notion callout":        {Line: "<aside>\n", Admonition: &admonition{aside: true}, Closer: _asideCloser},
		"Component":             {Line: "<Aside>\n"},
		"Details":               {Line: "<details>", Admonition: &admonition{details: true}, Closer: _detailsCloser},
		"Details with a summary": {
			Line:       "<details><summary>A &amp; B</summary>",
			Admonition: &admonition{marker: marker{title: "A & B"}, details: true},
			Closer:     _detailsCloser,
		},
		"Notion callout on one line": {Line: "<aside> 💡 a </aside>", Admonition: &admonition{aside: true}},
		"Text":                       {Line: "a"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			n, closer := openerOf(c.Line)
			assert.Equal(t, c.Admonition, n)
			assert.Equal(t, c.Closer, closer)
		})
	}
}

func Test_callouts_Extend(t *testing.T) {
	t.Parallel()

	md := goldmark.New()
	callouts{}.Extend(md)

	root := md.Parser().Parse(text.NewReader([]byte("!!! note\n    a")))
	assert.Equal(t, _kindAdmonition, root.FirstChild().Kind())
}

func Test_converter_admonition(t *testing.T) {
	cc := map[string]struct {
		Src    string
		Result string
		Losses []loss
	}{
		"Admonition": {
			Src:    "\n!!! bug\n    a",
			Result: `[{"type":"calloutBlock","attrs":{"icon":"mingcute:bug-fill"},"content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]}]`,
		},
		"Content tab": {
			Src: "\n=== \"T\"\n    a",
			Result: `[
				{"type":"paragraph","content":[{"type":"text","text":"T","marks":[{"type":"bold"}]}]},
				{"type":"paragraph","content":[{"type":"text","text":"a"}]}
			]`,
			Losses: []loss{{Kind: LossContentTab, Line: 2}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			conv, root := parse(c.Src)

			assert.JSONEq(t, c.Result, blocksJSON(t, conv.admonition(find[*admonition](t, root))))
			assert.Equal(t, c.Losses, conv.losses)
		})
	}
}

func Test_converter_details(t *testing.T) {
	cc := map[string]struct {
		Src    string
		Result string
		Losses []loss
	}{
		"Summary on the opening line": {
			Src: "<details><summary>T</summary>\n\na\n</details>",
			Result: `[
				{"type":"paragraph","content":[{"type":"text","text":"T","marks":[{"type":"bold"}]}]},
				{"type":"paragraph","content":[{"type":"text","text":"a"}]}
			]`,
			Losses: []loss{{Kind: LossDetails, Line: 1}},
		},
		"Summary on its own line": {
			Src: "<details>\n<summary>\n<b>T</b>\n</summary>\n\na\n</details>",
			Result: `[
				{"type":"paragraph","content":[{"type":"text","text":"T","marks":[{"type":"bold"}]}]},
				{"type":"paragraph","content":[{"type":"text","text":"a"}]}
			]`,
			Losses: []loss{{Kind: LossDetails, Line: 1}},
		},
		"No summary": {
			Src:    "<details>\n\na\n</details>",
			Result: `[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]`,
			Losses: []loss{{Kind: LossDetails, Line: 1}},
		},
		"Nested details": {
			Src: "<details>\n\n<details>\n\na\n</details>\n\nb\n</details>",
			Result: `[
				{"type":"paragraph","content":[{"type":"text","text":"a"}]},
				{"type":"paragraph","content":[{"type":"text","text":"b"}]}
			]`,
			Losses: []loss{{Kind: LossDetails, Line: 1}, {Kind: LossDetails, Line: 3}},
		},
		"Summary followed by HTML": {
			Src:    "<details>\n  <summary>T</summary>\n  <ul><li>a</li></ul>\n</details>",
			Result: `[{"type":"paragraph","content":[{"type":"text","text":"T","marks":[{"type":"bold"}]}]},{"type":"bulletList","content":[{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]}]}]`,
			Losses: []loss{{Kind: LossDetails, Line: 1}, {Kind: LossHTMLLayout, Line: 2}},
		},
		"Summary followed by text": {
			Src:    "<details>\n<summary>T</summary>\nBecause.\n</details>",
			Result: `[{"type":"paragraph","content":[{"type":"text","text":"T","marks":[{"type":"bold"}]}]},{"type":"paragraph","content":[{"type":"text","text":"Because."}]}]`,
			Losses: []loss{{Kind: LossDetails, Line: 1}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			conv, root := parse(c.Src)

			assert.JSONEq(t, c.Result, blocksJSON(t, conv.details(find[*admonition](t, root))))
			assert.Equal(t, c.Losses, conv.losses)
		})
	}
}

func Test_converter_aside(t *testing.T) {
	cc := map[string]struct {
		Src    string
		Result string
	}{
		"Emoji after the tag": {
			Src:    "<aside> 💡\n\nRead this.\n\n</aside>",
			Result: `[{"type":"calloutBlock","attrs":{"icon":"mingcute:bulb-fill"},"content":[{"type":"paragraph","content":[{"type":"text","text":"Read this."}]}]}]`,
		},
		"Callout on one line": {
			Src:    "<aside> 💡 Read **this**. </aside>",
			Result: `[{"type":"calloutBlock","attrs":{"icon":"mingcute:bulb-fill"},"content":[{"type":"paragraph","content":[{"type":"text","text":"Read "},{"type":"text","text":"this","marks":[{"type":"bold"}]},{"type":"text","text":"."}]}]}]`,
		},
		"Emoji with a type": {
			Src:    "<aside>\n💡 Read this.\n\n</aside>",
			Result: `[{"type":"calloutBlock","attrs":{"icon":"mingcute:bulb-fill"},"content":[{"type":"paragraph","content":[{"type":"text","text":"Read this."}]}]}]`,
		},
		"Emoji with a variation selector": {
			Src:    "<aside>\n⚠️ Careful.\n</aside>",
			Result: `[{"type":"calloutBlock","attrs":{"icon":"mingcute:warning-fill"},"content":[{"type":"paragraph","content":[{"type":"text","text":"Careful."}]}]}]`,
		},
		"Emoji on a line of its own": {
			Src:    "<aside>\n💡\n\nRead this.\n</aside>",
			Result: `[{"type":"calloutBlock","attrs":{"icon":"mingcute:bulb-fill"},"content":[{"type":"paragraph","content":[{"type":"text","text":"Read this."}]}]}]`,
		},
		"Emoji before formatted text": {
			Src:    "<aside>\n💡**Bold**\n</aside>",
			Result: `[{"type":"calloutBlock","attrs":{"icon":"mingcute:bulb-fill"},"content":[{"type":"paragraph","content":[{"type":"text","text":"Bold","marks":[{"type":"bold"}]}]}]}]`,
		},
		"Emoji with no type": {
			Src:    "<aside>\n🦊 Fox.\n</aside>",
			Result: `[{"type":"calloutBlock","attrs":{"icon":"mingcute:information-fill"},"content":[{"type":"paragraph","content":[{"type":"text","text":"🦊 Fox."}]}]}]`,
		},
		"Empty callout": {
			Src:    "<aside>\n</aside>",
			Result: `[{"type":"calloutBlock","attrs":{"icon":"mingcute:information-fill"},"content":[{"type":"paragraph"}]}]`,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			conv, root := parse(c.Src)

			assert.JSONEq(t, c.Result, blocksJSON(t, conv.aside(find[*admonition](t, root))))
			assert.Empty(t, conv.losses)
		})
	}
}

func Test_htmlText(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "Why <not> & B", htmlText(" Why <b>&lt;not&gt;</b> &amp; B "))
}

func Test_converter_callout(t *testing.T) {
	paragraph := newBlock(document.BlockNodeParagraph, nil, newTextContent("a", nil))
	code := newCodeBlock(document.BlockNodeCodeBlock, nil, "x")

	cc := map[string]struct {
		Kind   string
		Title  string
		Fold   string
		Body   []document.Block
		Result string
		Losses []loss
	}{
		"Empty callout": {
			Kind:   "note",
			Result: `[{"type":"calloutBlock","attrs":{"icon":"mingcute:information-fill"},"content":[{"type":"paragraph"}]}]`,
		},
		"Folded callout with a title": {
			Kind:  "summary",
			Title: "T",
			Fold:  "-",
			Body:  []document.Block{paragraph},
			Result: `[{"type":"calloutBlock","attrs":{"icon":"mingcute:notebook-fill"},"content":[
				{"type":"paragraph","content":[{"type":"text","text":"T","marks":[{"type":"bold"}]}]},
				{"type":"paragraph","content":[{"type":"text","text":"a"}]}
			]}]`,
			Losses: []loss{
				{Kind: LossCalloutFold, Line: 4},
				{Kind: LossCalloutTitle, Line: 4},
			},
		},
		"Unknown type": {
			Kind:   "aside",
			Body:   []document.Block{paragraph},
			Result: `[{"type":"calloutBlock","attrs":{"icon":"lucide:text"},"content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]}]`,
			Losses: []loss{{Kind: LossCalloutType, Line: 4}},
		},
		"Body the callout cannot hold": {
			Kind: "warning",
			Body: []document.Block{paragraph, code},
			Result: `[{"type":"blockquote","content":[
				{"type":"paragraph","content":[{"type":"text","text":"Warning","marks":[{"type":"bold"}]}]},
				{"type":"paragraph","content":[{"type":"text","text":"a"}]},
				{"type":"codeBlock","attrs":{"language":null},"content":[{"type":"text","text":"x"}]}
			]}]`,
			Losses: []loss{{Kind: LossCalloutContent, Line: 4}},
		},
		"Body the callout cannot hold, of a type that starts with a non-ASCII letter": {
			Kind: "önemli",
			Body: []document.Block{code},
			Result: `[{"type":"blockquote","content":[
				{"type":"paragraph","content":[{"type":"text","text":"Önemli","marks":[{"type":"bold"}]}]},
				{"type":"codeBlock","attrs":{"language":null},"content":[{"type":"text","text":"x"}]}
			]}]`,
			Losses: []loss{{Kind: LossCalloutType, Line: 4}, {Kind: LossCalloutContent, Line: 4}},
		},
		"Titled body the callout cannot hold": {
			Kind:  "tip",
			Title: "T",
			Body:  []document.Block{code},
			Result: `[{"type":"blockquote","content":[
				{"type":"paragraph","content":[{"type":"text","text":"T","marks":[{"type":"bold"}]}]},
				{"type":"codeBlock","attrs":{"language":null},"content":[{"type":"text","text":"x"}]}
			]}]`,
			Losses: []loss{
				{Kind: LossCalloutTitle, Line: 4},
				{Kind: LossCalloutContent, Line: 4},
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			conv := &converter{}

			assert.JSONEq(t, c.Result, blocksJSON(t, conv.callout(c.Kind, newTextContent(c.Title, nil), c.Fold, 4, c.Body)))
			assert.Equal(t, c.Losses, conv.losses)
		})
	}
}

func Test_alertMarker(t *testing.T) {
	rest := []run{{text: "body"}}

	cc := map[string]struct {
		Runs   []run
		Marker marker
		Title  []run
		Rest   []run
		OK     bool
	}{
		"GitHub alert": {
			Runs:   append([]run{{text: "[!NOTE]"}, {soft: true}}, rest...),
			Marker: marker{kind: "note"},
			Rest:   rest,
			OK:     true,
		},
		"Obsidian callout with a fold and a title": {
			Runs:   []run{{text: " [!faq]+ "}, {text: "Why?"}},
			Marker: marker{kind: "faq", fold: "+"},
			Title:  []run{{text: " "}, {text: "Why?"}},
			OK:     true,
		},
		"Marker followed by a hard break": {
			Runs:   append([]run{{text: "[!tip]"}, {hard: true}}, rest...),
			Marker: marker{kind: "tip"},
			Rest:   rest,
			OK:     true,
		},
		"Formatted marker": {
			Runs: []run{{text: "[!NOTE]", marks: []document.Mark{{Type: _markBold}}}},
		},
		"Formatted title": {
			Runs:   []run{{text: " [!tip] Use "}, {text: "--force", marks: []document.Mark{{Type: _markCode}}}},
			Marker: marker{kind: "tip"},
			Title:  []run{{text: " Use "}, {text: "--force", marks: []document.Mark{{Type: _markCode}}}},
			OK:     true,
		},
		"Image on the first line": {
			Runs: []run{{image: &image{src: "a.png"}}},
		},
		"Plain first line": {
			Runs: []run{{text: "[note]"}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			m, title, r, ok := alertMarker(c.Runs)
			assert.Equal(t, c.OK, ok)
			assert.Equal(t, c.Marker, m)
			assert.Equal(t, c.Title, title)
			assert.Equal(t, c.Rest, r)
		})
	}
}

func Test_newBoldParagraph(t *testing.T) {
	t.Parallel()

	assert.JSONEq(t, `[{"type":"paragraph","content":[{"type":"text","text":"a","marks":[{"type":"bold"}]}]}]`, blocksJSON(t, []document.Block{newBoldParagraph("a")}))
}

func Test_withBold(t *testing.T) {
	t.Parallel()

	code := []document.Mark{{Type: _markCode}}
	nodes := []document.Block{{Type: document.BlockNodeText, Text: "a"}, {Type: document.BlockNodeText, Text: "b", Marks: code}}

	assert.JSONEq(t, `[
		{"type":"text","text":"a","marks":[{"type":"bold"}]},
		{"type":"text","text":"b","marks":[{"type":"code"}]}
	]`, blocksJSON(t, withBold(nodes)))
}

func Test_fenceState(t *testing.T) {
	t.Parallel()

	pc := parser.NewContext()

	state := fenceState(pc, []byte(":::tip\n:::\n{% endhint %}\n  :::  \n::::\n> > :::"))
	assert.Equal(t, map[string][]int{":::": {7, 25, 38}, _gitbookCloser: {11}, "::::": {33}}, state.closers)
	assert.Empty(t, state.open)
	assert.Same(t, state, fenceState(pc, nil))
}

func Test_fences_closedAfter(t *testing.T) {
	f := &fences{closers: map[string][]int{":::": {5, 20}}}

	cc := map[string]struct {
		Closer string
		Offset int
		Result bool
	}{
		"Closer after the offset":       {Closer: ":::", Offset: 0, Result: true},
		"Closer right after the offset": {Closer: ":::", Offset: 5, Result: true},
		"No closer after the offset":    {Closer: ":::", Offset: 20, Result: false},
		"Closer of another length":      {Closer: "::::", Offset: 0, Result: false},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, f.closedAfter(c.Closer, c.Offset))
		})
	}
}

func Test_closerOf(t *testing.T) {
	cc := map[string]struct {
		Line   string
		Result string
	}{
		"Docusaurus closing line": {Line: " :::: \n", Result: "::::"},
		"GitBook closing line":    {Line: "{%endhint%}", Result: _gitbookCloser},
		"Notion closing line":     {Line: " </aside>\n", Result: _asideCloser},
		"Component closing line":  {Line: "</Tabs.Tab>", Result: "</Tabs.Tab>"},
		"Shortcode closing line":  {Line: "{{% /tab %}}\n", Result: "{{/tab}}"},
		"Details closing line":    {Line: "</details>", Result: _detailsCloser},
		"Comment line":            {Line: "%%\n", Result: "%%"},
		"Too few colons":          {Line: "::"},
		"Opening line":            {Line: ":::tip"},
		"Text":                    {Line: "a"},
		"Lowercase closing line":  {Line: "</svg>", Result: "</svg>"},
		"Indented lowercase line": {Line: "  </div>\n", Result: "</div>"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, closerOf(c.Line))
		})
	}
}

// captureStdout returns what fn writes to os.Stdout.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()

	r, w, err := os.Pipe()
	require.NoError(t, err)

	t.Cleanup(func() { assert.NoError(t, r.Close()) })

	stdout := os.Stdout
	os.Stdout = w

	fn()

	os.Stdout = stdout

	require.NoError(t, w.Close())

	out, err := io.ReadAll(r)
	require.NoError(t, err)

	return string(out)
}
