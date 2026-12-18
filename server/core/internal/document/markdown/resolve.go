package markdown

import (
	"cmp"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/file"
	"github.com/oxynote/oxynote/server/core/internal/storage"
	"github.com/oxynote/oxynote/server/core/pkg/strutil"
)

// resolver points the links and images of plannedPage pages at the pages and
// files they name.
type resolver struct {
	// opts says how page and file links read.
	opts Options

	// report collects the links and images that resolve to nothing.
	report *Report

	// root is the folder root-relative paths start from.
	root string

	// sources maps each file's path inside the import to the file.
	sources map[string]Source

	// pages maps each Markdown file's and folder's path to its page.
	pages map[string]*plannedPage

	// names maps each page's lowercase name and file name to its page,
	// for wikilinks.
	names map[string]*plannedPage

	// files maps each lowercase file name to its path, for embeds.
	files map[string]string

	// anchors maps each page to its headings' slugs and uids.
	anchors map[*plannedPage]map[string]string

	// stored maps each page and file path to the file stored for it.
	stored map[pageRef]File

	// order lists the stored files in the order they were stored.
	order []pageRef

	// unresolved holds the links already reported per page.
	unresolved map[pageRef]bool
}

// pageRef is a file path or link on one page.
type pageRef struct {
	// page is the page that refers to it.
	page *plannedPage

	// ref is the file's path inside the import, or the link.
	ref string
}

// resolve points the links and images of pages at the pages and files they
// name, and returns the files to store. A Markdown file no link reaches
// is still a page. Any other file no link reaches is skipped.
func resolve(pages []*plannedPage, sources []Source, opts Options, report *Report) []File {
	r := &resolver{
		opts:       opts,
		report:     report,
		root:       strings.TrimSuffix(commonFolder(sources), "/"),
		sources:    map[string]Source{},
		pages:      map[string]*plannedPage{},
		names:      map[string]*plannedPage{},
		files:      map[string]string{},
		anchors:    map[*plannedPage]map[string]string{},
		stored:     map[pageRef]File{},
		unresolved: map[pageRef]bool{},
	}

	for _, s := range sources {
		r.sources[s.Path] = s

		if !isPage(s.Path) {
			r.files[strings.ToLower(path.Base(s.Path))] = s.Path
		}
	}

	for _, p := range pages {
		r.indexPage(p)
	}

	for _, p := range pages {
		p.doc.Content.Content = r.resolveBlocks(p, p.doc.Content.Content)
	}

	used := map[string]bool{}
	out := make([]File, 0, len(r.order))

	for _, key := range r.order {
		used[key.ref] = true
		out = append(out, r.stored[key])
	}

	for _, s := range sources {
		if !isPage(s.Path) && !used[s.Path] {
			report.Skip(s.Path, SkipUnreferenced)
		}
	}

	return out
}

// indexPage records p under its paths and names, and its headings' anchors.
// A file name wins over another page's title.
func (r *resolver) indexPage(p *plannedPage) {
	if p.path != "" {
		r.pages[p.path] = p
		r.names[strings.ToLower(fileStem(p.path))] = p
	}

	if p.dir != "" {
		r.pages[p.dir] = p
	}

	if title := strings.ToLower(p.doc.DocumentName); r.names[title] == nil {
		r.names[title] = p
	}

	anchors := map[string]string{}

	// suffixes holds the last number given to each slug. The search goes on
	// from it, so many equal headings cost linear time.
	suffixes := map[string]int{}

	for _, b := range p.doc.Content.Content {
		if b.Type != document.BlockNodeHeading {
			continue
		}

		base := headingSlug(b.PlainText())

		anchor := base
		for anchors[anchor] != "" {
			suffixes[base]++
			anchor = base + "-" + strconv.Itoa(suffixes[base])
		}

		anchors[anchor] = b.Attrs.Get(document.AttrUID).String()
	}

	r.anchors[p] = anchors
}

// resolveBlocks resolves the links and images in blocks, which sit on page p.
func (r *resolver) resolveBlocks(p *plannedPage, blocks []document.Block) []document.Block {
	out := make([]document.Block, 0, len(blocks))

	for _, b := range blocks {
		switch b.Type {
		case document.BlockNodeText:
			b.Marks = r.resolveMarks(p, b.Marks)
		case document.BlockNodeImageBlock:
			b = r.resolveImage(p, b)
		default:
			b.Content = r.resolveBlocks(p, b.Content)
		}

		out = append(out, b)
	}

	// a wikilink that lost its link can join the text beside it.
	return mergeText(out)
}

// resolveMarks resolves the link in marks. A wikilink to no page loses its link.
func (r *resolver) resolveMarks(p *plannedPage, marks []document.Mark) []document.Mark {
	out := make([]document.Mark, 0, len(marks))

	for _, m := range marks {
		if m.Type != _markLink {
			out = append(out, m)

			continue
		}

		href := m.Attrs.Get(_attrHref).String()
		wikilink := m.Attrs.Get(_attrWikilink).Bool()

		resolved, ok := r.resolveLink(p, href, wikilink)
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

// resolveImage resolves an image's source. A file of the import is stored
// with the page, as a file block when it is no image the editor shows.
// An image of no file becomes its alternative text, or its name.
func (r *resolver) resolveImage(p *plannedPage, b document.Block) document.Block {
	src := b.Attrs.Get(document.AttrSrc).String()
	wikilink := b.Attrs.Get(_attrWikilink).Bool()

	delete(b.Attrs, _attrWikilink)

	filePath, ok := r.findLocalFile(p, src, wikilink)
	if !ok {
		r.reportUnresolved(p, src)

		return newBlock(document.BlockNodeParagraph, nil, newTextContent(cmp.Or(b.Attrs.Get(document.AttrAlt).String(), src), nil))
	}

	f := r.storeFile(p, filePath)

	// the editor shows only the images the upload route takes as images.
	if !slices.Contains(storage.ImagePolicy.ContentTypes, f.Row.ContentType) || f.Row.Size > storage.ImagePolicy.MaxSize {
		return newBlock(document.BlockNodeFileBlock, document.Attributes{
			document.AttrSrc:         r.fileURL(p, f),
			document.AttrName:        f.Row.Name,
			document.AttrSize:        f.Row.Size,
			document.AttrContentType: f.Row.ContentType,
		}, nil)
	}

	b.Attrs[document.AttrSrc] = r.fileURL(p, f)

	// the editor shows an image with no width as a small thumbnail. Its
	// own width shows it whole, and the editor caps it at the page width.
	if width := f.Source.imageWidth(); width > 0 {
		b.Attrs[document.AttrWidth] = width
	}

	return b
}

// resolveLink returns where href, on page p, points once resolved, and false
// when it names nothing in the import. A link out of the import stays as
// it is. A wikilink names a page by its name, or a file such as a PDF.
func (r *resolver) resolveLink(p *plannedPage, href string, wikilink bool) (string, bool) {
	target, fragment, anchored := strings.Cut(href, "#")
	fragment = unescapePath(fragment)

	switch {
	case target == "" && (wikilink || anchored):
		uid, ok := r.anchors[p][headingSlug(fragment)]
		if !ok {
			return href, false
		}

		return "#" + uid, true
	case wikilink:
		if strings.Contains(target, "/") {
			if resolved, ok := r.resolveImportPaths(p, r.wikilinkPaths(p, target), fragment); ok {
				return resolved, true
			}
		}

		name := path.Base(target)
		if isPage(name) {
			name = fileStem(name)
		}

		if page, ok := r.names[strings.ToLower(name)]; ok {
			return r.pageURL(page, fragment), true
		}

		if filePath, ok := r.files[strings.ToLower(path.Base(target))]; ok {
			return r.fileURL(p, r.storeFile(p, filePath)), true
		}

		return href, false
	case document.LinkScheme(href) != "" || strings.HasPrefix(href, "//") || href == "":
		return href, true
	}

	// a query means nothing to a page or file of the import.
	target, _, _ = strings.Cut(target, "?")
	if target == "" {
		return href, false
	}

	if resolved, ok := r.resolvePath(p, unescapePath(target), fragment); ok {
		return resolved, true
	}

	return href, false
}

// resolvePath returns where a path to a page or file of the import,
// written on page p, points. Obsidian writes a link to a note from the
// vault's root, or by its file name alone, so a path that names nothing is
// tried from the root, and a bare name as a page's name.
func (r *resolver) resolvePath(p *plannedPage, target, fragment string) (string, bool) {
	if resolved, ok := r.resolveImportPaths(p, r.importPaths(p, target), fragment); ok {
		return resolved, true
	}

	if strings.Contains(target, "/") {
		return r.resolveImportPaths(p, r.importPaths(p, "/"+target), fragment)
	}

	page, ok := r.names[strings.ToLower(fileStem(target))]
	if ok && (path.Ext(target) == "" || strings.EqualFold(path.Ext(target), path.Ext(page.path))) {
		return r.pageURL(page, fragment), true
	}

	return "", false
}

// resolveImportPaths returns where the first of paths that names a page
// or file of the import points, for a link on page p.
func (r *resolver) resolveImportPaths(p *plannedPage, paths []string, fragment string) (string, bool) {
	for _, full := range paths {
		for _, candidate := range []string{full, full + ".md", full + ".markdown", full + ".mdx", full + ".txt", strings.TrimSuffix(full, "/")} {
			if page, ok := r.pages[candidate]; ok {
				return r.pageURL(page, fragment), true
			}
		}

		if _, ok := r.sources[full]; ok {
			return r.fileURL(p, r.storeFile(p, full)), true
		}
	}

	return "", false
}

// findLocalFile returns the path of the import's file that an image's src
// names, and false when it names none.
func (r *resolver) findLocalFile(p *plannedPage, src string, wikilink bool) (string, bool) {
	if wikilink {
		name, _, _ := strings.Cut(src, "#")

		if strings.Contains(name, "/") {
			for _, full := range r.wikilinkPaths(p, name) {
				if _, ok := r.sources[full]; ok {
					return full, true
				}
			}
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

	target = unescapePath(target)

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
// root can be either.
func (r *resolver) importPaths(p *plannedPage, target string) []string {
	if strings.HasPrefix(target, "/") {
		return []string{path.Join(r.root, target), strings.TrimPrefix(path.Clean(target), "/")}
	}

	return []string{path.Join(parentDir(p.path), target)}
}

// wikilinkPaths returns the paths inside the import that a wikilink
// written with a folder, on page p, may name. Obsidian writes the folder
// when two notes share a name, from the vault's root or from the page.
func (r *resolver) wikilinkPaths(p *plannedPage, target string) []string {
	return append(r.importPaths(p, "/"+target), r.importPaths(p, target)...)
}

// storeFile returns the file stored for page p from the import's file at
// filePath, storing it the first time.
func (r *resolver) storeFile(p *plannedPage, filePath string) File {
	key := pageRef{page: p, ref: filePath}

	if f, ok := r.stored[key]; ok {
		return f
	}

	source := r.sources[filePath]
	id := strutil.NanoID()

	f := File{
		Path: filePath,
		Row: file.NewFile(
			id,
			file.LocationDocument,
			file.Key(r.opts.OrganizationID, p.doc.ID, id),
			p.doc.ID,
			r.opts.OrganizationID,
			file.CleanName(path.Base(filePath)),
			source.Size,
			source.contentType(),
		),
		Source: source,
	}

	r.stored[key] = f
	r.order = append(r.order, key)

	return f
}

// fileURL returns the address the stored file f of page p is served at.
func (r *resolver) fileURL(p *plannedPage, f File) string {
	return r.opts.PublicURL + document.FilePath(p.doc.ID, f.Row.ID, f.Row.Name)
}

// pageURL returns the web address of page, at the heading fragment names
// when it has one.
func (r *resolver) pageURL(page *plannedPage, fragment string) string {
	link := page.doc.URL(r.opts.AppURL, r.opts.OrganizationSlug)

	if uid, ok := r.anchors[page][headingSlug(fragment)]; ok && fragment != "" {
		return link + "#" + uid
	}

	return link
}

// reportUnresolved reports a link on page p that resolves to nothing,
// once per page.
func (r *resolver) reportUnresolved(p *plannedPage, href string) {
	key := pageRef{page: p, ref: href}
	if r.unresolved[key] {
		return
	}

	r.unresolved[key] = true
	r.report.addLoss(LossUnresolvedLink, Place{Path: p.path})
}

// unescapePath returns s with its percent-encoding decoded, or s as it is
// when that encoding is broken.
func unescapePath(s string) string {
	if decoded, err := url.PathUnescape(s); err == nil {
		return decoded
	}

	return s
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
