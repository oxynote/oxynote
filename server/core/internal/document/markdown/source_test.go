package markdown

import (
	"archive/zip"
	"bytes"
	"cmp"
	"hash/crc32"
	stdimage "image"
	"image/png"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/iotest"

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

func Test_Source_read(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Source Source
		Result []byte
		Err    error
	}{
		"Error returned by open": {
			Source: Source{Path: "a.md", open: func() (io.ReadCloser, error) { return nil, assert.AnError }},
			Err:    assert.AnError,
		},
		"Error returned by Read": {
			Source: Source{Path: "a.md", open: func() (io.ReadCloser, error) { return io.NopCloser(iotest.ErrReader(assert.AnError)), nil }},
			Err:    assert.AnError,
		},
		"Successful read": {
			Source: sourceOf("a.md", "# A"),
			Result: []byte("# A"),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			data, err := c.Source.read()
			testutil.AssertEqualError(t, c.Err, err)
			assert.Equal(t, c.Result, data)
		})
	}
}

func Test_Source_contentType(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Source Source
		Result string
	}{
		"Error returned by open": {
			Source: Source{open: func() (io.ReadCloser, error) { return nil, assert.AnError }},
			Result: _defaultContentType,
		},
		"Error returned by Read": {
			Source: Source{open: func() (io.ReadCloser, error) { return io.NopCloser(iotest.ErrReader(assert.AnError)), nil }},
			Result: _defaultContentType,
		},
		"Image": {
			Source: sourceOf("a.png", _png),
			Result: "image/png",
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, c.Source.contentType())
		})
	}
}

func Test_Source_imageWidth(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Source Source
		Result int
	}{
		"Error returned by open": {
			Source: Source{open: func() (io.ReadCloser, error) { return nil, assert.AnError }},
		},
		"File that is not an image": {
			Source: sourceOf("a.png", _png),
		},
		"Image": {
			Source: sourceOf("a.png", pngOf(t, 640)),
			Result: 640,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, c.Source.imageWidth())
		})
	}
}

func Test_ReadUpload(t *testing.T) {
	t.Parallel()

	archive := zipOf(t, map[string]string{"Home.md": "# Home"})

	cc := map[string]struct {
		Spool   string
		Parts   []Part
		Sources []string
		Err     error
	}{
		"Zip archive": {
			Spool:   "x" + string(archive),
			Parts:   []Part{{Path: "My Wiki.ZIP", Offset: 1, Size: int64(len(archive))}},
			Sources: []string{"Home.md=# Home"},
		},
		"Archive that is no zip": {
			Spool: "x",
			Parts: []Part{{Path: "a.zip", Size: 1}},
			Err:   ErrInvalidZip,
		},
		"Loose files": {
			Spool:   "ax",
			Parts:   []Part{{Path: "a.md", Size: 1}, {Path: "b.zip", Offset: 1, Size: 1}},
			Sources: []string{"a.md=a", "b.zip=x"},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			upload, err := ReadUpload(spoolOf(t, []byte(c.Spool)), c.Parts)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Sources, describeSources(t, upload.Sources))
			assert.Empty(t, upload.Skipped)
		})
	}
}

func Test_readZip(t *testing.T) {
	t.Parallel()

	inner := zipOf(t, map[string]string{"a.md": "# A"})
	big := zipOf(t, map[string]string{"a.md": strings.Repeat("x", 100)})

	cc := map[string]struct {
		Data    []byte
		Budget  int64
		Sources []string
		Skipped []Skipped
		Err     error
	}{
		"Not a zip": {
			Data: []byte("not a zip"),
			Err:  ErrInvalidZip,
		},
		"Too many files": {
			Data: zipOf(t, func() map[string]string {
				files := make(map[string]string, _maxEntries+1)
				for i := range _maxEntries + 1 {
					files[itoa(i)+".md"] = ""
				}

				return files
			}()),
			Err: ErrTooLarge,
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
			Sources: []string{"docs/a.md=a", "docs/img/logo.png=png"},
			Skipped: []Skipped{
				{Path: "__MACOSX/docs/._a.md", Reason: SkipHidden},
				{Path: "docs/.git/config", Reason: SkipHidden},
				{Path: "docs/big.md", Reason: SkipTooLarge},
			},
		},
		"Unsafe paths": {
			Data:    zipOf(t, map[string]string{"../a.md": "a", "/../b.md": "b", `c\d.md`: "c"}),
			Sources: []string{},
			Skipped: []Skipped{{Path: "../a.md", Reason: SkipUnsafePath}, {Path: "../b.md", Reason: SkipUnsafePath}, {Path: `c\d.md`, Reason: SkipUnsafePath}},
		},
		"Docmost attachments": {
			Data:    zipOf(t, map[string]string{"a.md": "![x](files/1/x.png)", "/files/": "", "/files/1/x.png": "png", "a/b.md": "![y](files/2/y.png)", "a//files/2/y.png": "png"}),
			Sources: []string{"files/1/x.png=png", "a.md=![x](files/1/x.png)", "a/files/2/y.png=png", "a/b.md=![y](files/2/y.png)"},
		},
		"Names in another code page": {
			Data: func() []byte {
				var buf bytes.Buffer

				w := zip.NewWriter(&buf)

				for _, name := range []string{"\x8eemai/Gr\x81n.md", "\x8e/a.md", "\x99/b.md"} {
					f, err := w.CreateHeader(&zip.FileHeader{Name: name, NonUTF8: true})
					require.NoError(t, err)

					_, err = f.Write([]byte("a"))
					require.NoError(t, err)
				}

				require.NoError(t, w.Close())

				return buf.Bytes()
			}(),
			Sources: []string{"repaired Äemai/Grün.md=a", "repaired Ä/a.md=a", "repaired Ö/b.md=a"},
		},
		"Files past the budget": {
			Data:   zipOf(t, map[string]string{"a.md": "abc", "b.md": "def"}),
			Budget: 5,
			Err:    ErrTooLarge,
		},
		"Zip inside a zip": {
			Data:    storedZipOf(t, "export.zip", inner),
			Sources: []string{"a.md=# A"},
		},
		"Compressed zip inside a zip": {
			Data:    zipOf(t, map[string]string{"export.zip": string(inner)}),
			Sources: []string{"a.md=# A"},
		},
		"Zip inside a zip beside hidden files": {
			Data:    zipOf(t, map[string]string{"export.zip": string(inner), "__MACOSX/._export.zip": "x", ".DS_Store": "x"}),
			Sources: []string{"a.md=# A"},
		},
		"Zip inside a zip beside another skipped file": {
			Data:    zipOf(t, map[string]string{"export.zip": string(inner), "a/../../b.md": "x"}),
			Sources: []string{"export.zip=" + string(inner)},
			Skipped: []Skipped{{Path: "a/../../b.md", Reason: SkipUnsafePath}},
		},
		"Zip inside a zip with a broken header": {
			Data: func() []byte {
				data := storedZipOf(t, "export.zip", inner)
				data[0] = 'x'

				return data
			}(),
			Err: ErrInvalidZip,
		},
		"Unreadable zip inside a zip": {
			Data: storedZipOf(t, "export.zip", []byte("not a zip")),
			Err:  ErrInvalidZip,
		},
		"Zip inside a zip past the budget together": {
			Data:   storedZipOf(t, "export.zip", big),
			Budget: int64(len(big)) + 50,
			Err:    ErrTooLarge,
		},
		"Zip inside a zip inside a zip": {
			Data:    storedZipOf(t, "outer.zip", storedZipOf(t, "export.zip", inner)),
			Sources: []string{"export.zip=" + string(inner)},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			budget := cmp.Or(c.Budget, int64(_maxUnpackedBytes))

			spool := spoolOf(t, c.Data)

			sources, skipped, err := readZip(spool, io.NewSectionReader(spool, 0, int64(len(c.Data))), budget, true)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Sources, describeSources(t, sources))
			assert.Equal(t, append([]Skipped{}, c.Skipped...), append([]Skipped{}, skipped...))
		})
	}
}

func Test_readFiles(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Spool   string
		Parts   []Part
		Sources []string
		Skipped []Skipped
		Err     error
	}{
		"Files": {
			Spool:   "bx",
			Parts:   []Part{{Path: "a/b.md", Size: 1}, {Path: "a/.DS_Store", Offset: 1, Size: 1}},
			Sources: []string{"a/b.md=b"},
			Skipped: []Skipped{{Path: "a/.DS_Store", Reason: SkipHidden}},
		},
		"Name that is not UTF-8": {
			Spool:   "b",
			Parts:   []Part{{Path: "a/Gr\x81n.md", Size: 1}},
			Sources: []string{"repaired a/Grün.md=b"},
		},
		"Same path twice": {
			Spool:   "ab",
			Parts:   []Part{{Path: "a.md", Size: 1}, {Path: "a.md", Offset: 1, Size: 1}},
			Sources: []string{"a.md=a", "a 2.md=b"},
		},
		"Oversized file": {
			Spool:   "",
			Parts:   []Part{{Path: "a.md", Size: _maxMarkdownBytes + 1}},
			Sources: []string{},
			Skipped: []Skipped{{Path: "a.md", Reason: SkipTooLarge}},
		},
		"Too many files": {
			Parts: make([]Part, _maxEntries+1),
			Err:   ErrTooLarge,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			sources, skipped, err := readFiles(strings.NewReader(c.Spool), c.Parts)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Sources, describeSources(t, sources))
			assert.Equal(t, c.Skipped, skipped)
		})
	}
}

func Test_openEntry(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Data   []byte
		Result []byte
		Err    error
	}{
		"Unknown compression": {
			Data: rawZipOf(t, &zip.FileHeader{Name: "a.md", Method: 99}, []byte("a")),
			Err:  ErrInvalidZip,
		},
		"Successful open": {
			Data:   zipOf(t, map[string]string{"a.md": "abcd"}),
			Result: []byte("abcd"),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			r, err := zip.NewReader(bytes.NewReader(c.Data), int64(len(c.Data)))
			require.NoError(t, err)

			rc, err := openEntry(r.File[0])
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			data, err := io.ReadAll(rc)
			require.NoError(t, err)
			assert.Equal(t, c.Result, data)
		})
	}
}

func Test_innerArchive(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Data        []byte
		ClosedSpool bool
		Result      string
		Err         error
	}{
		"Stored entry with a broken header": {
			Data: func() []byte {
				data := storedZipOf(t, "export.zip", []byte("inner"))
				data[0] = 'x'

				return data
			}(),
			Err: ErrInvalidZip,
		},
		"Stored entry": {
			Data:   storedZipOf(t, "export.zip", []byte("inner")),
			Result: "inner",
		},
		"Entry with unknown compression": {
			Data: rawZipOf(t, &zip.FileHeader{Name: "export.zip", Method: 99}, []byte("inner")),
			Err:  ErrInvalidZip,
		},
		"Compressed entry that cannot be read": {
			Data: rawZipOf(t, &zip.FileHeader{Name: "export.zip", Method: zip.Deflate, UncompressedSize64: 5}, []byte{0xFF, 0xFF}),
			Err:  ErrInvalidZip,
		},
		"Spool that cannot be written": {
			Data:        zipOf(t, map[string]string{"export.zip": "inner"}),
			ClosedSpool: true,
			Err:         assert.AnError,
		},
		"Compressed entry": {
			Data:   zipOf(t, map[string]string{"export.zip": "inner"}),
			Result: "inner",
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			archive := bytes.NewReader(c.Data)

			r, err := zip.NewReader(archive, int64(len(c.Data)))
			require.NoError(t, err)

			spool, err := os.CreateTemp(t.TempDir(), "spool")
			require.NoError(t, err)

			if c.ClosedSpool {
				require.NoError(t, spool.Close())
			} else {
				t.Cleanup(func() { assert.NoError(t, spool.Close()) })
			}

			inner, err := innerArchive(spool, archive, r.File[0])
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			data, err := io.ReadAll(inner)
			require.NoError(t, err)
			assert.Equal(t, c.Result, string(data))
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
		"UTF-8 name":            {Name: "Žemaičiai/a.md", Result: "Žemaičiai/a.md"},
		"Name in code page 437": {Name: "\x8eemai/Gr\x81n.md", Result: "Äemai/Grün.md", Repaired: true},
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

func Test_separateNames(t *testing.T) {
	t.Parallel()

	sources := []Source{
		{Path: "Ä.md"},
		repaired(Source{Path: "Ä.md"}),
		repaired(Source{Path: "Ä.md"}),
		repaired(Source{Path: "Ä/a"}),
		repaired(Source{Path: "b.md"}),
		{Path: "c.md"},
		{Path: "c.md"},
		{Path: "c 2.md"},
	}

	separateNames(sources)

	paths := make([]string, 0, len(sources))
	for _, s := range sources {
		paths = append(paths, s.Path)
	}

	assert.Equal(t, []string{"Ä.md", "Ä 2.md", "Ä 3.md", "Ä/a", "b.md", "c.md", "c 3.md", "c 2.md"}, paths)
}

func Test_skipReason(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Name   string
		Mode   fs.FileMode
		Reason SkipReason
		Skip   bool
	}{
		"Plain file":                    {Name: "a/b.md"},
		"Parent path":                   {Name: "a/../../b.md", Reason: SkipUnsafePath, Skip: true},
		"Backslash":                     {Name: `a\b.md`, Reason: SkipUnsafePath, Skip: true},
		"Symlink":                       {Name: "a.md", Mode: fs.ModeSymlink, Reason: SkipSymlink, Skip: true},
		"Dot folder":                    {Name: ".gitbook/a.md", Reason: SkipHidden, Skip: true},
		"macOS metadata":                {Name: "__MACOSX/a.md", Reason: SkipHidden, Skip: true},
		"GitBook assets":                {Name: "docs/.gitbook/assets/a.png"},
		"GitBook assets folder name":    {Name: ".gitbook/assets", Reason: SkipHidden, Skip: true},
		"Hidden file in GitBook assets": {Name: ".gitbook/assets/.DS_Store", Reason: SkipHidden, Skip: true},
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
		{Path: "a.md", Size: _maxMarkdownBytes},
		{Path: "b.md", Size: _maxMarkdownBytes + 1},
		{Path: "c.pdf", Size: _maxMarkdownBytes + 1},
	}

	kept, skipped := dropOversized(sources)
	assert.Equal(t, []Source{sources[0], sources[2]}, kept)
	assert.Equal(t, []Skipped{{Path: "b.md", Reason: SkipTooLarge}}, skipped)
}

func Test_isPage(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Name   string
		Result bool
	}{
		"Markdown":       {Name: "a/B.MD", Result: true},
		"Long extension": {Name: "a.markdown", Result: true},
		"MDX":            {Name: "a.mdx", Result: true},
		"Image":          {Name: "a.png", Result: false},
		"Plain text":     {Name: "notes.TXT", Result: true},
		"No extension":   {Name: "README", Result: false},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, isPage(c.Name))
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

// spoolOf returns a spool file that holds data.
func spoolOf(t *testing.T, data []byte) *os.File {
	t.Helper()

	f, err := os.CreateTemp(t.TempDir(), "spool")
	require.NoError(t, err)

	t.Cleanup(func() { assert.NoError(t, f.Close()) })

	_, err = f.Write(data)
	require.NoError(t, err)

	return f
}

// sourceOf returns a source whose file at p holds data.
func sourceOf(p, data string) Source {
	return Source{
		Path: p,
		Size: int64(len(data)),
		open: func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(data)), nil },
	}
}

// pngOf returns a PNG image of the given width, one pixel high.
func pngOf(t *testing.T, width int) string {
	t.Helper()

	var buf bytes.Buffer

	require.NoError(t, png.Encode(&buf, stdimage.NewGray(stdimage.Rect(0, 0, width, 1))))

	return buf.String()
}

// repaired returns s with its name marked as repaired.
func repaired(s Source) Source {
	s.repairedName = true

	return s
}

func Test_entryReader_Read(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Reader io.Reader
		Err    error
	}{
		"End of the entry": {
			Reader: strings.NewReader(""),
			Err:    io.EOF,
		},
		"Bytes that do not match the header": {
			Reader: iotest.ErrReader(zip.ErrChecksum),
			Err:    ErrInvalidZip,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			_, err := entryReader{ReadCloser: io.NopCloser(c.Reader)}.Read(make([]byte, 1))
			testutil.AssertEqualError(t, c.Err, err)
		})
	}
}

// storedZipOf returns a zip archive holding data uncompressed at name.
func storedZipOf(t *testing.T, name string, data []byte) []byte {
	t.Helper()

	return rawZipOf(t, &zip.FileHeader{Name: name, Method: zip.Store, CRC32: crc32.ChecksumIEEE(data), UncompressedSize64: uint64(len(data))}, data)
}

// rawZipOf returns a zip archive holding one entry with header h whose
// stored bytes are raw.
func rawZipOf(t *testing.T, h *zip.FileHeader, raw []byte) []byte {
	t.Helper()

	var buf bytes.Buffer

	w := zip.NewWriter(&buf)

	h.CompressedSize64 = uint64(len(raw))

	f, err := w.CreateRaw(h)
	require.NoError(t, err)

	_, err = f.Write(raw)
	require.NoError(t, err)
	require.NoError(t, w.Close())

	return buf.Bytes()
}

// describeSources returns each source as "path=bytes", led by "repaired "
// when its name was repaired.
func describeSources(t *testing.T, sources []Source) []string {
	t.Helper()

	out := make([]string, 0, len(sources))

	for _, s := range sources {
		data, err := s.read()
		require.NoError(t, err)

		prefix := ""
		if s.repairedName {
			prefix = "repaired "
		}

		out = append(out, prefix+s.Path+"="+string(data))
	}

	return out
}
