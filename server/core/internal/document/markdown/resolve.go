package markdown

import (
	"bytes"
	"fmt"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/gosimple/slug"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/file"
	"github.com/oxynote/oxynote/server/core/internal/storage"
	"github.com/oxynote/oxynote/server/core/pkg/strutil"
)

// resolver points the links and images of planned pages at the pages and
// files they name.
type resolver struct {
	// opts says how page and file links read.
	opts Options

	// report collects the links and images that resolve to nothing.
	report *Report

	// root is the folder root-relative paths start from.
	root string

	// sources maps each file's path inside the import to its bytes.
	sources map[string][]byte

	// pages maps each Markdown file's and folder's path to its page.
	pages map[string]*planned

	// names maps each page's lowercase name and file name to its page,
	// for wikilinks.
	names map[string]*planned

	// files maps each lowercase file name to its path, for embeds.
	files map[string]string

	// anchors maps each page to its headings' slugs and uids.
	anchors map[*planned]map[string]string

	// stored maps each page and file path to the file stored for it.
	stored map[storedKey]File

	// order lists the stored files in the order they were stored.
	order []storedKey

	// unresolved holds the page and link pairs already reported.
	unresolved map[storedKey]bool
}

// storedKey names a file path on one page.
type storedKey struct {
	// page is the page the file belongs to.
	page *planned

	// path is the file's path inside the import.
	path string
}

// resolve points the links and images of pages at the pages and files they
// name, and returns the files to store. A Markdown file no link reaches
// is still a page. Any other file no link reaches is skipped.
func resolve(pages []*planned, sources []Source, opts Options, report *Report) []File {
	r := &resolver{
		opts:       opts,
		report:     report,
		root:       strings.TrimSuffix(commonFolder(sources), "/"),
		sources:    map[string][]byte{},
		pages:      map[string]*planned{},
		names:      map[string]*planned{},
		files:      map[string]string{},
		anchors:    map[*planned]map[string]string{},
		stored:     map[storedKey]File{},
		unresolved: map[storedKey]bool{},
	}

	for _, s := range sources {
		r.sources[s.Path] = s.Data

		if !isMarkdown(s.Path) {
			r.files[strings.ToLower(path.Base(s.Path))] = s.Path
		}
	}

	for _, p := range pages {
		r.index(p)
	}

	for _, p := range pages {
		p.doc.Content.Content = r.blocks(p, p.doc.Content.Content)
	}

	used := map[string]bool{}
	out := make([]File, 0, len(r.order))

	for _, key := range r.order {
		used[key.path] = true
		out = append(out, r.stored[key])
	}

	for _, s := range sources {
		if !isMarkdown(s.Path) && !used[s.Path] {
			report.Skip(s.Path, SkipUnreferenced)
		}
	}

	return out
}

// index records p under its paths and names, and its headings' anchors.
func (r *resolver) index(p *planned) {
	if p.path != "" {
		r.pages[p.path] = p
		r.names[strings.ToLower(fileStem(p.path))] = p
	}

	if p.dir != "" {
		r.pages[p.dir] = p
	}

	r.names[strings.ToLower(p.doc.DocumentName)] = p

	anchors := map[string]string{}

	for _, b := range p.doc.Content.Content {
		if b.Type != document.BlockNodeHeading {
			continue
		}

		base := headingSlug(b.PlainText())

		anchor := base
		for i := 1; anchors[anchor] != ""; i++ {
			anchor = base + "-" + strconv.Itoa(i)
		}

		anchors[anchor] = b.Attrs.Get(document.AttrUID).String()
	}

	r.anchors[p] = anchors
}

// blocks resolves the links and images in blocks, which sit on page p.
func (r *resolver) blocks(p *planned, blocks []document.Block) []document.Block {
	out := make([]document.Block, 0, len(blocks))

	for _, b := range blocks {
		switch b.Type {
		case document.BlockNodeText:
			b.Marks = r.marks(p, b.Marks)

			// a wikilink that lost its link can join the text beside it.
			if n := len(out); n > 0 && out[n-1].Type == document.BlockNodeText && slices.EqualFunc(out[n-1].Marks, b.Marks, document.Mark.Equal) {
				out[n-1].Text += b.Text

				continue
			}
		case document.BlockNodeImageBlock:
			b = r.imageBlock(p, b)
		default:
			b.Content = r.blocks(p, b.Content)
		}

		out = append(out, b)
	}

	return out
}

// marks resolves the link in marks. A wikilink to no page loses its link.
func (r *resolver) marks(p *planned, marks []document.Mark) []document.Mark {
	out := make([]document.Mark, 0, len(marks))

	for _, m := range marks {
		if m.Type != _markLink {
			out = append(out, m)

			continue
		}

		href := m.Attrs.Get(_attrHref).String()
		wikilink := m.Attrs.Get(_attrWikilink).Bool()

		resolved, ok := r.link(p, href, wikilink)
		if !ok {
			r.reportUnresolved(p, href)

			if wikilink {
				continue
			}
		}

		attrs := document.Attributes{_attrHref: resolved}

		if title := m.Attrs.Get(document.AttrTitle).String(); title != "" {
			attrs[document.AttrTitle] = title
		}

		out = append(out, document.Mark{Type: _markLink, Attrs: attrs})
	}

	return out
}

// imageBlock resolves an image's source. A file of the import is stored
// with the page, as a file block when it is no image the editor shows.
// An embed of no file becomes its name as text.
func (r *resolver) imageBlock(p *planned, b document.Block) document.Block {
	src := b.Attrs.Get(document.AttrSrc).String()
	wikilink := b.Attrs.Get(_attrWikilink).Bool()

	delete(b.Attrs, _attrWikilink)

	filePath, ok := r.localFile(p, src, wikilink)
	if !ok {
		if wikilink {
			r.reportUnresolved(p, src)

			return newBlock(document.BlockNodeParagraph, nil, newTextContent(src, nil))
		}

		if document.LinkScheme(src) == "" && !strings.HasPrefix(src, "//") {
			r.reportUnresolved(p, src)
		}

		return b
	}

	f, link := r.store(p, filePath)
	// the editor shows only the images the upload route takes as images.
	if !slices.Contains(storage.ImagePolicy.ContentTypes, f.File.ContentType) || f.File.Size > storage.ImagePolicy.MaxSize {
		return newBlock(document.BlockNodeFileBlock, document.Attributes{
			document.AttrSrc:         link,
			document.AttrName:        f.File.Name,
			document.AttrSize:        f.File.Size,
			document.AttrContentType: f.File.ContentType,
		}, nil)
	}

	b.Attrs[document.AttrSrc] = link

	return b
}

// link returns where href, on page p, points once resolved, and false
// when it names nothing in the import. A link out of the import stays as
// it is. A wikilink names a page by its name.
func (r *resolver) link(p *planned, href string, wikilink bool) (string, bool) {
	target, fragment, anchored := strings.Cut(href, "#")

	switch {
	case target == "" && (wikilink || anchored):
		uid, ok := r.anchors[p][headingSlug(fragment)]
		if !ok {
			return href, false
		}

		return "#" + uid, true
	case wikilink:
		page, ok := r.names[strings.ToLower(strings.TrimSuffix(path.Base(target), path.Ext(target)))]
		if !ok {
			page, ok = r.names[strings.ToLower(path.Base(target))]
		}

		if !ok {
			return href, false
		}

		return r.pageURL(page, fragment), true
	case document.LinkScheme(href) != "" || strings.HasPrefix(href, "//") || href == "":
		return href, true
	}

	for _, full := range r.importPaths(p, target) {
		for _, candidate := range []string{full, full + ".md", full + ".markdown", full + ".mdx", strings.TrimSuffix(full, "/")} {
			if page, ok := r.pages[candidate]; ok {
				return r.pageURL(page, fragment), true
			}
		}

		if _, ok := r.sources[full]; ok {
			_, fileLink := r.store(p, full)

			return fileLink, true
		}
	}

	// Obsidian writes a link to a note by its file name alone.
	if page, ok := r.names[strings.ToLower(fileStem(target))]; ok && (path.Ext(target) == "" || isMarkdown(target)) {
		return r.pageURL(page, fragment), true
	}

	return href, false
}

// localFile returns the path of the import's file that an image's src
// names, and false when it names none.
func (r *resolver) localFile(p *planned, src string, wikilink bool) (string, bool) {
	if wikilink {
		name := src
		if i := strings.IndexByte(name, '#'); i >= 0 {
			name = name[:i]
		}

		filePath, ok := r.files[strings.ToLower(path.Base(name))]

		return filePath, ok
	}

	if document.LinkScheme(src) != "" || strings.HasPrefix(src, "//") || src == "" {
		return "", false
	}

	target := src
	if i := strings.IndexAny(target, "?#"); i >= 0 {
		target = target[:i]
	}

	for _, full := range r.importPaths(p, target) {
		if _, ok := r.sources[full]; ok {
			return full, true
		}
	}

	// Obsidian writes a path to an attachment by its file name alone.
	filePath, ok := r.files[strings.ToLower(path.Base(target))]

	return filePath, ok
}

// importPaths returns the paths inside the import that target, written on
// page p, can name. A path starting with "/" names a path from the
// import's top folder or from the folder above it, since a docs site's
// root can be either. A percent-encoded path is decoded.
func (r *resolver) importPaths(p *planned, target string) []string {
	if decoded, err := url.PathUnescape(target); err == nil {
		target = decoded
	}

	if strings.HasPrefix(target, "/") {
		return []string{path.Join(r.root, target), strings.TrimPrefix(path.Clean(target), "/")}
	}

	return []string{path.Join(parentDir(p.path), target)}
}

// store returns the file stored for page p from the import's file at
// filePath, storing it the first time, with the link to it.
func (r *resolver) store(p *planned, filePath string) (File, string) {
	key := storedKey{page: p, path: filePath}

	f, ok := r.stored[key]
	if !ok {
		data := r.sources[filePath]
		id := strutil.NanoID()

		f = File{
			Path: filePath,
			File: file.NewFile(
				id,
				file.LocationDocument,
				file.Key(r.opts.OrganizationID, p.doc.ID, id),
				p.doc.ID,
				r.opts.OrganizationID,
				file.CleanName(path.Base(filePath)),
				int64(len(data)),
				contentType(data),
			),
			Data: data,
		}

		r.stored[key] = f
		r.order = append(r.order, key)
	}

	return f, r.opts.PublicURL + document.FilePath(p.doc.ID, f.File.ID, f.File.Name)
}

// pageURL returns the web address of page, at the heading fragment names
// when it has one.
func (r *resolver) pageURL(page *planned, fragment string) string {
	link := fmt.Sprintf("%s/%s/%s-%s", r.opts.AppURL, r.opts.OrganizationSlug, slug.Make(page.doc.DocumentName), page.doc.ID)

	if uid, ok := r.anchors[page][headingSlug(fragment)]; ok && fragment != "" {
		return link + "#" + uid
	}

	return link
}

// reportUnresolved reports a link on page p that resolves to nothing,
// once per page.
func (r *resolver) reportUnresolved(p *planned, href string) {
	key := storedKey{page: p, path: href}
	if r.unresolved[key] {
		return
	}

	r.unresolved[key] = true
	r.report.addLoss(LossUnresolvedLink, Place{Path: p.path})
}

// headingSlug returns the anchor GitHub gives a heading: its lowercase
// letters, digits, hyphens and underscores, with spaces as hyphens.
func headingSlug(text string) string {
	var sb strings.Builder

	for _, c := range strings.ToLower(strings.TrimSpace(text)) {
		switch {
		case c == ' ':
			sb.WriteByte('-')
		case unicode.IsLetter(c), unicode.IsDigit(c), c == '-', c == '_':
			sb.WriteRune(c)
		}
	}

	return sb.String()
}

// contentType returns the content type of data, as storage detects it.
func contentType(data []byte) string {
	_, ct, err := storage.SniffContentType(bytes.NewReader(data))
	if err != nil {
		// NOCOV: a bytes.Reader never fails a read.
		return "application/octet-stream"
	}

	return ct
}
