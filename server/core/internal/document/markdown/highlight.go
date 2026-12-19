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

	spanEnd := highlightSpanEnd(line)
	if spanEnd < 0 {
		return nil
	}

	block.Advance(spanEnd)

	return &inlineHighlight{span: unescape(line[:spanEnd])}
}

// highlightSpanEnd returns the offset just past the == that closes the
// highlight that opens at the start of line, or -1 when line holds no
// such span. Code spans are skipped, so a == inside one is not a
// closer. An unmatched backtick is literal text.
func highlightSpanEnd(line []byte) int {
	i := len(_highlightMarker)

	for i+1 < len(line) {
		switch {
		case line[i] == '`':
			j := bytes.IndexByte(line[i+1:], '`')
			if j < 0 {
				i++
				continue
			}

			i += j + len(_highlightMarker)
		case line[i] == '=' && line[i+1] == '=':
			return i + len(_highlightMarker)
		default:
			i++
		}
	}

	return -1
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
