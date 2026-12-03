package markdown

import (
	"strings"

	"github.com/oxynote/oxynote/server/core/internal/document"
)

// convertText converts one plain text file. Each run of lines between
// blank lines becomes a paragraph, with its lines joined by spaces, and
// nothing in it is read as Markdown. A line of only spaces is blank too.
func convertText(src []byte) page {
	c := &converter{}

	var (
		blocks []document.Block
		words  []string
	)

	// the added line break ends the last paragraph.
	for line := range strings.SplitSeq(c.normalize(src)+"\n", "\n") {
		if fields := strings.Fields(line); len(fields) > 0 {
			words = append(words, fields...)

			continue
		}

		if len(words) > 0 {
			blocks = append(blocks, newBlock(document.BlockNodeParagraph, nil, newTextContent(strings.Join(words, " "), nil)))
			words = nil
		}
	}

	return page{
		Content: document.RootBlock{
			Type:    document.BlockNodeDoc,
			Content: orEmptyParagraph(blocks),
		},
		Losses: c.losses,
	}
}
