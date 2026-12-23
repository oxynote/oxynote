package markdown

import (
	stdhtml "html"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

const (
	// _defaultCalloutIcon is the callout's own default icon, used for a
	// callout type that has none of its own.
	_defaultCalloutIcon = "lucide:text"

	// _calloutParserPriority runs the callout parsers before the
	// paragraph parser, so an opening line never becomes text.
	_calloutParserPriority = 150

	// _maxOpeningIndent is the most spaces an opening line may start
	// with. Four make it indented code.
	_maxOpeningIndent = 3

	// _mkdocsBodyIndent is how far a MkDocs admonition's body is
	// indented.
	_mkdocsBodyIndent = 4

	// _gitbookCloser stands for a GitBook hint's closing line.
	_gitbookCloser = "endhint"

	// _asideCloser stands for the closing line of a Notion callout.
	_asideCloser = "</aside>"

	// _detailsCloser stands for the closing line of an HTML details
	// element.
	_detailsCloser = "</details>"

	// _asideKind is the callout type of a Notion callout whose emoji
	// names none.
	_asideKind = "note"
)

var (
	// _calloutKindIcons maps the callout types of GitHub, Obsidian,
	// MkDocs, Docusaurus and GitBook to the picker icon closest to each.
	_calloutKindIcons = map[string]string{
		"abstract":  "mingcute:notebook-fill",
		"attention": "mingcute:warning-fill",
		"bug":       "mingcute:bug-fill",
		"caution":   "mingcute:alert-octagon-fill",
		"check":     "mingcute:check-circle-fill",
		"cite":      "mingcute:quote-left-fill",
		"danger":    "mingcute:alert-octagon-fill",
		"done":      "mingcute:check-circle-fill",
		"error":     "mingcute:alert-octagon-fill",
		"example":   "mingcute:flask-fill",
		"fail":      "mingcute:close-circle-fill",
		"failure":   "mingcute:close-circle-fill",
		"faq":       "mingcute:question-fill",
		"help":      "mingcute:question-fill",
		"hint":      "mingcute:bulb-fill",
		"important": "mingcute:alert-diamond-fill",
		"info":      "mingcute:information-fill",
		"missing":   "mingcute:close-circle-fill",
		"note":      "mingcute:information-fill",
		"question":  "mingcute:question-fill",
		"quote":     "mingcute:quote-left-fill",
		"success":   "mingcute:check-circle-fill",
		"summary":   "mingcute:notebook-fill",
		"tip":       "mingcute:bulb-fill",
		"tldr":      "mingcute:notebook-fill",
		"todo":      "mingcute:task-fill",
		"warning":   "mingcute:warning-fill",
	}

	// _calloutChildren lists the blocks a callout may hold.
	_calloutChildren = []document.BlockNodeType{
		document.BlockNodeParagraph,
		document.BlockNodeBulletList,
		document.BlockNodeOrderedList,
		document.BlockNodeTaskList,
	}

	// _alertMarker matches the first line of a GitHub alert or an
	// Obsidian callout: [!type], a fold sign, then a title.
	_alertMarker = regexp.MustCompile(`^\[!([A-Za-z][\w-]*)\]([+-]?)(?:[ \t]+(.*))?$`)

	// _mkdocsOpen matches the opening line of a MkDocs admonition.
	_mkdocsOpen = regexp.MustCompile(`^(!!!|\?\?\?\+?)[ \t]+([A-Za-z0-9_-]+)(?:[ \t]+[A-Za-z0-9_-]+)*(?:[ \t]+"(.*)")?[ \t]*$`)

	// _mkdocsTabOpen matches the opening line of a MkDocs content tab.
	_mkdocsTabOpen = regexp.MustCompile(`^===!?[ \t]+"(.*)"[ \t]*$`)

	// _docusaurusOpen matches the opening line of a Docusaurus
	// admonition.
	_docusaurusOpen = regexp.MustCompile(`^(:{3,})[ \t]*([A-Za-z]+)(?:\[(.*)\]|[ \t]+(.*))?[ \t]*$`)

	// _gitbookOpen matches the opening line of a GitBook hint.
	_gitbookOpen = regexp.MustCompile(`^\{%[ \t]*hint[ \t]+style=["']([A-Za-z]+)["'][ \t]*%\}[ \t]*$`)

	// _gitbookClose matches the closing line of a GitBook hint.
	_gitbookClose = regexp.MustCompile(`^[ \t]*\{%[ \t]*endhint[ \t]*%\}[ \t]*$`)

	// _asideOpen matches the opening line of a Notion callout. Notion
	// writes the callout's emoji after the tag, and sometimes the whole
	// callout on one line. The tag is lowercase, since <Aside> is a
	// component.
	_asideOpen = regexp.MustCompile(`^<aside(?:\s[^>]*)?>[ \t]*(.*?)(</aside>)?[ \t]*$`)

	// _detailsOpen matches the opening line of an HTML details element,
	// with its summary when it shares the line.
	_detailsOpen = regexp.MustCompile(`^<details(?:\s[^>]*)?>[ \t]*(?:<summary(?:\s[^>]*)?>(.*)</summary>)?[ \t]*$`)

	// _summaryStart matches an HTML summary element at the start of an
	// HTML block.
	_summaryStart = regexp.MustCompile(`(?is)^[ \t]*<summary(?:\s[^>]*)?>(.*?)</summary>`)

	// _htmlTag matches one HTML tag.
	_htmlTag = regexp.MustCompile(`<[^>]*>`)

	// _htmlClose matches the closing line of a Notion callout or an HTML
	// details element.
	_htmlClose = regexp.MustCompile(`^[ \t]*(</aside>|</details>)[ \t]*$`)

	// _asideEmojiKinds maps the emoji a Notion callout starts with to
	// the callout type closest to it. A variation selector after the
	// emoji is ignored.
	_asideEmojiKinds = map[string]string{
		"💡": "tip",
		"⚠": "warning",
		"ℹ": "info",
		"❗": "important",
		"‼": "important",
		"🚨": "danger",
		"⛔": "danger",
		"❌": "error",
		"✅": "success",
		"📝": "note",
		"📌": "note",
		"❓": "question",
	}

	// _docusaurusClose matches a line that can close a Docusaurus
	// admonition.
	_docusaurusClose = regexp.MustCompile(`^[ \t]*(:{3,})[ \t]*$`)

	// _codeFence matches the marker that opens or closes a fenced code
	// block.
	_codeFence = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})")

	// _kindAdmonition is the node kind of admonition.
	_kindAdmonition = ast.NewNodeKind("Admonition")

	// _fencesKey keys the state of the fenced admonitions in the parser
	// context.
	_fencesKey = parser.NewContextKey()

	// _callouts is the goldmark extension that parses admonitions.
	_callouts goldmark.Extender = callouts{}
)

// marker is the head of a callout: its type, its fold state and its
// title.
type marker struct {
	// kind is the lowercase callout type, such as note or warning.
	kind string

	// title is the title written after the type, if any.
	title string

	// fold is "-" for a callout that starts folded, "+" for one that
	// starts open and can fold, and empty otherwise.
	fold string
}

// admonition is a callout in one of the docs-site syntaxes, or a MkDocs
// content tab.
type admonition struct {
	ast.BaseBlock

	// marker is the admonition's type, title and fold state.
	marker marker

	// tab indicates a MkDocs content tab.
	tab bool

	// aside indicates a Notion callout, written as an HTML aside.
	aside bool

	// details indicates an HTML details element. Its title is the
	// summary.
	details bool
}

// Kind returns the admonition's node kind.
func (n *admonition) Kind() ast.NodeKind {
	return _kindAdmonition
}

// Dump writes the admonition for goldmark's debug output.
func (n *admonition) Dump(src []byte, level int) {
	ast.DumpHelper(n, src, level, map[string]string{"Kind": n.marker.kind, "Title": n.marker.title}, nil)
}

// fences is the state the fenced admonitions share during one parse.
type fences struct {
	// closers maps each closer, as closerOf returns it, to the
	// offsets of the lines that hold it, in order.
	closers map[string][]int

	// open maps each open admonition to its state.
	open map[ast.Node]*openFence

	// components maps each open component to its state.
	components map[ast.Node]*openComponent
}

// openFence is the state of one open fenced admonition.
type openFence struct {
	// closer is the closer it waits for, as closerOf returns it.
	closer string

	// code is the marker of the code fence its body is in, if any. A
	// closing line there is code.
	code string

	// nested counts the open admonitions in its body that wait for the
	// same closer.
	nested int

	// closed indicates an admonition that closes on its opening line.
	closed bool
}

// indentedParser parses MkDocs admonitions and content tabs: an opening
// line, then a body indented by four spaces.
type indentedParser struct{}

// Trigger returns the characters an opening line starts with.
func (indentedParser) Trigger() []byte {
	return []byte{'!', '?', '='}
}

// Open starts an admonition when the line opens one.
func (indentedParser) Open(_ ast.Node, reader text.Reader, _ parser.Context) (ast.Node, parser.State) {
	line, _ := reader.PeekLine()

	width, pos := util.IndentWidth(line, reader.LineOffset())
	if width > _maxOpeningIndent {
		return nil, parser.NoChildren
	}

	opening := strings.TrimRight(string(line[pos:]), "\n")
	n := &admonition{}

	switch m := _mkdocsOpen.FindStringSubmatch(opening); {
	case m != nil:
		n.marker = marker{kind: strings.ToLower(m[2]), title: m[3]}

		switch m[1] {
		case "???":
			n.marker.fold = "-"
		case "???+":
			n.marker.fold = "+"
		}
	case _mkdocsTabOpen.MatchString(opening):
		n.tab = true
		n.marker.title = _mkdocsTabOpen.FindStringSubmatch(opening)[1]
	default:
		return nil, parser.NoChildren
	}

	reader.AdvanceToEOL()

	return n, parser.HasChildren
}

// Continue keeps the admonition open while its lines are blank or
// indented by four spaces.
func (indentedParser) Continue(_ ast.Node, reader text.Reader, _ parser.Context) parser.State {
	line, _ := reader.PeekLine()
	if util.IsBlank(line) {
		reader.AdvanceToEOL()

		return parser.Continue | parser.HasChildren
	}

	if width, _ := util.IndentWidth(line, reader.LineOffset()); width < _mkdocsBodyIndent {
		return parser.Close
	}

	pos, padding := util.IndentPosition(line, reader.LineOffset(), _mkdocsBodyIndent)
	reader.AdvanceAndSetPadding(pos, padding)

	return parser.Continue | parser.HasChildren
}

// Close does nothing: the admonition is complete when it closes.
func (indentedParser) Close(ast.Node, text.Reader, parser.Context) {}

// CanInterruptParagraph reports that an opening line ends a paragraph.
func (indentedParser) CanInterruptParagraph() bool {
	return true
}

// CanAcceptIndentedLine reports that an indented line opens nothing.
func (indentedParser) CanAcceptIndentedLine() bool {
	return false
}

// fencedParser parses Docusaurus admonitions, GitBook hints, Notion
// callouts and HTML details elements: an opening line, a body, and a
// closing line.
type fencedParser struct{}

// Trigger returns the characters an opening line starts with.
func (fencedParser) Trigger() []byte {
	return []byte{':', '{', '<'}
}

// Open starts an admonition when the line opens one and a closing line
// for it follows. An opening line with no closing line stays text.
func (fencedParser) Open(parent ast.Node, reader text.Reader, pc parser.Context) (ast.Node, parser.State) {
	if tooDeep(parent) {
		return nil, parser.NoChildren
	}

	line, seg := reader.PeekLine()

	width, pos := util.IndentWidth(line, reader.LineOffset())
	if width > _maxOpeningIndent {
		return nil, parser.NoChildren
	}

	n, closer := openerOf(string(line[pos:]))
	if n == nil {
		return nil, parser.NoChildren
	}

	state := fenceState(pc, reader.Source())

	// a Notion callout's content starts after its tag, on the same line.
	if n.aside {
		m := _asideOpen.FindStringSubmatchIndex(strings.TrimRight(string(line[pos:]), "\n"))

		closed := m[4] >= 0
		if !closed && !state.closedAfter(closer, seg.Start) {
			return nil, parser.NoChildren
		}

		state.open[n] = &openFence{closer: closer, closed: closed}

		reader.Advance(pos + m[2])

		return n, parser.HasChildren
	}

	if !state.closedAfter(closer, seg.Start) {
		return nil, parser.NoChildren
	}

	state.open[n] = &openFence{closer: closer}

	reader.AdvanceToEOL()

	return n, parser.HasChildren
}

// Continue keeps the admonition open until its closing line. A closing
// line inside a fenced code block of the body is code, and one that
// closes an admonition nested in the body is left to it.
func (fencedParser) Continue(node ast.Node, reader text.Reader, pc parser.Context) parser.State {
	line, _ := reader.PeekLine()

	open := fenceState(pc, reader.Source()).open[node]
	if open.closed {
		return parser.Close
	}

	if open.passCodeFence(string(line)) || open.code != "" {
		return parser.Continue | parser.HasChildren
	}

	if _, closer := openerOf(strings.TrimLeft(string(line), " \t")); closer == open.closer {
		open.nested++

		return parser.Continue | parser.HasChildren
	}

	if closerOf(string(line)) != open.closer {
		return parser.Continue | parser.HasChildren
	}

	if open.nested > 0 {
		open.nested--

		return parser.Continue | parser.HasChildren
	}

	reader.AdvanceToEOL()

	return parser.Close
}

// Close forgets the admonition's state.
func (fencedParser) Close(node ast.Node, reader text.Reader, pc parser.Context) {
	delete(fenceState(pc, reader.Source()).open, node)
}

// CanInterruptParagraph reports that an opening line ends a paragraph.
func (fencedParser) CanInterruptParagraph() bool {
	return true
}

// CanAcceptIndentedLine reports that an indented line opens nothing.
func (fencedParser) CanAcceptIndentedLine() bool {
	return false
}

// passCodeFence notes a line that opens or closes a fenced code block in
// the body, and reports whether the line was one.
func (o *openFence) passCodeFence(line string) bool {
	m := _codeFence.FindStringSubmatch(line)
	if m == nil {
		return false
	}

	// a closing fence holds nothing after its marker. A fence line with
	// an info string inside the block is code.
	switch marker := m[1]; {
	case o.code == "":
		o.code = marker
	case marker[0] == o.code[0] && len(marker) >= len(o.code) && strings.TrimSpace(line[len(m[0]):]) == "":
		o.code = ""
	}

	return true
}

// openerOf returns the admonition a line opens and the closer it waits
// for, or nil when the line opens none. A Notion callout that closes on
// its own line waits for no closer.
func openerOf(line string) (*admonition, string) {
	line = strings.TrimRight(line, "\n")

	if m := _docusaurusOpen.FindStringSubmatch(line); m != nil {
		return &admonition{marker: marker{kind: strings.ToLower(m[2]), title: strings.TrimSpace(m[3] + m[4])}}, m[1]
	}

	if m := _gitbookOpen.FindStringSubmatch(line); m != nil {
		return &admonition{marker: marker{kind: strings.ToLower(m[1])}}, _gitbookCloser
	}

	if m := _asideOpen.FindStringSubmatch(line); m != nil {
		if m[2] != "" {
			return &admonition{aside: true}, ""
		}

		return &admonition{aside: true}, _asideCloser
	}

	if m := _detailsOpen.FindStringSubmatch(line); m != nil {
		return &admonition{marker: marker{title: htmlText(m[1])}, details: true}, _detailsCloser
	}

	return nil, ""
}

// callouts adds the admonition parsers to goldmark.
type callouts struct{}

// Extend registers the admonition parsers.
func (callouts) Extend(m goldmark.Markdown) {
	m.Parser().AddOptions(parser.WithBlockParsers(
		util.Prioritized(indentedParser{}, _calloutParserPriority),
		util.Prioritized(fencedParser{}, _calloutParserPriority),
	))
}

// admonition converts an admonition into a callout. A content tab
// becomes its title in bold, then its content.
func (c *converter) admonition(n *admonition) []document.Block {
	switch {
	case n.details:
		return c.details(n)
	case n.aside:
		return c.aside(n)
	}

	body := c.children(n)
	line := c.line(n)

	if n.tab {
		c.addLoss(LossContentTab, line)

		return append([]document.Block{newBoldParagraph(n.marker.title)}, body...)
	}

	return c.callout(n.marker.kind, newTextContent(n.marker.title, nil), n.marker.fold, line, body)
}

// details converts an HTML details element into its summary in bold,
// then its content, which the editor cannot fold.
func (c *converter) details(n *admonition) []document.Block {
	c.addLoss(LossDetails, c.line(n))

	var (
		blocks []document.Block
		rest   []document.Block
	)

	title, first := n.marker.title, n.FirstChild()

	// the HTML block that starts with the summary runs on to the next
	// blank line, so the HTML after the summary is content.
	if title == "" && first != nil && (first.Kind() == ast.KindHTMLBlock || first.Kind() == _kindElement) {
		node := first
		raw := blockText(node, c.src)

		if m := _summaryStart.FindStringSubmatchIndex(raw); m != nil {
			title, first = htmlText(raw[m[2]:m[3]]), first.NextSibling()
			rest = c.html(raw[m[1]:], c.line(node))
		}
	}

	if title != "" {
		blocks = append(blocks, newBoldParagraph(title))
	}

	blocks = append(blocks, rest...)

	for child := first; child != nil; child = child.NextSibling() {
		blocks = append(blocks, c.block(child)...)
	}

	return blocks
}

// aside converts a Notion callout. The emoji it starts with picks the
// icon, and an emoji with no match stays text.
func (c *converter) aside(n *admonition) []document.Block {
	body, kind := c.children(n), _asideKind

	if len(body) > 0 && body[0].Type == document.BlockNodeParagraph && len(body[0].Content) > 0 {
		lead := &body[0].Content[0]

		for emoji, k := range _asideEmojiKinds {
			if rest, ok := strings.CutPrefix(lead.Text, emoji); ok {
				kind, lead.Text = k, strings.TrimLeft(rest, "\uFE0F \t")

				break
			}
		}

		if lead.Text == "" {
			body[0].Content = body[0].Content[1:]
		}

		if len(body[0].Content) == 0 && len(body) > 1 {
			body = body[1:]
		}
	}

	return c.callout(kind, nil, "", c.line(n), body)
}

// htmlText returns the text of an HTML fragment without its tags.
func htmlText(s string) string {
	return strings.TrimSpace(stdhtml.UnescapeString(_htmlTag.ReplaceAllString(s, "")))
}

// callout returns a callout of kind holding body, or a blockquote when the
// body holds a block a callout cannot. A title becomes a bold paragraph
// in front of the body.
func (c *converter) callout(kind string, title []document.Block, fold string, line int, body []document.Block) []document.Block {
	if fold != "" {
		c.addLoss(LossCalloutFold, line)
	}

	if len(title) > 0 {
		c.addLoss(LossCalloutTitle, line)

		body = append([]document.Block{newBlock(document.BlockNodeParagraph, nil, withBold(title))}, body...)
	}

	icon, ok := _calloutKindIcons[kind]
	if !ok {
		c.addLoss(LossCalloutType, line)

		icon = _defaultCalloutIcon
	}

	if slices.ContainsFunc(body, func(b document.Block) bool { return !slices.Contains(_calloutChildren, b.Type) }) {
		c.addLoss(LossCalloutContent, line)

		if len(title) == 0 {
			first, size := utf8.DecodeRuneInString(kind)
			body = append([]document.Block{newBoldParagraph(string(unicode.ToUpper(first)) + kind[size:])}, body...)
		}

		return []document.Block{newBlock(document.BlockNodeBlockquote, nil, body)}
	}

	return []document.Block{newBlock(document.BlockNodeCalloutBlock, document.Attributes{document.AttrIcon: icon}, orEmptyParagraph(body))}
}

// alertMarker reads a GitHub or Obsidian [!type] marker on the first line
// of runs, and returns the runs of the title after it and the runs after
// that line. The marker itself must be plain text, but the title may be
// formatted.
func alertMarker(runs []run) (marker, []run, []run, bool) {
	end := slices.IndexFunc(runs, func(r run) bool { return r.soft || r.hard })

	head, rest := runs, []run(nil)
	if end >= 0 {
		head, rest = runs[:end], runs[end+1:]
	}

	var sb strings.Builder

	plain := -1

	for _, r := range head {
		if plain < 0 && (r.image != nil || len(r.marks) > 0) {
			plain = sb.Len()
		}

		sb.WriteString(r.text)
	}

	line := sb.String()
	if plain < 0 {
		plain = len(line)
	}

	m := _alertMarker.FindStringSubmatch(strings.TrimSpace(line))
	if m == nil {
		return marker{}, nil, nil, false
	}

	// the marker ends after its fold sign, past any space before it.
	markerEnd := len(line) - len(strings.TrimLeftFunc(line, unicode.IsSpace)) + len("[!]") + len(m[1]) + len(m[2])
	if markerEnd > plain {
		return marker{}, nil, nil, false
	}

	var (
		title []run
		start int
	)

	for _, r := range head {
		end := start + len(r.text)

		switch {
		case start >= markerEnd:
			title = append(title, r)
		case end > markerEnd:
			r.text = r.text[markerEnd-start:]
			title = append(title, r)
		}

		start = end
	}

	return marker{kind: strings.ToLower(m[1]), fold: m[2]}, title, rest, true
}

// newBoldParagraph returns a paragraph holding s in bold.
func newBoldParagraph(s string) document.Block {
	return newBlock(document.BlockNodeParagraph, nil, newTextContent(s, []document.Mark{{Type: _markBold}}))
}

// withBold returns text nodes in bold, except code, which the editor
// shows without other marks.
func withBold(nodes []document.Block) []document.Block {
	for i, t := range nodes {
		if !hasMark(t.Marks, _markCode) {
			nodes[i].Marks = withMark(t.Marks, document.Mark{Type: _markBold})
		}
	}

	return nodes
}

// fenceState returns the fenced admonitions' state for this parse, and
// finds every closing line in src the first time.
func fenceState(pc parser.Context, src []byte) *fences {
	if state, ok := pc.Get(_fencesKey).(*fences); ok {
		return state
	}

	state := &fences{
		closers:    map[string][]int{},
		open:       map[ast.Node]*openFence{},
		components: map[ast.Node]*openComponent{},
	}

	offset := 0

	// a closing line inside a blockquote starts with its markers.
	for line := range strings.Lines(string(src)) {
		if closer := closerOf(strings.TrimLeft(line, " \t>")); closer != "" {
			state.closers[closer] = append(state.closers[closer], offset)
		}

		offset += len(line)
	}

	pc.Set(_fencesKey, state)

	return state
}

// closedAfter reports whether a line closing with closer follows offset.
func (f *fences) closedAfter(closer string, offset int) bool {
	return sort.SearchInts(f.closers[closer], offset+1) < len(f.closers[closer])
}

// closerOf returns what a line closes: the colons of a Docusaurus
// admonition, _gitbookCloser for a GitBook hint, the closing tag of a
// Notion callout, details element, component or lowercase element,
// {{/name}} for a shortcode, or "" for none.
func closerOf(line string) string {
	line = strings.TrimRight(line, "\n")

	if m := _docusaurusClose.FindStringSubmatch(line); m != nil {
		return m[1]
	}

	if _gitbookClose.MatchString(line) {
		return _gitbookCloser
	}

	if m := _htmlClose.FindStringSubmatch(line); m != nil {
		return m[1]
	}

	if closesComment(line) {
		return string(_commentMarker)
	}

	if m := _componentClose.FindStringSubmatch(line); m != nil {
		return m[1]
	}

	if m := _shortcodeClose.FindStringSubmatch(line); m != nil {
		return "{{/" + m[1] + "}}"
	}

	if m := _elementClose.FindStringSubmatch(line); m != nil {
		return m[1]
	}

	return ""
}
