package db

import (
	"context"
	"database/sql"
	"strconv"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	sq "github.com/Masterminds/squirrel"
	"github.com/guregu/null/v5"
	"github.com/jmoiron/sqlx"
	"github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	"github.com/oxynote/oxynote/server/core/internal/document/file"
	"github.com/oxynote/oxynote/server/core/internal/document/hook"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/sqlutil"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/oxynote/oxynote/server/core/pkg/timeutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func prepDocuments(t *testing.T, db *DB, count int, fn func(int, *document.Document)) []*document.Document {
	t.Helper()

	res := make([]*document.Document, count)

	now := timeutil.Now().Truncate(time.Second)

	for i := range count {
		doc := &document.Document{
			ID:           xid.New(),
			BranchID:     xid.New(),
			BranchName:   document.DefaultBranch,
			Default:      true,
			DocumentName: "Test Document " + strconv.Itoa(i),
			Icon:         "icon-test",
			Content: document.RootBlock{
				Type: document.BlockNodeDoc,
				Content: []document.Block{
					{
						Type: "paragraph",
						Text: "This is a test document content.",
					},
				},
			},
			RawContent: []byte("This is a test document content."),
			CreatedAt:  now,
			UpdatedAt:  now,
		}

		if fn != nil {
			fn(i, doc)
		}

		if doc.OrganizationID == "" {
			doc.OrganizationID = prepOrganizations(t, db, 1)[0]
		}

		res[i] = doc

		// Insert into documents table (structural fields only).
		q, args := db.builder.Insert("documents").
			SetMap(map[string]any{
				"id":                 doc.ID,
				"sort_index":         i,
				"fk_organization_id": doc.OrganizationID,
				"fk_parent_id":       doc.ParentID,
				"created_at":         doc.CreatedAt,
				"fk_created_by":      doc.CreatedBy,
				"updated_at":         doc.UpdatedAt,
				"fk_last_updated_by": doc.LastUpdatedBy,
			}).MustSql()

		_, err := db.sql.Exec(q, args...)
		require.NoError(t, err)

		// Insert into document_branches table.
		q, args = db.builder.Insert("document_branches").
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

		_, err = db.sql.Exec(q, args...)
		require.NoError(t, err)
	}

	return res
}

func Test_agent_InsertDocument(t *testing.T) {
	t.Parallel()

	db := prepTempDB(t)
	doc := *prepDocuments(t, db, 1, nil)[0]
	actor := document.UserActor(prepUsers(t, db, 1)[0])

	// error - duplicate id
	require.Error(t, db.InsertDocument(t.Context(), actor, doc))
	assertRecorded(t, db, doc.OrganizationID, doc.ID)

	// success
	doc.ID, doc.BranchID = xid.New(), xid.New()
	require.NoError(t, db.InsertDocument(t.Context(), actor, doc))
	assertRecorded(t, db, doc.OrganizationID, doc.ID, activity.NewDocumentCreated(actor, doc))
}

func Test_agent_InsertDuplicatedDocument(t *testing.T) {
	t.Parallel()

	db := prepTempDB(t)
	doc := *prepDocuments(t, db, 1, nil)[0]
	sourceID := doc.ID
	actor := document.UserActor(prepUsers(t, db, 1)[0])

	// error - duplicate id
	require.Error(t, db.InsertDuplicatedDocument(t.Context(), actor, doc, sourceID))
	assertRecorded(t, db, doc.OrganizationID, doc.ID)

	// success
	doc.ID, doc.BranchID = xid.New(), xid.New()
	require.NoError(t, db.InsertDuplicatedDocument(t.Context(), actor, doc, sourceID))
	assertRecorded(t, db, doc.OrganizationID, doc.ID, activity.NewDocumentDuplicated(actor, doc, sourceID))
}

func Test_agent_insertDocument(t *testing.T) {
	now := timeutil.Now().Truncate(time.Second)

	stubDocument := func(organizationID string) document.Document {
		return document.Document{
			ID:             xid.New(),
			OrganizationID: organizationID,
			BranchID:       xid.New(),
			BranchName:     document.DefaultBranch,
			DocumentName:   "Test Document 1",
			Icon:           "icon-test2",
			Content: document.RootBlock{
				Type: document.BlockNodeDoc,
				Content: []document.Block{
					{
						Type: "paragraph",
						Text: "This is a test document content.",
					},
				},
			},
			RawContent: []byte("This is a test document content."),
			CreatedAt:  now,
			UpdatedAt:  now,
		}
	}

	type tcase struct {
		CancelledContext bool
		Actor            document.Actor
		Document         document.Document
		SortIndex        int64
		Hold             func(*testing.T, *sqlx.Tx)
		Check            func(t *testing.T, db *DB)
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			org := prepOrganizations(t, db, 1)[0]

			return tcase{
				CancelledContext: true,
				Document:         stubDocument(org),
				Err:              assert.AnError,
			}
		},
		"Branch insert failure rolls the document back": func(t *testing.T, db *DB) tcase {
			existing := prepDocuments(t, db, 1, nil)[0]

			// reusing the branch id trips the branch primary key, after the
			// documents row has already been inserted.
			doc := *existing
			doc.ID = xid.New()

			return tcase{
				Document: doc,
				Check: func(t *testing.T, db *DB) {
					err := db.CheckDocumentExists(t.Context(), doc.ID, doc.OrganizationID)
					testutil.AssertEqualError(t, sql.ErrNoRows, err)
				},
				Err: assert.AnError,
			}
		},
		"Entry that cannot be stored": func(t *testing.T, db *DB) tcase {
			doc := stubDocument(prepOrganizations(t, db, 1)[0])

			return tcase{
				Actor:    document.UserActor("unknown"),
				Document: doc,
				Check: func(t *testing.T, db *DB) {
					err := db.CheckDocumentExists(t.Context(), doc.ID, doc.OrganizationID)
					testutil.AssertEqualError(t, sql.ErrNoRows, err)
				},
				Err: assert.AnError,
			}
		},
		"Root sort indexes are scoped per organization": func(t *testing.T, db *DB) tcase {
			orgs := prepOrganizations(t, db, 2)

			first := stubDocument(orgs[0])
			require.NoError(t, db.InsertDocument(t.Context(), document.SystemActor(), first))

			second := stubDocument(orgs[0])
			require.NoError(t, db.InsertDocument(t.Context(), document.SystemActor(), second))

			// a second organization starts its own sequence rather than
			// colliding with, or counting, the first one's roots.
			return tcase{
				Document: stubDocument(orgs[1]),
				Check: func(t *testing.T, db *DB) {
					for i, id := range []xid.ID{first.ID, second.ID} {
						var idx int

						q, args := db.builder.Select("sort_index").From("documents").
							Where(sq.Eq{"id": id}).MustSql()

						require.NoError(t, db.sql.Get(&idx, q, args...))
						assert.Equal(t, i, idx)
					}
				},
			}
		},
		"Sibling created while the insert waits": func(t *testing.T, db *DB) tcase {
			org := prepOrganizations(t, db, 1)[0]
			sibling := stubDocument(org)

			return tcase{
				Document:  stubDocument(org),
				SortIndex: 1,
				Hold: func(t *testing.T, tx *sqlx.Tx) {
					t.Helper()

					holdOrganization(t, tx, org)

					_, err := tx.Exec(`
						INSERT INTO documents (id, sort_index, fk_organization_id, created_at, updated_at)
						VALUES ($1, 0, $2, $3, $3)`, sibling.ID, org, sibling.CreatedAt)
					require.NoError(t, err)
				},
			}
		},
		"Gap left by a deleted sibling is skipped over": func(t *testing.T, db *DB) tcase {
			org := prepOrganizations(t, db, 1)[0]

			siblings := make([]document.Document, 2)

			for i := range siblings {
				siblings[i] = stubDocument(org)
				require.NoError(t, db.InsertDocument(t.Context(), document.SystemActor(), siblings[i]))
			}

			_, err := db.DeleteDocument(t.Context(), siblings[0].ID, org)
			require.NoError(t, err)

			// the survivor keeps sort_index 1, so the insert has to land
			// one past it. The sibling count would give the same position.
			return tcase{
				Document:  stubDocument(org),
				SortIndex: 2,
			}
		},
		"Duplicate key": func(t *testing.T, db *DB) tcase {
			org := prepOrganizations(t, db, 1)[0]
			doc := prepDocuments(t, db, 1, func(_ int, ndoc *document.Document) {
				ndoc.OrganizationID = org
			})[0]

			return tcase{
				Document: *doc,
				Err:      assert.AnError,
			}
		},
		"Successful insert": func(t *testing.T, db *DB) tcase {
			org := prepOrganizations(t, db, 1)[0]

			return tcase{
				Document: stubDocument(org),
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			if c.Actor.Kind == "" {
				c.Actor = document.SystemActor()
			}

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if c.CancelledContext {
				cancel()
			}

			entry := activity.NewDocumentCreated(c.Actor, c.Document)

			var err error

			if c.Hold != nil {
				err = runWhileHeld(t, db, c.Hold, func() error {
					return db.insertDocument(ctx, c.Document, entry)
				})
			} else {
				err = db.insertDocument(ctx, c.Document, entry)
			}

			testutil.RequireEqualError(t, c.Err, err)

			if c.Check != nil {
				c.Check(t, db)
			}

			if err != nil {
				return
			}

			var doc document.Document

			q, args := db.selectDocumentWithBranch(db.builder.Select(), document.DefaultBranch).
				Where(sq.Eq{
					"documents.id": c.Document.ID,
				}).
				MustSql()

			err = db.sql.Get(&doc, q, args...)
			require.NoError(t, err)
			assert.Equal(t, c.Document, doc)

			var idx int64

			q, args = db.builder.Select("sort_index").From("documents").
				Where(sq.Eq{"id": c.Document.ID}).MustSql()

			require.NoError(t, db.sql.Get(&idx, q, args...))
			assert.Equal(t, c.SortIndex, idx)
			assertRecorded(t, db, c.Document.OrganizationID, c.Document.ID, entry)
		})
	}
}

func Test_agent_fetchNextSortIndex(t *testing.T) {
	db := prepTempDB(t)
	orgs := prepOrganizations(t, db, 2)
	docs := prepDocuments(t, db, 2, func(_ int, ndoc *document.Document) {
		ndoc.OrganizationID = orgs[0]
	})

	_, err := db.DeleteDocument(t.Context(), docs[0].ID, orgs[0])
	require.NoError(t, err)

	cc := map[string]struct {
		CancelledContext bool
		ParentID         null.Value[xid.ID]
		OrganizationID   string
		Result           int64
		Err              error
	}{
		"Cancelled context": {
			CancelledContext: true,
			OrganizationID:   orgs[0],
			Err:              assert.AnError,
		},
		"Parent without children": {
			ParentID:       null.ValueFrom(docs[1].ID),
			OrganizationID: orgs[0],
		},
		"Organization without documents": {
			OrganizationID: orgs[1],
		},
		"Gap left by a deleted document": {
			OrganizationID: orgs[0],
			Result:         2,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			tx, err := db.sql.BeginTxx(t.Context(), nil)
			require.NoError(t, err)

			defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

			if c.CancelledContext {
				cancel()
			}

			res, err := db.fetchNextSortIndex(ctx, tx, c.ParentID, c.OrganizationID)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_agent_CheckDocumentExists(t *testing.T) {
	db := prepTempDB(t)

	// error - not found
	err := db.CheckDocumentExists(t.Context(), xid.New(), "non-existent-org-id")
	testutil.AssertEqualError(t, sql.ErrNoRows, err)

	// success
	doc := prepDocuments(t, db, 1, nil)[0]

	err = db.CheckDocumentExists(t.Context(), doc.ID, doc.OrganizationID)
	assert.NoError(t, err)
}

func Test_agent_checkDocumentCycle(t *testing.T) {
	db := prepTempDB(t)
	org := prepOrganizations(t, db, 1)[0]

	// the two roots are created together so they get distinct sort indexes.
	roots := prepDocuments(t, db, 2, func(_ int, d *document.Document) {
		d.OrganizationID = org
	})
	root, other := roots[0], roots[1]

	child := prepDocuments(t, db, 1, func(_ int, d *document.Document) {
		d.OrganizationID = org
		d.ParentID = null.ValueFrom(root.ID)
	})[0]
	grandchild := prepDocuments(t, db, 1, func(_ int, d *document.Document) {
		d.OrganizationID = org
		d.ParentID = null.ValueFrom(child.ID)
	})[0]

	type tcase struct {
		Agent          *agent
		ID             xid.ID
		ParentID       xid.ID
		OrganizationID string
		Result         bool
		Err            error
	}

	cc := map[string]tcase{
		"Error returned by the ancestors query": func() tcase {
			a, mock := prepMockDB(t)

			mock.ExpectQuery("WITH RECURSIVE").WillReturnError(assert.AnError)

			return tcase{
				Agent:          a,
				ID:             xid.New(),
				ParentID:       xid.New(),
				OrganizationID: "org-id",
				Err:            assert.AnError,
			}
		}(),
		"Document adopted by itself": {
			ID:       root.ID,
			ParentID: root.ID,
			Result:   true,
		},
		"Document adopted by its child": {
			ID:       root.ID,
			ParentID: child.ID,
			Result:   true,
		},
		"Document adopted by a deeper descendant": {
			ID:       root.ID,
			ParentID: grandchild.ID,
			Result:   true,
		},
		"Document adopted by its own parent": {
			ID:       child.ID,
			ParentID: root.ID,
		},
		"Document adopted by an unrelated document": {
			ID:       root.ID,
			ParentID: other.ID,
		},
		"Parent does not exist": {
			ID:       root.ID,
			ParentID: xid.New(),
		},
		"Parent belongs to another organization": {
			ID:             root.ID,
			ParentID:       child.ID,
			OrganizationID: "other-org-id",
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			organizationID := c.OrganizationID
			if organizationID == "" {
				organizationID = org
			}

			ag := &db.agent

			if c.Agent != nil {
				ag = c.Agent
			}

			res, err := ag.checkDocumentCycle(t.Context(), ag.sql, c.ID, c.ParentID, organizationID)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_agent_FetchDocument(t *testing.T) {
	db := prepTempDB(t)

	// error - not found
	res, err := db.FetchDocument(t.Context(), xid.New(), "non-existent-doc-id", document.DefaultBranch)
	testutil.AssertEqualError(t, sql.ErrNoRows, err)
	assert.Nil(t, res)

	// success
	doc := prepDocuments(t, db, 1, nil)[0]

	res, err = db.FetchDocument(t.Context(), doc.ID, doc.OrganizationID, document.DefaultBranch)
	assert.NoError(t, err)
	assert.Equal(t, doc, res)
}

func Test_agent_UpdateDocumentTree(t *testing.T) {
	prepTree := func(t *testing.T, db *DB) ([]document.Summary, string) {
		t.Helper()

		org := prepOrganizations(t, db, 1)[0]
		docs := prepDocuments(t, db, 3, func(_ int, ndoc *document.Document) {
			ndoc.OrganizationID = org
		})

		exp1 := make([]document.Summary, 0, len(docs))

		// Root documents
		for i, doc := range docs {
			st := document.Summary{
				DocumentName:    doc.DocumentName,
				ID:              doc.ID,
				DefaultBranchID: doc.BranchID,
				Icon:            doc.Icon,
				Protected:       doc.Protected,
			}

			// Children documents
			prepDocuments(t, db, i+1, func(_ int, sdoc *document.Document) {
				sdoc.OrganizationID = org
				sdoc.ParentID = null.ValueFrom(docs[i].ID)

				st.Children = append(st.Children, document.Summary{
					ID:              sdoc.ID,
					DocumentName:    sdoc.DocumentName,
					DefaultBranchID: sdoc.BranchID,
					Icon:            sdoc.Icon,
					Protected:       sdoc.Protected,
				})
			})

			exp1 = append(exp1, st)
		}

		return exp1, org
	}

	type tcase struct {
		Agent          *agent
		Summaries      document.Summaries
		OrganizationID string
		Err            error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Error returned by the document update": func(t *testing.T, _ *DB) tcase {
			a, mock := prepMockDB(t)

			mock.ExpectBegin()
			mock.ExpectQuery("FOR NO KEY UPDATE").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("org-id"))
			mock.ExpectExec("UPDATE documents").WillReturnError(assert.AnError)
			mock.ExpectRollback()

			return tcase{
				Agent:          a,
				Summaries:      document.Summaries{{ID: xid.New()}},
				OrganizationID: "org-id",
				Err:            assert.AnError,
			}
		},
		"Successful swap of root elements": func(t *testing.T, db *DB) tcase {
			exp1, org := prepTree(t, db)
			exp1[0], exp1[1] = exp1[1], exp1[0] // swap root elements

			return tcase{
				Summaries:      exp1,
				OrganizationID: org,
			}
		},
		"Successful swap of children elements": func(t *testing.T, db *DB) tcase {
			exp1, org := prepTree(t, db)
			exp2 := exp1[1].Children
			exp2[0], exp2[1] = exp2[1], exp2[0] // swap children elements

			return tcase{
				Summaries:      exp2,
				OrganizationID: org,
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			ag := &db.agent

			if c.Agent != nil {
				ag = c.Agent
			}

			err := ag.UpdateDocumentTree(t.Context(), c.Summaries, c.OrganizationID)
			testutil.RequireEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			for i, s := range c.Summaries {
				var idx int

				q, args := db.builder.Select("sort_index").From("documents").
					Where(sq.Eq{"id": s.ID}).MustSql()

				require.NoError(t, db.sql.Get(&idx, q, args...))
				assert.Equal(t, i, idx)
			}
		})
	}
}

func Test_agent_MoveDocumentToTop(t *testing.T) {
	type tcase struct {
		Agent          *agent
		Document       document.Document
		OrganizationID string
		Order          []xid.ID
		Err            error
	}

	// prepPages stores a page with three pages under it or beside it, and
	// returns the pages of that level.
	prepPages := func(t *testing.T, db *DB, nested bool) (string, []*document.Document) {
		t.Helper()

		org := prepOrganizations(t, db, 1)[0]
		parent := prepDocuments(t, db, 1, func(_ int, ndoc *document.Document) { ndoc.OrganizationID = org })[0]

		docs := prepDocuments(t, db, 3, func(_ int, ndoc *document.Document) {
			ndoc.OrganizationID = org

			if nested {
				ndoc.ParentID = null.ValueFrom(parent.ID)
			}
		})

		if nested {
			return org, docs
		}

		return org, append([]*document.Document{parent}, docs...)
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Error returned by the document update": func(t *testing.T, _ *DB) tcase {
			a, mock := prepMockDB(t)

			mock.ExpectBegin()
			mock.ExpectQuery("FOR NO KEY UPDATE").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("org-id"))
			mock.ExpectExec("UPDATE documents").WillReturnError(assert.AnError)
			mock.ExpectRollback()

			return tcase{
				Agent:          a,
				OrganizationID: "org-id",
				Err:            assert.AnError,
			}
		},
		"Document of another organization": func(t *testing.T, db *DB) tcase {
			_, docs := prepPages(t, db, true)

			return tcase{
				Document:       *docs[2],
				OrganizationID: prepOrganizations(t, db, 1)[0],
				Err:            errutil.ErrNotFound,
			}
		},
		"Nested document moved first": func(t *testing.T, db *DB) tcase {
			org, docs := prepPages(t, db, true)

			return tcase{
				Document:       *docs[2],
				OrganizationID: org,
				Order:          []xid.ID{docs[2].ID, docs[0].ID, docs[1].ID},
			}
		},
		"Top-level document moved first": func(t *testing.T, db *DB) tcase {
			org, docs := prepPages(t, db, false)

			return tcase{
				Document:       *docs[2],
				OrganizationID: org,
				Order:          []xid.ID{docs[2].ID, docs[0].ID, docs[1].ID, docs[3].ID},
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			ag := &db.agent

			if c.Agent != nil {
				ag = c.Agent
			}

			err := ag.MoveDocumentToTop(t.Context(), c.Document.ID, c.Document.ParentID, c.OrganizationID)
			testutil.RequireEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			tree, err := db.FetchDocumentTreeByDocumentParentID(t.Context(), c.Document.ParentID, c.OrganizationID)
			require.NoError(t, err)

			order := make([]xid.ID, 0, len(tree))
			for _, s := range tree {
				order = append(order, s.ID)
			}

			assert.Equal(t, c.Order, order)
		})
	}
}

func Test_agent_FetchDocumentTree(t *testing.T) {
	db := prepTempDB(t)

	// error - not found
	res, err := db.FetchDocumentTree(t.Context(), "123")
	require.NoError(t, err)
	assert.Empty(t, res)

	org := prepOrganizations(t, db, 1)[0]
	docs := prepDocuments(t, db, 3, func(_ int, ndoc *document.Document) {
		ndoc.OrganizationID = org
	})

	exp1 := make(document.Summaries, 0, len(docs))

	// Root documents
	for i, doc := range docs {
		st := document.Summary{
			DocumentName:    doc.DocumentName,
			ID:              doc.ID,
			DefaultBranchID: doc.BranchID,
			Icon:            doc.Icon,
			Protected:       doc.Protected,
		}

		// Children documents
		prepDocuments(t, db, i+1, func(_ int, sdoc *document.Document) {
			sdoc.OrganizationID = org
			sdoc.ParentID = null.ValueFrom(docs[i].ID)

			st.Children = append(st.Children, document.Summary{
				ID:              sdoc.ID,
				DocumentName:    sdoc.DocumentName,
				DefaultBranchID: sdoc.BranchID,
				Icon:            sdoc.Icon,
				Protected:       sdoc.Protected,
			})
		})

		// Grandchildren documents
		for i, sst := range st.Children {
			prepDocuments(t, db, 2, func(_ int, sdoc *document.Document) {
				sdoc.OrganizationID = org
				sdoc.ParentID = null.ValueFrom(sst.ID)

				sst.Children = append(sst.Children, document.Summary{
					ID:              sdoc.ID,
					DocumentName:    sdoc.DocumentName,
					DefaultBranchID: sdoc.BranchID,
					Icon:            sdoc.Icon,
					Protected:       sdoc.Protected,
				})
			})

			st.Children[i] = sst
		}

		exp1 = append(exp1, st)
	}

	// success
	res, err = db.FetchDocumentTree(t.Context(), org)
	assert.NoError(t, err)
	assert.Equal(t, exp1, res)
}

func Test_agent_fetchDocumentTree(t *testing.T) {
	type tcase struct {
		OrganizationID string
		Check          func(t *testing.T, res document.Summaries)
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		// sort_index drives row order, so the levels arrive interleaved: root,
		// child, grandchild, second child, second grandchild. The second child
		// grows the root's children slice after the first grandchild was
		// already attached to the first child.
		"Grandchildren survive sibling appends": func(t *testing.T, db *DB) tcase {
			org := prepOrganizations(t, db, 1)[0]

			ids := make([]xid.ID, 5)
			for i := range ids {
				ids[i] = xid.New()
			}

			parents := []null.Value[xid.ID]{
				{},
				null.ValueFrom(ids[0]),
				null.ValueFrom(ids[1]),
				null.ValueFrom(ids[0]),
				null.ValueFrom(ids[1]),
			}

			prepDocuments(t, db, len(ids), func(i int, doc *document.Document) {
				doc.ID = ids[i]
				doc.OrganizationID = org
				doc.ParentID = parents[i]
			})

			return tcase{
				OrganizationID: org,
				Check: func(t *testing.T, res document.Summaries) {
					require.Len(t, res, 1)
					assert.Equal(t, ids[0], res[0].ID)

					require.Len(t, res[0].Children, 2)
					assert.Equal(t, ids[1], res[0].Children[0].ID)
					assert.Equal(t, ids[3], res[0].Children[1].ID)

					require.Len(t, res[0].Children[0].Children, 2)
					assert.Equal(t, ids[2], res[0].Children[0].Children[0].ID)
					assert.Equal(t, ids[4], res[0].Children[0].Children[1].ID)
				},
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			res, err := db.FetchDocumentTree(t.Context(), c.OrganizationID)
			require.NoError(t, err)

			c.Check(t, res)
		})
	}
}

func Test_agent_FetchDocumentTreeByDocumentParentID(t *testing.T) {
	db := prepTempDB(t)

	// error - cancelled context
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	res, err := db.FetchDocumentTreeByDocumentParentID(ctx, null.Value[xid.ID]{}, "org-id")
	require.Error(t, err)
	assert.Nil(t, res)

	// success - no documents
	res, err = db.FetchDocumentTreeByDocumentParentID(t.Context(), null.Value[xid.ID]{}, "non-existent-org-id")
	require.NoError(t, err)
	assert.Empty(t, res)

	org := prepOrganizations(t, db, 1)[0]
	roots := prepDocuments(t, db, 2, func(_ int, ndoc *document.Document) {
		ndoc.OrganizationID = org
	})

	exp := make(document.Summaries, 0, len(roots))

	for _, doc := range roots {
		exp = append(exp, document.Summary{
			ID:              doc.ID,
			DocumentName:    doc.DocumentName,
			DefaultBranchID: doc.BranchID,
			Icon:            doc.Icon,
			Protected:       doc.Protected,
		})
	}

	children := prepDocuments(t, db, 2, func(_ int, sdoc *document.Document) {
		sdoc.OrganizationID = org
		sdoc.ParentID = null.ValueFrom(roots[0].ID)
	})

	// success - root documents only, children excluded
	res, err = db.FetchDocumentTreeByDocumentParentID(t.Context(), null.Value[xid.ID]{}, org)
	assert.NoError(t, err)
	assert.Equal(t, exp, res)

	exp = exp[:0]

	for _, doc := range children {
		exp = append(exp, document.Summary{
			ID:              doc.ID,
			DocumentName:    doc.DocumentName,
			DefaultBranchID: doc.BranchID,
			Icon:            doc.Icon,
			Protected:       doc.Protected,
		})
	}

	// success - direct children of the first root
	res, err = db.FetchDocumentTreeByDocumentParentID(t.Context(), null.ValueFrom(roots[0].ID), org)
	assert.NoError(t, err)
	assert.Equal(t, exp, res)
}

func Test_agent_updateDocument(t *testing.T) {
	type tcase struct {
		Agent    *agent
		Document document.Document
		Result   document.Document
		Err      error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Error returned by the document update": func(t *testing.T, _ *DB) tcase {
			a, mock := prepMockDB(t)

			mock.ExpectBegin()
			mock.ExpectExec("UPDATE documents").WillReturnError(assert.AnError)
			mock.ExpectRollback()

			return tcase{
				Agent: a,
				Err:   assert.AnError,
			}
		},
		"Error returned by the branch update": func(t *testing.T, _ *DB) tcase {
			a, mock := prepMockDB(t)

			mock.ExpectBegin()
			mock.ExpectExec("UPDATE documents").WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectExec("UPDATE document_branches").WillReturnError(assert.AnError)
			mock.ExpectRollback()

			return tcase{
				Agent: a,
				Err:   assert.AnError,
			}
		},
		"Branch deleted in the meantime": func(t *testing.T, db *DB) tcase {
			doc := prepDocumentBranches(t, db, 1, nil)[0]

			_, err := db.sql.Exec("DELETE FROM document_branches WHERE id = $1", doc.BranchID)
			require.NoError(t, err)

			return tcase{
				Document: *doc,
				Err:      errutil.ErrNotFound,
			}
		},
		"Branch renamed and protected in the meantime": func(t *testing.T, db *DB) tcase {
			doc := prepDocumentBranches(t, db, 1, nil)[0]

			res := *doc
			res.BranchName = "renamed"
			res.Protected = true

			_, err := db.sql.Exec("UPDATE document_branches SET branch_name = $1, protected = TRUE WHERE id = $2", res.BranchName, doc.BranchID)
			require.NoError(t, err)

			return tcase{
				Document: *doc,
				Result:   res,
			}
		},
		"Successful update": func(t *testing.T, db *DB) tcase {
			doc := prepDocuments(t, db, 1, nil)[0]
			doc.DocumentName = "Updated Document Name"
			doc.UpdatedAt = timeutil.Now().Truncate(time.Second)
			doc.Icon = "updated-icon"

			return tcase{
				Document: *doc,
				Result:   *doc,
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			ag := &db.agent

			if c.Agent != nil {
				ag = c.Agent
			}

			for range 3 {
				err := sqlutil.WrapTx(t.Context(), ag.sql, func(tx *sqlx.Tx) error {
					return ag.updateDocument(t.Context(), tx, c.Document)
				})
				testutil.RequireEqualError(t, c.Err, err)

				if err != nil {
					return
				}
			}

			res, err := db.FetchDocumentByBranchID(t.Context(), c.Document.BranchID, c.Document.OrganizationID)
			require.NoError(t, err)
			testutil.AssertFilterEqual(t, &c.Result, res)
		})
	}
}

func Test_agent_UpdateDocumentParentID(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		ID               xid.ID
		FromID           null.Value[xid.ID]
		ParentID         null.Value[xid.ID]
		OrganizationID   string
		SortIndex        int64
		Err              error
		// Hold, when set, changes rows in a transaction that stays open
		// until the move waits on one of its locks.
		Hold func(*testing.T, *sqlx.Tx)
		// Check, when set, inspects the database after the move, whether
		// it failed or not.
		Check func(*testing.T, *DB)
		// Moved is the data of the move entry a successful move
		// records. Nil means it records none.
		Moved *activity.DocumentMoved
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			doc := prepDocuments(t, db, 1, nil)[0]

			return tcase{
				CancelledContext: true,
				ID:               doc.ID,
				OrganizationID:   doc.OrganizationID,
				Err:              assert.AnError,
			}
		},
		"Successful update to a new parent": func(t *testing.T, db *DB) tcase {
			org := prepOrganizations(t, db, 1)[0]
			docs := prepDocuments(t, db, 2, func(_ int, ndoc *document.Document) {
				ndoc.OrganizationID = org
			})

			return tcase{
				ID:             docs[1].ID,
				ParentID:       null.ValueFrom(docs[0].ID),
				OrganizationID: org,
				Moved: &activity.DocumentMoved{
					Parent: null.ValueFrom(activity.DocumentRef{ID: docs[0].ID}),
				},
			}
		},
		"Same parent changes nothing": func(t *testing.T, db *DB) tcase {
			org := prepOrganizations(t, db, 1)[0]
			parent := prepDocuments(t, db, 1, func(_ int, ndoc *document.Document) {
				ndoc.OrganizationID = org
			})[0]
			child := prepDocuments(t, db, 2, func(_ int, ndoc *document.Document) {
				ndoc.OrganizationID = org
				ndoc.ParentID = null.ValueFrom(parent.ID)
			})[0]

			return tcase{
				ID:             child.ID,
				FromID:         null.ValueFrom(parent.ID),
				ParentID:       null.ValueFrom(parent.ID),
				OrganizationID: org,
			}
		},
		"Successful update to a root document": func(t *testing.T, db *DB) tcase {
			org := prepOrganizations(t, db, 1)[0]
			parent := prepDocuments(t, db, 1, func(_ int, ndoc *document.Document) {
				ndoc.OrganizationID = org
			})[0]
			child := prepDocuments(t, db, 1, func(_ int, ndoc *document.Document) {
				ndoc.OrganizationID = org
				ndoc.ParentID = null.ValueFrom(parent.ID)
			})[0]

			return tcase{
				ID:             child.ID,
				FromID:         null.ValueFrom(parent.ID),
				OrganizationID: org,
				SortIndex:      1,
				Moved:          &activity.DocumentMoved{TopLevel: true},
			}
		},
		"Inheriting document moved to the top level keeps its rules": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			g := prepAccessGroup(t, db, org, "Readers")
			docs := prepAccessChain(t, db, org, 3)
			grants := []access.Grant{
				userGrant(users[0], access.RoleAdmin, true),
				groupGrant(g.ID, access.RoleViewer, false),
			}
			prepAccessRules(t, db, docs[0].ID, org, access.RoleHidden, grants...)

			return tcase{
				ID:             docs[2].ID,
				FromID:         null.ValueFrom(docs[1].ID),
				OrganizationID: org,
				SortIndex:      1,
				Moved:          &activity.DocumentMoved{TopLevel: true},
				Check: func(t *testing.T, db *DB) {
					rules, err := db.FetchDocumentRules(t.Context(), docs[2].ID, org)
					require.NoError(t, err)
					assert.Equal(t, access.Rules{
						SourceDocumentID: docs[2].ID,
						Everyone:         access.RoleHidden,
						Grants:           grants,
					}, rules)
				},
			}
		},
		"Document with rules moved to the top level keeps them": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			docs := prepAccessChain(t, db, org, 2)
			prepAccessRules(t, db, docs[0].ID, org, access.RoleHidden, userGrant(users[0], access.RoleAdmin, true))
			prepAccessRules(t, db, docs[1].ID, org, access.RoleViewer, userGrant(users[0], access.RoleAdmin, true))

			return tcase{
				ID:             docs[1].ID,
				FromID:         null.ValueFrom(docs[0].ID),
				OrganizationID: org,
				SortIndex:      1,
				Moved:          &activity.DocumentMoved{TopLevel: true},
				Check: func(t *testing.T, db *DB) {
					rules, err := db.FetchDocumentRules(t.Context(), docs[1].ID, org)
					require.NoError(t, err)
					assert.Equal(t, access.Rules{
						SourceDocumentID: docs[1].ID,
						Everyone:         access.RoleViewer,
						Grants:           []access.Grant{userGrant(users[0], access.RoleAdmin, true)},
					}, rules)
				},
			}
		},
		"Document of another organization moved to the top level": func(t *testing.T, db *DB) tcase {
			org := prepOrganizations(t, db, 1)[0]
			other, users := prepAccessGroupOrganization(t, db, 1)
			docs := prepAccessChain(t, db, other, 2)
			prepAccessRules(t, db, docs[0].ID, other, access.RoleHidden, userGrant(users[0], access.RoleAdmin, true))

			return tcase{
				ID:             docs[1].ID,
				OrganizationID: org,
				Err:            sql.ErrNoRows,
				Check: func(t *testing.T, db *DB) {
					assert.Equal(t, 0, countDocumentGrants(t, db, docs[1].ID))

					rules, err := db.FetchDocumentRules(t.Context(), docs[1].ID, other)
					require.NoError(t, err)
					assert.Equal(t, docs[0].ID, rules.SourceDocumentID)
				},
			}
		},
		"Document without rules in its chain moved to the top level is hidden": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			docs := prepAccessChain(t, db, org, 2)

			return tcase{
				ID:             docs[1].ID,
				FromID:         null.ValueFrom(docs[0].ID),
				OrganizationID: org,
				SortIndex:      1,
				Moved:          &activity.DocumentMoved{TopLevel: true},
				Check: func(t *testing.T, db *DB) {
					rules, err := db.FetchDocumentRules(t.Context(), docs[1].ID, org)
					require.NoError(t, err)
					assert.Equal(t, access.RoleHidden, rules.Everyone)
				},
			}
		},
		"Parent below the document": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			docs := prepAccessChain(t, db, org, 2)

			return tcase{
				ID:             docs[0].ID,
				ParentID:       null.ValueFrom(docs[1].ID),
				OrganizationID: org,
				Err:            document.ErrInvalidParent,
			}
		},
		"New parent moved below the document while the move waits": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			docs := prepDocuments(t, db, 2, func(_ int, ndoc *document.Document) {
				ndoc.OrganizationID = org
			})

			return tcase{
				ID:             docs[0].ID,
				ParentID:       null.ValueFrom(docs[1].ID),
				OrganizationID: org,
				Err:            document.ErrInvalidParent,
				Hold: func(t *testing.T, tx *sqlx.Tx) {
					t.Helper()

					holdOrganization(t, tx, org)

					_, err := tx.Exec("UPDATE documents SET fk_parent_id = $1 WHERE id = $2", docs[0].ID, docs[1].ID)
					require.NoError(t, err)
				},
			}
		},
		"Document moved while the move waits": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			docs := prepDocuments(t, db, 3, func(_ int, ndoc *document.Document) {
				ndoc.OrganizationID = org
			})

			return tcase{
				ID:             docs[0].ID,
				ParentID:       null.ValueFrom(docs[2].ID),
				OrganizationID: org,
				Err:            document.ErrParentChanged,
				Hold: func(t *testing.T, tx *sqlx.Tx) {
					t.Helper()

					holdOrganization(t, tx, org)

					_, err := tx.Exec("UPDATE documents SET fk_parent_id = $1 WHERE id = $2", docs[1].ID, docs[0].ID)
					require.NoError(t, err)
				},
			}
		},
		"Document moved while a reorder waits": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			docs := prepDocuments(t, db, 2, func(_ int, ndoc *document.Document) {
				ndoc.OrganizationID = org
			})

			return tcase{
				ID:             docs[0].ID,
				OrganizationID: org,
				Err:            document.ErrParentChanged,
				Hold: func(t *testing.T, tx *sqlx.Tx) {
					t.Helper()

					holdOrganization(t, tx, org)

					_, err := tx.Exec("UPDATE documents SET fk_parent_id = $1 WHERE id = $2", docs[1].ID, docs[0].ID)
					require.NoError(t, err)
				},
			}
		},
		"Rules cleared while the move waits are taken from the parent": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			docs := prepAccessChain(t, db, org, 2)
			prepAccessRules(t, db, docs[0].ID, org, access.RoleViewer, userGrant(users[0], access.RoleAdmin, true))
			prepAccessRules(t, db, docs[1].ID, org, access.RoleEditor, userGrant(users[0], access.RoleAdmin, true))

			return tcase{
				ID:             docs[1].ID,
				FromID:         null.ValueFrom(docs[0].ID),
				OrganizationID: org,
				SortIndex:      1,
				Moved:          &activity.DocumentMoved{TopLevel: true},
				Hold: func(t *testing.T, tx *sqlx.Tx) {
					clearRules(t, tx, org, docs[1].ID)
				},
				Check: func(t *testing.T, db *DB) {
					rules, err := db.FetchDocumentRules(t.Context(), docs[1].ID, org)
					require.NoError(t, err)
					assert.Equal(t, access.Rules{
						SourceDocumentID: docs[1].ID,
						Everyone:         access.RoleViewer,
						Grants:           []access.Grant{userGrant(users[0], access.RoleAdmin, true)},
					}, rules)
				},
			}
		},
		"Rules source cleared while the move waits": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			docs := prepAccessChain(t, db, org, 3)
			prepAccessRules(t, db, docs[0].ID, org, access.RoleViewer, userGrant(users[0], access.RoleAdmin, true))
			prepAccessRules(t, db, docs[1].ID, org, access.RoleEditor, userGrant(users[0], access.RoleAdmin, true))

			return tcase{
				ID:             docs[2].ID,
				FromID:         null.ValueFrom(docs[1].ID),
				OrganizationID: org,
				Hold: func(t *testing.T, tx *sqlx.Tx) {
					clearRules(t, tx, org, docs[1].ID)
				},
				SortIndex: 1,
				Moved:     &activity.DocumentMoved{TopLevel: true},
				Check: func(t *testing.T, db *DB) {
					rules, err := db.FetchDocumentRules(t.Context(), docs[2].ID, org)
					require.NoError(t, err)
					assert.Equal(t, docs[2].ID, rules.SourceDocumentID)
					assert.Equal(t, access.RoleViewer, rules.Everyone)
				},
			}
		},
		"Destination gap left by a deleted sibling is skipped over": func(t *testing.T, db *DB) tcase {
			org := prepOrganizations(t, db, 1)[0]
			docs := prepDocuments(t, db, 2, func(_ int, ndoc *document.Document) {
				ndoc.OrganizationID = org
			})

			// a lone child at sort_index 1 mimics the gap a deleted
			// sibling leaves behind: the sibling count would land on 1
			// and collide with it, one past the highest index lands at 2.
			now := timeutil.Now().Truncate(time.Second)

			q, args := db.builder.Insert("documents").
				SetMap(map[string]any{
					"id":                 xid.New(),
					"sort_index":         1,
					"fk_organization_id": org,
					"fk_parent_id":       docs[0].ID,
					"created_at":         now,
					"updated_at":         now,
				}).MustSql()

			_, err := db.sql.Exec(q, args...)
			require.NoError(t, err)

			return tcase{
				ID:             docs[1].ID,
				ParentID:       null.ValueFrom(docs[0].ID),
				OrganizationID: org,
				SortIndex:      2,
				Moved: &activity.DocumentMoved{
					Parent: null.ValueFrom(activity.DocumentRef{ID: docs[0].ID}),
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

			var err error

			if c.Hold != nil {
				err = runWhileHeld(t, db, c.Hold, func() error {
					return db.UpdateDocumentParentID(ctx, document.SystemActor(), c.ID, c.FromID, c.ParentID, c.OrganizationID)
				})
			} else {
				err = db.UpdateDocumentParentID(ctx, document.SystemActor(), c.ID, c.FromID, c.ParentID, c.OrganizationID)
			}

			testutil.RequireEqualError(t, c.Err, err)

			if c.Check != nil {
				c.Check(t, db)
			}

			if err != nil {
				return
			}

			var res struct {
				ParentID  null.Value[xid.ID] `db:"fk_parent_id"`
				SortIndex int64              `db:"sort_index"`
			}

			q, args := db.builder.Select("fk_parent_id", "sort_index").
				From("documents").
				Where(sq.Eq{
					"id": c.ID,
				}).MustSql()

			err = db.sql.Get(&res, q, args...)
			require.NoError(t, err)
			assert.Equal(t, c.ParentID, res.ParentID)
			assert.Equal(t, c.SortIndex, res.SortIndex)

			moves := fetchStoredEntries(t, db, c.OrganizationID, c.ID, activity.CategoryDocument)
			if c.Moved == nil {
				assert.Empty(t, moves)
			} else {
				require.Len(t, moves, 1)
				assert.Equal(t, activity.TypeDocumentMoved, moves[0].Type)
				assert.Equal(t, document.SystemActor(), moves[0].Actor)
				assert.False(t, moves[0].Branch.Valid)
				assert.Equal(t, c.Moved, moves[0].Data)
			}
		})
	}
}

func Test_agent_DeleteDocument(t *testing.T) {
	type tcase struct {
		ID             xid.ID
		OrganizationID string
		FileID         string
		HookID         xid.ID
		SubtreeIDs     []xid.ID
		Err            error
		// Check inspects what the delete left behind.
		Check func(t *testing.T, db *DB)
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Successful delete": func(t *testing.T, db *DB) tcase {
			doc := prepDocuments(t, db, 1, nil)[0]

			return tcase{
				ID:             doc.ID,
				OrganizationID: doc.OrganizationID,
				SubtreeIDs:     []xid.ID{doc.ID},
			}
		},
		"Activity entries go with the document": func(t *testing.T, db *DB) tcase {
			entries := prepDocumentActivityEntries(t, db, 2, nil)
			other := prepDocumentActivityEntries(t, db, 1, nil)[0]

			return tcase{
				ID:             entries[0].DocumentID,
				OrganizationID: entries[0].OrganizationID,
				SubtreeIDs:     []xid.ID{entries[0].DocumentID},
				Check: func(t *testing.T, db *DB) {
					assert.Empty(t, fetchStoredDocumentActivityEntries(t, db, entries[0].OrganizationID, entries[0].Branch.V.ID))

					kept := fetchStoredDocumentActivityEntries(t, db, other.OrganizationID, other.Branch.V.ID)
					require.Len(t, kept, 1)
					assert.Equal(t, other.ID, kept[0].ID)
				},
			}
		},
		// the descendants go away with the cascade, so the delete has to
		// report them: the caller queues the search-index removal from
		// the returned ids, and nothing else knows what was destroyed.
		"Descendants are reported for search removal": func(t *testing.T, db *DB) tcase {
			organizationID := prepOrganizations(t, db, 1)[0]

			docs := prepDocuments(t, db, 4, func(_ int, doc *document.Document) {
				doc.OrganizationID = organizationID
			})

			// the fixture inserts roots, so the tree is built afterwards:
			// parent -> child -> grandchild, plus an untouched sibling.
			for i := 1; i < 3; i++ {
				q, args := db.builder.Update("documents").
					SetMap(map[string]any{"fk_parent_id": docs[i-1].ID}).
					Where(sq.Eq{"id": docs[i].ID}).
					MustSql()

				_, err := db.sql.Exec(q, args...)
				require.NoError(t, err)
			}

			return tcase{
				ID:             docs[0].ID,
				OrganizationID: organizationID,
				SubtreeIDs:     []xid.ID{docs[0].ID, docs[1].ID, docs[2].ID},
			}
		},
		"Unknown document reports nothing": func(t *testing.T, db *DB) tcase {
			doc := prepDocuments(t, db, 1, nil)[0]

			return tcase{
				ID:             xid.New(),
				OrganizationID: doc.OrganizationID,
			}
		},
		// files and hooks outlive their document on purpose: the row is
		// the only record of the object or the external watcher, so the
		// managers need it to reclaim them.
		"External resources outlive the document": func(t *testing.T, db *DB) tcase {
			doc := prepDocuments(t, db, 1, nil)[0]

			f := prepDocumentFiles(t, db, 1, func(_ int, f *file.File) {
				f.DocumentID = null.ValueFrom(doc.ID)
				f.OrganizationID = null.StringFrom(doc.OrganizationID)
			})[0]

			hk := prepDocumentHooks(t, db, 1, func(_ int, hk *hook.Hook) {
				hk.DocumentID = null.ValueFrom(doc.ID)
				hk.OrganizationID = null.StringFrom(doc.OrganizationID)
				hk.BranchID = null.ValueFrom(doc.BranchID)
			})[0]

			return tcase{
				ID:             doc.ID,
				OrganizationID: doc.OrganizationID,
				FileID:         f.ID,
				HookID:         hk.ID,
				SubtreeIDs:     []xid.ID{doc.ID},
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			ids, err := db.DeleteDocument(t.Context(), c.ID, c.OrganizationID)
			testutil.RequireEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.ElementsMatch(t, c.SubtreeIDs, ids)

			var doc document.Document

			q, args := db.selectDocumentWithBranch(db.builder.Select(), document.DefaultBranch).
				Where(sq.Eq{
					"documents.id": c.ID,
				}).
				MustSql()

			err = db.sql.Get(&doc, q, args...)
			require.Equal(t, sql.ErrNoRows, err)

			if c.Check != nil {
				c.Check(t, db)
			}

			if c.FileID == "" {
				return
			}

			var f file.File

			q, args = db.selectDocumentFile(db.builder.Select()).
				Where(sq.Eq{"document_files.id": c.FileID}).
				MustSql()

			require.NoError(t, db.sql.Get(&f, q, args...))
			assert.False(t, f.DocumentID.Valid)
			assert.True(t, f.Orphaned())
			assert.NotEmpty(t, f.StorageKey, "the object stays reachable without its document")

			var hk hook.Hook

			q, args = db.selectDocumentHook(db.builder.Select()).
				Where(sq.Eq{"document_hooks.id": c.HookID}).
				MustSql()

			require.NoError(t, db.sql.Get(&hk, q, args...))
			assert.False(t, hk.DocumentID.Valid)
			assert.False(t, hk.BranchID.Valid)
		})
	}
}

func Test_agent_keepInheritedDocumentRules(t *testing.T) {
	type tcase struct {
		ID             xid.ID
		OrganizationID string
		Err            error
		Check          func(*testing.T, *DB)
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Document that owns rules keeps them": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			docs := prepAccessChain(t, db, org, 2)
			prepAccessRules(t, db, docs[0].ID, org, access.RoleViewer, userGrant(users[0], access.RoleAdmin, true))
			prepAccessRules(t, db, docs[1].ID, org, access.RoleEditor, userGrant(users[0], access.RoleAdmin, true))

			return tcase{
				ID:             docs[1].ID,
				OrganizationID: org,
				Check: func(t *testing.T, db *DB) {
					rules, err := db.FetchDocumentRules(t.Context(), docs[1].ID, org)
					require.NoError(t, err)
					assert.Equal(t, access.RoleEditor, rules.Everyone)
				},
			}
		},
		"Document that inherits gets a copy": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			docs := prepAccessChain(t, db, org, 2)
			prepAccessRules(t, db, docs[0].ID, org, access.RoleViewer, userGrant(users[0], access.RoleAdmin, true))

			return tcase{
				ID:             docs[1].ID,
				OrganizationID: org,
				Check: func(t *testing.T, db *DB) {
					rules, err := db.FetchDocumentRules(t.Context(), docs[1].ID, org)
					require.NoError(t, err)
					assert.Equal(t, access.Rules{
						SourceDocumentID: docs[1].ID,
						Everyone:         access.RoleViewer,
						Grants:           []access.Grant{userGrant(users[0], access.RoleAdmin, true)},
					}, rules)
				},
			}
		},
		"Document without rules in its chain gets none": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			docs := prepAccessChain(t, db, org, 2)

			return tcase{
				ID:             docs[1].ID,
				OrganizationID: org,
				Check: func(t *testing.T, db *DB) {
					assert.Equal(t, 0, countDocumentGrants(t, db, docs[1].ID))
				},
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			tx, err := db.sql.BeginTxx(t.Context(), nil)
			require.NoError(t, err)

			defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

			err = db.keepInheritedDocumentRules(t.Context(), tx, c.ID, c.OrganizationID)
			testutil.RequireEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			require.NoError(t, tx.Commit())

			c.Check(t, db)
		})
	}
}

func Test_agent_fetchRulesSourceID(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		ID               xid.ID
		OrganizationID   string
		Result           xid.ID
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			docs := prepAccessChain(t, db, org, 1)

			return tcase{
				CancelledContext: true,
				ID:               docs[0].ID,
				OrganizationID:   org,
				Err:              assert.AnError,
			}
		},
		"Document of another organization": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			other, users := prepAccessGroupOrganization(t, db, 1)
			docs := prepAccessChain(t, db, other, 1)
			prepAccessRules(t, db, docs[0].ID, other, access.RoleViewer, userGrant(users[0], access.RoleAdmin, true))

			return tcase{
				ID:             docs[0].ID,
				OrganizationID: org,
			}
		},
		"No rules in the chain": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			docs := prepAccessChain(t, db, org, 2)

			return tcase{
				ID:             docs[1].ID,
				OrganizationID: org,
			}
		},
		"Own rules": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			docs := prepAccessChain(t, db, org, 2)
			prepAccessRules(t, db, docs[0].ID, org, access.RoleViewer, userGrant(users[0], access.RoleAdmin, true))
			prepAccessRules(t, db, docs[1].ID, org, access.RoleViewer, userGrant(users[0], access.RoleAdmin, true))

			return tcase{
				ID:             docs[1].ID,
				OrganizationID: org,
				Result:         docs[1].ID,
			}
		},
		"Nearest ancestor with rules": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			docs := prepAccessChain(t, db, org, 4)
			prepAccessRules(t, db, docs[0].ID, org, access.RoleViewer, userGrant(users[0], access.RoleAdmin, true))
			prepAccessRules(t, db, docs[1].ID, org, access.RoleViewer, userGrant(users[0], access.RoleAdmin, true))

			return tcase{
				ID:             docs[3].ID,
				OrganizationID: org,
				Result:         docs[1].ID,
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

			var res xid.ID

			err := sqlutil.WrapTx(t.Context(), db.sql, func(tx *sqlx.Tx) error {
				var err error

				res, err = db.fetchRulesSourceID(ctx, tx, c.ID, c.OrganizationID)

				return err
			})
			testutil.AssertEqualError(t, c.Err, err)
			assert.Equal(t, c.Result, res)
		})
	}
}

// clearRules clears a document's rules inside the transaction, as
// ClearDocumentRules does.
func clearRules(t *testing.T, tx *sqlx.Tx, organizationID string, documentID xid.ID) {
	t.Helper()

	holdOrganization(t, tx, organizationID)

	_, err := tx.ExecContext(t.Context(), `
		UPDATE documents SET everyone_access = NULL WHERE id = $1`, documentID)
	require.NoError(t, err)

	_, err = tx.ExecContext(t.Context(), `
		DELETE FROM document_member_grants WHERE fk_document_id = $1`, documentID)
	require.NoError(t, err)
}
