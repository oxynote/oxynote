package markdown

import (
	"strings"
	"testing"

	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

func Test_converter_htmlContent(t *testing.T) {
	cc := map[string]struct {
		Raw    string
		Result string
		OK     bool
		Losses []loss
	}{
		"README header": {
			Raw: "<p align=\"center\">\n  <a href=\"https://x.io\"><img src=\"logo.png\" alt=\"Logo\"></a>\n</p>\n<h3 align=\"center\">A tool</h3>",
			Result: `[
				{"type":"imageBlock","attrs":{"src":"logo.png","alt":"Logo"}},
				{"type":"heading","attrs":{"level":3},"content":[{"type":"text","text":"A tool"}]}
			]`,
			OK:     true,
			Losses: []loss{{Kind: LossImageInLink, Line: 4}, {Kind: LossHTMLLayout, Line: 4}},
		},
		"Text after the last element": {
			Raw:    "<b>a</b> b",
			Result: `[{"type":"paragraph","content":[{"type":"text","text":"a","marks":[{"type":"bold"}]},{"type":"text","text":" b"}]}]`,
			OK:     true,
			Losses: []loss{{Kind: LossHTMLLayout, Line: 4}},
		},
		"Comment only": {
			Raw:    "<!-- a -->",
			Result: `[]`,
			OK:     true,
			Losses: []loss{{Kind: LossHTMLComment, Line: 4}},
		},
		"Element that does not convert": {
			Raw: "<table><tr><td>a</td></tr></table>",
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			conv := &converter{}

			blocks, ok := conv.htmlContent(c.Raw, 4)
			assert.Equal(t, c.OK, ok)

			if !ok {
				return
			}

			assert.JSONEq(t, c.Result, blocksJSON(t, orNoBlocks(blocks)))
			assert.Equal(t, c.Losses, conv.losses)
		})
	}
}

func Test_htmlWalker_node(t *testing.T) {
	cc := map[string]struct {
		HTML   string
		Result string
		OK     bool
		Losses []loss
	}{
		"Text with spaces": {
			HTML:   "<span> a \n b </span>",
			Result: `[{"type":"paragraph","content":[{"type":"text","text":"a b"}]}]`,
			OK:     true,
		},
		"White space after white space": {
			HTML:   "<span>a<br>\n<br>\n<br>b</span>",
			Result: `[{"type":"paragraph","content":[{"type":"text","text":"a"}]},{"type":"paragraph","content":[{"type":"text","text":"b"}]}]`,
			OK:     true,
		},
		"Whitespace between tags": {
			HTML:   "<span><b>a</b>\n<i>b</i></span>",
			Result: `[{"type":"paragraph","content":[{"type":"text","text":"a","marks":[{"type":"bold"}]},{"type":"text","text":" "},{"type":"text","text":"b","marks":[{"type":"italic"}]}]}]`,
			OK:     true,
		},
		"Non-breaking space at the edge of text": {
			HTML:   "<span>Made with&nbsp;<b>love</b></span>",
			Result: `[{"type":"paragraph","content":[{"type":"text","text":"Made with "},{"type":"text","text":"love","marks":[{"type":"bold"}]}]}]`,
			OK:     true,
		},
		"Comment": {
			HTML:   "<span><!-- a --></span>",
			Result: `[]`,
			OK:     true,
			Losses: []loss{{Kind: LossHTMLComment, Line: 1}},
		},
		"Paragraphs": {
			HTML: "<div><p>a</p>b</div>",
			Result: `[
				{"type":"paragraph","content":[{"type":"text","text":"a"}]},
				{"type":"paragraph","content":[{"type":"text","text":"b"}]}
			]`,
			OK: true,
		},
		"Heading": {
			HTML:   "<h2>a</h2>",
			Result: `[{"type":"heading","attrs":{"level":2},"content":[{"type":"text","text":"a"}]}]`,
			OK:     true,
		},
		"Rule": {
			HTML: "<div>a<hr>b</div>",
			Result: `[
				{"type":"paragraph","content":[{"type":"text","text":"a"}]},
				{"type":"horizontalRule"},
				{"type":"paragraph","content":[{"type":"text","text":"b"}]}
			]`,
			OK: true,
		},
		"Line break": {
			HTML: "<p>a<br>b</p>",
			Result: `[
				{"type":"paragraph","content":[{"type":"text","text":"a"}]},
				{"type":"paragraph","content":[{"type":"text","text":"b"}]}
			]`,
			OK: true,
		},
		"Picture": {
			HTML:   `<picture><source srcset="dark.png"><img src="light.png"></picture>`,
			Result: `[{"type":"imageBlock","attrs":{"src":"light.png","alt":""}}]`,
			OK:     true,
		},
		"Marks": {
			HTML: `<p><strong>a</strong><em>b</em><del>c</del><kbd>d</kbd><a href="/x">e</a></p>`,
			Result: `[{"type":"paragraph","content":[
				{"type":"text","text":"a","marks":[{"type":"bold"}]},
				{"type":"text","text":"b","marks":[{"type":"italic"}]},
				{"type":"text","text":"c","marks":[{"type":"strike"}]},
				{"type":"text","text":"d","marks":[{"type":"code"}]},
				{"type":"text","text":"e","marks":[{"type":"link","attrs":{"href":"/x"}}]}
			]}]`,
			OK: true,
		},
		"List": {
			HTML:   "<div>a<ol><li>b</li></ol></div>",
			Result: `[{"type":"paragraph","content":[{"type":"text","text":"a"}]},{"type":"orderedList","attrs":{"start":1},"content":[{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"b"}]}]}]}]`,
			OK:     true,
		},
		"Element that does not convert": {
			HTML:   "<table><tr><td>a</td></tr></table>",
			Result: `[]`,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			w := &htmlWalker{c: &converter{}, line: 1, ok: true}

			w.node(parseHTMLNode(t, c.HTML), nil)
			w.flush()

			assert.Equal(t, c.OK, w.ok)
			assert.JSONEq(t, c.Result, blocksJSON(t, orNoBlocks(w.blocks)))
			assert.Equal(t, c.Losses, w.c.losses)
		})
	}
}

func Test_htmlWalker_children(t *testing.T) {
	t.Parallel()

	w := &htmlWalker{c: &converter{}, ok: true}

	w.children(parseHTMLNode(t, "<span>a<b>b</b></span>"), nil)
	assert.Equal(t, []run{{text: "a"}, {text: "b", marks: []document.Mark{{Type: _markBold}}}}, w.runs)
}

func Test_htmlWalker_list(t *testing.T) {
	cc := map[string]struct {
		HTML   string
		Result string
		OK     bool
		Losses []loss
	}{
		"Bullet list": {
			HTML:   "<ul>\n  <li>a</li>\n  <!-- b -->\n</ul>",
			Result: `[{"type":"bulletList","content":[{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]}]}]`,
			OK:     true,
			Losses: []loss{{Kind: LossHTMLComment, Line: 1}},
		},
		"Ordered list": {
			HTML:   "<ol><li>a</li></ol>",
			Result: `[{"type":"orderedList","attrs":{"start":1},"content":[{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]}]}]`,
			OK:     true,
		},
		"List with no items": {
			HTML:   "<ul>\n  <!-- a -->\n</ul>",
			Result: `[]`,
			OK:     true,
			Losses: []loss{{Kind: LossHTMLComment, Line: 1}},
		},
		"Text outside an item": {
			HTML:   "<ul>a</ul>",
			Result: `[]`,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			w := &htmlWalker{c: &converter{}, line: 1, ok: true}

			w.list(parseHTMLNode(t, c.HTML))

			assert.Equal(t, c.OK, w.ok)
			assert.JSONEq(t, c.Result, blocksJSON(t, orNoBlocks(w.blocks)))
			assert.Equal(t, c.Losses, w.c.losses)
		})
	}
}

func Test_htmlWalker_item(t *testing.T) {
	cc := map[string]struct {
		HTML   string
		Result string
		OK     bool
	}{
		"Item with a nested list": {
			HTML:   `<li><a href="#a">A</a><ul><li>b</li></ul></li>`,
			Result: `{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"A","marks":[{"type":"link","attrs":{"href":"#a"}}]}]},{"type":"bulletList","content":[{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"b"}]}]}]}]}`,
			OK:     true,
		},
		"Item with two paragraphs": {
			HTML:   "<li><p>a</p><p>b</p></li>",
			Result: `{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]},{"type":"paragraph","content":[{"type":"text","text":"b"}]}]}`,
		},
		"Item with an element that does not convert": {
			HTML:   "<li><table></table></li>",
			Result: `{"type":"listItem","content":[{"type":"paragraph"}]}`,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			w := &htmlWalker{c: &converter{}, line: 1, ok: true}

			item := w.item(parseHTMLNode(t, c.HTML))

			assert.Equal(t, c.OK, w.ok)
			assert.JSONEq(t, "["+c.Result+"]", blocksJSON(t, []document.Block{item}))
		})
	}
}

func Test_htmlWalker_lineBreak(t *testing.T) {
	cc := map[string]struct {
		Runs    []run
		Checked int
		Result  []run
	}{
		"After text":                  {Runs: []run{{text: "a"}}, Result: []run{{text: "a"}, {hard: true}}},
		"After runs looked at before": {Runs: []run{{text: "a"}, {text: ""}}, Checked: 2, Result: []run{{text: "a"}, {text: ""}}},
		"After an image":              {Runs: []run{{image: &image{}}}, Result: []run{{image: &image{}}, {hard: true}}},
		"After a break and a space":   {Runs: []run{{text: "a"}, {hard: true}, {text: " "}}, Result: []run{{text: "a"}, {hard: true}, {text: " "}}},
		"At the start":                {Runs: []run{{text: " "}}, Result: []run{{text: " "}}},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			w := &htmlWalker{runs: c.Runs, checked: c.Checked}

			w.lineBreak()
			assert.Equal(t, c.Result, w.runs)
			assert.Equal(t, len(c.Result), w.checked)
		})
	}
}

func Test_htmlWalker_flush(t *testing.T) {
	t.Parallel()

	w := &htmlWalker{c: &converter{}, runs: []run{{text: "a"}}}

	w.flush()
	assert.Nil(t, w.runs)
	assert.JSONEq(t, `[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]`, blocksJSON(t, w.blocks))
}

func Test_htmlWalker_heading(t *testing.T) {
	cc := map[string]struct {
		HTML   string
		Result string
		Losses []loss
	}{
		"Heading with an image": {
			HTML: `<h1><img src="logo.png"><br>Name</h1>`,
			Result: `[
				{"type":"imageBlock","attrs":{"src":"logo.png","alt":""}},
				{"type":"heading","attrs":{"level":1},"content":[{"type":"text","text":"Name"}]}
			]`,
		},
		"Formatted heading": {
			HTML:   "<h2>a <i>b</i></h2>",
			Result: `[{"type":"heading","attrs":{"level":2},"content":[{"type":"text","text":"a b"}]}]`,
			Losses: []loss{{Kind: LossHeadingFormatting, Line: 1}},
		},
		"Deep heading": {
			HTML:   "<h5>a</h5>",
			Result: `[{"type":"paragraph","content":[{"type":"text","text":"a","marks":[{"type":"bold"}]}]}]`,
			Losses: []loss{{Kind: LossHeadingLevel, Line: 1}},
		},
		"Empty heading": {
			HTML:   "<h1> </h1>",
			Result: `[]`,
		},
		"Heading with a line break": {
			HTML:   "<h1>a<br>b</h1>",
			Result: `[{"type":"heading","attrs":{"level":1},"content":[{"type":"text","text":"a b"}]}]`,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			w := &htmlWalker{c: &converter{}, line: 1, ok: true}

			w.heading(parseHTMLNode(t, c.HTML))
			assert.JSONEq(t, c.Result, blocksJSON(t, orNoBlocks(w.blocks)))
			assert.Equal(t, c.Losses, w.c.losses)
		})
	}
}

func Test_htmlWalker_image(t *testing.T) {
	link := []document.Mark{newLinkMark("/x", "", false)}

	cc := map[string]struct {
		HTML   string
		Marks  []document.Mark
		Result []run
		Losses []loss
	}{
		"Image": {
			HTML:   `<img src=" a.png " alt="A" title="T">`,
			Result: []run{{image: &image{src: "a.png", alt: "A", title: "T", line: 1}}},
		},
		"Image in a link": {
			HTML:   `<img src="a.png">`,
			Marks:  link,
			Result: []run{{marks: link, image: &image{src: "a.png", linked: true, line: 1}}},
		},
		"Image with an unsafe scheme": {
			HTML:   `<img src="javascript:x" alt="A">`,
			Result: []run{{text: "A"}},
			Losses: []loss{{Kind: LossUnsafeLink, Line: 1}},
		},
		"Image with no source": {
			HTML:   `<img alt="A">`,
			Result: []run{{text: "A"}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			w := &htmlWalker{c: &converter{}, line: 1}

			w.image(parseHTMLNode(t, c.HTML), c.Marks)
			assert.Equal(t, c.Result, w.runs)
			assert.Equal(t, c.Losses, w.c.losses)
		})
	}
}

func Test_htmlWalker_link(t *testing.T) {
	cc := map[string]struct {
		HTML   string
		Result []run
		Losses []loss
	}{
		"Link": {
			HTML:   `<a href="/x" title="T">a</a>`,
			Result: []run{{text: "a", marks: []document.Mark{newLinkMark("/x", "T", false)}}},
		},
		"Link with an unsafe scheme": {
			HTML:   `<a href="javascript:x">a</a>`,
			Result: []run{{text: "a"}},
			Losses: []loss{{Kind: LossUnsafeLink, Line: 1}},
		},
		"Anchor with no target": {
			HTML:   `<a name="top">a</a>`,
			Result: []run{{text: "a"}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			w := &htmlWalker{c: &converter{}, line: 1}

			w.link(parseHTMLNode(t, c.HTML), nil)
			assert.Equal(t, c.Result, w.runs)
			assert.Equal(t, c.Losses, w.c.losses)
		})
	}
}

func Test_htmlWalker_code(t *testing.T) {
	link := []document.Mark{newLinkMark("/x", "", false)}
	bold := []document.Mark{{Type: _markBold}}

	cc := map[string]struct {
		Marks  []document.Mark
		Result []run
		Losses []loss
	}{
		"Code": {
			Result: []run{{text: "a", marks: []document.Mark{{Type: _markCode}}}},
		},
		"Code in a link": {
			Marks:  link,
			Result: []run{{text: "a", marks: link}},
			Losses: []loss{{Kind: LossCodeInLink, Line: 1}},
		},
		"Code with another mark": {
			Marks:  bold,
			Result: []run{{text: "a", marks: []document.Mark{{Type: _markCode}}}},
			Losses: []loss{{Kind: LossCodeWithMark, Line: 1}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			w := &htmlWalker{c: &converter{}, line: 1}

			w.code(parseHTMLNode(t, "<code>a</code>"), c.Marks)
			assert.Equal(t, c.Result, w.runs)
			assert.Equal(t, c.Losses, w.c.losses)
		})
	}
}

func Test_htmlWalker_resolveCodeMarks(t *testing.T) {
	code := []document.Mark{{Type: _markCode}}
	link := newLinkMark("/x", "", false)

	cc := map[string]struct {
		Runs   []run
		Result []run
		Losses []loss
	}{
		"Code alone": {
			Runs:   []run{{text: "a", marks: code}, {text: "b"}},
			Result: []run{{text: "a", marks: code}, {text: "b"}},
		},
		"Link inside the code": {
			Runs:   []run{{text: "a", marks: []document.Mark{code[0], link}}},
			Result: []run{{text: "a", marks: []document.Mark{link}}},
			Losses: []loss{{Kind: LossCodeInLink, Line: 1}},
		},
		"Marks inside the code": {
			Runs:   []run{{text: "a", marks: []document.Mark{code[0], {Type: _markBold}}}, {text: "b", marks: []document.Mark{code[0], {Type: _markItalic}}}},
			Result: []run{{text: "a", marks: code}, {text: "b", marks: code}},
			Losses: []loss{{Kind: LossCodeWithMark, Line: 1}},
		},
		"Image inside the code": {
			Runs:   []run{{marks: code, image: &image{src: "i.png"}}},
			Result: []run{{marks: []document.Mark{}, image: &image{src: "i.png"}}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			w := &htmlWalker{c: &converter{}, line: 1, runs: c.Runs}

			w.resolveCodeMarks()
			assert.Equal(t, c.Result, w.runs)
			assert.Equal(t, c.Losses, w.c.losses)
		})
	}
}

func Test_attribute(t *testing.T) {
	t.Parallel()

	n := parseHTMLNode(t, `<a href=" /x ">a</a>`)

	assert.Equal(t, "/x", attribute(n, "href"))
	assert.Empty(t, attribute(n, "title"))
}

// parseHTMLNode returns the first node of an HTML fragment.
func parseHTMLNode(t *testing.T, s string) *html.Node {
	t.Helper()

	nodes, err := html.ParseFragment(strings.NewReader(s), &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body})
	require.NoError(t, err)
	require.NotEmpty(t, nodes)

	return nodes[0]
}

// orNoBlocks returns blocks, or an empty slice when there are none.
func orNoBlocks(blocks []document.Block) []document.Block {
	if blocks == nil {
		return []document.Block{}
	}

	return blocks
}
