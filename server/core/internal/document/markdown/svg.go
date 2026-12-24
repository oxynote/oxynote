package markdown

import (
	"bytes"
	"regexp"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

const (
	// _svgParserPriority runs the SVG parser after callouts and before
	// HTML blocks.
	_svgParserPriority = 160
)

var (
	// _svgTag matches an SVG opening or closing tag. An opening tag may
	// continue over several lines.
	_svgTag = regexp.MustCompile(`</?svg(?:\s|/?>)`)

	// _mdxKey holds whether the page is MDX, so the SVG parser only runs
	// on MDX pages.
	_mdxKey = parser.NewContextKey()

	// _svgEndsKey holds the closing offset of each SVG opening tag.
	_svgEndsKey = parser.NewContextKey()

	// _kindSVG is the node kind of svg.
	_kindSVG = ast.NewNodeKind("SVG")
)

// svg is a whole SVG element of an MDX page.
type svg struct {
	ast.BaseBlock

	// end is the source offset just past the closing tag.
	end int
}

// Kind returns the SVG's node kind.
func (n *svg) Kind() ast.NodeKind {
	return _kindSVG
}

// Dump writes the SVG for goldmark's debug output.
func (n *svg) Dump(src []byte, level int) {
	ast.DumpHelper(n, src, level, nil, nil)
}

// svgParser parses an SVG element on MDX pages as one block.
type svgParser struct{}

// Trigger returns the character a tag starts with.
func (svgParser) Trigger() []byte {
	return []byte{'<'}
}

// Open starts an SVG when its opening tag closes later.
func (svgParser) Open(parent ast.Node, reader text.Reader, pc parser.Context) (ast.Node, parser.State) {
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

	end, ok := svgEndsFor(pc, src)[start]
	if !ok {
		return nil, parser.NoChildren
	}

	n := &svg{end: end}
	n.Lines().Append(seg)
	reader.AdvanceToEOL()

	return n, parser.NoChildren
}

// Continue adds lines up to the SVG's closing tag.
func (svgParser) Continue(node ast.Node, reader text.Reader, _ parser.Context) parser.State {
	n, ok := node.(*svg)
	if !ok {
		// NOCOV: goldmark calls Continue only with the node Open returned.
		return parser.Close
	}

	line, seg := reader.PeekLine()
	if n.end <= seg.Start {
		return parser.Close
	}

	if n.end <= seg.Stop {
		pos := n.end - seg.Start + seg.Padding
		if pos >= len(line) || len(bytes.TrimSpace(line[pos:])) == 0 {
			n.Lines().Append(seg)
			reader.AdvanceToEOL()
		} else {
			n.Lines().Append(text.NewSegmentPadding(seg.Start, n.end, seg.Padding))
			reader.Advance(pos)
		}

		return parser.Close
	}

	n.Lines().Append(seg)
	reader.AdvanceToEOL()

	return parser.Continue | parser.NoChildren
}

// Close does nothing: an SVG is complete when its closing tag is read.
func (svgParser) Close(ast.Node, text.Reader, parser.Context) {}

// CanInterruptParagraph reports that an SVG opening tag ends a paragraph.
func (svgParser) CanInterruptParagraph() bool {
	return true
}

// CanAcceptIndentedLine reports that an indented line opens nothing.
func (svgParser) CanAcceptIndentedLine() bool {
	return false
}

// svgEndsFor returns the closing offset of each SVG opening tag in src,
// building the map once per parse context.
func svgEndsFor(pc parser.Context, src []byte) map[int]int {
	if ends, ok := pc.Get(_svgEndsKey).(map[int]int); ok {
		return ends
	}

	ends := map[int]int{}

	var open []int

	for _, m := range _svgTag.FindAllIndex(src, -1) {
		start := m[0]

		end, ok := tagEnd(src[start:min(len(src), start+_maxTagBytes)])
		if !ok {
			continue
		}

		if src[start+1] == '/' {
			if len(open) == 0 {
				continue
			}

			i := len(open) - 1
			ends[open[i]] = start + end
			open = open[:i]

			continue
		}

		if closesItself(src[start : start+end]) {
			continue
		}

		open = append(open, start)
	}

	pc.Set(_svgEndsKey, ends)

	return ends
}
