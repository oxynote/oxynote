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
	"github.com/oxynote/oxynote/server/core/internal/access"
	documentCore "github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	"github.com/oxynote/oxynote/server/core/internal/document/file"
	"github.com/oxynote/oxynote/server/core/internal/document/markdown"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	"github.com/oxynote/oxynote/server/core/internal/tag"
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
		"docs/a.md":     "# Alpha\n\n![logo](logo.png)\n\nA %%x%%",
		"docs/logo.png": _png,
	}

	cc := map[string]struct {
		NoSession   bool
		TempDir     string
		Body        string
		ContentType string
		SlugErr     error
		TagManager  bool
		ResourceErr error
		TagTreeErr  error
		CheckErr    error
		BeginErr    error
		Tagged      bool
		RespCode    int
		RespJSON    string
		Checks      int
		Inserted    int
		Uploads     int
		TreeCbs     int
		TagTreeCbs  int
		TagsAdded   int
		Losses      []markdown.LossGroup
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
		"Error returned by AccessManager.CanManageResource": {
			ResourceErr: assert.AnError,
			RespCode:    http.StatusInternalServerError,
		},
		"Error returned by DB.FetchTagTree": {
			TagTreeErr: assert.AnError,
			RespCode:   http.StatusInternalServerError,
		},
		"Import with no Markdown": {
			TagManager: true,
			Body:       "png",
			RespCode:   http.StatusBadRequest,
			RespJSON:   `{"code":"import.no_markdown","message":"the import holds no Markdown file"}`,
		},
		"Error returned by ContentChecker.CheckDocuments": {
			TagManager: true,
			CheckErr:   assert.AnError,
			RespCode:   http.StatusInternalServerError,
			Checks:     1,
		},
		"Error returned by DB.BeginTx": {
			TagManager: true,
			BeginErr:   assert.AnError,
			RespCode:   http.StatusInternalServerError,
			Checks:     1,
		},
		"Successful import": {
			TagManager: true,
			RespCode:   http.StatusCreated,
			Checks:     1,
			Inserted:   2,
			Uploads:    1,
			TreeCbs:    1,
		},
		"Successful import with tags": {
			TagManager: true,
			Tagged:     true,
			RespCode:   http.StatusCreated,
			Checks:     1,
			Inserted:   3,
			Uploads:    1,
			TreeCbs:    1,
			TagTreeCbs: 1,
			TagsAdded:  1,
		},
		"Successful import by a member who manages no tags": {
			Tagged:   true,
			RespCode: http.StatusCreated,
			Checks:   1,
			Inserted: 3,
			Uploads:  1,
			TreeCbs:  1,
			Losses:   []markdown.LossGroup{{Kind: markdown.LossNewTag, Count: 1, Places: []markdown.Place{{Path: "docs/b.md"}}}},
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
				FetchTagTreeFunc: func(context.Context, string, string) (tag.Summaries, error) {
					return tag.Summaries{}, c.TagTreeErr
				},
			}

			am := &AccessManagerMock{
				CanManageResourceFunc: func(context.Context, string, string, access.Resource) (bool, error) {
					return c.TagManager, c.ResourceErr
				},
			}

			hdl, cnt := newTestHandler(db, am, &fakePublisher{})
			checker := &ContentCheckerMock{CheckDocumentsFunc: func(context.Context, []documentCore.RootBlock) error {
				return c.CheckErr
			}}
			hdl.checker, hdl.appURL, hdl.publicURL = checker, "https://app.test", "https://api.test"

			files := docs
			if c.Tagged {
				files = maps.Clone(docs)
				files["docs/b.md"] = "---\ntags: [ops]\n---\nB"
			}

			body, contentType := multipartBody(t, nil, files)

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
			assert.Len(t, hdl.tags.(*TagNotifierMock).NotifyTreeChangeCalls(), c.TagTreeCbs)

			created, assigned := tx.InsertTagCalls(), tx.AssignBranchTagCalls()
			require.Len(t, created, c.TagsAdded)
			require.Len(t, assigned, c.TagsAdded)

			inserted := map[xid.ID]documentCore.Document{}
			for _, f := range tx.InsertDocumentCalls() {
				inserted[f.Doc.ID] = f.Doc
			}

			for i, f := range assigned {
				assert.Equal(t, "b", inserted[f.DocumentID].DocumentName)
				assert.Equal(t, inserted[f.DocumentID].BranchID, f.BranchID)
				assert.Equal(t, "ops", created[i].T.TagName)
				assert.Equal(t, created[i].T.ID, f.TagID)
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
			assert.Equal(t, tx.InsertDocumentCalls()[0].Doc.ID, resp.DocumentID)
			assert.Equal(t, "/api/documents/"+resp.DocumentID.String(), rec.Header().Get("Location"))
			assert.Equal(t, c.Inserted, resp.Pages)

			comment := markdown.LossGroup{Kind: markdown.LossComment, Count: 1, Places: []markdown.Place{{Path: "docs/a.md", Line: 5}}}
			assert.Equal(t, slices.Concat([]markdown.LossGroup{comment}, c.Losses), resp.Losses)
			assert.Empty(t, resp.Skipped)
			assert.Len(t, checker.CheckDocumentsCalls()[0].Docs, c.Inserted)
		})
	}
}

func Test_Handler_fetchKeepTag(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Manager     bool
		ResourceErr error
		TagTreeErr  error
		TagTrees    int
		Kept        []string
		Err         error
	}{
		"Error returned by AccessManager.CanManageResource": {
			ResourceErr: assert.AnError,
			Err:         assert.AnError,
		},
		"Tag manager keeps every tag": {
			Manager: true,
			Kept:    []string{"ops", "new"},
		},
		"Error returned by DB.FetchTagTree": {
			TagTreeErr: assert.AnError,
			TagTrees:   1,
			Err:        assert.AnError,
		},
		"Member keeps only tags that exist": {
			TagTrees: 1,
			Kept:     []string{"ops"},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			am := &AccessManagerMock{
				CanManageResourceFunc: func(context.Context, string, string, access.Resource) (bool, error) {
					return c.Manager, c.ResourceErr
				},
			}
			db := &DBMock{
				FetchTagTreeFunc: func(context.Context, string, string) (tag.Summaries, error) {
					return tag.Summaries{{ID: xid.New(), TagName: "ops"}}, c.TagTreeErr
				},
			}
			hdl, _ := newTestHandler(db, am, &fakePublisher{})

			keep, err := hdl.fetchKeepTag(t.Context(), testSession())
			testutil.AssertEqualError(t, c.Err, err)

			rr := am.CanManageResourceCalls()
			require.Len(t, rr, 1)
			assert.Equal(t, "u1", rr[0].UserID)
			assert.Equal(t, "org1", rr[0].OrganizationID)
			assert.Equal(t, access.ResourceTags, rr[0].Resource)

			tt := db.FetchTagTreeCalls()
			require.Len(t, tt, c.TagTrees)

			for _, tr := range tt {
				assert.Equal(t, "org1", tr.OrganizationID)
				assert.Equal(t, "u1", tr.UserID)
			}

			if err != nil {
				return
			}

			kept := []string{}

			for _, name := range []string{"ops", "new"} {
				if keep(name) {
					kept = append(kept, name)
				}
			}

			assert.Equal(t, c.Kept, kept)
		})
	}
}

func Test_Handler_insertDocumentsTx(t *testing.T) {
	parentID := xid.New()
	docs := []documentCore.Document{
		{ID: xid.New(), BranchID: xid.New(), ParentID: null.ValueFrom(parentID)},
		{ID: xid.New(), BranchID: xid.New()},
	}
	topDoc := documentCore.Document{ID: docs[0].ID, BranchID: docs[0].BranchID}

	type check func(*testing.T, *DBMock, *AccessManagerMock, *TxMock)

	checks := func(cc ...check) []check { return cc }

	wasAllowsDocumentCalled := func(count int) check {
		return func(t *testing.T, _ *DBMock, am *AccessManagerMock, _ *TxMock) {
			ff := am.AllowsDocumentRoleCalls()
			require.Len(t, ff, count)

			if count == 0 {
				return
			}

			assert.Equal(t, "u1", ff[0].UserID)
			assert.Equal(t, "org1", ff[0].OrganizationID)
			assert.Equal(t, parentID, ff[0].DocumentID)
			assert.Equal(t, access.RoleEditor, ff[0].Least)
		}
	}

	wasBeginTxCalled := func(count int) check {
		return func(t *testing.T, db *DBMock, _ *AccessManagerMock, _ *TxMock) {
			assert.Len(t, db.BeginTxCalls(), count)
		}
	}

	wasInsertDocumentCalled := func(count int) check {
		return func(t *testing.T, _ *DBMock, _ *AccessManagerMock, tx *TxMock) {
			ff := tx.InsertDocumentCalls()
			require.Len(t, ff, count)

			for i, f := range ff {
				assert.Equal(t, docs[i], f.Doc)
			}
		}
	}

	wasInsertActivityCalled := func(count int) check {
		return func(t *testing.T, _ *DBMock, _ *AccessManagerMock, tx *TxMock) {
			ff := tx.InsertDocumentActivityEntriesCalls()
			require.Len(t, ff, count)

			for i, f := range ff {
				require.Len(t, f.Entries, 1)
				assert.Equal(t, activity.TypeDocumentCreated, f.Entries[0].Type)
				assert.Equal(t, docs[i].ID, f.Entries[0].DocumentID)
				assert.Equal(t, activity.UserActor("u1"), f.Entries[0].Actor)
			}
		}
	}

	wasUpdateDocumentTreeCalled := func(count int) check {
		return func(t *testing.T, _ *DBMock, _ *AccessManagerMock, tx *TxMock) {
			ff := tx.UpdateDocumentTreeCalls()
			require.Len(t, ff, count)

			if count == 0 {
				return
			}

			require.NotEmpty(t, ff[0].Ss)
			assert.Equal(t, docs[0].ID, ff[0].Ss[0].ID)
			assert.Equal(t, "org1", ff[0].OrganizationID)
		}
	}

	wasReplaceRulesCalled := func(count int) check {
		return func(t *testing.T, _ *DBMock, _ *AccessManagerMock, tx *TxMock) {
			ff := tx.ReplaceDocumentRulesCalls()
			require.Len(t, ff, count)

			for _, f := range ff {
				assert.Equal(t, activity.UserActor("u1"), f.Actor)
				assert.Equal(t, access.CreatorRules(docs[0].ID, "u1"), f.Rules)
				assert.Equal(t, "org1", f.OrganizationID)
			}
		}
	}

	wasInsertTagCalled := func(count int) check {
		return func(t *testing.T, _ *DBMock, _ *AccessManagerMock, tx *TxMock) {
			assert.Len(t, tx.InsertTagCalls(), count)
		}
	}

	wasAssignBranchTagCalled := func(count int) check {
		return func(t *testing.T, _ *DBMock, _ *AccessManagerMock, tx *TxMock) {
			ff := tx.AssignBranchTagCalls()
			require.Len(t, ff, count)

			for _, f := range ff {
				assert.Equal(t, docs[1].BranchID, f.BranchID)
			}
		}
	}

	wasCommitCalled := func(count int) check {
		return func(t *testing.T, _ *DBMock, _ *AccessManagerMock, tx *TxMock) {
			assert.Len(t, tx.CommitCalls(), count)
		}
	}

	wasRollbackCalled := func(count int) check {
		return func(t *testing.T, _ *DBMock, _ *AccessManagerMock, tx *TxMock) {
			assert.Len(t, tx.RollbackCalls(), count)
		}
	}

	tags := map[xid.ID][]string{docs[1].ID: {"ops"}}

	cc := map[string]struct {
		Tx        *TxMock
		TopLevel  bool
		Tags      map[xid.ID][]string
		AllowsErr error
		BeginErr  error
		Err       error
		Checks    []check
	}{
		"Error returned by DB.BeginTx": {
			Tx:       &TxMock{},
			BeginErr: assert.AnError,
			Err:      assert.AnError,
			Checks: checks(
				wasAllowsDocumentCalled(1),
				wasBeginTxCalled(1),
				wasInsertDocumentCalled(0),
				wasReplaceRulesCalled(0),
				wasCommitCalled(0),
				wasRollbackCalled(0),
			),
		},
		"Error returned by AccessManager.AllowsDocumentRole": {
			Tx:        &TxMock{},
			AllowsErr: assert.AnError,
			Err:       assert.AnError,
			Checks: checks(
				wasAllowsDocumentCalled(1),
				wasBeginTxCalled(0),
			),
		},
		"Parent document does not exist": {
			Tx:        &TxMock{},
			AllowsErr: errutil.ErrNotFound,
			Err:       errutil.ErrNotFound,
			Checks: checks(
				wasAllowsDocumentCalled(1),
				wasBeginTxCalled(0),
			),
		},
		"Parent the member cannot edit": {
			Tx:        &TxMock{},
			AllowsErr: access.ErrInsufficientRole,
			Err:       access.ErrInsufficientRole,
			Checks: checks(
				wasAllowsDocumentCalled(1),
				wasBeginTxCalled(0),
			),
		},
		"Error returned by Tx.InsertDocument": {
			Tx: &TxMock{InsertDocumentFunc: func(context.Context, documentCore.Document) error {
				return assert.AnError
			}},
			Err: assert.AnError,
			Checks: checks(
				wasAllowsDocumentCalled(1),
				wasInsertDocumentCalled(1),
				wasReplaceRulesCalled(0),
				wasUpdateDocumentTreeCalled(0),
				wasCommitCalled(0),
				wasRollbackCalled(1),
			),
		},
		"Error returned by Tx.ReplaceDocumentRules": {
			Tx: &TxMock{ReplaceDocumentRulesFunc: func(context.Context, activity.Actor, access.Rules, string) error {
				return assert.AnError
			}},
			TopLevel: true,
			Tags:     tags,
			Err:      assert.AnError,
			Checks: checks(
				wasAllowsDocumentCalled(0),
				wasReplaceRulesCalled(1),
				wasInsertTagCalled(0),
				wasUpdateDocumentTreeCalled(0),
				wasCommitCalled(0),
				wasRollbackCalled(1),
			),
		},
		"Error returned by Tx.FetchTagTree": {
			Tx: &TxMock{FetchTagTreeFunc: func(context.Context, string, string) (tag.Summaries, error) {
				return nil, assert.AnError
			}},
			Tags: tags,
			Err:  assert.AnError,
			Checks: checks(
				wasInsertDocumentCalled(2),
				wasReplaceRulesCalled(0),
				wasInsertTagCalled(0),
				wasUpdateDocumentTreeCalled(0),
				wasCommitCalled(0),
				wasRollbackCalled(1),
			),
		},
		"Error returned by Tx.AssignBranchTag after a tag was created": {
			Tx: &TxMock{AssignBranchTagFunc: func(context.Context, string, xid.ID, xid.ID, xid.ID) (bool, error) {
				return false, assert.AnError
			}},
			Tags: tags,
			Err:  assert.AnError,
			Checks: checks(
				wasInsertTagCalled(1),
				wasAssignBranchTagCalled(1),
				wasUpdateDocumentTreeCalled(0),
				wasCommitCalled(0),
				wasRollbackCalled(1),
			),
		},
		"Error returned by Tx.FetchDocumentTreeByDocumentParentID": {
			Tx: &TxMock{FetchDocumentTreeByDocumentParentIDFunc: func(context.Context, null.Value[xid.ID], string) (documentCore.Summaries, error) {
				return nil, assert.AnError
			}},
			Err: assert.AnError,
			Checks: checks(
				wasInsertDocumentCalled(2),
				wasUpdateDocumentTreeCalled(0),
				wasCommitCalled(0),
				wasRollbackCalled(1),
			),
		},
		"Error returned by Tx.UpdateDocumentTree": {
			Tx: func() *TxMock {
				tx := importAwareTx()
				tx.UpdateDocumentTreeFunc = func(context.Context, documentCore.Summaries, string) error { return assert.AnError }

				return tx
			}(),
			Err: assert.AnError,
			Checks: checks(
				wasInsertDocumentCalled(2),
				wasUpdateDocumentTreeCalled(1),
				wasCommitCalled(0),
				wasRollbackCalled(1),
			),
		},
		"Error returned by Tx.Commit": {
			Tx: func() *TxMock {
				tx := importAwareTx()
				tx.CommitFunc = func() error { return assert.AnError }

				return tx
			}(),
			Err: assert.AnError,
			Checks: checks(
				wasUpdateDocumentTreeCalled(1),
				wasCommitCalled(1),
				wasRollbackCalled(1),
			),
		},
		"Successful insert": {
			Tx: importAwareTx(),
			Checks: checks(
				wasAllowsDocumentCalled(1),
				wasInsertDocumentCalled(2),
				wasInsertActivityCalled(2),
				wasReplaceRulesCalled(0),
				wasInsertTagCalled(0),
				wasAssignBranchTagCalled(0),
				wasUpdateDocumentTreeCalled(1),
				wasCommitCalled(1),
				wasRollbackCalled(1),
			),
		},
		"Successful top-level insert": {
			Tx:       importAwareTx(),
			TopLevel: true,
			Checks: checks(
				wasAllowsDocumentCalled(0),
				wasReplaceRulesCalled(1),
				wasUpdateDocumentTreeCalled(1),
				wasCommitCalled(1),
				wasRollbackCalled(1),
			),
		},
		"Successful insert with tags": {
			Tx:   importAwareTx(),
			Tags: tags,
			Checks: checks(
				wasInsertDocumentCalled(2),
				wasInsertTagCalled(1),
				wasAssignBranchTagCalled(1),
				wasUpdateDocumentTreeCalled(1),
				wasCommitCalled(1),
				wasRollbackCalled(1),
			),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := &DBMock{
				BeginTxFunc: testutil.StubBeginTx[sqlutil.Tx](c.Tx, c.BeginErr),
			}
			am := &AccessManagerMock{
				AllowsDocumentRoleFunc: func(context.Context, string, string, xid.ID, access.Role) error {
					return c.AllowsErr
				},
			}
			hdl, _ := newTestHandler(db, am, &fakePublisher{})

			inp := docs
			if c.TopLevel {
				inp = []documentCore.Document{topDoc, docs[1]}
			}

			err := hdl.insertDocumentsTx(t.Context(), inp, c.Tags, testSession())
			testutil.AssertEqualError(t, c.Err, err)

			for _, ch := range c.Checks {
				ch(t, db, am, c.Tx)
			}
		})
	}
}

func Test_assignImportedTags(t *testing.T) {
	ops := tag.Summary{ID: xid.New(), TagName: "Ops", Color: "red"}
	docs := []documentCore.Document{
		{ID: xid.New(), BranchID: xid.New()},
		{ID: xid.New(), BranchID: xid.New()},
	}

	type check func(*testing.T, *TxMock)

	checks := func(cc ...check) []check { return cc }

	stubTx := func(fetchErr, insertErr, assignErr, recordErr error) *TxMock {
		return &TxMock{
			FetchTagTreeFunc: func(context.Context, string, string) (tag.Summaries, error) {
				return tag.Summaries{ops}, fetchErr
			},
			InsertTagFunc: func(context.Context, tag.Tag) error {
				return insertErr
			},
			AssignBranchTagFunc: func(context.Context, string, xid.ID, xid.ID, xid.ID) (bool, error) {
				return true, assignErr
			},
			RecordDocumentTagChangeFunc: func(context.Context, activity.Actor, activity.Type, documentCore.Document, xid.ID) error {
				return recordErr
			},
		}
	}

	wasFetchTagTreeCalled := func(count int) check {
		return func(t *testing.T, tx *TxMock) {
			ff := tx.FetchTagTreeCalls()
			require.Len(t, ff, count)

			for _, f := range ff {
				assert.Equal(t, "org1", f.OrganizationID)
				assert.Equal(t, "u1", f.UserID)
			}
		}
	}

	hasCreatedTags := func(names ...string) check {
		return func(t *testing.T, tx *TxMock) {
			created := make([]string, 0, len(names))

			for _, f := range tx.InsertTagCalls() {
				created = append(created, f.T.TagName)
				assert.Equal(t, "org1", f.T.OrganizationID)
				assert.True(t, tag.ValidColor(f.T.Color))
			}

			assert.Equal(t, append([]string{}, names...), created)
		}
	}

	// hasAssigned takes "<document index> <tag name>" for each assignment.
	hasAssigned := func(assignments ...string) check {
		return func(t *testing.T, tx *TxMock) {
			names := map[xid.ID]string{ops.ID: ops.TagName}
			for _, f := range tx.InsertTagCalls() {
				names[f.T.ID] = f.T.TagName
			}

			got := make([]string, 0, len(assignments))

			for _, f := range tx.AssignBranchTagCalls() {
				i := slices.IndexFunc(docs, func(d documentCore.Document) bool { return d.ID == f.DocumentID })
				require.NotEqual(t, -1, i)
				assert.Equal(t, docs[i].BranchID, f.BranchID)
				assert.Equal(t, "org1", f.OrganizationID)

				got = append(got, fmt.Sprintf("%d %s", i, names[f.TagID]))
			}

			assert.Equal(t, append([]string{}, assignments...), got)
		}
	}

	wasRecordDocumentTagChangeCalled := func(count int) check {
		return func(t *testing.T, tx *TxMock) {
			ff := tx.RecordDocumentTagChangeCalls()
			require.Len(t, ff, count)

			assigned := tx.AssignBranchTagCalls()

			for i, f := range ff {
				assert.Equal(t, activity.UserActor("u1"), f.Actor)
				assert.Equal(t, activity.TypeTagAssigned, f.Tp)
				assert.Equal(t, assigned[i].DocumentID, f.Doc.ID)
				assert.Equal(t, assigned[i].TagID, f.TagID)
			}
		}
	}

	cc := map[string]struct {
		Tx     *TxMock
		Tags   map[xid.ID][]string
		Err    error
		Checks []check
	}{
		"No tags": {
			Tx: stubTx(nil, nil, nil, nil),
			Checks: checks(
				wasFetchTagTreeCalled(0),
				hasAssigned(),
			),
		},
		"Error returned by Tx.FetchTagTree": {
			Tx:   stubTx(assert.AnError, nil, nil, nil),
			Tags: map[xid.ID][]string{docs[0].ID: {"ops"}},
			Err:  assert.AnError,
			Checks: checks(
				wasFetchTagTreeCalled(1),
				hasAssigned(),
			),
		},
		"Name that cannot be a tag": {
			Tx:   stubTx(nil, nil, nil, nil),
			Tags: map[xid.ID][]string{docs[0].ID: {" "}},
			Err:  tag.ErrInvalidTagName,
			Checks: checks(
				hasCreatedTags(),
				hasAssigned(),
			),
		},
		"Error returned by Tx.InsertTag": {
			Tx:   stubTx(nil, assert.AnError, nil, nil),
			Tags: map[xid.ID][]string{docs[0].ID: {"new"}},
			Err:  assert.AnError,
			Checks: checks(
				hasCreatedTags("new"),
				hasAssigned(),
			),
		},
		"Error returned by Tx.AssignBranchTag": {
			Tx:   stubTx(nil, nil, assert.AnError, nil),
			Tags: map[xid.ID][]string{docs[0].ID: {"ops"}},
			Err:  assert.AnError,
			Checks: checks(
				hasAssigned("0 Ops"),
				wasRecordDocumentTagChangeCalled(0),
			),
		},
		"Error returned by Tx.RecordDocumentTagChange": {
			Tx:   stubTx(nil, nil, nil, assert.AnError),
			Tags: map[xid.ID][]string{docs[0].ID: {"ops"}},
			Err:  assert.AnError,
			Checks: checks(
				hasAssigned("0 Ops"),
				wasRecordDocumentTagChangeCalled(1),
			),
		},
		"Tag the branch already carries": {
			Tx: func() *TxMock {
				tx := stubTx(nil, nil, nil, nil)
				tx.AssignBranchTagFunc = func(context.Context, string, xid.ID, xid.ID, xid.ID) (bool, error) {
					return false, nil
				}

				return tx
			}(),
			Tags: map[xid.ID][]string{docs[0].ID: {"ops"}},
			Checks: checks(
				hasAssigned("0 Ops"),
				wasRecordDocumentTagChangeCalled(0),
			),
		},
		"Tag that differs only in case is reused": {
			Tx:   stubTx(nil, nil, nil, nil),
			Tags: map[xid.ID][]string{docs[0].ID: {"OPS"}},
			Checks: checks(
				wasFetchTagTreeCalled(1),
				hasCreatedTags(),
				hasAssigned("0 Ops"),
				wasRecordDocumentTagChangeCalled(1),
			),
		},
		"Missing tag is created once for two pages": {
			Tx:   stubTx(nil, nil, nil, nil),
			Tags: map[xid.ID][]string{docs[0].ID: {"runbook", "ops"}, docs[1].ID: {"Runbook"}},
			Checks: checks(
				wasFetchTagTreeCalled(1),
				hasCreatedTags("runbook"),
				hasAssigned("0 runbook", "0 Ops", "1 runbook"),
				wasRecordDocumentTagChangeCalled(3),
			),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			err := assignImportedTags(t.Context(), c.Tx, docs, c.Tags, testSession())
			testutil.AssertEqualError(t, c.Err, err)

			for _, ch := range c.Checks {
				ch(t, c.Tx)
			}
		})
	}
}

func Test_Handler_storeImportFiles(t *testing.T) {
	row := file.NewFile("a", file.LocationDocument, "organizations/org1/documents/d/files/a", xid.New(), "org1", "a.png", 8, "image/png")

	type check func(*testing.T, *DBMock, *StorerMock, markdown.Report)

	checks := func(cc ...check) []check { return cc }

	hasSkipped := func(skipped ...markdown.Skipped) check {
		return func(t *testing.T, _ *DBMock, _ *StorerMock, report markdown.Report) {
			assert.Equal(t, append([]markdown.Skipped{}, skipped...), report.Skipped)
		}
	}

	wasInsertCalled := func(count int) check {
		return func(t *testing.T, db *DBMock, _ *StorerMock, _ markdown.Report) {
			ff := db.InsertDocumentFileCalls()
			require.Len(t, ff, count)

			if count == 0 {
				return
			}

			assert.Equal(t, row, ff[0].F)
		}
	}

	wasUploadCalled := func(count int) check {
		return func(t *testing.T, _ *DBMock, storer *StorerMock, _ markdown.Report) {
			ff := storer.UploadCalls()
			require.Len(t, ff, count)

			if count == 0 {
				return
			}

			assert.Equal(t, "organizations/org1/documents/d/files/", ff[0].Folder)
			assert.Equal(t, "a", ff[0].ID)
			assert.Equal(t, "image/png", ff[0].ContentType)
			assert.Equal(t, []byte(_png), ff[0].Data)
		}
	}

	notStored := markdown.Skipped{Path: "img/a.png", Reason: markdown.SkipNotStored}

	cc := map[string]struct {
		Unread    bool
		Canceled  bool
		InsertErr error
		UploadErr error
		Checks    []check
	}{
		"Store time up": {
			Canceled: true,
			Checks: checks(
				hasSkipped(notStored),
				wasInsertCalled(0),
				wasUploadCalled(0),
			),
		},
		"File that cannot be read": {
			Unread: true,
			Checks: checks(
				hasSkipped(notStored),
				wasInsertCalled(0),
				wasUploadCalled(0),
			),
		},
		"Error returned by DB.InsertDocumentFile": {
			InsertErr: assert.AnError,
			Checks: checks(
				hasSkipped(notStored),
				wasInsertCalled(1),
				wasUploadCalled(0),
			),
		},
		"Error returned by Storer.Upload": {
			UploadErr: assert.AnError,
			Checks: checks(
				hasSkipped(notStored),
				wasInsertCalled(1),
				wasUploadCalled(1),
			),
		},
		"Stored file": {
			Checks: checks(
				hasSkipped(),
				wasInsertCalled(1),
				wasUploadCalled(1),
			),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := &DBMock{
				InsertDocumentFileFunc: func(context.Context, file.File) error { return c.InsertErr },
			}
			storer := &StorerMock{UploadFunc: func(context.Context, string, string, []byte, string) error { return c.UploadErr }}

			hdl, _ := newTestHandler(db, &AccessManagerMock{}, &fakePublisher{})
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

			report := markdown.Report{Skipped: []markdown.Skipped{}}

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if c.Canceled {
				cancel()
			}

			hdl.storeImportFiles(ctx, []markdown.File{{Path: "img/a.png", Row: row, Source: upload.Sources[0]}}, &report)

			for _, ch := range c.Checks {
				ch(t, db, storer, report)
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
