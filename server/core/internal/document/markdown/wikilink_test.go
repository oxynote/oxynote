package markdown

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
)

func Test_wikilink_Kind(t *testing.T) {
	t.Parallel()

	assert.Equal(t, _kindWikilink, (&wikilink{}).Kind())
}

func Test_wikilink_Dump(t *testing.T) {
	assert.Contains(t, captureStdout(t, func() {
		(&wikilink{target: "Page", label: "x"}).Dump(nil, 0)
	}), "Target: Page")
}

func Test_wikilink_text(t *testing.T) {
	cc := map[string]struct {
		Link   wikilink
		Result string
	}{
		"Label":    {Link: wikilink{target: "Page", label: "label"}, Result: "label"},
		"No label": {Link: wikilink{target: "Page#H"}, Result: "Page#H"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, c.Link.text())
		})
	}
}

func Test_wikilink_isImage(t *testing.T) {
	cc := map[string]struct {
		Target string
		Result bool
	}{
		"Image":                {Target: "a/pic.PNG", Result: true},
		"Image with a section": {Target: "pic.webp#dark", Result: true},
		"Note":                 {Target: "Note", Result: false},
		"Note with a section":  {Target: "Note#pic.png", Result: false},
		"Other file":           {Target: "doc.pdf", Result: false},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, (&wikilink{target: c.Target}).isImage())
		})
	}
}

func Test_wikilinkParser_Trigger(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []byte{'[', '!'}, wikilinkParser{}.Trigger())
}

func Test_wikilinkParser_Parse(t *testing.T) {
	cc := map[string]struct {
		Line    string
		Result  *wikilink
		Advance int
	}{
		"Wikilink": {
			Line:    "[[ Page ]] rest",
			Result:  &wikilink{target: "Page"},
			Advance: len("[[ Page ]]"),
		},
		"Wikilink with a label": {
			Line:    "[[Page#H| label ]]",
			Result:  &wikilink{target: "Page#H", label: "label"},
			Advance: len("[[Page#H| label ]]"),
		},
		"Wikilink in a table cell": {
			Line:    `[[Page\|label]]`,
			Result:  &wikilink{target: "Page", label: "label"},
			Advance: len(`[[Page\|label]]`),
		},
		"Embed with a width": {
			Line:    "![[pic.png|300x200]]",
			Result:  &wikilink{target: "pic.png", embed: true},
			Advance: len("![[pic.png|300x200]]"),
		},
		"Embed of a page with a number for a label": {
			Line:    "![[Report|2024]]",
			Result:  &wikilink{target: "Report", label: "2024", embed: true},
			Advance: len("![[Report|2024]]"),
		},
		"Embed with a label": {
			Line:    "![[pic.png|A pic]]",
			Result:  &wikilink{target: "pic.png", label: "A pic", embed: true},
			Advance: len("![[pic.png|A pic]]"),
		},
		"Link in double brackets":      {Line: "[[1]](https://x.io)"},
		"Reference in double brackets": {Line: "[[1]][ref]"},
		"Single bracket":               {Line: "[a]"},
		"Image":                        {Line: "![a](b)"},
		"Not closed":                   {Line: "[[a"},
		"Too long":                     {Line: "[[" + strings.Repeat("a", _maxWikilinkBytes) + "]]"},
		"Empty":                        {Line: "[[]]"},
		"Empty target":                 {Line: "[[ |a]]"},
		"Nested bracket":               {Line: "[[a[b]]"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			reader := text.NewReader([]byte(c.Line))

			n := wikilinkParser{}.Parse(nil, reader, parser.NewContext())

			_, pos := reader.Position()
			assert.Equal(t, c.Advance, pos.Start)

			if c.Result == nil {
				assert.Nil(t, n)

				return
			}

			got := n.(*wikilink)
			assert.Equal(t, c.Result.target, got.target)
			assert.Equal(t, c.Result.label, got.label)
			assert.Equal(t, c.Result.embed, got.embed)
		})
	}
}

func Test_wikilinks_Extend(t *testing.T) {
	t.Parallel()

	md := goldmark.New()
	wikilinks{}.Extend(md)

	root := md.Parser().Parse(text.NewReader([]byte("[[Page]]")))
	assert.Equal(t, _kindWikilink, root.FirstChild().FirstChild().Kind())
}
