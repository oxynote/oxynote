package markdown

import (
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"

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
}

// openFence is the state of one open fenced admonition.
type openFence struct {
	// closer is the closer it waits for, as closerOf returns it.
	closer string

	// code is the marker of the code fence its body is in, if any. A
	// closing line there is code.
	code string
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

// fencedParser parses Docusaurus admonitions and GitBook hints: an
// opening line, a body, and a closing line.
type fencedParser struct{}

// Trigger returns the characters an opening line starts with.
func (fencedParser) Trigger() []byte {
	return []byte{':', '{'}
}

// Open starts an admonition when the line opens one and a closing line
// for it follows. An opening line with no closing line stays text.
func (fencedParser) Open(_ ast.Node, reader text.Reader, pc parser.Context) (ast.Node, parser.State) {
	line, seg := reader.PeekLine()

	width, pos := util.IndentWidth(line, reader.LineOffset())
	if width > _maxOpeningIndent {
		return nil, parser.NoChildren
	}

	opening := strings.TrimRight(string(line[pos:]), "\n")
	n := &admonition{}

	var closer string

	if m := _docusaurusOpen.FindStringSubmatch(opening); m != nil {
		n.marker = marker{kind: strings.ToLower(m[2]), title: strings.TrimSpace(m[3] + m[4])}
		closer = m[1]
	} else if m := _gitbookOpen.FindStringSubmatch(opening); m != nil {
		n.marker = marker{kind: strings.ToLower(m[1])}
		closer = _gitbookCloser
	} else {
		return nil, parser.NoChildren
	}

	state := fenceState(pc, reader.Source())
	if !state.closedAfter(closer, seg.Start) {
		return nil, parser.NoChildren
	}

	state.open[n] = &openFence{closer: closer}

	reader.AdvanceToEOL()

	return n, parser.HasChildren
}

// Continue keeps the admonition open until its closing line. A closing
// line inside a fenced code block of the body is code.
func (fencedParser) Continue(node ast.Node, reader text.Reader, pc parser.Context) parser.State {
	line, _ := reader.PeekLine()

	open := fenceState(pc, reader.Source()).open[node]

	if open.passCodeFence(string(line)) {
		return parser.Continue | parser.HasChildren
	}

	if open.code == "" && closerOf(string(line)) == open.closer {
		reader.AdvanceToEOL()

		return parser.Close
	}

	return parser.Continue | parser.HasChildren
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

	switch marker := m[1]; {
	case o.code == "":
		o.code = marker
	case marker[0] == o.code[0] && len(marker) >= len(o.code):
		o.code = ""
	}

	return true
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
	body := c.children(n)
	line := c.line(n)

	if n.tab {
		c.addLoss(LossContentTab, line)

		return append([]document.Block{newBoldParagraph(n.marker.title)}, body...)
	}

	return c.callout(n.marker.kind, newTextContent(n.marker.title, nil), n.marker.fold, line, body)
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
			body = append([]document.Block{newBoldParagraph(strings.ToUpper(kind[:1]) + kind[1:])}, body...)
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
		closers: map[string][]int{},
		open:    map[ast.Node]*openFence{},
	}

	offset := 0

	for line := range strings.Lines(string(src)) {
		if closer := closerOf(line); closer != "" {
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
// admonition, _gitbookCloser for a GitBook hint, or "" for neither.
func closerOf(line string) string {
	if m := _docusaurusClose.FindStringSubmatch(strings.TrimRight(line, "\n")); m != nil {
		return m[1]
	}

	if _gitbookClose.MatchString(strings.TrimRight(line, "\n")) {
		return _gitbookCloser
	}

	return ""
}
