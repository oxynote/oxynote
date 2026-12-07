package markdown

import (
	"regexp"
	"strings"

	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// _templateParserPriority runs the tag parser after the callout parsers,
// so a GitBook hint stays a callout.
const _templateParserPriority = _calloutParserPriority + 1

var (
	// _templateLine matches a template tag on a line of its own, such as
	// {% tabs %}.
	_templateLine = regexp.MustCompile(`^\{%-?[ \t]*([A-Za-z][\w-]*)(.*?)-?%\}[ \t]*$`)

	// _templateArgument matches one name="value" argument of a tag.
	_templateArgument = regexp.MustCompile(`([A-Za-z][\w-]*)=(?:"([^"]*)"|'([^']*)')`)

	// _kindTemplateTag is the node kind of templateTag.
	_kindTemplateTag = ast.NewNodeKind("TemplateTag")

	// _templateTags is the goldmark extension that parses template tags.
	_templateTags goldmark.Extender = templateTags{}
)

// templateTag is a GitBook or Jekyll template tag on a line of its own.
type templateTag struct {
	ast.BaseBlock

	// name is the tag's name, such as tab or endtabs.
	name string

	// arguments is the text after the name.
	arguments string
}

// Kind returns the tag's node kind.
func (n *templateTag) Kind() ast.NodeKind {
	return _kindTemplateTag
}

// Dump writes the tag for goldmark's debug output.
func (n *templateTag) Dump(src []byte, level int) {
	ast.DumpHelper(n, src, level, map[string]string{"Name": n.name}, nil)
}

// argument returns the value of the tag's argument called name, or ""
// when it has none.
func (n *templateTag) argument(name string) string {
	for _, m := range _templateArgument.FindAllStringSubmatch(n.arguments, -1) {
		if m[1] == name {
			return m[2] + m[3]
		}
	}

	return ""
}

// templateParser parses template tags that fill a line.
type templateParser struct{}

// Trigger returns the character a tag starts with.
func (templateParser) Trigger() []byte {
	return []byte{'{'}
}

// Open reads a line that holds one tag and nothing else.
func (templateParser) Open(_ ast.Node, reader text.Reader, _ parser.Context) (ast.Node, parser.State) {
	line, _ := reader.PeekLine()

	width, pos := util.IndentWidth(line, reader.LineOffset())
	if width > _maxOpeningIndent {
		return nil, parser.NoChildren
	}

	m := _templateLine.FindStringSubmatch(strings.TrimRight(string(line[pos:]), "\n"))
	if m == nil {
		return nil, parser.NoChildren
	}

	reader.AdvanceToEOL()

	return &templateTag{name: strings.ToLower(m[1]), arguments: m[2]}, parser.NoChildren
}

// Continue closes the tag, which is one line long.
func (templateParser) Continue(ast.Node, text.Reader, parser.Context) parser.State {
	return parser.Close
}

// Close does nothing: the tag is complete when it closes.
func (templateParser) Close(ast.Node, text.Reader, parser.Context) {}

// CanInterruptParagraph reports that a tag line ends a paragraph.
func (templateParser) CanInterruptParagraph() bool {
	return true
}

// CanAcceptIndentedLine reports that an indented line opens nothing.
func (templateParser) CanAcceptIndentedLine() bool {
	return false
}

// templateTags adds the template tag parser to goldmark.
type templateTags struct{}

// Extend registers the template tag parser.
func (templateTags) Extend(m goldmark.Markdown) {
	m.Parser().AddOptions(parser.WithBlockParsers(
		util.Prioritized(templateParser{}, _templateParserPriority),
	))
}

// templateTag converts a template tag. A tab's title becomes bold text and
// an embed becomes a link to its URL. Every other tag is dropped, and an
// end tag or a group of tabs is dropped without a loss.
func (c *converter) templateTag(n *templateTag) []document.Block {
	line := c.line(n)

	switch {
	case n.name == "tabs" || strings.HasPrefix(n.name, "end"):
		return nil
	case n.name == "tab":
		c.addLoss(LossContentTab, line)

		if title := n.argument("title"); title != "" {
			return []document.Block{newBoldParagraph(title)}
		}

		return nil
	}

	c.addLoss(LossTemplateTag, line)

	url := n.argument("url")
	if n.name != "embed" || url == "" || document.IsUnsafeLinkScheme(document.LinkScheme(url)) {
		return nil
	}

	return []document.Block{newBlock(document.BlockNodeParagraph, nil, newTextContent(url, []document.Mark{newLinkMark(url, "", false)}))}
}
