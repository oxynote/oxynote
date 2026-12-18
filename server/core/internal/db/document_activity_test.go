package db

import (
	"context"
	"slices"
	"testing"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/guregu/null/v5"
	"github.com/jmoiron/sqlx"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	"github.com/oxynote/oxynote/server/core/internal/document/comment"
	"github.com/oxynote/oxynote/server/core/internal/document/history"
	"github.com/oxynote/oxynote/server/core/internal/tag"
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
			Actor: activity.Actor{
				Kind: activity.ActorKindUser,
			},
			ID:       xid.NewWithTime(at),
			Type:     activity.TypeBranchRenamed,
			Category: activity.CategoryBranch,
			Metadata: activity.Metadata{
				"from": "old",
				"to":   "new",
			},
			CreatedAt: at,
			UpdatedAt: at,
		}

		if fn != nil {
			fn(i, &e)
		}

		if e.DocumentID.IsZero() {
			if branch == nil {
				branch = prepDocumentBranches(t, db, 1, nil)[0]
			}

			e.BranchID = null.ValueFrom(branch.BranchID)
			e.DocumentID = branch.ID
			e.OrganizationID = branch.OrganizationID
		}

		res[i] = e

		require.NoError(t, db.InsertDocumentActivityEntries(t.Context(), e))
	}

	return res
}

// editsBy keeps the content edit entries of the actor.
func editsBy(entries []activity.Entry, actor activity.Actor) []activity.Entry {
	return slices.DeleteFunc(slices.Clone(entries), func(e activity.Entry) bool {
		return e.Type != activity.TypeContentEdited || e.Actor != actor
	})
}

// fetchStoredDocumentActivityEntries reads the branch's entry rows as
// stored, oldest first.
func fetchStoredDocumentActivityEntries(t *testing.T, db *DB, organizationID string, branchID xid.ID) []activity.Entry {
	t.Helper()

	q, args := db.selectDocumentActivityEntry(db.builder.Select(), organizationID).
		Where(sq.Eq{"fk_branch_id": branchID}).
		OrderBy("created_at ASC", "id ASC").
		MustSql()

	entries := []activity.Entry{}
	require.NoError(t, sqlx.SelectContext(t.Context(), db.sql, &entries, q, args...))

	return entries
}

// fetchFirstDocumentCommentRevision reads the oldest revision of the
// comment.
func fetchFirstDocumentCommentRevision(t *testing.T, db *DB, commentID xid.ID) comment.Revision {
	t.Helper()

	var rev comment.Revision
	require.NoError(t, db.sql.Get(
		&rev,
		"SELECT * FROM document_comment_revisions WHERE fk_document_comment_id = $1 ORDER BY created_at, id LIMIT 1",
		commentID,
	))

	return rev
}

// fetchFirstDocumentCommentReplyRevision reads the oldest revision of the
// reply.
func fetchFirstDocumentCommentReplyRevision(t *testing.T, db *DB, replyID xid.ID) comment.ReplyRevision {
	t.Helper()

	var rev comment.ReplyRevision
	require.NoError(t, db.sql.Get(
		&rev,
		"SELECT * FROM document_comment_reply_revisions WHERE fk_document_comment_reply_id = $1 ORDER BY created_at, id LIMIT 1",
		replyID,
	))

	return rev
}

func Test_agent_InsertDocumentActivityEntries(t *testing.T) {
	t.Parallel()

	db := prepTempDB(t)
	e := prepDocumentActivityEntries(t, db, 1, nil)[0]

	// error
	dup := e
	require.Error(t, db.InsertDocumentActivityEntries(t.Context(), dup))

	// success
	e.ID = xid.New()
	require.NoError(t, db.InsertDocumentActivityEntries(t.Context(), e))
	assert.Len(t, fetchStoredDocumentActivityEntries(t, db, e.OrganizationID, e.BranchID.V), 2)
}

func Test_agent_insertDocumentActivityEntries(t *testing.T) {
	type tcase struct {
		Entries []activity.Entry
		Err     error
		// Result lists the branch's entries afterwards, oldest first.
		Result []activity.Entry
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"No entries": func(_ *testing.T, _ *DB) tcase {
			return tcase{}
		},
		"Non-existent branch": func(_ *testing.T, _ *DB) tcase {
			return tcase{
				Entries: []activity.Entry{{
					Actor:          activity.Actor{Kind: activity.ActorKindUser},
					ID:             xid.New(),
					OrganizationID: "non-existent-org-id",
					DocumentID:     xid.New(),
					BranchID:       null.ValueFrom(xid.New()),
					Type:           activity.TypeContentEdited,
					Category:       activity.CategoryContent,
					Metadata:       activity.Metadata{},
					CreatedAt:      timeutil.Now().Truncate(time.Microsecond),
					UpdatedAt:      timeutil.Now().Truncate(time.Microsecond),
				}},
				Err: assert.AnError,
			}
		},
		"Successful insert": func(t *testing.T, db *DB) tcase {
			branch := prepDocumentBranches(t, db, 1, nil)[0]
			userID := prepUsers(t, db, 1)[0]
			at := timeutil.Now().Truncate(time.Microsecond)

			entries := []activity.Entry{
				{
					Actor: activity.Actor{
						Kind:     activity.ActorKindMCP,
						UserID:   null.StringFrom(userID),
						ClientID: null.StringFrom("client-1"),
					},
					Target:         activity.NewTarget(activity.TargetKindReplyRevision, xid.New().String()),
					ID:             xid.New(),
					OrganizationID: branch.OrganizationID,
					DocumentID:     branch.ID,
					BranchID:       null.ValueFrom(branch.BranchID),
					Type:           activity.TypeCommentReplied,
					Category:       activity.CategoryComment,
					Metadata:       activity.Metadata{"count": float64(2)},
					CreatedAt:      at,
					UpdatedAt:      at,
				},
				{
					Actor:          activity.SystemActor(),
					ID:             xid.New(),
					OrganizationID: branch.OrganizationID,
					DocumentID:     branch.ID,
					BranchID:       null.ValueFrom(branch.BranchID),
					Type:           activity.TypeHookTriggered,
					Category:       activity.CategoryHook,
					Metadata:       activity.Metadata{},
					CreatedAt:      at.Add(time.Second),
					UpdatedAt:      at.Add(time.Second),
				},
			}

			return tcase{
				Entries: entries,
				Result:  entries,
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

			if err != nil || len(c.Result) == 0 {
				return
			}

			assert.Equal(t, c.Result, fetchStoredDocumentActivityEntries(t, db, c.Result[0].OrganizationID, c.Result[0].BranchID.V))
		})
	}
}

func Test_agent_RecordDocumentContentEdit(t *testing.T) {
	type tcase struct {
		Doc            document.Document
		HistoryEntryID xid.ID
		Editors        []activity.Actor
		Err            error
		// Check inspects the branch's entries, oldest first.
		Check func(t *testing.T, entries []activity.Entry)
	}

	// prep returns a branch and two users who can edit it.
	prep := func(t *testing.T, db *DB) (document.Document, activity.Actor, activity.Actor) {
		t.Helper()

		branch := prepDocumentBranches(t, db, 1, nil)[0]
		users := prepUsers(t, db, 2)

		return *branch,
			activity.Actor{Kind: activity.ActorKindUser, UserID: null.StringFrom(users[0])},
			activity.Actor{Kind: activity.ActorKindUser, UserID: null.StringFrom(users[1])}
	}

	// prepEdit stores a content edit entry of the editor, made the given
	// time ago.
	prepEdit := func(t *testing.T, db *DB, doc document.Document, ed activity.Actor, ago time.Duration) activity.Entry {
		t.Helper()

		return prepDocumentActivityEntries(t, db, 1, func(_ int, e *activity.Entry) {
			*e = activity.NewContentEdited(ed, doc, xid.New(), timeutil.Now().Add(-ago).Truncate(time.Microsecond))
		})[0]
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Non-existent branch": func(t *testing.T, db *DB) tcase {
			doc, alice, _ := prep(t, db)
			doc.BranchID = xid.New()

			return tcase{
				Doc:     doc,
				Editors: []activity.Actor{alice},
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
				Editors:        []activity.Actor{alice},
				Check: func(t *testing.T, entries []activity.Entry) {
					require.Len(t, entries, 1)
					assert.Equal(t, alice, entries[0].Actor)
					assert.Equal(t, activity.NewTarget(activity.TargetKindHistoryEntry, historyEntryID.String()), entries[0].Target)
					assert.Equal(t, activity.Metadata{activity.MetaKeyFromHistoryEntryID: historyEntryID.String()}, entries[0].Metadata)
					assert.Equal(t, activity.TypeContentEdited, entries[0].Type)
					assert.Equal(t, activity.CategoryContent, entries[0].Category)
					assert.Equal(t, doc.ID, entries[0].DocumentID)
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
			// merge into another branch, the merge's entry on the branch
			// it came from, and another editor's entry.
			before := activity.NewBranchMerged(alice, *sibling, doc, xid.New())[1]
			before.CreatedAt = now.Add(-20 * time.Minute)
			before.UpdatedAt = before.CreatedAt
			require.NoError(t, db.InsertDocumentActivityEntries(t.Context(), before))

			open := prepEdit(t, db, doc, alice, 10*time.Minute)
			require.NoError(t, db.InsertDocumentActivityEntries(t.Context(), activity.NewBranchMerged(alice, doc, *sibling, xid.New())...))
			prepEdit(t, db, doc, bob, time.Minute)

			historyEntryID := xid.New()

			return tcase{
				Doc:            doc,
				HistoryEntryID: historyEntryID,
				Editors:        []activity.Actor{alice},
				Check: func(t *testing.T, entries []activity.Entry) {
					entries = editsBy(entries, alice)
					require.Len(t, entries, 1)
					assert.Equal(t, open.ID, entries[0].ID)
					assert.Equal(t, open.CreatedAt, entries[0].CreatedAt)
					assert.Equal(t, activity.NewTarget(activity.TargetKindHistoryEntry, historyEntryID.String()), entries[0].Target)
					assert.Equal(t, open.Metadata, entries[0].Metadata)
					assert.WithinDuration(t, timeutil.Now(), entries[0].UpdatedAt, time.Minute)
				},
			}
		},
		"Edit past the window opens a new entry": func(t *testing.T, db *DB) tcase {
			doc, alice, _ := prep(t, db)
			old := prepEdit(t, db, doc, alice, 31*time.Minute)

			return tcase{
				Doc:     doc,
				Editors: []activity.Actor{alice},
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
				Editors: []activity.Actor{bob},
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
				Editors: []activity.Actor{alice, bob},
				Check: func(t *testing.T, entries []activity.Entry) {
					require.Len(t, entries, 2)
					assert.ElementsMatch(
						t,
						[]activity.Actor{alice, bob},
						[]activity.Actor{entries[0].Actor, entries[1].Actor},
					)
				},
			}
		},
		"A user and their MCP client get separate entries": func(t *testing.T, db *DB) tcase {
			doc, alice, _ := prep(t, db)
			open := prepEdit(t, db, doc, alice, time.Minute)

			mcp := activity.Actor{
				Kind:     activity.ActorKindMCP,
				UserID:   alice.UserID,
				ClientID: null.StringFrom("client-1"),
			}

			return tcase{
				Doc:     doc,
				Editors: []activity.Actor{mcp},
				Check: func(t *testing.T, entries []activity.Entry) {
					require.Len(t, entries, 2)
					assert.Equal(t, open, entries[0])
					assert.Equal(t, mcp, entries[1].Actor)
				},
			}
		},
		"Two MCP clients of one user get separate entries": func(t *testing.T, db *DB) tcase {
			doc, alice, _ := prep(t, db)

			desktop := activity.Actor{
				Kind:     activity.ActorKindMCP,
				UserID:   alice.UserID,
				ClientID: null.StringFrom("desktop"),
			}
			cursor := desktop
			cursor.ClientID = null.StringFrom("cursor")

			open := prepEdit(t, db, doc, desktop, time.Minute)

			return tcase{
				Doc:     doc,
				Editors: []activity.Actor{cursor},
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
				Editors: []activity.Actor{alice},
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
			require.NoError(t, db.InsertDocumentActivityEntries(t.Context(), activity.NewBranchMerged(alice, *sibling, doc, xid.New())...))

			return tcase{
				Doc:     doc,
				Editors: []activity.Actor{alice},
				Check: func(t *testing.T, entries []activity.Entry) {
					entries = editsBy(entries, alice)
					require.Len(t, entries, 2)
					assert.Equal(t, old, entries[0])
				},
			}
		},
		"An entry without a history link stays closed": func(t *testing.T, db *DB) tcase {
			doc, alice, _ := prep(t, db)
			old := prepDocumentActivityEntries(t, db, 1, func(_ int, e *activity.Entry) {
				*e = activity.NewContentEdited(alice, doc, xid.New(), timeutil.Now().Add(-10*time.Minute).Truncate(time.Microsecond))
				e.Target = activity.Target{}
				e.Metadata = activity.Metadata{}
			})[0]

			return tcase{
				Doc:     doc,
				Editors: []activity.Actor{alice},
				Check: func(t *testing.T, entries []activity.Entry) {
					require.Len(t, entries, 2)
					assert.Equal(t, old, entries[0])
					assert.Equal(t, activity.TargetKindHistoryEntry, entries[1].Target.Kind.V)
				},
			}
		},
		"Another type of entry stays closed": func(t *testing.T, db *DB) tcase {
			doc, alice, _ := prep(t, db)
			other := prepDocumentActivityEntries(t, db, 1, func(_ int, e *activity.Entry) {
				e.Actor = alice
				e.BranchID = null.ValueFrom(doc.BranchID)
				e.DocumentID = doc.ID
				e.OrganizationID = doc.OrganizationID
			})[0]

			return tcase{
				Doc:     doc,
				Editors: []activity.Actor{alice},
				Check: func(t *testing.T, entries []activity.Entry) {
					require.Len(t, entries, 2)
					assert.Equal(t, other, entries[0])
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

			err := db.RecordDocumentContentEdit(t.Context(), c.Doc, c.HistoryEntryID, c.Editors)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			c.Check(t, fetchStoredDocumentActivityEntries(t, db, c.Doc.OrganizationID, c.Doc.BranchID))
		})
	}
}

func Test_agent_RecordDocumentTagChange(t *testing.T) {
	type tcase struct {
		Doc   document.Document
		TagID xid.ID
		Err   error
		// Check inspects the branch's entries, oldest first.
		Check func(t *testing.T, entries []activity.Entry)
	}

	actor := activity.Actor{Kind: activity.ActorKindSystem}

	// prep returns a branch and a tag of its organization.
	prep := func(t *testing.T, db *DB) (document.Document, tag.Tag) {
		t.Helper()

		branch := prepDocumentBranches(t, db, 1, nil)[0]
		tg := prepTags(t, db, 1, func(_ int, tg *tag.Tag) {
			tg.OrganizationID = branch.OrganizationID
		})[0]

		return *branch, tg
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Tag of another organization": func(t *testing.T, db *DB) tcase {
			doc, _ := prep(t, db)

			return tcase{
				Doc:   doc,
				TagID: prepTags(t, db, 1, nil)[0].ID,
				Err:   assert.AnError,
			}
		},
		"Non-existent branch": func(t *testing.T, db *DB) tcase {
			doc, tg := prep(t, db)
			doc.BranchID = xid.New()

			return tcase{
				Doc:   doc,
				TagID: tg.ID,
				Err:   assert.AnError,
			}
		},
		"Successful record": func(t *testing.T, db *DB) tcase {
			doc, tg := prep(t, db)

			return tcase{
				Doc:   doc,
				TagID: tg.ID,
				Check: func(t *testing.T, entries []activity.Entry) {
					require.Len(t, entries, 1)
					assert.Equal(t, actor, entries[0].Actor)
					assert.Equal(t, activity.TypeTagAssigned, entries[0].Type)
					assert.Equal(t, activity.NewTarget(activity.TargetKindTag, tg.ID.String()), entries[0].Target)
					assert.Equal(t, activity.Metadata{activity.MetaKeyTagName: tg.TagName}, entries[0].Metadata)
				},
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			err := db.RecordDocumentTagChange(t.Context(), actor, activity.TypeTagAssigned, c.Doc, c.TagID)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			c.Check(t, fetchStoredDocumentActivityEntries(t, db, c.Doc.OrganizationID, c.Doc.BranchID))
		})
	}
}

func Test_agent_FetchDocumentActivityEntries(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		DocumentID       xid.ID
		BranchID         xid.ID
		OrganizationID   string
		Query            activity.Query
		Result           activity.Page
		Err              error
		// Check inspects the pages after the first one.
		Check func(t *testing.T, db *DB, first activity.Page)
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Error returned by the entry read": func(t *testing.T, db *DB) tcase {
			e := prepDocumentActivityEntries(t, db, 1, nil)[0]

			return tcase{
				CancelledContext: true,
				DocumentID:       e.DocumentID,
				BranchID:         e.BranchID.V,
				OrganizationID:   e.OrganizationID,
				Query:            activity.Query{Limit: 10},
				Err:              assert.AnError,
			}
		},
		"No entries": func(t *testing.T, db *DB) tcase {
			branch := prepDocumentBranches(t, db, 1, nil)[0]

			return tcase{
				DocumentID:     branch.ID,
				BranchID:       branch.BranchID,
				OrganizationID: branch.OrganizationID,
				Query:          activity.Query{Limit: 10},
				Result:         activity.Page{Entries: []activity.Entry{}},
			}
		},
		"Newest entries up to the limit, with the next cursor": func(t *testing.T, db *DB) tcase {
			entries := prepDocumentActivityEntries(t, db, 3, nil)

			return tcase{
				DocumentID:     entries[0].DocumentID,
				BranchID:       entries[0].BranchID.V,
				OrganizationID: entries[0].OrganizationID,
				Query:          activity.Query{Limit: 2},
				Result: activity.Page{
					Entries: entries[:2],
					Next:    null.ValueFrom(entries[1].ID),
				},
			}
		},
		"A full last page has no next cursor": func(t *testing.T, db *DB) tcase {
			entries := prepDocumentActivityEntries(t, db, 2, nil)

			return tcase{
				DocumentID:     entries[0].DocumentID,
				BranchID:       entries[0].BranchID.V,
				OrganizationID: entries[0].OrganizationID,
				Query:          activity.Query{Limit: 2},
				Result:         activity.Page{Entries: entries},
			}
		},
		"Walking the cursor returns every entry once": func(t *testing.T, db *DB) tcase {
			// every second entry is the document's, so the walk crosses
			// from one part of the log to the other.
			branch := prepDocumentBranches(t, db, 1, nil)[0]
			entries := prepDocumentActivityEntries(t, db, 5, func(i int, e *activity.Entry) {
				e.DocumentID = branch.ID
				e.OrganizationID = branch.OrganizationID

				if i%2 == 0 {
					e.BranchID = null.ValueFrom(branch.BranchID)
				}
			})
			qr := activity.Query{Limit: 1}

			return tcase{
				DocumentID:     branch.ID,
				BranchID:       branch.BranchID,
				OrganizationID: branch.OrganizationID,
				Query:          qr,
				Result: activity.Page{
					Entries: entries[:1],
					Next:    null.ValueFrom(entries[0].ID),
				},
				Check: func(t *testing.T, db *DB, firstPage activity.Page) {
					walked := firstPage.Entries

					for page := firstPage; page.Next.Valid; {
						qr.Before = page.Next.V

						var err error

						page, err = db.FetchDocumentActivityEntries(t.Context(), branch.ID, branch.BranchID, branch.OrganizationID, qr)
						require.NoError(t, err)

						walked = append(walked, page.Entries...)
					}

					assert.Equal(t, entries, walked)
				},
			}
		},
		"Entries after the cursor": func(t *testing.T, db *DB) tcase {
			entries := prepDocumentActivityEntries(t, db, 3, nil)

			return tcase{
				DocumentID:     entries[0].DocumentID,
				BranchID:       entries[0].BranchID.V,
				OrganizationID: entries[0].OrganizationID,
				Query:          activity.Query{Before: entries[0].ID, Limit: 10},
				Result:         activity.Page{Entries: entries[1:]},
			}
		},
		"Entries with the same time are ordered by id": func(t *testing.T, db *DB) tcase {
			at := timeutil.Now().Truncate(time.Microsecond)
			entries := prepDocumentActivityEntries(t, db, 3, func(_ int, e *activity.Entry) {
				e.CreatedAt = at
				e.UpdatedAt = at
			})

			// the ids still carry descending times, so they order the
			// entries as before.
			return tcase{
				DocumentID:     entries[0].DocumentID,
				BranchID:       entries[0].BranchID.V,
				OrganizationID: entries[0].OrganizationID,
				Query:          activity.Query{Before: entries[0].ID, Limit: 10},
				Result:         activity.Page{Entries: entries[1:]},
			}
		},
		"Cursor from another branch": func(t *testing.T, db *DB) tcase {
			branches := prepDocumentBranches(t, db, 2, nil)
			entries := prepDocumentActivityEntries(t, db, 2, func(i int, e *activity.Entry) {
				e.DocumentID = branches[i].ID
				e.OrganizationID = branches[i].OrganizationID
				e.BranchID = null.ValueFrom(branches[i].BranchID)
			})

			return tcase{
				DocumentID:     branches[1].ID,
				BranchID:       branches[1].BranchID,
				OrganizationID: branches[1].OrganizationID,
				Query:          activity.Query{Before: entries[0].ID, Limit: 10},
				Result:         activity.Page{Entries: []activity.Entry{}},
			}
		},

		"Entries of the given categories": func(t *testing.T, db *DB) tcase {
			entries := prepDocumentActivityEntries(t, db, 3, func(i int, e *activity.Entry) {
				tp := []activity.Type{
					activity.TypeTagAssigned,
					activity.TypeBranchRenamed,
					activity.TypeReviewApproved,
				}[i]

				e.Type = tp
				e.Category = tp.Category()
			})

			return tcase{
				DocumentID:     entries[0].DocumentID,
				BranchID:       entries[0].BranchID.V,
				OrganizationID: entries[0].OrganizationID,
				Query: activity.Query{
					Categories: []activity.Category{activity.CategoryTag, activity.CategoryReview},
					Limit:      10,
				},
				Result: activity.Page{Entries: []activity.Entry{entries[0], entries[2]}},
			}
		},
		"Entries of another branch are left out": func(t *testing.T, db *DB) tcase {
			entries := prepDocumentActivityEntries(t, db, 1, nil)
			prepDocumentActivityEntries(t, db, 1, nil)

			return tcase{
				DocumentID:     entries[0].DocumentID,
				BranchID:       entries[0].BranchID.V,
				OrganizationID: entries[0].OrganizationID,
				Query:          activity.Query{Limit: 10},
				Result:         activity.Page{Entries: entries},
			}
		},
		"Document entries show on every branch": func(t *testing.T, db *DB) tcase {
			branches := prepDocumentBranches(t, db, 2, nil)
			entries := prepDocumentActivityEntries(t, db, 4, func(i int, e *activity.Entry) {
				e.DocumentID = branches[0].ID
				e.OrganizationID = branches[0].OrganizationID
				e.BranchID = []null.Value[xid.ID]{
					{},
					null.ValueFrom(branches[0].BranchID),
					null.ValueFrom(branches[1].BranchID),
					{},
				}[i]
			})

			return tcase{
				DocumentID:     branches[0].ID,
				BranchID:       branches[0].BranchID,
				OrganizationID: branches[0].OrganizationID,
				Query:          activity.Query{Limit: 10},
				Result: activity.Page{
					Entries: []activity.Entry{entries[0], entries[1], entries[3]},
				},
				Check: func(t *testing.T, db *DB, _ activity.Page) {
					page, err := db.FetchDocumentActivityEntries(
						t.Context(),
						branches[0].ID,
						branches[1].BranchID,
						branches[0].OrganizationID,
						activity.Query{Limit: 10},
					)
					require.NoError(t, err)
					assert.Equal(t, []activity.Entry{entries[0], entries[2], entries[3]}, page.Entries)
				},
			}
		},
		"Document entries of another document are left out": func(t *testing.T, db *DB) tcase {
			entries := prepDocumentActivityEntries(t, db, 1, nil)
			prepDocumentActivityEntries(t, db, 1, func(_ int, e *activity.Entry) {
				other := prepDocumentBranches(t, db, 1, nil)[0]
				e.DocumentID = other.ID
				e.OrganizationID = entries[0].OrganizationID
				e.BranchID = null.Value[xid.ID]{}
			})

			return tcase{
				DocumentID:     entries[0].DocumentID,
				BranchID:       entries[0].BranchID.V,
				OrganizationID: entries[0].OrganizationID,
				Query:          activity.Query{Limit: 10},
				Result:         activity.Page{Entries: entries},
			}
		},

		"Another organization": func(t *testing.T, db *DB) tcase {
			e := prepDocumentActivityEntries(t, db, 1, nil)[0]

			return tcase{
				DocumentID:     e.DocumentID,
				BranchID:       e.BranchID.V,
				OrganizationID: prepOrganizations(t, db, 1)[0],
				Query:          activity.Query{Limit: 10},
				Result:         activity.Page{Entries: []activity.Entry{}},
			}
		},
		"Comment entries carry the text they point at": func(t *testing.T, db *DB) tcase {
			c := prepDocumentComments(t, db, 1, nil)[0]
			r := prepDocumentCommentReplies(t, db, 1, func(_ int, r *comment.Reply) {
				r.CommentID = c.ID
				r.OrganizationID = c.OrganizationID
			})[0]

			rev := fetchFirstDocumentCommentRevision(t, db, c.ID)
			replyRev := fetchFirstDocumentCommentReplyRevision(t, db, r.ID)

			entries := prepDocumentActivityEntries(t, db, 2, func(i int, e *activity.Entry) {
				e.BranchID = null.ValueFrom(c.BranchID)
				e.DocumentID = c.DocumentID
				e.OrganizationID = c.OrganizationID
				e.Type = activity.TypeCommentReplied
				e.Category = activity.CategoryComment
				e.Target = activity.NewTarget(activity.TargetKindReplyRevision, replyRev.ID.String())

				if i == 1 {
					e.Type = activity.TypeCommentCreated
					e.Target = activity.NewTarget(activity.TargetKindCommentRevision, rev.ID.String())
				}
			})

			// an edit and a delete leave the revisions as they were.
			edited := c
			edited.Content = comment.Content{"text": "edited"}
			edited.UpdatedAt = null.TimeFrom(c.CreatedAt.Add(time.Minute))
			_, err := db.UpdateDocumentComment(t.Context(), edited)
			require.NoError(t, err)
			require.NoError(t, db.DeleteDocumentComment(t.Context(), c.ID, c.DocumentID, c.OrganizationID))

			entries[0].Subject = replyRev
			entries[1].Subject = rev

			return tcase{
				DocumentID:     c.DocumentID,
				BranchID:       c.BranchID,
				OrganizationID: c.OrganizationID,
				Query:          activity.Query{Limit: 10},
				Result:         activity.Page{Entries: entries},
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

			res, err := db.FetchDocumentActivityEntries(ctx, c.DocumentID, c.BranchID, c.OrganizationID, c.Query)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)

			if c.Check != nil {
				c.Check(t, db, res)
			}
		})
	}
}

func Test_agent_attachDocumentActivitySubjects(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		Entries          []activity.Entry
		OrganizationID   string
		Result           []activity.Entry
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Error returned by the subject read": func(t *testing.T, db *DB) tcase {
			c := prepDocumentComments(t, db, 1, nil)[0]
			rev := fetchFirstDocumentCommentRevision(t, db, c.ID)

			return tcase{
				CancelledContext: true,
				Entries:          []activity.Entry{{Target: activity.NewTarget(activity.TargetKindCommentRevision, rev.ID.String())}},
				OrganizationID:   c.OrganizationID,
				Err:              assert.AnError,
			}
		},
		"Entries without a subject": func(t *testing.T, db *DB) tcase {
			entries := []activity.Entry{
				{Type: activity.TypeDocumentCreated},
				{Target: activity.NewTarget(activity.TargetKindCommentRevision, xid.New().String())},
			}

			return tcase{
				Entries:        entries,
				OrganizationID: prepOrganizations(t, db, 1)[0],
				Result:         entries,
			}
		},
		"Successful attach": func(t *testing.T, db *DB) tcase {
			c := prepDocumentComments(t, db, 1, nil)[0]
			r := prepDocumentCommentReplies(t, db, 1, func(_ int, r *comment.Reply) {
				r.CommentID = c.ID
				r.OrganizationID = c.OrganizationID
			})[0]
			rev := fetchFirstDocumentCommentRevision(t, db, r.CommentID)
			replyRev := fetchFirstDocumentCommentReplyRevision(t, db, r.ID)

			doc, err := db.FetchDocumentByBranchID(t.Context(), c.BranchID, c.OrganizationID)
			require.NoError(t, err)

			s := prepHistoryEntries(t, db, doc, 2)
			edited := activity.Entry{
				Target:   activity.NewTarget(activity.TargetKindHistoryEntry, s[1].ID.String()),
				Metadata: activity.Metadata{activity.MetaKeyFromHistoryEntryID: s[1].ID.String()},
			}

			res := []activity.Entry{
				{Target: activity.NewTarget(activity.TargetKindCommentRevision, rev.ID.String())},
				{Target: activity.NewTarget(activity.TargetKindReplyRevision, replyRev.ID.String())},
				edited,
			}
			res[0].Subject = rev
			res[1].Subject = replyRev
			res[2].Subject = history.Range{
				Before: null.StringFrom(s[0].ID.String()),
				After:  null.StringFrom(s[1].ID.String()),
			}

			return tcase{
				Entries: []activity.Entry{
					{Target: activity.NewTarget(activity.TargetKindCommentRevision, rev.ID.String())},
					{Target: activity.NewTarget(activity.TargetKindReplyRevision, replyRev.ID.String())},
					edited,
				},
				OrganizationID: r.OrganizationID,
				Result:         res,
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

			err := db.attachDocumentActivitySubjects(ctx, c.Entries, c.OrganizationID)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, c.Entries)
		})
	}
}

func Test_agent_attachDocumentActivityHistoryRanges(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		Entries          []activity.Entry
		OrganizationID   string
		Result           []activity.Entry
		Err              error
	}

	// prepTrace writes five snapshots S1 to S5 of one branch, oldest
	// first, and entries that link to S1 alone, S2 to S3, S2 alone, S4
	// alone and S5 alone. A trimmed trace has lost S1.
	prepTrace := func(t *testing.T, db *DB, trimmed bool) ([]history.Entry, []activity.Entry, string) {
		t.Helper()

		branch := prepDocumentBranches(t, db, 1, nil)[0]
		s := prepHistoryEntries(t, db, branch, 5)

		if trimmed {
			_, err := db.sql.ExecContext(t.Context(), "DELETE FROM document_branch_history_entries WHERE id = $1", s[0].ID)
			require.NoError(t, err)
		}

		link := func(first, last history.Entry) activity.Entry {
			return activity.Entry{
				Target:   activity.NewTarget(activity.TargetKindHistoryEntry, last.ID.String()),
				Metadata: activity.Metadata{activity.MetaKeyFromHistoryEntryID: first.ID.String()},
			}
		}

		return s, []activity.Entry{
			link(s[0], s[0]),
			link(s[1], s[2]),
			link(s[1], s[1]),
			link(s[3], s[3]),
			link(s[4], s[4]),
		}, branch.OrganizationID
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Error returned by the predecessor read": func(t *testing.T, db *DB) tcase {
			_, entries, orgID := prepTrace(t, db, false)

			return tcase{
				CancelledContext: true,
				Entries:          entries,
				OrganizationID:   orgID,
				Err:              assert.AnError,
			}
		},
		"Entries without a history entry target": func(t *testing.T, db *DB) tcase {
			entries := []activity.Entry{
				{Type: activity.TypeDocumentCreated},
				{Target: activity.NewTarget(activity.TargetKindBranch, xid.New().String())},
			}

			return tcase{
				CancelledContext: true,
				Entries:          entries,
				OrganizationID:   prepOrganizations(t, db, 1)[0],
				Result:           entries,
			}
		},
		"History entry targets load the snapshots around the change": func(t *testing.T, db *DB) tcase {
			s, entries, orgID := prepTrace(t, db, false)

			res := slices.Clone(entries)
			res[0].Subject = history.Range{After: null.StringFrom(s[0].ID.String())}
			res[1].Subject = history.Range{Before: null.StringFrom(s[0].ID.String()), After: null.StringFrom(s[2].ID.String())}
			res[2].Subject = history.Range{Before: null.StringFrom(s[0].ID.String()), After: null.StringFrom(s[1].ID.String())}
			res[3].Subject = history.Range{Before: null.StringFrom(s[2].ID.String()), After: null.StringFrom(s[3].ID.String())}
			res[4].Subject = history.Range{Before: null.StringFrom(s[3].ID.String()), After: null.StringFrom(s[4].ID.String())}

			return tcase{
				Entries:        entries,
				OrganizationID: orgID,
				Result:         res,
			}
		},
		"History entry targets leave trimmed snapshots null": func(t *testing.T, db *DB) tcase {
			s, entries, orgID := prepTrace(t, db, true)

			res := slices.Clone(entries)
			res[0].Subject = history.Range{}
			res[1].Subject = history.Range{After: null.StringFrom(s[2].ID.String())}
			res[2].Subject = history.Range{After: null.StringFrom(s[1].ID.String())}
			res[3].Subject = history.Range{Before: null.StringFrom(s[2].ID.String()), After: null.StringFrom(s[3].ID.String())}
			res[4].Subject = history.Range{Before: null.StringFrom(s[3].ID.String()), After: null.StringFrom(s[4].ID.String())}

			return tcase{
				Entries:        entries,
				OrganizationID: orgID,
				Result:         res,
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

			err := db.attachDocumentActivityHistoryRanges(ctx, c.Entries, c.OrganizationID)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, c.Entries)
		})
	}
}

func Test_agent_fetchDocumentActivitySubjects(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		Kind             activity.TargetKind
		IDs              []string
		OrganizationID   string
		Result           map[activity.Target]any
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Error returned by the comment revision read": func(t *testing.T, db *DB) tcase {
			rev := fetchFirstDocumentCommentRevision(t, db, prepDocumentComments(t, db, 1, nil)[0].ID)

			return tcase{
				CancelledContext: true,
				Kind:             activity.TargetKindCommentRevision,
				IDs:              []string{rev.ID.String()},
				OrganizationID:   rev.OrganizationID,
				Err:              assert.AnError,
			}
		},
		"Error returned by the reply revision read": func(t *testing.T, db *DB) tcase {
			rev := fetchFirstDocumentCommentReplyRevision(t, db, prepDocumentCommentReplies(t, db, 1, nil)[0].ID)

			return tcase{
				CancelledContext: true,
				Kind:             activity.TargetKindReplyRevision,
				IDs:              []string{rev.ID.String()},
				OrganizationID:   rev.OrganizationID,
				Err:              assert.AnError,
			}
		},
		"Kind that loads nothing": func(_ *testing.T, _ *DB) tcase {
			return tcase{
				CancelledContext: true,
				Kind:             activity.TargetKindHook,
				IDs:              []string{xid.New().String()},
				OrganizationID:   "org-id",
				Result:           map[activity.Target]any{},
			}
		},
		"Comment revisions": func(t *testing.T, db *DB) tcase {
			rev := fetchFirstDocumentCommentRevision(t, db, prepDocumentComments(t, db, 1, nil)[0].ID)

			return tcase{
				Kind:           activity.TargetKindCommentRevision,
				IDs:            []string{rev.ID.String(), xid.New().String()},
				OrganizationID: rev.OrganizationID,
				Result: map[activity.Target]any{
					activity.NewTarget(activity.TargetKindCommentRevision, rev.ID.String()): rev,
				},
			}
		},
		"Reply revisions": func(t *testing.T, db *DB) tcase {
			rev := fetchFirstDocumentCommentReplyRevision(t, db, prepDocumentCommentReplies(t, db, 1, nil)[0].ID)

			return tcase{
				Kind:           activity.TargetKindReplyRevision,
				IDs:            []string{rev.ID.String()},
				OrganizationID: rev.OrganizationID,
				Result: map[activity.Target]any{
					activity.NewTarget(activity.TargetKindReplyRevision, rev.ID.String()): rev,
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

			res, err := db.fetchDocumentActivitySubjects(ctx, c.Kind, c.IDs, c.OrganizationID)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}
