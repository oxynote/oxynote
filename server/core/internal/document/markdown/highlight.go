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

	spanEnd := highlightSpanEnd(block)
	if spanEnd < 0 {
		return nil
	}

	block.Advance(spanEnd)

	return &inlineHighlight{span: unescape(line[:spanEnd])}
}

// highlightSpanEnd returns the offset just past the == that closes the
// highlight that opens at the start of the block's current line, or -1
// when the block holds no such span on that line. Code spans are
// skipped, so a == inside one is not a closer. A code span that
// continues on a later line makes the highlight unclosable.
func highlightSpanEnd(block text.Reader) int {
	line, _ := block.PeekLine()

	i := len(_highlightMarker)

	for i+1 < len(line) {
		switch {
		case line[i] == '\\' && (line[i+1] == '`' || line[i+1] == '\\'):
			i += 2
		case line[i] == '`':
			n := codeSpanRunLen(line, i)
			j := findCodeSpanCloser(line, i+n, n)

			if j < 0 {
				if hasCodeSpanLater(block, n) {
					return -1
				}

				i += n

				continue
			}

			i = j + n
		case line[i] == '=' && line[i+1] == '=':
			return i + len(_highlightMarker)
		default:
			i++
		}
	}

	return -1
}

// codeSpanRunLen counts the backticks that start a code span run at i.
func codeSpanRunLen(line []byte, i int) int {
	n := 0
	for i+n < len(line) && line[i+n] == '`' {
		n++
	}

	return n
}

// findCodeSpanCloser finds the start of a maximal run of n backticks
// at or after from, or -1 when the line holds no such run.
func findCodeSpanCloser(line []byte, from, n int) int {
	for i := from; i < len(line); {
		switch {
		case line[i] == '\\' && i+1 < len(line) && (line[i+1] == '`' || line[i+1] == '\\'):
			i += 2
		case line[i] == '`':
			j := i
			for j < len(line) && line[j] == '`' {
				j++
			}

			if j-i == n {
				return i
			}

			i = j
		default:
			i++
		}
	}

	return -1
}

// hasCodeSpanLater reports whether a run of n backticks opens a code
// span whose closer is on a later line.
func hasCodeSpanLater(block text.Reader, n int) bool {
	line, seg := block.Position()
	defer block.SetPosition(line, seg)

	for {
		block.AdvanceLine()

		curLine, _ := block.PeekLine()
		if curLine == nil {
			return false
		}

		if findCodeSpanCloser(curLine, 0, n) >= 0 {
			return true
		}
	}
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
