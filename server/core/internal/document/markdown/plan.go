package markdown

import (
	"cmp"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/file"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/strutil"
	"github.com/oxynote/oxynote/server/core/pkg/timeutil"
	"github.com/rs/xid"
)

const (
	// _maxPages is the most pages one import makes.
	_maxPages = 1000

	// _maxTextBytes is the most bytes the pages of one import hold
	// together. A converted page takes many times more memory than its
	// text, so this stays well below the upload limit.
	_maxTextBytes = 16 << 20

	// _maxNameRunes is the most runes a page name holds before its
	// ellipsis, so the name stays within a document's limit.
	_maxNameRunes = document.MaxNameLength - 1

	// _namePrefix starts the name of the page that holds an import, before
	// the date, when the request names none.
	_namePrefix = "Import "
)

var (
	// ErrNoMarkdown is returned when an import holds no Markdown file.
	ErrNoMarkdown = errutil.New(http.StatusBadRequest, "import.no_markdown", "the import holds no Markdown file")

	// ErrTooManyPages is returned when an import would make more pages
	// than _maxPages.
	ErrTooManyPages = errutil.New(http.StatusBadRequest, "import.too_many_pages", "the import makes more than 1000 pages")

	// ErrTooMuchText is returned when the pages of an import hold more
	// than _maxTextBytes together.
	ErrTooMuchText = errutil.New(http.StatusBadRequest, "import.too_much_text", "the pages of the import hold more than 16 MiB of text")

	// _notionID matches the id Notion adds to the end of a file name.
	_notionID = regexp.MustCompile(`\s+[0-9a-f]{32}$`)

	// _folderPageStems lists the file names, without extension, that are
	// their folder's own page, in the order they are preferred.
	_folderPageStems = []string{"index", "readme", "_index"}
)

// Options says where an import goes and how its links read.
type Options struct {
	// OrganizationID specifies the organization the pages belong to.
	OrganizationID string

	// UserID specifies who creates the pages.
	UserID string

	// ParentID specifies the page the import goes under. It is null for
	// the top level.
	ParentID null.Value[xid.ID]

	// Name specifies the name of the page that holds the import. A blank
	// one names it after today's date in UTC.
	Name string

	// AppURL specifies the web app's base URL, which page links start with.
	AppURL string

	// PublicURL specifies core's public base URL, which file links start
	// with.
	PublicURL string

	// OrganizationSlug specifies the organization's slug in page links.
	OrganizationSlug string

	// KeepTag reports whether a front matter tag name stays on its page.
	// Nil keeps every name.
	KeepTag func(name string) bool
}

// Import is what an import writes.
type Import struct {
	// Documents specifies the pages to create, every parent before its
	// children.
	Documents []document.Document

	// Files specifies the files the pages refer to.
	Files []File

	// Tags maps a page's document id to the tag names its front matter
	// gives. A page without tags is left out.
	Tags map[xid.ID][]string

	// Report specifies what the import changed or left out.
	Report Report
}

// File is a file an imported page refers to.
type File struct {
	// Path specifies the file's path inside the import.
	Path string

	// Row specifies the file's row.
	Row file.File

	// Source specifies the import's file the bytes come from.
	Source Source
}

// Bytes returns the file's bytes.
func (f File) Bytes() ([]byte, error) {
	return f.Source.read()
}

// plannedPage is a page an import makes: a Markdown file, a folder, or a
// folder with its own Markdown file.
type plannedPage struct {
	// path is the Markdown file's path inside the import, empty for a
	// folder without one.
	path string

	// label is the file or folder name the page sorts by and is named
	// after when its content gives no name.
	label string

	// dir is the folder's path inside the import when the page stands for
	// a folder, and empty otherwise.
	dir string

	// converted is the converted Markdown file.
	converted page

	// doc is the document the page becomes.
	doc document.Document

	// children are the pages below it.
	children []*plannedPage
}

// treeBuilder arranges the Markdown files of an import into pages.
type treeBuilder struct {
	// prefix is the top folder every file sits in, with its trailing
	// slash, or empty.
	prefix string

	// folders maps each folder's path below prefix to its page.
	folders map[string]*plannedPage

	// count is the number of pages so far.
	count int
}

// planner holds the state of one import's planning.
type planner struct {
	// opts says where the import goes.
	opts Options

	// data maps each file's path inside the import to its bytes.
	data map[string][]byte

	// positions maps a page's path inside the import to the position its
	// Docmost export gives it among its siblings.
	positions map[string]string

	// report collects what the import changes or leaves out.
	report Report

	// pages collects the planned pages, every parent before its children.
	pages []*plannedPage
}

// Plan turns the files of an import into the pages and files it writes.
// Every Markdown file becomes a page, and every folder a page that holds
// its files. All of it goes under one new, empty page. A top folder that
// holds every file makes no page of its own.
func Plan(sources []Source, skipped []Skipped, opts Options) (Import, error) {
	root, count := buildTree(sources, cmp.Or(strings.TrimSpace(opts.Name), _namePrefix+timeutil.Now().Format(time.DateOnly)))
	if count == 0 {
		return Import{}, ErrNoMarkdown
	}

	if count > _maxPages {
		return Import{}, ErrTooManyPages
	}

	var text int64

	positions, metadata, err := readDocmostPositions(sources)
	if err != nil {
		return Import{}, err
	}

	pl := &planner{
		opts:      opts,
		data:      make(map[string][]byte, len(sources)),
		positions: positions,
		report:    newReport(skipped),
	}

	for _, s := range sources {
		if s.repairedName {
			pl.report.addLoss(LossInvalidUTF8, Place{Path: s.Path})
		}

		if !isPage(s.Path) {
			continue
		}

		text += s.Size
		if text > _maxTextBytes {
			return Import{}, ErrTooMuchText
		}

		data, err := s.read()
		if err != nil {
			return Import{}, err
		}

		pl.data[s.Path] = data
	}

	if err := pl.createPage(root, opts.ParentID); err != nil {
		return Import{}, err
	}

	files := resolve(pl.pages, sources, opts, &pl.report)

	// no page links to a Docmost metadata file, but the import used it for
	// the page order, so it is not reported as left out.
	pl.report.Skipped = slices.DeleteFunc(pl.report.Skipped, func(s Skipped) bool { return metadata[s.Path] })

	docs := make([]document.Document, 0, len(pl.pages))
	tags := map[xid.ID][]string{}

	for _, p := range pl.pages {
		docs = append(docs, p.doc)

		var names []string

		for _, name := range p.converted.Tags {
			if opts.KeepTag != nil && !opts.KeepTag(name) {
				pl.report.addLoss(LossNewTag, Place{Path: p.path})
				continue
			}

			names = append(names, name)
		}

		if len(names) > 0 {
			tags[p.doc.ID] = names
		}
	}

	return Import{Documents: docs, Files: files, Tags: tags, Report: pl.report}, nil
}

// buildTree arranges the Markdown files of an import under one empty root
// page named name, and returns it with the number of pages it holds, 0
// when there is no Markdown file. It stops once the pages pass _maxPages,
// so a path of many folders cannot make a page for each one first.
func buildTree(sources []Source, name string) (*plannedPage, int) {
	prefix := commonFolder(sources)
	root := &plannedPage{label: name, dir: strings.TrimSuffix(prefix, "/")}

	tb := &treeBuilder{prefix: prefix, folders: map[string]*plannedPage{"": root}}

	var markdown []string

	for _, s := range sources {
		if !isPage(s.Path) {
			continue
		}

		rel := strings.TrimPrefix(s.Path, prefix)
		if strings.Count(rel, "/") > _maxPages || tb.count > _maxPages {
			return root, _maxPages + 1
		}

		markdown = append(markdown, rel)
		tb.folder(parentDir(rel))
	}

	if len(markdown) == 0 {
		return root, 0
	}

	slices.SortFunc(markdown, strutil.CompareNatural)

	tb.addPages(markdown, tb.claimFolderPages(markdown))

	return root, tb.count + 1
}

// folder returns the page of the folder at dir, making it and the pages of
// the folders above it the first time.
func (tb *treeBuilder) folder(dir string) *plannedPage {
	if f, ok := tb.folders[dir]; ok {
		return f
	}

	f := &plannedPage{label: path.Base(dir), dir: tb.prefix + dir}
	parent := tb.folder(parentDir(dir))
	parent.children = append(parent.children, f)
	tb.folders[dir] = f
	tb.count++

	return f
}

// claimFolderPages makes each folder's index.md, README.md or _index.md,
// in that order of preference, the folder's own page, and returns the
// files it used. The top folder is left out, so its page stays empty.
func (tb *treeBuilder) claimFolderPages(markdown []string) map[string]bool {
	claimed := map[string]bool{}

	for _, stem := range _folderPageStems {
		for _, rel := range markdown {
			dir := parentDir(rel)
			if f := tb.folders[dir]; dir != "" && strings.EqualFold(fileStem(rel), stem) && f.path == "" {
				f.path = tb.prefix + rel
				claimed[rel] = true
			}
		}
	}

	return claimed
}

// addPages adds the Markdown files not claimed yet: a file named after a
// folder beside it is that folder's own page, and any other file is a page
// in its folder.
func (tb *treeBuilder) addPages(markdown []string, claimed map[string]bool) {
	for _, rel := range markdown {
		if claimed[rel] {
			continue
		}

		if f := tb.folderOf(rel); f != nil {
			f.path = tb.prefix + rel

			continue
		}

		dir := tb.folders[parentDir(rel)]
		dir.children = append(dir.children, &plannedPage{path: tb.prefix + rel, label: fileStem(rel)})
		tb.count++
	}
}

// folderOf returns the folder beside rel named after it that has no page
// yet. Notion adds an id to a page's file but not to the folder of its
// subpages, so the name without that id matches too.
func (tb *treeBuilder) folderOf(rel string) *plannedPage {
	stem := fileStem(rel)

	for _, name := range []string{stem, _notionID.ReplaceAllString(stem, "")} {
		if name == "" {
			continue
		}

		if f, ok := tb.folders[path.Join(parentDir(rel), name)]; ok && f.path == "" {
			return f
		}
	}

	return nil
}

// createPage converts p's Markdown file, makes its document under
// parentID, and does the same for every page below it. Siblings follow
// comparePages.
func (pl *planner) createPage(p *plannedPage, parentID null.Value[xid.ID]) error {
	if p.path != "" {
		switch ext := strings.ToLower(path.Ext(p.path)); ext {
		case ".txt":
			p.converted = convertText(pl.data[p.path])
		default:
			p.converted = convert(pl.data[p.path], ext == ".mdx")
		}

		for _, l := range p.converted.Losses {
			pl.report.addLoss(l.Kind, Place{Path: p.path, Line: l.Line})
		}
	}

	// a blank name, such as a heading of one non-breaking space, gives way
	// to the next one.
	name := cmp.Or(
		strings.TrimSpace(p.converted.Name),
		strings.TrimSpace(_notionID.ReplaceAllString(p.label, "")),
		strings.TrimSpace(p.label),
	)
	name = strutil.Ellipsize(name, _maxNameRunes)

	doc, err := document.NewDocument(document.CreateInput{Name: name, Icon: document.DefaultIcon, ParentID: parentID}, pl.opts.OrganizationID, pl.opts.UserID)
	if err != nil {
		return err
	}

	if p.path != "" {
		doc.Content = p.converted.Content
	}

	p.doc = doc
	pl.pages = append(pl.pages, p)

	slices.SortStableFunc(p.children, func(a, b *plannedPage) int { return comparePages(a, b, pl.positions) })

	for _, child := range p.children {
		if err := pl.createPage(child, null.ValueFrom(doc.ID)); err != nil {
			return err
		}
	}

	return nil
}

// commonFolder returns the top folder every file of an import sits in,
// with its trailing slash, or "" when there is none.
func commonFolder(sources []Source) string {
	if len(sources) == 0 {
		return ""
	}

	top, _, found := strings.Cut(sources[0].Path, "/")
	if !found {
		return ""
	}

	for _, s := range sources[1:] {
		if !strings.HasPrefix(s.Path, top+"/") {
			return ""
		}
	}

	return top + "/"
}

// comparePages orders sibling pages. Pages with a position come first, by
// position byte by byte, then the others. Pages with the same position, or
// none, follow the natural order of their file and folder names.
func comparePages(a, b *plannedPage, positions map[string]string) int {
	pa, aok := positions[a.path]
	pb, bok := positions[b.path]

	switch {
	case aok && !bok:
		return -1
	case !aok && bok:
		return 1
	case pa != pb:
		return strings.Compare(pa, pb)
	}

	return strutil.CompareNatural(a.label, b.label)
}

// parentDir returns the folder a path sits in, "" for the top.
func parentDir(p string) string {
	dir := path.Dir(p)
	if dir == "." {
		return ""
	}

	return dir
}

// fileStem returns the name of the file at p without its extension.
func fileStem(p string) string {
	base := path.Base(p)

	return strings.TrimSuffix(base, path.Ext(base))
}
