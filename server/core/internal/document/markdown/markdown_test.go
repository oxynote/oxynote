package markdown

import (
	"encoding/json"
	"os"
	"path"
	"strings"
	"testing"

	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/tag"
	"github.com/oxynote/oxynote/server/core/pkg/strutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/yuin/goldmark/ast"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"
	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

func Test_convert(t *testing.T) {
	cc := map[string]struct {
		Src     string
		MDX     bool
		Name    string
		Tags    []string
		Content string
		Losses  []loss
	}{
		"MDX import and export blocks": {
			Src:  "import Tabs from '@theme/Tabs'\n\nexport const meta = {\n  a: 1,\n}\n\n# Title\n\nText about import x\n\n```js\nimport y from 'y'\n```",
			MDX:  true,
			Name: "Title",
			Content: `[
				{"type":"paragraph","content":[{"type":"text","text":"Text about import x"}]},
				{"type":"codeBlock","attrs":{"language":"javascript"},"content":[{"type":"text","text":"import y from 'y'"}]}
			]`,
			Losses: []loss{
				{Kind: LossMDXModule, Line: 1},
				{Kind: LossMDXModule, Line: 3},
			},
		},
		"Import line in a Markdown file": {
			Src:     "import Tabs from '@theme/Tabs'",
			Content: `[{"type":"paragraph","content":[{"type":"text","text":"import Tabs from '@theme/Tabs'"}]}]`,
		},
		"Empty file": {
			Src:     "",
			Content: `[{"type":"paragraph"}]`,
		},
		"Paragraph with marks": {
			Src: "a **b** *c* ~~d~~ `e`",
			Content: `[{"type":"paragraph","content":[
				{"type":"text","text":"a "},
				{"type":"text","text":"b","marks":[{"type":"bold"}]},
				{"type":"text","text":" "},
				{"type":"text","text":"c","marks":[{"type":"italic"}]},
				{"type":"text","text":" "},
				{"type":"text","text":"d","marks":[{"type":"strike"}]},
				{"type":"text","text":" "},
				{"type":"text","text":"e","marks":[{"type":"code"}]}
			]}]`,
		},
		"Soft line break reads as a space": {
			Src:     "a\nb",
			Content: `[{"type":"paragraph","content":[{"type":"text","text":"a b"}]}]`,
		},
		"Hard line breaks start new paragraphs": {
			Src: "a\\\nb  \nc<br>d",
			Content: `[
				{"type":"paragraph","content":[{"type":"text","text":"a"}]},
				{"type":"paragraph","content":[{"type":"text","text":"b"}]},
				{"type":"paragraph","content":[{"type":"text","text":"c"}]},
				{"type":"paragraph","content":[{"type":"text","text":"d"}]}
			]`,
		},
		"Callout title with a link": {
			Src: "> [!TIP] See [docs](https://x.io)\n> body",
			Content: `[{"type":"calloutBlock","attrs":{"icon":"mingcute:bulb-fill"},"content":[
				{"type":"paragraph","content":[
					{"type":"text","text":"See ","marks":[{"type":"bold"}]},
					{"type":"text","text":"docs","marks":[{"type":"link","attrs":{"href":"https://x.io"}},{"type":"bold"}]}
				]},
				{"type":"paragraph","content":[{"type":"text","text":"body"}]}
			]}]`,
			Losses: []loss{{Kind: LossCalloutTitle, Line: 1}},
		},
		"Leading H1 names the page": {
			Src:     "# Title\n\nBody",
			Name:    "Title",
			Content: `[{"type":"paragraph","content":[{"type":"text","text":"Body"}]}]`,
		},
		"Formatted H1 names the page": {
			Src:     "# mylib [![Build](b.svg)](https://ci.io)\n\nBody",
			Name:    "mylib Build",
			Content: `[{"type":"paragraph","content":[{"type":"text","text":"Body"}]}]`,
			Losses:  []loss{{Kind: LossImageInText, Line: 1}, {Kind: LossHeadingFormatting, Line: 1}},
		},
		"H1 after other content stays": {
			Src: "Intro\n\n# Title",
			Content: `[
				{"type":"paragraph","content":[{"type":"text","text":"Intro"}]},
				{"type":"heading","attrs":{"level":1},"content":[{"type":"text","text":"Title"}]}
			]`,
		},
		"Front matter title names the page": {
			Src:     "---\ntitle: Doc\ntags: [a]\n---\n# Heading\n",
			Name:    "Doc",
			Tags:    []string{"a"},
			Content: `[{"type":"heading","attrs":{"level":1},"content":[{"type":"text","text":"Heading"}]}]`,
		},
		"Invalid front matter stays Markdown": {
			Src: "---\n: [\n---\nText",
			Content: `[
				{"type":"horizontalRule"},
				{"type":"heading","attrs":{"level":2},"content":[{"type":"text","text":": ["}]},
				{"type":"paragraph","content":[{"type":"text","text":"Text"}]}
			]`,
			Losses: []loss{{Kind: LossInvalidFrontMatter, Line: 1}},
		},
		"Byte order mark and CRLF line ends": {
			Src:     "\uFEFF# T\r\n\r\nx\r\n",
			Name:    "T",
			Content: `[{"type":"paragraph","content":[{"type":"text","text":"x"}]}]`,
		},
		"Invalid UTF-8": {
			Src:     "a\xffb",
			Content: `[{"type":"paragraph","content":[{"type":"text","text":"a�b"}]}]`,
			Losses:  []loss{{Kind: LossInvalidUTF8, Line: 1}},
		},
		"Heading deeper than H3 becomes a bold paragraph": {
			Src: "#### Deep `code`",
			Content: `[{"type":"paragraph","content":[
				{"type":"text","text":"Deep ","marks":[{"type":"bold"}]},
				{"type":"text","text":"code","marks":[{"type":"code"}]}
			]}]`,
			Losses: []loss{{Kind: LossHeadingLevel, Line: 1}},
		},
		"Heading drops its formatting": {
			Src:     "## A **b** [c](u)",
			Content: `[{"type":"heading","attrs":{"level":2},"content":[{"type":"text","text":"A b c"}]}]`,
			Losses:  []loss{{Kind: LossHeadingFormatting, Line: 1}},
		},
		"Code span inside a link or with a mark": {
			Src: "[`x`](u) and\n**`y`**",
			Content: `[{"type":"paragraph","content":[
				{"type":"text","text":"x","marks":[{"type":"link","attrs":{"href":"u"}}]},
				{"type":"text","text":" and "},
				{"type":"text","text":"y","marks":[{"type":"code"}]}
			]}]`,
			Losses: []loss{
				{Kind: LossCodeInLink, Line: 1},
				{Kind: LossCodeWithMark, Line: 2},
			},
		},
		"Unsafe link keeps its text": {
			Src:     "[x](javascript:alert(1))",
			Content: `[{"type":"paragraph","content":[{"type":"text","text":"x"}]}]`,
			Losses:  []loss{{Kind: LossUnsafeLink, Line: 1}},
		},
		"Unsafe autolink and a scheme split by a tab": {
			Src:     "<javascript:alert(1)> [x](<java&#9;script:y>)",
			Content: `[{"type":"paragraph","content":[{"type":"text","text":"javascript:alert(1) x"}]}]`,
			Losses: []loss{
				{Kind: LossUnsafeLink, Line: 1},
				{Kind: LossUnsafeLink, Line: 1},
			},
		},
		"Images and wikilinks with unsafe schemes": {
			Src: "see ![x](javascript:alert(1)) here\n\n![y](data:text/html,z)\n\n[[file:///etc/passwd|f]]",
			Content: `[
				{"type":"paragraph","content":[{"type":"text","text":"see x here"}]},
				{"type":"paragraph","content":[{"type":"text","text":"y"}]},
				{"type":"paragraph","content":[{"type":"text","text":"f"}]}
			]`,
			Losses: []loss{
				{Kind: LossUnsafeLink, Line: 1},
				{Kind: LossUnsafeLink, Line: 3},
				{Kind: LossUnsafeLink, Line: 5},
			},
		},
		"Citation link in double brackets": {
			Src:     "See [[1]](https://x.io).",
			Content: `[{"type":"paragraph","content":[{"type":"text","text":"See "},{"type":"text","text":"[1]","marks":[{"type":"link","attrs":{"href":"https://x.io"}}]},{"type":"text","text":"."}]}]`,
		},
		"Front matter title that is not text": {
			Src:     "---\ntitle: 2024\n---\nx",
			Content: `[{"type":"paragraph","content":[{"type":"text","text":"x"}]}]`,
			Losses:  []loss{{Kind: LossFrontMatterKeys, Line: 1}},
		},
		"Linked or formatted image inside text keeps its marks": {
			Src: "CI: [![b](b.svg)](https://ci) **x ![c](c.png)**",
			Content: `[{"type":"paragraph","content":[
				{"type":"text","text":"CI: "},
				{"type":"text","text":"b","marks":[{"type":"link","attrs":{"href":"https://ci"}}]},
				{"type":"text","text":" "},
				{"type":"text","text":"x ","marks":[{"type":"bold"}]},
				{"type":"text","text":"c","marks":[{"type":"bold"},{"type":"link","attrs":{"href":"c.png"}}]}
			]}]`,
			Losses: []loss{
				{Kind: LossImageInText, Line: 1},
				{Kind: LossImageInText, Line: 1},
			},
		},
		"Links": {
			Src: "<me@x.io> https://x.io [r][ref]\n\n[ref]: /u \"T\"",
			Content: `[{"type":"paragraph","content":[
				{"type":"text","text":"me@x.io","marks":[{"type":"link","attrs":{"href":"mailto:me@x.io"}}]},
				{"type":"text","text":" "},
				{"type":"text","text":"https://x.io","marks":[{"type":"link","attrs":{"href":"https://x.io"}}]},
				{"type":"text","text":" "},
				{"type":"text","text":"r","marks":[{"type":"link","attrs":{"href":"/u","title":"T"}}]}
			]}]`,
		},
		"Images on their own line": {
			Src: "![a](1.png \"T\") ![](2.png)",
			Content: `[
				{"type":"imageBlock","attrs":{"src":"1.png","alt":"a","title":"T"}},
				{"type":"imageBlock","attrs":{"src":"2.png","alt":""}}
			]`,
		},
		"Image inside text becomes a link": {
			Src: "see ![a](1.png)",
			Content: `[{"type":"paragraph","content":[
				{"type":"text","text":"see "},
				{"type":"text","text":"a","marks":[{"type":"link","attrs":{"href":"1.png"}}]}
			]}]`,
			Losses: []loss{{Kind: LossImageInText, Line: 1}},
		},
		"Image inside a link loses the link": {
			Src:     "[![a](1.png)](https://x.io)",
			Content: `[{"type":"imageBlock","attrs":{"src":"1.png","alt":"a"}}]`,
			Losses:  []loss{{Kind: LossImageInLink, Line: 1}},
		},
		"Nested bullet list": {
			Src: "- a\n  - b\n- c",
			Content: `[{"type":"bulletList","content":[
				{"type":"listItem","content":[
					{"type":"paragraph","content":[{"type":"text","text":"a"}]},
					{"type":"bulletList","content":[
						{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"b"}]}]}
					]}
				]},
				{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"c"}]}]}
			]}]`,
		},
		"Ordered list keeps its start": {
			Src: "3. a\n4. b",
			Content: `[{"type":"orderedList","attrs":{"start":3},"content":[
				{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]},
				{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"b"}]}]}
			]}]`,
		},
		"Task list": {
			Src: "- [ ] a\n- [x] b",
			Content: `[{"type":"taskList","content":[
				{"type":"taskItem","attrs":{"checked":false},"content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]},
				{"type":"taskItem","attrs":{"checked":true},"content":[{"type":"paragraph","content":[{"type":"text","text":"b"}]}]}
			]}]`,
		},
		"List mixing task and plain items is split": {
			Src: "1. [ ] a\n2. b",
			Content: `[
				{"type":"taskList","content":[
					{"type":"taskItem","attrs":{"checked":false},"content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]}
				]},
				{"type":"orderedList","attrs":{"start":2},"content":[
					{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"b"}]}]}
				]}
			]`,
			Losses: []loss{
				{Kind: LossMixedTaskList, Line: 1},
				{Kind: LossOrderedTaskList, Line: 1},
			},
		},
		"List item that does not start with a paragraph": {
			Src: "- ```\n  x\n  ```\n-",
			Content: `[
				{"type":"codeBlock","attrs":{"language":null},"content":[{"type":"text","text":"x"}]},
				{"type":"bulletList","content":[{"type":"listItem","content":[{"type":"paragraph"}]}]}
			]`,
			Losses: []loss{{Kind: LossListItemStart, Line: 1}, {Kind: LossListItemContent, Line: 1}},
		},
		"Blockquote": {
			Src:     "> quote",
			Content: `[{"type":"blockquote","content":[{"type":"paragraph","content":[{"type":"text","text":"quote"}]}]}]`,
		},
		"Blockquote reports a loss in its first paragraph once": {
			Src: "> [`x`](u)\n>\n> b",
			Content: `[{"type":"blockquote","content":[
				{"type":"paragraph","content":[{"type":"text","text":"x","marks":[{"type":"link","attrs":{"href":"u"}}]}]},
				{"type":"paragraph","content":[{"type":"text","text":"b"}]}
			]}]`,
			Losses: []loss{{Kind: LossCodeInLink, Line: 1}},
		},
		"Blockquote that does not start with a paragraph": {
			Src:     "> - a",
			Content: `[{"type":"blockquote","content":[{"type":"bulletList","content":[{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]}]}]}]`,
		},
		"GitHub alert": {
			Src:     "> [!NOTE]\n> Body",
			Content: `[{"type":"calloutBlock","attrs":{"icon":"mingcute:information-fill"},"content":[{"type":"paragraph","content":[{"type":"text","text":"Body"}]}]}]`,
		},
		"Empty GitHub alert": {
			Src:     "> [!WARNING]",
			Content: `[{"type":"calloutBlock","attrs":{"icon":"mingcute:warning-fill"},"content":[{"type":"paragraph"}]}]`,
		},
		"Obsidian callout with a title and a fold": {
			Src: "> [!tip]- Title\n> Body",
			Content: `[{"type":"calloutBlock","attrs":{"icon":"mingcute:bulb-fill"},"content":[
				{"type":"paragraph","content":[{"type":"text","text":"Title","marks":[{"type":"bold"}]}]},
				{"type":"paragraph","content":[{"type":"text","text":"Body"}]}
			]}]`,
			Losses: []loss{
				{Kind: LossCalloutFold, Line: 1},
				{Kind: LossCalloutTitle, Line: 1},
			},
		},
		"Callout of an unknown type": {
			Src:     "> [!custom]\n> x",
			Content: `[{"type":"calloutBlock","attrs":{"icon":"lucide:text"},"content":[{"type":"paragraph","content":[{"type":"text","text":"x"}]}]}]`,
			Losses:  []loss{{Kind: LossCalloutType, Line: 1}},
		},
		"Callout holding code becomes a blockquote": {
			Src: "> [!note]\n> ```\n> code\n> ```",
			Content: `[{"type":"blockquote","content":[
				{"type":"paragraph","content":[{"type":"text","text":"Note","marks":[{"type":"bold"}]}]},
				{"type":"codeBlock","attrs":{"language":null},"content":[{"type":"text","text":"code"}]}
			]}]`,
			Losses: []loss{{Kind: LossCalloutContent, Line: 1}},
		},
		"Blockquote with a marked first line": {
			Src:     "> **[!NOTE]**",
			Content: `[{"type":"blockquote","content":[{"type":"paragraph","content":[{"type":"text","text":"[!NOTE]","marks":[{"type":"bold"}]}]}]}]`,
		},
		"MkDocs admonition with a title": {
			Src: "!!! warning \"Careful\"\n    Body\n\nAfter",
			Content: `[
				{"type":"calloutBlock","attrs":{"icon":"mingcute:warning-fill"},"content":[
					{"type":"paragraph","content":[{"type":"text","text":"Careful","marks":[{"type":"bold"}]}]},
					{"type":"paragraph","content":[{"type":"text","text":"Body"}]}
				]},
				{"type":"paragraph","content":[{"type":"text","text":"After"}]}
			]`,
			Losses: []loss{{Kind: LossCalloutTitle, Line: 1}},
		},
		"Folded MkDocs admonitions": {
			Src: "??? note\n    a\n\n???+ tip\n    b",
			Content: `[
				{"type":"calloutBlock","attrs":{"icon":"mingcute:information-fill"},"content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]},
				{"type":"calloutBlock","attrs":{"icon":"mingcute:bulb-fill"},"content":[{"type":"paragraph","content":[{"type":"text","text":"b"}]}]}
			]`,
			Losses: []loss{
				{Kind: LossCalloutFold, Line: 1},
				{Kind: LossCalloutFold, Line: 4},
			},
		},
		"MkDocs content tab": {
			Src: "=== \"Tab\"\n    Body",
			Content: `[
				{"type":"paragraph","content":[{"type":"text","text":"Tab","marks":[{"type":"bold"}]}]},
				{"type":"paragraph","content":[{"type":"text","text":"Body"}]}
			]`,
			Losses: []loss{{Kind: LossContentTab, Line: 1}},
		},
		"Indented opening line is code": {
			Src:     "    !!! note",
			Content: `[{"type":"codeBlock","attrs":{"language":null},"content":[{"type":"text","text":"!!! note"}]}]`,
		},
		"Docusaurus admonition": {
			Src: ":::tip[Hi]\nBody\n:::",
			Content: `[{"type":"calloutBlock","attrs":{"icon":"mingcute:bulb-fill"},"content":[
				{"type":"paragraph","content":[{"type":"text","text":"Hi","marks":[{"type":"bold"}]}]},
				{"type":"paragraph","content":[{"type":"text","text":"Body"}]}
			]}]`,
			Losses: []loss{{Kind: LossCalloutTitle, Line: 1}},
		},
		"Docusaurus admonition holding a code fence with its closing line": {
			Src: ":::note\n```md\n:::\n```\n:::",
			Content: `[{"type":"blockquote","content":[
				{"type":"paragraph","content":[{"type":"text","text":"Note","marks":[{"type":"bold"}]}]},
				{"type":"codeBlock","attrs":{"language":"markdown"},"content":[{"type":"text","text":":::"}]}
			]}]`,
			Losses: []loss{{Kind: LossCalloutContent, Line: 1}},
		},
		"Docusaurus admonition in a blockquote": {
			Src: "> :::tip\n> Body\n> :::",
			Content: `[{"type":"blockquote","content":[
				{"type":"calloutBlock","attrs":{"icon":"mingcute:bulb-fill"},"content":[{"type":"paragraph","content":[{"type":"text","text":"Body"}]}]}
			]}]`,
		},
		"Docusaurus admonition holding a fence line with an info string": {
			Src: ":::note\n```md\n```js\n```\n:::\n\nAfter",
			Content: `[
				{"type":"blockquote","content":[
					{"type":"paragraph","content":[{"type":"text","text":"Note","marks":[{"type":"bold"}]}]},
					{"type":"codeBlock","attrs":{"language":"markdown"},"content":[{"type":"text","text":"` + "```js" + `"}]}
				]},
				{"type":"paragraph","content":[{"type":"text","text":"After"}]}
			]`,
			Losses: []loss{{Kind: LossCalloutContent, Line: 1}},
		},
		"Docusaurus opening line that never closes": {
			Src: ":::tip\na\n\n# Later",
			Content: `[
				{"type":"paragraph","content":[{"type":"text","text":":::tip a"}]},
				{"type":"heading","attrs":{"level":1},"content":[{"type":"text","text":"Later"}]}
			]`,
		},
		"GitBook hint": {
			Src:     "{% hint style=\"info\" %}\nBody\n{% endhint %}",
			Content: `[{"type":"calloutBlock","attrs":{"icon":"mingcute:information-fill"},"content":[{"type":"paragraph","content":[{"type":"text","text":"Body"}]}]}]`,
		},
		"Table of contents marker": {
			Src:     "[[TOC]]\n\n[[toc]] here",
			Content: `[{"type":"paragraph","content":[{"type":"text","text":"toc","marks":[{"type":"link","attrs":{"href":"toc","wikilink":true}}]},{"type":"text","text":" here"}]}]`,
			Losses:  []loss{{Kind: LossTableOfContents, Line: 1}},
		},
		"Obsidian comment block": {
			Src:     "a\n%%\nhidden\n\nstill hidden\n%%\nb",
			Content: `[{"type":"paragraph","content":[{"type":"text","text":"a"}]},{"type":"paragraph","content":[{"type":"text","text":"b"}]}]`,
			Losses:  []loss{{Kind: LossComment, Line: 2}},
		},
		"MDX comment": {
			Src:     "{/* a */}\n{/* b\nc */}\n\nd",
			MDX:     true,
			Content: `[{"type":"paragraph","content":[{"type":"text","text":"d"}]}]`,
			Losses:  []loss{{Kind: LossComment, Line: 1}, {Kind: LossComment, Line: 2}},
		},
		"Obsidian highlight": {
			Src: "a ==**b** [[c]] %%d%%== e",
			Content: `[{"type":"paragraph","content":[
				{"type":"text","text":"a =="},
				{"type":"text","text":"b","marks":[{"type":"bold"}]},
				{"type":"text","text":" "},
				{"type":"text","text":"c","marks":[{"type":"link","attrs":{"href":"c","wikilink":true}}]},
				{"type":"text","text":" == e"}
			]}]`,
			Losses: []loss{{Kind: LossComment, Line: 1}, {Kind: LossHighlight, Line: 1}},
		},
		"Component whose opening tag ends before its content": {
			Src:     "<Note\n  title=\"T\">a\n</Note>",
			MDX:     true,
			Content: `[{"type":"calloutBlock","attrs":{"icon":"mingcute:information-fill"},"content":[{"type":"paragraph","content":[{"type":"text","text":"T","marks":[{"type":"bold"}]}]},{"type":"paragraph","content":[{"type":"text","text":"a"}]}]}]`,
			Losses:  []loss{{Kind: LossCalloutTitle, Line: 1}},
		},
		"MDX comments around text": {
			Src:     "{/* vale off */}\nThe API uses words.\n{/* vale on */}",
			MDX:     true,
			Content: `[{"type":"paragraph","content":[{"type":"text","text":"The API uses words."}]}]`,
			Losses:  []loss{{Kind: LossComment, Line: 1}, {Kind: LossComment, Line: 3}},
		},
		"Component in a list indented with a tab": {
			Src:     "1. a\n\n\t<Note>\n\tb\n\t</Note>",
			MDX:     true,
			Content: `[{"type":"orderedList","attrs":{"start":1},"content":[{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]}]},{"type":"calloutBlock","attrs":{"icon":"mingcute:information-fill"},"content":[{"type":"paragraph","content":[{"type":"text","text":"b"}]}]}]`,
			Losses:  []loss{{Kind: LossListItemContent, Line: 1}},
		},
		"Brace at the end of a tab-indented line": {
			Src:     "- a\n\t{",
			Content: `[{"type":"bulletList","content":[{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"a {"}]}]}]}]`,
		},
		"MDX comment in Markdown": {
			Src:     "{/* a */}",
			Content: `[{"type":"paragraph","content":[{"type":"text","text":"{/* a */}"}]}]`,
		},
		"Template tag": {
			Src:     "{% include x.html %}",
			Content: `[{"type":"paragraph"}]`,
			Losses:  []loss{{Kind: LossTemplateTag, Line: 1}},
		},
		"Text that only looks like an opening line": {
			Src:     "!!!\n\n{% hint style=\"info\"",
			Content: `[{"type":"paragraph","content":[{"type":"text","text":"!!!"}]},{"type":"paragraph","content":[{"type":"text","text":"{% hint style=\"info\""}]}]`,
		},
		"Code fences": {
			Src: "```ts\nx\n```\n\n```sh title=\"a\"\ny\n```\n\n``` { .sh .no-copy }\nz\n```\n\n```title=\"a\"\nw\n```\n\n```\n```",
			Content: `[
				{"type":"codeBlock","attrs":{"language":"typescript"},"content":[{"type":"text","text":"x"}]},
				{"type":"codeBlock","attrs":{"language":"bash"},"content":[{"type":"text","text":"y"}]},
				{"type":"codeBlock","attrs":{"language":"bash"},"content":[{"type":"text","text":"z"}]},
				{"type":"codeBlock","attrs":{"language":null},"content":[{"type":"text","text":"w"}]},
				{"type":"codeBlock","attrs":{"language":null}}
			]`,
			Losses: []loss{
				{Kind: LossFenceAttributes, Line: 5},
				{Kind: LossFenceAttributes, Line: 9},
				{Kind: LossFenceAttributes, Line: 13},
			},
		},
		"Mermaid fence and indented code": {
			Src: "```mermaid\ngraph TD\n```\n\n    x",
			Content: `[
				{"type":"mermaidBlock","content":[{"type":"text","text":"graph TD"}]},
				{"type":"codeBlock","attrs":{"language":null},"content":[{"type":"text","text":"x"}]}
			]`,
		},
		"HTML block and comment": {
			Src:     "<div>\nhi\n</div>\n\n<!-- c -->",
			Content: `[{"type":"paragraph","content":[{"type":"text","text":"hi"}]}]`,
			Losses: []loss{
				{Kind: LossHTMLLayout, Line: 1},
				{Kind: LossHTMLComment, Line: 5},
			},
		},
		"HTML block with a closing line": {
			Src:     "<script>\nx()\n</script>",
			Content: `[{"type":"codeBlock","attrs":{"language":"xml"},"content":[{"type":"text","text":"<script>\nx()\n</script>"}]}]`,
			Losses:  []loss{{Kind: LossHTMLBlock, Line: 1}},
		},
		"Lowercase element with blank lines in MDX": {
			Src: "Here is the loop:\n\n<svg viewBox=\"0 0 200 60\" xmlns=\"http://www.w3.org/2000/svg\">\n  <rect x=\"10\" y=\"10\" width=\"80\" height=\"40\" fill=\"#2c2c4c\"/>\n\n  <text x=\"50\" y=\"35\" fill=\"#f4f4f5\">Watcher</text>\n</svg>\n\nAfter the diagram.",
			MDX: true,
			Content: `[
				{"type":"paragraph","content":[{"type":"text","text":"Here is the loop:"}]},
				{"type":"codeBlock","attrs":{"language":"xml"},"content":[{"type":"text","text":"<svg viewBox=\"0 0 200 60\" xmlns=\"http://www.w3.org/2000/svg\">\n  <rect x=\"10\" y=\"10\" width=\"80\" height=\"40\" fill=\"#2c2c4c\"/>\n\n  <text x=\"50\" y=\"35\" fill=\"#f4f4f5\">Watcher</text>\n</svg>"}]},
				{"type":"paragraph","content":[{"type":"text","text":"After the diagram."}]}
			]`,
			Losses: []loss{{Kind: LossHTMLBlock, Line: 3}},
		},
		"Lowercase HTML element in MDX": {
			Src:     "<p>a</p>",
			MDX:     true,
			Content: `[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]`,
			Losses:  []loss{{Kind: LossHTMLLayout, Line: 1}},
		},
		"HTML wrapper keeps Markdown in MDX": {
			Src:     "<div>\n\n## Heading\n\n</div>",
			MDX:     true,
			Content: `[{"type":"heading","attrs":{"level":2},"content":[{"type":"text","text":"Heading"}]}]`,
			Losses:  []loss{{Kind: LossHTMLLayout, Line: 1}},
		},
		"MDX element closing tag after body text": {
			Src: "<svg>\n<g/></svg>\n\nAfter\n\n<svg>\n</svg>",
			MDX: true,
			Content: `[
				{"type":"codeBlock","attrs":{"language":"xml"},"content":[{"type":"text","text":"<svg>\n<g/></svg>"}]},
				{"type":"paragraph","content":[{"type":"text","text":"After"}]},
				{"type":"codeBlock","attrs":{"language":"xml"},"content":[{"type":"text","text":"<svg>\n</svg>"}]}
			]`,
			Losses: []loss{
				{Kind: LossHTMLBlock, Line: 1},
				{Kind: LossHTMLBlock, Line: 6},
			},
		},
		"MDX element with a tag in a code fence": {
			Src: "<svg>\n\n~~~xml\n<svg>\n~~~\n</svg>\n\nAfter",
			MDX: true,
			Content: `[
				{"type":"codeBlock","attrs":{"language":"xml"},"content":[{"type":"text","text":"<svg>\n\n~~~xml\n<svg>\n~~~\n</svg>"}]},
				{"type":"paragraph","content":[{"type":"text","text":"After"}]}
			]`,
			Losses: []loss{{Kind: LossHTMLBlock, Line: 1}},
		},
		"MDX element with same-name openings on one line": {
			Src: "<svg>\n<svg><svg>\n</svg>\n</svg>\n</svg>\n\nAfter",
			MDX: true,
			Content: `[
				{"type":"codeBlock","attrs":{"language":"xml"},"content":[{"type":"text","text":"<svg>\n<svg><svg>\n</svg>\n</svg>\n</svg>"}]},
				{"type":"paragraph","content":[{"type":"text","text":"After"}]}
			]`,
			Losses: []loss{{Kind: LossHTMLBlock, Line: 1}},
		},
		"MDX element with a same-name tag after another tag": {
			Src: "<svg>\n<g><svg>\n</svg>\n</svg>\n\nAfter",
			MDX: true,
			Content: `[
				{"type":"codeBlock","attrs":{"language":"xml"},"content":[{"type":"text","text":"<svg>\n<g><svg>\n</svg>\n</svg>"}]},
				{"type":"paragraph","content":[{"type":"text","text":"After"}]}
			]`,
			Losses: []loss{{Kind: LossHTMLBlock, Line: 1}},
		},
		"MDX element ignores a comment closer": {
			Src: "<svg>\n{/* </svg> */}\n<rect/>\n</svg>\n\nAfter",
			MDX: true,
			Content: `[
				{"type":"codeBlock","attrs":{"language":"xml"},"content":[{"type":"text","text":"<svg>\n{/* </svg> */}\n<rect/>\n</svg>"}]},
				{"type":"paragraph","content":[{"type":"text","text":"After"}]}
			]`,
			Losses: []loss{{Kind: LossHTMLBlock, Line: 1}},
		},
		"MDX element ignores a multiline comment closer": {
			Src: "<svg>\n{/* </svg>\n*/}\n</svg>\n\nAfter",
			MDX: true,
			Content: `[
				{"type":"codeBlock","attrs":{"language":"xml"},"content":[{"type":"text","text":"<svg>\n{/* </svg>\n*/}\n</svg>"}]},
				{"type":"paragraph","content":[{"type":"text","text":"After"}]}
			]`,
			Losses: []loss{{Kind: LossHTMLBlock, Line: 1}},
		},
		"MDX element keeps text after its closing line": {
			Src: "<svg>\n\n  <rect/>\n</svg> **after**",
			MDX: true,
			Content: `[
				{"type":"codeBlock","attrs":{"language":"xml"},"content":[{"type":"text","text":"<svg>\n\n  <rect/>\n</svg>"}]},
				{"type":"paragraph","content":[{"type":"text","text":"after","marks":[{"type":"bold"}]}]}
			]`,
			Losses: []loss{{Kind: LossHTMLBlock, Line: 1}},
		},
		"MDX element counts a multiline nested opening tag": {
			Src: "<svg>\n<svg\n viewBox=\"0 0 1 1\">\n</svg>\n<rect/>\n</svg>\n\nAfter",
			MDX: true,
			Content: `[
				{"type":"codeBlock","attrs":{"language":"xml"},"content":[{"type":"text","text":"<svg>\n<svg\n viewBox=\"0 0 1 1\">\n</svg>\n<rect/>\n</svg>"}]},
				{"type":"paragraph","content":[{"type":"text","text":"After"}]}
			]`,
			Losses: []loss{{Kind: LossHTMLBlock, Line: 1}},
		},
		"MDX element in a blockquote ignores a fenced closer": {
			Src: "> <svg>\n>\n> ```xml\n> </svg>\n> ```\n>\n> After",
			MDX: true,
			Content: `[{"type":"blockquote","content":[
				{"type":"codeBlock","attrs":{"language":"xml"},"content":[{"type":"text","text":"<svg>"}]},
				{"type":"codeBlock","attrs":{"language":"xml"},"content":[{"type":"text","text":"</svg>"}]},
				{"type":"paragraph","content":[{"type":"text","text":"After"}]}
			]}]`,
			Losses: []loss{{Kind: LossHTMLBlock, Line: 1}},
		},
		"MDX element after inline code with a tag": {
			Src: "`<a title=\"`\n\n<svg>\n\n<rect/>\n</svg>\n\nAfter",
			MDX: true,
			Content: `[
				{"type":"paragraph","content":[{"type":"text","text":"<a title=\"","marks":[{"type":"code"}]}]},
				{"type":"codeBlock","attrs":{"language":"xml"},"content":[{"type":"text","text":"<svg>\n\n<rect/>\n</svg>"}]},
				{"type":"paragraph","content":[{"type":"text","text":"After"}]}
			]`,
			Losses: []loss{{Kind: LossHTMLBlock, Line: 3}},
		},
		"MDX element with an unmatched backtick": {
			Src:     "<svg>\n\n<text>`</text>\n</svg>\n\nAfter",
			MDX:     true,
			Content: "[{\"type\":\"codeBlock\",\"attrs\":{\"language\":\"xml\"},\"content\":[{\"type\":\"text\",\"text\":\"<svg>\\n\\n<text>`</text>\\n</svg>\"}]},{\"type\":\"paragraph\",\"content\":[{\"type\":\"text\",\"text\":\"After\"}]}]",
			Losses:  []loss{{Kind: LossHTMLBlock, Line: 1}},
		},
		"MDX element keeps runs of unmatched backticks": {
			Src:     "<svg>\n<text>` `` ```</text>\n</svg>\n\nAfter",
			MDX:     true,
			Content: "[{\"type\":\"codeBlock\",\"attrs\":{\"language\":\"xml\"},\"content\":[{\"type\":\"text\",\"text\":\"<svg>\\n<text>` `` ```</text>\\n</svg>\"}]},{\"type\":\"paragraph\",\"content\":[{\"type\":\"text\",\"text\":\"After\"}]}]",
			Losses:  []loss{{Kind: LossHTMLBlock, Line: 1}},
		},
		"MDX element after a multiline code span": {
			Src: "`<a\ntitle=\"`\n\n<svg>\n\n<rect/>\n</svg>\n\nAfter",
			MDX: true,
			Content: `[
				{"type":"paragraph","content":[{"type":"text","text":"<a title=\"","marks":[{"type":"code"}]}]},
				{"type":"codeBlock","attrs":{"language":"xml"},"content":[{"type":"text","text":"<svg>\n\n<rect/>\n</svg>"}]},
				{"type":"paragraph","content":[{"type":"text","text":"After"}]}
			]`,
			Losses: []loss{{Kind: LossHTMLBlock, Line: 4}},
		},
		"MDX element in a converted HTML wrapper keeps Markdown lists": {
			Src: "<div>\n\n- item\n\n  ~~~\n  code\n\n<svg>\n\n<rect/>\n</svg>\n\nAfter\n\n</div>",
			MDX: true,
			Content: `[
				{"type":"bulletList","content":[{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"item"}]}]}]},
				{"type":"codeBlock","attrs":{"language":null},"content":[{"type":"text","text":"code\n"}]},
				{"type":"codeBlock","attrs":{"language":"xml"},"content":[{"type":"text","text":"<svg>\n\n<rect/>\n</svg>"}]},
				{"type":"paragraph","content":[{"type":"text","text":"After"}]}
			]`,
			Losses: []loss{
				{Kind: LossHTMLLayout, Line: 1},
				{Kind: LossListItemContent, Line: 3},
				{Kind: LossHTMLBlock, Line: 8},
			},
		},
		"MDX element does not infer a list inside its body": {
			Src:     "<svg>\n- item\n  ~~~\n</svg>\n  ~~~\n\nAfter",
			MDX:     true,
			Content: `[{"type":"codeBlock","attrs":{"language":"xml"},"content":[{"type":"text","text":"<svg>\n- item\n  ~~~\n</svg>\n  ~~~"}]},{"type":"paragraph","content":[{"type":"text","text":"After"}]}]`,
			Losses:  []loss{{Kind: LossHTMLBlock, Line: 1}},
		},
		"MDX element after an unclosed fence in a tab-indented list item": {
			Src:     "-\t<svg>\n\n\t```\n\t</svg>\n\t```\n\n\tAfter",
			MDX:     true,
			Content: "[{\"type\":\"codeBlock\",\"attrs\":{\"language\":\"xml\"},\"content\":[{\"type\":\"text\",\"text\":\"<svg>\"}]},{\"type\":\"codeBlock\",\"attrs\":{\"language\":null},\"content\":[{\"type\":\"text\",\"text\":\"</svg>\"}]},{\"type\":\"paragraph\",\"content\":[{\"type\":\"text\",\"text\":\"After\"}]}]",
			Losses: []loss{
				{Kind: LossHTMLBlock, Line: 1},
				{Kind: LossListItemStart, Line: 1},
				{Kind: LossListItemContent, Line: 1},
			},
		},
		"MDX element after an unclosed fence in a space-indented list item": {
			Src:     "- <svg>\n\n    ```\n    </svg>\n    ```\n\n    After",
			MDX:     true,
			Content: "[{\"type\":\"codeBlock\",\"attrs\":{\"language\":\"xml\"},\"content\":[{\"type\":\"text\",\"text\":\"<svg>\"}]},{\"type\":\"codeBlock\",\"attrs\":{\"language\":null},\"content\":[{\"type\":\"text\",\"text\":\"</svg>\"}]},{\"type\":\"paragraph\",\"content\":[{\"type\":\"text\",\"text\":\"After\"}]}]",
			Losses: []loss{
				{Kind: LossHTMLBlock, Line: 1},
				{Kind: LossListItemStart, Line: 1},
				{Kind: LossListItemContent, Line: 1},
			},
		},
		"MDX element does not treat opening-line remainder as a fence": {
			Src: "<svg>~~~\n<rect/>\n</svg>\n\nAfter",
			MDX: true,
			Content: `[
				{"type":"codeBlock","attrs":{"language":"xml"},"content":[{"type":"text","text":"<svg>~~~\n<rect/>\n</svg>"}]},
				{"type":"paragraph","content":[{"type":"text","text":"After"}]}
			]`,
			Losses: []loss{{Kind: LossHTMLBlock, Line: 1}},
		},
		"MDX element after an unclosed fence in a blockquote": {
			Src: "> ```\n> code\n\n<svg>\n\n<rect/>\n</svg>\n\nAfter",
			MDX: true,
			Content: `[
				{"type":"blockquote","content":[
					{"type":"codeBlock","attrs":{"language":null},"content":[{"type":"text","text":"code"}]}
				]},
				{"type":"codeBlock","attrs":{"language":"xml"},"content":[{"type":"text","text":"<svg>\n\n<rect/>\n</svg>"}]},
				{"type":"paragraph","content":[{"type":"text","text":"After"}]}
			]`,
			Losses: []loss{{Kind: LossHTMLBlock, Line: 4}},
		},
		"MDX element after an unclosed fence in a list item": {
			Src: "- item\n\n  ```\n  code\n\n<svg>\n\n<rect/>\n</svg>\n\nAfter",
			MDX: true,
			Content: `[
				{"type":"bulletList","content":[{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"item"}]}]}]},
				{"type":"codeBlock","attrs":{"language":null},"content":[{"type":"text","text":"code\n"}]},
				{"type":"codeBlock","attrs":{"language":"xml"},"content":[{"type":"text","text":"<svg>\n\n<rect/>\n</svg>"}]},
				{"type":"paragraph","content":[{"type":"text","text":"After"}]}
			]`,
			Losses: []loss{
				{Kind: LossListItemContent, Line: 1},
				{Kind: LossHTMLBlock, Line: 6},
			},
		},
		"Notion callout in MDX": {
			Src:     "<aside>\n💡\n\nRead this.\n</aside>",
			MDX:     true,
			Content: `[{"type":"calloutBlock","attrs":{"icon":"mingcute:bulb-fill"},"content":[{"type":"paragraph","content":[{"type":"text","text":"Read this."}]}]}]`,
		},
		"Details in MDX": {
			Src:     "<details>\n\na\n</details>",
			MDX:     true,
			Content: `[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]`,
			Losses:  []loss{{Kind: LossDetails, Line: 1}},
		},
		"Details with summary in MDX": {
			Src: "<details>\n<summary>More</summary>\n\nbody\n</details>",
			MDX: true,
			Content: `[
				{"type":"paragraph","content":[{"type":"text","text":"More","marks":[{"type":"bold"}]}]},
				{"type":"paragraph","content":[{"type":"text","text":"body"}]}
			]`,
			Losses: []loss{{Kind: LossDetails, Line: 1}},
		},
		"Uppercase component in MDX": {
			Src:     "<Snippet />",
			MDX:     true,
			Content: `[{"type":"paragraph"}]`,
			Losses:  []loss{{Kind: LossComponent, Line: 1}},
		},
		"Inline HTML": {
			Src:     "a <kbd>K</kbd> b <!-- c --> Promise<T>",
			Content: `[{"type":"paragraph","content":[{"type":"text","text":"a K b Promise<T>"}]}]`,
			Losses: []loss{
				{Kind: LossInlineHTML, Line: 1},
				{Kind: LossHTMLComment, Line: 1},
			},
		},
		"Table right after a paragraph": {
			Src: "Results:\n| a |\n|---|",
			Content: `[
				{"type":"paragraph","content":[{"type":"text","text":"Results:"}]},
				{"type":"table","content":[{"type":"tableRow","content":[{"type":"tableHeader","content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]}]}]}
			]`,
		},
		"Table inside a blockquote": {
			Src:     "> | a |\n> |---|",
			Content: `[{"type":"blockquote","content":[{"type":"table","content":[{"type":"tableRow","content":[{"type":"tableHeader","content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]}]}]}]}]`,
		},
		"Table inside a callout": {
			Src: "> [!NOTE]\n> | a |\n> |---|",
			Content: `[{"type":"blockquote","content":[
				{"type":"paragraph","content":[{"type":"text","text":"Note","marks":[{"type":"bold"}]}]},
				{"type":"table","content":[{"type":"tableRow","content":[{"type":"tableHeader","content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]}]}]}
			]}]`,
			Losses: []loss{{Kind: LossCalloutContent, Line: 1}},
		},
		"Table inside a list item": {
			Src: "- a\n\n  | b |\n  |---|",
			Content: `[
				{"type":"bulletList","content":[{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]}]},
				{"type":"table","content":[{"type":"tableRow","content":[{"type":"tableHeader","content":[{"type":"paragraph","content":[{"type":"text","text":"b"}]}]}]}]}
			]`,
			Losses: []loss{{Kind: LossListItemContent, Line: 1}},
		},
		"Footnotes": {
			Src: "a[^1]\n\n[^1]: note",
			Content: `[
				{"type":"paragraph","content":[{"type":"text","text":"a[1]"}]},
				{"type":"orderedList","attrs":{"start":1},"content":[
					{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"note"}]}]}
				]}
			]`,
			Losses: []loss{
				{Kind: LossFootnote, Line: 1},
				{Kind: LossFootnote, Line: 3},
			},
		},
		"Wikilinks": {
			Src: "[[Page]] [[Page#H|Label]] ![[Note]] [[]]",
			Content: `[{"type":"paragraph","content":[
				{"type":"text","text":"Page","marks":[{"type":"link","attrs":{"href":"Page","wikilink":true}}]},
				{"type":"text","text":" "},
				{"type":"text","text":"Label","marks":[{"type":"link","attrs":{"href":"Page#H","wikilink":true}}]},
				{"type":"text","text":" "},
				{"type":"text","text":"Note","marks":[{"type":"link","attrs":{"href":"Note","wikilink":true}}]},
				{"type":"text","text":" [[]]"}
			]}]`,
		},
		"Image embeds": {
			Src: "![[pic.png|300]]\n![[shot.PNG#dark]]",
			Content: `[
				{"type":"imageBlock","attrs":{"src":"pic.png","alt":"","wikilink":true}},
				{"type":"imageBlock","attrs":{"src":"shot.PNG#dark","alt":"","wikilink":true}}
			]`,
		},
		"Image embed with alt text": {
			Src:     "![[pic.png|A diagram]]",
			Content: `[{"type":"imageBlock","attrs":{"src":"pic.png","alt":"A diagram","wikilink":true}}]`,
		},
		"Empty image inside text": {
			Src:     "see ![]() here",
			Content: `[{"type":"paragraph","content":[{"type":"text","text":"see  here"}]}]`,
			Losses:  []loss{{Kind: LossImageInText, Line: 1}},
		},
		"Image embed inside text": {
			Src:     "see ![[pic.png]]",
			Content: `[{"type":"paragraph","content":[{"type":"text","text":"see "},{"type":"text","text":"pic.png","marks":[{"type":"link","attrs":{"href":"pic.png","wikilink":true}}]}]}]`,
			Losses:  []loss{{Kind: LossImageInText, Line: 1}},
		},
		"Brackets that are no wikilink": {
			Src:     "[[a]b]] [[open",
			Content: `[{"type":"paragraph","content":[{"type":"text","text":"[[a]b]] [[open"}]}]`,
		},
		"Nested emphasis of one kind": {
			Src:     "*a *b* c*",
			Content: `[{"type":"paragraph","content":[{"type":"text","text":"a b c","marks":[{"type":"italic"}]}]}]`,
		},
		"White space left at the edges is dropped": {
			Src:     "<!-- c -->\n**x** ",
			Content: `[{"type":"paragraph","content":[{"type":"text","text":"x","marks":[{"type":"bold"}]}]}]`,
			Losses:  []loss{{Kind: LossHTMLComment, Line: 1}},
		},
		"Page name from a formatted H1": {
			Src:     "# A `b` <c@d.e> [[w]] *e*\n\n![f\ng](x.png)",
			Name:    "A b c@d.e w e",
			Content: `[{"type":"imageBlock","attrs":{"src":"x.png","alt":"f g"}}]`,
			Losses:  []loss{{Kind: LossHeadingFormatting, Line: 1}},
		},
		"Footnote definitions nothing refers to": {
			Src:     "a\n\n[^1]: n",
			Content: `[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]`,
			Losses:  []loss{{Kind: LossFootnote, Line: 3}},
		},
		"Footnote that starts with a list": {
			Src: "a[^1]\n\n[^1]:\n    - x",
			Content: `[
				{"type":"paragraph","content":[{"type":"text","text":"a[1]"}]},
				{"type":"orderedList","attrs":{"start":1},"content":[
					{"type":"listItem","content":[
						{"type":"paragraph"},
						{"type":"bulletList","content":[{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"x"}]}]}]}
					]}
				]}
			]`,
			Losses: []loss{
				{Kind: LossFootnote, Line: 1},
				{Kind: LossFootnote, Line: 3},
			},
		},
		"Nested too deep": {
			Src:     strings.Repeat(">", _maxNesting+2) + " a",
			Content: "[" + strings.Repeat(`{"type":"blockquote","content":[`, _maxNesting) + `{"type":"paragraph","content":[{"type":"text","text":"a"}]}` + strings.Repeat("]}", _maxNesting) + "]",
			Losses:  []loss{{Kind: LossNesting, Line: 1}},
		},
		"Thematic break": {
			Src:     "a\n\n***",
			Content: `[{"type":"paragraph","content":[{"type":"text","text":"a"}]},{"type":"horizontalRule"}]`,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			p := convert([]byte(c.Src), c.MDX)

			assert.Equal(t, c.Name, p.Name)
			assert.Equal(t, c.Tags, p.Tags)
			assert.Equal(t, document.BlockNodeDoc, p.Content.Type)
			assert.JSONEq(t, c.Content, blocksJSON(t, p.Content.Content))
			assert.Equal(t, c.Losses, p.Losses)
		})
	}

	for _, name := range []string{"commonmark.md", "github.md", "obsidian.md", "notion.md", "docusaurus.mdx", "mintlify.mdx", "starlight.mdx", "hugo.md", "mkdocs.md", "gitbook.md", "vitepress.md"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			src, err := os.ReadFile("testdata/" + name) //nolint:gosec // the name is one of this package's own fixtures
			require.NoError(t, err)

			assertGolden(t, name, convert(src, path.Ext(name) == ".mdx"))
		})
	}
}

func Test_converter_normalize(t *testing.T) {
	cc := map[string]struct {
		Src    string
		Result string
		Losses []loss
	}{
		"Plain text":      {Src: "a\nb", Result: "a\nb"},
		"Byte order mark": {Src: "\uFEFFa", Result: "a"},
		"CRLF line ends":  {Src: "a\r\nb\r\n", Result: "a\nb\n"},
		"CR line ends":    {Src: "a\r\rb\r", Result: "a\n\nb\n"},
		"Invalid UTF-8":   {Src: "a\xffb", Result: "a\uFFFDb", Losses: []loss{{Kind: LossInvalidUTF8, Line: 1}}},
		"UTF-16":          {Src: "\xff\xfea\x00\r\x00\n\x00b\x00", Result: "a\nb"},
		"NUL":             {Src: "a\x00b", Result: "a\uFFFDb"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			conv := &converter{}

			assert.Equal(t, c.Result, conv.normalize([]byte(c.Src)))
			assert.Equal(t, c.Losses, conv.losses)
		})
	}
}

func Test_converter_splitFrontMatter(t *testing.T) {
	cc := map[string]struct {
		Src    string
		Name   string
		Tags   []string
		Rest   string
		Losses []loss
	}{
		"No front matter": {
			Src:  "x",
			Rest: "x",
		},
		"Empty front matter": {
			Src:  "---\n---\nx",
			Rest: "\n\nx",
		},
		"Title only": {
			Src:  "---\ntitle: ' T '\n---\nx",
			Name: "T",
			Rest: "\n\n\nx",
		},
		"Title and other keys": {
			Src:    "---\ntitle: T\nauthor: a\n---\nx",
			Name:   "T",
			Rest:   "\n\n\n\nx",
			Losses: []loss{{Kind: LossFrontMatterKeys, Line: 1}},
		},
		"Tags only": {
			Src:  "---\ntags: [a, b]\n---\nx",
			Tags: []string{"a", "b"},
			Rest: "\n\n\nx",
		},
		"Tags one per line": {
			Src:  "---\ntags:\n  - a\n  - b\n---\nx",
			Tags: []string{"a", "b"},
			Rest: "\n\n\n\n\nx",
		},
		"Tags as one name": {
			Src:  "---\ntags: a\n---\nx",
			Tags: []string{"a"},
			Rest: "\n\n\nx",
		},
		"Tags split on commas": {
			Src:  "---\ntags: a, b\n---\nx",
			Tags: []string{"a", "b"},
			Rest: "\n\n\nx",
		},
		"Tags without a value": {
			Src:  "---\ntags:\n---\nx",
			Rest: "\n\n\nx",
		},
		"Tags and other keys": {
			Src:    "---\ntags: [a]\nauthor: b\n---\nx",
			Tags:   []string{"a"},
			Rest:   "\n\n\n\nx",
			Losses: []loss{{Kind: LossFrontMatterKeys, Line: 1}},
		},
		"Tags partly skipped": {
			Src:    "---\ntags: [a, {b: c}]\n---\nx",
			Tags:   []string{"a"},
			Rest:   "\n\n\nx",
			Losses: []loss{{Kind: LossFrontMatterKeys, Line: 1}},
		},
		"Tags of the wrong type": {
			Src:    "---\ntags: {a: b}\n---\nx",
			Rest:   "\n\n\nx",
			Losses: []loss{{Kind: LossFrontMatterKeys, Line: 1}},
		},
		"Title that is not text": {
			Src:    "---\ntitle: 2024\n---\nx",
			Rest:   "\n\n\nx",
			Losses: []loss{{Kind: LossFrontMatterKeys, Line: 1}},
		},
		"Invalid YAML": {
			Src:    "---\n: [\n---\nx",
			Rest:   "---\n: [\n---\nx",
			Losses: []loss{{Kind: LossInvalidFrontMatter, Line: 1}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			conv := &converter{}

			name, tags, rest := conv.splitFrontMatter(c.Src)
			assert.Equal(t, c.Name, name)
			assert.Equal(t, c.Tags, tags)
			assert.Equal(t, c.Rest, rest)
			assert.Equal(t, c.Losses, conv.losses)
		})
	}
}

func Test_converter_addLoss(t *testing.T) {
	t.Parallel()

	c := &converter{}

	c.addLoss(LossComment, 3)
	c.addLoss(LossFootnote, 1)

	assert.Equal(t, []loss{{Kind: LossComment, Line: 3}, {Kind: LossFootnote, Line: 1}}, c.losses)
}

func Test_converter_line(t *testing.T) {
	conv, root := parse("a[^1]\n\nb\n\n[^1]: note")

	cc := map[string]struct {
		Node   ast.Node
		Result int
	}{
		"Node with a position":           {Node: root.FirstChild().NextSibling(), Result: 3},
		"Node added after parsing":       {Node: find[*east.FootnoteList](t, root), Result: 5},
		"Node with no position or child": {Node: east.NewFootnoteBacklink(1), Result: 1},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, conv.line(c.Node))
		})
	}
}

func Test_converter_block(t *testing.T) {
	cc := map[string]struct {
		Src    string
		Result string
	}{
		"Paragraph":      {Src: "a", Result: `[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]`},
		"Heading":        {Src: "## a", Result: `[{"type":"heading","attrs":{"level":2},"content":[{"type":"text","text":"a"}]}]`},
		"Thematic break": {Src: "***", Result: `[{"type":"horizontalRule"}]`},
		"Blockquote":     {Src: "> a", Result: `[{"type":"blockquote","content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]}]`},
		"Admonition":     {Src: "!!! note\n    a", Result: `[{"type":"calloutBlock","attrs":{"icon":"mingcute:information-fill"},"content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]}]`},
		"List":           {Src: "- a", Result: `[{"type":"bulletList","content":[{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]}]}]`},
		"Fenced code":    {Src: "```go\na\n```", Result: `[{"type":"codeBlock","attrs":{"language":"go"},"content":[{"type":"text","text":"a"}]}]`},
		"Indented code":  {Src: "    a", Result: `[{"type":"codeBlock","attrs":{"language":null},"content":[{"type":"text","text":"a"}]}]`},
		"HTML block":     {Src: "<table>a</table>", Result: `[{"type":"codeBlock","attrs":{"language":"xml"},"content":[{"type":"text","text":"<table>a</table>"}]}]`},
		"Table":          {Src: "| a |\n|---|", Result: `[{"type":"table","content":[{"type":"tableRow","content":[{"type":"tableHeader","content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]}]}]}]`},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			conv, root := parse(c.Src)

			assert.JSONEq(t, c.Result, blocksJSON(t, conv.block(root.FirstChild())))
		})
	}
}

func Test_converter_children(t *testing.T) {
	t.Parallel()

	c, root := parse("> a\n>\n> b")

	assert.JSONEq(t, `[
		{"type":"paragraph","content":[{"type":"text","text":"a"}]},
		{"type":"paragraph","content":[{"type":"text","text":"b"}]}
	]`, blocksJSON(t, c.children(root.FirstChild())))
}

func Test_converter_flatten(t *testing.T) {
	t.Parallel()

	c, root := parse("> a\n>\n> - b\n>\n>   > c\n> -\n> - d\n>\n>   ## e")

	assert.JSONEq(t, `[
		{"type":"paragraph","content":[{"type":"text","text":"a"}]},
		{"type":"paragraph","content":[{"type":"text","text":"b"}]},
		{"type":"paragraph","content":[{"type":"text","text":"c"}]},
		{"type":"paragraph","content":[{"type":"text","text":"d"}]},
		{"type":"heading","attrs":{"level":2},"content":[{"type":"text","text":"e"}]}
	]`, blocksJSON(t, c.flatten(root.FirstChild())))
	assert.Equal(t, []loss{{Kind: LossNesting, Line: 1}}, c.losses)
}

func Test_converter_heading(t *testing.T) {
	cc := map[string]struct {
		Src    string
		Result string
		Losses []loss
	}{
		"Plain heading": {
			Src:    "### a",
			Result: `[{"type":"heading","attrs":{"level":3},"content":[{"type":"text","text":"a"}]}]`,
		},
		"Formatted heading": {
			Src:    "# a *b*",
			Result: `[{"type":"heading","attrs":{"level":1},"content":[{"type":"text","text":"a b"}]}]`,
			Losses: []loss{{Kind: LossHeadingFormatting, Line: 1}},
		},
		"Empty heading": {
			Src:    "#",
			Result: `[{"type":"heading","attrs":{"level":1}}]`,
		},
		"Deep heading": {
			Src:    "\n##### `a` b",
			Result: `[{"type":"paragraph","content":[{"type":"text","text":"a","marks":[{"type":"code"}]},{"type":"text","text":" b","marks":[{"type":"bold"}]}]}]`,
			Losses: []loss{{Kind: LossHeadingLevel, Line: 2}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			conv, root := parse(c.Src)

			h := find[*ast.Heading](t, root)
			assert.JSONEq(t, c.Result, blocksJSON(t, []document.Block{conv.heading(h)}))
			assert.Equal(t, c.Losses, conv.losses)
		})
	}
}

func Test_converter_blockquote(t *testing.T) {
	cc := map[string]struct {
		Src    string
		Result string
		Losses []loss
	}{
		"Plain quote": {
			Src:    "> a\n> b",
			Result: `[{"type":"blockquote","content":[{"type":"paragraph","content":[{"type":"text","text":"a b"}]}]}]`,
		},
		"Quote that starts with a list": {
			Src:    "> - a",
			Result: `[{"type":"blockquote","content":[{"type":"bulletList","content":[{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]}]}]}]`,
		},
		"Alert": {
			Src:    "> [!TIP] Title\n> a",
			Result: `[{"type":"calloutBlock","attrs":{"icon":"mingcute:bulb-fill"},"content":[{"type":"paragraph","content":[{"type":"text","text":"Title","marks":[{"type":"bold"}]}]},{"type":"paragraph","content":[{"type":"text","text":"a"}]}]}]`,
			Losses: []loss{{Kind: LossCalloutTitle, Line: 1}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			conv, root := parse(c.Src)

			assert.JSONEq(t, c.Result, blocksJSON(t, conv.blockquote(find[*ast.Blockquote](t, root))))
			assert.Equal(t, c.Losses, conv.losses)
		})
	}
}

func Test_converter_headingText(t *testing.T) {
	cc := map[string]struct {
		Src    string
		Result string
		Losses []loss
	}{
		"Plain heading": {Src: "# A b", Result: "A b"},
		"Formatted heading": {
			Src:    "# A **b**",
			Result: "A b",
			Losses: []loss{{Kind: LossHeadingFormatting, Line: 1}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			conv, root := parse(c.Src)

			assert.Equal(t, c.Result, conv.headingText(find[*ast.Heading](t, root)))
			assert.Equal(t, c.Losses, conv.losses)
		})
	}
}

func Test_converter_list(t *testing.T) {
	cc := map[string]struct {
		Src    string
		Result string
		Losses []loss
	}{
		"Bullet list": {
			Src:    "- a",
			Result: `[{"type":"bulletList","content":[{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]}]}]`,
		},
		"Ordered list from a later number": {
			Src:    "7. a",
			Result: `[{"type":"orderedList","attrs":{"start":7},"content":[{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]}]}]`,
		},
		"Task and plain runs": {
			Src: "- a\n- [x] b\n- c",
			Result: `[
				{"type":"bulletList","content":[{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]}]},
				{"type":"taskList","content":[{"type":"taskItem","attrs":{"checked":true},"content":[{"type":"paragraph","content":[{"type":"text","text":"b"}]}]}]},
				{"type":"bulletList","content":[{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"c"}]}]}]}
			]`,
			Losses: []loss{{Kind: LossMixedTaskList, Line: 1}},
		},
		"Ordered task list": {
			Src:    "1. [ ] a",
			Result: `[{"type":"taskList","content":[{"type":"taskItem","attrs":{"checked":false},"content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]}]}]`,
			Losses: []loss{{Kind: LossOrderedTaskList, Line: 1}},
		},
		"Item that starts with a quote": {
			Src:    "- > a",
			Result: `[{"type":"blockquote","content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]}]`,
			Losses: []loss{{Kind: LossListItemStart, Line: 1}, {Kind: LossListItemContent, Line: 1}},
		},
		"Item with code under it": {
			Src: "1. a\n\n   ```\n   x\n   ```\n2. b\n3. c",
			Result: `[
				{"type":"orderedList","attrs":{"start":1},"content":[{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]}]},
				{"type":"codeBlock","attrs":{"language":null},"content":[{"type":"text","text":"x"}]},
				{"type":"orderedList","attrs":{"start":1},"content":[
					{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"b"}]}]},
					{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"c"}]}]}
				]}
			]`,
			Losses: []loss{{Kind: LossListItemContent, Line: 1}},
		},
		"Task item with a second paragraph": {
			Src: "- [ ] a\n\n  b\n- c",
			Result: `[
				{"type":"taskList","content":[{"type":"taskItem","attrs":{"checked":false},"content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]}]},
				{"type":"paragraph","content":[{"type":"text","text":"b"}]},
				{"type":"bulletList","content":[{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"c"}]}]}]}
			]`,
			Losses: []loss{{Kind: LossListItemContent, Line: 1}, {Kind: LossMixedTaskList, Line: 1}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			conv, root := parse(c.Src)

			assert.JSONEq(t, c.Result, blocksJSON(t, conv.list(find[*ast.List](t, root))))
			assert.Equal(t, c.Losses, conv.losses)
		})
	}
}

func Test_converter_listItem(t *testing.T) {
	cc := map[string]struct {
		Src    string
		Result string
		Rest   string
		Losses []loss
	}{
		"Plain item": {
			Src:    "- a",
			Result: `{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]}`,
		},
		"Item with a nested list and a paragraph": {
			Src:    "- a\n  - b\n\n  c",
			Result: `{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]},{"type":"bulletList","content":[{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"b"}]}]}]}]}`,
			Rest:   `{"type":"paragraph","content":[{"type":"text","text":"c"}]}`,
			Losses: []loss{{Kind: LossListItemContent, Line: 1}},
		},
		"Task item": {
			Src:    "- [x] a",
			Result: `{"type":"taskItem","attrs":{"checked":true},"content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]}`,
		},
		"Empty item": {
			Src:    "-",
			Result: `{"type":"listItem","content":[{"type":"paragraph"}]}`,
		},
		"Item that starts with code": {
			Src:    "\n-     code",
			Result: `{"type":"listItem","content":[{"type":"paragraph"}]}`,
			Rest:   `{"type":"codeBlock","attrs":{"language":null},"content":[{"type":"text","text":"code"}]}`,
			Losses: []loss{{Kind: LossListItemStart, Line: 2}, {Kind: LossListItemContent, Line: 2}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			conv, root := parse(c.Src)

			item, rest := conv.listItem(find[*ast.ListItem](t, root))
			assert.JSONEq(t, "["+c.Result+"]", blocksJSON(t, []document.Block{item}))
			assert.JSONEq(t, "["+c.Rest+"]", blocksJSON(t, orNoBlocks(rest)))
			assert.Equal(t, c.Losses, conv.losses)
		})
	}
}

func Test_converter_newList(t *testing.T) {
	cc := map[string]struct {
		Src    string
		Task   bool
		Result string
	}{
		"Task list":    {Src: "1. a", Task: true, Result: `[{"type":"taskList"}]`},
		"Ordered list": {Src: "1. a", Result: `[{"type":"orderedList","attrs":{"start":5}}]`},
		"Bullet list":  {Src: "- a", Result: `[{"type":"bulletList"}]`},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			conv, root := parse(c.Src)

			list := conv.newList(find[*ast.List](t, root), c.Task, 5)
			assert.JSONEq(t, c.Result, blocksJSON(t, []document.Block{list}))
		})
	}
}

func Test_converter_fencedCode(t *testing.T) {
	cc := map[string]struct {
		Src    string
		Result string
		Losses []loss
	}{
		"No info": {
			Src:    "```\na\n```",
			Result: `{"type":"codeBlock","attrs":{"language":null},"content":[{"type":"text","text":"a"}]}`,
		},
		"Info with no language": {
			Src:    "```linenums=1\na\n```",
			Result: `{"type":"codeBlock","attrs":{"language":null},"content":[{"type":"text","text":"a"}]}`,
			Losses: []loss{{Kind: LossFenceAttributes, Line: 1}},
		},
		"Mermaid": {
			Src:    "```Mermaid\ngraph\n```",
			Result: `{"type":"mermaidBlock","content":[{"type":"text","text":"graph"}]}`,
		},
		"Outline mermaid": {
			Src:    "```mermaidjs\ngraph\n```",
			Result: `{"type":"mermaidBlock","content":[{"type":"text","text":"graph"}]}`,
		},
		"Language alias": {
			Src:    "```yml\na: 1\n```",
			Result: `{"type":"codeBlock","attrs":{"language":"yaml"},"content":[{"type":"text","text":"a: 1"}]}`,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			conv, root := parse(c.Src)

			block := conv.fencedCode(find[*ast.FencedCodeBlock](t, root))
			assert.JSONEq(t, "["+c.Result+"]", blocksJSON(t, []document.Block{block}))
			assert.Equal(t, c.Losses, conv.losses)
		})
	}
}

func Test_converter_htmlBlock(t *testing.T) {
	cc := map[string]struct {
		Src    string
		Result string
		Losses []loss
	}{
		"Block": {
			Src:    "<p>a</p>",
			Result: `[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]`,
			Losses: []loss{{Kind: LossHTMLLayout, Line: 1}},
		},
		"Block with a closing line": {
			Src:    "<pre>\na\n</pre>",
			Result: `[{"type":"codeBlock","attrs":{"language":"xml"},"content":[{"type":"text","text":"<pre>\na\n</pre>"}]}]`,
			Losses: []loss{{Kind: LossHTMLBlock, Line: 1}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			conv, root := parse(c.Src)

			blocks := conv.htmlBlock(find[*ast.HTMLBlock](t, root))
			if blocks == nil {
				blocks = []document.Block{}
			}

			assert.JSONEq(t, c.Result, blocksJSON(t, blocks))
			assert.Equal(t, c.Losses, conv.losses)
		})
	}
}

func Test_converter_html(t *testing.T) {
	cc := map[string]struct {
		Raw    string
		Result string
		Losses []loss
	}{
		"Blank": {
			Raw:    "\n  \n",
			Result: `[]`,
		},
		"Comment": {
			Raw:    "<!-- a -->",
			Result: `[]`,
			Losses: []loss{{Kind: LossHTMLComment, Line: 3}},
		},
		"Code that holds a paragraph": {
			Raw:    "<code>\n<p><b>a</b> <a href=\"/x\">b</a></p>\n</code>",
			Result: `[{"type":"paragraph","content":[{"type":"text","text":"a ","marks":[{"type":"code"}]},{"type":"text","text":"b","marks":[{"type":"link","attrs":{"href":"/x"}}]}]}]`,
			Losses: []loss{{Kind: LossCodeInLink, Line: 3}, {Kind: LossCodeWithMark, Line: 3}, {Kind: LossHTMLLayout, Line: 3}},
		},
		"Comment followed by more HTML": {
			Raw:    "<!-- a --> <b>b</b> -->",
			Result: `[{"type":"paragraph","content":[{"type":"text","text":"b","marks":[{"type":"bold"}]},{"type":"text","text":" --\u003e"}]}]`,
			Losses: []loss{{Kind: LossHTMLComment, Line: 3}, {Kind: LossHTMLLayout, Line: 3}},
		},
		"Two comments": {
			Raw:    "<!-- a --><!-- b -->",
			Result: `[]`,
			Losses: []loss{{Kind: LossHTMLComment, Line: 3}, {Kind: LossHTMLComment, Line: 3}},
		},
		"README header": {
			Raw:    "<p align=\"center\">\n  <img src=\"logo.png\" width=\"200\">\n</p>",
			Result: `[{"type":"imageBlock","attrs":{"src":"logo.png","alt":""}}]`,
			Losses: []loss{{Kind: LossHTMLLayout, Line: 3}},
		},
		"HTML that does not convert": {
			Raw:    "\n<div><a href=\"javascript:x\">a</a><table></table></div>\n",
			Result: `[{"type":"codeBlock","attrs":{"language":"xml"},"content":[{"type":"text","text":"<div><a href=\"javascript:x\">a</a><table></table></div>"}]}]`,
			Losses: []loss{{Kind: LossHTMLBlock, Line: 3}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			conv := &converter{}

			assert.JSONEq(t, c.Result, blocksJSON(t, orNoBlocks(conv.html(c.Raw, 3))))
			assert.Equal(t, c.Losses, conv.losses)
		})
	}
}

func Test_converter_table(t *testing.T) {
	cc := map[string]struct {
		Src    string
		Result string
	}{
		"Header only": {
			Src:    "| a |\n|---|",
			Result: `{"type":"table","content":[{"type":"tableRow","content":[{"type":"tableHeader","content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]}]}]}`,
		},
		"Aligned columns and a short row": {
			Src: "| a | b |\n|:-:|--:|\n| 1 |",
			Result: `{"type":"table","content":[
				{"type":"tableRow","content":[
					{"type":"tableHeader","attrs":{"align":"center"},"content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]}]},
					{"type":"tableHeader","attrs":{"align":"right"},"content":[{"type":"paragraph","content":[{"type":"text","text":"b"}]}]}
				]},
				{"type":"tableRow","content":[
					{"type":"tableCell","attrs":{"align":"center"},"content":[{"type":"paragraph","content":[{"type":"text","text":"1"}]}]},
					{"type":"tableCell","attrs":{"align":"right"},"content":[{"type":"paragraph"}]}
				]}
			]}`,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			conv, root := parse(c.Src)

			block := conv.table(find[*east.Table](t, root))
			assert.JSONEq(t, "["+c.Result+"]", blocksJSON(t, []document.Block{block}))
		})
	}
}

func Test_converter_tableCell(t *testing.T) {
	cc := map[string]struct {
		Src    string
		Align  east.Alignment
		Result string
		Losses []loss
	}{
		"Text": {
			Src:    "| **a** b |\n|---|",
			Align:  east.AlignLeft,
			Result: `{"type":"tableHeader","content":[{"type":"paragraph","content":[{"type":"text","text":"a","marks":[{"type":"bold"}]},{"type":"text","text":" b"}]}]}`,
		},
		"Empty cell": {
			Src:    "| |\n|---|",
			Align:  east.AlignNone,
			Result: `{"type":"tableHeader","content":[{"type":"paragraph"}]}`,
		},
		"Line breaks": {
			Src:    "| a<br>b<br><br>c |\n|---|",
			Align:  east.AlignCenter,
			Result: `{"type":"tableHeader","attrs":{"align":"center"},"content":[{"type":"paragraph","content":[{"type":"text","text":"a"}]},{"type":"paragraph","content":[{"type":"text","text":"b"}]},{"type":"paragraph"},{"type":"paragraph","content":[{"type":"text","text":"c"}]}]}`,
		},
		"Image": {
			Src:    "| ![a](i.png) |\n|---|",
			Align:  east.AlignRight,
			Result: `{"type":"tableHeader","attrs":{"align":"right"},"content":[{"type":"paragraph","content":[{"type":"text","text":"a","marks":[{"type":"link","attrs":{"href":"i.png"}}]}]}]}`,
			Losses: []loss{{Kind: LossImageInText, Line: 1}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			conv, root := parse(c.Src)

			cell := conv.tableCell(find[*east.TableCell](t, root), document.BlockNodeTableHeader, c.Align)
			assert.JSONEq(t, "["+c.Result+"]", blocksJSON(t, []document.Block{cell}))
			assert.Equal(t, c.Losses, conv.losses)
		})
	}
}

func Test_converter_footnotes(t *testing.T) {
	t.Parallel()

	c, root := parse("a[^1][^2]\n\n[^1]: one\n[^2]: two")

	blocks := c.footnotes(find[*east.FootnoteList](t, root))
	assert.JSONEq(t, `[{"type":"orderedList","attrs":{"start":1},"content":[
		{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"one"}]}]},
		{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"two"}]}]}
	]}]`, blocksJSON(t, blocks))
	assert.Equal(t, []loss{{Kind: LossFootnote, Line: 3}}, c.losses)
}

func Test_converter_lineOf(t *testing.T) {
	conv, _ := parse("ab\ncd\n")

	cc := map[string]struct {
		Offset int
		Result int
	}{
		"Start of the first line":    {Offset: 0, Result: 1},
		"Line end of the first line": {Offset: 2, Result: 1},
		"Start of the second line":   {Offset: 3, Result: 2},
		"Empty last line":            {Offset: 6, Result: 3},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, conv.lineOf(c.Offset))
		})
	}
}

func Test_newBlock(t *testing.T) {
	t.Parallel()

	content := []document.Block{{Type: document.BlockNodeText, Text: "a"}}

	b := newBlock(document.BlockNodeHeading, document.Attributes{document.AttrLevel: 2}, content)
	assert.Equal(t, document.BlockNodeHeading, b.Type)
	assert.Equal(t, content, b.Content)
	assert.Equal(t, 2, b.Attrs[document.AttrLevel])

	uid, ok := b.UID()
	require.True(t, ok)
	assert.Len(t, uid, strutil.NanoIDLength)

	other, _ := newBlock(document.BlockNodeParagraph, nil, nil).UID()
	assert.NotEqual(t, uid, other)
}

func Test_newCodeBlock(t *testing.T) {
	cc := map[string]struct {
		Type   document.BlockNodeType
		Lang   any
		Code   string
		Result string
	}{
		"Code with a language": {
			Type:   document.BlockNodeCodeBlock,
			Lang:   "go",
			Code:   "a\n",
			Result: `{"type":"codeBlock","attrs":{"language":"go"},"content":[{"type":"text","text":"a"}]}`,
		},
		"Empty code": {
			Type:   document.BlockNodeCodeBlock,
			Result: `{"type":"codeBlock","attrs":{"language":null}}`,
		},
		"Mermaid has no language": {
			Type:   document.BlockNodeMermaidBlock,
			Lang:   "x",
			Code:   "graph",
			Result: `{"type":"mermaidBlock","content":[{"type":"text","text":"graph"}]}`,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.JSONEq(t, "["+c.Result+"]", blocksJSON(t, []document.Block{newCodeBlock(c.Type, c.Lang, c.Code)}))
		})
	}
}

func Test_newTextContent(t *testing.T) {
	marks := []document.Mark{{Type: _markBold}}

	cc := map[string]struct {
		Text   string
		Result []document.Block
	}{
		"Empty text": {Text: "", Result: nil},
		"Text":       {Text: "a", Result: []document.Block{{Type: document.BlockNodeText, Text: "a", Marks: marks}}},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, newTextContent(c.Text, marks))
		})
	}
}

func Test_orEmptyParagraph(t *testing.T) {
	cc := map[string]struct {
		Blocks []document.Block
		Result string
	}{
		"Blocks":    {Blocks: []document.Block{newBlock(document.BlockNodeHorizontalRule, nil, nil)}, Result: `[{"type":"horizontalRule"}]`},
		"No blocks": {Result: `[{"type":"paragraph"}]`},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.JSONEq(t, c.Result, blocksJSON(t, orEmptyParagraph(c.Blocks)))
		})
	}
}

func Test_startWithParagraph(t *testing.T) {
	cc := map[string]struct {
		Blocks []document.Block
		Result string
	}{
		"Starts with a paragraph": {
			Blocks: []document.Block{newBlock(document.BlockNodeParagraph, nil, nil), newBlock(document.BlockNodeBulletList, nil, nil)},
			Result: `[{"type":"paragraph"},{"type":"bulletList"}]`,
		},
		"Starts with a list": {
			Blocks: []document.Block{newBlock(document.BlockNodeBulletList, nil, nil)},
			Result: `[{"type":"paragraph"},{"type":"bulletList"}]`,
		},
		"No blocks": {
			Result: `[{"type":"paragraph"}]`,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.JSONEq(t, c.Result, blocksJSON(t, startWithParagraph(c.Blocks)))
		})
	}
}

func Test_isContainer(t *testing.T) {
	cc := map[string]struct {
		Src    string
		Result bool
	}{
		"Blockquote": {Src: "> a", Result: true},
		"List":       {Src: "- a", Result: true},
		"Admonition": {Src: "!!! note\n    a", Result: true},
		"Paragraph":  {Src: "a"},
		"Heading":    {Src: "## a"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			_, root := parse(c.Src)

			assert.Equal(t, c.Result, isContainer(root.FirstChild()))
		})
	}
}

func Test_taskState(t *testing.T) {
	cc := map[string]struct {
		Src     string
		Checked bool
		Task    bool
	}{
		"Plain item":     {Src: "- a"},
		"Empty item":     {Src: "-"},
		"Open task":      {Src: "- [ ] a", Task: true},
		"Completed task": {Src: "- [x] a", Checked: true, Task: true},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			_, root := parse(c.Src)

			checked, task := taskState(find[*ast.ListItem](t, root))
			assert.Equal(t, c.Checked, checked)
			assert.Equal(t, c.Task, task)
		})
	}
}

func Test_infoFields(t *testing.T) {
	cc := map[string]struct {
		Info   string
		Result []string
	}{
		"Empty":                   {Info: "", Result: nil},
		"Language":                {Info: "go", Result: []string{"go"}},
		"Language and options":    {Info: "go linenums", Result: []string{"go", "linenums"}},
		"Options on the language": {Info: "ts{2,4} title", Result: []string{"ts", "{2,4}", "title"}},
		"Option after a colon":    {Info: "js:line-numbers", Result: []string{"js", ":line-numbers"}},
		"Attribute form":          {Info: "{ .sh .no-copy }", Result: []string{"sh", ".no-copy"}},
		"Attribute form no class": {Info: "{ title=x }", Result: []string{"", "title=x"}},
		"Key value only":          {Info: "title=\"a b\"", Result: []string{"", "title=\"a", "b\""}},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, infoFields(c.Info))
		})
	}
}

func Test_blockText(t *testing.T) {
	t.Parallel()

	c, root := parse("```\na\nb\n```")

	assert.Equal(t, "a\nb\n", blockText(find[*ast.FencedCodeBlock](t, root), c.src))
}

func Test_unescape(t *testing.T) {
	cc := map[string]struct {
		Raw    string
		Result string
	}{
		"Plain text":       {Raw: "a b", Result: "a b"},
		"Backslash escape": {Raw: `\*a\*`, Result: "*a*"},
		"Entities":         {Raw: "&amp; &#9; &lt;", Result: "& \t <"},
		"Escaped entity":   {Raw: `\&amp;`, Result: "&amp;"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, unescape([]byte(c.Raw)))
		})
	}
}

func Test_plainText(t *testing.T) {
	cc := map[string]struct {
		Src    string
		Result string
	}{
		"Formatting":     {Src: "a *b* `c`", Result: "a b c"},
		"Line breaks":    {Src: "a\nb\\\nc", Result: "a b c"},
		"Autolink":       {Src: "<a@b.c>", Result: "a@b.c"},
		"Wikilink":       {Src: "[[a|b]]", Result: "b"},
		"Link and image": {Src: "[a](u) ![b](i)", Result: "a b"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			conv, root := parse(c.Src)

			assert.Equal(t, c.Result, plainText(root, conv.src))
		})
	}
}

func Test_lineStarts(t *testing.T) {
	cc := map[string]struct {
		Src    string
		Result []int
	}{
		"Empty source": {Src: "", Result: []int{0}},
		"Lines":        {Src: "ab\n\ncd", Result: []int{0, 3, 4}},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, lineStarts([]byte(c.Src)))
		})
	}
}

// parse returns a converter for src and the document goldmark parses
// from it.
func parse(src string) (*converter, ast.Node) {
	c := &converter{src: []byte(src), lineStarts: lineStarts([]byte(src))}

	return c, _parser.Parse(text.NewReader(c.src))
}

// find returns the first node of type T in n or below it.
func find[T ast.Node](t *testing.T, n ast.Node) T {
	t.Helper()

	var (
		found T
		ok    bool
	)

	err := ast.Walk(n, func(child ast.Node, entering bool) (ast.WalkStatus, error) {
		if v, is := child.(T); entering && is {
			found, ok = v, true

			return ast.WalkStop, nil
		}

		return ast.WalkContinue, nil
	})
	require.NoError(t, err)
	require.True(t, ok, "no %T below the node", found)

	return found
}

// blocksJSON returns the JSON of blocks with every uid removed, and fails
// when a block that is not text has none.
func blocksJSON(t *testing.T, blocks []document.Block) string {
	t.Helper()

	raw, err := json.Marshal(blocks)
	require.NoError(t, err)

	var decoded []map[string]any
	require.NoError(t, json.Unmarshal(raw, &decoded))

	for _, b := range decoded {
		dropUIDs(t, b)
	}

	out, err := json.Marshal(decoded)
	require.NoError(t, err)

	return string(out)
}

// assertGolden compares p with the golden file of the fixture name in
// testdata. A conversion change is meant to be reviewed as a golden diff,
// so UPDATE_GOLDEN rewrites the file.
func assertGolden(t *testing.T, name string, p page) {
	t.Helper()

	var content any
	require.NoError(t, json.Unmarshal([]byte(blocksJSON(t, p.Content.Content)), &content))

	got, err := json.MarshalIndent(map[string]any{
		"name":    p.Name,
		"losses":  append([]loss{}, p.Losses...),
		"content": content,
	}, "", "  ")
	require.NoError(t, err)

	got = append(got, '\n')
	golden := "testdata/" + name + ".json"

	if os.Getenv("UPDATE_GOLDEN") != "" {
		require.NoError(t, os.WriteFile(golden, got, 0o600))

		return
	}

	want, err := os.ReadFile(golden) //nolint:gosec // the name is one of this package's own fixtures
	require.NoError(t, err)
	assert.Equal(t, string(want), string(got))
}

// dropUIDs removes the uid of b and of every block below it.
func dropUIDs(t *testing.T, b map[string]any) {
	t.Helper()

	if b["type"] != "text" {
		attrs, ok := b["attrs"].(map[string]any)
		require.True(t, ok, "block %v has no attributes", b["type"])
		require.NotEmpty(t, attrs["uid"], "block %v has no uid", b["type"])

		delete(attrs, "uid")

		if len(attrs) == 0 {
			delete(b, "attrs")
		}
	}

	content, ok := b["content"].([]any)
	if !ok {
		return
	}

	for _, child := range content {
		dropUIDs(t, child.(map[string]any))
	}
}

func Test_frontMatterTags(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Value  any
		Result []string
		All    bool
	}{
		"No value": {
			All: true,
		},
		"List": {
			Value:  []any{"a", "b"},
			Result: []string{"a", "b"},
			All:    true,
		},
		"One name": {
			Value:  "a",
			Result: []string{"a"},
			All:    true,
		},
		"Names split on commas": {
			Value:  "a, b,c",
			Result: []string{"a", "b", "c"},
			All:    true,
		},
		"Commas inside a list item": {
			Value:  []any{"a, b"},
			Result: []string{"a, b"},
			All:    true,
		},
		"White space and a leading hash": {
			Value:  []any{" #a ", "##b", "# c"},
			Result: []string{"a", "#b", "c"},
			All:    true,
		},
		"Nested name": {
			Value:  []any{"area/team"},
			Result: []string{"area/team"},
			All:    true,
		},
		"Empty names": {
			Value:  "a, , #",
			Result: []string{"a"},
			All:    true,
		},
		"Names that differ only in case": {
			Value:  []any{"Ops", "ops", "OPS"},
			Result: []string{"Ops"},
			All:    true,
		},
		"Numbers": {
			Value:  []any{2024, 1.5},
			Result: []string{"2024", "1.5"},
			All:    true,
		},
		"Name too long": {
			Value:  []any{"a", strings.Repeat("é", tag.MaxNameLength+1)},
			Result: []string{"a"},
		},
		"Longest name": {
			Value:  []any{strings.Repeat("é", tag.MaxNameLength)},
			Result: []string{strings.Repeat("é", tag.MaxNameLength)},
			All:    true,
		},
		"Item that is not a name": {
			Value:  []any{"a", true, map[string]any{"b": "c"}, nil},
			Result: []string{"a"},
		},
		"Value of the wrong type": {
			Value: map[string]any{"a": "b"},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			tags, all := frontMatterTags(c.Value)

			assert.Equal(t, c.Result, tags)
			assert.Equal(t, c.All, all)
		})
	}
}
