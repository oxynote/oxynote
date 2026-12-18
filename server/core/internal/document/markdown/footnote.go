package markdown

import (
	"regexp"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// _definitionParserPriority runs the definition parser just before
// goldmark's footnote parser, which takes 999.
const _definitionParserPriority = 998

var (
	// _footnoteDefinition matches the start of a footnote definition.
	_footnoteDefinition = regexp.MustCompile(`^\[\^[^\]]*[^\]\s][^\]]*\]:`)

	// _definitionsKey keys the offsets of the footnote definitions in the
	// parser context.
	_definitionsKey = parser.NewContextKey()

	// _footnoteDefinitions is the goldmark extension that notes where
	// footnote definitions start.
	_footnoteDefinitions goldmark.Extender = footnoteDefinitions{}
)

// definitionParser notes where each footnote definition starts and
// leaves the definition to goldmark's footnote parser. goldmark drops a
// definition nothing refers to, so its offset is the only trace of it.
type definitionParser struct{}

// Trigger returns the character a footnote definition starts with.
func (definitionParser) Trigger() []byte {
	return []byte{'['}
}

// Open notes a footnote definition's offset and opens nothing.
func (definitionParser) Open(_ ast.Node, reader text.Reader, pc parser.Context) (ast.Node, parser.State) {
	line, seg := reader.PeekLine()

	if offset := pc.BlockOffset(); offset >= 0 && _footnoteDefinition.Match(line[offset:]) {
		var offsets []int
		if noted, ok := pc.Get(_definitionsKey).([]int); ok {
			offsets = noted
		}

		pc.Set(_definitionsKey, append(offsets, seg.Start+offset-seg.Padding))
	}

	return nil, parser.NoChildren
}

// Continue never runs, since Open opens nothing.
func (definitionParser) Continue(ast.Node, text.Reader, parser.Context) parser.State {
	return parser.Close
}

// Close never runs, since Open opens nothing.
func (definitionParser) Close(ast.Node, text.Reader, parser.Context) {}

// CanInterruptParagraph reports that a definition can follow a paragraph
// line, as goldmark's footnote parser allows.
func (definitionParser) CanInterruptParagraph() bool {
	return true
}

// CanAcceptIndentedLine reports that an indented line opens nothing.
func (definitionParser) CanAcceptIndentedLine() bool {
	return false
}

// footnoteDefinitions adds the definition parser to goldmark.
type footnoteDefinitions struct{}

// Extend registers the definition parser.
func (footnoteDefinitions) Extend(m goldmark.Markdown) {
	m.Parser().AddOptions(parser.WithBlockParsers(
		util.Prioritized(definitionParser{}, _definitionParserPriority),
	))
}

// reportDroppedFootnotes adds a loss for each footnote definition the
// parser noted in pc that root no longer holds.
func (c *converter) reportDroppedFootnotes(root ast.Node, pc parser.Context) {
	kept := map[int]bool{}

	for n := root.LastChild(); n != nil; n = n.PreviousSibling() {
		if list, ok := n.(*east.FootnoteList); ok {
			for f := list.FirstChild(); f != nil; f = f.NextSibling() {
				kept[c.line(f)] = true
			}
		}
	}

	offsets, ok := pc.Get(_definitionsKey).([]int)
	if !ok {
		return
	}

	for _, offset := range offsets {
		if line := c.lineOf(offset); !kept[line] {
			c.addLoss(LossFootnote, line)
		}
	}
}
