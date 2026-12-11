// Package markdown converts Markdown files into document content. What
// has no node in the editor is changed or dropped and reported as a Loss.
package markdown

import (
	"bufio"
	"bytes"
	"fmt"
	stdhtml "html"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/tag"
	"github.com/oxynote/oxynote/server/core/pkg/strutil"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"
	"go.yaml.in/yaml/v3"
)

const (
	// _markBold is the bold mark's type.
	_markBold = "bold"

	// _markItalic is the italic mark's type.
	_markItalic = "italic"

	// _markStrike is the strikethrough mark's type.
	_markStrike = "strike"

	// _markCode is the inline code mark's type. The schema lets it share
	// text with no other mark.
	_markCode = "code"

	// _markLink is the link mark's type.
	_markLink = "link"

	// _attrHref is a link mark's target.
	_attrHref = "href"

	// _attrWikilink marks a link or image that names a page or file, not
	// a path. Link resolution removes it.
	_attrWikilink = "wikilink"

	// _maxHeadingLevel is the deepest heading level the editor has.
	_maxHeadingLevel = 3

	// _maxNesting is how deep blockquotes, lists and callouts may hold
	// each other. Each level costs stack, so deeper content is flattened.
	_maxNesting = 64
)

var (
	// _listTypes lists the types of list blocks.
	_listTypes = []document.BlockNodeType{
		document.BlockNodeBulletList,
		document.BlockNodeOrderedList,
		document.BlockNodeTaskList,
	}

	// _parser parses CommonMark with the GFM extensions, footnotes,
	// wikilinks and the callout syntaxes of the common docs sites.
	_parser = goldmark.New(goldmark.WithExtensions(
		extension.GFM,
		extension.Footnote,
		_callouts,
		_wikilinks,
		_footnoteDefinitions,
		_templateTags,
		_comments,
		_highlights,
		_components,
	)).Parser()

	// _frontMatter matches a YAML front matter block at the very start.
	_frontMatter = regexp.MustCompile(`\A---[ \t]*\n((?s:.*?\n)?)---[ \t]*(?:\n|\z)`)

	// _mdxModule matches the start of an MDX import or export block.
	_mdxModule = regexp.MustCompile(`^(import|export)\s`)

	// _infoAttribute matches a fence info word that is a key=value pair
	// and not a language.
	_infoAttribute = regexp.MustCompile(`^[\w-]+=`)

	// _tocMarker matches the [[toc]] line that VitePress and other
	// markdown-it sites replace with a table of contents.
	_tocMarker = regexp.MustCompile(`(?i)^[ \t]*\[\[toc\]\][ \t]*\n?$`)
)

// page is one converted Markdown file.
type page struct {
	// Name specifies the front matter title, or else the leading H1, which
	// then leaves the content. It is empty when there is neither.
	Name string

	// Tags specifies the tag names the front matter gives, each once.
	Tags []string

	// Content specifies the converted document.
	Content document.RootBlock

	// Losses specifies where the conversion changed or dropped something,
	// in the order it found them.
	Losses []loss
}

// converter holds the state of one file's conversion.
type converter struct {
	// src is the Markdown source with its front matter blanked out.
	src []byte

	// lineStarts holds the offset of each line's first byte.
	lineStarts []int

	// losses collects the losses found so far.
	losses []loss

	// highlightLines records the lines a highlight loss was already
	// reported for.
	highlightLines map[int]bool

	// depth counts the containers around the block being converted.
	depth int

	// mdx indicates an MDX page, where a tag with a capital is a
	// component and {/* */} is a comment.
	mdx bool
}

// convert converts one Markdown file. In an MDX file, the import and
// export blocks are left out.
func convert(src []byte, mdx bool) page {
	c := &converter{mdx: mdx}

	name, tags, content := c.splitFrontMatter(c.normalize(src))

	c.src = []byte(refLinks(content))
	c.lineStarts = lineStarts(c.src)

	var blocks []document.Block

	pc := parser.NewContext()

	root := _parser.Parse(text.NewReader(c.src), parser.WithContext(pc))
	for n := root.FirstChild(); n != nil; n = n.NextSibling() {
		if h, ok := n.(*ast.Heading); ok && h.Level == 1 && name == "" && len(blocks) == 0 {
			name = c.headingText(h)

			continue
		}

		// MDX reads a top-level block that starts with import or export as
		// JavaScript, which has no place in a page.
		if mdx && n.Kind() == ast.KindParagraph && _mdxModule.Match(c.src[n.Lines().At(0).Start:]) {
			c.addLoss(LossMDXModule, c.line(n))

			continue
		}

		blocks = append(blocks, c.block(n)...)
	}

	c.reportDroppedFootnotes(root, pc)

	return page{
		Name: name,
		Tags: tags,
		Content: document.RootBlock{
			Type:    document.BlockNodeDoc,
			Content: orEmptyParagraph(blocks),
		},
		Losses: c.losses,
	}
}

// normalize returns src as UTF-8 text without a byte order mark, with LF
// line ends in place of CRLF and lone CR, and with every byte that is not
// valid UTF-8 replaced. A file
// saved as UTF-16, as Windows Notepad does, is decoded first. NUL is
// replaced too, as CommonMark asks, because Postgres refuses it in JSON.
func (c *converter) normalize(src []byte) string {
	content, ok := strutil.DecodeUTF16(src)
	if !ok {
		content = string(src)
	}

	content = strings.ReplaceAll(strings.ReplaceAll(strings.TrimPrefix(content, "\uFEFF"), "\r\n", "\n"), "\r", "\n")
	if !utf8.ValidString(content) {
		c.addLoss(LossInvalidUTF8, 1)

		content = strings.ToValidUTF8(content, "\uFFFD")
	}

	return strings.ReplaceAll(content, "\x00", "\uFFFD")
}

// splitFrontMatter returns the front matter title and tags, and the source
// with the front matter blanked out, so line numbers hold.
func (c *converter) splitFrontMatter(src string) (string, []string, string) {
	m := _frontMatter.FindStringSubmatchIndex(src)
	if m == nil {
		return "", nil, src
	}

	var fields map[string]any
	if err := yaml.Unmarshal([]byte(src[m[2]:m[3]]), &fields); err != nil {
		c.addLoss(LossInvalidFrontMatter, 1)

		return "", nil, src
	}

	// a title that is not text, such as a year, stays among the
	// reported keys.
	title, ok := fields["title"].(string)
	if ok {
		delete(fields, "title")
	}

	// tags that were only partly imported stay among the reported keys.
	tags, ok := frontMatterTags(fields["tags"])
	if ok {
		delete(fields, "tags")
	}

	if len(fields) > 0 {
		c.addLoss(LossFrontMatterKeys, 1)
	}

	return strings.TrimSpace(title), tags, strings.Repeat("\n", strings.Count(src[:m[1]], "\n")) + src[m[1]:]
}

// addLoss records a loss of kind on line.
func (c *converter) addLoss(kind LossKind, line int) {
	c.losses = append(c.losses, loss{Kind: kind, Line: line})
}

// addHighlightLoss records a highlight loss once per line.
func (c *converter) addHighlightLoss(n ast.Node) {
	line := c.line(n)

	if c.highlightLines == nil {
		c.highlightLines = make(map[int]bool)
	}

	if c.highlightLines[line] {
		return
	}

	c.highlightLines[line] = true
	c.addLoss(LossHighlight, line)
}

// line returns the 1-based line n starts on. A node added after parsing
// has no position, so its first child's counts.
func (c *converter) line(n ast.Node) int {
	for n.Pos() < 0 && n.FirstChild() != nil {
		n = n.FirstChild()
	}

	return c.lineOf(max(n.Pos(), 0))
}

// block converts one block node.
func (c *converter) block(n ast.Node) []document.Block {
	if isContainer(n) {
		if c.depth == _maxNesting {
			return c.flatten(n)
		}

		c.depth++
		defer func() { c.depth-- }()
	}

	switch n := n.(type) {
	case *ast.Paragraph:
		if n.Lines().Len() == 1 && _tocMarker.MatchString(blockText(n, c.src)) {
			c.addLoss(LossTableOfContents, c.line(n))

			return nil
		}

		return c.paragraphs(c.inlines(n, nil))
	case *ast.TextBlock:
		return c.paragraphs(c.inlines(n, nil))
	case *ast.Heading:
		return []document.Block{c.heading(n)}
	case *ast.ThematicBreak:
		return []document.Block{newBlock(document.BlockNodeHorizontalRule, nil, nil)}
	case *ast.Blockquote:
		return c.blockquote(n)
	case *admonition:
		return c.admonition(n)
	case *ast.List:
		return c.list(n)
	case *ast.FencedCodeBlock:
		return []document.Block{c.fencedCode(n)}
	case *ast.CodeBlock:
		return []document.Block{newCodeBlock(document.BlockNodeCodeBlock, nil, blockText(n, c.src))}
	case *ast.HTMLBlock:
		return c.htmlBlock(n)
	case *east.Table:
		return []document.Block{c.table(n)}
	case *east.FootnoteList:
		return c.footnotes(n)
	case *templateTag:
		return c.templateTag(n)
	case *component:
		return c.component(n)
	case *comment:
		c.addLoss(LossComment, c.line(n))

		return nil
	default:
		// NOCOV: link reference definitions are already resolved into
		// their links, and every other block the parser makes has a case.
		return nil
	}
}

// children converts the child blocks of n.
func (c *converter) children(n ast.Node) []document.Block {
	var blocks []document.Block

	for child := n.FirstChild(); child != nil; child = child.NextSibling() {
		blocks = append(blocks, c.block(child)...)
	}

	return blocks
}

// flatten converts the blocks inside container n as one flat run. It
// walks the tree in a loop, not by recursion, so depth costs no stack.
func (c *converter) flatten(n ast.Node) []document.Block {
	c.addLoss(LossNesting, c.line(n))

	var blocks []document.Block

	for child := n.FirstChild(); child != nil; {
		if !isContainer(child) {
			blocks = append(blocks, c.block(child)...)
		} else if child.HasChildren() {
			child = child.FirstChild()

			continue
		}

		for child != n && child.NextSibling() == nil {
			child = child.Parent()
		}

		if child == n {
			break
		}

		child = child.NextSibling()
	}

	return blocks
}

// heading converts a heading. A level the editor does not have becomes a
// bold paragraph.
func (c *converter) heading(n *ast.Heading) document.Block {
	if n.Level > _maxHeadingLevel {
		c.addLoss(LossHeadingLevel, c.line(n))

		return newBlock(document.BlockNodeParagraph, nil, withBold(c.textNodes(c.inlines(n, nil))))
	}

	return newBlock(document.BlockNodeHeading, document.Attributes{document.AttrLevel: n.Level}, newTextContent(c.headingText(n), nil))
}

// headingText returns the text of a heading, which keeps no formatting.
func (c *converter) headingText(n *ast.Heading) string {
	nodes := c.textNodes(c.inlines(n, nil))

	var sb strings.Builder

	for _, t := range nodes {
		sb.WriteString(t.Text)
	}

	if slices.ContainsFunc(nodes, func(t document.Block) bool { return len(t.Marks) > 0 }) {
		c.addLoss(LossHeadingFormatting, c.line(n))
	}

	return sb.String()
}

// blockquote converts a blockquote, or the GitHub alert or Obsidian
// callout written as one.
func (c *converter) blockquote(n *ast.Blockquote) []document.Block {
	first, ok := n.FirstChild().(*ast.Paragraph)
	if !ok {
		return []document.Block{newBlock(document.BlockNodeBlockquote, nil, orEmptyParagraph(c.children(n)))}
	}

	runs := c.inlines(first, nil)

	head, title, rest, alert := alertMarker(runs)
	if !alert {
		rest = runs
	}

	body := c.paragraphs(rest)
	for child := first.NextSibling(); child != nil; child = child.NextSibling() {
		body = append(body, c.block(child)...)
	}

	if !alert {
		return []document.Block{newBlock(document.BlockNodeBlockquote, nil, orEmptyParagraph(body))}
	}

	return c.callout(head.kind, c.textNodes(title), head.fold, c.line(n), body)
}

// list converts a list. A list that mixes task and plain items becomes
// one list per run of the same kind. The blocks an item moves out end the
// list, and the items after them start a new one.
func (c *converter) list(n *ast.List) []document.Block {
	var (
		blocks []document.Block
		mixed  bool
		tasks  bool
	)

	current, start := -1, n.Start

	for item := n.FirstChild(); item != nil; item = item.NextSibling() {
		li, rest := c.listItem(item)

		task := li.Type == document.BlockNodeTaskItem
		if item != n.FirstChild() && task != tasks && !mixed {
			c.addLoss(LossMixedTaskList, c.line(n))

			mixed = true
		}

		// an item whose content all moved out leaves no empty item behind.
		emptied := len(rest) > 0 && len(li.Content) == 1 && len(li.Content[0].Content) == 0

		if !emptied {
			if current < 0 || task != tasks {
				blocks = append(blocks, c.newList(n, task, start))
				current = len(blocks) - 1
			}

			blocks[current].Content = append(blocks[current].Content, li)
		}

		tasks = task
		start++

		// the items after the blocks that moved out start a new list,
		// which counts from 1.
		if len(rest) > 0 {
			blocks = append(blocks, rest...)
			current, start = -1, 1
		}
	}

	if n.IsOrdered() && slices.ContainsFunc(blocks, func(l document.Block) bool { return l.Type == document.BlockNodeTaskList }) {
		c.addLoss(LossOrderedTaskList, c.line(n))
	}

	return blocks
}

// listItem converts a list item into a task item when it starts with a
// check box, and a plain item otherwise. The editor's item holds one
// paragraph and the lists under it, so the blocks after them are returned
// apart, to follow the list.
func (c *converter) listItem(item ast.Node) (document.Block, []document.Block) {
	content := c.children(item)
	if len(content) > 0 && content[0].Type != document.BlockNodeParagraph {
		c.addLoss(LossListItemStart, c.line(item))
	}

	content = startWithParagraph(content)

	kept := 1
	for kept < len(content) && slices.Contains(_listTypes, content[kept].Type) {
		kept++
	}

	content, rest := content[:kept], content[kept:]
	if len(rest) > 0 {
		c.addLoss(LossListItemContent, c.line(item))
	}

	if checked, task := taskState(item); task {
		return newBlock(document.BlockNodeTaskItem, document.Attributes{document.AttrChecked: checked}, content), rest
	}

	return newBlock(document.BlockNodeListItem, nil, content), rest
}

// newList returns an empty list of the kind n and task call for. An
// ordered list counts from start.
func (c *converter) newList(n *ast.List, task bool, start int) document.Block {
	switch {
	case task:
		return newBlock(document.BlockNodeTaskList, nil, nil)
	case n.IsOrdered():
		return newBlock(document.BlockNodeOrderedList, document.Attributes{document.AttrStart: start}, nil)
	default:
		return newBlock(document.BlockNodeBulletList, nil, nil)
	}
}

// fencedCode converts a fenced code block. A mermaid fence becomes a
// diagram, and so does a mermaidjs fence, which Outline writes.
func (c *converter) fencedCode(n *ast.FencedCodeBlock) document.Block {
	var info []string
	if n.Info != nil {
		info = infoFields(unescape(n.Info.Segment.Value(c.src)))
	}

	code := blockText(n, c.src)

	if len(info) > 1 {
		c.addLoss(LossFenceAttributes, c.line(n))
	}

	switch {
	case len(info) == 0 || info[0] == "":
		return newCodeBlock(document.BlockNodeCodeBlock, nil, code)
	case strings.EqualFold(info[0], "mermaid"), strings.EqualFold(info[0], "mermaidjs"):
		return newCodeBlock(document.BlockNodeMermaidBlock, nil, code)
	default:
		return newCodeBlock(document.BlockNodeCodeBlock, pickerLanguage(info[0]), code)
	}
}

// htmlBlock converts an HTML block.
func (c *converter) htmlBlock(n *ast.HTMLBlock) []document.Block {
	raw := blockText(n, c.src)
	if n.HasClosure() {
		raw += string(n.ClosureLine.Value(c.src))
	}

	return c.html(raw, c.line(n))
}

// html converts HTML into the blocks it shows, or else into an HTML code
// block. A lone comment is dropped.
func (c *converter) html(raw string, line int) []document.Block {
	raw = strings.Trim(raw, "\n")

	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}

	if strings.HasPrefix(trimmed, "<!--") && strings.Index(trimmed, "-->") == len(trimmed)-len("-->") {
		c.addLoss(LossHTMLComment, line)

		return nil
	}

	// a README header converts, and keeps its text, links and images.
	// The losses of a failed attempt are dropped with it.
	losses := len(c.losses)
	if blocks, ok := c.htmlContent(raw, line); ok {
		return blocks
	}

	c.losses = c.losses[:losses]
	c.addLoss(LossHTMLBlock, line)

	return []document.Block{newCodeBlock(document.BlockNodeCodeBlock, "xml", raw)}
}

// table converts a table. Its first row is the header row, and each cell
// takes the alignment of its column.
func (c *converter) table(n *east.Table) document.Block {
	var rows []document.Block

	for row := n.FirstChild(); row != nil; row = row.NextSibling() {
		typ := document.BlockNodeTableCell
		if row.Kind() == east.KindTableHeader {
			typ = document.BlockNodeTableHeader
		}

		var cells []document.Block

		for cell := row.FirstChild(); cell != nil; cell = cell.NextSibling() {
			cells = append(cells, c.tableCell(cell, typ, n.Alignments[len(cells)]))
		}

		rows = append(rows, newBlock(document.BlockNodeTableRow, nil, cells))
	}

	return newBlock(document.BlockNodeTable, nil, rows)
}

// tableCell converts a cell of type typ in a column aligned by align. A
// cell holds only lines of text, so each line break starts a line and an
// image becomes a link to it.
func (c *converter) tableCell(n ast.Node, typ document.BlockNodeType, align east.Alignment) document.Block {
	var (
		lines []document.Block
		start int
	)

	runs := c.inlines(n, nil)

	for i := 0; i <= len(runs); i++ {
		if i < len(runs) && !runs[i].hard {
			continue
		}

		lines = append(lines, newBlock(document.BlockNodeParagraph, nil, c.textNodes(runs[start:i])))
		start = i + 1
	}

	var attrs document.Attributes

	switch align {
	case east.AlignCenter:
		attrs = document.Attributes{document.AttrAlign: "center"}
	case east.AlignRight:
		attrs = document.Attributes{document.AttrAlign: "right"}
	case east.AlignLeft, east.AlignNone:
	}

	return newBlock(typ, attrs, lines)
}

// footnotes converts the footnote definitions into a numbered list at the
// end of the page.
func (c *converter) footnotes(n *east.FootnoteList) []document.Block {
	c.addLoss(LossFootnote, c.line(n))

	var items []document.Block

	for f := n.FirstChild(); f != nil; f = f.NextSibling() {
		items = append(items, newBlock(document.BlockNodeListItem, nil, startWithParagraph(c.children(f))))
	}

	return []document.Block{newBlock(document.BlockNodeOrderedList, document.Attributes{document.AttrStart: 1}, items)}
}

// lineOf returns the 1-based line of offset.
func (c *converter) lineOf(offset int) int {
	return sort.SearchInts(c.lineStarts, offset+1)
}

// newBlock returns a block of type typ with a new uid.
func newBlock(typ document.BlockNodeType, attrs document.Attributes, content []document.Block) document.Block {
	all := document.Attributes{document.AttrUID: strutil.NanoID()}
	maps.Copy(all, attrs)

	return document.Block{Type: typ, Attrs: all, Content: content}
}

// newCodeBlock returns a code block or a mermaid block holding code. A code
// block's language is nil when the fence names none.
func newCodeBlock(typ document.BlockNodeType, lang any, code string) document.Block {
	var attrs document.Attributes
	if typ == document.BlockNodeCodeBlock {
		attrs = document.Attributes{document.AttrLanguage: lang}
	}

	return newBlock(typ, attrs, newTextContent(strings.TrimSuffix(code, "\n"), nil))
}

// newTextContent returns s as one text node with marks, or none when s is
// empty.
func newTextContent(s string, marks []document.Mark) []document.Block {
	if s == "" {
		return nil
	}

	return []document.Block{{Type: document.BlockNodeText, Text: s, Marks: marks}}
}

// orEmptyParagraph returns blocks, or one empty paragraph when there are none.
func orEmptyParagraph(blocks []document.Block) []document.Block {
	if len(blocks) == 0 {
		return []document.Block{newBlock(document.BlockNodeParagraph, nil, nil)}
	}

	return blocks
}

// startWithParagraph returns blocks with an empty paragraph in front when
// they do not start with one, as a list item needs.
func startWithParagraph(blocks []document.Block) []document.Block {
	if len(blocks) > 0 && blocks[0].Type == document.BlockNodeParagraph {
		return blocks
	}

	return append([]document.Block{newBlock(document.BlockNodeParagraph, nil, nil)}, blocks...)
}

// isContainer reports whether n is a block that holds other blocks.
func isContainer(n ast.Node) bool {
	switch n.(type) {
	case *ast.Blockquote, *ast.List, *ast.ListItem, *admonition, *component, *east.FootnoteList, *east.Footnote:
		return true
	default:
		return false
	}
}

// taskState reports whether a list item is a task and whether it is
// checked.
func taskState(item ast.Node) (bool, bool) {
	first := item.FirstChild()
	if first == nil {
		return false, false
	}

	box, ok := first.FirstChild().(*east.TaskCheckBox)
	if !ok {
		return false, false
	}

	return box.IsChecked, true
}

// infoFields splits a fence info string into the language and the rest.
// The language is empty when the string starts with key=value.
func infoFields(info string) []string {
	fields := strings.Fields(info)
	if len(fields) == 0 {
		return nil
	}

	if _infoAttribute.MatchString(fields[0]) {
		return append([]string{""}, fields...)
	}

	if !strings.HasPrefix(fields[0], "{") {
		// VitePress writes options right after the language, as in ts{2,4}
		// or js:line-numbers.
		if i := strings.IndexAny(fields[0], "{:"); i > 0 {
			return append([]string{fields[0][:i], fields[0][i:]}, fields[1:]...)
		}

		return fields
	}

	inner := strings.Fields(strings.Trim(strings.TrimSpace(info), "{}"))
	for i, w := range inner {
		if strings.HasPrefix(w, ".") {
			return append([]string{w[1:]}, slices.Delete(inner, i, i+1)...)
		}
	}

	return append([]string{""}, inner...)
}

// blockText returns the lines of a leaf block such as a code block.
func blockText(n ast.Node, src []byte) string {
	var sb strings.Builder

	lines := n.Lines()
	for i := range lines.Len() {
		seg := lines.At(i)
		sb.Write(seg.Value(src))
	}

	return sb.String()
}

// unescape resolves the backslash escapes and entities in b, the same way
// goldmark's HTML renderer does.
func unescape(b []byte) string {
	var buf bytes.Buffer

	w := bufio.NewWriter(&buf)
	html.DefaultWriter.Write(w, b)

	if err := w.Flush(); err != nil {
		// NOCOV: a bytes.Buffer never fails a write.
		return string(b)
	}

	return stdhtml.UnescapeString(buf.String())
}

// plainText returns the visible text below n.
func (c *converter) plainText(n ast.Node) string {
	var sb strings.Builder

	for child := n.FirstChild(); child != nil; child = child.NextSibling() {
		switch child := child.(type) {
		case *ast.Text:
			sb.WriteString(unescape(child.Segment.Value(c.src)))

			if child.SoftLineBreak() || child.HardLineBreak() {
				sb.WriteByte(' ')
			}
		case *ast.CodeSpan:
			sb.WriteString(codeSpanValue(child, c.src))
		case *ast.AutoLink:
			sb.Write(child.Label(c.src))
		case *wikilink:
			sb.WriteString(child.text())
		case *inlineHighlight:
			c.addHighlightLoss(child)

			sb.WriteString(child.span)
		default:
			sb.WriteString(c.plainText(child))
		}
	}

	return sb.String()
}

// lineStarts returns the offset of each line's first byte in src.
func lineStarts(src []byte) []int {
	starts := []int{0}

	for i, b := range src {
		if b == '\n' {
			starts = append(starts, i+1)
		}
	}

	return starts
}

// frontMatterTags returns the tag names a front matter tags value gives,
// and whether every item became one. A string is split on commas, as
// Obsidian reads it. Empty names and names that differ only in case are
// dropped.
func frontMatterTags(v any) ([]string, bool) {
	var items []any

	switch v := v.(type) {
	case nil:
		return nil, true
	case string:
		for item := range strings.SplitSeq(v, ",") {
			items = append(items, item)
		}
	case []any:
		items = v
	default:
		return nil, false
	}

	var tags []string

	seen := map[string]bool{}
	all := true

	for _, item := range items {
		var name string

		switch item := item.(type) {
		case string:
			name = item
		case int, float64:
			name = fmt.Sprint(item)
		default:
			all = false

			continue
		}

		name = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(name), "#"))
		key := strings.ToLower(name)

		if name == "" || seen[key] {
			continue
		}

		if utf8.RuneCountInString(name) > tag.MaxNameLength {
			all = false

			continue
		}

		tags = append(tags, name)
		seen[key] = true
	}

	return tags, all
}
