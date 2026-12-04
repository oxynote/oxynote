package markdown

import (
	"bytes"
	"regexp"
	"strings"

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

	// _mdxCommentTag matches an MDX comment, as in {/* vale off */}.
	_mdxCommentTag = regexp.MustCompile(`^\{/\*(?s:.*?)\*/\}`)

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

// inlineComment is an Obsidian comment inside a line, or an MDX comment.
type inlineComment struct {
	ast.BaseInline

	// mdx holds an MDX comment as written. Only an MDX page hides it.
	mdx string
}

// Kind returns the comment's node kind.
func (n *inlineComment) Kind() ast.NodeKind {
	return _kindComment
}

// Dump writes the comment for goldmark's debug output.
func (n *inlineComment) Dump(src []byte, level int) {
	ast.DumpHelper(n, src, level, nil, nil)
}

// commentParser parses a comment block: a line that starts with %%, the
// comment, and a line that ends with %%.
type commentParser struct{}

// Trigger returns the character a comment starts with.
func (commentParser) Trigger() []byte {
	return []byte{'%'}
}

// Open starts a comment block when the line starts with the only %% on
// it, and a later line ends with %%. An opening line with no closing line
// stays text.
func (commentParser) Open(_ ast.Node, reader text.Reader, pc parser.Context) (ast.Node, parser.State) {
	line, seg := reader.PeekLine()

	trimmed := bytes.TrimSpace(line)
	if !bytes.HasPrefix(trimmed, _commentMarker) || bytes.Count(trimmed, _commentMarker) > 1 ||
		!fenceState(pc, reader.Source()).closedAfter(string(_commentMarker), seg.Start) {
		return nil, parser.NoChildren
	}

	reader.AdvanceToEOL()

	return &comment{}, parser.NoChildren
}

// Continue skips the comment's lines up to and including the closing one,
// which ends with %%.
func (commentParser) Continue(_ ast.Node, reader text.Reader, _ parser.Context) parser.State {
	line, _ := reader.PeekLine()

	reader.AdvanceToEOL()

	if closesComment(string(line)) {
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

// closesComment reports whether line ends a comment block.
func closesComment(line string) bool {
	return strings.HasSuffix(strings.TrimSpace(line), string(_commentMarker))
}

// mdxCommentParser parses an MDX comment, which may span lines.
type mdxCommentParser struct{}

// Trigger returns the character a comment starts with.
func (mdxCommentParser) Trigger() []byte {
	return []byte{'{'}
}

// Parse reads a {/* comment */} and skips past it. The comment must end
// within _maxTagBytes, so a paragraph of comments that never end stays
// linear.
func (mdxCommentParser) Parse(_ ast.Node, block text.Reader, _ parser.Context) ast.Node {
	line, seg := block.PeekLine()
	if !bytes.HasPrefix(line, []byte("{/*")) {
		return nil
	}

	src := block.Source()
	if !bytes.Contains(src[seg.Start:min(len(src), seg.Start+_maxTagBytes)], []byte("*/}")) {
		return nil
	}

	m := block.FindSubMatch(_mdxCommentTag)
	if m == nil {
		// NOCOV: the end found above sits in the paragraph, which holds
		// the whole comment.
		return nil
	}

	return &inlineComment{mdx: string(m[0])}
}

// comments adds the comment parsers to goldmark.
type comments struct{}

// Extend registers the comment parsers.
func (comments) Extend(m goldmark.Markdown) {
	m.Parser().AddOptions(
		parser.WithBlockParsers(util.Prioritized(commentParser{}, _commentParserPriority)),
		parser.WithInlineParsers(
			util.Prioritized(inlineCommentParser{}, _commentParserPriority),
			util.Prioritized(mdxCommentParser{}, _commentParserPriority),
		),
	)
}
