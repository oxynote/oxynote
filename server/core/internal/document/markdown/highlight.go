package markdown

import (
	"regexp"

	"github.com/yuin/goldmark/ast"
)

// _highlight matches an Obsidian ==highlight==. Its text starts and ends
// without a space, so a comparison such as a == b is not one.
var _highlight = regexp.MustCompile(`(?:^|[^=\\])==[^\s=](?:.*?[^\s\\])?==`)

// reportHighlights records the lines that hold a highlight. The editor
// has no highlight, so the text keeps its == marks.
func (c *converter) reportHighlights(root ast.Node) {
	var (
		// lines holds each line's text, with an x for code and the like.
		lines = make([][]byte, len(c.lineStarts)+1)
		line  int
	)

	//nolint:errcheck,gosec // the walker returns no error.
	ast.Walk(root, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}

		switch t, ok := n.(*ast.Text); {
		case ok:
			line = c.lineOf(t.Segment.Start)
			lines[line] = append(lines[line], t.Segment.Value(c.src)...)
		case n.Type() == ast.TypeBlock:
			// two cells of a table row share a line, but not a highlight.
			lines[line] = append(lines[line], '\n')
		case n.Kind() == ast.KindCodeSpan || !n.HasChildren():
			// a == inside code is no marker, but a highlight may hold code.
			lines[line] = append(lines[line], 'x')

			return ast.WalkSkipChildren, nil
		}

		return ast.WalkContinue, nil
	})

	for i, text := range lines {
		if _highlight.Match(text) {
			c.addLoss(LossHighlight, i)
		}
	}
}
