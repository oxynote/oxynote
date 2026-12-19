package manager

import (
	"context"
	"fmt"
	"os"
	"slices"
	"testing"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	"github.com/oxynote/oxynote/server/core/internal/document/file"
	"github.com/oxynote/oxynote/server/core/internal/document/markdown"
	"github.com/oxynote/oxynote/server/core/internal/tag"
	"github.com/oxynote/oxynote/server/core/pkg/sqlutil"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// _png is the smallest file storage reads as a PNG image.
const _png = "\x89PNG\r\n\x1a\n"

func Test_Manager_ImportDocuments(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Files    map[string]string
		Manager  bool
		CheckErr error
		Pages    int
		Uploads  int
		Losses   []markdown.LossGroup
		Changes  []string
		Err      error
	}{
		"Error returned by ContentChecker.CheckDocuments": {
			Files:    map[string]string{"a.md": "# A"},
			CheckErr: assert.AnError,
			Err:      assert.AnError,
		},
		"Successful import": {
			Files:   map[string]string{"a.md": "![logo](logo.png)", "logo.png": _png},
			Pages:   2,
			Uploads: 1,
			Losses:  []markdown.LossGroup{},
			Changes: []string{"tree org1"},
		},
		"Successful import with tags": {
			Files:   map[string]string{"a.md": "---\ntags: [ops]\n---\nA"},
			Manager: true,
			Pages:   2,
			Losses:  []markdown.LossGroup{},
			Changes: []string{"tree org1", "tags org1"},
		},
		"Successful import by a member who manages no tags": {
			Files:   map[string]string{"a.md": "---\ntags: [ops]\n---\nA"},
			Pages:   2,
			Losses:  []markdown.LossGroup{{Kind: markdown.LossNewTag, Count: 1, Places: []markdown.Place{{Path: "a.md"}}}},
			Changes: []string{"tree org1", "tags org1"},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			tx := &TxMock{
				CanManageResourceFunc: func(context.Context, access.Resource, string, string) (bool, error) { return c.Manager, nil },
			}
			stubAccess(tx, access.RoleEditor)

			m, changes := newTestManager(&DBMock{BeginTxFunc: testutil.StubBeginTx[sqlutil.Tx](tx, nil)})
			m.checker = &ContentCheckerMock{CheckDocumentsFunc: func(context.Context, []document.RootBlock) error { return c.CheckErr }}

			// the import outlives the request that read the upload.
			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			imp, err := m.ImportDocuments(ctx, _actor, "org1", ImportInput{Upload: testUpload(t, c.Files)})
			testutil.AssertEqualError(t, c.Err, err)

			assert.Len(t, imp.Documents, c.Pages)
			assert.Len(t, tx.InsertDocumentCalls(), c.Pages)
			assert.Len(t, m.storer.(*StorerMock).UploadCalls(), c.Uploads)
			assert.Empty(t, imp.Report.Skipped)
			assert.Equal(t, c.Losses, imp.Report.Losses)
			assert.Equal(t, c.Changes, *changes)
		})
	}
}

func Test_Manager_createImport(t *testing.T) {
	t.Parallel()

	parentID := xid.New()

	cc := map[string]struct {
		Files    map[string]string
		SlugErr  error
		CheckErr error
		BeginErr error
		Checks   int
		Commits  int
		Err      error
	}{
		"Error returned by DB.FetchOrganizationSlug": {
			Files:   map[string]string{"a.md": "# A"},
			SlugErr: assert.AnError,
			Err:     assert.AnError,
		},
		"Upload with no Markdown": {
			Files: map[string]string{"a.png": _png},
			Err:   markdown.ErrNoMarkdown,
		},
		"Error returned by ContentChecker.CheckDocuments": {
			Files:    map[string]string{"a.md": "# A"},
			CheckErr: assert.AnError,
			Checks:   1,
			Err:      assert.AnError,
		},
		"Error returned by DB.BeginTx": {
			Files:    map[string]string{"a.md": "# A"},
			BeginErr: assert.AnError,
			Checks:   1,
			Err:      assert.AnError,
		},
		"Successful create": {
			Files:   map[string]string{"a.md": "# A\n\n[b](b.md)\n\n![logo](logo.png)", "b.md": "# B", "logo.png": _png},
			Checks:  1,
			Commits: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			tx := &TxMock{}
			stubAccess(tx, access.RoleEditor)

			m, _ := newTestManager(&DBMock{
				BeginTxFunc:               testutil.StubBeginTx[sqlutil.Tx](tx, c.BeginErr),
				FetchOrganizationSlugFunc: func(context.Context, string) (string, error) { return "acme", c.SlugErr },
			})
			checker := &ContentCheckerMock{CheckDocumentsFunc: func(context.Context, []document.RootBlock) error { return c.CheckErr }}
			m.checker = checker

			imp, err := m.createImport(t.Context(), _actor, "org1", ImportInput{
				ParentID: null.ValueFrom(parentID),
				Name:     "Wiki",
				Upload:   testUpload(t, c.Files),
			})
			testutil.AssertEqualError(t, c.Err, err)

			assert.Len(t, checker.CheckDocumentsCalls(), c.Checks)
			assert.Len(t, tx.CommitCalls(), c.Commits)

			if err != nil {
				assert.Equal(t, markdown.Import{}, imp)

				return
			}

			root := imp.Documents[0]
			assert.Equal(t, "Wiki", root.DocumentName)
			assert.Equal(t, null.ValueFrom(parentID), root.ParentID)
			assert.Equal(t, "org1", root.OrganizationID)
			assert.Equal(t, null.StringFrom("u1"), root.CreatedBy)
			assert.Len(t, checker.CheckDocumentsCalls()[0].Docs, len(imp.Documents))

			// the links of the content start with the configured addresses.
			content, err := imp.Documents[1].Content.Value()
			require.NoError(t, err)
			assert.Contains(t, fmt.Sprintf("%s", content), "https://app.test/")
			assert.Contains(t, fmt.Sprintf("%s", content), "acme")
			assert.Contains(t, fmt.Sprintf("%s", content), "https://api.test/")
		})
	}
}

func Test_Manager_insertImport(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Tx       *TxMock
		BeginErr error
		Role     access.Role
		Tagged   bool
		Inserts  int
		Moves    int
		Commits  int
		Err      error
	}{
		"Error returned by DB.BeginTx": {
			Tx:       &TxMock{},
			BeginErr: assert.AnError,
			Err:      assert.AnError,
		},
		"Parent the member cannot edit": {
			Tx:   &TxMock{},
			Role: access.RoleViewer,
			Err:  access.ErrInsufficientRole,
		},
		"Error returned by Tx.InsertDocument": {
			Tx:      &TxMock{InsertDocumentFunc: func(context.Context, document.Document) error { return assert.AnError }},
			Role:    access.RoleEditor,
			Inserts: 1,
			Err:     assert.AnError,
		},
		"Error returned by Tx.FetchTagTree": {
			Tx: &TxMock{FetchTagTreeFunc: func(context.Context, string, string) (tag.Summaries, error) {
				return nil, assert.AnError
			}},
			Role:    access.RoleEditor,
			Tagged:  true,
			Inserts: 2,
			Err:     assert.AnError,
		},
		"Error returned by Tx.MoveDocumentToTop": {
			Tx:      &TxMock{MoveDocumentToTopFunc: func(context.Context, xid.ID, null.Value[xid.ID], string) error { return assert.AnError }},
			Role:    access.RoleEditor,
			Inserts: 2,
			Moves:   1,
			Err:     assert.AnError,
		},
		"Error returned by Tx.Commit": {
			Tx:      &TxMock{CommitFunc: func() error { return assert.AnError }},
			Role:    access.RoleEditor,
			Inserts: 2,
			Moves:   1,
			Commits: 1,
			Err:     assert.AnError,
		},
		"Successful insert": {
			Tx:      &TxMock{},
			Role:    access.RoleEditor,
			Inserts: 2,
			Moves:   1,
			Commits: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			stubAccess(c.Tx, c.Role)

			root := testDocument(null.ValueFrom(xid.New()))
			imp := markdown.Import{Documents: []document.Document{root, testDocument(null.ValueFrom(root.ID))}}

			if c.Tagged {
				imp.Tags = []markdown.PageTag{{Document: root, Name: "ops"}}
			}

			m, _ := newTestManager(&DBMock{BeginTxFunc: testutil.StubBeginTx[sqlutil.Tx](c.Tx, c.BeginErr)})

			err := m.insertImport(t.Context(), _actor, &imp)
			testutil.AssertEqualError(t, c.Err, err)

			require.Len(t, c.Tx.InsertDocumentCalls(), c.Inserts)

			// a parent goes in before its children.
			for i, call := range c.Tx.InsertDocumentCalls() {
				assert.Equal(t, imp.Documents[i], call.Doc)
			}

			require.Len(t, c.Tx.MoveDocumentToTopCalls(), c.Moves)

			for _, call := range c.Tx.MoveDocumentToTopCalls() {
				assert.Equal(t, root.ID, call.ID)
				assert.Equal(t, root.ParentID, call.ParentID)
				assert.Equal(t, "org1", call.OrganizationID)
			}

			assert.Len(t, c.Tx.CommitCalls(), c.Commits)

			if c.BeginErr == nil {
				assert.Len(t, c.Tx.LockOrganizationCalls(), 1)
				assert.Equal(t, root.ParentID.V, c.Tx.FetchDocumentRulesCalls()[0].DocumentID)
				assert.Len(t, c.Tx.RollbackCalls(), 1)
			}
		})
	}
}

func Test_assignTags(t *testing.T) {
	t.Parallel()

	ops := tag.Summary{ID: xid.New(), TagName: "Ops", Color: "red"}
	docs := []document.Document{testDocument(null.Value[xid.ID]{}), testDocument(null.Value[xid.ID]{})}

	// pageTag names a tag on the page at index i.
	pageTag := func(i int, name string) markdown.PageTag {
		return markdown.PageTag{Document: docs[i], Path: fmt.Sprintf("%d.md", i), Name: name}
	}

	cc := map[string]struct {
		Tags        []markdown.PageTag
		Manager     bool
		ResourceErr error
		FetchErr    error
		InsertErr   error
		AssignErr   error
		Created     []string
		// Assigned lists "<page index> <tag name>" for each assignment.
		Assigned []string
		Losses   []markdown.LossGroup
		Err      error
	}{
		"No tags": {
			// nothing is read for an import without tags.
			ResourceErr: assert.AnError,
		},
		"Error returned by Tx.CanManageResource": {
			Tags:        []markdown.PageTag{pageTag(0, "ops")},
			ResourceErr: assert.AnError,
			Err:         assert.AnError,
		},
		"Error returned by Tx.FetchTagTree": {
			Tags:     []markdown.PageTag{pageTag(0, "ops")},
			FetchErr: assert.AnError,
			Err:      assert.AnError,
		},
		"Name that cannot be a tag": {
			Tags:    []markdown.PageTag{pageTag(0, " ")},
			Manager: true,
			Err:     tag.ErrInvalidTagName,
		},
		"Error returned by Tx.InsertTag": {
			Tags:      []markdown.PageTag{pageTag(0, "new")},
			Manager:   true,
			InsertErr: assert.AnError,
			Created:   []string{"new"},
			Err:       assert.AnError,
		},
		"Error returned by Tx.AssignBranchTag": {
			Tags:      []markdown.PageTag{pageTag(0, "ops")},
			AssignErr: assert.AnError,
			Assigned:  []string{"0 Ops"},
			Err:       assert.AnError,
		},
		"Tag that differs only in case is reused": {
			Tags:     []markdown.PageTag{pageTag(0, "OPS")},
			Manager:  true,
			Assigned: []string{"0 Ops"},
		},
		"Missing tag is created once for two pages": {
			Tags:     []markdown.PageTag{pageTag(0, "runbook"), pageTag(0, "ops"), pageTag(1, "Runbook")},
			Manager:  true,
			Created:  []string{"runbook"},
			Assigned: []string{"0 runbook", "0 Ops", "1 runbook"},
		},
		"Missing tag is a loss for a member who manages no tags": {
			Tags:     []markdown.PageTag{pageTag(0, "new"), pageTag(0, "ops"), pageTag(1, "new")},
			Assigned: []string{"0 Ops"},
			Losses:   []markdown.LossGroup{{Kind: markdown.LossNewTag, Count: 2, Places: []markdown.Place{{Path: "0.md"}, {Path: "1.md"}}}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			tx := &TxMock{
				CanManageResourceFunc: func(_ context.Context, resource access.Resource, userID, organizationID string) (bool, error) {
					assert.Equal(t, access.ResourceTags, resource)
					assert.Equal(t, "u1", userID)
					assert.Equal(t, "org1", organizationID)

					return c.Manager, c.ResourceErr
				},
				FetchTagTreeFunc: func(_ context.Context, organizationID, userID string) (tag.Summaries, error) {
					assert.Equal(t, "org1", organizationID)
					assert.Equal(t, "u1", userID)

					return tag.Summaries{ops}, c.FetchErr
				},
				InsertTagFunc:       func(context.Context, tag.Tag) error { return c.InsertErr },
				AssignBranchTagFunc: func(context.Context, activity.Actor, document.Document, xid.ID) error { return c.AssignErr },
			}
			stubAccess(tx, access.RoleEditor)

			imp := markdown.Import{Documents: docs, Tags: c.Tags}

			err := assignTags(t.Context(), tx, _actor, "org1", &imp)
			testutil.AssertEqualError(t, c.Err, err)

			names := map[xid.ID]string{ops.ID: ops.TagName}

			var created []string

			for _, call := range tx.InsertTagCalls() {
				names[call.T.ID] = call.T.TagName
				created = append(created, call.T.TagName)
				assert.Equal(t, "org1", call.T.OrganizationID)
				assert.True(t, tag.ValidColor(call.T.Color))
			}

			assert.Equal(t, c.Created, created)

			var assigned []string

			for _, call := range tx.AssignBranchTagCalls() {
				i := slices.IndexFunc(docs, func(d document.Document) bool { return d.ID == call.Doc.ID })
				require.NotEqual(t, -1, i)
				assert.Equal(t, docs[i], call.Doc)
				assert.Equal(t, _actor, call.Actor)

				assigned = append(assigned, fmt.Sprintf("%d %s", i, names[call.TagID]))
			}

			assert.Equal(t, c.Assigned, assigned)
			assert.Equal(t, c.Losses, imp.Report.Losses)
		})
	}
}

func Test_Manager_storeFiles(t *testing.T) {
	t.Parallel()

	row := file.NewFile("a", file.LocationDocument, "organizations/org1/documents/d/files/a", xid.New(), "org1", "a.png", 8, "image/png")
	skip := markdown.Skipped{Path: "img/a.png", Reason: markdown.SkipNotStored}

	// one failure does not stop the next file.
	notStored := []markdown.Skipped{skip, skip}

	cc := map[string]struct {
		CancelledContext bool
		Unread           bool
		InsertErr        error
		UploadErr        error
		Inserts          int
		Uploads          int
		Skipped          []markdown.Skipped
	}{
		"Store time up": {
			CancelledContext: true,
			Skipped:          notStored,
		},
		"File that cannot be read": {
			Unread:  true,
			Skipped: notStored,
		},
		"Error returned by DB.InsertDocumentFile": {
			InsertErr: assert.AnError,
			Inserts:   2,
			Skipped:   notStored,
		},
		"Error returned by Storer.Upload": {
			UploadErr: assert.AnError,
			Inserts:   2,
			Uploads:   2,
			Skipped:   notStored,
		},
		"Stored file": {
			Inserts: 2,
			Uploads: 2,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := &DBMock{InsertDocumentFileFunc: func(context.Context, file.File) error { return c.InsertErr }}
			storer := &StorerMock{UploadFunc: func(context.Context, string, string, []byte, string) error { return c.UploadErr }}

			m, _ := newTestManager(db)
			m.storer = storer

			spool := testSpool(t, _png)

			var source markdown.Spool = spool
			if c.Unread {
				source = failingSpool{File: spool}
			}

			upload, err := markdown.ReadUpload(source, []markdown.Part{{Path: "img/a.png", Size: int64(len(_png))}})
			require.NoError(t, err)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if c.CancelledContext {
				cancel()
			}

			var report markdown.Report

			f := markdown.File{Path: "img/a.png", Row: row, Source: upload.Sources[0]}

			m.storeFiles(ctx, []markdown.File{f, f}, &report)

			assert.Equal(t, c.Skipped, report.Skipped)
			require.Len(t, db.InsertDocumentFileCalls(), c.Inserts)

			for _, call := range db.InsertDocumentFileCalls() {
				assert.Equal(t, row, call.F)
			}

			require.Len(t, storer.UploadCalls(), c.Uploads)

			for _, call := range storer.UploadCalls() {
				assert.Equal(t, "organizations/org1/documents/d/files/", call.Folder)
				assert.Equal(t, "a", call.ID)
				assert.Equal(t, "image/png", call.ContentType)
				assert.Equal(t, []byte(_png), call.Data)
			}
		})
	}
}

// testSpool returns a spool file that holds content.
func testSpool(t *testing.T, content string) *os.File {
	t.Helper()

	spool, err := os.CreateTemp(t.TempDir(), "spool")
	require.NoError(t, err)

	t.Cleanup(func() { assert.NoError(t, spool.Close()) })

	_, err = spool.WriteString(content)
	require.NoError(t, err)

	return spool
}

// testUpload returns an upload of files, keyed by path.
func testUpload(t *testing.T, files map[string]string) markdown.Upload {
	t.Helper()

	var content string

	parts := make([]markdown.Part, 0, len(files))

	for p, data := range files {
		parts = append(parts, markdown.Part{Path: p, Offset: int64(len(content)), Size: int64(len(data))})
		content += data
	}

	upload, err := markdown.ReadUpload(testSpool(t, content), parts)
	require.NoError(t, err)

	return upload
}

// failingSpool is a spool file whose reads all fail.
type failingSpool struct {
	*os.File
}

// ReadAt returns assert.AnError.
func (failingSpool) ReadAt([]byte, int64) (int, error) {
	return 0, assert.AnError
}
