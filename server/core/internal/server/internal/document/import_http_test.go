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
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	documentMan "github.com/oxynote/oxynote/server/core/internal/document/manager"
	"github.com/oxynote/oxynote/server/core/internal/document/markdown"
	"github.com/oxynote/oxynote/server/core/pkg/httpserver"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_Handler_ImportDocuments(t *testing.T) {
	root := documentCore.Document{ID: xid.New()}
	report := markdown.Report{
		Losses:  []markdown.LossGroup{{Kind: markdown.LossComment, Count: 1, Places: []markdown.Place{{Path: "docs/a.md", Line: 5}}}},
		Skipped: []markdown.Skipped{{Path: "docs/b.txt", Reason: markdown.SkipUnreferenced}},
	}

	cc := map[string]struct {
		NoSession   bool
		TempDir     string
		ContentType string
		ImportErr   error
		Imports     int
		RespCode    int
		RespJSON    string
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
			ContentType: "text/plain",
			RespCode:    http.StatusBadRequest,
		},
		"Import with no Markdown": {
			ImportErr: markdown.ErrNoMarkdown,
			Imports:   1,
			RespCode:  http.StatusBadRequest,
			RespJSON:  `{"code":"import.no_markdown","message":"the import holds no Markdown file"}`,
		},
		"Successful import": {
			Imports:  1,
			RespCode: http.StatusCreated,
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

			man := &ManagerMock{
				ImportDocumentsFunc: func(context.Context, activity.Actor, string, documentMan.ImportInput) (markdown.Import, error) {
					return markdown.Import{Documents: []documentCore.Document{root, {}}, Report: report}, c.ImportErr
				},
			}
			hdl, _ := newTestHandler(&DBMock{}, &fakePublisher{})
			hdl.documentMan = man

			body, contentType := multipartBody(t, map[string]string{"name": "Wiki"}, map[string]string{"docs/a.md": "# Alpha"})

			req := newRequest(http.MethodPost, body, c.NoSession, true, true)
			req.URL.Path = "/api/documents/import"
			req.Header.Set("Content-Type", cmp.Or(c.ContentType, contentType))

			rec := httptest.NewRecorder()
			hdl.ImportDocuments(rec, req)

			assert.Equal(t, c.RespCode, rec.Code)

			if c.RespJSON != "" {
				assert.JSONEq(t, c.RespJSON, rec.Body.String())
			}

			require.Len(t, man.ImportDocumentsCalls(), c.Imports)

			for _, call := range man.ImportDocumentsCalls() {
				assert.Equal(t, activity.UserActor("u1"), call.Actor)
				assert.Equal(t, "org1", call.OrganizationID)
				assert.Equal(t, "Wiki", call.Inp.Name)
				require.Len(t, call.Inp.Upload.Sources, 1)
				assert.Equal(t, "docs/a.md", call.Inp.Upload.Sources[0].Path)
			}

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
			assert.Equal(t, root.ID, resp.DocumentID)
			assert.Equal(t, "/api/documents/"+root.ID.String(), rec.Header().Get("Location"))
			assert.Equal(t, 2, resp.Pages)
			assert.Equal(t, report.Losses, resp.Losses)
			assert.Equal(t, report.Skipped, resp.Skipped)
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
			Name:    " Team docs ",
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
			for _, s := range got.Upload.Sources {
				sources = append(sources, fmt.Sprintf("%s %d", s.Path, s.Size))
			}

			assert.Equal(t, c.Parent, got.ParentID)
			assert.Equal(t, c.Name, got.Name)
			assert.Equal(t, c.Sources, sources)
			assert.Equal(t, c.Skipped, got.Upload.Skipped)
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
