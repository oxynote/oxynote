package markdown

import (
	"archive/zip"
	"errors"
	"fmt"
	stdimage "image"
	_ "image/jpeg" // registers the JPEG decoder for imageWidth
	_ "image/png"  // registers the PNG decoder for imageWidth
	"io"
	"io/fs"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/oxynote/oxynote/server/core/internal/storage"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	_ "golang.org/x/image/webp" // registers the WebP decoder for imageWidth
	"golang.org/x/text/encoding/charmap"
)

// MaxUploadBytes is the most bytes an import upload may hold. The front
// door allows a little more, for the multipart framing around the files.
const MaxUploadBytes = 100_000_000

const (
	// _maxEntries is the most files one import may hold.
	_maxEntries = 5000

	// _maxUnpackedBytes is the most bytes one import may hold once
	// unpacked.
	_maxUnpackedBytes = 300 << 20

	// _maxMarkdownBytes is the largest Markdown file an import takes.
	_maxMarkdownBytes = 2 << 20

	// _maxFileBytes is the largest other file an import takes, the most
	// a file block holds.
	_maxFileBytes = 25 << 20

	// _defaultContentType is the content type of a file whose bytes show
	// none.
	_defaultContentType = "application/octet-stream"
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

// Part is one uploaded file, kept in the spool file the upload was
// written to.
type Part struct {
	// Path specifies the file's slash-separated path inside the import.
	Path string

	// Offset specifies where the file's bytes start in the spool file.
	Offset int64

	// Size specifies the number of the file's bytes.
	Size int64
}

// Source is one file of an import. Its bytes are read only when needed, so
// an import never holds all of them in memory.
type Source struct {
	// Path specifies the file's slash-separated path inside the import.
	Path string

	// Size specifies the number of the file's bytes.
	Size int64

	// repairedName indicates that Path was not valid UTF-8, so it was
	// read as code page 437.
	repairedName bool

	// open returns a reader of the file's bytes.
	open func() (io.ReadCloser, error)
}

// read returns the file's bytes.
func (s Source) read() ([]byte, error) {
	rc, err := s.open()
	if err != nil {
		return nil, err
	}
	defer rc.Close() //nolint:errcheck // error provides no meaningful info

	data, err := io.ReadAll(rc)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", s.Path, err)
	}

	return data, nil
}

// contentType returns the content type the file's first bytes show, or
// application/octet-stream when they cannot be read.
func (s Source) contentType() string {
	rc, err := s.open()
	if err != nil {
		return _defaultContentType
	}
	defer rc.Close() //nolint:errcheck // error provides no meaningful info

	_, contentType, err := storage.SniffContentType(rc)
	if err != nil {
		return _defaultContentType
	}

	return contentType
}

// imageWidth returns the image's width in pixels, or 0 when the file
// cannot be read as an image.
func (s Source) imageWidth() int {
	rc, err := s.open()
	if err != nil {
		return 0
	}
	defer rc.Close() //nolint:errcheck // error provides no meaningful info

	cfg, _, err := stdimage.DecodeConfig(rc)
	if err != nil {
		return 0
	}

	return cfg.Width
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
	// Sources specifies the files the import takes.
	Sources []Source

	// Skipped specifies the files the import leaves out.
	Skipped []Skipped
}

// ReadUpload returns what an upload holds, with the parts' bytes read from
// spool. One part named *.zip is an archive, and any other parts are the
// import itself, each named by its path inside the chosen folder.
func ReadUpload(spool Spool, parts []Part) (Upload, error) {
	if len(parts) == 1 && strings.EqualFold(path.Ext(parts[0].Path), ".zip") {
		archive := io.NewSectionReader(spool, parts[0].Offset, parts[0].Size)
		sources, skipped, err := readZip(spool, archive, _maxUnpackedBytes, true)

		return Upload{Sources: sources, Skipped: skipped}, err
	}

	sources, skipped, err := readFiles(spool, parts)

	return Upload{Sources: sources, Skipped: skipped}, err
}

// readZip returns the files of a zip archive in spool that an import
// takes, and the ones it leaves out. Together they hold at most budget
// bytes. When unwrap is set, an archive whose only file is another
// archive, as a Notion export is, is opened once more.
func readZip(spool Spool, archive *io.SectionReader, budget int64, unwrap bool) ([]Source, []Skipped, error) {
	r, err := zip.NewReader(archive, archive.Size())
	if err != nil {
		return nil, nil, ErrInvalidZip
	}

	if len(r.File) > _maxEntries {
		return nil, nil, ErrTooLarge
	}

	var (
		sources  []Source
		skipped  []Skipped
		last     *zip.File
		unpacked uint64
	)

	for _, f := range r.File {
		if f.FileInfo().IsDir() {
			continue
		}

		name, repaired := repairName(f.Name)

		// Docmost writes attachments as /files/<id>/<name>, and beside a
		// nested page as <page>//files/<id>/<name>. Unzip tools drop the
		// empty segments, so the import does too.
		segments := strings.FieldsFunc(name, func(r rune) bool { return r == '/' })
		name = strings.Join(segments, "/")

		if reason, skip := skipReason(name, f.Mode()); skip {
			skipped = append(skipped, Skipped{Path: name, Reason: reason})

			continue
		}

		// the size is the one the archive states, but the zip reader
		// fails an entry whose bytes do not match it.
		if f.UncompressedSize64 > uint64(budget)-unpacked {
			return nil, nil, ErrTooLarge
		}

		unpacked += f.UncompressedSize64

		last = f
		sources = append(sources, Source{
			Path:         name,
			Size:         int64(f.UncompressedSize64),
			repairedName: repaired,
			open:         func() (io.ReadCloser, error) { return openEntry(f) },
		})
	}

	separateNames(sources)

	// a zip made with Finder holds hidden files beside the export.
	onlyHidden := !slices.ContainsFunc(skipped, func(s Skipped) bool { return s.Reason != SkipHidden })
	if unwrap && onlyHidden && len(sources) == 1 && strings.EqualFold(path.Ext(sources[0].Path), ".zip") {
		inner, err := innerArchive(spool, archive, last)
		if err != nil {
			return nil, nil, err
		}

		return readZip(spool, inner, budget-int64(unpacked), false)
	}

	sources, tooLarge := dropOversized(sources)

	return sources, append(skipped, tooLarge...), nil
}

// readFiles returns the uploaded files that an import takes, and the ones
// it leaves out.
func readFiles(spool io.ReaderAt, parts []Part) ([]Source, []Skipped, error) {
	if len(parts) > _maxEntries {
		return nil, nil, ErrTooLarge
	}

	var (
		sources []Source
		skipped []Skipped
	)

	for _, p := range parts {
		name, repaired := repairName(p.Path)

		if reason, skip := skipReason(name, 0); skip {
			skipped = append(skipped, Skipped{Path: name, Reason: reason})

			continue
		}

		sources = append(sources, Source{
			Path:         name,
			Size:         p.Size,
			repairedName: repaired,
			open: func() (io.ReadCloser, error) {
				return io.NopCloser(io.NewSectionReader(spool, p.Offset, p.Size)), nil
			},
		})
	}

	separateNames(sources)

	sources, tooLarge := dropOversized(sources)

	return sources, append(skipped, tooLarge...), nil
}

// openEntry returns a reader of a zip entry's bytes.
func openEntry(f *zip.File) (io.ReadCloser, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, ErrInvalidZip
	}

	return entryReader{ReadCloser: rc}, nil
}

// innerArchive returns the zip archive that entry f of archive holds. A
// stored entry is read in place, and a compressed one is unpacked to the
// end of spool.
func innerArchive(spool Spool, archive io.ReaderAt, f *zip.File) (*io.SectionReader, error) {
	size := int64(f.UncompressedSize64)

	if f.Method == zip.Store {
		offset, err := f.DataOffset()
		if err != nil {
			return nil, ErrInvalidZip
		}

		return io.NewSectionReader(archive, offset, size), nil
	}

	rc, err := openEntry(f)
	if err != nil {
		return nil, err
	}
	defer rc.Close() //nolint:errcheck // error provides no meaningful info

	offset, err := spool.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, fmt.Errorf("seeking import spool: %w", err)
	}

	if _, err := io.Copy(spool, rc); err != nil {
		return nil, err
	}

	return io.NewSectionReader(spool, offset, size), nil
}

// repairName returns name as UTF-8, and reports whether it was not. A zip
// made on Windows writes names in the system's code page. The zip format
// names code page 437 for them, which shares its accented Latin letters
// with the Western European one. Each byte reads as a letter of its own,
// so different names stay different.
func repairName(name string) (string, bool) {
	if utf8.ValidString(name) {
		return name, false
	}

	decoded, err := charmap.CodePage437.NewDecoder().String(name)
	if err != nil {
		// NOCOV: code page 437 maps every byte, so decoding cannot fail.
		return strings.ToValidUTF8(name, "\uFFFD"), true
	}

	return decoded, true
}

// separateNames numbers each path that another file already has, such
// as "a.md" and "a 2.md". An upload can hold one path twice, and a name
// read from a code page can match another file's. The first file with an
// unrepaired path keeps it.
func separateNames(sources []Source) {
	taken := make(map[string]bool, len(sources))

	for _, s := range sources {
		if !s.repairedName {
			taken[s.Path] = true
		}
	}

	kept := make(map[string]bool, len(sources))

	for i, s := range sources {
		if !s.repairedName && !kept[s.Path] {
			kept[s.Path] = true

			continue
		}

		name, ext := s.Path, path.Ext(s.Path)
		for n := 2; taken[name]; n++ {
			name = strings.TrimSuffix(s.Path, ext) + " " + strconv.Itoa(n) + ext
		}

		taken[name] = true
		sources[i].Path = name
	}
}

// skipReason reports whether an import leaves the file at name out, and
// why: a hidden file, a link, or a path that could leave the import.
// GitBook keeps a space's images in .gitbook/assets, which is hidden, so
// the files in it are kept.
func skipReason(name string, mode fs.FileMode) (SkipReason, bool) {
	if strings.Contains(name, `\`) || !fs.ValidPath(name) {
		return SkipUnsafePath, true
	}

	if mode&fs.ModeSymlink != 0 {
		return SkipSymlink, true
	}

	segments := strings.Split(name, "/")
	for i, segment := range segments {
		if segment == ".gitbook" && i+2 < len(segments) && segments[i+1] == "assets" {
			continue
		}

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
		limit := int64(_maxFileBytes)
		if isPage(s.Path) {
			limit = _maxMarkdownBytes
		}

		if s.Size > limit {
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

// entryReader reads a zip entry. Bytes that do not match the entry's
// header make the upload an invalid zip, not a failure of the server.
type entryReader struct {
	io.ReadCloser
}

// Read reads the entry's next bytes.
func (r entryReader) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		return n, ErrInvalidZip
	}

	return n, err
}

// Spool is the file an upload was written to. A compressed archive inside
// the upload is unpacked to its end, so it never sits in memory.
type Spool interface {
	io.ReaderAt
	io.WriteSeeker
}
