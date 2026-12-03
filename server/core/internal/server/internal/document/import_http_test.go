package document

import (
	"archive/zip"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/guregu/null/v5"
	documentCore "github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/file"
	"github.com/oxynote/oxynote/server/core/internal/document/markdown"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/httpserver"
	"github.com/oxynote/oxynote/server/core/pkg/sqlutil"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// _png is the smallest file storage reads as a PNG image.
const _png = "\x89PNG\r\n\x1a\n"

func Test_Handler_ImportDocuments(t *testing.T) {
	docs := map[string]string{
		"docs/a.md":     "# Alpha\n\n![logo](logo.png)\n\n| x |\n|---|",
		"docs/logo.png": _png,
	}

	cc := map[string]struct {
		NoSession   bool
		TempDir     string
		Body        string
		ContentType string
		SlugErr     error
		CheckErr    error
		BeginErr    error
		RespCode    int
		RespJSON    string
		Checks      int
		Inserted    int
		Uploads     int
		TreeCbs     int
	}{
		"No session in context": {
			NoSession: true,
			RespCode:  http.StatusUnauthorized,
		},
		"Temp directory that cannot be written": {
			TempDir:  "/nonexistent",
			RespCode: http.StatusInternalServerError,
		},
		"Body that is not a form": {
			Body:        "x",
			ContentType: "text/plain",
			RespCode:    http.StatusBadRequest,
		},
		"Error returned by DB.FetchOrganizationSlug": {
			SlugErr:  assert.AnError,
			RespCode: http.StatusInternalServerError,
		},
		"Import with no Markdown": {
			Body:     "png",
			RespCode: http.StatusBadRequest,
			RespJSON: `{"code":"import.no_markdown","message":"the import holds no Markdown file"}`,
		},
		"Error returned by ContentChecker.CheckDocuments": {
			CheckErr: assert.AnError,
			RespCode: http.StatusInternalServerError,
			Checks:   1,
		},
		"Error returned by DB.BeginTx": {
			BeginErr: assert.AnError,
			RespCode: http.StatusInternalServerError,
			Checks:   1,
		},
		"Successful import": {
			RespCode: http.StatusCreated,
			Checks:   1,
			Inserted: 2,
			Uploads:  1,
			TreeCbs:  1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			// the temp directory comes from the environment, which a
			// parallel test cannot change.
			if c.TempDir != "" {
				t.Setenv("TMPDIR", c.TempDir)
			} else {
				t.Parallel()
			}

			tx := importAwareTx()
			db := &DBMock{
				BeginTxFunc: testutil.StubBeginTx[sqlutil.Tx](tx, c.BeginErr),
				FetchOrganizationSlugFunc: func(context.Context, string) (string, error) {
					return "acme", c.SlugErr
				},
			}

			hdl, cnt := newTestHandler(db, &fakePublisher{})
			checker := &ContentCheckerMock{CheckDocumentsFunc: func(context.Context, []documentCore.RootBlock) error {
				return c.CheckErr
			}}
			hdl.checker, hdl.appURL, hdl.publicURL = checker, "https://app.test", "https://api.test"

			body, contentType := multipartBody(t, nil, docs)

			switch {
			case c.ContentType != "":
				body, contentType = c.Body, c.ContentType
			case c.Body != "":
				body, contentType = multipartBody(t, nil, map[string]string{"a.png": _png})
			}

			req := newRequest(http.MethodPost, body, c.NoSession, true, true)
			req.URL.Path = "/api/documents/import"
			req.Header.Set("Content-Type", contentType)

			rec := httptest.NewRecorder()
			hdl.ImportDocuments(rec, req)

			assert.Equal(t, c.RespCode, rec.Code)

			if c.RespJSON != "" {
				assert.JSONEq(t, c.RespJSON, rec.Body.String())
			}

			assert.Len(t, checker.CheckDocumentsCalls(), c.Checks)
			assert.Len(t, tx.InsertDocumentCalls(), c.Inserted)
			assert.Len(t, hdl.storer.(*StorerMock).UploadCalls(), c.Uploads)
			assert.Equal(t, c.TreeCbs, cnt.tree)

			if c.RespCode != http.StatusCreated {
				return
			}

			var resp struct {
				DocumentID xid.ID               `json:"documentId"`
				Pages      int                  `json:"pages"`
				Losses     []markdown.LossGroup `json:"losses"`
				Skipped    []markdown.Skipped   `json:"skipped"`
			}

			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
			assert.Equal(t, tx.InsertDocumentCalls()[0].Doc.ID, resp.DocumentID)
			assert.Equal(t, "/api/documents/"+resp.DocumentID.String(), rec.Header().Get("Location"))
			assert.Equal(t, 2, resp.Pages)
			assert.Equal(t, []markdown.LossGroup{{Kind: markdown.LossTableAsCode, Count: 1, Places: []markdown.Place{{Path: "docs/a.md", Line: 5}}}}, resp.Losses)
			assert.Empty(t, resp.Skipped)
			assert.Len(t, checker.CheckDocumentsCalls()[0].Docs, 2)
		})
	}
}

func Test_Handler_insertDocumentsTx(t *testing.T) {
	parentID := xid.New()
	docs := []documentCore.Document{
		{ID: xid.New(), BranchID: xid.New(), ParentID: null.ValueFrom(parentID)},
		{ID: xid.New(), BranchID: xid.New()},
	}

	cc := map[string]struct {
		Tx                  *TxMock
		BeginErr            error
		Err                 error
		CheckDocumentExists int
		InsertDocument      int
		UpdateDocumentTree  int
		Committed           int
		RolledBack          int
	}{
		"Error returned by DB.BeginTx": {
			Tx:       &TxMock{},
			BeginErr: assert.AnError,
			Err:      assert.AnError,
		},
		"Parent document does not exist": {
			Tx: &TxMock{CheckDocumentExistsFunc: func(context.Context, xid.ID, string) error {
				return errutil.ErrNotFound
			}},
			Err:                 errutil.ErrNotFound,
			CheckDocumentExists: 1,
			RolledBack:          1,
		},
		"Error returned by Tx.InsertDocument": {
			Tx: &TxMock{InsertDocumentFunc: func(context.Context, documentCore.Document) error {
				return assert.AnError
			}},
			Err:                 assert.AnError,
			CheckDocumentExists: 1,
			InsertDocument:      1,
			RolledBack:          1,
		},
		"Error returned by Tx.FetchDocumentTreeByDocumentParentID": {
			Tx: &TxMock{FetchDocumentTreeByDocumentParentIDFunc: func(context.Context, null.Value[xid.ID], string) (documentCore.Summaries, error) {
				return nil, assert.AnError
			}},
			Err:                 assert.AnError,
			CheckDocumentExists: 1,
			InsertDocument:      2,
			RolledBack:          1,
		},
		"Error returned by Tx.UpdateDocumentTree": {
			Tx: func() *TxMock {
				tx := importAwareTx()
				tx.UpdateDocumentTreeFunc = func(context.Context, documentCore.Summaries, string) error { return assert.AnError }

				return tx
			}(),
			Err:                 assert.AnError,
			CheckDocumentExists: 1,
			InsertDocument:      2,
			UpdateDocumentTree:  1,
			RolledBack:          1,
		},
		"Error returned by Tx.Commit": {
			Tx: func() *TxMock {
				tx := importAwareTx()
				tx.CommitFunc = func() error { return assert.AnError }

				return tx
			}(),
			Err:                 assert.AnError,
			CheckDocumentExists: 1,
			InsertDocument:      2,
			UpdateDocumentTree:  1,
			Committed:           1,
			RolledBack:          1,
		},
		"Successful insert": {
			Tx:                  importAwareTx(),
			CheckDocumentExists: 1,
			InsertDocument:      2,
			UpdateDocumentTree:  1,
			Committed:           1,
			RolledBack:          1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := &DBMock{BeginTxFunc: testutil.StubBeginTx[sqlutil.Tx](c.Tx, c.BeginErr)}
			hdl, _ := newTestHandler(db, &fakePublisher{})

			err := hdl.insertDocumentsTx(context.Background(), docs, testSession())
			testutil.AssertEqualError(t, c.Err, err)

			assert.Len(t, c.Tx.CheckDocumentExistsCalls(), c.CheckDocumentExists)
			assert.Len(t, c.Tx.InsertDocumentCalls(), c.InsertDocument)
			assert.Len(t, c.Tx.UpdateDocumentTreeCalls(), c.UpdateDocumentTree)
			assert.Len(t, c.Tx.CommitCalls(), c.Committed)
			assert.Len(t, c.Tx.RollbackCalls(), c.RolledBack)

			if err != nil {
				return
			}

			assert.Equal(t, parentID, c.Tx.CheckDocumentExistsCalls()[0].ID)
			assert.Len(t, c.Tx.InsertDocumentActivityEntriesCalls(), 2)
		})
	}
}

func Test_Handler_storeImportFiles(t *testing.T) {
	cc := map[string]struct {
		Unread    bool
		Canceled  bool
		InsertErr error
		UploadErr error
		DeleteErr error
		Inserts   int
		Uploads   int
		Deletes   int
		Skipped   []markdown.Skipped
	}{
		"Store time up": {
			Canceled: true,
			Skipped:  []markdown.Skipped{{Path: "img/a.png", Reason: markdown.SkipNotStored}},
		},
		"File that cannot be read": {
			Unread:  true,
			Skipped: []markdown.Skipped{{Path: "img/a.png", Reason: markdown.SkipNotStored}},
		},
		"Error returned by DB.InsertDocumentFile": {
			InsertErr: assert.AnError,
			Inserts:   1,
			Skipped:   []markdown.Skipped{{Path: "img/a.png", Reason: markdown.SkipNotStored}},
		},
		"Error returned by Storer.Upload": {
			UploadErr: assert.AnError,
			Inserts:   1,
			Uploads:   1,
			Deletes:   1,
			Skipped:   []markdown.Skipped{{Path: "img/a.png", Reason: markdown.SkipNotStored}},
		},
		"Error returned by DB.DeleteDocumentFile": {
			UploadErr: assert.AnError,
			DeleteErr: assert.AnError,
			Inserts:   1,
			Uploads:   1,
			Deletes:   1,
			Skipped:   []markdown.Skipped{{Path: "img/a.png", Reason: markdown.SkipNotStored}},
		},
		"Stored file": {
			Inserts: 1,
			Uploads: 1,
			Skipped: []markdown.Skipped{},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := &DBMock{
				InsertDocumentFileFunc: func(context.Context, file.File) error { return c.InsertErr },
				DeleteDocumentFileFunc: func(context.Context, string) error { return c.DeleteErr },
			}
			storer := &StorerMock{UploadFunc: func(context.Context, string, string, []byte, string) error { return c.UploadErr }}

			hdl, _ := newTestHandler(db, &fakePublisher{})
			hdl.storer = storer

			spool, err := os.CreateTemp(t.TempDir(), "spool")
			require.NoError(t, err)

			t.Cleanup(func() { assert.NoError(t, spool.Close()) })

			_, err = spool.WriteString(_png)
			require.NoError(t, err)

			var source markdown.Spool = spool
			if c.Unread {
				source = failingSpool{File: spool}
			}

			upload, err := markdown.ReadUpload(source, []markdown.Part{{Path: "img/a.png", Size: 8}})
			require.NoError(t, err)

			f := markdown.File{
				Path:   "img/a.png",
				Row:    file.NewFile("a", file.LocationDocument, "organizations/org1/documents/d/files/a", xid.New(), "org1", "a.png", 8, "image/png"),
				Source: upload.Sources[0],
			}

			report := markdown.Report{Skipped: []markdown.Skipped{}}

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			if c.Canceled {
				cancel()
			}

			hdl.storeImportFiles(ctx, []markdown.File{f}, &report)

			assert.Len(t, db.InsertDocumentFileCalls(), c.Inserts)
			assert.Len(t, storer.UploadCalls(), c.Uploads)
			assert.Len(t, db.DeleteDocumentFileCalls(), c.Deletes)
			assert.Equal(t, c.Skipped, report.Skipped)

			if c.Uploads > 0 {
				call := storer.UploadCalls()[0]
				assert.Equal(t, "organizations/org1/documents/d/files/", call.Folder)
				assert.Equal(t, "a", call.ID)
				assert.Equal(t, "image/png", call.ContentType)
				assert.Equal(t, []byte(_png), call.Data)
			}
		})
	}
}

func Test_readImport(t *testing.T) {
	t.Parallel()

	parentID := xid.New()

	cc := map[string]struct {
		Fields      map[string]string
		Files       map[string]string
		Raw         string
		ContentType string
		ClosedSpool bool
		Parent      null.Value[xid.ID]
		Name        string
		Sources     []string
		Skipped     []markdown.Skipped
		Err         error
	}{
		"Not a form": {
			Raw:         "x",
			ContentType: "text/plain",
			Err:         httpserver.ErrInvalidForm,
		},
		"Broken form": {
			Raw: "--b\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a.md\"\r\n\r\nno end",
			Err: httpserver.ErrInvalidForm,
		},
		"Broken part header": {
			Raw: "--b\r\nno colon\r\n\r\nx\r\n--b--\r\n",
			Err: httpserver.ErrInvalidForm,
		},
		"Broken parent id": {
			Raw: "--b\r\nContent-Disposition: form-data; name=\"parentId\"\r\n\r\nno end",
			Err: httpserver.ErrInvalidForm,
		},
		"Broken name": {
			Raw: "--b\r\nContent-Disposition: form-data; name=\"name\"\r\n\r\nno end",
			Err: httpserver.ErrInvalidForm,
		},
		"Broken file header": {
			Raw: "--b\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a\r\n\r\nx\r\n--b--\r\n",
			Err: httpserver.ErrInvalidForm,
		},
		"Spool that cannot be written": {
			Files:       map[string]string{"a.md": "a"},
			ClosedSpool: true,
			Err:         assert.AnError,
		},
		"Invalid parent id": {
			Fields: map[string]string{"parentId": "x"},
			Err:    httpserver.ErrInvalidForm,
		},
		"Files with paths under a parent": {
			Fields:  map[string]string{"parentId": parentID.String(), "name": " Team docs ", "other": "x"},
			Files:   map[string]string{"docs/a.md": "a", "docs/.DS_Store": "x", "docs/b.md": "bb"},
			Parent:  null.ValueFrom(parentID),
			Name:    "Team docs",
			Sources: []string{"docs/a.md 1", "docs/b.md 2"},
			Skipped: []markdown.Skipped{{Path: "docs/.DS_Store", Reason: markdown.SkipHidden}},
		},
		"Zip archive": {
			Files:   map[string]string{"My Wiki.zip": string(zipBytes(t, map[string]string{"wiki/Home.md": "# Home"}))},
			Sources: []string{"wiki/Home.md 6"},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			body, contentType := multipartBody(t, c.Fields, c.Files)
			if c.Raw != "" {
				body, contentType = c.Raw, cmp.Or(c.ContentType, "multipart/form-data; boundary=b")
			}

			req := httptest.NewRequest(http.MethodPost, "http://test.com/", strings.NewReader(body))
			req.Header.Set("Content-Type", contentType)

			spool, err := os.CreateTemp(t.TempDir(), "spool")
			require.NoError(t, err)

			if c.ClosedSpool {
				require.NoError(t, spool.Close())
			} else {
				t.Cleanup(func() { assert.NoError(t, spool.Close()) })
			}

			got, err := readImport(httptest.NewRecorder(), req, spool)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			var sources []string
			for _, s := range got.upload.Sources {
				sources = append(sources, fmt.Sprintf("%s %d", s.Path, s.Size))
			}

			assert.Equal(t, c.Parent, got.parentID)
			assert.Equal(t, c.Name, got.name)
			assert.Equal(t, c.Sources, sources)
			assert.Equal(t, c.Skipped, got.upload.Skipped)
		})
	}
}

func Test_uploadError(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Err    error
		Result error
	}{
		"Upload over the limit": {
			Err:    &http.MaxBytesError{Limit: 1},
			Result: markdown.ErrTooLarge,
		},
		"Spool that cannot be written": {
			Err:    &fs.PathError{Op: "write", Path: "spool", Err: assert.AnError},
			Result: fmt.Errorf("writing import spool: %w", &fs.PathError{Op: "write", Path: "spool", Err: assert.AnError}),
		},
		"Broken form": {
			Err:    io.ErrUnexpectedEOF,
			Result: httpserver.ErrInvalidForm,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, uploadError(c.Err))
		})
	}
}

// importAwareTx builds a Tx mock whose top level holds the first inserted
// document, so the sort-index swap can find it.
func importAwareTx() *TxMock {
	tx := &TxMock{}
	tx.FetchDocumentTreeByDocumentParentIDFunc = func(context.Context, null.Value[xid.ID], string) (documentCore.Summaries, error) {
		return documentCore.Summaries{{ID: tx.InsertDocumentCalls()[0].Doc.ID}}, nil
	}

	return tx
}

// multipartBody returns a multipart form of fields and files, each file
// sent in path order with its path as its file name, and the form's
// content type.
func multipartBody(t *testing.T, fields, files map[string]string) (string, string) {
	t.Helper()

	var buf bytes.Buffer

	w := multipart.NewWriter(&buf)

	for name, value := range fields {
		require.NoError(t, w.WriteField(name, value))
	}

	for _, p := range slices.Sorted(maps.Keys(files)) {
		part, err := w.CreateFormFile("file", p)
		require.NoError(t, err)

		_, err = part.Write([]byte(files[p]))
		require.NoError(t, err)
	}

	require.NoError(t, w.Close())

	return buf.String(), w.FormDataContentType()
}

// zipBytes returns a zip archive of files.
func zipBytes(t *testing.T, files map[string]string) []byte {
	t.Helper()

	var buf bytes.Buffer

	w := zip.NewWriter(&buf)

	for name, content := range files {
		f, err := w.Create(name)
		require.NoError(t, err)

		_, err = f.Write([]byte(content))
		require.NoError(t, err)
	}

	require.NoError(t, w.Close())

	return buf.Bytes()
}

// testSession returns the session the import tests act in.
func testSession() auth.Session {
	return auth.Session{UserID: "u1", ActiveOrganizationID: "org1"}
}

// failingSpool is a spool file whose reads all fail.
type failingSpool struct {
	*os.File
}

// ReadAt returns assert.AnError.
func (failingSpool) ReadAt([]byte, int64) (int, error) {
	return 0, assert.AnError
}
