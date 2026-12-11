package markdown

import (
	"bytes"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// _highlightParserPriority runs the highlight parser before the
// paragraph parser and goldmark's inline parsers.
const _highlightParserPriority = 150

var (
	// _highlightMarker opens and closes a highlight.
	_highlightMarker = []byte("==")

	// _kindHighlight is the node kind of inlineHighlight.
	_kindHighlight = ast.NewNodeKind("Highlight")

	// _highlights is the goldmark extension that parses highlights.
	_highlights goldmark.Extender = highlights{}
)

// inlineHighlight is an Obsidian ==highlight==. Its span is kept as
// text.
type inlineHighlight struct {
	ast.BaseInline

	// span is the highlight's text.
	span string
}

// Kind returns the node kind.
func (n *inlineHighlight) Kind() ast.NodeKind {
	return _kindHighlight
}

// Dump writes the highlight for goldmark's debug output.
func (n *inlineHighlight) Dump(src []byte, level int) {
	ast.DumpHelper(n, src, level, nil, nil)
}

// highlightParser parses a highlight that opens and closes on one line.
type highlightParser struct{}

// Trigger returns the character a highlight starts with.
func (highlightParser) Trigger() []byte {
	return []byte{'='}
}

// Parse reads an ==...== span on one line.
func (highlightParser) Parse(_ ast.Node, block text.Reader, _ parser.Context) ast.Node {
	line, _ := block.PeekLine()

	if !bytes.HasPrefix(line, _highlightMarker) {
		return nil
	}

	end := bytes.Index(line[len(_highlightMarker):], _highlightMarker)
	if end < 0 {
		return nil
	}

	spanEnd := len(_highlightMarker) + end + len(_highlightMarker)
	block.Advance(spanEnd)

	return &inlineHighlight{span: unescape(line[:spanEnd])}
}

// highlights adds the highlight parser to goldmark.
type highlights struct{}

// Extend registers the highlight parser.
func (highlights) Extend(m goldmark.Markdown) {
	m.Parser().AddOptions(
		parser.WithInlineParsers(
			util.Prioritized(highlightParser{}, _highlightParserPriority),
		),
	)
}
