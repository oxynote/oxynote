package markdown

import (
	"strings"
	"testing"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/file"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// _png is the smallest file storage reads as a PNG image.
const _png = "\x89PNG\r\n\x1a\n"

func Test_resolve(t *testing.T) {
	t.Parallel()

	sources := []Source{
		sourceOf("docs/a.md", "[b](b.md#setup) ![logo](img/logo.png) [[Missing]]"),
		sourceOf("docs/b.md", "# B\n\n## Setup"),
		sourceOf("docs/img/logo.png", _png),
		sourceOf("docs/unused.pdf", "%PDF"),
	}

	a, b := newPlanned(t, sources[0]), newPlanned(t, sources[1])
	report := newReport(nil)

	files := resolve([]*plannedPage{a, b}, sources, testOptions(), &report)

	require.Len(t, files, 1)
	assert.Equal(t, "logo.png", files[0].Row.Name)
	assert.Equal(t, a.doc.ID, files[0].Row.DocumentID.V)
	data, err := files[0].Bytes()
	require.NoError(t, err)
	assert.Equal(t, []byte(_png), data)

	setup := b.doc.Content.Content[0].Attrs.Get(document.AttrUID).String()
	assert.JSONEq(t, `[{"type":"paragraph","content":[
		{"type":"text","text":"b","marks":[{"type":"link","attrs":{"href":"https://app.test/acme/b-`+b.doc.ID.String()+`#`+setup+`"}}]},
		{"type":"text","text":" "},
		{"type":"text","text":"logo","marks":[{"type":"link","attrs":{"href":"https://api.test/api/documents/`+a.doc.ID.String()+`/files/`+files[0].Row.ID+`-logo.png"}}]},
		{"type":"text","text":" Missing"}
	]}]`, blocksJSON(t, a.doc.Content.Content))
	assert.Equal(t, []LossGroup{{Kind: LossUnresolvedLink, Count: 1, Places: []Place{{Path: "docs/a.md"}}}}, report.Losses)
	assert.Equal(t, []Skipped{{Path: "docs/unused.pdf", Reason: SkipUnreferenced}}, report.Skipped)
}

func Test_resolver_indexPage(t *testing.T) {
	t.Parallel()

	p := newPlanned(t, sourceOf("docs/Guide.md", "# Title\n\n## Setup\n\n## Setup\n\n## Setup 1\n\n## Setup\n\n### Run `it`"))
	p.dir = "docs/Guide"
	other := newPlanned(t, sourceOf("Notes.md", "# Guide"))

	r := newResolver(nil)
	r.indexPage(p)
	r.indexPage(other)

	assert.Same(t, p, r.pages["docs/Guide.md"])
	assert.Same(t, p, r.pages["docs/Guide"])
	assert.Same(t, p, r.names["guide"])
	assert.Same(t, p, r.names["title"])
	assert.Same(t, other, r.names["notes"])

	blocks := p.doc.Content.Content
	assert.Equal(t, map[string]string{
		"setup":     blocks[0].Attrs.Get(document.AttrUID).String(),
		"setup-1":   blocks[1].Attrs.Get(document.AttrUID).String(),
		"setup-1-1": blocks[2].Attrs.Get(document.AttrUID).String(),
		"setup-2":   blocks[3].Attrs.Get(document.AttrUID).String(),
		"run-it":    blocks[4].Attrs.Get(document.AttrUID).String(),
	}, r.anchors[p])
}

func Test_resolver_resolveBlocks(t *testing.T) {
	t.Parallel()

	p := newPlanned(t, sourceOf("a.md", "> [x](b.md)\n\n![[i.png]]"))
	b := newPlanned(t, sourceOf("b.md", "B"))

	r := newResolver([]Source{sourceOf("i.png", _png)})
	r.indexPage(p)
	r.indexPage(b)

	out := r.resolveBlocks(p, p.doc.Content.Content)

	require.Len(t, out, 2)
	assert.Equal(t, "https://app.test/acme/b-"+b.doc.ID.String(), out[0].Content[0].Content[0].Marks[0].Attrs.Get(_attrHref).String())
	assert.True(t, strings.HasPrefix(out[1].Attrs.Get(document.AttrSrc).String(), "https://api.test/api/documents/"))
	assert.NotContains(t, out[1].Attrs, _attrWikilink)
}

func Test_resolver_resolveMarks(t *testing.T) {
	t.Parallel()

	p := newPlanned(t, sourceOf("a.md", "A"))
	bold := document.Mark{Type: _markBold}

	cc := map[string]struct {
		Marks  []document.Mark
		Result []document.Mark
		Losses int
	}{
		"No link": {
			Marks:  []document.Mark{bold},
			Result: []document.Mark{bold},
		},
		"Web link with a title": {
			Marks:  []document.Mark{bold, newLinkMark("https://x.io", "T", false)},
			Result: []document.Mark{bold, newLinkMark("https://x.io", "T", false)},
		},
		"Link to nothing": {
			Marks:  []document.Mark{newLinkMark("missing.md", "", false)},
			Result: []document.Mark{newLinkMark("missing.md", "", false)},
			Losses: 1,
		},
		"Wikilink to nothing": {
			Marks:  []document.Mark{bold, newLinkMark("Missing", "", true)},
			Result: []document.Mark{bold},
			Losses: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			r := newResolver(nil)
			r.indexPage(p)

			assert.Equal(t, c.Result, r.resolveMarks(p, c.Marks))
			assert.Len(t, r.report.Losses, min(c.Losses, 1))
		})
	}
}

func Test_resolver_resolveImage(t *testing.T) {
	t.Parallel()

	sources := []Source{
		sourceOf("img/logo.png", _png),
		sourceOf("img/wide.png", pngOf(t, 640)),
		sourceOf("img/anim.gif", "GIF89a\x01\x00\x01\x00\x00\x00\x00;"),
	}

	cc := map[string]struct {
		Src      string
		Alt      string
		Wikilink bool
		Result   string
		Losses   int
	}{
		"Image of the import": {
			Src:    "img/logo.png",
			Result: `{"type":"imageBlock","attrs":{"src":"FILE","alt":""}}`,
		},
		"Image with a width": {
			Src:    "img/wide.png",
			Result: `{"type":"imageBlock","attrs":{"src":"FILE","alt":"","width":640}}`,
		},
		"Image the editor does not show": {
			Src:    "img/anim.gif",
			Result: `{"type":"fileBlock","attrs":{"src":"FILE","name":"anim.gif","size":14,"contentType":"image/gif"}}`,
		},
		"Missing image": {
			Src:    "img/missing.png",
			Result: `{"type":"paragraph","content":[{"type":"text","text":"img/missing.png"}]}`,
			Losses: 1,
		},
		"Missing image with alternative text": {
			Src:    "img/missing.png",
			Alt:    "Logo",
			Result: `{"type":"paragraph","content":[{"type":"text","text":"Logo"}]}`,
			Losses: 1,
		},
		"Embed of a missing file": {
			Src:      "missing.png",
			Wikilink: true,
			Result:   `{"type":"paragraph","content":[{"type":"text","text":"missing.png"}]}`,
			Losses:   1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			p := newPlanned(t, sourceOf("a.md", "A"))
			r := newResolver(sources)

			b := newImageBlock(&image{src: c.Src, alt: c.Alt, wikilink: c.Wikilink})

			out := r.resolveImage(p, b)
			result := c.Result

			if len(r.order) > 0 {
				f := r.stored[r.order[0]]
				result = strings.Replace(result, "FILE", "https://api.test"+document.FilePath(p.doc.ID, f.Row.ID, f.Row.Name), 1)
			}

			assert.JSONEq(t, "["+result+"]", blocksJSON(t, []document.Block{out}))
			assert.Len(t, r.report.Losses, c.Losses)
		})
	}
}

func Test_resolver_resolveLink(t *testing.T) {
	t.Parallel()

	sources := []Source{
		sourceOf("docs/guide/setup.md", "# Setup\n\n## Install it"),
		sourceOf("docs/guide/index.md", "Guide"),
		sourceOf("docs/my file.md", "Mine"),
		sourceOf("docs/files/spec.pdf", "%PDF-1.4"),
		sourceOf("docs/Release 1.md", "One"),
		sourceOf("docs/Release 1.2.md", "One two"),
		sourceOf("docs/a/Notes.md", "A"),
		sourceOf("docs/b/Notes.md", "B"),
	}

	setup, guide, mine := newPlanned(t, sources[0]), newPlanned(t, sources[1]), newPlanned(t, sources[2])
	release1, release12 := newPlanned(t, sources[4]), newPlanned(t, sources[5])
	notesA, notesB := newPlanned(t, sources[6]), newPlanned(t, sources[7])
	guide.dir = "docs/guide"
	install := setup.doc.Content.Content[0].Attrs.Get(document.AttrUID).String()

	setupURL := "https://app.test/acme/setup-" + setup.doc.ID.String()
	guideURL := "https://app.test/acme/index-" + guide.doc.ID.String()
	notesAURL := "https://app.test/acme/notes-" + notesA.doc.ID.String()

	cc := map[string]struct {
		From     *plannedPage
		Href     string
		Wikilink bool
		Result   string
		OK       bool
	}{
		"Anchor to a heading on the page":    {From: setup, Href: "#install-it", Result: "#" + install, OK: true},
		"Wikilink to a heading on the page":  {From: setup, Href: "#Install it", Wikilink: true, Result: "#" + install, OK: true},
		"Web link":                           {Href: "https://x.io/a.md", Result: "https://x.io/a.md", OK: true},
		"Protocol-relative link":             {Href: "//x.io", Result: "//x.io", OK: true},
		"Empty link":                         {Href: "", Result: "", OK: true},
		"Relative page":                      {Href: "guide/setup.md", Result: setupURL, OK: true},
		"Page without extension":             {Href: "guide/setup", Result: setupURL, OK: true},
		"Page with a heading":                {Href: "guide/setup.md#install-it", Result: setupURL + "#" + install, OK: true},
		"Page with a query":                  {Href: "guide/setup.md?view=print#install-it", Result: setupURL + "#" + install, OK: true},
		"Query alone":                        {Href: "?view=print", Result: "?view=print", OK: false},
		"Percent-encoded heading":            {Href: "guide/setup.md#Install%20it", Result: setupURL + "#" + install, OK: true},
		"Folder":                             {Href: "guide/", Result: guideURL, OK: true},
		"Root-relative page":                 {Href: "/guide/setup", Result: setupURL, OK: true},
		"Site-relative page":                 {Href: "/docs/guide/setup", Result: setupURL, OK: true},
		"Percent-encoded page":               {Href: "my%20file.md", Result: "https://app.test/acme/my-file-" + mine.doc.ID.String(), OK: true},
		"Page by file name alone":            {Href: "setup.md", Result: setupURL, OK: true},
		"Percent-encoded file name alone":    {From: setup, Href: "my%20file.md", Result: "https://app.test/acme/my-file-" + mine.doc.ID.String(), OK: true},
		"File of the import":                 {Href: "files/spec.pdf", Result: "FILE", OK: true},
		"Missing page":                       {Href: "missing.md", Result: "missing.md", OK: false},
		"Anchor to no heading":               {Href: "#nothing", Result: "#nothing", OK: false},
		"Wikilink":                           {Href: "Setup#Install it", Wikilink: true, Result: setupURL + "#" + install, OK: true},
		"Wikilink by file name":              {Href: "guide/setup", Wikilink: true, Result: setupURL, OK: true},
		"Wikilink by path from the root":     {From: setup, Href: "a/Notes", Wikilink: true, Result: notesAURL, OK: true},
		"Wikilink by path from the page":     {From: setup, Href: "../a/Notes", Wikilink: true, Result: notesAURL, OK: true},
		"Wikilink to a name with a dot":      {Href: "Release 1.2", Wikilink: true, Result: "https://app.test/acme/release-1-2-" + release12.doc.ID.String(), OK: true},
		"Wikilink with a Markdown extension": {Href: "Release 1.md", Wikilink: true, Result: "https://app.test/acme/release-1-" + release1.doc.ID.String(), OK: true},
		"Wikilink to a file":                 {Href: "spec.pdf", Wikilink: true, Result: "FILE", OK: true},
		"Wikilink to nothing":                {Href: "Missing", Wikilink: true, Result: "Missing", OK: false},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			r := newResolver(sources)
			r.root = "docs"

			for _, p := range []*plannedPage{setup, guide, mine, release1, release12, notesA, notesB} {
				r.indexPage(p)
			}

			from := c.From
			if from == nil {
				from = mine
			}

			result, ok := r.resolveLink(from, c.Href, c.Wikilink)

			if c.Result == "FILE" {
				f := r.stored[r.order[0]]
				c.Result = "https://api.test" + document.FilePath(mine.doc.ID, f.Row.ID, f.Row.Name)
			}

			assert.Equal(t, c.Result, result)
			assert.Equal(t, c.OK, ok)
		})
	}
}

func Test_resolver_resolvePath(t *testing.T) {
	t.Parallel()

	sources := []Source{
		sourceOf("docs/guide/setup.md", "Setup"),
		sourceOf("docs/guide/index.md", "Guide"),
		sourceOf("docs/files/spec.pdf", "%PDF-1.4"),
		sourceOf("docs/guide/notes.txt", "Notes"),
	}

	setup, guide := newPlanned(t, sources[0]), newPlanned(t, sources[1])
	notes := newPlanned(t, sources[3])
	guide.dir = "docs/guide"

	cc := map[string]struct {
		Target string
		Result string
		OK     bool
	}{
		"Sibling page":              {Target: "setup.md", Result: "https://app.test/acme/setup-" + setup.doc.ID.String(), OK: true},
		"Folder page":               {Target: "../guide/", Result: "https://app.test/acme/index-" + guide.doc.ID.String(), OK: true},
		"File":                      {Target: "../files/spec.pdf", Result: "FILE", OK: true},
		"Page by name alone":        {Target: "setup", Result: "https://app.test/acme/setup-" + setup.doc.ID.String(), OK: true},
		"Path from the root":        {Target: "docs/guide/setup.md", Result: "https://app.test/acme/setup-" + setup.doc.ID.String(), OK: true},
		"Folder that names nothing": {Target: "elsewhere/setup.md"},
		"Other file by name":        {Target: "setup.txt"},
		"Nothing":                   {Target: "missing.md"},
		"Plain text page":           {Target: "notes", Result: "NOTES", OK: true},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			r := newResolver(sources)
			r.indexPage(setup)
			r.indexPage(guide)
			r.indexPage(notes)

			result, ok := r.resolvePath(guide, c.Target, "")

			if c.Result == "NOTES" {
				c.Result = "https://app.test/acme/notes-" + notes.doc.ID.String()
			}

			if c.Result == "FILE" {
				c.Result = r.fileURL(guide, r.stored[r.order[0]])
			}

			assert.Equal(t, c.Result, result)
			assert.Equal(t, c.OK, ok)
		})
	}
}

func Test_resolver_findLocalFile(t *testing.T) {
	t.Parallel()

	sources := []Source{sourceOf("docs/img/a.png", _png), sourceOf("attachments/b.png", _png), sourceOf("attachments/c d.png", _png), sourceOf("other/a.png", _png)}
	p := newPlanned(t, sourceOf("docs/page.md", "x"))

	cc := map[string]struct {
		Src      string
		Wikilink bool
		Result   string
		OK       bool
	}{
		"Relative path":        {Src: "img/a.png?raw=true#dark", Result: "docs/img/a.png", OK: true},
		"File name alone":      {Src: "b.png", Result: "attachments/b.png", OK: true},
		"Percent-encoded name": {Src: "c%20d.png", Result: "attachments/c d.png", OK: true},
		"Embed with a section": {Src: "B.png#x", Wikilink: true, Result: "attachments/b.png", OK: true},
		"Embed with a folder":  {Src: "img/a.png", Wikilink: true, Result: "docs/img/a.png", OK: true},
		"Remote image":         {Src: "https://x.io/a.png"},
		"Empty source":         {Src: ""},
		"Missing file":         {Src: "img/c.png"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			result, ok := newResolver(sources).findLocalFile(p, c.Src, c.Wikilink)
			assert.Equal(t, c.Result, result)
			assert.Equal(t, c.OK, ok)
		})
	}
}

func Test_resolver_importPaths(t *testing.T) {
	t.Parallel()

	p := &plannedPage{path: "docs/guide/a.md"}

	cc := map[string]struct {
		Target string
		Result []string
	}{
		"Relative path":      {Target: "../b.md", Result: []string{"docs/b.md"}},
		"Root-relative path": {Target: "/guide/b", Result: []string{"docs/guide/b", "guide/b"}},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			r := newResolver(nil)
			r.root = "docs"

			assert.Equal(t, c.Result, r.importPaths(p, c.Target))
		})
	}
}

func Test_resolver_resolveImportPaths(t *testing.T) {
	t.Parallel()

	sources := []Source{
		sourceOf("docs/guide/setup.md", "Setup"),
		sourceOf("docs/files/spec.pdf", "%PDF-1.4"),
	}

	setup := newPlanned(t, sources[0])

	cc := map[string]struct {
		Paths  []string
		Result string
		OK     bool
	}{
		"Page":                     {Paths: []string{"docs/guide/setup.md"}, Result: "https://app.test/acme/setup-" + setup.doc.ID.String(), OK: true},
		"Page with no extension":   {Paths: []string{"docs/guide/setup"}, Result: "https://app.test/acme/setup-" + setup.doc.ID.String(), OK: true},
		"File":                     {Paths: []string{"docs/files/spec.pdf"}, Result: "FILE", OK: true},
		"Second path names a page": {Paths: []string{"docs/setup.md", "docs/guide/setup.md"}, Result: "https://app.test/acme/setup-" + setup.doc.ID.String(), OK: true},
		"Nothing":                  {Paths: []string{"docs/setup.md"}},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			r := newResolver(sources)
			r.indexPage(setup)

			result, ok := r.resolveImportPaths(setup, c.Paths, "")

			if c.Result == "FILE" {
				c.Result = r.fileURL(setup, r.stored[r.order[0]])
			}

			assert.Equal(t, c.Result, result)
			assert.Equal(t, c.OK, ok)
		})
	}
}

func Test_resolver_wikilinkPaths(t *testing.T) {
	t.Parallel()

	r := newResolver(nil)
	r.root = "docs"

	assert.Equal(t, []string{"docs/x/b", "x/b", "docs/guide/x/b"}, r.wikilinkPaths(&plannedPage{path: "docs/guide/a.md"}, "x/b"))
}

func Test_resolver_storeFile(t *testing.T) {
	t.Parallel()

	a, b := newPlanned(t, sourceOf("a.md", "")), newPlanned(t, sourceOf("b.md", ""))

	r := newResolver([]Source{sourceOf("img/My Logo.png", _png), sourceOf("notes.bin", "")})

	f := r.storeFile(a, "img/My Logo.png")
	again := r.storeFile(a, "img/My Logo.png")
	other := r.storeFile(b, "img/My Logo.png")
	empty := r.storeFile(a, "notes.bin")

	assert.Equal(t, f.Row, again.Row)
	assert.NotEqual(t, f.Row.ID, other.Row.ID)
	assert.Len(t, r.order, 3)
	assert.Equal(t, "img/My Logo.png", f.Path)
	assert.Equal(t, file.LocationDocument, f.Row.Location)
	assert.Equal(t, file.Key("org", a.doc.ID, f.Row.ID), f.Row.StorageKey)
	assert.Equal(t, "image/png", f.Row.ContentType)
	assert.Equal(t, int64(len(_png)), f.Row.Size)
	assert.Equal(t, "My Logo.png", f.Row.Name)
	assert.Equal(t, "text/plain; charset=utf-8", empty.Row.ContentType)
}

func Test_resolver_fileURL(t *testing.T) {
	t.Parallel()

	p := newPlanned(t, sourceOf("a.md", ""))
	f := File{Row: file.File{ID: strings.Repeat("a", 21), Name: "My Logo.png"}}

	assert.Equal(t, "https://api.test"+document.FilePath(p.doc.ID, f.Row.ID, "My Logo.png"), newResolver(nil).fileURL(p, f))
}

func Test_resolver_pageURL(t *testing.T) {
	t.Parallel()

	p := newPlanned(t, sourceOf("a.md", "# Café Guide\n\n## Run"))
	uid := p.doc.Content.Content[0].Attrs.Get(document.AttrUID).String()
	base := "https://app.test/acme/cafe-guide-" + p.doc.ID.String()

	cc := map[string]struct {
		Fragment string
		Result   string
	}{
		"No fragment":           {Result: base},
		"Fragment of a heading": {Fragment: "run", Result: base + "#" + uid},
		"Fragment of nothing":   {Fragment: "missing", Result: base},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			r := newResolver(nil)
			r.indexPage(p)

			assert.Equal(t, c.Result, r.pageURL(p, c.Fragment))
		})
	}
}

func Test_resolver_reportUnresolved(t *testing.T) {
	t.Parallel()

	a, b := &plannedPage{path: "a.md"}, &plannedPage{path: "b.md"}

	r := newResolver(nil)
	r.reportUnresolved(a, "x")
	r.reportUnresolved(a, "x")
	r.reportUnresolved(a, "y")
	r.reportUnresolved(b, "x")

	assert.Equal(t, []LossGroup{{Kind: LossUnresolvedLink, Count: 3, Places: []Place{{Path: "a.md"}, {Path: "a.md"}, {Path: "b.md"}}}}, r.report.Losses)
}

func Test_unescapePath(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		S      string
		Result string
	}{
		"Percent-encoded":      {S: "my%20b.md", Result: "my b.md"},
		"Bad percent-encoding": {S: "a%zz.md", Result: "a%zz.md"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, unescapePath(c.S))
		})
	}
}

func Test_headingSlug(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Text   string
		Result string
	}{
		"Words":                {Text: "Getting Started", Result: "getting-started"},
		"Punctuation":          {Text: "What's new? (v2.0)", Result: "whats-new-v20"},
		"Other scripts":        {Text: "Mises à jour", Result: "mises-à-jour"},
		"Hyphens, underscores": {Text: " a-b_c ", Result: "a-b_c"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, headingSlug(c.Text))
		})
	}
}

// testOptions returns the options the resolver tests share.
func testOptions() Options {
	return Options{
		OrganizationID:   "org",
		UserID:           "user",
		AppURL:           "https://app.test",
		PublicURL:        "https://api.test",
		OrganizationSlug: "acme",
	}
}

// newPlanned returns the plannedPage page of the Markdown file s.
func newPlanned(t *testing.T, s Source) *plannedPage {
	t.Helper()

	data, err := s.read()
	require.NoError(t, err)

	converted := convert(data, false)

	doc, err := document.NewDocument(document.CreateInput{Name: cmpOrStem(converted.Name, s.Path)}, "org", "user")
	require.NoError(t, err)

	doc.Content = converted.Content
	doc.ParentID = null.Value[xid.ID]{}

	return &plannedPage{path: s.Path, label: fileStem(s.Path), converted: converted, doc: doc}
}

// newResolver returns a resolver over sources with the test options.
func newResolver(sources []Source) *resolver {
	report := newReport(nil)

	r := &resolver{
		opts:       testOptions(),
		report:     &report,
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
		r.files[strings.ToLower(s.Path[strings.LastIndexByte(s.Path, '/')+1:])] = s.Path
	}

	return r
}

// cmpOrStem returns name, or the file stem of path when name is empty.
func cmpOrStem(name, path string) string {
	if name != "" {
		return name
	}

	return fileStem(path)
}
