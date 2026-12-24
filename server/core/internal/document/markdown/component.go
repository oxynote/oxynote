package markdown

import (
	"bytes"
	"cmp"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

const (
	// _maxTagBytes is the longest opening tag the parser looks for. Each
	// line that starts a component is searched up to this far for the
	// tag's end.
	_maxTagBytes = 4096

	// _elementParserPriority runs the element parser after callouts and
	// before HTML blocks.
	_elementParserPriority = 160

	// _maxListOffset is the widest list item content offset.
	_maxListOffset = 4
)

var (
	// _componentName matches the start of a component's opening tag. A
	// component's name starts with a capital, as in <Note> or <Tabs.Tab>.
	_componentName = regexp.MustCompile(`^<([A-Z]\w*(?:\.\w+)*)`)

	// _componentClose matches the closing line of a component.
	_componentClose = regexp.MustCompile(`^[ \t]*(</[A-Z]\w*(?:\.\w+)*>)[ \t]*$`)

	// _elementName matches the start of an element's opening tag. An
	// element's name starts with a lowercase letter, as in <svg>.
	_elementName = regexp.MustCompile(`^<([a-z][\w-]*)`)

	// _elementClose matches the closing line of an element.
	_elementClose = regexp.MustCompile(`^[ \t]*(</[a-z][\w-]*>)[ \t]*$`)

	// _elementEndTag matches a lowercase element's closing tag at the
	// start of a slice.
	_elementEndTag = regexp.MustCompile(`^</([a-z][\w-]*)[ \t]*>`)

	// _convertedElements are the elements the converter turns into
	// blocks. They stay on the HTML path so Markdown in their body is
	// still parsed.
	_convertedElements = map[string]struct{}{
		"a": {}, "b": {}, "br": {}, "center": {}, "code": {}, "del": {},
		"div": {}, "em": {}, "font": {}, "h1": {}, "h2": {}, "h3": {},
		"h4": {}, "h5": {}, "h6": {}, "hr": {}, "i": {}, "img": {},
		"kbd": {}, "ol": {}, "p": {}, "picture": {}, "s": {}, "small": {},
		"source": {}, "span": {}, "strike": {}, "strong": {}, "sub": {},
		"sup": {}, "u": {}, "ul": {},
	}

	// _shortcodeTag matches a Hugo shortcode, as in {{< tab "Linux" >}},
	// {{% notice tip %}} or {{< /tab >}}. Its arguments may span lines.
	// An escaped one, as in {{</* tab */>}}, is text.
	_shortcodeTag = regexp.MustCompile(`^\{\{[<%][ \t]*(/?[A-Za-z][\w-]*(?:/[\w-]+)*)((?s:.*?))[ \t]*/?[>%]\}\}`)

	// _shortcodeClose matches the closing line of a shortcode.
	_shortcodeClose = regexp.MustCompile(`^[ \t]*\{\{[<%][ \t]*/([A-Za-z][\w-]*(?:/[\w-]+)*)[ \t]*[>%]\}\}[ \t]*$`)

	// _refLink matches the target of a link that a Hugo ref or relref
	// shortcode writes, as in [Pods]({{< ref "pods.md#init" >}}). It
	// captures the path and what follows the shortcode.
	_refLink = regexp.MustCompile(`\]\(\{\{[<%][ \t]*(?i:rel)?ref[ \t]+(?:path=)?"([^"<>\n]*)"[^\n}]*?[>%]\}\}([^\s()<>]*)\)`)

	// _shortcodeArgument matches a shortcode's first argument when it has
	// no name, as info in {{< hint info >}}.
	_shortcodeArgument = regexp.MustCompile(`^[ \t]*(?:"([^"]*)"|([^\s"={}]+))(?:[ \t]|$)`)

	// _componentAttribute matches one name="value" attribute of a tag.
	_componentAttribute = regexp.MustCompile(`([A-Za-z][\w-]*)=(?:"([^"]*)"|'([^']*)'|\{["'` + "`" + `]([^"'` + "`" + `]*)["'` + "`" + `]\})`)

	// _componentGroups lists the components that only group others, such
	// as tabs or cards. Their content says what is lost.
	_componentGroups = map[string]struct{}{
		"accordiongroup": {},
		"cardgrid":       {},
		"cardgroup":      {},
		"cards":          {},
		"codegroup":      {},
		"cardpane":       {},
		"columns":        {},
		"tabpane":        {},
		"tabs":           {},
	}

	// _kindComponent is the node kind of component.
	_kindComponent = ast.NewNodeKind("Component")

	// _kindShortcode is the node kind of shortcode.
	_kindShortcode = ast.NewNodeKind("Shortcode")

	// _kindElement is the node kind of element.
	_kindElement = ast.NewNodeKind("Element")

	// _mdxKey holds whether the page is MDX, so the element parser only
	// runs on MDX pages.
	_mdxKey = parser.NewContextKey()

	// _elementIndexKey holds the element events of the source, so each
	// element name is scanned once per parse.
	_elementIndexKey = parser.NewContextKey()

	// _components is the goldmark extension that parses components.
	_components goldmark.Extender = components{}
)

// component is a JSX component of an MDX page, such as <Note> or <Tabs>,
// or a Hugo shortcode, such as {{< note >}}, on lines of its own.
type component struct {
	ast.BaseBlock

	// name is the component's name as written.
	name string

	// attributes is the text of the opening tag after the name.
	attributes string

	// oneLine indicates a component that closes on its opening line.
	oneLine bool

	// shortcode indicates a Hugo shortcode.
	shortcode bool
}

// element is a lowercase HTML element of an MDX page, such as <svg>, on
// lines of its own.
type element struct {
	ast.BaseBlock

	// name is the element's name as written.
	name string

	// closed indicates an element that closes on its opening line.
	closed bool

	// nested counts the open elements in its body that wait for the same
	// closing tag.
	nested int

	// scan tracks the body's comments, code fence and unfinished tag.
	scan elementScan
}

// elementScan tracks an element's body across lines so tags inside
// comments, fenced code and multiline opening tags are handled the same
// way by lookahead and parsing.
type elementScan struct {
	// fence tracks a fenced code block in the body.
	fence openFence

	// fenceQuote and fenceIndent record the blockquote depth and list
	// indentation of the fence's container.
	fenceQuote  int
	fenceIndent int

	// ticks is the length of an open inline code span's backtick run.
	ticks int

	// lineBackticks maps a backtick run length on the current line to
	// its run count and last start index.
	lineBackticks map[int]backtickLineRun

	// aheadBackticks counts backtick run lengths in ahead until a blank
	// line. ahead is the suffix those counts cover.
	aheadBackticks map[int]int
	ahead          []byte

	// inComment is true inside an MDX comment.
	inComment bool

	// pending holds a lowercase opening tag that has not reached its ">".
	pending elementPending

	// elementDepth counts open elements during an index scan.
	elementDepth int
}

// backtickLineRun records one line's backtick runs of a single length.
type backtickLineRun struct {
	count int
	last  int
}

// elementPending holds the part of an opening tag read so far.
type elementPending struct {
	// active is true while a tag is being read.
	active bool

	// name is the tag's name as written.
	name string

	// start is the source offset of the tag's "<".
	start int

	// quote is the quote character the tag is inside, or 0.
	quote byte

	// braces is the expression brace depth in the tag.
	braces int

	// buf is the opening tag read so far, bounded by _maxTagBytes.
	buf []byte
}

// elementEvent is one opening or closing tag of an element in the source.
type elementEvent struct {
	// pos is the source offset of the tag's "<".
	pos int

	// delta is 1 for an opening tag and -1 for a closing tag.
	delta int
}

// elementEvents holds the tags of one element name and supports finding
// whether a later closing tag balances the open element.
type elementEvents struct {
	events []elementEvent
	pref   []int

	// closes maps a balance after a closing tag to the closing tag's index.
	closes map[int][]int
}

// elementIndex holds the tags of each lowercase element name in a source.
type elementIndex map[string]*elementEvents

// closes reports whether a closing tag after offset brings depth to zero.
func (idx elementIndex) closes(name string, offset, depth int) bool {
	e := idx[name]
	if e == nil {
		return false
	}

	j := sort.Search(len(e.events), func(i int) bool {
		return e.events[i].pos >= offset
	})
	if j == len(e.events) {
		return false
	}

	lands := e.closes[e.pref[j]-depth]
	k := sort.SearchInts(lands, j)

	return k < len(lands)
}

// elementIndexFor returns the element tags of src, building them once per
// parse context.
func elementIndexFor(pc parser.Context, src []byte) elementIndex {
	if idx, ok := pc.Get(_elementIndexKey).(elementIndex); ok {
		return idx
	}

	events := map[string][]elementEvent{}

	var scan elementScan

	listIndent, listQuote := 0, 0

	for offset := 0; offset < len(src); {
		end := bytes.IndexByte(src[offset:], '\n')
		if end < 0 {
			end = len(src)
		} else {
			end += offset + 1
		}

		line := src[offset:end]

		content, removed, quote := stripBlockquotes(line)
		if quote != listQuote {
			listIndent, listQuote = 0, quote
		}

		if scan.fence.code != "" && fenceContainerEnded(&scan, content, quote) {
			scan.fence.code = ""
			scan.fenceQuote, scan.fenceIndent = 0, 0
		}

		if scan.elementDepth == 0 {
			listIndent = updateListIndent(content, listIndent)
		}

		body, stripped := stripListIndent(content, listIndent)
		closed := scan.fence.code == ""
		scan.scanLine(body, "", 0, offset+removed+stripped, events, true, src[end:])

		if closed && scan.fence.code != "" {
			scan.fenceQuote = quote
			if listIndent > 0 && leadingIndent(content) >= listIndent {
				scan.fenceIndent = listIndent
			} else {
				scan.fenceIndent = 0
			}
		}

		offset = end
	}

	idx := make(elementIndex, len(events))
	for name, evs := range events {
		e := &elementEvents{
			events: evs,
			pref:   make([]int, len(evs)+1),
			closes: map[int][]int{},
		}

		for i, ev := range evs {
			e.pref[i+1] = e.pref[i] + ev.delta
			if ev.delta < 0 {
				e.closes[e.pref[i+1]] = append(e.closes[e.pref[i+1]], i)
			}
		}

		idx[name] = e
	}

	pc.Set(_elementIndexKey, idx)

	return idx
}

// stripBlockquotes removes blockquote markers from a source line, keeping
// the indentation after them. It returns the rest of the line, how many
// bytes it removed, and the blockquote depth.
func stripBlockquotes(line []byte) ([]byte, int, int) {
	removed, quotes := 0, 0

	for {
		i := removed
		for i < len(line) && i-removed < _maxOpeningIndent && line[i] == ' ' {
			i++
		}

		if i >= len(line) || line[i] != '>' {
			break
		}

		i++
		if i < len(line) && (line[i] == ' ' || line[i] == '\t') {
			i++
		}

		removed = i
		quotes++
	}

	return line[removed:], removed, quotes
}

// fenceContainerEnded reports whether a line has left the blockquote or
// list item that opened the scan's fence.
func fenceContainerEnded(scan *elementScan, line []byte, quote int) bool {
	if scan.fenceQuote > 0 && quote < scan.fenceQuote {
		return true
	}

	return scan.fenceIndent > 0 &&
		len(bytes.TrimSpace(line)) > 0 &&
		leadingIndent(line) < scan.fenceIndent
}

// leadingIndent counts the indentation columns at the start of a line.
func leadingIndent(line []byte) int {
	width, _ := util.IndentWidth(line, 0)

	return width
}

// stripListIndent removes a list item's content indentation from a line.
func stripListIndent(line []byte, indent int) ([]byte, int) {
	if indent <= 0 {
		return line, 0
	}

	pos, _ := util.IndentPosition(line, 0, indent)
	if pos < 0 {
		return line, 0
	}

	return line[pos:], pos
}

// updateListIndent returns the active list item's content indentation
// after reading line.
func updateListIndent(line []byte, indent int) int {
	if len(bytes.TrimSpace(line)) == 0 {
		return indent
	}

	if next, ok := listItemIndent(line); ok {
		return next
	}

	if indent > 0 && leadingIndent(line) < indent {
		return 0
	}

	return indent
}

// listItemIndent returns the content indentation columns of a list item line.
func listItemIndent(line []byte) (int, bool) {
	i := 0
	for i < len(line) && i < _maxOpeningIndent && line[i] == ' ' {
		i++
	}

	if i >= len(line) {
		return 0, false
	}

	switch line[i] {
	case '-', '+', '*':
		i++
	default:
		j := i
		for j < len(line) && j-i < 9 && line[j] >= '0' && line[j] <= '9' {
			j++
		}

		if j == i || j >= len(line) || (line[j] != '.' && line[j] != ')') {
			return 0, false
		}

		i = j + 1
	}

	if i < len(line) && line[i] != ' ' && line[i] != '\t' && line[i] != '\n' && line[i] != '\r' {
		return 0, false
	}

	width, _ := util.IndentWidth(line[i:], i)
	if width > _maxListOffset {
		width = 1
	}

	return i + width, true
}

// scanLine reads one line of an element body. It returns the new depth,
// whether the element closed, and the byte offset just past the closer.
func (s *elementScan) scanLine(line []byte, name string, depth, base int, events map[string][]elementEvent, fences bool, ahead []byte) (int, bool, int) {
	blank := len(bytes.TrimSpace(line)) == 0
	if blank {
		s.ticks = 0
	}

	s.prepareBackticks(line, ahead, blank)

	if !s.pending.active && !s.inComment && s.ticks == 0 && s.passFence(line, fences) {
		return depth, false, 0
	}

	for i := 0; i < len(line); i++ {
		if s.pending.active {
			var handled bool

			depth, handled = s.scanPending(line[i], name, depth, events)
			if handled {
				continue
			}
		}

		if s.inComment {
			next := s.commentEnd(line, i)
			if next < 0 {
				break
			}

			i = next

			continue
		}

		if next, handled := s.scanChar(line, i, ahead); handled {
			i = next

			continue
		}

		if line[i] != '<' {
			continue
		}

		if next, end, d, closed, handled := s.scanEndTag(line, i, name, depth, base, events); handled {
			if closed {
				return 0, true, end
			}

			depth = d
			i = next - 1

			continue
		}

		if m := _elementName.FindSubmatch(line[i:]); m != nil {
			s.pending = elementPending{
				active: true,
				name:   string(m[1]),
				start:  base + i,
				buf:    []byte{'<'},
			}
		}
	}

	return depth, false, 0
}

// passFence updates the scan's code fence state and reports whether the
// line is part of a fenced code block.
func (s *elementScan) passFence(line []byte, fences bool) bool {
	if s.fence.code != "" && !fences {
		return true
	}

	if fences && s.fence.passCodeFence(string(line)) {
		return true
	}

	return s.fence.code != ""
}

// scanChar handles inline code and MDX comments starting at i. It returns
// the index to resume at and whether it handled the byte.
func (s *elementScan) scanChar(line []byte, i int, ahead []byte) (int, bool) {
	if s.ticks > 0 {
		if line[i] != '`' {
			return i, true
		}

		run := backtickRun(line, i)
		if run == s.ticks {
			s.ticks = 0
		}

		return i + run - 1, true
	}

	if line[i] == '`' {
		run := backtickRun(line, i)
		if s.lineHasBacktick(run, i) || s.aheadHasBacktick(run, ahead) {
			s.ticks = run
		}

		return i + run - 1, true
	}

	if line[i] == '{' && bytes.HasPrefix(line[i:], []byte("{/*")) {
		s.inComment = true

		return i + len("{/*") - 1, true
	}

	return i, false
}

// backtickRun returns the length of the backtick run starting at i.
func backtickRun(line []byte, i int) int {
	run := 0
	for i+run < len(line) && line[i+run] == '`' {
		run++
	}

	return run
}

// prepareBackticks indexes the current line's backtick runs and removes
// the line from the cached ahead counts.
func (s *elementScan) prepareBackticks(line, ahead []byte, blank bool) {
	s.lineBackticks = nil

	for i := 0; i < len(line); {
		if line[i] != '`' {
			i++

			continue
		}

		if s.lineBackticks == nil {
			s.lineBackticks = map[int]backtickLineRun{}
		}

		n := backtickRun(line, i)
		r := s.lineBackticks[n]
		r.count++
		r.last = i
		s.lineBackticks[n] = r
		i += n
	}

	if blank {
		s.aheadBackticks = nil
		s.ahead = nil

		return
	}

	if s.aheadBackticks == nil {
		return
	}

	if len(s.ahead) == 0 || len(ahead) > len(s.ahead) || !bytes.HasSuffix(s.ahead, ahead) {
		s.aheadBackticks = nil
		s.ahead = nil

		return
	}

	for n, r := range s.lineBackticks {
		s.aheadBackticks[n] -= r.count
		if s.aheadBackticks[n] <= 0 {
			delete(s.aheadBackticks, n)
		}
	}

	s.ahead = ahead
}

// lineHasBacktick reports whether the line has another backtick run of
// length run after i.
func (s *elementScan) lineHasBacktick(run, i int) bool {
	r, ok := s.lineBackticks[run]

	return ok && r.last > i
}

// aheadHasBacktick reports whether ahead has a backtick run of length run
// before a blank line.
func (s *elementScan) aheadHasBacktick(run int, ahead []byte) bool {
	if s.aheadBackticks == nil {
		s.aheadBackticks = map[int]int{}
		s.ahead = ahead

		for len(ahead) > 0 {
			line := ahead
			if i := bytes.IndexByte(ahead, '\n'); i >= 0 {
				line, ahead = ahead[:i], ahead[i+1:]
			} else {
				ahead = nil
			}

			if len(bytes.TrimSpace(line)) == 0 {
				break
			}

			for i := 0; i < len(line); {
				if line[i] != '`' {
					i++

					continue
				}

				n := backtickRun(line, i)
				s.aheadBackticks[n]++
				i += n
			}
		}
	}

	return s.aheadBackticks[run] > 0
}

// scanEndTag reads a closing tag starting at i. It returns the next index,
// the end offset when the element closes, the new depth, and whether the
// tag was handled.
func (s *elementScan) scanEndTag(line []byte, i int, name string, depth, base int, events map[string][]elementEvent) (int, int, int, bool, bool) {
	m := _elementEndTag.FindSubmatch(line[i:])
	if m == nil {
		return i, 0, depth, false, false
	}

	end := i + len(m[0])
	if events != nil {
		tag := string(m[1])
		events[tag] = append(events[tag], elementEvent{pos: base + i, delta: -1})

		if _, converted := _convertedElements[tag]; !converted && s.elementDepth > 0 {
			s.elementDepth--
		}

		return end, 0, depth, false, true
	}

	if string(m[1]) == name {
		depth--
		if depth == 0 {
			return end, end, 0, true, true
		}
	}

	return end, 0, depth, false, true
}

// commentEnd returns the index of the byte after an MDX comment's end,
// or -1 when the comment continues on the next line.
func (s *elementScan) commentEnd(line []byte, i int) int {
	j := bytes.Index(line[i:], []byte("*/}"))
	if j < 0 {
		return -1
	}

	s.inComment = false

	return i + j + len("*/}") - 1
}

// scanPending reads one byte of a pending opening tag. It reports whether
// it consumed the byte, or false when the byte starts a new tag instead.
func (s *elementScan) scanPending(b byte, name string, depth int, events map[string][]elementEvent) (int, bool) {
	p := &s.pending
	if b == '<' && p.quote == 0 && p.braces == 0 {
		*p = elementPending{}

		return depth, false
	}

	p.buf = append(p.buf, b)
	if len(p.buf) > _maxTagBytes {
		*p = elementPending{}

		return depth, true
	}

	switch {
	case p.quote != 0:
		if b == p.quote {
			p.quote = 0
		}
	case b == '"' || b == '\'' || b == '`':
		p.quote = b
	case b == '{':
		p.braces++
	case b == '}' && p.braces > 0:
		p.braces--
	case b == '>' && p.braces == 0:
		if !closesItself(p.buf) {
			depth = openedElement(p, name, depth, events)
			if _, converted := _convertedElements[p.name]; events != nil && !converted {
				s.elementDepth++
			}
		}

		*p = elementPending{}
	}

	return depth, true
}

// openedElement applies a completed opening tag to depth or the event
// index.
func openedElement(p *elementPending, name string, depth int, events map[string][]elementEvent) int {
	if events != nil {
		events[p.name] = append(events[p.name], elementEvent{pos: p.start, delta: 1})

		return depth
	}

	if p.name == name {
		return depth + 1
	}

	return depth
}

// Kind returns the component's node kind.
func (n *component) Kind() ast.NodeKind {
	return _kindComponent
}

// Dump writes the component for goldmark's debug output.
func (n *component) Dump(src []byte, level int) {
	ast.DumpHelper(n, src, level, map[string]string{"Name": n.name}, nil)
}

// Kind returns the element's node kind.
func (n *element) Kind() ast.NodeKind {
	return _kindElement
}

// Dump writes the element for goldmark's debug output.
func (n *element) Dump(src []byte, level int) {
	ast.DumpHelper(n, src, level, map[string]string{"Name": n.name}, nil)
}

// attribute returns the text value of the attribute called name, or ""
// when it has none or its value is an expression.
func (n *component) attribute(name string) string {
	for _, m := range _componentAttribute.FindAllStringSubmatch(n.attributes, -1) {
		if m[1] == name {
			return strings.TrimSpace(m[2] + m[3] + m[4])
		}
	}

	return ""
}

// argument returns the shortcode's first argument when it has no name,
// or "" when there is none.
func (n *component) argument() string {
	m := _shortcodeArgument.FindStringSubmatch(n.attributes)
	if m == nil {
		return ""
	}

	return strings.TrimSpace(m[1] + m[2])
}

// closer returns the closing tag the component waits for, as closerOf
// returns it.
func (n *component) closer() string {
	if n.shortcode {
		return "{{/" + n.name + "}}"
	}

	return "</" + n.name + ">"
}

// closer returns the closing tag the element waits for, as closerOf
// returns it.
func (n *element) closer() string {
	return "</" + n.name + ">"
}

// shortcode is a Hugo shortcode inside a line of text, such as
// {{< param "version" >}}.
type shortcode struct {
	ast.BaseInline

	// tag holds the shortcode's name and attributes.
	tag component
}

// Kind returns the shortcode's node kind.
func (n *shortcode) Kind() ast.NodeKind {
	return _kindShortcode
}

// Dump writes the shortcode for goldmark's debug output.
func (n *shortcode) Dump(src []byte, level int) {
	ast.DumpHelper(n, src, level, map[string]string{"Name": n.tag.name}, nil)
}

// openComponent is the state of one open component.
type openComponent struct {
	openFence

	// tagEnd is the source offset just past the opening tag. The lines
	// before it hold the tag and are skipped.
	tagEnd int

	// indent is how far the body's first line is indented, which every
	// body line loses. It is -1 until that line is read.
	indent int
}

// componentParser parses components: an opening tag, a body, and a
// closing tag. A component may also close on its opening line, or close
// itself with />. A shortcode with no closing tag stands alone.
type componentParser struct{}

// Trigger returns the characters a tag starts with.
func (componentParser) Trigger() []byte {
	return []byte{'<', '{'}
}

// Open starts a component when the line opens one and it closes later.
// Its content starts after the opening tag.
func (componentParser) Open(parent ast.Node, reader text.Reader, pc parser.Context) (ast.Node, parser.State) {
	if tooDeep(parent) {
		return nil, parser.NoChildren
	}

	line, seg := reader.PeekLine()

	width, pos := util.IndentWidth(line, reader.LineOffset())
	if width > _maxOpeningIndent {
		return nil, parser.NoChildren
	}

	src := reader.Source()
	start := sourceOffset(seg, pos)

	n, end := openingTag(src[start:min(len(src), start+_maxTagBytes)])
	if n == nil {
		return nil, parser.NoChildren
	}

	open := &openComponent{closer: n.closer(), tagEnd: start + end, indent: -1}
	rest := strings.TrimSpace(lineRest(src, start+end))
	state := fenceState(pc, src)

	// a tag that stands alone and has text after it starts a paragraph,
	// and the text is not its content.
	switch alone := closesItself(src[start : start+end]); {
	case alone && rest != "":
		return nil, parser.NoChildren
	case alone:
		open.closed = true
	case closesLine(rest, open.closer):
		open.closed, n.oneLine = true, true
	case state.closedAfter(open.closer, start+end):
	case n.shortcode && rest == "":
		open.closed = true
	default:
		return nil, parser.NoChildren
	}

	state.components[n] = open

	if open.tagEnd <= seg.Stop {
		reader.Advance(pos + open.tagEnd - start)
	} else {
		reader.AdvanceToEOL()
	}

	return n, parser.HasChildren
}

// Continue keeps the component open until its closing line, and strips
// the body's indent from each line. A closing line inside a fenced code
// block of the body is code, and one that closes a component nested in
// the body is left to it.
func (componentParser) Continue(node ast.Node, reader text.Reader, pc parser.Context) parser.State {
	line, seg := reader.PeekLine()

	open := fenceState(pc, reader.Source()).components[node]

	// the lines of a long opening tag are skipped. Content may follow the
	// tag on the line where it ends.
	if seg.Start < open.tagEnd {
		if seg.Stop <= open.tagEnd {
			reader.AdvanceToEOL()
		} else {
			reader.Advance(open.tagEnd - seg.Start + seg.Padding)
		}

		return parser.Continue | parser.HasChildren
	}

	if open.closed {
		return parser.Close
	}

	if util.IsBlank(line) {
		return parser.Continue | parser.HasChildren
	}

	if open.code == "" && closerOf(string(line)) == open.closer {
		if open.nested == 0 {
			reader.AdvanceToEOL()

			return parser.Close
		}

		open.nested--
	}

	width, pos := util.IndentWidth(line, reader.LineOffset())
	if open.indent < 0 {
		open.indent = width
	}

	padding := 0
	if width > open.indent {
		pos, padding = util.IndentPosition(line, reader.LineOffset(), open.indent)
	}

	body := string(line[pos:])
	if open.passCodeFence(body) || open.code != "" {
		reader.AdvanceAndSetPadding(pos, padding)

		return parser.Continue | parser.HasChildren
	}

	// a nested opening tag of the same name waits for the next closing
	// line, unless it closes on its own line.
	src := reader.Source()
	start := sourceOffset(seg, pos)

	if tag, end := openingTag(src[start:min(len(src), start+_maxTagBytes)]); tag != nil && tag.closer() == open.closer {
		if !closesItself(src[start:start+end]) && !closesLine(strings.TrimSpace(lineRest(src, start+end)), open.closer) {
			open.nested++
		}
	}

	reader.AdvanceAndSetPadding(pos, padding)

	return parser.Continue | parser.HasChildren
}

// Close forgets the component's state.
func (componentParser) Close(node ast.Node, reader text.Reader, pc parser.Context) {
	delete(fenceState(pc, reader.Source()).components, node)
}

// CanInterruptParagraph reports that an opening tag ends a paragraph.
func (componentParser) CanInterruptParagraph() bool {
	return true
}

// CanAcceptIndentedLine reports that an indented line opens nothing.
func (componentParser) CanAcceptIndentedLine() bool {
	return false
}

// elementParser parses elements: an opening tag, a body, and a closing
// tag. An element may also close on its opening line, or close itself
// with />.
type elementParser struct{}

// Trigger returns the character a tag starts with.
func (elementParser) Trigger() []byte {
	return []byte{'<'}
}

// Open starts an element when the line opens one and it closes later.
func (elementParser) Open(parent ast.Node, reader text.Reader, pc parser.Context) (ast.Node, parser.State) {
	if tooDeep(parent) {
		return nil, parser.NoChildren
	}

	mdx, _ := pc.Get(_mdxKey).(bool)
	if !mdx {
		return nil, parser.NoChildren
	}

	line, seg := reader.PeekLine()

	width, pos := util.IndentWidth(line, reader.LineOffset())
	if width > _maxOpeningIndent {
		return nil, parser.NoChildren
	}

	src := reader.Source()
	start := sourceOffset(seg, pos)

	name, end := openingElement(src[start:min(len(src), start+_maxTagBytes)])
	if name == "" {
		return nil, parser.NoChildren
	}

	if _, ok := _convertedElements[name]; ok {
		return nil, parser.NoChildren
	}

	// an opening tag that runs past this line is left to the HTML parser.
	if start+end > seg.Stop {
		return nil, parser.NoChildren
	}

	rest := src[start+end : seg.Stop]
	restText := strings.TrimSpace(string(rest))
	n := &element{name: name}

	// a tag that stands alone and has text after it starts a paragraph,
	// and the text is not its content.
	switch alone := closesItself(src[start : start+end]); {
	case alone && restText != "":
		return nil, parser.NoChildren
	case alone:
		n.closed = true
	default:
		var scan elementScan

		depth, closed, _ := scan.scanLine(rest, name, 1, 0, nil, false, src[seg.Stop:])
		switch {
		case closed:
			n.closed = true
		case !elementIndexFor(pc, src).closes(name, start+end, 1):
			return nil, parser.NoChildren
		default:
			n.nested = depth - 1
		}

		n.scan = scan
	}

	n.Lines().Append(seg)
	reader.AdvanceToEOL()

	return n, parser.NoChildren
}

// Continue keeps the element open until its closing tag. Blank lines and
// tags inside fenced code blocks are part of the element.
func (elementParser) Continue(node ast.Node, reader text.Reader, _ parser.Context) parser.State {
	n, ok := node.(*element)
	if !ok {
		// NOCOV: goldmark calls Continue only with the node Open returned.
		return parser.Close
	}

	if n.closed {
		return parser.Close
	}

	line, seg := reader.PeekLine()

	content := line
	if seg.Padding > 0 && seg.Padding <= len(line) {
		content = line[seg.Padding:]
	}

	depth, closed, end := n.scan.scanLine(content, n.name, n.nested+1, 0, nil, true, reader.Source()[seg.Stop:])
	if !closed {
		n.nested = depth - 1
	}

	if !closed {
		n.Lines().Append(seg)
		reader.AdvanceToEOL()

		return parser.Continue | parser.NoChildren
	}

	if len(bytes.TrimSpace(content[end:])) == 0 {
		n.Lines().Append(seg)
		reader.AdvanceToEOL()
	} else {
		n.Lines().Append(text.NewSegmentPadding(seg.Start, seg.Start+end, seg.Padding))
		reader.Advance(seg.Padding + end)
	}

	return parser.Close
}

// Close does nothing: an element is complete when it closes.
func (elementParser) Close(ast.Node, text.Reader, parser.Context) {}

// CanInterruptParagraph reports that an opening tag ends a paragraph.
func (elementParser) CanInterruptParagraph() bool {
	return true
}

// CanAcceptIndentedLine reports that an indented line opens nothing.
func (elementParser) CanAcceptIndentedLine() bool {
	return false
}

// shortcodeParser parses a shortcode inside a line of text.
type shortcodeParser struct{}

// Trigger returns the character a shortcode starts with.
func (shortcodeParser) Trigger() []byte {
	return []byte{'{'}
}

// Parse reads a shortcode and skips past it.
func (shortcodeParser) Parse(_ ast.Node, block text.Reader, _ parser.Context) ast.Node {
	line, _ := block.PeekLine()
	if !bytes.HasPrefix(line, []byte("{{<")) && !bytes.HasPrefix(line, []byte("{{%")) {
		return nil
	}

	if !endsNearby(block, ">}}", "%}}") {
		return nil
	}

	m := block.FindSubMatch(_shortcodeTag)
	if m == nil {
		return nil
	}

	return &shortcode{tag: component{name: string(m[1]), attributes: string(m[2]), shortcode: true}}
}

// components adds the component and shortcode parsers to goldmark.
type components struct{}

// Extend registers the component and shortcode parsers.
func (components) Extend(m goldmark.Markdown) {
	m.Parser().AddOptions(
		parser.WithBlockParsers(
			util.Prioritized(componentParser{}, _calloutParserPriority),
			util.Prioritized(elementParser{}, _elementParserPriority),
		),
		parser.WithInlineParsers(util.Prioritized(shortcodeParser{}, _calloutParserPriority)),
	)
}

// component converts a component. A callout component becomes a callout,
// one with a title becomes its title in bold, then its content, and any
// other keeps its content only.
func (c *converter) component(n *component) []document.Block {
	name := strings.ToLower(n.name[strings.LastIndexAny(n.name, "./")+1:])
	line := c.line(n)
	title := cmp.Or(n.attribute("title"), n.attribute("label"), n.attribute("header"))

	switch name {
	case "callout", "aside", "admonition", "alert", "hint", "notice":
		kind := cmp.Or(n.attribute("type"), n.attribute("style"), n.argument())

		// a Docsy alert names its type as a color, but a component's
		// color is a CSS color.
		if n.shortcode {
			kind = cmp.Or(kind, n.attribute("color"))
		}

		kind = strings.ToLower(cmp.Or(kind, "note"))
		if kind == "default" {
			kind = "note"
		}

		return c.callout(kind, newTextContent(title, nil), "", line, c.body(n))
	case "tab", "tabitem":
		c.addLoss(LossContentTab, line)

		return c.titled(cmp.Or(title, n.attribute("value"), n.attribute("name"), n.argument()), "", c.body(n))
	case "accordion", "expandable", "details", "expand":
		c.addLoss(LossDetails, line)

		return c.titled(cmp.Or(title, n.argument()), "", c.body(n))
	case "comment":
		c.addLoss(LossComment, line)

		return nil
	case "steps":
		return c.steps(n)
	}

	// a component named after a callout type, such as <Note>, is one.
	if _, ok := _calloutKindIcons[name]; ok {
		return c.callout(name, newTextContent(title, nil), "", line, c.body(n))
	}

	if _, ok := _componentGroups[name]; ok {
		return c.body(n)
	}

	if n.shortcode {
		c.addLoss(LossTemplateTag, line)
	} else {
		c.addLoss(LossComponent, line)
	}

	blocks := c.titled(cmp.Or(title, n.attribute("name")), cmp.Or(n.attribute("href"), n.attribute("link")), c.body(n))

	for _, key := range []string{"description", "caption"} {
		if s := n.attribute(key); s != "" {
			blocks = append(blocks, newBlock(document.BlockNodeParagraph, nil, newTextContent(s, nil)))
		}
	}

	return blocks
}

// body converts the content of a component. The closing tag of one on a
// single line is text when its name is not an HTML tag name, as in
// </Tabs.Tab>, so it is cut off.
func (c *converter) body(n *component) []document.Block {
	blocks := c.children(n)
	if !n.oneLine || len(blocks) == 0 {
		return blocks
	}

	last := &blocks[len(blocks)-1]
	if last.Type != document.BlockNodeParagraph || len(last.Content) == 0 {
		return blocks
	}

	tail := &last.Content[len(last.Content)-1]
	if tail.Type != document.BlockNodeText {
		// NOCOV: a paragraph holds only text nodes.
		return blocks
	}

	tail.Text = strings.TrimRight(strings.TrimSuffix(strings.TrimRight(tail.Text, " "), "</"+n.name+">"), " ")

	if tail.Text != "" {
		return blocks
	}

	last.Content = last.Content[:len(last.Content)-1]
	if len(last.Content) == 0 {
		return blocks[:len(blocks)-1]
	}

	return blocks
}

// steps converts a group of steps. Each step's title is numbered, since
// the editor shows no step numbers.
func (c *converter) steps(n *component) []document.Block {
	var (
		blocks []document.Block
		number int
	)

	for child := n.FirstChild(); child != nil; child = child.NextSibling() {
		step, ok := child.(*component)
		if !ok || !strings.EqualFold(step.name, "step") {
			blocks = append(blocks, c.block(child)...)

			continue
		}

		number++

		c.addLoss(LossComponent, c.line(step))

		title := strconv.Itoa(number) + "."
		if s := step.attribute("title"); s != "" {
			title += " " + s
		}

		blocks = append(blocks, c.titled(title, "", c.body(step))...)
	}

	return blocks
}

// shortcode converts a shortcode inside a line of text. One with a text
// attribute, such as a glossary tooltip, keeps its text. A closing tag is
// dropped without a loss.
func (c *converter) shortcode(n *shortcode, marks []document.Mark) []run {
	if strings.HasPrefix(n.tag.name, "/") {
		return nil
	}

	if s := n.tag.attribute("text"); s != "" {
		return []run{{text: s, marks: marks}}
	}

	c.addLoss(LossTemplateTag, c.line(n.Parent()))

	return nil
}

// titled returns body with title in bold in front of it. The title links
// to href when there is one.
func (c *converter) titled(title, href string, body []document.Block) []document.Block {
	if title == "" {
		return body
	}

	marks := []document.Mark{{Type: _markBold}}
	if href != "" && !document.IsUnsafeLinkScheme(document.LinkScheme(href)) {
		marks = append(marks, newLinkMark(href, "", false))
	}

	return append([]document.Block{newBlock(document.BlockNodeParagraph, nil, newTextContent(title, marks))}, body...)
}

// openingTag reads the opening tag of a component or a shortcode that src
// starts with. It returns the component and the tag's length, or nil when
// src starts with no such tag.
func openingTag(src []byte) (*component, int) {
	if m := _shortcodeTag.FindSubmatch(src); m != nil {
		if m[1][0] == '/' {
			return nil, 0
		}

		return &component{name: string(m[1]), attributes: string(m[2]), shortcode: true}, len(m[0])
	}

	m := _componentName.FindSubmatch(src)
	if m == nil {
		return nil, 0
	}

	end, ok := tagEnd(src)
	if !ok {
		return nil, 0
	}

	return &component{name: string(m[1]), attributes: strings.TrimSuffix(string(src[len(m[0]):end-1]), "/")}, end
}

// openingElement reads the name of an element tag that src starts with,
// and the tag's length. It returns "" and 0 when src starts with no such
// tag.
func openingElement(src []byte) (string, int) {
	m := _elementName.FindSubmatch(src)
	if m == nil {
		return "", 0
	}

	end, ok := tagEnd(src)
	if !ok {
		return "", 0
	}

	return string(m[1]), end
}

// closesItself reports whether tag closes itself, as <Icon /> or
// {{< youtube id />}} do.
func closesItself(tag []byte) bool {
	return bytes.HasSuffix(bytes.TrimRight(tag, ">%}"), []byte("/"))
}

// closesLine reports whether line ends with the closing tag closer.
func closesLine(line, closer string) bool {
	i := max(strings.LastIndex(line, "</"), strings.LastIndex(line, "{{"))

	return i >= 0 && closerOf(line[i:]) == closer
}

// refLinks rewrites each link whose target is a ref or relref shortcode
// to point at the path the shortcode names, so the link resolves like any
// other. Hugo runs shortcodes before it reads Markdown, so this happens
// in code too.
func refLinks(src string) string {
	return _refLink.ReplaceAllString(src, "](<$1$2>)")
}

// endsNearby reports whether one of ends follows in block, within
// _maxTagBytes of where it reads. The tag matches below read on to the end
// of the paragraph when the tag never ends, so a paragraph of open tags
// would otherwise take quadratic time. The reader is left where it was.
func endsNearby(block text.Reader, ends ...string) bool {
	line, pos := block.Position()
	defer block.SetPosition(line, pos)

	for read := 0; read < _maxTagBytes; {
		next, _ := block.PeekLine()
		if next == nil {
			return false
		}

		window := next[:min(len(next), _maxTagBytes-read)]
		found := slices.ContainsFunc(ends, func(end string) bool { return bytes.Contains(window, []byte(end)) })

		if found {
			return true
		}

		read += len(next)

		block.AdvanceLine()
	}

	return false
}

// tooDeep reports whether a block opened under parent would sit more than
// _maxNesting blocks deep. Each opener on a line reads the rest of the
// line, so a line of many openers would otherwise take quadratic time.
func tooDeep(parent ast.Node) bool {
	depth := 0

	for n := parent; n != nil; n = n.Parent() {
		depth++
		if depth > _maxNesting {
			return true
		}
	}

	return false
}

// sourceOffset returns the source offset of byte pos of the line seg
// holds. A tab that indents a nested block is only partly used up, so
// the line starts with padding spaces the source does not have.
func sourceOffset(seg text.Segment, pos int) int {
	return seg.Start + pos - seg.Padding
}

// tagEnd returns the length of the tag that src starts with, up to and
// including its ">". A ">" inside a quoted value or an expression does not
// end it.
func tagEnd(src []byte) (int, bool) {
	var (
		quote byte
		depth int
	)

	for i, b := range src {
		switch {
		case quote != 0:
			if b == quote {
				quote = 0
			}
		case b == '"' || b == '\'' || b == '`':
			quote = b
		case b == '{':
			depth++
		case b == '}' && depth > 0:
			depth--
		case b == '>' && depth == 0:
			return i + 1, true
		}
	}

	return 0, false
}

// lineRest returns the rest of the line in src from offset.
func lineRest(src []byte, offset int) string {
	end := len(src)
	if i := bytes.IndexByte(src[offset:], '\n'); i >= 0 {
		end = offset + i
	}

	return string(src[offset:end])
}
