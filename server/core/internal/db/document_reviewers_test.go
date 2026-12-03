package db

import (
	"context"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/oxynote/oxynote/server/core/internal/document"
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

// fetchStoredBranchReviewer reads the reviewer back through the
// branch's reviewers, or returns nil when the user is none.
func fetchStoredBranchReviewer(t *testing.T, db *DB, r document.BranchReviewer) *document.BranchReviewer {
	t.Helper()

	reviewers, err := db.FetchBranchReviewers(context.Background(), r.BranchID, r.OrganizationID)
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
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	res, err := db.FetchBranchReviewers(ctx, xid.New(), "org-id")
	require.Error(t, err)
	assert.Nil(t, res)

	// success - no reviewers
	res, err = db.FetchBranchReviewers(context.Background(), xid.New(), "non-existent-org-id")
	require.NoError(t, err)
	assert.Empty(t, res)

	// success
	reviewers := prepBranchReviewers(t, db, 2, nil)

	res, err = db.FetchBranchReviewers(context.Background(), reviewers[0].BranchID, reviewers[0].OrganizationID)
	assert.NoError(t, err)
	assert.ElementsMatch(t, reviewers, res)
}

func Test_agent_InsertBranchReviewer(t *testing.T) {
	type tcase struct {
		Reviewer document.BranchReviewer
		Result   document.BranchReviewer
		Inserted bool
		Err      error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Non-existent branch": func(t *testing.T, db *DB) tcase {
			users := prepUsers(t, db, 1)

			return tcase{
				Reviewer: document.BranchReviewer{
					BranchID:       xid.New(),
					UserID:         users[0],
					OrganizationID: "non-existent-org-id",
				},
				Err: assert.AnError,
			}
		},
		"Successful insert": func(t *testing.T, db *DB) tcase {
			branch := prepDocumentBranches(t, db, 1, nil)[0]
			users := prepUsers(t, db, 1)

			reviewer := document.BranchReviewer{
				BranchID:       branch.BranchID,
				UserID:         users[0],
				OrganizationID: branch.OrganizationID,
			}

			return tcase{
				Reviewer: reviewer,
				Result:   reviewer,
				Inserted: true,
			}
		},
		"Existing reviewer is left untouched": func(t *testing.T, db *DB) tcase {
			original := prepBranchReviewers(t, db, 1, func(_ int, r *document.BranchReviewer) {
				r.CurrentlyApproved = true
			})[0]

			reviewer := original
			reviewer.CurrentlyApproved = false

			return tcase{
				Reviewer: reviewer,
				Result:   original,
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			inserted, err := db.InsertBranchReviewer(context.Background(), c.Reviewer)
			testutil.RequireEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Inserted, inserted)
			assert.Equal(t, &c.Result, fetchStoredBranchReviewer(t, db, c.Reviewer))
		})
	}
}

func Test_agent_UpdateBranchReviewer(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		Reviewer         document.BranchReviewer
		Result           *document.BranchReviewer
		Changed          bool
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			reviewer := prepBranchReviewers(t, db, 1, nil)[0]

			return tcase{
				CancelledContext: true,
				Reviewer:         reviewer,
				Err:              assert.AnError,
			}
		},
		"Approval the reviewer already holds changes nothing": func(t *testing.T, db *DB) tcase {
			reviewer := prepBranchReviewers(t, db, 1, func(_ int, r *document.BranchReviewer) {
				r.CurrentlyApproved = true
			})[0]

			return tcase{
				Reviewer: reviewer,
				Result:   &reviewer,
			}
		},
		"User who is not a reviewer": func(t *testing.T, db *DB) tcase {
			reviewer := prepBranchReviewers(t, db, 1, nil)[0]
			reviewer.UserID = "not-a-reviewer"
			reviewer.CurrentlyApproved = true

			return tcase{
				Reviewer: reviewer,
			}
		},
		"Successful update": func(t *testing.T, db *DB) tcase {
			reviewer := prepBranchReviewers(t, db, 1, nil)[0]
			reviewer.CurrentlyApproved = true

			return tcase{
				Reviewer: reviewer,
				Result:   &reviewer,
				Changed:  true,
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			if c.CancelledContext {
				cancel()
			}

			changed, err := db.UpdateBranchReviewer(ctx, c.Reviewer)
			testutil.RequireEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Changed, changed)
			assert.Equal(t, c.Result, fetchStoredBranchReviewer(t, db, c.Reviewer))
		})
	}
}

func Test_agent_DeleteBranchReviewer(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		Reviewer         document.BranchReviewer
		Removed          bool
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			reviewer := prepBranchReviewers(t, db, 1, nil)[0]

			return tcase{
				CancelledContext: true,
				Reviewer:         reviewer,
				Err:              assert.AnError,
			}
		},
		"User who is not a reviewer": func(t *testing.T, db *DB) tcase {
			reviewer := prepBranchReviewers(t, db, 1, nil)[0]
			reviewer.UserID = "not-a-reviewer"

			return tcase{
				Reviewer: reviewer,
			}
		},
		"Successful delete": func(t *testing.T, db *DB) tcase {
			reviewer := prepBranchReviewers(t, db, 1, nil)[0]

			return tcase{
				Reviewer: reviewer,
				Removed:  true,
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			if c.CancelledContext {
				cancel()
			}

			removed, err := db.DeleteBranchReviewer(ctx, c.Reviewer.BranchID, c.Reviewer.UserID, c.Reviewer.OrganizationID)
			testutil.RequireEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Removed, removed)

			assert.Nil(t, fetchStoredBranchReviewer(t, db, c.Reviewer))
		})
	}
}

func Test_agent_PromoteBranchApprovals(t *testing.T) {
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

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			if c.CancelledContext {
				cancel()
			}

			ag := &db.agent

			if c.Agent != nil {
				ag = c.Agent
			}

			err := ag.PromoteBranchApprovals(ctx, c.FromBranchID, c.ToBranchID, c.OrganizationID)
			testutil.RequireEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			// the source branch is cleared.
			res, err := db.FetchBranchReviewers(context.Background(), c.FromBranchID, c.OrganizationID)
			require.NoError(t, err)
			assert.Empty(t, res)

			res, err = db.FetchBranchReviewers(context.Background(), c.ToBranchID, c.OrganizationID)
			require.NoError(t, err)
			assert.ElementsMatch(t, c.Result, res)
		})
	}
}
