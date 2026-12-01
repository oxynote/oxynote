package markdown

import (
	"archive/zip"
	"bytes"
	"io/fs"
	"slices"
	"strings"
	"testing"

	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_SkipReason_Validate(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Reason SkipReason
		Err    error
	}{
		"Known reason":   {Reason: SkipHidden},
		"Unknown reason": {Reason: "lost", Err: ErrInvalidSkipReason},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Reason.Validate())
		})
	}
}

func Test_SkipReason_MarshalText(t *testing.T) {
	t.Parallel()

	text, err := SkipTooLarge.MarshalText()
	require.NoError(t, err)
	assert.Equal(t, "too-large", string(text))
}

func Test_SkipReason_UnmarshalText(t *testing.T) {
	t.Parallel()

	var reason SkipReason

	require.NoError(t, reason.UnmarshalText([]byte(" Hidden ")))
	assert.Equal(t, SkipHidden, reason)
}

func Test_ReadZip(t *testing.T) {
	t.Parallel()

	inner := zipOf(t, map[string]string{"a.md": "# A"})

	cc := map[string]struct {
		Data    []byte
		Sources []Source
		Skipped []Skipped
		Err     error
	}{
		"Not a zip": {
			Data: []byte("not a zip"),
			Err:  ErrInvalidZip,
		},
		"Files, folders and hidden files": {
			Data: zipOf(t, map[string]string{
				"docs/":                "",
				"docs/a.md":            "a",
				"docs/.git/config":     "x",
				"__MACOSX/docs/._a.md": "x",
				"docs/img/logo.png":    "png",
				"docs/big.md":          strings.Repeat("x", _maxMarkdownBytes+1),
			}),
			Sources: []Source{{Path: "docs/a.md", Data: []byte("a")}, {Path: "docs/img/logo.png", Data: []byte("png")}},
			Skipped: []Skipped{
				{Path: "__MACOSX/docs/._a.md", Reason: SkipHidden},
				{Path: "docs/.git/config", Reason: SkipHidden},
				{Path: "docs/big.md", Reason: SkipTooLarge},
			},
		},
		"Unsafe paths": {
			Data:    zipOf(t, map[string]string{"../a.md": "a", "/b.md": "b", `c\d.md`: "c"}),
			Skipped: []Skipped{{Path: "../a.md", Reason: SkipUnsafePath}, {Path: "/b.md", Reason: SkipUnsafePath}, {Path: `c\d.md`, Reason: SkipUnsafePath}},
		},
		"Name in another code page": {
			Data: func() []byte {
				var buf bytes.Buffer

				w := zip.NewWriter(&buf)

				f, err := w.CreateHeader(&zip.FileHeader{Name: "\x8eemai/Gr\x81n.md", NonUTF8: true})
				require.NoError(t, err)

				_, err = f.Write([]byte("a"))
				require.NoError(t, err)
				require.NoError(t, w.Close())

				return buf.Bytes()
			}(),
			Sources: []Source{{Path: "\uFFFDemai/Gr\uFFFDn.md", Data: []byte("a"), RepairedName: true}},
		},
		"Zip inside a zip": {
			Data:    zipOf(t, map[string]string{"export.zip": string(inner)}),
			Sources: []Source{{Path: "a.md", Data: []byte("# A")}},
		},
		"Zip inside a zip inside a zip": {
			Data:    zipOf(t, map[string]string{"outer.zip": string(zipOf(t, map[string]string{"export.zip": string(inner)}))}),
			Sources: []Source{{Path: "export.zip", Data: inner}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			sources, skipped, err := ReadZip(c.Data)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Sources, sources)
			assert.Equal(t, append([]Skipped{}, c.Skipped...), append([]Skipped{}, skipped...))
		})
	}
}

func Test_readZip(t *testing.T) {
	t.Parallel()

	data := zipOf(t, map[string]string{"export.zip": string(zipOf(t, map[string]string{"a.md": "a"}))})

	sources, _, err := readZip(data, false)
	require.NoError(t, err)
	require.Len(t, sources, 1)
	assert.Equal(t, "export.zip", sources[0].Path)
}

func Test_ReadFiles(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Files   []Source
		Sources []Source
		Skipped []Skipped
		Err     error
	}{
		"Files": {
			Files:   []Source{{Path: "a/b.md", Data: []byte("b")}, {Path: "a/.DS_Store", Data: []byte("x")}},
			Sources: []Source{{Path: "a/b.md", Data: []byte("b")}},
			Skipped: []Skipped{{Path: "a/.DS_Store", Reason: SkipHidden}},
		},
		"Name that is not UTF-8": {
			Files:   []Source{{Path: "a/\xffb.md", Data: []byte("b")}},
			Sources: []Source{{Path: "a/\uFFFDb.md", Data: []byte("b"), RepairedName: true}},
		},
		"Too many files": {
			Files: make([]Source, _maxEntries+1),
			Err:   ErrTooLarge,
		},
		"Too many bytes": {
			Files: []Source{{Path: "a.png", Data: make([]byte, _maxFileBytes)}, {Path: "b.png", Data: make([]byte, _maxUnpackedBytes)}},
			Err:   ErrTooLarge,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			sources, skipped, err := ReadFiles(c.Files)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Sources, sources)
			assert.Equal(t, c.Skipped, skipped)
		})
	}
}

func Test_readEntry(t *testing.T) {
	t.Parallel()

	r, err := zip.NewReader(bytes.NewReader(zipOf(t, map[string]string{"a.md": "abcd"})), int64(len(zipOf(t, map[string]string{"a.md": "abcd"}))))
	require.NoError(t, err)

	cc := map[string]struct {
		Limit  int64
		Result []byte
		Err    error
	}{
		"Within the limit": {Limit: 4, Result: []byte("abcd")},
		"Past the limit":   {Limit: 3, Err: ErrTooLarge},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			data, err := readEntry(r.File[0], c.Limit)
			testutil.AssertEqualError(t, c.Err, err)
			assert.Equal(t, c.Result, data)
		})
	}
}

func Test_repairName(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Name     string
		Result   string
		Repaired bool
	}{
		"UTF-8 name":          {Name: "Žemaičiai/a.md", Result: "Žemaičiai/a.md"},
		"Name with bad bytes": {Name: "\x8eemai/a.md", Result: "\uFFFDemai/a.md", Repaired: true},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			name, repaired := repairName(c.Name)
			assert.Equal(t, c.Result, name)
			assert.Equal(t, c.Repaired, repaired)
		})
	}
}

func Test_skipReason(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Name   string
		Mode   fs.FileMode
		Reason SkipReason
		Skip   bool
	}{
		"Plain file":     {Name: "a/b.md"},
		"Parent path":    {Name: "a/../../b.md", Reason: SkipUnsafePath, Skip: true},
		"Backslash":      {Name: `a\b.md`, Reason: SkipUnsafePath, Skip: true},
		"Symlink":        {Name: "a.md", Mode: fs.ModeSymlink, Reason: SkipSymlink, Skip: true},
		"Dot folder":     {Name: ".gitbook/a.md", Reason: SkipHidden, Skip: true},
		"macOS metadata": {Name: "__MACOSX/a.md", Reason: SkipHidden, Skip: true},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			reason, skip := skipReason(c.Name, c.Mode)
			assert.Equal(t, c.Reason, reason)
			assert.Equal(t, c.Skip, skip)
		})
	}
}

func Test_dropOversized(t *testing.T) {
	t.Parallel()

	sources := []Source{
		{Path: "a.md", Data: make([]byte, _maxMarkdownBytes)},
		{Path: "b.md", Data: make([]byte, _maxMarkdownBytes+1)},
		{Path: "c.pdf", Data: make([]byte, _maxMarkdownBytes+1)},
	}

	kept, skipped := dropOversized(sources)
	assert.Equal(t, []Source{sources[0], sources[2]}, kept)
	assert.Equal(t, []Skipped{{Path: "b.md", Reason: SkipTooLarge}}, skipped)
}

func Test_isMarkdown(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Name   string
		Result bool
	}{
		"Markdown":       {Name: "a/B.MD", Result: true},
		"Long extension": {Name: "a.markdown", Result: true},
		"MDX":            {Name: "a.mdx", Result: true},
		"Image":          {Name: "a.png", Result: false},
		"No extension":   {Name: "README", Result: false},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, isMarkdown(c.Name))
		})
	}
}

// zipOf returns a zip archive of files, added in path order. A path
// ending in "/" is a folder.
func zipOf(t *testing.T, files map[string]string) []byte {
	t.Helper()

	var buf bytes.Buffer

	w := zip.NewWriter(&buf)

	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}

	slices.Sort(names)

	for _, name := range names {
		f, err := w.Create(name)
		require.NoError(t, err)

		_, err = f.Write([]byte(files[name]))
		require.NoError(t, err)
	}

	require.NoError(t, w.Close())

	return buf.Bytes()
}
