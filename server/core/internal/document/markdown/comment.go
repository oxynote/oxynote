package markdown

import (
	"bytes"
	"regexp"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// _commentParserPriority runs the comment parsers before the paragraph
// parser and goldmark's inline parsers.
const _commentParserPriority = 150

var (
	// _commentMarker opens and closes an Obsidian comment.
	_commentMarker = []byte("%%")

	// _commentLine matches a line that opens or closes a comment block.
	_commentLine = regexp.MustCompile(`^[ \t]*%%[ \t]*\n?$`)

	// _kindComment is the node kind of comment.
	_kindComment = ast.NewNodeKind("Comment")

	// _comments is the goldmark extension that parses Obsidian comments.
	_comments goldmark.Extender = comments{}
)

// comment is an Obsidian %%comment%%, which Obsidian hides. It is a
// block when its markers fill their own lines, and inline otherwise.
type comment struct {
	ast.BaseBlock
}

// Kind returns the comment's node kind.
func (n *comment) Kind() ast.NodeKind {
	return _kindComment
}

// Dump writes the comment for goldmark's debug output.
func (n *comment) Dump(src []byte, level int) {
	ast.DumpHelper(n, src, level, nil, nil)
}

// inlineComment is an Obsidian comment inside a line.
type inlineComment struct {
	ast.BaseInline
}

// Kind returns the comment's node kind.
func (n *inlineComment) Kind() ast.NodeKind {
	return _kindComment
}

// Dump writes the comment for goldmark's debug output.
func (n *inlineComment) Dump(src []byte, level int) {
	ast.DumpHelper(n, src, level, nil, nil)
}

// commentParser parses a comment block: a %% line, the comment, and a
// %% line.
type commentParser struct{}

// Trigger returns the character a comment starts with.
func (commentParser) Trigger() []byte {
	return []byte{'%'}
}

// Open starts a comment block when the line is %% and a closing %% line
// follows. An opening line with no closing line stays text.
func (commentParser) Open(_ ast.Node, reader text.Reader, pc parser.Context) (ast.Node, parser.State) {
	line, seg := reader.PeekLine()
	if !_commentLine.Match(line) || !fenceState(pc, reader.Source()).closedAfter(string(_commentMarker), seg.Start) {
		return nil, parser.NoChildren
	}

	reader.AdvanceToEOL()

	return &comment{}, parser.NoChildren
}

// Continue skips the comment's lines up to and including the closing one.
func (commentParser) Continue(_ ast.Node, reader text.Reader, _ parser.Context) parser.State {
	line, _ := reader.PeekLine()

	reader.AdvanceToEOL()

	if _commentLine.Match(line) {
		return parser.Close
	}

	return parser.Continue | parser.NoChildren
}

// Close does nothing: the comment is dropped.
func (commentParser) Close(ast.Node, text.Reader, parser.Context) {}

// CanInterruptParagraph reports that a comment ends a paragraph.
func (commentParser) CanInterruptParagraph() bool {
	return true
}

// CanAcceptIndentedLine reports that an indented line opens nothing.
func (commentParser) CanAcceptIndentedLine() bool {
	return false
}

// inlineCommentParser parses a comment that opens and closes on one line.
type inlineCommentParser struct{}

// Trigger returns the character a comment starts with.
func (inlineCommentParser) Trigger() []byte {
	return []byte{'%'}
}

// Parse reads a %%comment%% and skips past it.
func (inlineCommentParser) Parse(_ ast.Node, block text.Reader, _ parser.Context) ast.Node {
	line, _ := block.PeekLine()
	if !bytes.HasPrefix(line, _commentMarker) {
		return nil
	}

	end := bytes.Index(line[len(_commentMarker):], _commentMarker)
	if end < 0 {
		return nil
	}

	block.Advance(end + 2*len(_commentMarker))

	return &inlineComment{}
}

// comments adds the comment parsers to goldmark.
type comments struct{}

// Extend registers the comment parsers.
func (comments) Extend(m goldmark.Markdown) {
	m.Parser().AddOptions(
		parser.WithBlockParsers(util.Prioritized(commentParser{}, _commentParserPriority)),
		parser.WithInlineParsers(util.Prioritized(inlineCommentParser{}, _commentParserPriority)),
	)
}
