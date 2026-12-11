package markdown

import (
	"testing"

	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/stretchr/testify/assert"
	"github.com/yuin/goldmark/ast"
)

func Test_converter_inlines(t *testing.T) {
	bold := []document.Mark{{Type: _markBold}}

	cc := map[string]struct {
		Src    string
		Result []run
	}{
		"Marks": {
			Src: "a *b*",
			Result: []run{
				{text: "a ", marks: bold},
				{text: "b", marks: []document.Mark{{Type: _markBold}, {Type: _markItalic}}},
			},
		},
		"Tag dropped between spaces": {
			Src:    "a <kbd> b",
			Result: []run{{text: "a", marks: bold}, {text: " b", marks: bold}},
		},
		"Tag dropped after a space": {
			Src:    "a <kbd>b",
			Result: []run{{text: "a ", marks: bold}, {text: "b", marks: bold}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			conv, root := parse(c.Src)

			assert.Equal(t, c.Result, conv.inlines(root.FirstChild(), bold))
		})
	}
}

func Test_image_remote(t *testing.T) {
	cc := map[string]struct {
		Src    string
		Result bool
	}{
		"Path":                      {Src: "img/a.png"},
		"Address":                   {Src: "https://x.test/a.png", Result: true},
		"Address with no scheme":    {Src: "//x.test/a.png", Result: true},
		"Path from the import root": {Src: "/img/a.png"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, (&image{src: c.Src}).remote())
		})
	}
}

func Test_converter_inline(t *testing.T) {
	link := func(href string, wikilink bool) document.Mark {
		return newLinkMark(href, "", wikilink)
	}

	cc := map[string]struct {
		Src    string
		Result []run
		Losses []loss
	}{
		"Text with a soft break": {
			Src:    "a\nb",
			Result: []run{{text: "a"}, {soft: true}, {text: "b"}},
		},
		"Text with a hard break": {
			Src:    "a\\\nb",
			Result: []run{{text: "a"}, {hard: true}, {text: "b"}},
		},
		"Strong, emphasis and strikethrough": {
			Src: "**a** _b_ ~~c~~",
			Result: []run{
				{text: "a", marks: []document.Mark{{Type: _markBold}}},
				{text: " "},
				{text: "b", marks: []document.Mark{{Type: _markItalic}}},
				{text: " "},
				{text: "c", marks: []document.Mark{{Type: _markStrike}}},
			},
		},
		"Link with a title": {
			Src:    `[a](u "T")`,
			Result: []run{{text: "a", marks: []document.Mark{newLinkMark("u", "T", false)}}},
		},
		"Unsafe link": {
			Src:    "[a](data:text/html,x)",
			Result: []run{{text: "a"}},
			Losses: []loss{{Kind: LossUnsafeLink, Line: 1}},
		},
		"URL autolink": {
			Src:    "<https://x.io>",
			Result: []run{{text: "https://x.io", marks: []document.Mark{link("https://x.io", false)}}},
		},
		"Email autolink": {
			Src:    "<a@b.c>",
			Result: []run{{text: "a@b.c", marks: []document.Mark{link("mailto:a@b.c", false)}}},
		},
		"Unsafe autolink": {
			Src:    "<vbscript:x>",
			Result: []run{{text: "vbscript:x"}},
			Losses: []loss{{Kind: LossUnsafeLink, Line: 1}},
		},
		"Image inside a link": {
			Src: `[![a *b*](i.png "T")](u)`,
			Result: []run{{
				marks: []document.Mark{link("u", false)},
				image: &image{src: "i.png", alt: "a b", title: "T", linked: true, line: 1},
			}},
		},
		"Image embed": {
			Src:    "![[i.png]]",
			Result: []run{{image: &image{src: "i.png", wikilink: true, line: 1}}},
		},
		"Wikilink": {
			Src:    "[[Page|label]]",
			Result: []run{{text: "label", marks: []document.Mark{link("Page", true)}}},
		},
		"Footnote reference": {
			Src:    "a[^1]\n\n[^1]: n",
			Result: []run{{text: "a"}, {text: "[1]"}},
			Losses: []loss{{Kind: LossFootnote, Line: 1}},
		},
		"Task check box": {
			Src:    "- [ ] a",
			Result: []run{{text: "a"}},
		},
		"Obsidian comment": {
			Src:    "a %%b%%",
			Result: []run{{text: "a "}},
			Losses: []loss{{Kind: LossComment, Line: 1}},
		},
		"Obsidian highlight": {
			Src:    "a ==b== c",
			Result: []run{{text: "a "}, {text: "==b=="}, {text: " c"}},
			Losses: []loss{{Kind: LossHighlight, Line: 1}},
		},
		"MDX comment in Markdown": {
			Src:    "a {/* b\nc */}",
			Result: []run{{text: "a "}, {text: "{/* b c */}"}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			conv, root := parse(c.Src)

			parent := root.FirstChild()
			for parent.Kind() != ast.KindParagraph && parent.Kind() != ast.KindTextBlock {
				parent = parent.FirstChild()
			}

			var runs []run

			for n := parent.FirstChild(); n != nil; n = n.NextSibling() {
				runs = append(runs, conv.inline(n, nil)...)
			}

			assert.Equal(t, c.Result, runs)
			assert.Equal(t, c.Losses, conv.losses)
		})
	}
}

func Test_converter_text(t *testing.T) {
	bold := []document.Mark{{Type: _markBold}}

	cc := map[string]struct {
		Src    string
		Result []run
	}{
		"Backslash escape": {Src: `a\*b`, Result: []run{{text: "a*b", marks: bold}}},
		"Entity":           {Src: "&amp;", Result: []run{{text: "&", marks: bold}}},
		"Soft line break":  {Src: "a\nb", Result: []run{{text: "a", marks: bold}, {soft: true, marks: bold}}},
		"Hard line break":  {Src: "a\\\nb", Result: []run{{text: "a", marks: bold}, {hard: true}}},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			conv, root := parse(c.Src)

			assert.Equal(t, c.Result, conv.text(find[*ast.Text](t, root), bold))
		})
	}
}

func Test_converter_link(t *testing.T) {
	bold := []document.Mark{{Type: _markBold}}

	cc := map[string]struct {
		Src    string
		Result []run
		Losses []loss
	}{
		"Link": {
			Src:    `[a](<my%20file.md> "T")`,
			Result: []run{{text: "a", marks: []document.Mark{{Type: _markBold}, newLinkMark("my%20file.md", "T", false)}}},
		},
		"Link with an unsafe scheme": {
			Src:    "[a](<java&#9;script:x>)",
			Result: []run{{text: "a", marks: bold}},
			Losses: []loss{{Kind: LossUnsafeLink, Line: 1}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			conv, root := parse(c.Src)

			assert.Equal(t, c.Result, conv.link(find[*ast.Link](t, root), bold))
			assert.Equal(t, c.Losses, conv.losses)
		})
	}
}

func Test_converter_autoLink(t *testing.T) {
	cc := map[string]struct {
		Src    string
		Result run
		Losses []loss
	}{
		"URL":           {Src: "<https://x.io>", Result: run{text: "https://x.io", marks: []document.Mark{newLinkMark("https://x.io", "", false)}}},
		"Bare URL":      {Src: "see www.x.io", Result: run{text: "www.x.io", marks: []document.Mark{newLinkMark("http://www.x.io", "", false)}}},
		"Email":         {Src: "<a@b.c>", Result: run{text: "a@b.c", marks: []document.Mark{newLinkMark("mailto:a@b.c", "", false)}}},
		"Unsafe scheme": {Src: "<javascript:x>", Result: run{text: "javascript:x"}, Losses: []loss{{Kind: LossUnsafeLink, Line: 1}}},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			conv, root := parse(c.Src)

			assert.Equal(t, c.Result, conv.autoLink(find[*ast.AutoLink](t, root), nil))
			assert.Equal(t, c.Losses, conv.losses)
		})
	}
}

func Test_converter_image(t *testing.T) {
	cc := map[string]struct {
		Src    string
		Marks  []document.Mark
		Result run
		Losses []loss
	}{
		"Image": {
			Src:    "\n![a *b*](i.png \"T\")",
			Result: run{image: &image{src: "i.png", alt: "a b", title: "T", line: 2}},
		},
		"Image with an unsafe scheme": {
			Src:    "![a](vbscript:x)",
			Result: run{text: "a"},
			Losses: []loss{{Kind: LossUnsafeLink, Line: 1}},
		},
		"Image inside a link": {
			Src:    "![a](i.png)",
			Marks:  []document.Mark{newLinkMark("u", "", false)},
			Result: run{marks: []document.Mark{newLinkMark("u", "", false)}, image: &image{src: "i.png", alt: "a", linked: true, line: 1}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			conv, root := parse(c.Src)

			assert.Equal(t, c.Result, conv.image(find[*ast.Image](t, root), c.Marks))
			assert.Equal(t, c.Losses, conv.losses)
		})
	}
}

func Test_converter_wikilink(t *testing.T) {
	bold := []document.Mark{{Type: _markBold}}

	cc := map[string]struct {
		Src    string
		Result run
		Losses []loss
	}{
		"Link": {
			Src:    "[[Page|label]]",
			Result: run{text: "label", marks: []document.Mark{{Type: _markBold}, newLinkMark("Page", "", true)}},
		},
		"Embed of a note": {
			Src:    "![[Note]]",
			Result: run{text: "Note", marks: []document.Mark{{Type: _markBold}, newLinkMark("Note", "", true)}},
		},
		"Embed of an image": {
			Src:    "![[i.png|A diagram]]",
			Result: run{marks: bold, image: &image{src: "i.png", alt: "A diagram", wikilink: true, line: 1}},
		},
		"Target with an unsafe scheme": {
			Src:    "[[javascript:alert(1)|x]]",
			Result: run{text: "x", marks: bold},
			Losses: []loss{{Kind: LossUnsafeLink, Line: 1}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			conv, root := parse(c.Src)

			assert.Equal(t, c.Result, conv.wikilink(find[*wikilink](t, root), bold))
			assert.Equal(t, c.Losses, conv.losses)
		})
	}
}

func Test_converter_codeSpan(t *testing.T) {
	cc := map[string]struct {
		Marks  []document.Mark
		Result run
		Losses []loss
	}{
		"Plain code": {
			Result: run{text: "x", marks: []document.Mark{{Type: _markCode}}},
		},
		"Code inside a link": {
			Marks:  []document.Mark{newLinkMark("u", "", false)},
			Result: run{text: "x", marks: []document.Mark{newLinkMark("u", "", false)}},
			Losses: []loss{{Kind: LossCodeInLink, Line: 1}},
		},
		"Code inside bold": {
			Marks:  []document.Mark{{Type: _markBold}},
			Result: run{text: "x", marks: []document.Mark{{Type: _markCode}}},
			Losses: []loss{{Kind: LossCodeWithMark, Line: 1}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			conv, root := parse("`x`")

			assert.Equal(t, c.Result, conv.codeSpan(find[*ast.CodeSpan](t, root), c.Marks))
			assert.Equal(t, c.Losses, conv.losses)
		})
	}
}

func Test_converter_rawHTML(t *testing.T) {
	bold := []document.Mark{{Type: _markBold}}

	cc := map[string]struct {
		Src    string
		MDX    bool
		Result []run
		Losses []loss
	}{
		"Component tag in MDX":         {Src: "a <Icon icon=\"x\" />", MDX: true, Losses: []loss{{Kind: LossComponent, Line: 1}}},
		"Closing component tag in MDX": {Src: "a </Tooltip>", MDX: true},
		"Closing component tag":        {Src: "a </Note>"},
		"Line break":                   {Src: "a <BR/>", Result: []run{{hard: true}}},
		"Comment":                      {Src: "a <!-- c -->", Losses: []loss{{Kind: LossHTMLComment, Line: 1}}},
		"HTML element":                 {Src: "a <kbd>", Losses: []loss{{Kind: LossInlineHTML, Line: 1}}},
		"Closing HTML element":         {Src: "a </kbd>"},
		"Other tag":                    {Src: "a <Foo bar>", Result: []run{{text: "<Foo bar>", marks: bold}}},
		"Processing directive":         {Src: "a <?php x ?>", Result: []run{{text: "<?php x ?>", marks: bold}}},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			conv, root := parse(c.Src)
			conv.mdx = c.MDX

			assert.Equal(t, c.Result, conv.rawHTML(find[*ast.RawHTML](t, root), bold))
			assert.Equal(t, c.Losses, conv.losses)
		})
	}
}

func Test_converter_paragraphs(t *testing.T) {
	cc := map[string]struct {
		Runs   []run
		Result string
	}{
		"One line": {
			Runs:   []run{{text: "a"}, {soft: true}, {text: "b"}},
			Result: `[{"type":"paragraph","content":[{"type":"text","text":"a b"}]}]`,
		},
		"Hard breaks between text and an image": {
			Runs: []run{{text: "a"}, {hard: true}, {image: &image{src: "i.png"}}, {hard: true}, {text: " "}},
			Result: `[
				{"type":"paragraph","content":[{"type":"text","text":"a"}]},
				{"type":"imageBlock","attrs":{"src":"i.png","alt":""}}
			]`,
		},
		"Hard breaks in a row": {
			Runs: []run{{text: "a"}, {hard: true}, {hard: true}, {text: "b"}},
			Result: `[
				{"type":"paragraph","content":[{"type":"text","text":"a"}]},
				{"type":"paragraph"},
				{"type":"paragraph","content":[{"type":"text","text":"b"}]}
			]`,
		},
		"Hard break at the start": {
			Runs:   []run{{hard: true}, {text: "a"}},
			Result: `[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]`,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			conv := &converter{}

			assert.JSONEq(t, c.Result, blocksJSON(t, conv.paragraphs(c.Runs)))
		})
	}
}

func Test_converter_paragraphLine(t *testing.T) {
	cc := map[string]struct {
		Runs   []run
		Result string
		Losses []loss
	}{
		"Blank line": {
			Runs:   []run{{text: " "}, {soft: true}},
			Result: `[]`,
		},
		"Text": {
			Runs:   []run{{text: "a"}},
			Result: `[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]`,
		},
		"Images only": {
			Runs:   []run{{image: &image{src: "1.png"}}, {text: " "}, {soft: true}, {image: &image{src: "2.png", linked: true, line: 2}}},
			Result: `[{"type":"imageBlock","attrs":{"src":"1.png","alt":""}},{"type":"imageBlock","attrs":{"src":"2.png","alt":""}}]`,
			Losses: []loss{{Kind: LossImageInLink, Line: 2}},
		},
		"Remote images only": {
			Runs:   []run{{image: &image{src: "https://x.io/1.png", alt: "a", line: 1}}, {text: " "}, {image: &image{src: "//x.io/2.png", alt: "b", line: 1}}},
			Result: `[{"type":"paragraph","content":[{"type":"text","text":"a","marks":[{"type":"link","attrs":{"href":"https://x.io/1.png"}}]},{"type":"text","text":" "},{"type":"text","text":"b","marks":[{"type":"link","attrs":{"href":"//x.io/2.png"}}]}]}]`,
			Losses: []loss{{Kind: LossRemoteImage, Line: 1}, {Kind: LossRemoteImage, Line: 1}},
		},
		"Image and text": {
			Runs:   []run{{text: "a "}, {image: &image{src: "1.png", alt: "b", line: 1}}},
			Result: `[{"type":"paragraph","content":[{"type":"text","text":"a "},{"type":"text","text":"b","marks":[{"type":"link","attrs":{"href":"1.png"}}]}]}]`,
			Losses: []loss{{Kind: LossImageInText, Line: 1}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			conv := &converter{}

			blocks := conv.paragraphLine(c.Runs)
			if blocks == nil {
				blocks = []document.Block{}
			}

			assert.JSONEq(t, c.Result, blocksJSON(t, blocks))
			assert.Equal(t, c.Losses, conv.losses)
		})
	}
}

func Test_converter_textNodes(t *testing.T) {
	bold := []document.Mark{{Type: _markBold}}
	link := newLinkMark("u", "", false)

	cc := map[string]struct {
		Runs   []run
		Result []document.Block
		Losses []loss
	}{
		"Merged runs with the same marks": {
			Runs:   []run{{text: " a", marks: bold}, {soft: true, marks: bold}, {text: "b ", marks: bold}},
			Result: []document.Block{{Type: document.BlockNodeText, Text: "a b", Marks: bold}},
		},
		"Image with nothing to show": {
			Runs:   []run{{text: "a"}, {image: &image{line: 2}}, {text: " b"}},
			Result: []document.Block{{Type: document.BlockNodeText, Text: "a b"}},
			Losses: []loss{{Kind: LossImageInText, Line: 2}},
		},
		"Hard break reads as a space": {
			Runs:   []run{{text: "a"}, {hard: true}, {text: "b"}},
			Result: []document.Block{{Type: document.BlockNodeText, Text: "a b"}},
		},
		"Remote image inside a link": {
			Runs: []run{{marks: []document.Mark{link}, image: &image{src: "https://x.io/b.svg", alt: "build", linked: true, line: 3}}},
			Result: []document.Block{
				{Type: document.BlockNodeText, Text: "build", Marks: []document.Mark{link}},
			},
			Losses: []loss{{Kind: LossRemoteImage, Line: 3}},
		},
		"Image with no alt text inside a link": {
			Runs: []run{{marks: []document.Mark{link}, image: &image{src: "i.png", linked: true, line: 3}}},
			Result: []document.Block{
				{Type: document.BlockNodeText, Text: "i.png", Marks: []document.Mark{link}},
			},
			Losses: []loss{{Kind: LossImageInText, Line: 3}},
		},
		"Image embed inside bold text": {
			Runs: []run{{marks: bold, image: &image{src: "i.png", alt: "a", title: "T", wikilink: true, line: 1}}},
			Result: []document.Block{
				{Type: document.BlockNodeText, Text: "a", Marks: []document.Mark{{Type: _markBold}, newLinkMark("i.png", "T", true)}},
			},
			Losses: []loss{{Kind: LossImageInText, Line: 1}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			conv := &converter{}

			assert.Equal(t, c.Result, conv.textNodes(c.Runs))
			assert.Equal(t, c.Losses, conv.losses)
		})
	}
}

func Test_mergeText(t *testing.T) {
	t.Parallel()

	bold := []document.Mark{{Type: _markBold}}
	text := func(s string, marks []document.Mark) document.Block {
		return document.Block{Type: document.BlockNodeText, Text: s, Marks: marks}
	}
	image := document.Block{Type: document.BlockNodeImageBlock}

	cc := map[string]struct {
		Nodes  []document.Block
		Result []document.Block
	}{
		"No nodes": {
			Result: []document.Block{},
		},
		"Same marks": {
			Nodes:  []document.Block{text("a", nil), text("b", nil), text("c", nil)},
			Result: []document.Block{text("abc", nil)},
		},
		"Other marks": {
			Nodes:  []document.Block{text("a", nil), text("b", bold), text("c", bold), text("d", nil)},
			Result: []document.Block{text("a", nil), text("bc", bold), text("d", nil)},
		},
		"Node that is not text": {
			Nodes:  []document.Block{text("a", nil), image, image, text("b", nil)},
			Result: []document.Block{text("a", nil), image, image, text("b", nil)},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, mergeText(c.Nodes))
		})
	}
}

func Test_newImageBlock(t *testing.T) {
	cc := map[string]struct {
		Image  image
		Result string
	}{
		"Image":              {Image: image{src: "a.png", alt: "a"}, Result: `{"src":"a.png","alt":"a"}`},
		"Image with a title": {Image: image{src: "a.png", title: "T"}, Result: `{"src":"a.png","alt":"","title":"T"}`},
		"Image embed":        {Image: image{src: "a.png", wikilink: true}, Result: `{"src":"a.png","alt":"","wikilink":true}`},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.JSONEq(t, `[{"type":"imageBlock","attrs":`+c.Result+`}]`, blocksJSON(t, []document.Block{newImageBlock(&c.Image)}))
		})
	}
}

func Test_trimText(t *testing.T) {
	cc := map[string]struct {
		Nodes  []document.Block
		Result []document.Block
	}{
		"Nothing to trim": {
			Nodes:  []document.Block{{Text: "a"}},
			Result: []document.Block{{Text: "a"}},
		},
		"Spaces at both ends": {
			Nodes:  []document.Block{{Text: " \ta"}, {Text: "b \t"}},
			Result: []document.Block{{Text: "a"}, {Text: "b"}},
		},
		"Nodes left empty": {
			Nodes:  []document.Block{{Text: " "}, {Text: "a"}, {Text: " "}},
			Result: []document.Block{{Text: "a"}},
		},
		"Only spaces": {
			Nodes:  []document.Block{{Text: " "}},
			Result: []document.Block{},
		},
		"Code at both ends": {
			Nodes:  []document.Block{{Text: "  ", Marks: []document.Mark{{Type: _markCode}}}, {Text: " a "}, {Text: " b ", Marks: []document.Mark{{Type: _markCode}}}},
			Result: []document.Block{{Text: "  ", Marks: []document.Mark{{Type: _markCode}}}, {Text: " a "}, {Text: " b ", Marks: []document.Mark{{Type: _markCode}}}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, trimText(c.Nodes))
		})
	}
}

func Test_withMark(t *testing.T) {
	marks := []document.Mark{{Type: _markBold}, newLinkMark("a", "", false)}

	cc := map[string]struct {
		Mark   document.Mark
		Result []document.Mark
	}{
		"New mark type": {
			Mark:   document.Mark{Type: _markItalic},
			Result: []document.Mark{{Type: _markBold}, newLinkMark("a", "", false), {Type: _markItalic}},
		},
		"Mark type already there": {
			Mark:   newLinkMark("b", "", false),
			Result: []document.Mark{{Type: _markBold}, newLinkMark("b", "", false)},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, withMark(marks, c.Mark))
			assert.Equal(t, []document.Mark{{Type: _markBold}, newLinkMark("a", "", false)}, marks)
		})
	}
}

func Test_hasMark(t *testing.T) {
	cc := map[string]struct {
		Marks  []document.Mark
		Type   string
		Result bool
	}{
		"Mark there": {Marks: []document.Mark{{Type: _markBold}}, Type: _markBold, Result: true},
		"Other mark": {Marks: []document.Mark{{Type: _markBold}}, Type: _markCode, Result: false},
		"No marks":   {Type: _markBold, Result: false},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, hasMark(c.Marks, c.Type))
		})
	}
}

func Test_newLinkMark(t *testing.T) {
	cc := map[string]struct {
		Title    string
		Wikilink bool
		Result   document.Attributes
	}{
		"Link":              {Result: document.Attributes{_attrHref: "u"}},
		"Link with a title": {Title: "T", Result: document.Attributes{_attrHref: "u", document.AttrTitle: "T"}},
		"Wikilink":          {Wikilink: true, Result: document.Attributes{_attrHref: "u", _attrWikilink: true}},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, document.Mark{Type: _markLink, Attrs: c.Result}, newLinkMark("u", c.Title, c.Wikilink))
		})
	}
}

func Test_codeSpanValue(t *testing.T) {
	t.Parallel()

	c, root := parse("`a\nb \\* &amp;`")

	assert.Equal(t, `a b \* &amp;`, codeSpanValue(find[*ast.CodeSpan](t, root), c.src))
}
