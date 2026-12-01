package document

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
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
	docs := []markdown.Source{
		{Path: "docs/a.md", Data: []byte("# Alpha\n\n![logo](logo.png)\n\n| x |\n|---|")},
		{Path: "docs/logo.png", Data: []byte(_png)},
	}

	cc := map[string]struct {
		NoSession   bool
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
		"Body that is not a form": {
			Body:        "x",
			ContentType: "text/plain",
			RespCode:    http.StatusBadRequest,
		},
		"Error returned by DB.FetchOrganizationSlug": {
			SlugErr:  errors.New("boom"),
			RespCode: http.StatusInternalServerError,
		},
		"Import with no Markdown": {
			Body:     "png",
			RespCode: http.StatusBadRequest,
			RespJSON: `{"code":"import.no_markdown","message":"the import holds no Markdown file"}`,
		},
		"Error returned by ContentChecker.CheckDocuments": {
			CheckErr: errors.New("boom"),
			RespCode: http.StatusInternalServerError,
			Checks:   1,
		},
		"Error returned by DB.BeginTx": {
			BeginErr: errors.New("boom"),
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
			t.Parallel()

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
				body, contentType = multipartBody(t, nil, []markdown.Source{{Path: "a.png", Data: []byte(_png)}})
			}

			req := newRequest(http.MethodPost, body, c.NoSession, true, true)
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
			assert.Equal(t, 2, resp.Pages)
			assert.Equal(t, []markdown.LossGroup{{Kind: markdown.LossTableAsCode, Count: 1, Places: []markdown.Place{{Path: "docs/a.md", Line: 5}}}}, resp.Losses)
			assert.Empty(t, resp.Skipped)
			assert.Len(t, checker.CheckDocumentsCalls()[0].Docs, 2)
		})
	}
}

func Test_Handler_insertImportTx(t *testing.T) {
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
		},
		"Error returned by Tx.InsertDocument": {
			Tx: &TxMock{InsertDocumentFunc: func(context.Context, documentCore.Document) error {
				return assert.AnError
			}},
			Err:                 assert.AnError,
			CheckDocumentExists: 1,
			InsertDocument:      1,
		},
		"Error returned by Tx.FetchDocumentTreeByDocumentParentID": {
			Tx: &TxMock{FetchDocumentTreeByDocumentParentIDFunc: func(context.Context, null.Value[xid.ID], string) (documentCore.Summaries, error) {
				return nil, assert.AnError
			}},
			Err:                 assert.AnError,
			CheckDocumentExists: 1,
			InsertDocument:      2,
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
		},
		"Successful insert": {
			Tx:                  importAwareTx(),
			CheckDocumentExists: 1,
			InsertDocument:      2,
			UpdateDocumentTree:  1,
			Committed:           1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := &DBMock{BeginTxFunc: testutil.StubBeginTx[sqlutil.Tx](c.Tx, c.BeginErr)}
			hdl, _ := newTestHandler(db, &fakePublisher{})

			err := hdl.insertImportTx(context.Background(), docs, testSession())
			testutil.AssertEqualError(t, c.Err, err)

			assert.Len(t, c.Tx.CheckDocumentExistsCalls(), c.CheckDocumentExists)
			assert.Len(t, c.Tx.InsertDocumentCalls(), c.InsertDocument)
			assert.Len(t, c.Tx.UpdateDocumentTreeCalls(), c.UpdateDocumentTree)
			assert.Len(t, c.Tx.CommitCalls(), c.Committed)

			if err != nil {
				return
			}

			assert.Equal(t, parentID, c.Tx.CheckDocumentExistsCalls()[0].ID)
			assert.Len(t, c.Tx.InsertDocumentActivityEntriesCalls(), 2)
		})
	}
}

func Test_Handler_storeImportFiles(t *testing.T) {
	f := markdown.File{
		Path: "img/a.png",
		File: file.NewFile("a", file.LocationDocument, "organizations/org1/documents/d/files/a", xid.New(), "org1", "a.png", 8, "image/png"),
		Data: []byte(_png),
	}

	cc := map[string]struct {
		InsertErr error
		UploadErr error
		DeleteErr error
		Uploads   int
		Deletes   int
		Skipped   []markdown.Skipped
	}{
		"Error returned by DB.InsertDocumentFile": {
			InsertErr: assert.AnError,
			Skipped:   []markdown.Skipped{{Path: "img/a.png", Reason: markdown.SkipNotStored}},
		},
		"Error returned by Storer.Upload": {
			UploadErr: assert.AnError,
			Uploads:   1,
			Deletes:   1,
			Skipped:   []markdown.Skipped{{Path: "img/a.png", Reason: markdown.SkipNotStored}},
		},
		"Error returned by DB.DeleteDocumentFile": {
			UploadErr: assert.AnError,
			DeleteErr: assert.AnError,
			Uploads:   1,
			Deletes:   1,
			Skipped:   []markdown.Skipped{{Path: "img/a.png", Reason: markdown.SkipNotStored}},
		},
		"Stored file": {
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

			report := markdown.Report{Skipped: []markdown.Skipped{}}

			hdl.storeImportFiles(context.Background(), []markdown.File{f}, &report)

			assert.Len(t, db.InsertDocumentFileCalls(), 1)
			assert.Len(t, storer.UploadCalls(), c.Uploads)
			assert.Len(t, db.DeleteDocumentFileCalls(), c.Deletes)
			assert.Equal(t, c.Skipped, report.Skipped)

			if c.Uploads > 0 {
				call := storer.UploadCalls()[0]
				assert.Equal(t, "organizations/org1/documents/d/files/", call.Folder)
				assert.Equal(t, "a", call.ID)
				assert.Equal(t, "image/png", call.ContentType)
			}
		})
	}
}

func Test_readImport(t *testing.T) {
	t.Parallel()

	parentID := xid.New()
	zipped := zipBytes(t, map[string]string{"wiki/Home.md": "# Home"})

	cc := map[string]struct {
		Fields  map[string]string
		Files   []markdown.Source
		Raw     string
		Parent  null.Value[xid.ID]
		Name    string
		Sources []markdown.Source
		Err     error
	}{
		"Not a form": {
			Raw: "x",
			Err: httpserver.ErrInvalidForm,
		},
		"Broken form": {
			Raw: "--b\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a.md\"\r\n\r\nno end",
			Err: httpserver.ErrInvalidForm,
		},
		"Invalid parent id": {
			Fields: map[string]string{"parentId": "x"},
			Err:    httpserver.ErrInvalidForm,
		},
		"Files with paths under a parent": {
			Fields:  map[string]string{"parentId": parentID.String(), "other": "x"},
			Files:   []markdown.Source{{Path: "docs/a.md", Data: []byte("a")}, {Path: "docs/.DS_Store", Data: []byte("x")}},
			Parent:  null.ValueFrom(parentID),
			Sources: []markdown.Source{{Path: "docs/a.md", Data: []byte("a")}},
		},
		"Zip archive": {
			Files:   []markdown.Source{{Path: "My Wiki.ZIP", Data: zipped}},
			Name:    "My Wiki",
			Sources: []markdown.Source{{Path: "wiki/Home.md", Data: []byte("# Home")}},
		},
		"Archive that is no zip": {
			Files: []markdown.Source{{Path: "a.zip", Data: []byte("x")}},
			Name:  "a",
			Err:   markdown.ErrInvalidZip,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			body, contentType := multipartBody(t, c.Fields, c.Files)
			if c.Raw != "" {
				body, contentType = c.Raw, "multipart/form-data; boundary=b"
			}

			if cn == "Not a form" {
				contentType = "text/plain"
			}

			req := httptest.NewRequest(http.MethodPost, "http://test.com/", strings.NewReader(body))
			req.Header.Set("Content-Type", contentType)

			got, err := readImport(httptest.NewRecorder(), req)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Parent, got.parentID)
			assert.Equal(t, c.Name, got.name)
			assert.Equal(t, c.Sources, got.sources)
		})
	}
}

func Test_partPath(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Disposition string
		Result      string
	}{
		"File name with folders": {Disposition: `form-data; name="file"; filename="docs/guide/a.md"`, Result: "docs/guide/a.md"},
		"No file name":           {Disposition: `form-data; name="parentId"`, Result: ""},
		"Broken header":          {Disposition: `form-data; filename="a`, Result: ""},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, partPath(c.Disposition))
		})
	}
}

func Test_readError(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Err    error
		Result error
	}{
		"Body over the limit": {Err: &http.MaxBytesError{Limit: 1}, Result: markdown.ErrTooLarge},
		"Other read error":    {Err: io.ErrUnexpectedEOF, Result: httpserver.ErrInvalidForm},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, readError(c.Err))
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
// sent with its path as its file name, and the form's content type.
func multipartBody(t *testing.T, fields map[string]string, files []markdown.Source) (string, string) {
	t.Helper()

	var buf bytes.Buffer

	w := multipart.NewWriter(&buf)

	for name, value := range fields {
		require.NoError(t, w.WriteField(name, value))
	}

	for _, f := range files {
		part, err := w.CreateFormFile("file", f.Path)
		require.NoError(t, err)

		_, err = part.Write(f.Data)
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
