package manager

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/comment"
	"github.com/oxynote/oxynote/server/core/internal/job"
	"github.com/oxynote/oxynote/server/core/pkg/sqlutil"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/oxynote/oxynote/server/core/pkg/timeutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

func Test_NewManager(t *testing.T) {
	t.Parallel()

	// error
	jobMan := &JobManagerMock{
		RegisterFunc: func(job.Registrable) error {
			return assert.AnError
		},
	}

	man, err := NewManager(slog.New(slog.DiscardHandler), &DBMock{}, jobMan)
	require.Error(t, err)
	assert.Nil(t, man)
	assert.Len(t, jobMan.RegisterCalls(), 1)

	// success
	jobMan = &JobManagerMock{}
	db := &DBMock{}

	man, err = NewManager(slog.New(slog.DiscardHandler), db, jobMan)
	require.NoError(t, err)
	require.NotNil(t, man)
	assert.NotNil(t, man.log)
	assert.Same(t, db, man.db)
	assert.NotNil(t, man.changeCallback)
	require.Len(t, jobMan.RegisterCalls(), 1)
	assert.Equal(t, man.queue, jobMan.RegisterCalls()[0].Q)

	// comments that already exist wait for their document's next change.
	assert.Empty(t, db.FetchOpenDocumentCommentsUnsafeCalls())
}

func Test_Manager_BindChange(t *testing.T) {
	t.Parallel()

	var got []comment.Comment

	man := &Manager{}
	man.BindChange(func(c comment.Comment) {
		got = append(got, c)
	})
	require.NotNil(t, man.changeCallback)

	c := comment.Comment{ID: xid.New()}
	man.changeCallback(c)
	assert.Equal(t, []comment.Comment{c}, got)
}

func Test_Manager_ScheduleCheck(t *testing.T) {
	t.Parallel()

	documentID := xid.New()
	tx := &sql.Tx{}

	cc := map[string]struct {
		Queue *QueueMock
		Err   error
	}{
		"Error returned by Queue.Enqueue": {
			Queue: &QueueMock{
				EnqueueFunc: func(context.Context, sqlutil.Tx, xid.ID) error {
					return assert.AnError
				},
			},
			Err: assert.AnError,
		},
		"Successful schedule": {
			Queue: &QueueMock{},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			man := &Manager{queue: c.Queue}

			err := man.ScheduleCheck(t.Context(), tx, documentID)
			testutil.AssertEqualError(t, c.Err, err)

			ff := c.Queue.EnqueueCalls()
			require.Len(t, ff, 1)
			assert.Same(t, tx, ff[0].Tx)
			assert.Equal(t, documentID, ff[0].DocumentID)
		})
	}
}

func Test_Manager_check(t *testing.T) {
	t.Parallel()

	var (
		documentID = xid.New()
		mainID     = xid.New()
		draftID    = xid.New()
		unusedID   = xid.New()
		first      = null.TimeFrom(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	)

	// attached and detached are on the draft, whose content only holds the
	// mark of the first. deletedText is on text the draft deleted.
	attached := comment.Comment{ID: xid.New(), DocumentID: documentID, BranchID: draftID}
	detached := comment.Comment{ID: xid.New(), DocumentID: documentID, BranchID: draftID}
	onMain := comment.Comment{ID: xid.New(), DocumentID: documentID, BranchID: mainID}
	deletedText := comment.Comment{
		ID:                  xid.New(),
		DocumentID:          documentID,
		BranchID:            draftID,
		DiffDeletionContext: null.ValueFrom(json.RawMessage(`{"textAnchors":[{"nodeUid":"p1"}]}`)),
	}

	orphan := comment.Comment{ID: xid.New(), DocumentID: documentID, BranchID: xid.New()}

	at := func(c comment.Comment, detachedAt null.Time) comment.Comment {
		c.DetachedAt = detachedAt

		return c
	}

	created := func(c comment.Comment, age time.Duration) comment.Comment {
		c.CreatedAt = timeutil.Now().Add(-age)

		return c
	}

	malformed := deletedText
	malformed.ID = xid.New()
	malformed.DiffDeletionContext = null.ValueFrom(json.RawMessage(`[]`))

	contents := map[xid.ID]document.RootBlock{
		mainID: {Content: []document.Block{{
			Type:    document.BlockNodeParagraph,
			Attrs:   document.Attributes{"uid": "p1"},
			Content: []document.Block{{Type: document.BlockNodeText, Text: "hello"}},
		}}},
		draftID: {Content: []document.Block{{
			Type:  document.BlockNodeParagraph,
			Attrs: document.Attributes{"uid": "p1", document.AttrCommentID: attached.ID.String()},
		}}},
	}

	stubDB := func(comments ...comment.Comment) *DBMock {
		return &DBMock{
			FetchOpenDocumentCommentsUnsafeFunc: func(context.Context, xid.ID) ([]comment.Comment, error) {
				return comments, nil
			},
			FetchDocumentBranchesUnsafeFunc: func(context.Context, xid.ID) ([]document.BranchSummary, error) {
				return []document.BranchSummary{
					{BranchID: mainID, Default: true},
					{BranchID: draftID},
					{BranchID: unusedID},
				}, nil
			},
			FetchDocumentBranchUnsafeFunc: func(_ context.Context, _, branchID xid.ID) (*document.Document, error) {
				return &document.Document{BranchID: branchID, Content: contents[branchID]}, nil
			},
		}
	}

	stubTx := func(updateErr error) *TxMock {
		return &TxMock{
			UpdateDocumentCommentDetachedAtFunc: func(context.Context, comment.Comment) (bool, error) {
				return true, updateErr
			},
			FetchDocumentCommentFunc: func(context.Context, xid.ID, xid.ID, string) (*comment.Comment, error) {
				return &comment.Comment{}, nil
			},
		}
	}

	// change is a stored comment and whether it was stored as detached.
	type change struct {
		ID       xid.ID
		Detached bool
	}

	cc := map[string]struct {
		DB *DBMock

		// UpdateErr fails the write of a detached or attached comment.
		UpdateErr error

		// Anchors are the comments whose anchor was written.
		Anchors []xid.ID

		// Deleted are the branches whose comments were deleted.
		Deleted []xid.ID

		// Stored are the comments written, and Announced the ones the
		// callback received.
		Stored    []change
		Announced []change
		Err       error
	}{
		"Error returned by DB.FetchOpenDocumentCommentsUnsafe": {
			DB: &DBMock{
				FetchOpenDocumentCommentsUnsafeFunc: func(context.Context, xid.ID) ([]comment.Comment, error) {
					return nil, assert.AnError
				},
			},
			Err: assert.AnError,
		},
		"Error returned by Manager.fetchContents": {
			DB: func() *DBMock {
				db := stubDB(detached)
				db.FetchDocumentBranchesUnsafeFunc = func(context.Context, xid.ID) ([]document.BranchSummary, error) {
					return nil, assert.AnError
				}

				return db
			}(),
			Err: assert.AnError,
		},
		"Error returned by Manager.storeAnchor": {
			DB: func() *DBMock {
				db := stubDB(attached)
				db.UpdateDocumentCommentAnchorFunc = func(context.Context, comment.Comment) error {
					return assert.AnError
				}

				return db
			}(),
			Anchors: []xid.ID{attached.ID},
			Err:     assert.AnError,
		},
		"Error returned by Manager.storeAttached": {
			DB:        stubDB(detached),
			UpdateErr: assert.AnError,
			Stored:    []change{{ID: detached.ID, Detached: true}},
			Err:       assert.AnError,
		},
		// without open comments the branches are not even read.
		"No open comments": {
			DB: func() *DBMock {
				db := stubDB()
				db.FetchDocumentBranchesUnsafeFunc = func(context.Context, xid.ID) ([]document.BranchSummary, error) {
					return nil, assert.AnError
				}

				return db
			}(),
		},
		"Nothing changed": {
			DB:      stubDB(attached, at(detached, first), deletedText),
			Anchors: []xid.ID{attached.ID},
		},
		"Comments detached on several branches": {
			DB:        stubDB(detached, attached, onMain),
			Anchors:   []xid.ID{attached.ID},
			Stored:    []change{{ID: detached.ID, Detached: true}, {ID: onMain.ID, Detached: true}},
			Announced: []change{{ID: detached.ID, Detached: true}, {ID: onMain.ID, Detached: true}},
		},
		"Comment too new to have its mark saved": {
			DB: stubDB(created(detached, _minCommentAge/2)),
		},
		"Comment just old enough": {
			DB:        stubDB(created(detached, _minCommentAge)),
			Stored:    []change{{ID: detached.ID, Detached: true}},
			Announced: []change{{ID: detached.ID, Detached: true}},
		},
		"Comments attached again": {
			DB:        stubDB(at(attached, first), at(deletedText, first)),
			Anchors:   []xid.ID{attached.ID},
			Stored:    []change{{ID: attached.ID}, {ID: deletedText.ID}},
			Announced: []change{{ID: attached.ID}, {ID: deletedText.ID}},
		},
		"Branch deleted during the check": {
			DB: func() *DBMock {
				db := stubDB(detached, onMain)
				db.FetchDocumentBranchUnsafeFunc = func(_ context.Context, _, branchID xid.ID) (*document.Document, error) {
					if branchID == draftID {
						return nil, sql.ErrNoRows
					}

					return &document.Document{Content: contents[branchID]}, nil
				}

				return db
			}(),
			Deleted:   []xid.ID{draftID},
			Stored:    []change{{ID: onMain.ID, Detached: true}},
			Announced: []change{{ID: onMain.ID, Detached: true}},
		},
		"Error returned by DB.DeleteDocumentCommentsByBranchID": {
			DB: func() *DBMock {
				db := stubDB(orphan)
				db.DeleteDocumentCommentsByBranchIDFunc = func(context.Context, xid.ID, string) (int, error) {
					return 0, assert.AnError
				}

				return db
			}(),
			Deleted: []xid.ID{orphan.BranchID},
			Err:     assert.AnError,
		},
		"Malformed comment does not stop the check": {
			DB:        stubDB(malformed, detached),
			Stored:    []change{{ID: detached.ID, Detached: true}},
			Announced: []change{{ID: detached.ID, Detached: true}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var announced []change

			tx := stubTx(c.UpdateErr)
			c.DB.BeginTxFunc = testutil.StubBeginTx[sqlutil.Tx](tx, nil)

			man := &Manager{
				log: slog.New(slog.DiscardHandler),
				db:  c.DB,
				changeCallback: func(cmt comment.Comment) {
					announced = append(announced, change{ID: cmt.ID, Detached: cmt.DetachedAt.Valid})
				},
			}

			err := man.check(t.Context(), documentID)
			testutil.AssertEqualError(t, c.Err, err)
			assert.Equal(t, c.Announced, announced)

			ff := c.DB.FetchOpenDocumentCommentsUnsafeCalls()
			require.Len(t, ff, 1)
			assert.Equal(t, documentID, ff[0].DocumentID)

			writes := tx.UpdateDocumentCommentDetachedAtCalls()
			stored := make([]change, 0, len(writes))

			for _, f := range writes {
				stored = append(stored, change{ID: f.C.ID, Detached: f.C.DetachedAt.Valid})

				if f.C.DetachedAt.Valid {
					assert.WithinDuration(t, timeutil.Now(), f.C.DetachedAt.Time, time.Minute)
				}
			}

			assert.ElementsMatch(t, c.Stored, stored)

			dd := c.DB.DeleteDocumentCommentsByBranchIDCalls()
			require.Len(t, dd, len(c.Deleted))

			for i, id := range c.Deleted {
				assert.Equal(t, id, dd[i].BranchID)
			}

			calls := c.DB.UpdateDocumentCommentAnchorCalls()
			require.Len(t, calls, len(c.Anchors))

			for i, id := range c.Anchors {
				assert.Equal(t, id, calls[i].C.ID)
			}
		})
	}
}

func Test_Manager_fetchContents(t *testing.T) {
	t.Parallel()

	var (
		documentID = xid.New()
		mainID     = xid.New()
		draftID    = xid.New()
		unusedID   = xid.New()
	)

	content := func(uid string) document.RootBlock {
		return document.RootBlock{Content: []document.Block{{
			Type:  document.BlockNodeParagraph,
			Attrs: document.Attributes{"uid": uid},
		}}}
	}

	contents := map[xid.ID]document.RootBlock{
		mainID:   content("p1"),
		draftID:  content("p2"),
		unusedID: content("p3"),
	}

	stubDB := func(draftErr error) *DBMock {
		return &DBMock{
			FetchDocumentBranchesUnsafeFunc: func(context.Context, xid.ID) ([]document.BranchSummary, error) {
				return []document.BranchSummary{
					{BranchID: mainID, Default: true},
					{BranchID: draftID},
					{BranchID: unusedID},
				}, nil
			},
			FetchDocumentBranchUnsafeFunc: func(_ context.Context, _, branchID xid.ID) (*document.Document, error) {
				if branchID == draftID && draftErr != nil {
					return nil, draftErr
				}

				return &document.Document{Content: contents[branchID]}, nil
			},
		}
	}

	cc := map[string]struct {
		DB       *DBMock
		Comments []comment.Comment

		// Read are the branches whose content was read.
		Read   []xid.ID
		Result map[xid.ID]document.RootBlock
		Err    error
	}{
		"Error returned by DB.FetchDocumentBranchesUnsafe": {
			DB: &DBMock{
				FetchDocumentBranchesUnsafeFunc: func(context.Context, xid.ID) ([]document.BranchSummary, error) {
					return nil, assert.AnError
				},
			},
			Err: assert.AnError,
		},
		"Error returned by DB.FetchDocumentBranchUnsafe": {
			DB:       stubDB(assert.AnError),
			Comments: []comment.Comment{{BranchID: draftID}},
			Read:     []xid.ID{mainID, draftID},
			Err:      assert.AnError,
		},
		"Branch deleted meanwhile is left out": {
			DB:       stubDB(sql.ErrNoRows),
			Comments: []comment.Comment{{BranchID: draftID}},
			Read:     []xid.ID{mainID, draftID},
			Result:   map[xid.ID]document.RootBlock{mainID: contents[mainID]},
		},
		"Comments on the default branch": {
			DB:       stubDB(nil),
			Comments: []comment.Comment{{BranchID: mainID}},
			Read:     []xid.ID{mainID},
			Result:   map[xid.ID]document.RootBlock{mainID: contents[mainID]},
		},
		"Comments on another branch": {
			DB:       stubDB(nil),
			Comments: []comment.Comment{{BranchID: draftID}, {BranchID: draftID}},
			Read:     []xid.ID{mainID, draftID},
			Result: map[xid.ID]document.RootBlock{
				mainID:  contents[mainID],
				draftID: contents[draftID],
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			man := &Manager{db: c.DB}

			base, res, err := man.fetchContents(t.Context(), documentID, c.Comments)
			testutil.AssertEqualError(t, c.Err, err)

			ff := c.DB.FetchDocumentBranchesUnsafeCalls()
			require.Len(t, ff, 1)
			assert.Equal(t, documentID, ff[0].DocID)

			reads := c.DB.FetchDocumentBranchUnsafeCalls()
			require.Len(t, reads, len(c.Read))

			for i, id := range c.Read {
				assert.Equal(t, documentID, reads[i].DocID)
				assert.Equal(t, id, reads[i].BranchID)
			}

			if err != nil {
				return
			}

			assert.Equal(t, contents[mainID], base)
			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_Manager_storeAnchor(t *testing.T) {
	t.Parallel()

	id := xid.New()
	content := document.RootBlock{Content: []document.Block{{
		Type:    document.BlockNodeParagraph,
		Attrs:   document.Attributes{document.AttrCommentID: id.String()},
		Content: []document.Block{{Type: document.BlockNodeText, Text: "new"}},
	}}}

	anchor := null.ValueFrom(comment.Anchor{
		Text:      "new",
		BlockType: null.ValueFrom(document.BlockNodeParagraph),
	})

	cc := map[string]struct {
		Comment comment.Comment
		DBErr   error
		Stored  int
		Err     error
	}{
		"Error returned by DB.UpdateDocumentCommentAnchor": {
			Comment: comment.Comment{ID: id},
			DBErr:   assert.AnError,
			Stored:  1,
			Err:     assert.AnError,
		},
		"No place in the content": {
			Comment: comment.Comment{ID: xid.New()},
		},
		"Same anchor": {
			Comment: comment.Comment{ID: id, Anchor: anchor},
		},
		"New anchor": {
			Comment: comment.Comment{ID: id, Anchor: null.ValueFrom(comment.Anchor{Text: "old"})},
			Stored:  1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := &DBMock{
				UpdateDocumentCommentAnchorFunc: func(context.Context, comment.Comment) error { return c.DBErr },
			}

			err := (&Manager{db: db}).storeAnchor(t.Context(), c.Comment, content)
			testutil.AssertEqualError(t, c.Err, err)

			ff := db.UpdateDocumentCommentAnchorCalls()
			require.Len(t, ff, c.Stored)

			for _, f := range ff {
				assert.Equal(t, c.Comment.ID, f.C.ID)
				assert.Equal(t, anchor, f.C.Anchor)
			}
		})
	}
}

func Test_Manager_storeAttached(t *testing.T) {
	t.Parallel()

	first := null.TimeFrom(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))

	cc := map[string]struct {
		DetachedAt null.Time
		Attached   bool
		// Unchanged makes the write find a comment resolved meanwhile.
		Unchanged bool
		LostEdit  null.Value[comment.LostEdit]
		BeginErr  error
		UpdateErr error
		FetchErr  error
		CommitErr error
		Begins    int
		Stored    int
		Fetches   int
		Commits   int
		Rollbacks int
		Announced int
		Err       error
	}{
		"Error returned by DB.BeginTx": {
			BeginErr: assert.AnError,
			Begins:   1,
			Err:      assert.AnError,
		},
		"Error returned by Tx.UpdateDocumentCommentDetachedAt": {
			UpdateErr: assert.AnError,
			Begins:    1,
			Stored:    1,
			Rollbacks: 1,
			Err:       assert.AnError,
		},
		"Error returned by recordDetached": {
			FetchErr:  assert.AnError,
			Begins:    1,
			Stored:    1,
			Fetches:   1,
			Rollbacks: 1,
			Err:       assert.AnError,
		},
		"Error returned by Tx.Commit": {
			CommitErr: assert.AnError,
			Begins:    1,
			Stored:    1,
			Fetches:   1,
			Commits:   1,
			Rollbacks: 1,
			Err:       assert.AnError,
		},
		"Still attached": {
			Attached: true,
		},
		"Still detached": {
			DetachedAt: first,
		},
		"Comment resolved meanwhile is not announced": {
			Unchanged: true,
			Begins:    1,
			Stored:    1,
			Rollbacks: 1,
		},
		"Edit too new to detach the comment": {
			LostEdit:  null.ValueFrom(comment.LostEdit{At: timeutil.Now()}),
			Begins:    1,
			Stored:    1,
			Fetches:   1,
			Rollbacks: 1,
		},
		"Detached": {
			Begins:    1,
			Stored:    1,
			Fetches:   1,
			Commits:   1,
			Rollbacks: 1,
			Announced: 1,
		},
		"Attached again": {
			DetachedAt: first,
			Attached:   true,
			Begins:     1,
			Stored:     1,
			Commits:    1,
			Rollbacks:  1,
			Announced:  1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			tx := &TxMock{
				UpdateDocumentCommentDetachedAtFunc: func(context.Context, comment.Comment) (bool, error) {
					return !c.Unchanged, c.UpdateErr
				},
				FetchDocumentCommentFunc: func(context.Context, xid.ID, xid.ID, string) (*comment.Comment, error) {
					return &comment.Comment{LostEdit: c.LostEdit}, c.FetchErr
				},
				CommitFunc: func() error { return c.CommitErr },
			}
			db := &DBMock{BeginTxFunc: testutil.StubBeginTx[sqlutil.Tx](tx, c.BeginErr)}

			var announced []comment.Comment

			man := &Manager{
				db: db,
				changeCallback: func(cmt comment.Comment) {
					// the change is stored before anyone hears of it.
					assert.Len(t, tx.CommitCalls(), 1)

					announced = append(announced, cmt)
				},
			}

			cmt := comment.Comment{ID: xid.New(), DetachedAt: c.DetachedAt}

			err := man.storeAttached(t.Context(), cmt, c.Attached)
			testutil.AssertEqualError(t, c.Err, err)

			assert.Len(t, db.BeginTxCalls(), c.Begins)
			assert.Len(t, tx.FetchDocumentCommentCalls(), c.Fetches)
			assert.Len(t, tx.CommitCalls(), c.Commits)
			assert.Len(t, tx.RollbackCalls(), c.Rollbacks)

			ff := tx.UpdateDocumentCommentDetachedAtCalls()
			require.Len(t, ff, c.Stored)
			require.Len(t, announced, c.Announced)

			for _, f := range ff {
				assert.Equal(t, cmt.ID, f.C.ID)
				assert.Equal(t, !c.Attached, f.C.DetachedAt.Valid)

				if !c.Attached {
					assert.WithinDuration(t, timeutil.Now(), f.C.DetachedAt.Time, time.Minute)
				}
			}

			for _, a := range announced {
				assert.Equal(t, ff[0].C, a)
			}
		})
	}
}

func Test_recordDetached(t *testing.T) {
	t.Parallel()

	c := comment.Comment{ID: xid.New(), DocumentID: xid.New(), OrganizationID: "org-1"}
	lost := c
	lost.LostEdit = null.ValueFrom(comment.LostEdit{
		EditID:  null.ValueFrom(xid.New()),
		Editors: []document.Actor{document.UserActor("u1"), document.UserActor("u2")},
		At:      time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	})
	recent := c
	recent.LostEdit = null.ValueFrom(comment.LostEdit{At: timeutil.Now()})

	cc := map[string]struct {
		Stored    comment.Comment
		FetchErr  error
		InsertErr error
		Inserts   int
		Result    bool
		Err       error
	}{
		"Error returned by Tx.FetchDocumentComment": {
			FetchErr: assert.AnError,
			Err:      assert.AnError,
		},
		"Error returned by Tx.RecordDocumentCommentDetached": {
			Stored:    lost,
			InsertErr: assert.AnError,
			Inserts:   1,
			Err:       assert.AnError,
		},
		"No known edit": {
			Stored: c,
			Result: true,
		},
		"Edit too new": {
			Stored: recent,
		},
		"Known edit": {
			Stored:  lost,
			Inserts: 1,
			Result:  true,
		},
	}

	for cn, cs := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			tx := &TxMock{
				FetchDocumentCommentFunc: func(context.Context, xid.ID, xid.ID, string) (*comment.Comment, error) {
					return &cs.Stored, cs.FetchErr
				},
				RecordDocumentCommentDetachedFunc: func(context.Context, comment.Comment, comment.LostEdit) error {
					return cs.InsertErr
				},
			}

			ok, err := recordDetached(t.Context(), tx, c)
			testutil.AssertEqualError(t, cs.Err, err)
			assert.Equal(t, cs.Result, ok)

			ff := tx.FetchDocumentCommentCalls()
			require.Len(t, ff, 1)
			assert.Equal(t, c.ID, ff[0].ID)
			assert.Equal(t, c.DocumentID, ff[0].DocumentID)
			assert.Equal(t, c.OrganizationID, ff[0].OrganizationID)

			ee := tx.RecordDocumentCommentDetachedCalls()
			require.Len(t, ee, cs.Inserts)

			for _, e := range ee {
				assert.Equal(t, lost, e.C)
				assert.Equal(t, lost.LostEdit.V, e.Le)
			}
		})
	}
}
