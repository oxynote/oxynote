package markdown

import (
	"bytes"
	"cmp"
	"regexp"
	"slices"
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

	// fence tracks a fenced code block in the body, so tags inside it are
	// code.
	fence openFence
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

	closer := "</" + name + ">"
	rest := strings.TrimSpace(lineRest(src, start+end))
	n := &element{name: name}

	// a tag that stands alone and has text after it starts a paragraph,
	// and the text is not its content.
	switch alone := closesItself(src[start : start+end]); {
	case alone && rest != "":
		return nil, parser.NoChildren
	case alone:
		n.closed = true
	case closesLine(rest, closer):
		n.closed = true
	default:
		depth, closed := elementBalance([]byte(rest), name, 1)
		switch {
		case closed:
			n.closed = true
		case !elementClosesLater(src, name, start+end, depth):
			return nil, parser.NoChildren
		default:
			n.nested = depth - 1
		}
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

	if n.fence.passCodeFence(string(line)) || n.fence.code != "" {
		n.Lines().Append(seg)
		reader.AdvanceToEOL()

		return parser.Continue | parser.NoChildren
	}

	depth, closed := elementBalance(line, n.name, n.nested+1)
	if !closed {
		n.nested = depth - 1
	}

	n.Lines().Append(seg)
	reader.AdvanceToEOL()

	if closed {
		return parser.Close
	}

	return parser.Continue | parser.NoChildren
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

// elementBalance scans line for tags with name, starting at depth, and
// reports the depth after the line and whether it reached zero.
func elementBalance(line []byte, name string, depth int) (int, bool) {
	for i := 0; i < len(line); {
		next := bytes.IndexByte(line[i:], '<')
		if next < 0 {
			break
		}

		i += next
		rest := line[i:]

		if m := _elementEndTag.FindSubmatch(rest); m != nil {
			if string(m[1]) == name {
				depth--
				if depth == 0 {
					return 0, true
				}
			}

			i += len(m[0])

			continue
		}

		if tag, end := openingElement(rest); tag != "" {
			if tag == name && !closesItself(rest[:end]) {
				depth++
			}

			i += end

			continue
		}

		i++
	}

	return depth, false
}

// elementClosesLater reports whether the element open at depth closes on
// a later line, skipping tags inside fenced code blocks.
func elementClosesLater(src []byte, name string, offset, depth int) bool {
	for offset < len(src) && src[offset] != '\n' {
		offset++
	}

	if offset < len(src) {
		offset++
	}

	var fence openFence

	for line := range strings.Lines(string(src[offset:])) {
		if fence.passCodeFence(line) || fence.code != "" {
			continue
		}

		next, closed := elementBalance([]byte(line), name, depth)
		if closed {
			return true
		}

		depth = next
	}

	return false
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
