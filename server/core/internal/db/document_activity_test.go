package db

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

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

// editsBy keeps the content edits of the actor.
func editsBy(entries []activity.Entry, actor document.Actor) []activity.Entry {
	return slices.DeleteFunc(slices.Clone(entries), func(e activity.Entry) bool {
		return e.Type != activity.TypeContentEdited || e.Actor != actor
	})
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

func Test_agent_RecordDocumentContentEdit(t *testing.T) {
	type tcase struct {
		Doc            document.Document
		HistoryEntryID xid.ID
		Editors        []document.Actor
		Err            error
		// Check inspects the branch's entries, oldest first.
		Check func(t *testing.T, entries []activity.Entry)
	}

	// prep returns a branch and two users who can edit it.
	prep := func(t *testing.T, db *DB) (document.Document, document.Actor, document.Actor) {
		t.Helper()

		branch := prepDocumentBranches(t, db, 1, nil)[0]
		users := prepUsers(t, db, 2)

		return *branch,
			document.Actor{Kind: document.ActorKindUser, UserID: null.StringFrom(users[0])},
			document.Actor{Kind: document.ActorKindUser, UserID: null.StringFrom(users[1])}
	}

	// prepEdit stores a content edit entry of the editor, made the given
	// time ago.
	prepEdit := func(t *testing.T, db *DB, doc document.Document, ed document.Actor, ago time.Duration) activity.Entry {
		t.Helper()

		return storedEntry(t, prepDocumentActivityEntries(t, db, 1, func(_ int, e *activity.Entry) {
			*e = activity.NewContentEdited(ed, doc, xid.New(), timeutil.Now().Add(-ago).Truncate(time.Microsecond))
		})[0])
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Non-existent document": func(t *testing.T, db *DB) tcase {
			doc, alice, _ := prep(t, db)
			doc.ID = xid.New()

			return tcase{
				Doc:     doc,
				Editors: []document.Actor{alice},
				Err:     assert.AnError,
			}
		},

		"No editors": func(t *testing.T, db *DB) tcase {
			doc, _, _ := prep(t, db)

			return tcase{
				Doc: doc,
				Check: func(t *testing.T, entries []activity.Entry) {
					assert.Empty(t, entries)
				},
			}
		},
		"First edit of an editor": func(t *testing.T, db *DB) tcase {
			doc, alice, _ := prep(t, db)
			historyEntryID := xid.New()

			return tcase{
				Doc:            doc,
				HistoryEntryID: historyEntryID,
				Editors:        []document.Actor{alice},
				Check: func(t *testing.T, entries []activity.Entry) {
					require.Len(t, entries, 1)
					assert.Equal(t, alice, entries[0].Actor)
					assert.Equal(t, activity.TypeContentEdited, entries[0].Type)
					assert.Equal(t, &activity.ContentEdited{
						FirstVersionID: historyEntryID,
						LastVersionID:  historyEntryID,
					}, entries[0].Data)
					assert.WithinDuration(t, timeutil.Now(), entries[0].CreatedAt, time.Minute)
				},
			}
		},
		"Edit inside the window grows the open entry": func(t *testing.T, db *DB) tcase {
			doc, alice, bob := prep(t, db)
			sibling := prepDocumentBranches(t, db, 1, nil)[0]
			now := timeutil.Now().Truncate(time.Microsecond)

			// only a merge into the same branch, made after the entry last
			// grew, closes it. None of these do: a merge before it, a
			// merge into another branch and another editor's entry.
			before := activity.NewBranchMerged(alice, *sibling, doc, activity.Merge{})
			before.CreatedAt = now.Add(-20 * time.Minute)
			require.NoError(t, db.insertDocumentActivityEntries(t.Context(), db.sql, before))

			open := prepEdit(t, db, doc, alice, 10*time.Minute)
			require.NoError(t, db.insertDocumentActivityEntries(t.Context(), db.sql, activity.NewBranchMerged(alice, doc, *sibling, activity.Merge{})))
			prepEdit(t, db, doc, bob, time.Minute)

			historyEntryID := xid.New()

			return tcase{
				Doc:            doc,
				HistoryEntryID: historyEntryID,
				Editors:        []document.Actor{alice},
				Check: func(t *testing.T, entries []activity.Entry) {
					entries = editsBy(entries, alice)
					require.Len(t, entries, 1)
					assert.Equal(t, open.ID, entries[0].ID)
					assert.Equal(t, open.CreatedAt, entries[0].CreatedAt)
					assert.Equal(t, &activity.ContentEdited{
						FirstVersionID: open.Data.(*activity.ContentEdited).FirstVersionID,
						LastVersionID:  historyEntryID,
					}, entries[0].Data)
					assert.WithinDuration(t, timeutil.Now(), entries[0].UpdatedAt, time.Minute)
				},
			}
		},
		"Edit past the window opens a new entry": func(t *testing.T, db *DB) tcase {
			doc, alice, _ := prep(t, db)
			old := prepEdit(t, db, doc, alice, 31*time.Minute)

			return tcase{
				Doc:     doc,
				Editors: []document.Actor{alice},
				Check: func(t *testing.T, entries []activity.Entry) {
					require.Len(t, entries, 2)
					assert.Equal(t, old, entries[0])
					assert.Equal(t, alice, entries[1].Actor)
				},
			}
		},
		"Each editor gets their own entry": func(t *testing.T, db *DB) tcase {
			doc, alice, bob := prep(t, db)
			open := prepEdit(t, db, doc, alice, time.Minute)

			return tcase{
				Doc:     doc,
				Editors: []document.Actor{bob},
				Check: func(t *testing.T, entries []activity.Entry) {
					require.Len(t, entries, 2)
					assert.Equal(t, open, entries[0])
					assert.Equal(t, bob, entries[1].Actor)
				},
			}
		},
		"Two editors in one persist": func(t *testing.T, db *DB) tcase {
			doc, alice, bob := prep(t, db)

			return tcase{
				Doc:     doc,
				Editors: []document.Actor{alice, bob},
				Check: func(t *testing.T, entries []activity.Entry) {
					require.Len(t, entries, 2)
					assert.ElementsMatch(
						t,
						[]document.Actor{alice, bob},
						[]document.Actor{entries[0].Actor, entries[1].Actor},
					)
				},
			}
		},
		"A user and their MCP client get separate entries": func(t *testing.T, db *DB) tcase {
			doc, alice, _ := prep(t, db)
			open := prepEdit(t, db, doc, alice, time.Minute)

			mcp := document.MCPActor(alice.UserID.String, "client-1")

			return tcase{
				Doc:     doc,
				Editors: []document.Actor{mcp},
				Check: func(t *testing.T, entries []activity.Entry) {
					require.Len(t, entries, 2)
					assert.Equal(t, open, entries[0])
					assert.Equal(t, mcp, entries[1].Actor)
				},
			}
		},
		"Two MCP clients of one user get separate entries": func(t *testing.T, db *DB) tcase {
			doc, alice, _ := prep(t, db)

			desktop := document.MCPActor(alice.UserID.String, "desktop")
			cursor := document.MCPActor(alice.UserID.String, "cursor")

			open := prepEdit(t, db, doc, desktop, time.Minute)

			return tcase{
				Doc:     doc,
				Editors: []document.Actor{cursor},
				Check: func(t *testing.T, entries []activity.Entry) {
					require.Len(t, entries, 2)
					assert.Equal(t, open, entries[0])
					assert.Equal(t, cursor, entries[1].Actor)
				},
			}
		},
		"An entry of another organization stays closed": func(t *testing.T, db *DB) tcase {
			doc, alice, _ := prep(t, db)
			foreign := prepEdit(t, db, doc, alice, 10*time.Minute)

			_, err := db.sql.Exec(
				"UPDATE document_activity_entries SET fk_organization_id = $1 WHERE id = $2",
				prepOrganizations(t, db, 1)[0],
				foreign.ID,
			)
			require.NoError(t, err)

			return tcase{
				Doc:     doc,
				Editors: []document.Actor{alice},
				Check: func(t *testing.T, entries []activity.Entry) {
					require.Len(t, entries, 1)
					assert.NotEqual(t, foreign.ID, entries[0].ID)
					assert.Equal(t, activity.TypeContentEdited, entries[0].Type)
				},
			}
		},
		"An entry stays closed after a merge on its branch": func(t *testing.T, db *DB) tcase {
			doc, alice, _ := prep(t, db)
			sibling := prepDocumentBranches(t, db, 1, nil)[0]
			old := prepEdit(t, db, doc, alice, 10*time.Minute)
			require.NoError(t, db.insertDocumentActivityEntries(t.Context(), db.sql, activity.NewBranchMerged(alice, *sibling, doc, activity.Merge{})))

			return tcase{
				Doc:     doc,
				Editors: []document.Actor{alice},
				Check: func(t *testing.T, entries []activity.Entry) {
					entries = editsBy(entries, alice)
					require.Len(t, entries, 2)
					assert.Equal(t, old, entries[0])
				},
			}
		},

		"Another type of entry stays closed": func(t *testing.T, db *DB) tcase {
			doc, alice, _ := prep(t, db)
			other := prepDocumentActivityEntries(t, db, 1, func(_ int, e *activity.Entry) {
				e.Actor = alice
				e.Branch = null.ValueFrom(activity.BranchRef{ID: doc.BranchID})
				e.DocumentID = doc.ID
				e.OrganizationID = doc.OrganizationID
			})[0]

			return tcase{
				Doc:     doc,
				Editors: []document.Actor{alice},
				Check: func(t *testing.T, entries []activity.Entry) {
					require.Len(t, entries, 2)
					assert.Equal(t, storedEntry(t, other), entries[0])
					assert.Equal(t, activity.TypeContentEdited, entries[1].Type)
				},
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			first, err := db.RecordDocumentContentEdit(t.Context(), c.Doc, c.HistoryEntryID, c.Editors)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			entries := fetchStoredDocumentActivityEntries(t, db, c.Doc.OrganizationID, c.Doc.BranchID)
			c.Check(t, entries)

			if len(c.Editors) == 0 {
				assert.False(t, first.Valid)

				return
			}

			// the returned entry is the one that holds the first editor's
			// newest edit.
			edits := editsBy(entries, c.Editors[0])
			assert.Equal(t, null.ValueFrom(edits[len(edits)-1].ID), first)
		})
	}
}

func Test_agent_RecordDocumentValueChange(t *testing.T) {
	type tcase struct {
		Entry activity.Entry
		Err   error
		// Result lists the values of the branch's renames afterwards,
		// oldest first.
		Result []activity.ValueChange
	}

	// rename returns the entry of a rename made the given time ago.
	rename := func(actor document.Actor, doc document.Document, from, to string, ago time.Duration) activity.Entry {
		before, after := doc, doc
		before.BranchName, after.BranchName = from, to

		e := activity.NewBranchUpdated(actor, before, after)[0]
		e.Type = activity.TypeDocumentRenamed
		e.CreatedAt = timeutil.Now().Add(-ago).Truncate(time.Microsecond)
		e.UpdatedAt = e.CreatedAt

		return e
	}

	// prep returns a branch and two users who can rename it.
	prep := func(t *testing.T, db *DB) (document.Document, document.Actor, document.Actor) {
		t.Helper()

		users := prepUsers(t, db, 2)

		return *prepDocumentBranches(t, db, 1, nil)[0], document.UserActor(users[0]), document.UserActor(users[1])
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Non-existent document": func(t *testing.T, db *DB) tcase {
			doc, alice, _ := prep(t, db)
			doc.ID = xid.New()

			return tcase{
				Entry: rename(alice, doc, "a", "b", 0),
				Err:   assert.AnError,
			}
		},
		"First change": func(t *testing.T, db *DB) tcase {
			doc, alice, _ := prep(t, db)

			return tcase{
				Entry:  rename(alice, doc, "a", "b", 0),
				Result: []activity.ValueChange{{From: "a", To: "b"}},
			}
		},
		"Later change of the same person joins the first": func(t *testing.T, db *DB) tcase {
			doc, alice, _ := prep(t, db)
			require.NoError(t, db.insertDocumentActivityEntries(t.Context(), db.sql, rename(alice, doc, "a", "b", time.Minute)))

			return tcase{
				Entry:  rename(alice, doc, "b", "c", 0),
				Result: []activity.ValueChange{{From: "a", To: "c"}},
			}
		},
		"Change back to the first value leaves no entry": func(t *testing.T, db *DB) tcase {
			doc, alice, _ := prep(t, db)
			require.NoError(t, db.insertDocumentActivityEntries(t.Context(), db.sql, rename(alice, doc, "a", "b", time.Minute)))

			return tcase{
				Entry:  rename(alice, doc, "b", "a", 0),
				Result: []activity.ValueChange{},
			}
		},
		"Change past the window": func(t *testing.T, db *DB) tcase {
			doc, alice, _ := prep(t, db)
			require.NoError(t, db.insertDocumentActivityEntries(t.Context(), db.sql, rename(alice, doc, "a", "b", 31*time.Minute)))

			return tcase{
				Entry:  rename(alice, doc, "b", "c", 0),
				Result: []activity.ValueChange{{From: "a", To: "b"}, {From: "b", To: "c"}},
			}
		},
		"Change after another person's": func(t *testing.T, db *DB) tcase {
			doc, alice, bob := prep(t, db)
			require.NoError(t, db.insertDocumentActivityEntries(
				t.Context(),
				db.sql,
				rename(alice, doc, "a", "b", 2*time.Minute),
				rename(bob, doc, "b", "c", time.Minute),
			))

			return tcase{
				Entry:  rename(alice, doc, "c", "d", 0),
				Result: []activity.ValueChange{{From: "a", To: "b"}, {From: "b", To: "c"}, {From: "c", To: "d"}},
			}
		},
		"Change after a merge": func(t *testing.T, db *DB) tcase {
			doc, alice, _ := prep(t, db)
			source := doc
			source.BranchID = xid.New()

			merge := activity.NewBranchMerged(alice, source, doc, activity.Merge{})
			merge.CreatedAt = timeutil.Now().Add(-time.Minute)

			require.NoError(t, db.insertDocumentActivityEntries(
				t.Context(),
				db.sql,
				rename(alice, doc, "a", "b", 2*time.Minute),
				merge,
			))

			return tcase{
				Entry:  rename(alice, doc, "b", "c", 0),
				Result: []activity.ValueChange{{From: "a", To: "b"}, {From: "b", To: "c"}},
			}
		},
		"Change after the branch was merged into another": func(t *testing.T, db *DB) tcase {
			doc, alice, _ := prep(t, db)
			target := doc
			target.BranchID = xid.New()

			merge := activity.NewBranchMerged(alice, doc, target, activity.Merge{})
			merge.CreatedAt = timeutil.Now().Add(-time.Minute)

			require.NoError(t, db.insertDocumentActivityEntries(
				t.Context(),
				db.sql,
				rename(alice, doc, "a", "b", 2*time.Minute),
				merge,
			))

			return tcase{
				Entry:  rename(alice, doc, "b", "a", 0),
				Result: []activity.ValueChange{{From: "a", To: "b"}, {From: "b", To: "a"}},
			}
		},
		"Change on another branch": func(t *testing.T, db *DB) tcase {
			doc, alice, _ := prep(t, db)
			other := doc
			other.BranchID = xid.New()
			require.NoError(t, db.insertDocumentActivityEntries(t.Context(), db.sql, rename(alice, other, "a", "b", time.Minute)))

			return tcase{
				Entry:  rename(alice, doc, "b", "c", 0),
				Result: []activity.ValueChange{{From: "b", To: "c"}},
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			err := db.RecordDocumentValueChange(t.Context(), c.Entry)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			res := []activity.ValueChange{}

			for _, e := range selectStoredEntries(t, db, c.Entry.OrganizationID, sq.Eq{
				"fk_branch_id": c.Entry.Branch.V.ID,
				"type":         c.Entry.Type,
			}) {
				res = append(res, *e.Data.(*activity.ValueChange))
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_agent_recordDocumentActivityEntry(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		Entry            activity.Entry
		Result           xid.ID
		Data             *activity.ValueChange
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			return tcase{
				CancelledContext: true,
				Entry:            prepDocumentActivityEntries(t, db, 1, nil)[0],
				Err:              assert.AnError,
			}
		},
		"No open entry": func(t *testing.T, db *DB) tcase {
			e := prepDocumentActivityEntries(t, db, 1, nil)[0]
			e.ID = xid.New()
			e.Type = activity.TypeDocumentRenamed

			return tcase{
				Entry:  e,
				Result: e.ID,
				Data:   &activity.ValueChange{From: "old", To: "new"},
			}
		},
		"Open entry": func(t *testing.T, db *DB) tcase {
			open := prepDocumentActivityEntries(t, db, 1, func(_ int, e *activity.Entry) {
				e.Actor = document.UserActor(prepUsers(t, db, 1)[0])
			})[0]

			e := open
			e.ID = xid.New()
			e.Data = &activity.ValueChange{From: "new", To: "newest"}

			return tcase{
				Entry:  e,
				Result: open.ID,
				Data:   &activity.ValueChange{From: "old", To: "newest"},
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

			var id xid.ID

			err := sqlutil.WrapTx(t.Context(), db.sql, func(tx *sqlx.Tx) error {
				if c.CancelledContext {
					cancel()
				}

				var err error

				id, err = db.recordDocumentActivityEntry(ctx, tx, c.Entry, db.selectOpenDocumentActivityEntry(c.Entry), "to")

				return err
			})
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, id)

			stored := selectStoredEntries(t, db, c.Entry.OrganizationID, sq.Eq{"id": id})
			require.Len(t, stored, 1)
			assert.Equal(t, c.Data, stored[0].Data)
		})
	}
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
				activity.NewReviewEntry(document.SystemActor(), activity.TypeReviewApproved, *branch),
				activity.NewReviewEntry(document.SystemActor(), activity.TypeReviewApproved, document.Document{BranchID: xid.New()}),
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
				activity.NewReviewEntry(document.SystemActor(), activity.TypeReviewApproved, *branch),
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
				activity.NewReviewEntry(document.SystemActor(), activity.TypeReviewApproved, target),
				activity.NewReviewEntry(document.SystemActor(), activity.TypeReviewApproved, *branch),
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
				activity.NewReviewEntry(document.SystemActor(), activity.TypeReviewApproved, *branch),
				activity.NewReviewEntry(document.SystemActor(), activity.TypeReviewApproved, second),
				activity.NewReviewEntry(document.SystemActor(), activity.TypeReviewApproved, other),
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
				activity.NewCommentEntry(document.UserActor(users[0]), activity.TypeCommentResolved, c[1]),
				activity.NewCommentEntry(document.UserActor(users[0]), activity.TypeCommentCreated, c[0]),
				activity.NewCommentEntry(document.UserActor(users[0]), activity.TypeCommentCreated, c[1]),
				activity.NewCommentEntry(document.UserActor(users[0]), activity.TypeCommentCreated, c[2]),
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
				activity.NewCommentEntry(document.SystemActor(), activity.TypeCommentResolved, c[0]),
				activity.NewCommentEntry(document.SystemActor(), activity.TypeCommentResolved, c[1]),
				activity.NewCommentReplied(document.SystemActor(), c[0], reply),
				activity.NewCommentEntry(document.SystemActor(), activity.TypeCommentCreated, c[0]),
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
				activity.NewCommentEntry(document.SystemActor(), activity.TypeCommentCreated, c[0]),
				activity.NewCommentEntry(document.SystemActor(), activity.TypeCommentCreated, c[1]),
				activity.NewCommentEntry(document.SystemActor(), activity.TypeCommentCreated, c[2]),
				activity.NewCommentEntry(document.SystemActor(), activity.TypeCommentCreated, c[3]),
				activity.NewCommentEntry(document.SystemActor(), activity.TypeCommentCreated, c[4]),
				activity.NewCommentEntry(document.SystemActor(), activity.TypeCommentCreated, c[5]),
				activity.NewCommentEntry(document.SystemActor(), activity.TypeCommentReopened, c[0]),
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
				activity.NewCommentEntry(document.SystemActor(), activity.TypeCommentCreated, c),
				activity.NewContentEdited(document.SystemActor(), *doc, versions[1].ID, time.Time{}),
			)

			return tcase{
				DocumentID:     doc.ID,
				OrganizationID: doc.OrganizationID,
				Result:         ids(entries, 0, 1),
				Check: func(t *testing.T, _ *DB, page activity.Page) {
					assert.Equal(t, doc.BranchName, page.Entries[0].Branch.V.Name)
					assert.Equal(t, c.ID, page.Entries[0].Data.(*activity.Thread).Thread.ID)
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

			res, err := db.fetchDocumentActivityEntries(ctx, db.selectDocumentActivityEntry(db.builder.Select(), c.OrganizationID))
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}
