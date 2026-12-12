package markdown

import (
	"io"
	"testing"

	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/stretchr/testify/assert"
)

func Test_readDocmostPositions(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Sources   []Source
		Positions map[string]string
		Files     map[string]bool
		Err       error
	}{
		"No metadata file": {
			Sources:   []Source{sourceOf("a.md", "A")},
			Positions: map[string]string{},
			Files:     map[string]bool{},
		},
		"Metadata file that cannot be read": {
			Sources: []Source{{Path: "docmost-metadata.json", open: func() (io.ReadCloser, error) { return nil, assert.AnError }}},
			Err:     assert.AnError,
		},
		"Metadata file that is not JSON": {
			Sources:   []Source{sourceOf("docmost-metadata.json", "{")},
			Positions: map[string]string{},
			Files:     map[string]bool{},
		},
		"Metadata file from another source": {
			Sources:   []Source{sourceOf("docmost-metadata.json", `{"source":"notion","pages":{"a.md":{"position":"a0"}}}`)},
			Positions: map[string]string{},
			Files:     map[string]bool{},
		},
		"Metadata file of another shape": {
			Sources:   []Source{sourceOf("docmost-metadata.json", `{"source":"docmost","pages":["a.md"]}`)},
			Positions: map[string]string{},
			Files:     map[string]bool{},
		},
		"Metadata file without pages": {
			Sources:   []Source{sourceOf("docmost-metadata.json", `{"source":"docmost"}`)},
			Positions: map[string]string{},
			Files:     map[string]bool{},
		},
		"Metadata file without positions": {
			Sources:   []Source{sourceOf("docmost-metadata.json", `{"source":"docmost","pages":{"a.md":null}}`)},
			Positions: map[string]string{},
			Files:     map[string]bool{},
		},
		"Page without a position": {
			Sources:   []Source{sourceOf("docmost-metadata.json", `{"source":"docmost","pages":{"a.md":{},"b.md":{"position":"a0"}}}`)},
			Positions: map[string]string{"b.md": "a0"},
			Files:     map[string]bool{"docmost-metadata.json": true},
		},
		"Metadata file at the top": {
			Sources: []Source{sourceOf("docmost-metadata.json", `{
				"source": "docmost",
				"pages": {
					"Lastport%20Engineering.md": {"position": "a0", "parentPath": null},
					"Lastport%20Engineering/Runbooks.md": {"position": "a12Fp", "parentPath": "Lastport%20Engineering.md"},
					"bad%zz.md": {"position": "a1"}
				}
			}`)},
			Positions: map[string]string{
				"Lastport Engineering.md":          "a0",
				"Lastport Engineering/Runbooks.md": "a12Fp",
			},
			Files: map[string]bool{"docmost-metadata.json": true},
		},
		"Metadata file in a folder": {
			Sources:   []Source{sourceOf("export/docmost-metadata.json", `{"source":"docmost","pages":{"Runbooks/On%20call.md":{"position":"Zz"}}}`)},
			Positions: map[string]string{"export/Runbooks/On call.md": "Zz"},
			Files:     map[string]bool{"export/docmost-metadata.json": true},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			positions, files, err := readDocmostPositions(c.Sources)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Positions, positions)
			assert.Equal(t, c.Files, files)
		})
	}
}
