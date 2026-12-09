package markdown

import (
	"io"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/oxynote/oxynote/server/core/pkg/timeutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_File_Bytes(t *testing.T) {
	t.Parallel()

	data, err := File{Source: sourceOf("a.png", _png)}.Bytes()
	require.NoError(t, err)
	assert.Equal(t, []byte(_png), data)
}

func Test_Plan(t *testing.T) {
	t.Parallel()

	parentID := xid.New()
	today := _namePrefix + timeutil.Now().Format(time.DateOnly)

	cc := map[string]struct {
		Sources []Source
		Skipped []Skipped
		Opts    Options
		Tree    []string
		Files   int
		Tags    map[string][]string
		Report  Report
		Err     error
	}{
		"No Markdown": {
			Sources: []Source{sourceOf("a.png", "x")},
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
		"Too much text": {
			Sources: []Source{sourceOf("a.md", "a"), {Path: "b.md", Size: _maxTextBytes}},
			Err:     ErrTooMuchText,
		},
		"Page that cannot be read": {
			Sources: []Source{{Path: "a.md", open: func() (io.ReadCloser, error) { return nil, assert.AnError }}},
			Err:     assert.AnError,
		},
		"Single file with a blank name": {
			Sources: []Source{sourceOf("notes.md", "Text")},
			Opts:    Options{ParentID: null.ValueFrom(parentID), Name: "  "},
			Tree:    []string{today + " < parent", "notes < " + today},
			Report:  Report{Losses: []LossGroup{}, Skipped: []Skipped{}},
		},
		"Folder with pages, a folder page and an image": {
			Sources: []Source{
				sourceOf("docs/README.md", "# Docs\n\n![logo](img/logo.png)"),
				sourceOf("docs/10-deploy.md", "# Deploy\n\nA %%b%%"),
				sourceOf("docs/2-setup.md", "Setup"),
				sourceOf("docs/guides/a.md", "A"),
				sourceOf("docs/img/logo.png", "\x89PNG\r\n\x1a\n"),
				sourceOf("docs/data.csv", "x"),
			},
			Skipped: []Skipped{{Path: "docs/.DS_Store", Reason: SkipHidden}},
			Opts:    Options{Name: "export"},
			Tree:    []string{"export < parent", "2-setup < export", "Deploy < export", "guides < export", "a < guides", "Docs < export"},
			Files:   1,
			Report: Report{
				Losses:  []LossGroup{{Kind: LossComment, Count: 1, Places: []Place{{Path: "docs/10-deploy.md", Line: 3}}}},
				Skipped: []Skipped{{Path: "docs/.DS_Store", Reason: SkipHidden}, {Path: "docs/data.csv", Reason: SkipUnreferenced}},
			},
		},
		"File whose name was repaired": {
			Sources: []Source{repaired(sourceOf("Grün.md", "Text"))},
			Opts:    Options{Name: "export"},
			Tree:    []string{"export < parent", "Grün < export"},
			Report: Report{
				Losses:  []LossGroup{{Kind: LossInvalidUTF8, Count: 1, Places: []Place{{Path: "Grün.md"}}}},
				Skipped: []Skipped{},
			},
		},
		"Loose files": {
			Sources: []Source{sourceOf("b.md", ""), sourceOf("a.md", "")},
			Opts:    Options{Name: "export"},
			Tree:    []string{"export < parent", "a < export", "b < export"},
			Report:  Report{Losses: []LossGroup{}, Skipped: []Skipped{}},
		},
		"Docmost export": {
			Sources: []Source{
				sourceOf("docmost-metadata.json", `{"source":"docmost","pages":{
					"Zeta.md":{"position":"a0"},
					"Alpha.md":{"position":"a1"},
					"Alpha/Second.md":{"position":"a1"},
					"Alpha/First.md":{"position":"a0"}
				}}`),
				sourceOf("Alpha.md", ""),
				sourceOf("Alpha/Extra.md", ""),
				sourceOf("Alpha/First.md", ""),
				sourceOf("Alpha/Second.md", ""),
				sourceOf("Beta.md", ""),
				sourceOf("Zeta.md", ""),
			},
			Opts:   Options{Name: "export"},
			Tree:   []string{"export < parent", "Zeta < export", "Alpha < export", "First < Alpha", "Second < Alpha", "Extra < Alpha", "Beta < export"},
			Report: Report{Losses: []LossGroup{}, Skipped: []Skipped{}},
		},
		"Docmost metadata of another shape": {
			Sources: []Source{sourceOf("docmost-metadata.json", `{"source":"docmost","pages":[]}`), sourceOf("b.md", ""), sourceOf("a.md", "")},
			Opts:    Options{Name: "export"},
			Tree:    []string{"export < parent", "a < export", "b < export"},
			Report:  Report{Losses: []LossGroup{}, Skipped: []Skipped{{Path: "docmost-metadata.json", Reason: SkipUnreferenced}}},
		},
		"Docmost metadata that cannot be read": {
			Sources: []Source{sourceOf("a.md", "A"), {Path: "docmost-metadata.json", open: func() (io.ReadCloser, error) { return nil, assert.AnError }}},
			Err:     assert.AnError,
		},
		"Pages with front matter tags": {
			Sources: []Source{sourceOf("a.md", "---\ntags: [ops, live]\n---\nA"), sourceOf("b.md", "B")},
			Opts:    Options{Name: "export"},
			Tree:    []string{"export < parent", "a < export", "b < export"},
			Tags:    map[string][]string{"a": {"ops", "live"}},
			Report:  Report{Losses: []LossGroup{}, Skipped: []Skipped{}},
		},
		"Pages with tags that are not kept": {
			Sources: []Source{sourceOf("a.md", "---\ntags: [ops, live, new]\n---\nA"), sourceOf("b.md", "---\ntags: [new]\n---\nB")},
			Opts:    Options{Name: "export", KeepTag: func(name string) bool { return name != "new" && name != "live" }},
			Tree:    []string{"export < parent", "a < export", "b < export"},
			Tags:    map[string][]string{"a": {"ops"}},
			Report: Report{
				Losses:  []LossGroup{{Kind: LossNewTag, Count: 3, Places: []Place{{Path: "a.md"}, {Path: "a.md"}, {Path: "b.md"}}}},
				Skipped: []Skipped{},
			},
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

			for _, d := range out.Documents {
				assert.Equal(t, c.Tags[d.DocumentName], out.Tags[d.ID], d.DocumentName)
			}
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
			Name:    "export",
			Root:    "export",
		},
		"One top folder": {
			Sources: []Source{{Path: "wiki/Home.md"}, {Path: "wiki/a/b.md"}, {Path: "wiki/README.md"}},
			Name:    "export",
			Root:    "export{a{b=wiki/a/b.md}, Home=wiki/Home.md, README=wiki/README.md}",
			Count:   5,
		},
		"Path with more folders than pages allowed": {
			Sources: []Source{{Path: strings.Repeat("a/", _maxPages+2) + "b.md"}},
			Name:    "export",
			Root:    "export",
			Count:   _maxPages + 1,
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
			Root:  "export{a=a/index.md{_index=a/_index.md, README=a/README.md}, b=b.md{c=b/c.md}, index=index.md}",
			Count: 7,
		},
		"Notion folders named without ids": {
			Sources: []Source{
				{Path: "Private & Shared/Wiki 42ff0fe7103880db883fe6f57f13f055.md"},
				{Path: "Private & Shared/Wiki/Runbooks 42ff0fe710388040b758f22f4df4201c.md"},
				{Path: "Private & Shared/Wiki/Runbooks/Failed 42ff0fe7103880b6afaae69bf91336ec.md"},
			},
			Name:  "export",
			Root:  "export{Wiki=Private & Shared/Wiki 42ff0fe7103880db883fe6f57f13f055.md{Runbooks=Private & Shared/Wiki/Runbooks 42ff0fe710388040b758f22f4df4201c.md{Failed 42ff0fe7103880b6afaae69bf91336ec=Private & Shared/Wiki/Runbooks/Failed 42ff0fe7103880b6afaae69bf91336ec.md}}}",
			Count: 4,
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

	assert.Equal(t, map[string]bool{"a/index.md": true}, claimed)
	assert.Equal(t, "root{a=a/index.md}", describe(root))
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

func Test_treeBuilder_folderOf(t *testing.T) {
	t.Parallel()

	root := &plannedPage{label: "root"}
	tb := &treeBuilder{folders: map[string]*plannedPage{"": root}}
	a := tb.folder("a")
	b := tb.folder("b")
	tb.folder("c").path = "c/index.md"

	cc := map[string]struct {
		Rel    string
		Result *plannedPage
	}{
		"Folder named after the file": {
			Rel:    "a.md",
			Result: a,
		},
		"Folder named without the Notion id": {
			Rel:    "b 42ff0fe7103880db883fe6f57f13f055.md",
			Result: b,
		},
		"Folder with a page already": {
			Rel: "c.md",
		},
		"Id too short to strip": {
			Rel: "b 42ff.md",
		},
		"Blank name without the id": {
			Rel: " 42ff0fe7103880db883fe6f57f13f055.md",
		},
		"No folder": {
			Rel: "d.md",
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Same(t, c.Result, tb.folderOf(c.Rel))
		})
	}
}

func Test_planner_createPage(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Page      *plannedPage
		Data      map[string][]byte
		Positions map[string]string
		Tree      []string
		Losses    []LossGroup
		Err       error
	}{
		"Docmost positions before names": {
			Page: &plannedPage{label: "export", children: []*plannedPage{
				{path: "a.md", label: "a"},
				{path: "c.md", label: "c"},
				{path: "b.md", label: "b"},
			}},
			Positions: map[string]string{"c.md": "a0", "b.md": "a1"},
			Tree:      []string{"export < parent", "c < export", "b < export", "a < export"},
		},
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
		"Blank name from content": {
			Page: &plannedPage{path: "a.md", label: "a"},
			Data: map[string][]byte{"a.md": []byte("# \u00a0\n\nx")},
			Tree: []string{"a < parent"},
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

			pl := &planner{opts: Options{OrganizationID: "org", UserID: "user"}, data: c.Data, positions: c.Positions, report: newReport(nil)}

			err := pl.createPage(c.Page, null.Value[xid.ID]{})
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			docs := make([]document.Document, 0, len(pl.pages))
			for _, p := range pl.pages {
				assert.Equal(t, document.DefaultIcon, p.doc.Icon)
				docs = append(docs, p.doc)
			}

			assert.Equal(t, c.Tree, tree(docs, null.Value[xid.ID]{}))
			assert.Equal(t, append([]LossGroup{}, c.Losses...), pl.report.Losses)
		})
	}
}

func Test_comparePages(t *testing.T) {
	t.Parallel()

	positions := map[string]string{"a0.md": "a0", "a1.md": "a1", "other-a1.md": "a1"}

	cc := map[string]struct {
		A      *plannedPage
		B      *plannedPage
		Result int
	}{
		"Both listed": {
			A:      &plannedPage{path: "a1.md", label: "a"},
			B:      &plannedPage{path: "a0.md", label: "b"},
			Result: 1,
		},
		"Same position": {
			A:      &plannedPage{path: "other-a1.md", label: "b"},
			B:      &plannedPage{path: "a1.md", label: "a"},
			Result: 1,
		},
		"Only the first listed": {
			A:      &plannedPage{path: "a1.md", label: "z"},
			B:      &plannedPage{path: "x.md", label: "a"},
			Result: -1,
		},
		"Only the second listed": {
			A:      &plannedPage{label: "a"},
			B:      &plannedPage{path: "a0.md", label: "z"},
			Result: 1,
		},
		"Neither listed": {
			A:      &plannedPage{path: "x.md", label: "page 2"},
			B:      &plannedPage{label: "page 10"},
			Result: -1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, comparePages(c.A, c.B, positions))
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
