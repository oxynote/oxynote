package markdown

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_convertText(t *testing.T) {
	cc := map[string]struct {
		Src     string
		Content string
		Losses  []loss
	}{
		"Empty file": {
			Content: `[{"type":"paragraph"}]`,
		},
		"Runs of lines": {
			Src: "# not a heading\nand *not* bold\r\n\n\n\n  - a\n  - b\n",
			Content: `[
				{"type":"paragraph","content":[{"type":"text","text":"# not a heading and *not* bold"}]},
				{"type":"paragraph","content":[{"type":"text","text":"- a - b"}]}
			]`,
		},
		"Blank line holding spaces": {
			Src: "a\n \t\nb",
			Content: `[
				{"type":"paragraph","content":[{"type":"text","text":"a"}]},
				{"type":"paragraph","content":[{"type":"text","text":"b"}]}
			]`,
		},
		"Invalid UTF-8": {
			Src:     "a\xffb",
			Content: `[{"type":"paragraph","content":[{"type":"text","text":"a\uFFFDb"}]}]`,
			Losses:  []loss{{Kind: LossInvalidUTF8, Line: 1}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			p := convertText([]byte(c.Src))

			assert.Empty(t, p.Name)
			assert.JSONEq(t, c.Content, blocksJSON(t, p.Content.Content))
			assert.Equal(t, c.Losses, p.Losses)
		})
	}

	t.Run("notes.txt", func(t *testing.T) {
		t.Parallel()

		src, err := os.ReadFile("testdata/notes.txt")
		require.NoError(t, err)

		assertGolden(t, "notes.txt", convertText(src))
	})
}
