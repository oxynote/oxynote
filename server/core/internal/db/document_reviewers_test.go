package db

import (
	"context"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/jmoiron/sqlx"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	"github.com/oxynote/oxynote/server/core/pkg/sqlutil"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func prepBranchReviewers(t *testing.T, db *DB, count int, fn func(int, *document.BranchReviewer)) []document.BranchReviewer {
	t.Helper()

	res := make([]document.BranchReviewer, count)

	// reviewers missing a branch after fn ran share one lazily
	// created branch, so a single call produces co-reviewers.
	var branch *document.Document

	for i := range count {
		reviewer := document.BranchReviewer{}

		if fn != nil {
			fn(i, &reviewer)
		}

		if reviewer.BranchID.IsZero() {
			if branch == nil {
				branch = prepDocumentBranches(t, db, 1, nil)[0]
			}

			reviewer.BranchID = branch.BranchID
			reviewer.OrganizationID = branch.OrganizationID
		}

		if reviewer.UserID == "" {
			reviewer.UserID = prepUsers(t, db, 1)[0]
		}

		res[i] = reviewer

		q, args := db.builder.Insert("branch_reviewers").
			SetMap(map[string]any{
				"fk_branch_id":        reviewer.BranchID,
				"fk_user_id":          reviewer.UserID,
				"fk_organization_id":  reviewer.OrganizationID,
				"currently_approved":  reviewer.CurrentlyApproved,
				"previously_approved": reviewer.PreviouslyApproved,
			}).MustSql()

		_, err := db.sql.Exec(q, args...)
		require.NoError(t, err)
	}

	return res
}

// prepReviewedBranch creates a branch with one reviewer.
func prepReviewedBranch(t *testing.T, db *DB, approved bool) (document.Document, document.BranchReviewer) {
	t.Helper()

	doc := prepDocumentBranches(t, db, 1, nil)[0]
	reviewer := prepBranchReviewers(t, db, 1, func(_ int, r *document.BranchReviewer) {
		r.BranchID = doc.BranchID
		r.OrganizationID = doc.OrganizationID
		r.CurrentlyApproved = approved
	})[0]

	return *doc, reviewer
}

// fetchStoredBranchReviewer reads the reviewer back through the
// branch's reviewers, or returns nil when the user is none.
func fetchStoredBranchReviewer(t *testing.T, db *DB, r document.BranchReviewer) *document.BranchReviewer {
	t.Helper()

	reviewers, err := db.FetchBranchReviewers(t.Context(), r.BranchID, r.OrganizationID)
	require.NoError(t, err)

	for _, stored := range reviewers {
		if stored.UserID == r.UserID {
			return &stored
		}
	}

	return nil
}

func Test_agent_FetchBranchReviewers(t *testing.T) {
	db := prepTempDB(t)

	// error - cancelled context
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	res, err := db.FetchBranchReviewers(ctx, xid.New(), "org-id")
	require.Error(t, err)
	assert.Nil(t, res)

	// success - no reviewers
	res, err = db.FetchBranchReviewers(t.Context(), xid.New(), "non-existent-org-id")
	require.NoError(t, err)
	assert.Empty(t, res)

	// success
	reviewers := prepBranchReviewers(t, db, 2, nil)

	res, err = db.FetchBranchReviewers(t.Context(), reviewers[0].BranchID, reviewers[0].OrganizationID)
	assert.NoError(t, err)
	assert.ElementsMatch(t, reviewers, res)
}

func Test_agent_fetchBranchReviewers(t *testing.T) {
	t.Parallel()

	db := prepTempDB(t)
	r := prepBranchReviewers(t, db, 1, nil)[0]

	tx, err := db.sql.BeginTxx(t.Context(), nil)
	require.NoError(t, err)

	defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

	_, err = tx.Exec("DELETE FROM branch_reviewers WHERE fk_branch_id = $1", r.BranchID)
	require.NoError(t, err)

	// success - reads through the given queryer
	res, err := db.fetchBranchReviewers(t.Context(), tx, r.BranchID, r.OrganizationID)
	require.NoError(t, err)
	assert.Empty(t, res)

	res, err = db.fetchBranchReviewers(t.Context(), db.sql, r.BranchID, r.OrganizationID)
	require.NoError(t, err)
	assert.Equal(t, []document.BranchReviewer{r}, res)

	// error
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err = db.fetchBranchReviewers(ctx, tx, r.BranchID, r.OrganizationID)
	require.Error(t, err)
}

func Test_agent_RequestBranchReviewer(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		Actor            document.Actor
		Document         document.Document
		UserID           string
		// Result is the stored reviewer, or nil when the user is none.
		Result  *document.BranchReviewer
		Entries []activity.Entry
		Err     error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			doc, reviewer := prepReviewedBranch(t, db, true)

			return tcase{
				CancelledContext: true,
				Actor:            document.SystemActor(),
				Document:         doc,
				UserID:           reviewer.UserID,
				Result:           &reviewer,
				Err:              assert.AnError,
			}
		},
		"Entry that cannot be stored": func(t *testing.T, db *DB) tcase {
			doc, reviewer := prepReviewedBranch(t, db, true)

			return tcase{
				Actor:    document.UserActor("unknown"),
				Document: doc,
				UserID:   reviewer.UserID,
				Result:   &reviewer,
				Err:      assert.AnError,
			}
		},
		"New reviewer": func(t *testing.T, db *DB) tcase {
			doc, userID := *prepDocumentBranches(t, db, 1, nil)[0], prepUsers(t, db, 1)[0]

			return tcase{
				Actor:    document.SystemActor(),
				Document: doc,
				UserID:   userID,
				Result: &document.BranchReviewer{
					BranchID:          doc.BranchID,
					UserID:            userID,
					OrganizationID:    doc.OrganizationID,
					CurrentlyApproved: false,
				},
				Entries: []activity.Entry{activity.NewReviewRequested(document.SystemActor(), doc, userID, false)},
			}
		},
		"Reviewer without an approval": func(t *testing.T, db *DB) tcase {
			doc, reviewer := prepReviewedBranch(t, db, false)

			return tcase{
				Actor:    document.SystemActor(),
				Document: doc,
				UserID:   reviewer.UserID,
				Result:   &reviewer,
				Entries:  []activity.Entry{activity.NewReviewRequested(document.SystemActor(), doc, reviewer.UserID, false)},
			}
		},
		"Approval is taken back": func(t *testing.T, db *DB) tcase {
			doc, reviewer := prepReviewedBranch(t, db, true)

			updated := reviewer
			updated.CurrentlyApproved = false

			return tcase{
				Actor:    document.SystemActor(),
				Document: doc,
				UserID:   reviewer.UserID,
				Result:   &updated,
				Entries:  []activity.Entry{activity.NewReviewRequested(document.SystemActor(), doc, reviewer.UserID, true)},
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

			err := db.RequestBranchReviewer(ctx, c.Actor, c.Document, c.UserID)
			testutil.RequireEqualError(t, c.Err, err)

			assert.Equal(t, c.Result, fetchStoredBranchReviewer(t, db, document.BranchReviewer{
				BranchID:       c.Document.BranchID,
				UserID:         c.UserID,
				OrganizationID: c.Document.OrganizationID,
			}))
			assertRecorded(t, db, c.Document.OrganizationID, c.Document.ID, c.Entries...)
		})
	}
}

func Test_agent_ApproveBranch(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		Actor            document.Actor
		Document         document.Document
		UserID           string
		// Result is the stored reviewer, or nil when the user is none.
		Result  *document.BranchReviewer
		Entries []activity.Entry
		Err     error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			doc, reviewer := prepReviewedBranch(t, db, false)

			return tcase{
				CancelledContext: true,
				Actor:            document.UserActor(reviewer.UserID),
				Document:         doc,
				UserID:           reviewer.UserID,
				Result:           &reviewer,
				Err:              assert.AnError,
			}
		},
		"Branch the user already approves": func(t *testing.T, db *DB) tcase {
			doc, reviewer := prepReviewedBranch(t, db, true)

			return tcase{
				Actor:    document.UserActor(reviewer.UserID),
				Document: doc,
				UserID:   reviewer.UserID,
				Result:   &reviewer,
			}
		},
		"User who is not a reviewer": func(t *testing.T, db *DB) tcase {
			doc, userID := *prepDocumentBranches(t, db, 1, nil)[0], prepUsers(t, db, 1)[0]

			return tcase{
				Actor:    document.UserActor(userID),
				Document: doc,
				UserID:   userID,
				Result: &document.BranchReviewer{
					BranchID:          doc.BranchID,
					UserID:            userID,
					OrganizationID:    doc.OrganizationID,
					CurrentlyApproved: true,
				},
				Entries: []activity.Entry{activity.NewReviewApproved(document.UserActor(userID), doc)},
			}
		},
		"Successful approval": func(t *testing.T, db *DB) tcase {
			doc, reviewer := prepReviewedBranch(t, db, false)

			updated := reviewer
			updated.CurrentlyApproved = true

			return tcase{
				Actor:    document.UserActor(reviewer.UserID),
				Document: doc,
				UserID:   reviewer.UserID,
				Result:   &updated,
				Entries:  []activity.Entry{activity.NewReviewApproved(document.UserActor(reviewer.UserID), doc)},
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

			err := db.ApproveBranch(ctx, c.Actor, c.Document)
			testutil.RequireEqualError(t, c.Err, err)

			assert.Equal(t, c.Result, fetchStoredBranchReviewer(t, db, document.BranchReviewer{
				BranchID:       c.Document.BranchID,
				UserID:         c.UserID,
				OrganizationID: c.Document.OrganizationID,
			}))
			assertRecorded(t, db, c.Document.OrganizationID, c.Document.ID, c.Entries...)
		})
	}
}

func Test_agent_UnapproveBranch(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		Actor            document.Actor
		Document         document.Document
		UserID           string
		// Result is the stored reviewer, or nil when the user is none.
		Result  *document.BranchReviewer
		Entries []activity.Entry
		Err     error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			doc, reviewer := prepReviewedBranch(t, db, true)

			return tcase{
				CancelledContext: true,
				Actor:            document.UserActor(reviewer.UserID),
				Document:         doc,
				UserID:           reviewer.UserID,
				Result:           &reviewer,
				Err:              assert.AnError,
			}
		},
		"Reviewer without an approval": func(t *testing.T, db *DB) tcase {
			doc, reviewer := prepReviewedBranch(t, db, false)

			return tcase{
				Actor:    document.UserActor(reviewer.UserID),
				Document: doc,
				UserID:   reviewer.UserID,
				Result:   &reviewer,
			}
		},
		"User who is not a reviewer": func(t *testing.T, db *DB) tcase {
			doc, userID := *prepDocumentBranches(t, db, 1, nil)[0], prepUsers(t, db, 1)[0]

			return tcase{
				Actor:    document.UserActor(userID),
				Document: doc,
				UserID:   userID,
			}
		},
		"Successful unapproval": func(t *testing.T, db *DB) tcase {
			doc, reviewer := prepReviewedBranch(t, db, true)

			updated := reviewer
			updated.CurrentlyApproved = false

			return tcase{
				Actor:    document.UserActor(reviewer.UserID),
				Document: doc,
				UserID:   reviewer.UserID,
				Result:   &updated,
				Entries:  []activity.Entry{activity.NewReviewUnapproved(document.UserActor(reviewer.UserID), doc)},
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

			err := db.UnapproveBranch(ctx, c.Actor, c.Document)
			testutil.RequireEqualError(t, c.Err, err)

			assert.Equal(t, c.Result, fetchStoredBranchReviewer(t, db, document.BranchReviewer{
				BranchID:       c.Document.BranchID,
				UserID:         c.UserID,
				OrganizationID: c.Document.OrganizationID,
			}))
			assertRecorded(t, db, c.Document.OrganizationID, c.Document.ID, c.Entries...)
		})
	}
}

func Test_agent_ensureBranchReviewer(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		Document         document.Document
		UserID           string
		Result           *document.BranchReviewer
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			doc, userID := *prepDocumentBranches(t, db, 1, nil)[0], prepUsers(t, db, 1)[0]

			return tcase{
				CancelledContext: true,
				Document:         doc,
				UserID:           userID,
				Err:              assert.AnError,
			}
		},
		"Non-existent branch": func(t *testing.T, db *DB) tcase {
			return tcase{
				Document: document.Document{BranchID: xid.New(), OrganizationID: "non-existent-org-id"},
				UserID:   prepUsers(t, db, 1)[0],
				Err:      assert.AnError,
			}
		},
		"Existing reviewer is left untouched": func(t *testing.T, db *DB) tcase {
			doc, reviewer := prepReviewedBranch(t, db, true)

			return tcase{
				Document: doc,
				UserID:   reviewer.UserID,
				Result:   &reviewer,
			}
		},
		"Successful insert": func(t *testing.T, db *DB) tcase {
			doc, userID := *prepDocumentBranches(t, db, 1, nil)[0], prepUsers(t, db, 1)[0]

			return tcase{
				Document: doc,
				UserID:   userID,
				Result: &document.BranchReviewer{
					BranchID:          doc.BranchID,
					UserID:            userID,
					OrganizationID:    doc.OrganizationID,
					CurrentlyApproved: false,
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

			err := sqlutil.WrapTx(ctx, db.sql, func(tx *sqlx.Tx) error {
				return db.ensureBranchReviewer(ctx, tx, c.Document, c.UserID)
			})
			testutil.RequireEqualError(t, c.Err, err)

			assert.Equal(t, c.Result, fetchStoredBranchReviewer(t, db, document.BranchReviewer{
				BranchID:       c.Document.BranchID,
				UserID:         c.UserID,
				OrganizationID: c.Document.OrganizationID,
			}))
		})
	}
}

func Test_agent_updateBranchApproval(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		Document         document.Document
		UserID           string
		Approved         bool
		Result           *document.BranchReviewer
		Changed          bool
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			doc, reviewer := prepReviewedBranch(t, db, false)

			return tcase{
				CancelledContext: true,
				Document:         doc,
				Approved:         true,
				UserID:           reviewer.UserID,
				Result:           &reviewer,
				Err:              assert.AnError,
			}
		},
		"Approval the reviewer already holds changes nothing": func(t *testing.T, db *DB) tcase {
			doc, reviewer := prepReviewedBranch(t, db, true)

			return tcase{
				Document: doc,
				Approved: true,
				UserID:   reviewer.UserID,
				Result:   &reviewer,
			}
		},
		"User who is not a reviewer": func(t *testing.T, db *DB) tcase {
			doc, userID := *prepDocumentBranches(t, db, 1, nil)[0], prepUsers(t, db, 1)[0]

			return tcase{
				Document: doc,
				Approved: true,
				UserID:   userID,
			}
		},
		"Successful approval": func(t *testing.T, db *DB) tcase {
			doc, reviewer := prepReviewedBranch(t, db, false)

			updated := reviewer
			updated.CurrentlyApproved = true

			return tcase{
				Document: doc,
				Approved: true,
				Changed:  true,
				UserID:   reviewer.UserID,
				Result:   &updated,
			}
		},
		"Successful unapproval": func(t *testing.T, db *DB) tcase {
			doc, reviewer := prepReviewedBranch(t, db, true)

			updated := reviewer
			updated.CurrentlyApproved = false

			return tcase{
				Document: doc,
				Changed:  true,
				UserID:   reviewer.UserID,
				Result:   &updated,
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

			var changed bool

			err := sqlutil.WrapTx(ctx, db.sql, func(tx *sqlx.Tx) error {
				var err error

				changed, err = db.updateBranchApproval(ctx, tx, c.Document, c.UserID, c.Approved)

				return err
			})
			testutil.RequireEqualError(t, c.Err, err)
			assert.Equal(t, c.Changed, changed)

			assert.Equal(t, c.Result, fetchStoredBranchReviewer(t, db, document.BranchReviewer{
				BranchID:       c.Document.BranchID,
				UserID:         c.UserID,
				OrganizationID: c.Document.OrganizationID,
			}))
		})
	}
}

func Test_agent_DeleteBranchReviewer(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		Actor            document.Actor
		Document         document.Document
		UserID           string
		// Result is the stored reviewer, or nil when the user is none.
		Result  *document.BranchReviewer
		Entries []activity.Entry
		Err     error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			doc, reviewer := prepReviewedBranch(t, db, true)

			return tcase{
				CancelledContext: true,
				Actor:            document.SystemActor(),
				Document:         doc,
				UserID:           reviewer.UserID,
				Result:           &reviewer,
				Err:              assert.AnError,
			}
		},
		"Entry that cannot be stored": func(t *testing.T, db *DB) tcase {
			doc, reviewer := prepReviewedBranch(t, db, true)

			return tcase{
				Actor:    document.UserActor("unknown"),
				Document: doc,
				UserID:   reviewer.UserID,
				Result:   &reviewer,
				Err:      assert.AnError,
			}
		},
		"User who is not a reviewer": func(t *testing.T, db *DB) tcase {
			doc, userID := *prepDocumentBranches(t, db, 1, nil)[0], prepUsers(t, db, 1)[0]

			return tcase{
				Actor:    document.SystemActor(),
				Document: doc,
				UserID:   userID,
			}
		},
		"Reviewer without an approval": func(t *testing.T, db *DB) tcase {
			doc, reviewer := prepReviewedBranch(t, db, false)

			return tcase{
				Actor:    document.SystemActor(),
				Document: doc,
				UserID:   reviewer.UserID,
				Entries:  []activity.Entry{activity.NewReviewWithdrawn(document.SystemActor(), doc, reviewer.UserID, false)},
			}
		},
		"Reviewer with an approval": func(t *testing.T, db *DB) tcase {
			doc, reviewer := prepReviewedBranch(t, db, true)

			return tcase{
				Actor:    document.SystemActor(),
				Document: doc,
				UserID:   reviewer.UserID,
				Entries:  []activity.Entry{activity.NewReviewWithdrawn(document.SystemActor(), doc, reviewer.UserID, true)},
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

			err := db.DeleteBranchReviewer(ctx, c.Actor, c.Document, c.UserID)
			testutil.RequireEqualError(t, c.Err, err)

			assert.Equal(t, c.Result, fetchStoredBranchReviewer(t, db, document.BranchReviewer{
				BranchID:       c.Document.BranchID,
				UserID:         c.UserID,
				OrganizationID: c.Document.OrganizationID,
			}))
			assertRecorded(t, db, c.Document.OrganizationID, c.Document.ID, c.Entries...)
		})
	}
}

func Test_agent_promoteBranchApprovals(t *testing.T) {
	// a concrete error must match exactly, while assert.AnError accepts
	// any error. That proves the function stopped at the failing
	// statement, because sqlmock answers any later call with an error of
	// its own.
	errExec := errors.New("exec failure")

	type tcase struct {
		Agent            *agent
		CancelledContext bool
		FromBranchID     xid.ID
		ToBranchID       xid.ID
		OrganizationID   string
		Result           []document.BranchReviewer
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Error returned by the stale reviewer cleanup": func(t *testing.T, _ *DB) tcase {
			a, mock := prepMockDB(t)

			mock.ExpectBegin()
			mock.ExpectExec("DELETE FROM branch_reviewers").WillReturnError(errExec)
			mock.ExpectRollback()

			return tcase{
				Agent:          a,
				FromBranchID:   xid.New(),
				ToBranchID:     xid.New(),
				OrganizationID: "org-id",
				Err:            errExec,
			}
		},
		"Error returned by the reviewer update": func(t *testing.T, _ *DB) tcase {
			a, mock := prepMockDB(t)

			mock.ExpectBegin()
			mock.ExpectExec("DELETE FROM branch_reviewers").WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectExec("UPDATE branch_reviewers").WillReturnError(errExec)
			mock.ExpectRollback()

			return tcase{
				Agent:          a,
				FromBranchID:   xid.New(),
				ToBranchID:     xid.New(),
				OrganizationID: "org-id",
				Err:            errExec,
			}
		},
		"Error returned by the reviewer upsert": func(t *testing.T, _ *DB) tcase {
			a, mock := prepMockDB(t)

			mock.ExpectBegin()
			mock.ExpectExec("DELETE FROM branch_reviewers").WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectExec("UPDATE branch_reviewers").WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectExec("INSERT INTO branch_reviewers").WillReturnError(errExec)
			mock.ExpectRollback()

			return tcase{
				Agent:          a,
				FromBranchID:   xid.New(),
				ToBranchID:     xid.New(),
				OrganizationID: "org-id",
				Err:            errExec,
			}
		},
		"Error returned by the source cleanup": func(t *testing.T, _ *DB) tcase {
			a, mock := prepMockDB(t)

			mock.ExpectBegin()
			mock.ExpectExec("DELETE FROM branch_reviewers").WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectExec("UPDATE branch_reviewers").WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectExec("INSERT INTO branch_reviewers").WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectExec("DELETE FROM branch_reviewers").WillReturnError(errExec)
			mock.ExpectRollback()

			return tcase{
				Agent:          a,
				FromBranchID:   xid.New(),
				ToBranchID:     xid.New(),
				OrganizationID: "org-id",
				Err:            errExec,
			}
		},
		"Cancelled context": func(_ *testing.T, _ *DB) tcase {
			return tcase{
				CancelledContext: true,
				FromBranchID:     xid.New(),
				ToBranchID:       xid.New(),
				OrganizationID:   "org-id",
				Err:              assert.AnError,
			}
		},
		"Successful promotion": func(t *testing.T, db *DB) tcase {
			doc := prepDocuments(t, db, 1, nil)[0]
			target := prepDocumentBranches(t, db, 1, func(_ int, ndoc *document.Document) {
				ndoc.ID = doc.ID
				ndoc.OrganizationID = doc.OrganizationID
			})[0]
			users := prepUsers(t, db, 4)

			// the target branch holds one reviewer who never approved
			// (dropped), one currently approved (demoted to previously
			// approved and shared with the source branch), and one with
			// only a stale previous approval.
			prepBranchReviewers(t, db, 3, func(i int, r *document.BranchReviewer) {
				r.BranchID = target.BranchID
				r.OrganizationID = target.OrganizationID
				r.UserID = users[i]
				r.CurrentlyApproved = i == 1
				r.PreviouslyApproved = i == 2
			})

			// the source branch holds the shared reviewer with a fresh
			// approval and a brand new reviewer without one.
			prepBranchReviewers(t, db, 2, func(i int, r *document.BranchReviewer) {
				r.BranchID = doc.BranchID
				r.OrganizationID = doc.OrganizationID
				r.UserID = users[2*i+1]
				r.CurrentlyApproved = i == 0
			})

			// users[0] never approved and is dropped; users[1] is demoted to
			// previously approved and re-approves via the source branch;
			// users[2] keeps the earlier approval that spared it from the
			// cleanup; users[3] joins without an approval.
			return tcase{
				FromBranchID:   doc.BranchID,
				ToBranchID:     target.BranchID,
				OrganizationID: doc.OrganizationID,
				Result: []document.BranchReviewer{
					{
						BranchID:           target.BranchID,
						UserID:             users[1],
						OrganizationID:     target.OrganizationID,
						CurrentlyApproved:  true,
						PreviouslyApproved: true,
					},
					{
						BranchID:           target.BranchID,
						UserID:             users[2],
						OrganizationID:     target.OrganizationID,
						CurrentlyApproved:  false,
						PreviouslyApproved: true,
					},
					{
						BranchID:           target.BranchID,
						UserID:             users[3],
						OrganizationID:     target.OrganizationID,
						CurrentlyApproved:  false,
						PreviouslyApproved: false,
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

			ag := &db.agent

			if c.Agent != nil {
				ag = c.Agent
			}

			err := sqlutil.WrapTx(t.Context(), ag.sql, func(tx *sqlx.Tx) error {
				return ag.promoteBranchApprovals(ctx, tx, c.FromBranchID, c.ToBranchID, c.OrganizationID)
			})
			testutil.RequireEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			// the source branch is cleared.
			res, err := db.FetchBranchReviewers(t.Context(), c.FromBranchID, c.OrganizationID)
			require.NoError(t, err)
			assert.Empty(t, res)

			res, err = db.FetchBranchReviewers(t.Context(), c.ToBranchID, c.OrganizationID)
			require.NoError(t, err)
			assert.ElementsMatch(t, c.Result, res)
		})
	}
}
