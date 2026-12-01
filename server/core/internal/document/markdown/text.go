package markdown

import (
	"strings"

	"github.com/oxynote/oxynote/server/core/internal/document"
)

// convertText converts one plain text file. Each run of lines between
// blank lines becomes a paragraph, with its lines joined by spaces, and
// nothing in it is read as Markdown.
func convertText(src []byte) page {
	c := &converter{}

	var blocks []document.Block

	for run := range strings.SplitSeq(c.normalize(src), "\n\n") {
		text := strings.Join(strings.Fields(run), " ")
		if text == "" {
			continue
		}

		blocks = append(blocks, newBlock(document.BlockNodeParagraph, nil, newTextContent(text, nil)))
	}

	return page{
		Content: document.RootBlock{
			Type:    document.BlockNodeDoc,
			Content: orEmptyParagraph(blocks),
		},
		Losses: c.losses,
	}
}
