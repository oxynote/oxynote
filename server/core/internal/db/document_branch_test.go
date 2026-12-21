package db

import (
	"context"
	"database/sql"
	"net/http"
	"slices"
	"strconv"
	"testing"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/guregu/null/v5"
	"github.com/jellydator/xync"
	"github.com/jmoiron/sqlx"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	"github.com/oxynote/oxynote/server/core/internal/document/history"
	"github.com/oxynote/oxynote/server/core/internal/document/hook"
	"github.com/oxynote/oxynote/server/core/internal/document/hook/processor"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/sqlutil"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/oxynote/oxynote/server/core/pkg/timeutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func prepDocumentBranches(t *testing.T, db *DB, count int, fn func(int, *document.Document)) []*document.Document {
	t.Helper()

	res := make([]*document.Document, count)

	now := timeutil.Now().Truncate(time.Second)

	// branches missing a document after fn ran share one lazily
	// created parent, so a single call produces sibling branches.
	var parent *document.Document

	for i := range count {
		doc := &document.Document{
			BranchID:     xid.New(),
			BranchName:   "branch-" + strconv.Itoa(i),
			DocumentName: "Branch Document " + strconv.Itoa(i),
			Icon:         "icon-branch",
			Content: document.RootBlock{
				Type: document.BlockNodeDoc,
				Content: []document.Block{
					{
						Type: "paragraph",
						Text: "Branch content " + strconv.Itoa(i),
					},
				},
			},
			RawContent: []byte("Branch content " + strconv.Itoa(i)),
			CreatedAt:  now,
			UpdatedAt:  now,
		}

		if fn != nil {
			fn(i, doc)
		}

		if doc.ID.IsZero() {
			if parent == nil {
				parent = prepDocuments(t, db, 1, nil)[0]
			}

			doc.ID = parent.ID
			doc.OrganizationID = parent.OrganizationID
		}

		res[i] = doc

		q, args := db.builder.Insert("document_branches").
			SetMap(map[string]any{
				"id":                 doc.BranchID,
				"fk_document_id":     doc.ID,
				"fk_organization_id": doc.OrganizationID,
				"branch_name":        doc.BranchName,
				"document_name":      doc.DocumentName,
				"icon":               doc.Icon,
				"content":            doc.Content,
				"raw_content":        doc.RawContent,
				"protected":          doc.Protected,
				`"default"`:          doc.Default,
				"created_at":         doc.CreatedAt,
				"fk_created_by":      doc.CreatedBy,
				"updated_at":         doc.UpdatedAt,
				"fk_last_updated_by": doc.LastUpdatedBy,
			}).MustSql()

		_, err := db.sql.Exec(q, args...)
		require.NoError(t, err)
	}

	return res
}

func Test_agent_InsertDocumentBranch(t *testing.T) {
	type tcase struct {
		Document document.Document
		Err      error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Duplicate branch name": func(t *testing.T, db *DB) tcase {
			branch := prepDocumentBranches(t, db, 1, nil)[0]
			doc := *branch
			doc.BranchID = xid.New()

			return tcase{
				Document: doc,
				Err: errutil.New(
					http.StatusConflict,
					"document_branch.duplicate_name",
					"branch name is already in use",
				),
			}
		},
		"Successful insert": func(t *testing.T, db *DB) tcase {
			doc := prepDocuments(t, db, 1, nil)[0]
			doc.BranchID = xid.New()
			doc.BranchName = "feature-x"
			doc.Default = false

			return tcase{
				Document: *doc,
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			err := db.InsertDocumentBranch(t.Context(), c.Document)
			testutil.RequireEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			res, err := db.FetchDocumentByBranchID(t.Context(), c.Document.BranchID, c.Document.OrganizationID)
			require.NoError(t, err)
			testutil.AssertFilterEqual(t, &c.Document, res)
		})
	}
}

func Test_agent_FetchDocumentBranches(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		DocumentID       xid.ID
		OrganizationID   string
		Result           []document.BranchSummary
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(_ *testing.T, _ *DB) tcase {
			return tcase{
				CancelledContext: true,
				DocumentID:       xid.New(),
				OrganizationID:   "org-id",
				Err:              assert.AnError,
			}
		},
		"No branches": func(_ *testing.T, _ *DB) tcase {
			return tcase{
				DocumentID:     xid.New(),
				OrganizationID: "non-existent-org-id",
				Result:         []document.BranchSummary{},
			}
		},
		"Successful fetch": func(t *testing.T, db *DB) tcase {
			users := prepUsers(t, db, 2)
			doc := prepDocuments(t, db, 1, nil)[0]
			branch := prepDocumentBranches(t, db, 1, func(_ int, ndoc *document.Document) {
				ndoc.ID = doc.ID
				ndoc.OrganizationID = doc.OrganizationID
				ndoc.CreatedBy = null.StringFrom(users[0])
				ndoc.LastUpdatedBy = null.StringFrom(users[1])
			})[0]

			return tcase{
				DocumentID:     doc.ID,
				OrganizationID: doc.OrganizationID,
				Result: []document.BranchSummary{
					{
						BranchID:      doc.BranchID,
						DocumentID:    doc.ID,
						BranchName:    doc.BranchName,
						DocumentName:  doc.DocumentName,
						Icon:          doc.Icon,
						Protected:     doc.Protected,
						Default:       doc.Default,
						CreatedAt:     doc.CreatedAt,
						CreatedBy:     doc.CreatedBy,
						UpdatedAt:     doc.UpdatedAt,
						LastUpdatedBy: doc.LastUpdatedBy,
					},
					{
						BranchID:      branch.BranchID,
						DocumentID:    doc.ID,
						BranchName:    branch.BranchName,
						DocumentName:  branch.DocumentName,
						Icon:          branch.Icon,
						Protected:     branch.Protected,
						Default:       branch.Default,
						CreatedAt:     branch.CreatedAt,
						CreatedBy:     branch.CreatedBy,
						UpdatedAt:     branch.UpdatedAt,
						LastUpdatedBy: branch.LastUpdatedBy,
					},
				},
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if c.CancelledContext {
				cancel()
			}

			res, err := db.FetchDocumentBranches(ctx, c.DocumentID, c.OrganizationID)
			testutil.AssertEqualError(t, c.Err, err)
			testutil.AssertFilterEqual(t, c.Result, res)
		})
	}
}

func Test_agent_FetchDocumentBranchesByOrganizationID(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		OrganizationID   string
		Result           []document.BranchSummary
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(_ *testing.T, _ *DB) tcase {
			return tcase{
				CancelledContext: true,
				OrganizationID:   "org-id",
				Err:              assert.AnError,
			}
		},
		"No branches": func(_ *testing.T, _ *DB) tcase {
			return tcase{
				OrganizationID: "non-existent-org-id",
				Result:         []document.BranchSummary{},
			}
		},
		"Successful fetch": func(t *testing.T, db *DB) tcase {
			doc := prepDocuments(t, db, 1, nil)[0]
			branch := prepDocumentBranches(t, db, 1, func(_ int, ndoc *document.Document) {
				ndoc.ID = doc.ID
				ndoc.OrganizationID = doc.OrganizationID
			})[0]

			// a document of another organization is left out.
			prepDocuments(t, db, 1, nil)

			return tcase{
				OrganizationID: doc.OrganizationID,
				Result: []document.BranchSummary{
					{
						BranchID:      doc.BranchID,
						DocumentID:    doc.ID,
						BranchName:    doc.BranchName,
						DocumentName:  doc.DocumentName,
						Icon:          doc.Icon,
						Protected:     doc.Protected,
						Default:       doc.Default,
						CreatedAt:     doc.CreatedAt,
						CreatedBy:     doc.CreatedBy,
						UpdatedAt:     doc.UpdatedAt,
						LastUpdatedBy: doc.LastUpdatedBy,
					},
					{
						BranchID:      branch.BranchID,
						DocumentID:    doc.ID,
						BranchName:    branch.BranchName,
						DocumentName:  branch.DocumentName,
						Icon:          branch.Icon,
						Protected:     branch.Protected,
						Default:       branch.Default,
						CreatedAt:     branch.CreatedAt,
						CreatedBy:     branch.CreatedBy,
						UpdatedAt:     branch.UpdatedAt,
						LastUpdatedBy: branch.LastUpdatedBy,
					},
				},
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if c.CancelledContext {
				cancel()
			}

			res, err := db.FetchDocumentBranchesByOrganizationID(ctx, c.OrganizationID)
			testutil.AssertEqualError(t, c.Err, err)
			testutil.AssertFilterEqual(t, c.Result, res)
		})
	}
}

func Test_agent_DeleteDocumentBranchByID(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		BranchID         xid.ID
		OrganizationID   string
		HookID           xid.ID
		Err              error
		// Check inspects what the delete left behind.
		Check func(t *testing.T, db *DB)
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			branch := prepDocumentBranches(t, db, 1, nil)[0]

			return tcase{
				CancelledContext: true,
				BranchID:         branch.BranchID,
				OrganizationID:   branch.OrganizationID,
				Err:              assert.AnError,
			}
		},
		// the hook survives its branch: it holds an external watcher that
		// only the hook manager can tear down, and the row is what points
		// at it.
		"Hooks outlive the branch": func(t *testing.T, db *DB) tcase {
			branch := prepDocumentBranches(t, db, 1, nil)[0]

			hk := prepDocumentHooks(t, db, 1, func(_ int, hk *hook.Hook) {
				hk.DocumentID = null.ValueFrom(branch.ID)
				hk.OrganizationID = null.StringFrom(branch.OrganizationID)
				hk.BranchID = null.ValueFrom(branch.BranchID)
			})[0]

			return tcase{
				BranchID:       branch.BranchID,
				OrganizationID: branch.OrganizationID,
				HookID:         hk.ID,
			}
		},
		"Activity entries go with the branch": func(t *testing.T, db *DB) tcase {
			entries := prepDocumentActivityEntries(t, db, 2, nil)
			other := prepDocumentActivityEntries(t, db, 1, nil)[0]
			whole := prepDocumentActivityEntries(t, db, 1, func(_ int, e *activity.Entry) {
				e.DocumentID = entries[0].DocumentID
				e.OrganizationID = entries[0].OrganizationID
			})[0]

			return tcase{
				BranchID:       entries[0].BranchID.V,
				OrganizationID: entries[0].OrganizationID,
				Check: func(t *testing.T, db *DB) {
					assert.Empty(t, fetchStoredDocumentActivityEntries(t, db, entries[0].OrganizationID, entries[0].BranchID.V))

					kept := fetchStoredDocumentActivityEntries(t, db, other.OrganizationID, other.BranchID.V)
					require.Len(t, kept, 1)
					assert.Equal(t, other.ID, kept[0].ID)

					// an entry about the whole document stays with it.
					var n int
					require.NoError(t, db.sql.Get(&n, "SELECT COUNT(*) FROM document_activity_entries WHERE id = $1", whole.ID))
					assert.Equal(t, 1, n)
				},
			}
		},
		"Successful delete": func(t *testing.T, db *DB) tcase {
			branch := prepDocumentBranches(t, db, 1, nil)[0]

			return tcase{
				BranchID:       branch.BranchID,
				OrganizationID: branch.OrganizationID,
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if c.CancelledContext {
				cancel()
			}

			err := db.DeleteDocumentBranchByID(ctx, c.BranchID, c.OrganizationID)
			testutil.RequireEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			var id xid.ID

			q, args := db.builder.Select("id").
				From("document_branches").
				Where(sq.Eq{
					"id": c.BranchID,
				}).MustSql()

			err = db.sql.Get(&id, q, args...)
			testutil.AssertEqualError(t, sql.ErrNoRows, err)

			if c.Check != nil {
				c.Check(t, db)
			}

			if c.HookID.IsZero() {
				return
			}

			var hk hook.Hook

			q, args = db.selectDocumentHook(db.builder.Select()).
				Where(sq.Eq{"document_hooks.id": c.HookID}).
				MustSql()

			require.NoError(t, db.sql.Get(&hk, q, args...))
			assert.False(t, hk.BranchID.Valid)
			assert.True(t, hk.DocumentID.Valid, "the document itself is still there")
		})
	}
}

func Test_agent_UpdateDocumentBranchMetadata(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		Document         document.Document
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			branch := prepDocumentBranches(t, db, 1, nil)[0]

			return tcase{
				CancelledContext: true,
				Document:         *branch,
				Err:              assert.AnError,
			}
		},
		"Successful update of an edited branch": func(t *testing.T, db *DB) tcase {
			branch := prepDocumentBranches(t, db, 1, nil)[0]

			// an edit leaves a history entry behind, which used to pin
			// the branch name in place.
			require.NoError(t, db.UpdateDocument(t.Context(), *branch))

			branch.BranchName = "renamed-edited-branch"

			return tcase{
				Document: *branch,
			}
		},
		"Successful update": func(t *testing.T, db *DB) tcase {
			users := prepUsers(t, db, 1)
			branch := prepDocumentBranches(t, db, 1, nil)[0]
			branch.BranchName = "renamed-branch"
			branch.Protected = true
			branch.UpdatedAt = branch.UpdatedAt.Add(time.Hour)
			branch.LastUpdatedBy = null.StringFrom(users[0])

			return tcase{
				Document: *branch,
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if c.CancelledContext {
				cancel()
			}

			err := db.UpdateDocumentBranchMetadata(ctx, c.Document)
			testutil.RequireEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			res, err := db.FetchDocumentByBranchID(t.Context(), c.Document.BranchID, c.Document.OrganizationID)
			require.NoError(t, err)
			testutil.AssertFilterEqual(t, &c.Document, res)
		})
	}
}

func Test_agent_CheckDocumentBranchExists(t *testing.T) {
	type tcase struct {
		DocumentID     xid.ID
		BranchID       xid.ID
		OrganizationID string
		Err            error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Non-existent branch": func(t *testing.T, db *DB) tcase {
			doc := prepDocuments(t, db, 1, nil)[0]

			return tcase{
				DocumentID:     doc.ID,
				BranchID:       xid.New(),
				OrganizationID: doc.OrganizationID,
				Err:            sql.ErrNoRows,
			}
		},
		"Branch of another document": func(t *testing.T, db *DB) tcase {
			branch := prepDocumentBranches(t, db, 1, nil)[0]
			other := prepDocuments(t, db, 1, func(_ int, doc *document.Document) {
				doc.OrganizationID = branch.OrganizationID
			})[0]

			return tcase{
				DocumentID:     other.ID,
				BranchID:       branch.BranchID,
				OrganizationID: branch.OrganizationID,
				Err:            sql.ErrNoRows,
			}
		},
		"Branch in another organization": func(t *testing.T, db *DB) tcase {
			branch := prepDocumentBranches(t, db, 1, nil)[0]

			return tcase{
				DocumentID:     branch.ID,
				BranchID:       branch.BranchID,
				OrganizationID: "non-existent-org-id",
				Err:            sql.ErrNoRows,
			}
		},
		"Branch exists": func(t *testing.T, db *DB) tcase {
			branch := prepDocumentBranches(t, db, 1, nil)[0]

			return tcase{
				DocumentID:     branch.ID,
				BranchID:       branch.BranchID,
				OrganizationID: branch.OrganizationID,
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			err := db.CheckDocumentBranchExists(t.Context(), c.DocumentID, c.BranchID, c.OrganizationID)
			testutil.AssertEqualError(t, c.Err, err)
		})
	}
}

func Test_agent_FetchDocumentBranch(t *testing.T) {
	type tcase struct {
		DocumentID     xid.ID
		BranchID       xid.ID
		OrganizationID string
		Result         *document.Document
		Err            error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Non-existent branch": func(t *testing.T, db *DB) tcase {
			doc := prepDocuments(t, db, 1, nil)[0]

			return tcase{
				DocumentID:     doc.ID,
				BranchID:       xid.New(),
				OrganizationID: doc.OrganizationID,
				Err:            sql.ErrNoRows,
			}
		},
		"Branch of another document": func(t *testing.T, db *DB) tcase {
			branch := prepDocumentBranches(t, db, 1, nil)[0]
			other := prepDocuments(t, db, 1, func(_ int, doc *document.Document) {
				doc.OrganizationID = branch.OrganizationID
			})[0]

			return tcase{
				DocumentID:     other.ID,
				BranchID:       branch.BranchID,
				OrganizationID: branch.OrganizationID,
				Err:            sql.ErrNoRows,
			}
		},
		"Branch in another organization": func(t *testing.T, db *DB) tcase {
			branch := prepDocumentBranches(t, db, 1, nil)[0]

			return tcase{
				DocumentID:     branch.ID,
				BranchID:       branch.BranchID,
				OrganizationID: "non-existent-org-id",
				Err:            sql.ErrNoRows,
			}
		},
		"Successful fetch": func(t *testing.T, db *DB) tcase {
			branch := prepDocumentBranches(t, db, 1, nil)[0]

			return tcase{
				DocumentID:     branch.ID,
				BranchID:       branch.BranchID,
				OrganizationID: branch.OrganizationID,
				Result:         branch,
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			res, err := db.FetchDocumentBranch(t.Context(), c.DocumentID, c.BranchID, c.OrganizationID)
			testutil.AssertEqualError(t, c.Err, err)
			testutil.AssertFilterEqual(t, c.Result, res)
		})
	}
}

func Test_agent_FetchDocumentByBranchID(t *testing.T) {
	type tcase struct {
		BranchID       xid.ID
		OrganizationID string
		Result         *document.Document
		Err            error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Non-existent branch": func(_ *testing.T, _ *DB) tcase {
			return tcase{
				BranchID:       xid.New(),
				OrganizationID: "non-existent-org-id",
				Err:            sql.ErrNoRows,
			}
		},
		"Successful fetch": func(t *testing.T, db *DB) tcase {
			branch := prepDocumentBranches(t, db, 1, nil)[0]

			return tcase{
				BranchID:       branch.BranchID,
				OrganizationID: branch.OrganizationID,
				Result:         branch,
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			res, err := db.FetchDocumentByBranchID(t.Context(), c.BranchID, c.OrganizationID)
			testutil.AssertEqualError(t, c.Err, err)
			testutil.AssertFilterEqual(t, c.Result, res)
		})
	}
}

func Test_agent_FetchDocumentBranchHistoryEntry(t *testing.T) {
	type tcase struct {
		ID             xid.ID
		BranchID       xid.ID
		OrganizationID string
		Result         history.Entry
		Err            error
	}

	// prep returns a kept entry of a branch with a sibling branch.
	prep := func(t *testing.T, db *DB) (history.Entry, *document.Document, *document.Document) {
		t.Helper()

		branches := prepDocumentBranches(t, db, 2, nil)

		return prepHistoryEntries(t, db, branches[0], 1)[0], branches[0], branches[1]
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Non-existent entry": func(t *testing.T, db *DB) tcase {
			_, branch, _ := prep(t, db)

			return tcase{
				ID:             xid.New(),
				BranchID:       branch.BranchID,
				OrganizationID: branch.OrganizationID,
				Err:            sql.ErrNoRows,
			}
		},
		"Entry of another branch": func(t *testing.T, db *DB) tcase {
			e, _, sibling := prep(t, db)

			return tcase{
				ID:             e.ID,
				BranchID:       sibling.BranchID,
				OrganizationID: sibling.OrganizationID,
				Err:            sql.ErrNoRows,
			}
		},
		"Entry of another organization": func(t *testing.T, db *DB) tcase {
			e, branch, _ := prep(t, db)

			return tcase{
				ID:             e.ID,
				BranchID:       branch.BranchID,
				OrganizationID: prepOrganizations(t, db, 1)[0],
				Err:            sql.ErrNoRows,
			}
		},
		"Successful fetch": func(t *testing.T, db *DB) tcase {
			e, branch, _ := prep(t, db)

			return tcase{
				ID:             e.ID,
				BranchID:       branch.BranchID,
				OrganizationID: branch.OrganizationID,
				Result:         e,
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			res, err := db.FetchDocumentBranchHistoryEntry(t.Context(), c.ID, c.BranchID, c.OrganizationID)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			require.NotNil(t, res)
			assertHistoryEntryEqual(t, c.Result, *res)
		})
	}
}

func Test_agent_FetchDocumentsByBranchIDs(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		BranchIDs        []xid.ID
		OrganizationID   string
		Result           []document.Document
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(_ *testing.T, _ *DB) tcase {
			return tcase{
				CancelledContext: true,
				BranchIDs:        []xid.ID{xid.New()},
				OrganizationID:   "org",
				Err:              assert.AnError,
			}
		},
		"No ids": func(_ *testing.T, _ *DB) tcase {
			return tcase{
				OrganizationID: "org",
				Result:         []document.Document{},
			}
		},
		"Other organizations and unknown ids are left out": func(t *testing.T, db *DB) tcase {
			branches := prepDocumentBranches(t, db, 2, nil)
			other := prepDocuments(t, db, 1, nil)[0]

			return tcase{
				BranchIDs: []xid.ID{
					branches[0].BranchID,
					branches[1].BranchID,
					other.BranchID,
					xid.New(),
				},
				OrganizationID: branches[0].OrganizationID,
				Result:         []document.Document{*branches[0], *branches[1]},
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if c.CancelledContext {
				cancel()
			}

			res, err := db.FetchDocumentsByBranchIDs(ctx, c.BranchIDs, c.OrganizationID)
			testutil.AssertEqualError(t, c.Err, err)

			slices.SortFunc(res, func(a, b document.Document) int {
				return a.BranchID.Compare(b.BranchID)
			})

			testutil.AssertFilterEqual(t, c.Result, res)
		})
	}
}

func Test_agent_FetchDocumentBranchesUnsafe(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		DocumentID       xid.ID
		Result           []document.BranchSummary
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(_ *testing.T, _ *DB) tcase {
			return tcase{
				CancelledContext: true,
				DocumentID:       xid.New(),
				Err:              assert.AnError,
			}
		},
		"No branches": func(_ *testing.T, _ *DB) tcase {
			return tcase{
				DocumentID: xid.New(),
				Result:     []document.BranchSummary{},
			}
		},
		"No organization scoping applied": func(t *testing.T, db *DB) tcase {
			doc := prepDocuments(t, db, 1, nil)[0]

			return tcase{
				DocumentID: doc.ID,
				Result: []document.BranchSummary{
					{
						BranchID:      doc.BranchID,
						DocumentID:    doc.ID,
						BranchName:    doc.BranchName,
						DocumentName:  doc.DocumentName,
						Icon:          doc.Icon,
						Protected:     doc.Protected,
						Default:       doc.Default,
						CreatedAt:     doc.CreatedAt,
						CreatedBy:     doc.CreatedBy,
						UpdatedAt:     doc.UpdatedAt,
						LastUpdatedBy: doc.LastUpdatedBy,
					},
				},
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if c.CancelledContext {
				cancel()
			}

			res, err := db.FetchDocumentBranchesUnsafe(ctx, c.DocumentID)
			testutil.AssertEqualError(t, c.Err, err)
			testutil.AssertFilterEqual(t, c.Result, res)
		})
	}
}

func Test_agent_FetchDocumentBranchUnsafe(t *testing.T) {
	type tcase struct {
		DocumentID xid.ID
		BranchID   xid.ID
		Result     *document.Document
		Err        error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Non-existent branch": func(t *testing.T, db *DB) tcase {
			doc := prepDocuments(t, db, 1, nil)[0]

			return tcase{
				DocumentID: doc.ID,
				BranchID:   xid.New(),
				Err:        sql.ErrNoRows,
			}
		},
		"Branch of another document": func(t *testing.T, db *DB) tcase {
			branch := prepDocumentBranches(t, db, 1, nil)[0]
			other := prepDocuments(t, db, 1, func(_ int, doc *document.Document) {
				doc.OrganizationID = branch.OrganizationID
			})[0]

			return tcase{
				DocumentID: other.ID,
				BranchID:   branch.BranchID,
				Err:        sql.ErrNoRows,
			}
		},
		"No organization scoping applied": func(t *testing.T, db *DB) tcase {
			branch := prepDocumentBranches(t, db, 1, nil)[0]

			return tcase{
				DocumentID: branch.ID,
				BranchID:   branch.BranchID,
				Result:     branch,
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			res, err := db.FetchDocumentBranchUnsafe(t.Context(), c.DocumentID, c.BranchID)
			testutil.AssertEqualError(t, c.Err, err)
			testutil.AssertFilterEqual(t, c.Result, res)
		})
	}
}

func Test_agent_FetchDocumentUnsafeByBranchID(t *testing.T) {
	type tcase struct {
		BranchID xid.ID
		Result   *document.Document
		Err      error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Non-existent branch": func(_ *testing.T, _ *DB) tcase {
			return tcase{
				BranchID: xid.New(),
				Err:      sql.ErrNoRows,
			}
		},
		"No organization scoping applied": func(t *testing.T, db *DB) tcase {
			branch := prepDocumentBranches(t, db, 1, nil)[0]

			return tcase{
				BranchID: branch.BranchID,
				Result:   branch,
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			res, err := db.FetchDocumentUnsafeByBranchID(t.Context(), c.BranchID)
			testutil.AssertEqualError(t, c.Err, err)
			testutil.AssertFilterEqual(t, c.Result, res)
		})
	}
}

func Test_agent_FetchDocumentBranchesAfter(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		After            xid.ID
		Limit            int
		Result           []document.Document
		Err              error
	}

	// prepBranches prepares two documents of different organizations and
	// three extra branches across them. Each document comes with its own
	// default branch, so it returns five, in id order.
	prepBranches := func(t *testing.T, db *DB) []document.Document {
		t.Helper()

		docs := prepDocuments(t, db, 2, nil)

		branches := prepDocumentBranches(t, db, 3, func(i int, doc *document.Document) {
			doc.ID = docs[i/2].ID
			doc.OrganizationID = docs[i/2].OrganizationID
		})

		res := []document.Document{*docs[0], *docs[1], *branches[0], *branches[1], *branches[2]}

		slices.SortFunc(res, func(a, b document.Document) int {
			return a.BranchID.Compare(b.BranchID)
		})

		return res
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(_ *testing.T, _ *DB) tcase {
			return tcase{
				CancelledContext: true,
				Limit:            10,
				Err:              assert.AnError,
			}
		},
		"No branches": func(_ *testing.T, _ *DB) tcase {
			return tcase{
				Limit:  10,
				Result: []document.Document{},
			}
		},
		"Every branch across organizations in id order": func(t *testing.T, db *DB) tcase {
			return tcase{
				Limit:  10,
				Result: prepBranches(t, db),
			}
		},
		"First page": func(t *testing.T, db *DB) tcase {
			all := prepBranches(t, db)

			return tcase{
				Limit:  2,
				Result: all[:2],
			}
		},
		"Rest after the last id of a page": func(t *testing.T, db *DB) tcase {
			all := prepBranches(t, db)

			return tcase{
				After:  all[1].BranchID,
				Limit:  10,
				Result: all[2:],
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if c.CancelledContext {
				cancel()
			}

			res, err := db.FetchDocumentBranchesAfter(ctx, c.After, c.Limit)
			testutil.AssertEqualError(t, c.Err, err)
			testutil.AssertFilterEqual(t, c.Result, res)
		})
	}
}

// prepHistoryEntries writes count ordinary entries of the document's branch,
// one per aggregation bucket so each lands as its own row, oldest first.
func prepHistoryEntries(t *testing.T, db *DB, doc *document.Document, count int) []history.Entry {
	t.Helper()

	res := make([]history.Entry, count)
	base := timeutil.Now().Truncate(time.Second)

	for i := range count {
		entry := history.NewEntry(*doc,
			base.Add(-time.Duration(count-i)*time.Hour),
			null.String{},
			history.Hooks{},
			false,
		)

		// an entry equal to the newest one would not be written.
		entry.DocumentName += " " + strconv.Itoa(i)

		insertHistoryEntry(t, db, entry)

		res[i] = entry
	}

	return res
}

// insertHistoryEntry writes the entry through
// insertDocumentBranchHistoryEntry in a transaction of its own.
func insertHistoryEntry(t *testing.T, db *DB, entry history.Entry) {
	t.Helper()

	require.NoError(t, sqlutil.WrapTx(t.Context(), db.sql, func(tx *sqlx.Tx) error {
		_, err := db.insertDocumentBranchHistoryEntry(t.Context(), tx, entry)

		return err
	}))
}

// assertHistoryEntryEqual compares two entries, matching hook settings as
// JSON since jsonb normalises their spacing. The checksum is expected to
// be exp.Sum().
func assertHistoryEntryEqual(t *testing.T, exp, got history.Entry) {
	t.Helper()

	require.Len(t, got.Hooks, len(exp.Hooks))

	checksum, err := exp.Sum()
	require.NoError(t, err)

	exp.Checksum = checksum

	// the hook slices are cloned: cases share their definitions and the
	// subtests run in parallel.
	exp.Hooks = slices.Clone(exp.Hooks)
	got.Hooks = slices.Clone(got.Hooks)

	for i := range exp.Hooks {
		assert.JSONEq(t, string(exp.Hooks[i].Settings), string(got.Hooks[i].Settings))

		exp.Hooks[i].Settings = nil
		got.Hooks[i].Settings = nil
	}

	assert.Equal(t, exp, got)
}

// countHistoryEntries returns how many entries the branch currently has.
func countHistoryEntries(t *testing.T, db *DB, branchID xid.ID) int {
	t.Helper()

	q, args := db.builder.Select("COUNT(*)").
		From("document_branch_history_entries").
		Where(sq.Eq{"fk_branch_id": branchID}).
		MustSql()

	var count int

	require.NoError(t, db.sql.Get(&count, q, args...))

	return count
}

func Test_agent_fetchDocumentBranchHistoryPredecessors(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		IDs              []string
		OrganizationID   string
		Result           map[string]null.String
		Err              error
	}

	// prep returns the entries of one branch, oldest first. Its sibling
	// gets entries with the same times first, so their ids sort lower.
	prep := func(t *testing.T, db *DB) ([]history.Entry, string) {
		t.Helper()

		branches := prepDocumentBranches(t, db, 2, nil)
		prepHistoryEntries(t, db, branches[1], 3)

		return prepHistoryEntries(t, db, branches[0], 3), branches[0].OrganizationID
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Error returned by the read": func(t *testing.T, db *DB) tcase {
			s, orgID := prep(t, db)

			return tcase{
				CancelledContext: true,
				IDs:              []string{s[0].ID.String()},
				OrganizationID:   orgID,
				Err:              assert.AnError,
			}
		},
		"Entries of another organization": func(t *testing.T, db *DB) tcase {
			s, _ := prep(t, db)

			return tcase{
				IDs:            []string{s[0].ID.String(), s[1].ID.String()},
				OrganizationID: prepOrganizations(t, db, 1)[0],
				Result:         map[string]null.String{},
			}
		},
		"Each kept entry maps to the one before it on its branch": func(t *testing.T, db *DB) tcase {
			s, orgID := prep(t, db)

			return tcase{
				IDs:            []string{s[0].ID.String(), s[2].ID.String(), xid.New().String()},
				OrganizationID: orgID,
				Result: map[string]null.String{
					s[0].ID.String(): {},
					s[2].ID.String(): null.StringFrom(s[1].ID.String()),
				},
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if c.CancelledContext {
				cancel()
			}

			res, err := db.fetchDocumentBranchHistoryPredecessors(ctx, c.IDs, c.OrganizationID)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_agent_trimDocumentBranchHistoryEntries(t *testing.T) {
	cc := map[string]struct {
		Max       uint64
		Remaining int
	}{
		"Zero keeps every entry": {
			Max:       0,
			Remaining: 4,
		},
		"Only the newest entries survive": {
			Max:       2,
			Remaining: 2,
		},
		"Limit above the count changes nothing": {
			Max:       10,
			Remaining: 4,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			doc := prepDocuments(t, db, 1, nil)[0]

			entries := prepHistoryEntries(t, db, doc, 4)

			db.opts.MaxDocumentHistoryEntries = c.Max

			require.NoError(t, db.trimDocumentBranchHistoryEntries(t.Context(), db.sql, doc.BranchID))
			assert.Equal(t, c.Remaining, countHistoryEntries(t, db, doc.BranchID))

			if c.Max == 0 || c.Remaining == len(entries) {
				return
			}

			// the survivors are the newest ones.
			var ids []xid.ID

			q, args := db.builder.Select("id").
				From("document_branch_history_entries").
				Where(sq.Eq{"fk_branch_id": doc.BranchID}).
				MustSql()

			require.NoError(t, db.sql.Select(&ids, q, args...))
			assert.ElementsMatch(t, []xid.ID{entries[2].ID, entries[3].ID}, ids)
		})
	}
}

func Test_agent_insertDocumentBranchHistoryEntry(t *testing.T) {
	type tcase struct {
		Entry history.Entry
		// Rows is how many entries the branch holds afterwards.
		Rows int
		// Newest is the entry the branch's newest row is expected to
		// equal afterwards.
		Newest history.Entry
		Err    error
	}

	base := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	hooks := history.Hooks{
		{
			Type:     hook.TypeURLWatcher,
			BlockID:  null.StringFrom("b1"),
			Settings: processor.Settings(`{"url":"https://example.com"}`),
		},
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Non-existent branch": func(t *testing.T, db *DB) tcase {
			doc := prepDocuments(t, db, 1, nil)[0]
			doc.BranchID = xid.New()

			return tcase{
				Entry: history.NewEntry(*doc, base, null.String{}, hooks, false),
				Err:   assert.AnError,
			}
		},
		"First entry of a branch": func(t *testing.T, db *DB) tcase {
			doc := prepDocuments(t, db, 1, nil)[0]
			user := prepUsers(t, db, 1)[0]

			entry := history.NewEntry(*doc, base.Add(5*time.Minute), null.StringFrom(user), hooks, false)

			return tcase{
				Entry:  entry,
				Rows:   1,
				Newest: entry,
			}
		},
		"Edit in the same bucket updates the entry in place": func(t *testing.T, db *DB) tcase {
			doc := prepDocuments(t, db, 1, nil)[0]
			user := prepUsers(t, db, 1)[0]

			first := history.NewEntry(*doc, base.Add(5*time.Minute), null.String{}, history.Hooks{}, false)
			insertHistoryEntry(t, db, first)

			doc.DocumentName = "Renamed"
			doc.Icon = "📕"
			doc.Content.Content[0].Text = "Edited."

			entry := history.NewEntry(*doc, base.Add(29*time.Minute), null.StringFrom(user), hooks, false)

			newest := entry
			newest.ID = first.ID
			newest.CreatedAt = first.CreatedAt

			return tcase{
				Entry:  entry,
				Rows:   1,
				Newest: newest,
			}
		},
		"System edit in the same bucket keeps the author": func(t *testing.T, db *DB) tcase {
			doc := prepDocuments(t, db, 1, nil)[0]
			user := prepUsers(t, db, 1)[0]

			first := history.NewEntry(*doc, base.Add(5*time.Minute), null.StringFrom(user), history.Hooks{}, false)
			insertHistoryEntry(t, db, first)

			doc.Content.Content[0].Text = "Edited by the system."

			entry := history.NewEntry(*doc, base.Add(10*time.Minute), null.String{}, history.Hooks{}, false)

			newest := entry
			newest.ID = first.ID
			newest.CreatedAt = first.CreatedAt
			newest.LastUpdatedBy = null.StringFrom(user)

			return tcase{
				Entry:  entry,
				Rows:   1,
				Newest: newest,
			}
		},
		"Edit in the next bucket inserts": func(t *testing.T, db *DB) tcase {
			doc := prepDocuments(t, db, 1, nil)[0]

			first := history.NewEntry(*doc, base.Add(5*time.Minute), null.String{}, history.Hooks{}, false)
			insertHistoryEntry(t, db, first)

			entry := history.NewEntry(*doc, base.Add(31*time.Minute), null.String{}, hooks, false)

			return tcase{
				Entry:  entry,
				Rows:   2,
				Newest: entry,
			}
		},
		"Entry equal to the newest one is skipped": func(t *testing.T, db *DB) tcase {
			doc := prepDocuments(t, db, 1, nil)[0]
			user := prepUsers(t, db, 1)[0]

			first := history.NewEntry(*doc, base.Add(5*time.Minute), null.String{}, hooks, true)
			insertHistoryEntry(t, db, first)

			entry := history.NewEntry(*doc, base.Add(2*time.Hour), null.StringFrom(user), hooks, false)

			return tcase{
				Entry:  entry,
				Rows:   1,
				Newest: first,
			}
		},
		"Equal entry in the same bucket keeps the newest untouched": func(t *testing.T, db *DB) tcase {
			doc := prepDocuments(t, db, 1, nil)[0]
			user := prepUsers(t, db, 1)[0]

			first := history.NewEntry(*doc, base.Add(5*time.Minute), null.StringFrom(user), hooks, false)
			insertHistoryEntry(t, db, first)

			entry := history.NewEntry(*doc, base.Add(10*time.Minute), null.String{}, hooks, false)

			return tcase{
				Entry:  entry,
				Rows:   1,
				Newest: first,
			}
		},
		"Boundary entry equal to the newest one inserts": func(t *testing.T, db *DB) tcase {
			doc := prepDocuments(t, db, 1, nil)[0]

			first := history.NewEntry(*doc, base.Add(5*time.Minute), null.String{}, hooks, false)
			insertHistoryEntry(t, db, first)

			entry := history.NewEntry(*doc, base.Add(6*time.Minute), null.String{}, hooks, true)

			return tcase{
				Entry:  entry,
				Rows:   2,
				Newest: entry,
			}
		},
		"Boundary entry in an occupied bucket inserts": func(t *testing.T, db *DB) tcase {
			doc := prepDocuments(t, db, 1, nil)[0]

			first := history.NewEntry(*doc, base.Add(5*time.Minute), null.String{}, history.Hooks{}, false)
			insertHistoryEntry(t, db, first)

			entry := history.NewEntry(*doc, base.Add(6*time.Minute), null.String{}, hooks, true)

			return tcase{
				Entry:  entry,
				Rows:   2,
				Newest: entry,
			}
		},
		"Edit after a boundary in the same bucket inserts": func(t *testing.T, db *DB) tcase {
			doc := prepDocuments(t, db, 1, nil)[0]

			boundary := history.NewEntry(*doc, base.Add(5*time.Minute), null.String{}, history.Hooks{}, true)
			insertHistoryEntry(t, db, boundary)

			entry := history.NewEntry(*doc, base.Add(6*time.Minute), null.String{}, hooks, false)

			return tcase{
				Entry:  entry,
				Rows:   2,
				Newest: entry,
			}
		},
		"Insert trims the branch down to the retained entries": func(t *testing.T, db *DB) tcase {
			doc := prepDocuments(t, db, 1, nil)[0]

			prepHistoryEntries(t, db, doc, 3)

			db.opts.MaxDocumentHistoryEntries = 2

			entry := history.NewEntry(*doc, timeutil.Now().Truncate(time.Second), null.String{}, hooks, false)

			return tcase{
				Entry:  entry,
				Rows:   2,
				Newest: entry,
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			var id xid.ID

			err := sqlutil.WrapTx(t.Context(), db.sql, func(tx *sqlx.Tx) error {
				var ierr error

				id, ierr = db.insertDocumentBranchHistoryEntry(t.Context(), tx, c.Entry)

				return ierr
			})
			testutil.RequireEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Rows, countHistoryEntries(t, db, c.Entry.BranchID))

			newest, err := db.fetchNewestDocumentBranchHistoryEntry(t.Context(), db.sql, c.Entry.BranchID)
			require.NoError(t, err)
			require.NotNil(t, newest)
			assertHistoryEntryEqual(t, c.Newest, *newest)
			assert.Equal(t, newest.ID, id)
		})
	}
}

func Test_agent_RecordDocumentBranchHistoryEntry(t *testing.T) {
	type tcase struct {
		// Tx, when set, is the transaction the record runs in. It is
		// committed afterwards.
		Tx *Tx
		// OtherTx, when set, records the same branch at the same time.
		OtherTx        *Tx
		BranchID       xid.ID
		OrganizationID string
		By             null.String
		Boundary       bool
		// Rows is how many entries the branch holds afterwards.
		Rows int
		// Newest is the entry the branch's newest row is expected to
		// equal afterwards, apart from its id and times.
		Newest history.Entry
		Err    error
	}

	// prepBranch returns a branch whose content holds block "b1" and the
	// hooks fn describes on it, fetched back so they match what a record
	// reads.
	prepBranch := func(t *testing.T, db *DB, count int, fn func(int, *hook.Hook)) (*document.Document, []hook.Hook) {
		t.Helper()

		branch := prepDocumentBranches(t, db, 1, func(_ int, doc *document.Document) {
			doc.Content.Content[0].Attrs = document.Attributes{document.AttrUID: "b1"}
		})[0]

		hooks := prepDocumentHooks(t, db, count, func(i int, hk *hook.Hook) {
			hk.DocumentID = null.ValueFrom(branch.ID)
			hk.OrganizationID = null.StringFrom(branch.OrganizationID)
			hk.BranchID = null.ValueFrom(branch.BranchID)
			hk.BlockID = null.StringFrom("b1")
			hk.CreatedAt = hk.CreatedAt.Add(time.Duration(i) * time.Second)

			if fn != nil {
				fn(i, hk)
			}
		})

		doc, err := db.FetchDocumentUnsafeByBranchID(t.Context(), branch.BranchID)
		require.NoError(t, err)

		return doc, hooks
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Branch of another organization": func(t *testing.T, db *DB) tcase {
			doc, _ := prepBranch(t, db, 1, nil)

			return tcase{
				BranchID:       doc.BranchID,
				OrganizationID: "other",
				Err:            sql.ErrNoRows,
			}
		},
		"Ordinary entry lists the hooks its content holds": func(t *testing.T, db *DB) tcase {
			doc, hooks := prepBranch(t, db, 4, func(i int, hk *hook.Hook) {
				switch i {
				case 1:
					// soft-deleted, but its block is in the content, so it
					// is kept.
					hk.SoftDeletedAt = null.TimeFrom(timeutil.Now())
				case 2:
					// its block is not in the content, so it is left out.
					hk.BlockID = null.StringFrom("removed")
				case 3:
					hk.BlockID = null.String{}
				}
			})
			user := prepUsers(t, db, 1)[0]

			return tcase{
				BranchID:       doc.BranchID,
				OrganizationID: doc.OrganizationID,
				By:             null.StringFrom(user),
				Rows:           1,
				Newest: history.NewEntry(
					*doc,
					time.Time{},
					null.StringFrom(user),
					history.NewHooks(*doc, []hook.Hook{hooks[0], hooks[1], hooks[3]}),
					false,
				),
			}
		},
		"Boundary entry adds its own row": func(t *testing.T, db *DB) tcase {
			doc, hooks := prepBranch(t, db, 1, nil)

			insertHistoryEntry(t, db, history.NewEntry(*doc, timeutil.Now(), null.String{}, history.Hooks{}, false))

			return tcase{
				BranchID:       doc.BranchID,
				OrganizationID: doc.OrganizationID,
				Boundary:       true,
				Rows:           2,
				Newest:         history.NewEntry(*doc, time.Time{}, null.String{}, history.NewHooks(*doc, hooks), true),
			}
		},
		// a persist records inside the transaction that wrote the branch,
		// so the entry has to hold that write.
		"Inside a transaction the entry holds its write": func(t *testing.T, db *DB) tcase {
			doc, hooks := prepBranch(t, db, 1, nil)

			tx, err := sqlutil.BeginTx[*Tx](t.Context(), db)
			require.NoError(t, err)

			doc.Content.Content[0].Text = "Written in the transaction."

			require.NoError(t, tx.UpdateDocument(t.Context(), *doc))

			return tcase{
				Tx:             tx,
				BranchID:       doc.BranchID,
				OrganizationID: doc.OrganizationID,
				Rows:           1,
				Newest:         history.NewEntry(*doc, time.Time{}, null.String{}, history.NewHooks(*doc, hooks), false),
			}
		},
		// each insert share-locks the branch row through its foreign key,
		// before either transaction records.
		"Two transactions that each added a hook": func(t *testing.T, db *DB) tcase {
			doc, hooks := prepBranch(t, db, 1, nil)
			txs := make([]*Tx, 2)

			for i := range txs {
				tx, err := sqlutil.BeginTx[*Tx](t.Context(), db)
				require.NoError(t, err)

				hk := hooks[0]
				hk.ID = xid.New()
				hk.CrossBranchID = xid.New()
				hk.CreatedAt = hk.CreatedAt.Add(time.Duration(i+1) * time.Second)

				require.NoError(t, tx.InsertDocumentHook(t.Context(), hk))

				txs[i] = tx

				hooks = append(hooks, hk)
			}

			return tcase{
				Tx:             txs[0],
				OtherTx:        txs[1],
				BranchID:       doc.BranchID,
				OrganizationID: doc.OrganizationID,
				Rows:           1,
				Newest:         history.NewEntry(*doc, time.Time{}, null.String{}, history.NewHooks(*doc, hooks), false),
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			record := db.RecordDocumentBranchHistoryEntry

			// deferred first so it runs last: the other record may wait
			// for Tx to roll back.
			supv := xync.NewSupervisor()
			defer supv.Wait()

			if c.Tx != nil {
				defer c.Tx.Rollback() //nolint:errcheck // error provides no meaningful info

				record = c.Tx.RecordDocumentBranchHistoryEntry
			}

			before := timeutil.Now().Truncate(time.Microsecond)

			var otherErr error

			if c.OtherTx != nil {
				defer c.OtherTx.Rollback() //nolint:errcheck // error provides no meaningful info

				supv.Go(func(ctx context.Context) {
					_, otherErr = c.OtherTx.RecordDocumentBranchHistoryEntry(ctx, c.BranchID, c.OrganizationID, c.By, c.Boundary)
					if otherErr == nil {
						otherErr = c.OtherTx.Commit()
					}
				})
			}

			id, err := record(t.Context(), c.BranchID, c.OrganizationID, c.By, c.Boundary)
			testutil.RequireEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			if c.Tx != nil {
				require.NoError(t, c.Tx.Commit())
			}

			supv.Wait()
			require.NoError(t, otherErr)

			assert.Equal(t, c.Rows, countHistoryEntries(t, db, c.BranchID))

			newest, err := db.fetchNewestDocumentBranchHistoryEntry(t.Context(), db.sql, c.BranchID)
			require.NoError(t, err)
			require.NotNil(t, newest)
			assert.False(t, newest.CreatedAt.Before(before))
			assert.Equal(t, newest.ID, id)

			exp := c.Newest
			exp.ID = newest.ID
			exp.CreatedAt = newest.CreatedAt
			exp.UpdatedAt = newest.UpdatedAt
			assertHistoryEntryEqual(t, exp, *newest)
		})
	}
}

func Test_agent_fetchDocumentBranchHistoryHooks(t *testing.T) {
	type tcase struct {
		Context  context.Context
		BranchID xid.ID
		Result   []hook.Hook
		Err      error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(_ *testing.T, _ *DB) tcase {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			return tcase{
				Context:  ctx,
				BranchID: xid.New(),
				Err:      assert.AnError,
			}
		},
		"Branch without hooks": func(_ *testing.T, _ *DB) tcase {
			return tcase{
				Context:  t.Context(),
				BranchID: xid.New(),
				Result:   []hook.Hook{},
			}
		},
		"Soft deleted hooks are included": func(t *testing.T, db *DB) tcase {
			hooks := prepDocumentHooks(t, db, 2, func(i int, hk *hook.Hook) {
				hk.CreatedAt = hk.CreatedAt.Add(time.Duration(i) * time.Second)

				if i == 1 {
					hk.SoftDeletedAt = null.TimeFrom(timeutil.Now().Truncate(time.Second))
				}
			})

			return tcase{
				Context:  t.Context(),
				BranchID: hooks[0].BranchID.V,
				Result:   hooks,
			}
		},
		"Hooks of another branch are excluded": func(t *testing.T, db *DB) tcase {
			hooks := prepDocumentHooks(t, db, 1, nil)
			prepDocumentHooks(t, db, 1, nil)

			return tcase{
				Context:  t.Context(),
				BranchID: hooks[0].BranchID.V,
				Result:   hooks,
			}
		},
		"Ordered by creation time then id": func(t *testing.T, db *DB) tcase {
			ids := []xid.ID{xid.New(), xid.New()}

			hooks := prepDocumentHooks(t, db, 3, func(i int, hk *hook.Hook) {
				switch i {
				case 0:
					hk.CreatedAt = hk.CreatedAt.Add(time.Second)
				case 1:
					hk.ID = ids[1]
				case 2:
					hk.ID = ids[0]
				}
			})

			return tcase{
				Context:  t.Context(),
				BranchID: hooks[0].BranchID.V,
				Result:   []hook.Hook{hooks[2], hooks[1], hooks[0]},
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			res, err := db.fetchDocumentBranchHistoryHooks(c.Context, db.sql, c.BranchID)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			testutil.AssertFilterEqual(t, c.Result, res)
		})
	}
}

func Test_agent_fetchNewestDocumentBranchHistoryEntry(t *testing.T) {
	type tcase struct {
		BranchID xid.ID
		Result   *history.Entry
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"No entries": func(t *testing.T, db *DB) tcase {
			doc := prepDocuments(t, db, 1, nil)[0]

			return tcase{
				BranchID: doc.BranchID,
			}
		},
		"Newest of several": func(t *testing.T, db *DB) tcase {
			doc := prepDocuments(t, db, 1, nil)[0]
			entries := prepHistoryEntries(t, db, doc, 3)

			return tcase{
				BranchID: doc.BranchID,
				Result:   &entries[2],
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			res, err := db.fetchNewestDocumentBranchHistoryEntry(t.Context(), db.sql, c.BranchID)
			require.NoError(t, err)

			if c.Result == nil {
				assert.Nil(t, res)
				return
			}

			require.NotNil(t, res)
			assertHistoryEntryEqual(t, *c.Result, *res)
		})
	}
}
