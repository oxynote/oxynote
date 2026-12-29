package db

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	sq "github.com/Masterminds/squirrel"
	"github.com/guregu/null/v5"
	"github.com/jmoiron/sqlx"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	"github.com/oxynote/oxynote/server/core/internal/document/comment"
	"github.com/oxynote/oxynote/server/core/pkg/sqlutil"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/oxynote/oxynote/server/core/pkg/timeutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func prepDocumentActivityEntries(t *testing.T, db *DB, count int, fn func(int, *activity.Entry)) []activity.Entry {
	t.Helper()

	res := make([]activity.Entry, count)

	now := timeutil.Now().Truncate(time.Second)

	// entries missing a branch after fn ran share one lazily created
	// branch, so a single call produces entries of the same branch.
	var branch *document.Document

	for i := range count {
		// distinct descending timestamps keep the fetch order the index
		// order.
		at := now.Add(-time.Duration(i) * time.Second)

		e := activity.Entry{
			Actor: document.Actor{
				Kind: document.ActorKindUser,
			},
			ID:        xid.NewWithTime(at),
			Type:      activity.TypeBranchRenamed,
			Data:      &activity.ValueChange{From: "old", To: "new"},
			CreatedAt: at,
		}

		if fn != nil {
			fn(i, &e)
		}

		if e.DocumentID.IsZero() {
			if branch == nil {
				branch = prepDocumentBranches(t, db, 1, nil)[0]
			}

			e.Branch = null.ValueFrom(activity.BranchRef{ID: branch.BranchID})
			e.DocumentID = branch.ID
			e.OrganizationID = branch.OrganizationID
		}

		e.UpdatedAt = e.CreatedAt
		res[i] = e

		require.NoError(t, db.insertDocumentActivityEntries(t.Context(), db.sql, e))
	}

	return res
}

// storedEntry returns the entry as it is read back, with no names set.
func storedEntry(t *testing.T, e activity.Entry) activity.Entry {
	t.Helper()

	data, err := json.Marshal(e.Data)
	require.NoError(t, err)
	require.NoError(t, e.Decode(data))

	return e
}

// selectStoredEntries reads the matching entries as stored, oldest first.
func selectStoredEntries(t *testing.T, db *DB, organizationID string, where sq.Eq) []activity.Entry {
	t.Helper()

	entries, err := db.fetchDocumentActivityEntries(
		t.Context(),
		db.sql,
		db.selectDocumentActivityEntry(db.builder.Select(), organizationID).
			Where(where).
			OrderBy("created_at ASC", "id ASC"),
	)
	require.NoError(t, err)

	return entries
}

// fetchStoredDocumentActivityEntries reads the branch's entries as stored,
// oldest first.
func fetchStoredDocumentActivityEntries(t *testing.T, db *DB, organizationID string, branchID xid.ID) []activity.Entry {
	t.Helper()

	return selectStoredEntries(t, db, organizationID, sq.Eq{"fk_branch_id": branchID})
}

// assertRecorded checks that the document's log holds exactly the entries, in
// their order. Ids and times are not compared.
func assertRecorded(t *testing.T, db *DB, organizationID string, documentID xid.ID, exp ...activity.Entry) {
	t.Helper()

	got := selectStoredEntries(t, db, organizationID, sq.Eq{"fk_document_id": documentID})
	require.Len(t, got, len(exp))

	for i, e := range exp {
		e = storedEntry(t, e)

		assert.Equal(t, e.Type, got[i].Type)
		assert.Equal(t, e.Actor, got[i].Actor)
		assert.Equal(t, e.Branch, got[i].Branch)

		// postgres spaces the settings of a hook in its own way.
		expData, err := json.Marshal(e.Data)
		require.NoError(t, err)

		data, err := json.Marshal(got[i].Data)
		require.NoError(t, err)
		assert.JSONEq(t, string(expData), string(data))
	}
}

func Test_agent_RecordDocumentCommentDetached(t *testing.T) {
	t.Parallel()

	db := prepTempDB(t)
	c := prepDocumentComments(t, db, 1, nil)[0]
	le := comment.LostEdit{
		EditID:  null.ValueFrom(xid.New()),
		Editors: []document.Actor{document.UserActor("user")},
		At:      timeutil.Now().Add(-time.Hour).Truncate(time.Microsecond),
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	// error
	require.Error(t, db.RecordDocumentCommentDetached(ctx, c, le))
	assertRecorded(t, db, c.OrganizationID, c.DocumentID)

	// success, at the time of the edit
	require.NoError(t, db.RecordDocumentCommentDetached(t.Context(), c, le))
	assertRecorded(t, db, c.OrganizationID, c.DocumentID, activity.NewCommentDetached(c, le))
	assert.Equal(t, le.At, fetchStoredDocumentActivityEntries(t, db, c.OrganizationID, c.BranchID)[0].CreatedAt)
}

func Test_agent_insertDocumentActivityEntries(t *testing.T) {
	type tcase struct {
		Entries []activity.Entry
		Err     error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"No entries": func(_ *testing.T, _ *DB) tcase {
			return tcase{}
		},
		"Data that is no JSON": func(_ *testing.T, _ *DB) tcase {
			return tcase{
				Entries: []activity.Entry{{Data: func() {}}},
				Err:     assert.AnError,
			}
		},
		"Non-existent document": func(_ *testing.T, _ *DB) tcase {
			return tcase{
				Entries: []activity.Entry{{
					Actor:          document.SystemActor(),
					ID:             xid.New(),
					OrganizationID: "non-existent-org-id",
					DocumentID:     xid.New(),
					Type:           activity.TypeDocumentCreated,
					Data:           &activity.NoData{},
					CreatedAt:      timeutil.Now(),
				}},
				Err: assert.AnError,
			}
		},
		"Successful insert": func(t *testing.T, db *DB) tcase {
			branch := prepDocumentBranches(t, db, 1, nil)[0]
			userID := prepUsers(t, db, 1)[0]
			at := timeutil.Now().Truncate(time.Microsecond)

			return tcase{
				Entries: []activity.Entry{
					{
						Actor:          document.MCPActor(userID, "client-1"),
						ID:             xid.New(),
						OrganizationID: branch.OrganizationID,
						DocumentID:     branch.ID,
						Branch:         null.ValueFrom(activity.BranchRef{ID: branch.BranchID}),
						Type:           activity.TypeCommentReplied,
						Data: &activity.CommentReplied{
							Comment: activity.CommentRef{ID: xid.New()},
							ReplyID: xid.New(),
						},
						CreatedAt: at,
						UpdatedAt: at,
					},
					{
						Actor:          document.SystemActor(),
						ID:             xid.New(),
						OrganizationID: branch.OrganizationID,
						DocumentID:     branch.ID,
						Branch:         null.ValueFrom(activity.BranchRef{ID: branch.BranchID}),
						Type:           activity.TypeBranchProtected,
						Data:           &activity.NoData{},
						CreatedAt:      at.Add(time.Second),
						UpdatedAt:      at.Add(time.Minute),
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

			err := db.insertDocumentActivityEntries(t.Context(), db.sql, c.Entries...)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			for _, e := range c.Entries {
				assert.Equal(t, []activity.Entry{storedEntry(t, e)}, selectStoredEntries(t, db, e.OrganizationID, sq.Eq{"id": e.ID}))
			}

			// the category is a column of its own, so the log can be
			// filtered by it.
			for _, e := range c.Entries {
				assert.Len(t, fetchStoredEntries(t, db, e.OrganizationID, e.DocumentID, e.Type.Category()), 1)
			}
		})
	}
}

func Test_agent_recordDocumentActivityEntry(t *testing.T) {
	type tcase struct {
		Stored []activity.Entry
		Entry  activity.Entry
		// Joins says that the last stored entry takes the change.
		Joins bool
		// Data is that entry's data afterwards. It is nil when the entry
		// is deleted.
		Data any
		Err  error
	}

	now := timeutil.Now().Truncate(time.Microsecond)

	// ago returns the entry as made the given number of minutes ago.
	ago := func(minutes int, e activity.Entry) activity.Entry {
		e.CreatedAt = now.Add(-time.Duration(minutes) * time.Minute)
		e.UpdatedAt = e.CreatedAt

		return e
	}

	rename := func(actor document.Actor, doc document.Document, from, to string) activity.Entry {
		before, after := doc, doc
		before.DocumentName, after.DocumentName = from, to

		return ago(0, activity.NewValueChanges(before, after, document.UpdateInput{Renamer: null.ValueFrom(actor)})[0])
	}

	edit := func(actor document.Actor, doc document.Document, versionID xid.ID) activity.Entry {
		return ago(0, activity.NewContentEdited(actor, doc, versionID))
	}

	v1, v2 := xid.New(), xid.New()

	cc := map[string]func(doc, sibling document.Document, alice, bob document.Actor) tcase{
		"Non-existent document": func(doc, _ document.Document, alice, _ document.Actor) tcase {
			doc.ID = xid.New()

			return tcase{Entry: edit(alice, doc, v1), Err: assert.AnError}
		},
		"First edit": func(doc, _ document.Document, alice, _ document.Actor) tcase {
			return tcase{Entry: edit(alice, doc, v1)}
		},
		"Edit inside the window": func(doc, _ document.Document, alice, _ document.Actor) tcase {
			return tcase{
				Stored: []activity.Entry{ago(29, edit(alice, doc, v1))},
				Entry:  edit(alice, doc, v2),
				Joins:  true,
				Data:   &activity.ContentEdited{FirstVersionID: v1, LastVersionID: v2},
			}
		},
		"Edit past the window": func(doc, _ document.Document, alice, _ document.Actor) tcase {
			return tcase{
				Stored: []activity.Entry{ago(31, edit(alice, doc, v1))},
				Entry:  edit(alice, doc, v2),
			}
		},
		"Edit after another person's": func(doc, _ document.Document, alice, bob document.Actor) tcase {
			return tcase{
				Stored: []activity.Entry{ago(1, edit(bob, doc, v1)), ago(10, edit(alice, doc, v1))},
				Entry:  edit(alice, doc, v2),
				Joins:  true,
				Data:   &activity.ContentEdited{FirstVersionID: v1, LastVersionID: v2},
			}
		},
		"Edit of another person": func(doc, _ document.Document, alice, bob document.Actor) tcase {
			return tcase{
				Stored: []activity.Entry{ago(1, edit(alice, doc, v1))},
				Entry:  edit(bob, doc, v2),
			}
		},
		"Edit of the person's MCP client": func(doc, _ document.Document, alice, _ document.Actor) tcase {
			return tcase{
				Stored: []activity.Entry{ago(1, edit(alice, doc, v1))},
				Entry:  edit(document.MCPActor(alice.UserID.String, "client-1"), doc, v2),
			}
		},
		"Edit of another MCP client of the person": func(doc, _ document.Document, alice, _ document.Actor) tcase {
			return tcase{
				Stored: []activity.Entry{ago(1, edit(document.MCPActor(alice.UserID.String, "desktop"), doc, v1))},
				Entry:  edit(document.MCPActor(alice.UserID.String, "cursor"), doc, v2),
			}
		},
		"Edit on another branch": func(doc, sibling document.Document, alice, _ document.Actor) tcase {
			return tcase{
				Stored: []activity.Entry{ago(1, edit(alice, sibling, v1))},
				Entry:  edit(alice, doc, v2),
			}
		},
		"Edit after a merge before the entry": func(doc, sibling document.Document, alice, _ document.Actor) tcase {
			return tcase{
				Stored: []activity.Entry{
					ago(20, activity.NewBranchMerged(alice, sibling, doc, activity.Merge{})),
					ago(10, edit(alice, doc, v1)),
				},
				Entry: edit(alice, doc, v2),
				Joins: true,
				Data:  &activity.ContentEdited{FirstVersionID: v1, LastVersionID: v2},
			}
		},
		"Edit after a merge into the branch": func(doc, sibling document.Document, alice, _ document.Actor) tcase {
			return tcase{
				Stored: []activity.Entry{
					ago(10, edit(alice, doc, v1)),
					ago(5, activity.NewBranchMerged(alice, sibling, doc, activity.Merge{})),
				},
				Entry: edit(alice, doc, v2),
			}
		},
		"Edit after the branch was merged into another": func(doc, sibling document.Document, alice, _ document.Actor) tcase {
			return tcase{
				Stored: []activity.Entry{
					ago(10, edit(alice, doc, v1)),
					ago(5, activity.NewBranchMerged(alice, doc, sibling, activity.Merge{})),
				},
				Entry: edit(alice, doc, v2),
			}
		},
		"Rename after an edit": func(doc, _ document.Document, alice, _ document.Actor) tcase {
			return tcase{
				Stored: []activity.Entry{ago(1, edit(alice, doc, v1))},
				Entry:  rename(alice, doc, "a", "b"),
			}
		},
		"Rename again": func(doc, _ document.Document, alice, _ document.Actor) tcase {
			return tcase{
				Stored: []activity.Entry{ago(1, rename(alice, doc, "a", "b"))},
				Entry:  rename(alice, doc, "b", "c"),
				Joins:  true,
				Data:   &activity.ValueChange{From: "a", To: "c"},
			}
		},
		"Rename back to the first name": func(doc, _ document.Document, alice, _ document.Actor) tcase {
			return tcase{
				Stored: []activity.Entry{ago(1, rename(alice, doc, "a", "b"))},
				Entry:  rename(alice, doc, "b", "a"),
				Joins:  true,
			}
		},
		"Rename after another person's": func(doc, _ document.Document, alice, bob document.Actor) tcase {
			return tcase{
				Stored: []activity.Entry{ago(2, rename(alice, doc, "a", "b")), ago(1, rename(bob, doc, "b", "c"))},
				Entry:  rename(alice, doc, "c", "d"),
			}
		},
		"Rename after others brought the name back": func(doc, _ document.Document, alice, bob document.Actor) tcase {
			return tcase{
				Stored: []activity.Entry{
					ago(2, rename(bob, doc, "b", "c")),
					ago(1, rename(document.MCPActor(bob.UserID.String, "client-1"), doc, "c", "b")),
					ago(3, rename(alice, doc, "a", "b")),
				},
				Entry: rename(alice, doc, "b", "d"),
				Joins: true,
				Data:  &activity.ValueChange{From: "a", To: "d"},
			}
		},
		"Rename after one that was not recorded": func(doc, _ document.Document, alice, _ document.Actor) tcase {
			return tcase{
				Stored: []activity.Entry{ago(1, rename(alice, doc, "a", "b"))},
				Entry:  rename(alice, doc, "c", "d"),
			}
		},
		"Rename back after the branch was merged into another": func(doc, sibling document.Document, alice, _ document.Actor) tcase {
			return tcase{
				Stored: []activity.Entry{
					ago(2, rename(alice, doc, "a", "b")),
					ago(1, activity.NewBranchMerged(alice, doc, sibling, activity.Merge{})),
				},
				Entry: rename(alice, doc, "b", "a"),
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			doc := *prepDocumentBranches(t, db, 1, nil)[0]
			users := prepUsers(t, db, 2)

			sibling := doc
			sibling.BranchID = xid.New()
			sibling.BranchName = "sibling"
			sibling.Default = false

			c := cfn(doc, sibling, document.UserActor(users[0]), document.UserActor(users[1]))
			require.NoError(t, db.insertDocumentActivityEntries(t.Context(), db.sql, c.Stored...))

			var id xid.ID

			err := sqlutil.WrapTx(t.Context(), db.sql, func(tx *sqlx.Tx) error {
				var err error

				id, err = db.recordDocumentActivityEntry(t.Context(), tx, c.Entry)

				return err
			})
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			exp := append(slices.Clone(c.Stored), c.Entry)

			if c.Joins {
				last := c.Stored[len(c.Stored)-1]
				assert.Equal(t, last.ID, id)

				exp = slices.Clone(c.Stored[:len(c.Stored)-1])

				if c.Data != nil {
					last.Data = c.Data
					last.UpdatedAt = c.Entry.CreatedAt
					exp = append(exp, last)
				}
			} else {
				assert.Equal(t, c.Entry.ID, id)
			}

			assert.ElementsMatch(t, exp, selectStoredEntries(t, db, doc.OrganizationID, sq.Eq{"fk_document_id": doc.ID}))
		})
	}

	t.Run("Error returned by the merge lookup", func(t *testing.T) {
		t.Parallel()

		a, mock := prepMockDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery("SELECT").WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectQuery("SELECT MAX").WillReturnError(assert.AnError)
		mock.ExpectRollback()

		err := sqlutil.WrapTx(t.Context(), a.sql, func(tx *sqlx.Tx) error {
			_, err := a.recordDocumentActivityEntry(t.Context(), tx, activity.NewContentEdited(document.SystemActor(), document.Document{}, v1))

			return err
		})
		testutil.AssertEqualError(t, assert.AnError, err)
	})
}

func Test_agent_updateDocumentActivityEntry(t *testing.T) {
	t.Parallel()

	db := prepTempDB(t)
	entries := prepDocumentActivityEntries(t, db, 2, nil)

	e := entries[0]
	e.Data = &activity.ValueChange{From: "a", To: "b"}
	e.UpdatedAt = e.CreatedAt.Add(time.Minute)

	require.NoError(t, sqlutil.WrapTx(t.Context(), db.sql, func(tx *sqlx.Tx) error {
		return db.updateDocumentActivityEntry(t.Context(), tx, e)
	}))
	assert.Equal(
		t,
		[]activity.Entry{entries[1], e},
		fetchStoredDocumentActivityEntries(t, db, e.OrganizationID, e.Branch.V.ID),
	)
}

func Test_agent_deleteDocumentActivityEntry(t *testing.T) {
	t.Parallel()

	db := prepTempDB(t)
	entries := prepDocumentActivityEntries(t, db, 2, nil)

	require.NoError(t, sqlutil.WrapTx(t.Context(), db.sql, func(tx *sqlx.Tx) error {
		return db.deleteDocumentActivityEntry(t.Context(), tx, entries[0].ID)
	}))
	assert.Equal(
		t,
		entries[1:],
		fetchStoredDocumentActivityEntries(t, db, entries[0].OrganizationID, entries[0].Branch.V.ID),
	)
}

func Test_agent_fetchNewestDocumentActivityEntry(t *testing.T) {
	t.Parallel()

	db := prepTempDB(t)
	entries := prepDocumentActivityEntries(t, db, 2, nil)

	other := entries[0]
	other.Type = activity.TypeBranchDeleted

	foreign := entries[0]
	foreign.OrganizationID = prepOrganizations(t, db, 1)[0]

	require.NoError(t, sqlutil.WrapTx(t.Context(), db.sql, func(tx *sqlx.Tx) error {
		res, err := db.fetchNewestDocumentActivityEntry(t.Context(), tx, entries[1])
		require.NoError(t, err)
		assert.Equal(t, &entries[0], res)

		for _, e := range []activity.Entry{other, foreign} {
			res, err = db.fetchNewestDocumentActivityEntry(t.Context(), tx, e)
			require.NoError(t, err)
			assert.Nil(t, res)
		}

		return nil
	}))
}

func Test_agent_fetchLastMergeTime(t *testing.T) {
	t.Parallel()

	db := prepTempDB(t)
	doc := *prepDocumentBranches(t, db, 1, nil)[0]

	source, unrelated := doc, doc
	source.BranchID, unrelated.BranchID = xid.New(), xid.New()

	older := activity.NewBranchMerged(document.SystemActor(), source, doc, activity.Merge{})
	older.CreatedAt = older.CreatedAt.Add(-time.Hour)

	newer := activity.NewBranchMerged(document.SystemActor(), source, doc, activity.Merge{})
	newer.CreatedAt = newer.CreatedAt.Truncate(time.Microsecond)
	require.NoError(t, db.insertDocumentActivityEntries(t.Context(), db.sql, older, newer))

	foreign := doc
	foreign.OrganizationID = prepOrganizations(t, db, 1)[0]

	require.NoError(t, sqlutil.WrapTx(t.Context(), db.sql, func(tx *sqlx.Tx) error {
		for _, c := range []struct {
			Doc    document.Document
			Result time.Time
		}{
			{Doc: doc, Result: newer.CreatedAt},
			{Doc: source, Result: newer.CreatedAt},
			{Doc: unrelated},
			{Doc: foreign},
		} {
			at, err := db.fetchLastMergeTime(t.Context(), tx, activity.NewContentEdited(document.SystemActor(), c.Doc, xid.New()))
			require.NoError(t, err)
			assert.True(t, c.Result.Equal(at))
		}

		return nil
	}))
}

// entryIDs returns the ids of the page's entries in order.
func entryIDs(page activity.Page) []xid.ID {
	ids := make([]xid.ID, 0, len(page.Entries))
	for _, e := range page.Entries {
		ids = append(ids, e.ID)
	}

	return ids
}

// walkDocumentActivity reads the log the entry is in, two entries a page,
// and returns the ids in order.
func walkDocumentActivity(t *testing.T, db *DB, e activity.Entry, sort activity.Sort) []xid.ID {
	t.Helper()

	var ids []xid.ID

	qr := activity.Query{Sort: sort, Limit: 2}

	for {
		page, err := db.FetchDocumentActivity(t.Context(), e.DocumentID, e.OrganizationID, qr)
		require.NoError(t, err)

		ids = append(ids, entryIDs(page)...)

		if !page.Next.Valid {
			return ids
		}

		qr.Cursor = page.Next.V
	}
}

func Test_agent_FetchDocumentActivity(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		DocumentID       xid.ID
		OrganizationID   string
		Query            activity.Query
		// Result lists the ids of the page's entries in order.
		Result []xid.ID
		Next   null.Value[activity.Cursor]
		Err    error
		// Check inspects the page.
		Check func(t *testing.T, db *DB, page activity.Page)
	}

	// ids returns the ids of the entries at the given places.
	ids := func(entries []activity.Entry, places ...int) []xid.ID {
		res := make([]xid.ID, 0, len(places))
		for _, i := range places {
			res = append(res, entries[i].ID)
		}

		return res
	}

	// lostBy returns the entry of a thread whose text the editors deleted.
	lostBy := func(branchID xid.ID, editors ...document.Actor) activity.Entry {
		return activity.NewCommentDetached(
			comment.Comment{ID: xid.New(), BranchID: branchID},
			comment.LostEdit{Editors: editors},
		)
	}

	// prepLog stores the entries in the log of the branch's document, newest
	// first.
	prepLog := func(t *testing.T, db *DB, branch *document.Document, entries ...activity.Entry) []activity.Entry {
		t.Helper()

		return prepDocumentActivityEntries(t, db, len(entries), func(i int, e *activity.Entry) {
			at := e.CreatedAt
			*e = entries[i]
			e.CreatedAt = at
			e.DocumentID = branch.ID
			e.OrganizationID = branch.OrganizationID
		})
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			e := prepDocumentActivityEntries(t, db, 1, nil)[0]

			return tcase{
				CancelledContext: true,
				DocumentID:       e.DocumentID,
				OrganizationID:   e.OrganizationID,
				Err:              assert.AnError,
			}
		},
		"No entries": func(t *testing.T, db *DB) tcase {
			branch := prepDocumentBranches(t, db, 1, nil)[0]

			return tcase{
				DocumentID:     branch.ID,
				OrganizationID: branch.OrganizationID,
				Result:         []xid.ID{},
			}
		},
		"Entry with data of another shape": func(t *testing.T, db *DB) tcase {
			e := prepDocumentActivityEntries(t, db, 1, func(_ int, e *activity.Entry) {
				e.Data = "text"
			})[0]

			return tcase{
				DocumentID:     e.DocumentID,
				OrganizationID: e.OrganizationID,
				Err:            assert.AnError,
			}
		},
		"Newest page": func(t *testing.T, db *DB) tcase {
			entries := prepDocumentActivityEntries(t, db, 3, nil)

			return tcase{
				DocumentID:     entries[0].DocumentID,
				OrganizationID: entries[0].OrganizationID,
				Query:          activity.Query{Limit: 2},
				Result:         ids(entries, 0, 1),
				Next:           null.ValueFrom(activity.Cursor{CreatedAt: entries[1].CreatedAt, ID: entries[1].ID}),
			}
		},
		"Oldest page": func(t *testing.T, db *DB) tcase {
			entries := prepDocumentActivityEntries(t, db, 3, nil)

			return tcase{
				DocumentID:     entries[0].DocumentID,
				OrganizationID: entries[0].OrganizationID,
				Query:          activity.Query{Limit: 2, Sort: activity.SortOldest},
				Result:         ids(entries, 2, 1),
				Next:           null.ValueFrom(activity.Cursor{CreatedAt: entries[1].CreatedAt, ID: entries[1].ID}),
			}
		},
		"Full last page": func(t *testing.T, db *DB) tcase {
			entries := prepDocumentActivityEntries(t, db, 2, nil)

			return tcase{
				DocumentID:     entries[0].DocumentID,
				OrganizationID: entries[0].OrganizationID,
				Query:          activity.Query{Limit: 2},
				Result:         ids(entries, 0, 1),
			}
		},
		"Walk in both orders over entries of one time": func(t *testing.T, db *DB) tcase {
			at := timeutil.Now().Truncate(time.Microsecond)
			entries := prepDocumentActivityEntries(t, db, 5, func(_ int, e *activity.Entry) {
				e.CreatedAt = at
			})

			return tcase{
				DocumentID:     entries[0].DocumentID,
				OrganizationID: entries[0].OrganizationID,
				Result:         ids(entries, 0, 1, 2, 3, 4),
				Check: func(t *testing.T, db *DB, _ activity.Page) {
					assert.Equal(t, ids(entries, 0, 1, 2, 3, 4), walkDocumentActivity(t, db, entries[0], activity.SortNewest))
					assert.Equal(t, ids(entries, 4, 3, 2, 1, 0), walkDocumentActivity(t, db, entries[0], activity.SortOldest))
				},
			}
		},
		// undoing a rename deletes its entry.
		"Cursor of an entry deleted since": func(t *testing.T, db *DB) tcase {
			entries := prepDocumentActivityEntries(t, db, 3, nil)

			_, err := db.sql.Exec("DELETE FROM document_activity_entries WHERE id = $1", entries[1].ID)
			require.NoError(t, err)

			return tcase{
				DocumentID:     entries[0].DocumentID,
				OrganizationID: entries[0].OrganizationID,
				Query:          activity.Query{Cursor: activity.Cursor{CreatedAt: entries[1].CreatedAt, ID: entries[1].ID}},
				Result:         ids(entries, 2),
			}
		},
		"Another organization": func(t *testing.T, db *DB) tcase {
			e := prepDocumentActivityEntries(t, db, 1, nil)[0]

			return tcase{
				DocumentID:     e.DocumentID,
				OrganizationID: prepOrganizations(t, db, 1)[0],
				Result:         []xid.ID{},
			}
		},
		"Every branch and the whole document": func(t *testing.T, db *DB) tcase {
			branch := prepDocumentBranches(t, db, 1, nil)[0]
			prepDocumentActivityEntries(t, db, 1, nil)

			entries := prepLog(t, db, branch,
				activity.NewDocumentCreated(document.SystemActor(), *branch),
				activity.NewReviewApproved(document.SystemActor(), *branch),
				activity.NewReviewApproved(document.SystemActor(), document.Document{BranchID: xid.New()}),
			)

			return tcase{
				DocumentID:     branch.ID,
				OrganizationID: branch.OrganizationID,
				Result:         ids(entries, 0, 1, 2),
			}
		},
		"Categories": func(t *testing.T, db *DB) tcase {
			branch := prepDocumentBranches(t, db, 1, nil)[0]
			entries := prepLog(t, db, branch,
				activity.NewDocumentCreated(document.SystemActor(), *branch),
				activity.NewReviewApproved(document.SystemActor(), *branch),
				activity.NewBranchDeleted(document.SystemActor(), *branch),
			)

			return tcase{
				DocumentID:     branch.ID,
				OrganizationID: branch.OrganizationID,
				Query: activity.Query{
					Categories: []activity.Category{activity.CategoryReview, activity.CategoryBranch},
				},
				Result: ids(entries, 1, 2),
			}
		},
		"Branch": func(t *testing.T, db *DB) tcase {
			branch := prepDocumentBranches(t, db, 1, nil)[0]
			target := *branch
			target.BranchID = xid.New()

			entries := prepLog(t, db, branch,
				activity.NewDocumentCreated(document.SystemActor(), *branch),
				activity.NewBranchMerged(document.SystemActor(), *branch, target, activity.Merge{}),
				activity.NewReviewApproved(document.SystemActor(), target),
				activity.NewReviewApproved(document.SystemActor(), *branch),
				// a fork belongs to the new branch only.
				activity.NewBranchForked(document.SystemActor(), *branch, target),
			)

			return tcase{
				DocumentID:     branch.ID,
				OrganizationID: branch.OrganizationID,
				Query:          activity.Query{BranchIDs: []xid.ID{branch.BranchID}},
				Result:         ids(entries, 1, 3),
			}
		},
		"Several branches": func(t *testing.T, db *DB) tcase {
			branch := prepDocumentBranches(t, db, 1, nil)[0]
			second, merged, other := *branch, *branch, *branch
			second.BranchID, merged.BranchID, other.BranchID = xid.New(), xid.New(), xid.New()

			entries := prepLog(t, db, branch,
				activity.NewReviewApproved(document.SystemActor(), *branch),
				activity.NewReviewApproved(document.SystemActor(), second),
				activity.NewReviewApproved(document.SystemActor(), other),
				activity.NewBranchMerged(document.SystemActor(), merged, other, activity.Merge{}),
			)

			return tcase{
				DocumentID:     branch.ID,
				OrganizationID: branch.OrganizationID,
				Query:          activity.Query{BranchIDs: []xid.ID{branch.BranchID, second.BranchID, merged.BranchID}},
				Result:         ids(entries, 0, 1, 3),
			}
		},
		"Several people and kinds": func(t *testing.T, db *DB) tcase {
			branch := prepDocumentBranches(t, db, 1, nil)[0]
			users := prepUsers(t, db, 3)

			entries := prepLog(t, db, branch,
				activity.NewDocumentCreated(document.MCPActor(users[0], "client"), *branch),
				activity.NewDocumentCreated(document.AssistantActor(users[1]), *branch),
				activity.NewDocumentCreated(document.UserActor(users[0]), *branch),
				activity.NewDocumentCreated(document.AssistantActor(users[2]), *branch),
				lostBy(branch.BranchID, document.AssistantActor(users[1])),
				lostBy(branch.BranchID, document.AssistantActor(users[2])),
			)

			return tcase{
				DocumentID:     branch.ID,
				OrganizationID: branch.OrganizationID,
				Query: activity.Query{
					UserIDs:    []string{users[0], users[1]},
					ActorKinds: []document.ActorKind{document.ActorKindMCP, document.ActorKindAssistant},
				},
				Result: ids(entries, 0, 1, 4),
			}
		},
		"Threads a person replied in": func(t *testing.T, db *DB) tcase {
			c := prepDocumentComments(t, db, 3, func(i int, c *comment.Comment) {
				c.Resolved = i == 1
			})
			branch := &document.Document{ID: c[0].DocumentID, OrganizationID: c[0].OrganizationID}
			users := prepUsers(t, db, 2)

			entries := prepLog(t, db, branch,
				activity.NewCommentReplied(document.MCPActor(users[1], "client"), c[0], comment.Reply{ID: xid.New()}),
				activity.NewCommentReplied(document.UserActor(users[1]), c[1], comment.Reply{ID: xid.New()}),
				activity.NewCommentReplied(document.UserActor(users[0]), c[2], comment.Reply{ID: xid.New()}),
				activity.NewCommentStatusChanged(document.UserActor(users[0]), c[1]),
				activity.NewCommentCreated(document.UserActor(users[0]), c[0]),
				activity.NewCommentCreated(document.UserActor(users[0]), c[1]),
				activity.NewCommentCreated(document.UserActor(users[0]), c[2]),
			)

			return tcase{
				DocumentID:     branch.ID,
				OrganizationID: branch.OrganizationID,
				Query:          activity.Query{UserIDs: []string{users[1]}},
				Result:         ids(entries, 4, 5),
				Check: func(t *testing.T, db *DB, _ activity.Page) {
					for _, qr := range []activity.Query{
						{ActorKinds: []document.ActorKind{document.ActorKindMCP}},
						{UserIDs: []string{users[1]}, CommentStatuses: []activity.CommentStatus{activity.CommentStatusOpen}},
					} {
						page, err := db.FetchDocumentActivity(t.Context(), branch.ID, branch.OrganizationID, qr)
						require.NoError(t, err)
						assert.Equal(t, ids(entries, 4), entryIDs(page))
					}
				},
			}
		},
		"Person, with their agents and deleted text": func(t *testing.T, db *DB) tcase {
			branch := prepDocumentBranches(t, db, 1, nil)[0]
			users := prepUsers(t, db, 2)

			entries := prepLog(t, db, branch,
				activity.NewDocumentCreated(document.UserActor(users[0]), *branch),
				activity.NewDocumentCreated(document.UserActor(users[1]), *branch),
				activity.NewDocumentCreated(document.MCPActor(users[0], "client"), *branch),
				lostBy(branch.BranchID, document.UserActor(users[1]), document.UserActor(users[0])),
				lostBy(branch.BranchID, document.UserActor(users[1])),
			)

			return tcase{
				DocumentID:     branch.ID,
				OrganizationID: branch.OrganizationID,
				Query:          activity.Query{UserIDs: []string{users[0]}},
				Result:         ids(entries, 0, 2, 3),
			}
		},
		"Person and what the change was made through": func(t *testing.T, db *DB) tcase {
			branch := prepDocumentBranches(t, db, 1, nil)[0]
			users := prepUsers(t, db, 2)

			entries := prepLog(t, db, branch,
				activity.NewDocumentCreated(document.UserActor(users[0]), *branch),
				activity.NewDocumentCreated(document.AssistantActor(users[0]), *branch),
				activity.NewDocumentCreated(document.AssistantActor(users[1]), *branch),
				lostBy(branch.BranchID, document.AssistantActor(users[0])),
				// one editor must match both.
				lostBy(branch.BranchID, document.AssistantActor(users[1]), document.UserActor(users[0])),
			)

			return tcase{
				DocumentID:     branch.ID,
				OrganizationID: branch.OrganizationID,
				Query: activity.Query{
					UserIDs:    []string{users[0]},
					ActorKinds: []document.ActorKind{document.ActorKindAssistant},
				},
				Result: ids(entries, 1, 3),
			}
		},
		"Dates": func(t *testing.T, db *DB) tcase {
			entries := prepDocumentActivityEntries(t, db, 4, nil)

			return tcase{
				DocumentID:     entries[0].DocumentID,
				OrganizationID: entries[0].OrganizationID,
				Query: activity.Query{
					From: entries[2].CreatedAt.In(time.FixedZone("UTC+3", 3*60*60)),
					To:   entries[0].CreatedAt.In(time.FixedZone("UTC-3", -3*60*60)),
				},
				Result: ids(entries, 1, 2),
			}
		},
		"One thread": func(t *testing.T, db *DB) tcase {
			c := prepDocumentComments(t, db, 2, nil)
			branch := &document.Document{ID: c[0].DocumentID, OrganizationID: c[0].OrganizationID}
			reply := prepDocumentCommentReplies(t, db, 1, func(_ int, r *comment.Reply) {
				r.CommentID = c[0].ID
				r.OrganizationID = c[0].OrganizationID
			})[0]

			entries := prepLog(t, db, branch,
				activity.NewCommentDetached(c[0], comment.LostEdit{}),
				activity.NewCommentStatusChanged(document.SystemActor(), c[0]),
				activity.NewCommentStatusChanged(document.SystemActor(), c[1]),
				activity.NewCommentReplied(document.SystemActor(), c[0], reply),
				activity.NewCommentCreated(document.SystemActor(), c[0]),
			)

			return tcase{
				DocumentID:     c[0].DocumentID,
				OrganizationID: c[0].OrganizationID,
				Query:          activity.Query{CommentID: c[0].ID},
				Result:         ids(entries, 0, 1, 3, 4),
				Check: func(t *testing.T, db *DB, _ activity.Page) {
					// the whole log leaves the reply out.
					page, err := db.FetchDocumentActivity(t.Context(), c[0].DocumentID, c[0].OrganizationID, activity.Query{})
					require.NoError(t, err)
					assert.Len(t, page.Entries, 4)
				},
			}
		},
		"Comment statuses": func(t *testing.T, db *DB) tcase {
			gone := null.TimeFrom(timeutil.Now())
			c := prepDocumentComments(t, db, 6, func(i int, c *comment.Comment) {
				switch i {
				case 1:
					c.Resolved = true
				case 2:
					c.DetachedAt = gone
				case 3:
					c.Resolved = true
					c.DetachedAt = gone
				case 4, 5:
					c.DeletedAt = gone
				}
			})

			// a deleted comment with a live reply is still a thread.
			prepDocumentCommentReplies(t, db, 1, func(_ int, r *comment.Reply) {
				r.CommentID = c[4].ID
				r.OrganizationID = c[4].OrganizationID
			})

			branch := &document.Document{ID: c[0].DocumentID, OrganizationID: c[0].OrganizationID}
			entries := prepLog(t, db, branch,
				activity.NewCommentCreated(document.SystemActor(), c[0]),
				activity.NewCommentCreated(document.SystemActor(), c[1]),
				activity.NewCommentCreated(document.SystemActor(), c[2]),
				activity.NewCommentCreated(document.SystemActor(), c[3]),
				activity.NewCommentCreated(document.SystemActor(), c[4]),
				activity.NewCommentCreated(document.SystemActor(), c[5]),
				activity.NewCommentStatusChanged(document.SystemActor(), c[0]),
			)

			return tcase{
				DocumentID:     branch.ID,
				OrganizationID: branch.OrganizationID,
				Query: activity.Query{CommentStatuses: []activity.CommentStatus{
					activity.CommentStatusOpen,
					activity.CommentStatusDetached,
				}},
				Result: ids(entries, 0, 2, 3, 4),
				Check: func(t *testing.T, db *DB, _ activity.Page) {
					for status, exp := range map[activity.CommentStatus][]xid.ID{
						activity.CommentStatusOpen:     ids(entries, 0, 2, 4),
						activity.CommentStatusResolved: ids(entries, 1, 3),
						activity.CommentStatusDetached: ids(entries, 2, 3),
					} {
						page, err := db.FetchDocumentActivity(t.Context(), branch.ID, branch.OrganizationID, activity.Query{
							CommentStatuses: []activity.CommentStatus{status},
						})
						require.NoError(t, err)

						assert.Equal(t, exp, entryIDs(page))
					}
				},
			}
		},
		"Loaded names, versions and threads": func(t *testing.T, db *DB) tcase {
			c := prepDocumentComments(t, db, 1, nil)[0]
			doc, err := db.FetchDocumentByBranchID(t.Context(), c.BranchID, c.OrganizationID)
			require.NoError(t, err)

			versions := prepHistoryEntries(t, db, doc, 2)
			entries := prepLog(t, db, doc,
				activity.NewCommentCreated(document.SystemActor(), c),
				activity.NewContentEdited(document.SystemActor(), *doc, versions[1].ID),
			)

			return tcase{
				DocumentID:     doc.ID,
				OrganizationID: doc.OrganizationID,
				Result:         ids(entries, 0, 1),
				Check: func(t *testing.T, _ *DB, page activity.Page) {
					assert.Equal(t, doc.BranchName, page.Entries[0].Branch.V.Name)
					assert.Equal(t, c.ID, page.Entries[0].Data.(*activity.CommentCreated).Thread.ID)
					assert.True(t, page.Entries[1].Data.(*activity.ContentDiff).Snapshots.Valid)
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

			page, err := db.FetchDocumentActivity(ctx, c.DocumentID, c.OrganizationID, c.Query)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, entryIDs(page))
			assert.Equal(t, c.Next, page.Next)

			if c.Check != nil {
				c.Check(t, db, page)
			}
		})
	}
}

func Test_agent_fetchDocumentActivityEntries(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		OrganizationID   string
		Result           []activity.Entry
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(*testing.T, *DB) tcase {
			return tcase{CancelledContext: true, Err: assert.AnError}
		},
		"Entry with data of another shape": func(t *testing.T, db *DB) tcase {
			e := prepDocumentActivityEntries(t, db, 1, func(_ int, e *activity.Entry) {
				e.Data = "text"
			})[0]

			return tcase{OrganizationID: e.OrganizationID, Err: assert.AnError}
		},
		"No entries": func(*testing.T, *DB) tcase {
			return tcase{Result: []activity.Entry{}}
		},
		"Entry on a branch": func(t *testing.T, db *DB) tcase {
			entries := prepDocumentActivityEntries(t, db, 1, nil)

			return tcase{OrganizationID: entries[0].OrganizationID, Result: entries}
		},
		"Entry about the whole document": func(t *testing.T, db *DB) tcase {
			doc := prepDocuments(t, db, 1, nil)[0]
			entries := prepDocumentActivityEntries(t, db, 1, func(_ int, e *activity.Entry) {
				e.DocumentID = doc.ID
				e.OrganizationID = doc.OrganizationID
			})

			return tcase{OrganizationID: doc.OrganizationID, Result: entries}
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

			res, err := db.fetchDocumentActivityEntries(ctx, db.sql, db.selectDocumentActivityEntry(db.builder.Select(), c.OrganizationID))
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}
