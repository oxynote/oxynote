package db

import (
	"context"
	"testing"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	"github.com/oxynote/oxynote/server/core/internal/document/comment"
	"github.com/oxynote/oxynote/server/core/internal/document/history"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_agent_loadDocumentActivityContentDiffs(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		Entries          []activity.Entry
		OrganizationID   string
		Result           []any
		Err              error
	}

	// prepVersions returns the ids of three versions of a branch, oldest
	// first.
	prepVersions := func(t *testing.T, db *DB) ([]xid.ID, string) {
		t.Helper()

		branch := prepDocumentBranches(t, db, 1, nil)[0]

		ids := make([]xid.ID, 0, 3)
		for _, e := range prepHistoryEntries(t, db, branch, 3) {
			ids = append(ids, e.ID)
		}

		return ids, branch.OrganizationID
	}

	edit := func(first, last xid.ID) activity.Entry {
		return activity.Entry{Data: &activity.ContentEdited{FirstVersionID: first, LastVersionID: last}}
	}

	diff := func(before, after xid.ID) *activity.ContentDiff {
		return &activity.ContentDiff{Snapshots: null.ValueFrom(history.Range{
			Before: before.String(),
			After:  after.String(),
		})}
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			v, orgID := prepVersions(t, db)

			return tcase{
				CancelledContext: true,
				Entries:          []activity.Entry{edit(v[0], v[1])},
				OrganizationID:   orgID,
				Err:              assert.AnError,
			}
		},
		"No content edits": func(_ *testing.T, _ *DB) tcase {
			return tcase{
				CancelledContext: true,
				Entries:          []activity.Entry{{Data: &activity.NoData{}}},
				Result:           []any{&activity.NoData{}},
			}
		},
		"Versions around the edits": func(t *testing.T, db *DB) tcase {
			v, orgID := prepVersions(t, db)

			return tcase{
				Entries: []activity.Entry{
					edit(v[1], v[2]),
					{Data: &activity.NoData{}},
					edit(v[1], v[1]),
					// nothing is kept from before the first version.
					edit(v[0], v[0]),
					// the last version is gone.
					edit(v[1], xid.New()),
				},
				OrganizationID: orgID,
				Result: []any{
					diff(v[0], v[2]),
					&activity.NoData{},
					diff(v[0], v[1]),
					&activity.ContentDiff{},
					&activity.ContentDiff{},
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

			err := db.loadDocumentActivityContentDiffs(ctx, c.Entries, c.OrganizationID)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			for i, e := range c.Entries {
				assert.Equal(t, c.Result[i], e.Data)
			}
		})
	}
}

func Test_agent_loadActivityComments(t *testing.T) {
	db := prepTempDB(t)
	c := prepDocumentComments(t, db, 1, func(_ int, c *comment.Comment) {
		c.UserID = null.StringFrom(prepUsers(t, db, 1)[0])
		c.Anchor = null.ValueFrom(comment.Anchor{Text: "quote"})
	})[0]

	created := &activity.CommentCreated{Comment: activity.CommentRef{ID: c.ID}}
	resolved := &activity.CommentChange{Comment: activity.CommentRef{ID: c.ID}}
	refs := []*activity.CommentRef{&created.Comment, &resolved.Comment}
	threads := []*activity.CommentCreated{created}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	// error
	require.Error(t, db.loadActivityComments(ctx, refs, threads, c.OrganizationID))

	// a page without comments reads nothing.
	require.NoError(t, db.loadActivityComments(ctx, nil, nil, c.OrganizationID))

	// success
	require.NoError(t, db.loadActivityComments(t.Context(), refs, threads, c.OrganizationID))

	ref := activity.CommentRef{ID: c.ID, AuthorID: c.UserID, Anchor: c.Anchor}
	assert.Equal(t, ref, resolved.Comment)
	assert.Equal(t, ref, created.Comment)
	require.NotNil(t, created.Thread)
	assert.Equal(t, c.Content, created.Thread.Content)
}

func Test_agent_loadDocumentActivityRefs(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		Refs             activity.Refs
		Err              error
	}

	// a cancelled context makes the read of the one listed kind fail.
	cc := map[string]tcase{
		"No refs": {
			CancelledContext: true,
		},
		"Error returned by the document read": {
			CancelledContext: true,
			Refs:             activity.Refs{Documents: []*null.Value[activity.DocumentRef]{{}}},
			Err:              assert.AnError,
		},
		"Error returned by the branch read": {
			CancelledContext: true,
			Refs:             activity.Refs{Branches: []*activity.BranchRef{{}}},
			Err:              assert.AnError,
		},
		"Error returned by the tag read": {
			CancelledContext: true,
			Refs:             activity.Refs{Tags: []*activity.TagRef{{}}},
			Err:              assert.AnError,
		},
		"Error returned by the team read": {
			CancelledContext: true,
			Refs:             activity.Refs{Teams: []*activity.SubjectRef{{}}},
			Err:              assert.AnError,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if c.CancelledContext {
				cancel()
			}

			testutil.AssertEqualError(t, c.Err, db.loadDocumentActivityRefs(ctx, c.Refs, xid.New(), "org"))
		})
	}
}

func Test_agent_loadActivityDocuments(t *testing.T) {
	db := prepTempDB(t)
	docs := prepDocuments(t, db, 2, nil)

	ref := func(id xid.ID) null.Value[activity.DocumentRef] {
		return null.ValueFrom(activity.DocumentRef{ID: id})
	}

	// a deleted document and one of another organization have no name.
	kept, deleted, foreign := ref(docs[0].ID), ref(xid.New()), ref(docs[1].ID)
	if docs[1].OrganizationID == docs[0].OrganizationID {
		foreign = ref(prepDocuments(t, db, 1, nil)[0].ID)
	}

	require.NoError(t, db.loadActivityDocuments(
		t.Context(),
		[]*null.Value[activity.DocumentRef]{&kept, &deleted, &foreign},
		docs[0].OrganizationID,
	))

	assert.Equal(t, null.ValueFrom(activity.DocumentRef{ID: docs[0].ID, Name: docs[0].DocumentName}), kept)
	assert.False(t, deleted.Valid)
	assert.False(t, foreign.Valid)
}

func Test_agent_loadActivityBranches(t *testing.T) {
	db := prepTempDB(t)
	branch := prepDocumentBranches(t, db, 1, nil)[0]

	deleted := *branch
	deleted.BranchID = xid.New()
	deleted.BranchName = "Deleted"
	require.NoError(t, db.insertDocumentActivityEntries(
		t.Context(),
		db.sql,
		activity.NewBranchDeleted(document.SystemActor(), deleted),
	))

	refs := []*activity.BranchRef{{ID: branch.BranchID}, {ID: deleted.BranchID}, {ID: branch.BranchID}}
	require.NoError(t, db.loadActivityBranches(t.Context(), refs, branch.ID, branch.OrganizationID))

	assert.Equal(t, []*activity.BranchRef{
		{ID: branch.BranchID, Name: branch.BranchName},
		{ID: deleted.BranchID, Name: "Deleted"},
		{ID: branch.BranchID, Name: branch.BranchName},
	}, refs)
}

func Test_agent_loadActivityTags(t *testing.T) {
	db := prepTempDB(t)
	tg := prepTags(t, db, 1, nil)[0]
	gone := activity.TagRef{ID: xid.New(), Name: "Gone", Color: "red"}

	refs := []*activity.TagRef{{ID: tg.ID, Name: "Old", Color: "red"}, &gone}
	require.NoError(t, db.loadActivityTags(t.Context(), refs, tg.OrganizationID))

	assert.Equal(t, &activity.TagRef{ID: tg.ID, Name: tg.TagName, Color: tg.Color}, refs[0])
	assert.Equal(t, "Gone", refs[1].Name)
	assert.Equal(t, "red", refs[1].Color)
}

func Test_agent_loadActivityTeams(t *testing.T) {
	db := prepTempDB(t)
	org, _ := prepAccessGroupOrganization(t, db, 0)
	g := prepAccessGroup(t, db, org, "Writers")

	refs := []*activity.SubjectRef{
		{Type: access.SubjectGroup, ID: g.ID.String(), Name: null.StringFrom("Old")},
		{Type: access.SubjectGroup, ID: xid.New().String(), Name: null.StringFrom("Gone")},
	}
	require.NoError(t, db.loadActivityTeams(t.Context(), refs, org))

	assert.Equal(t, null.StringFrom("Writers"), refs[0].Name)
	assert.Equal(t, null.StringFrom("Gone"), refs[1].Name)
}

func Test_agent_fetchDocumentCommentsByIDs(t *testing.T) {
	db := prepTempDB(t)
	comments := prepDocumentComments(t, db, 3, nil)
	replies := prepDocumentCommentReplies(t, db, 2, func(_ int, r *comment.Reply) {
		r.CommentID = comments[0].ID
		r.OrganizationID = comments[0].OrganizationID
	})
	orgID := comments[0].OrganizationID

	require.NoError(t, db.DeleteDocumentCommentReply(t.Context(), replies[0].ID, comments[0].ID, orgID))
	require.NoError(t, db.DeleteDocumentComment(t.Context(), comments[1].ID, comments[1].DocumentID, orgID))

	ids := []xid.ID{comments[0].ID, comments[1].ID}

	// error
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := db.fetchDocumentCommentsByIDs(ctx, ids, orgID)
	require.Error(t, err)

	// success, with the deleted rows and without their text.
	res, err := db.fetchDocumentCommentsByIDs(t.Context(), ids, orgID)
	require.NoError(t, err)
	require.Len(t, res, 2)

	require.Len(t, res[comments[0].ID].Replies, 2)
	assert.Empty(t, res[comments[0].ID].Replies[0].Content)
	assert.Equal(t, replies[1].Content, res[comments[0].ID].Replies[1].Content)

	assert.True(t, res[comments[1].ID].DeletedAt.Valid)
	assert.Empty(t, res[comments[1].ID].Content)
	assert.Equal(t, []comment.Reply{}, res[comments[1].ID].Replies)

	// another organization has none of them.
	res, err = db.fetchDocumentCommentsByIDs(t.Context(), ids, "other")
	require.NoError(t, err)
	assert.Empty(t, res)
}
