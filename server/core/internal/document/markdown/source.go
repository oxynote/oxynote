package markdown

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/oxynote/oxynote/server/core/pkg/errutil"
)

// MaxUploadBytes is the most bytes an import upload may hold, the same as
// the front door allows.
const MaxUploadBytes = 30 << 20

const (
	// _maxEntries is the most files one import may hold.
	_maxEntries = 5000

	// _maxUnpackedBytes is the most bytes one import may hold once
	// unpacked.
	_maxUnpackedBytes = 200 << 20

	// _maxMarkdownBytes is the largest Markdown file an import takes.
	_maxMarkdownBytes = 2 << 20

	// _maxFileBytes is the largest other file an import takes, the most
	// a file block holds.
	_maxFileBytes = 25 << 20
)

// All available SkipReason constants.
const (
	SkipHidden       SkipReason = "hidden"
	SkipTooLarge     SkipReason = "too-large"
	SkipSymlink      SkipReason = "symlink"
	SkipUnsafePath   SkipReason = "unsafe-path"
	SkipUnreferenced SkipReason = "unreferenced"
	SkipNotStored    SkipReason = "not-stored"
)

var (
	// ErrInvalidZip is returned when an upload is not a zip archive that
	// can be read.
	ErrInvalidZip = errutil.New(http.StatusBadRequest, "import.invalid_zip", "the upload is not a readable zip archive")

	// ErrTooLarge is returned when an import holds too many files or bytes.
	ErrTooLarge = errutil.New(http.StatusBadRequest, "import.too_large", "the import holds too many files or bytes")

	// ErrInvalidSkipReason is returned when a skip reason is not a known
	// one.
	ErrInvalidSkipReason = errutil.New(http.StatusBadRequest, "import.invalid_skip_reason", "invalid skip reason")
)

// SkipReason specifies why an import left a file out.
type SkipReason string

// Validate reports whether the skip reason is a known one.
func (r SkipReason) Validate() error {
	switch r {
	case SkipHidden,
		SkipTooLarge,
		SkipSymlink,
		SkipUnsafePath,
		SkipUnreferenced,
		SkipNotStored:
		return nil
	default:
		return ErrInvalidSkipReason
	}
}

// MarshalText returns the skip reason as text.
func (r SkipReason) MarshalText() ([]byte, error) {
	return []byte(r), nil
}

// UnmarshalText parses a skip reason.
func (r *SkipReason) UnmarshalText(text []byte) error {
	*r = SkipReason(strings.ToLower(strings.TrimSpace(string(text))))

	return nil
}

// Source is one file of an import.
type Source struct {
	// Path specifies the file's slash-separated path inside the import.
	Path string

	// Data specifies the file's bytes.
	Data []byte

	// RepairedName indicates that Path was not valid UTF-8, so its bad
	// bytes were replaced.
	RepairedName bool
}

// Skipped is a file an import left out.
type Skipped struct {
	// Path specifies the file's path inside the import.
	Path string `json:"path"`

	// Reason specifies why the file was left out.
	Reason SkipReason `json:"reason"`
}

// Upload is what an import upload holds.
type Upload struct {
	// Name specifies the uploaded zip's name without its extension, or is
	// empty for loose files.
	Name string

	// Sources specifies the files the import takes.
	Sources []Source

	// Skipped specifies the files the import leaves out.
	Skipped []Skipped
}

// ReadUpload returns what an upload holds. One file named *.zip is an
// archive, and any other files are the import itself, each named by its
// path inside the chosen folder.
func ReadUpload(files []Source) (Upload, error) {
	if len(files) == 1 && strings.EqualFold(path.Ext(files[0].Path), ".zip") {
		sources, skipped, err := readZip(files[0].Data, _maxUnpackedBytes, true)

		return Upload{Name: fileStem(files[0].Path), Sources: sources, Skipped: skipped}, err
	}

	sources, skipped, err := readFiles(files)

	return Upload{Sources: sources, Skipped: skipped}, err
}

// readZip returns the files of a zip archive that an import takes, and
// the ones it leaves out. Together they hold at most budget bytes. When
// unwrap is set, an archive whose only file is another archive, as a
// Notion export is, is opened once more.
func readZip(data []byte, budget int64, unwrap bool) ([]Source, []Skipped, error) {
	r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, nil, ErrInvalidZip
	}

	if len(r.File) > _maxEntries {
		return nil, nil, ErrTooLarge
	}

	var (
		sources  []Source
		skipped  []Skipped
		unpacked int64
	)

	for _, f := range r.File {
		if f.FileInfo().IsDir() {
			continue
		}

		name, repaired := repairName(f.Name)

		if reason, skip := skipReason(name, f.Mode()); skip {
			skipped = append(skipped, Skipped{Path: name, Reason: reason})

			continue
		}

		content, err := readEntry(f, budget-unpacked)
		if err != nil {
			return nil, nil, err
		}

		unpacked += int64(len(content))
		sources = append(sources, Source{Path: name, Data: content, RepairedName: repaired})
	}

	if unwrap && len(sources) == 1 && len(skipped) == 0 && strings.EqualFold(path.Ext(sources[0].Path), ".zip") {
		return readZip(sources[0].Data, budget-unpacked, false)
	}

	sources, tooLarge := dropOversized(sources)

	return sources, append(skipped, tooLarge...), nil
}

// readFiles returns the uploaded files that an import takes, and the ones
// it leaves out.
func readFiles(files []Source) ([]Source, []Skipped, error) {
	if len(files) > _maxEntries {
		return nil, nil, ErrTooLarge
	}

	var (
		sources []Source
		skipped []Skipped
		total   int
	)

	for _, f := range files {
		total += len(f.Data)
		if total > _maxUnpackedBytes {
			return nil, nil, ErrTooLarge
		}

		f.Path, f.RepairedName = repairName(f.Path)

		if reason, skip := skipReason(f.Path, 0); skip {
			skipped = append(skipped, Skipped{Path: f.Path, Reason: reason})

			continue
		}

		sources = append(sources, f)
	}

	sources, tooLarge := dropOversized(sources)

	return sources, append(skipped, tooLarge...), nil
}

// readEntry returns the bytes of a zip entry, or ErrTooLarge once they
// pass limit. The entry's own size is not trusted, so the bytes are
// counted as they are read.
func readEntry(f *zip.File, limit int64) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, ErrInvalidZip
	}
	defer rc.Close() //nolint:errcheck // error provides no meaningful info

	content, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", f.Name, ErrInvalidZip)
	}

	if int64(len(content)) > limit {
		return nil, ErrTooLarge
	}

	return content, nil
}

// repairName returns name with every byte that is not valid UTF-8
// replaced, and reports whether it replaced any. A zip made on Windows
// writes names in the system's own code page.
func repairName(name string) (string, bool) {
	if utf8.ValidString(name) {
		return name, false
	}

	return strings.ToValidUTF8(name, "\uFFFD"), true
}

// skipReason reports whether an import leaves the file at name out, and
// why: a hidden file, a link, or a path that could leave the import.
func skipReason(name string, mode fs.FileMode) (SkipReason, bool) {
	if strings.Contains(name, `\`) || !fs.ValidPath(name) {
		return SkipUnsafePath, true
	}

	if mode&fs.ModeSymlink != 0 {
		return SkipSymlink, true
	}

	for segment := range strings.SplitSeq(name, "/") {
		if strings.HasPrefix(segment, ".") || segment == "__MACOSX" {
			return SkipHidden, true
		}
	}

	return "", false
}

// dropOversized splits off the files larger than an import takes: a
// Markdown file over _maxMarkdownBytes, any other over _maxFileBytes.
func dropOversized(sources []Source) ([]Source, []Skipped) {
	var (
		kept    []Source
		skipped []Skipped
	)

	for _, s := range sources {
		limit := _maxFileBytes
		if isPage(s.Path) {
			limit = _maxMarkdownBytes
		}

		if len(s.Data) > limit {
			skipped = append(skipped, Skipped{Path: s.Path, Reason: SkipTooLarge})

			continue
		}

		kept = append(kept, s)
	}

	return kept, skipped
}

// isPage reports whether the file at name becomes a page: a Markdown
// file, or a plain text file.
func isPage(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".md", ".markdown", ".mdx", ".txt":
		return true
	default:
		return false
	}
}
