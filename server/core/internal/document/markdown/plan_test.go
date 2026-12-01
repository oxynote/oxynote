package markdown

import (
	"strconv"
	"strings"
	"testing"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
)

func Test_Plan(t *testing.T) {
	t.Parallel()

	parentID := xid.New()

	cc := map[string]struct {
		Sources []Source
		Skipped []Skipped
		Opts    Options
		Tree    []string
		Files   int
		Report  Report
		Err     error
	}{
		"No Markdown": {
			Sources: []Source{{Path: "a.png", Data: []byte("x")}},
			Err:     ErrNoMarkdown,
		},
		"Too many pages": {
			Sources: func() []Source {
				out := make([]Source, _maxPages+1)
				for i := range out {
					out[i] = Source{Path: "p" + strings.Repeat("x", i%7) + string(rune('a'+i%26)) + itoa(i) + ".md"}
				}

				return out
			}(),
			Err: ErrTooManyPages,
		},
		"Single file": {
			Sources: []Source{{Path: "notes.md", Data: []byte("Text")}},
			Opts:    Options{ParentID: null.ValueFrom(parentID)},
			Tree:    []string{"notes < parent"},
			Report:  Report{Losses: []LossGroup{}, Skipped: []Skipped{}},
		},
		"Folder with pages, a folder page and an image": {
			Sources: []Source{
				{Path: "docs/README.md", Data: []byte("# Docs\n\n![logo](img/logo.png)")},
				{Path: "docs/10-deploy.md", Data: []byte("# Deploy\n\n| a |\n|---|")},
				{Path: "docs/2-setup.md", Data: []byte("Setup")},
				{Path: "docs/guides/a.md", Data: []byte("A")},
				{Path: "docs/img/logo.png", Data: []byte("\x89PNG\r\n\x1a\n")},
				{Path: "docs/data.csv", Data: []byte("x")},
			},
			Skipped: []Skipped{{Path: "docs/.DS_Store", Reason: SkipHidden}},
			Tree:    []string{"Docs < parent", "2-setup < Docs", "Deploy < Docs", "guides < Docs", "a < guides"},
			Files:   1,
			Report: Report{
				Losses:  []LossGroup{{Kind: LossTableAsCode, Count: 1, Places: []Place{{Path: "docs/10-deploy.md", Line: 3}}}},
				Skipped: []Skipped{{Path: "docs/.DS_Store", Reason: SkipHidden}, {Path: "docs/data.csv", Reason: SkipUnreferenced}},
			},
		},
		"File whose name was repaired": {
			Sources: []Source{{Path: "Gr\uFFFDn.md", Data: []byte("Text"), RepairedName: true}},
			Tree:    []string{"Gr\uFFFDn < parent"},
			Report: Report{
				Losses:  []LossGroup{{Kind: LossInvalidUTF8, Count: 1, Places: []Place{{Path: "Gr\uFFFDn.md"}}}},
				Skipped: []Skipped{},
			},
		},
		"Loose files": {
			Sources: []Source{{Path: "b.md"}, {Path: "a.md"}},
			Opts:    Options{Name: "export"},
			Tree:    []string{"export < parent", "a < export", "b < export"},
			Report:  Report{Losses: []LossGroup{}, Skipped: []Skipped{}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			c.Opts.OrganizationID, c.Opts.UserID = "org", "user"

			out, err := Plan(c.Sources, c.Skipped, c.Opts)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Tree, tree(out.Documents, c.Opts.ParentID))
			assert.Len(t, out.Files, c.Files)
			assert.Equal(t, c.Report, out.Report)
		})
	}
}

func Test_buildTree(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Sources []Source
		Name    string
		Root    string
		Count   int
	}{
		"No Markdown": {
			Sources: []Source{{Path: "a.png"}},
			Root:    "Imported pages",
		},
		"One top folder": {
			Sources: []Source{{Path: "wiki/Home.md"}, {Path: "wiki/a/b.md"}},
			Root:    "wiki{a{b=wiki/a/b.md}, Home=wiki/Home.md}",
			Count:   4,
		},
		"Folder pages": {
			Sources: []Source{
				{Path: "index.md"},
				{Path: "a/README.md"},
				{Path: "a/_index.md"},
				{Path: "a/index.md"},
				{Path: "b.md"},
				{Path: "b/c.md"},
			},
			Name:  "export",
			Root:  "export=index.md{a=a/index.md{_index=a/_index.md, README=a/README.md}, b=b.md{c=b/c.md}}",
			Count: 6,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			root, count := buildTree(c.Sources, c.Name)
			assert.Equal(t, c.Root, describe(root))
			assert.Equal(t, c.Count, count)
		})
	}
}

func Test_treeBuilder_folder(t *testing.T) {
	t.Parallel()

	root := &plannedPage{label: "root"}
	tb := &treeBuilder{prefix: "wiki/", folders: map[string]*plannedPage{"": root}}

	f := tb.folder("a/b")

	assert.Same(t, f, tb.folder("a/b"))
	assert.Equal(t, "root{a{b}}", describe(root))
	assert.Equal(t, "wiki/a/b", f.dir)
	assert.Equal(t, 2, tb.count)
}

func Test_treeBuilder_claimFolderPages(t *testing.T) {
	t.Parallel()

	root := &plannedPage{label: "root"}
	tb := &treeBuilder{folders: map[string]*plannedPage{"": root}}
	tb.folder("a")

	claimed := tb.claimFolderPages([]string{"README.md", "a/_index.md", "a/index.md", "index.md"})

	assert.Equal(t, map[string]bool{"index.md": true, "a/index.md": true}, claimed)
	assert.Equal(t, "root=index.md{a=a/index.md}", describe(root))
}

func Test_treeBuilder_addPages(t *testing.T) {
	t.Parallel()

	root := &plannedPage{label: "root"}
	tb := &treeBuilder{folders: map[string]*plannedPage{"": root}}
	tb.folder("b")

	tb.addPages([]string{"a.md", "b.md", "b/c.md", "skip.md"}, map[string]bool{"skip.md": true})

	assert.Equal(t, "root{b=b.md{c=b/c.md}, a=a.md}", describe(root))
	assert.Equal(t, 3, tb.count)
}

func Test_planner_createPage(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Page   *plannedPage
		Data   map[string][]byte
		Tree   []string
		Losses []LossGroup
		Err    error
	}{
		"Names from content, labels and Notion ids": {
			Page: &plannedPage{label: "export", children: []*plannedPage{
				{path: "b.md", label: "b"},
				{label: "Notes 0123456789abcdef0123456789abcdef"},
				{path: "a.md", label: "a"},
			}},
			Data:   map[string][]byte{"a.md": []byte("# Alpha\n\n#### x"), "b.md": []byte("")},
			Tree:   []string{"export < parent", "Alpha < export", "b < export", "Notes < export"},
			Losses: []LossGroup{{Kind: LossHeadingLevel, Count: 1, Places: []Place{{Path: "a.md", Line: 3}}}},
		},
		"Plain text and MDX files": {
			Page: &plannedPage{label: "export", children: []*plannedPage{
				{path: "notes.txt", label: "notes"},
				{path: "guide.mdx", label: "guide"},
			}},
			Data:   map[string][]byte{"notes.txt": []byte("# Not a heading"), "guide.mdx": []byte("import x from 'x'\n\n# Guide")},
			Tree:   []string{"export < parent", "Guide < export", "notes < export"},
			Losses: []LossGroup{{Kind: LossMDXModule, Count: 1, Places: []Place{{Path: "guide.mdx", Line: 1}}}},
		},
		"Long name": {
			Page: &plannedPage{label: strings.Repeat("x", 300)},
			Tree: []string{strings.Repeat("x", _maxNameRunes) + "… < parent"},
		},
		"Name that is only spaces": {
			Page: &plannedPage{label: " "},
			Err:  document.ErrInvalidName,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			pl := &planner{opts: Options{OrganizationID: "org", UserID: "user"}, data: c.Data, report: newReport(nil)}

			err := pl.createPage(c.Page, null.Value[xid.ID]{})
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			docs := make([]document.Document, 0, len(pl.pages))
			for _, p := range pl.pages {
				docs = append(docs, p.doc)
			}

			assert.Equal(t, c.Tree, tree(docs, null.Value[xid.ID]{}))
			assert.Equal(t, append([]LossGroup{}, c.Losses...), pl.report.Losses)
		})
	}
}

func Test_commonFolder(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Sources []Source
		Result  string
	}{
		"No files":    {Result: ""},
		"One folder":  {Sources: []Source{{Path: "a/b.md"}, {Path: "a/c/d.md"}}, Result: "a/"},
		"Two folders": {Sources: []Source{{Path: "a/b.md"}, {Path: "c/d.md"}}, Result: ""},
		"File at top": {Sources: []Source{{Path: "b.md"}}, Result: ""},
		"Prefix only": {Sources: []Source{{Path: "a/b.md"}, {Path: "ab/c.md"}}, Result: ""},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, commonFolder(c.Sources))
		})
	}
}

func Test_parentDir(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Path   string
		Result string
	}{
		"Top":    {Path: "a.md", Result: ""},
		"Nested": {Path: "a/b/c.md", Result: "a/b"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, parentDir(c.Path))
		})
	}
}

func Test_fileStem(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Path   string
		Result string
	}{
		"Markdown file":    {Path: "a/Getting started.md", Result: "Getting started"},
		"Dots in the name": {Path: "v1.2.md", Result: "v1.2"},
		"No extension":     {Path: "README", Result: "README"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, fileStem(c.Path))
		})
	}
}

// tree describes docs as "name < parent name" lines, in order, with
// "parent" for a document under parentID.
func tree(docs []document.Document, parentID null.Value[xid.ID]) []string {
	names := map[xid.ID]string{}
	lines := make([]string, 0, len(docs))

	for _, d := range docs {
		parent := "parent"
		if d.ParentID != parentID {
			parent = names[d.ParentID.V]
		}

		names[d.ID] = d.DocumentName
		lines = append(lines, d.DocumentName+" < "+parent)
	}

	return lines
}

// describe writes p and its children as "label=path{children}".
func describe(p *plannedPage) string {
	out := p.label
	if p.path != "" {
		out += "=" + p.path
	}

	if len(p.children) == 0 {
		return out
	}

	parts := make([]string, 0, len(p.children))
	for _, child := range p.children {
		parts = append(parts, describe(child))
	}

	return out + "{" + strings.Join(parts, ", ") + "}"
}

// itoa writes i in base 10.
func itoa(i int) string {
	return strconv.Itoa(i)
}
