package db

import (
	"context"
	"database/sql"
	"errors"

	sq "github.com/Masterminds/squirrel"
	"github.com/jmoiron/sqlx"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	"github.com/oxynote/oxynote/server/core/pkg/sqlutil"
	"github.com/rs/xid"
)

// FetchBranchReviewers retrieves all reviewers for a specific branch.
func (a *agent) FetchBranchReviewers(ctx context.Context, branchID xid.ID, organizationID string) ([]document.BranchReviewer, error) {
	return a.fetchBranchReviewers(ctx, a.sql, branchID, organizationID)
}

// fetchBranchReviewers retrieves the reviewers of a branch through the given
// queryer.
func (a *agent) fetchBranchReviewers(ctx context.Context, q sqlx.QueryerContext, branchID xid.ID, organizationID string) ([]document.BranchReviewer, error) {
	sqlq, args := a.selectBranchReviewer(a.builder.Select(), organizationID).
		Where(sq.Eq{
			"fk_branch_id": branchID,
		}).MustSql()

	reviewers := []document.BranchReviewer{}

	if err := sqlx.SelectContext(ctx, q, &reviewers, sqlq, args...); err != nil {
		return nil, err
	}

	return reviewers, nil
}

// RequestBranchReviewer asks a user to review the document's branch and
// records it. An approval they already gave is taken back.
func (a *agent) RequestBranchReviewer(ctx context.Context, actor document.Actor, doc document.Document, userID string) error {
	return sqlutil.WrapTx(ctx, a.sql, func(tx *sqlx.Tx) error {
		if err := a.ensureBranchReviewer(ctx, tx, doc, userID); err != nil {
			return err
		}

		reset, err := a.updateBranchApproval(ctx, tx, doc, userID, false)
		if err != nil {
			return err
		}

		return a.insertDocumentActivityEntries(
			ctx,
			tx,
			activity.NewReviewRequested(actor, doc, userID, reset),
		)
	})
}

// ApproveBranch stores the actor's approval of the document's branch and
// records it, making them a reviewer. A branch they already approve is left
// as it is.
func (a *agent) ApproveBranch(ctx context.Context, actor document.Actor, doc document.Document) error {
	return sqlutil.WrapTx(ctx, a.sql, func(tx *sqlx.Tx) error {
		if err := a.ensureBranchReviewer(ctx, tx, doc, actor.UserID.String); err != nil {
			return err
		}

		changed, err := a.updateBranchApproval(ctx, tx, doc, actor.UserID.String, true)
		if err != nil || !changed {
			return err
		}

		return a.insertDocumentActivityEntries(ctx, tx, activity.NewReviewApproved(actor, doc))
	})
}

// UnapproveBranch takes back the actor's approval of the document's branch
// and records it. Without an approval nothing changes.
func (a *agent) UnapproveBranch(ctx context.Context, actor document.Actor, doc document.Document) error {
	return sqlutil.WrapTx(ctx, a.sql, func(tx *sqlx.Tx) error {
		changed, err := a.updateBranchApproval(ctx, tx, doc, actor.UserID.String, false)
		if err != nil || !changed {
			return err
		}

		return a.insertDocumentActivityEntries(ctx, tx, activity.NewReviewUnapproved(actor, doc))
	})
}

// ensureBranchReviewer makes the user a reviewer of the branch, with no
// approval. A reviewer the branch already has is left as it is.
func (a *agent) ensureBranchReviewer(ctx context.Context, tx *sqlx.Tx, doc document.Document, userID string) error {
	q, args := a.builder.Insert("branch_reviewers").
		SetMap(map[string]any{
			"fk_branch_id":        doc.BranchID,
			"fk_user_id":          userID,
			"fk_organization_id":  doc.OrganizationID,
			"currently_approved":  false,
			"previously_approved": false,
		}).
		Suffix(`ON CONFLICT (fk_branch_id, fk_user_id) DO NOTHING`).
		MustSql()

	_, err := tx.ExecContext(ctx, q, args...)

	return err
}

// updateBranchApproval stores the reviewer's approval and reports whether
// it changed. A row that already holds it is left as it is, so of two
// concurrent approvals only one changes it.
func (a *agent) updateBranchApproval(ctx context.Context, tx *sqlx.Tx, doc document.Document, userID string, approved bool) (bool, error) {
	q, args := a.builder.Update("branch_reviewers").
		Set("currently_approved", approved).
		Where(sq.Eq{
			"fk_branch_id":       doc.BranchID,
			"fk_user_id":         userID,
			"fk_organization_id": doc.OrganizationID,
			"currently_approved": !approved,
		}).MustSql()

	res, err := tx.ExecContext(ctx, q, args...)
	if err != nil {
		return false, err
	}

	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}

	return n > 0, nil
}

// DeleteBranchReviewer removes a reviewer from the document's branch and
// records it. A user who is no reviewer changes nothing.
func (a *agent) DeleteBranchReviewer(ctx context.Context, actor document.Actor, doc document.Document, userID string) error {
	return sqlutil.WrapTx(ctx, a.sql, func(tx *sqlx.Tx) error {
		q, args := a.builder.Delete("branch_reviewers").
			Where(sq.Eq{
				"fk_branch_id":       doc.BranchID,
				"fk_user_id":         userID,
				"fk_organization_id": doc.OrganizationID,
			}).
			Suffix("RETURNING currently_approved").
			MustSql()

		var approved bool

		err := sqlx.GetContext(ctx, tx, &approved, q, args...)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}

			return err
		}

		return a.insertDocumentActivityEntries(
			ctx,
			tx,
			activity.NewReviewWithdrawn(actor, doc, userID, approved),
		)
	})
}

// promoteBranchApprovals promotes reviewer approvals from one branch to another.
// It copies reviewers from fromBranchID into toBranchID, moving current approvals
// to previously_approved and resetting currently_approved. The fromBranch reviewers
// are cleared afterwards.
func (a *agent) promoteBranchApprovals(ctx context.Context, tx *sqlx.Tx, fromBranchID, toBranchID xid.ID, organizationID string) error {
	// Delete reviewers on the target branch who have never approved on either pass.
	q1, args1 := a.builder.Delete("branch_reviewers").
		Where(sq.Eq{
			"fk_branch_id":        toBranchID,
			"fk_organization_id":  organizationID,
			"previously_approved": false,
			"currently_approved":  false,
		}).MustSql()

	if _, err := tx.ExecContext(ctx, q1, args1...); err != nil {
		return err
	}

	// Fold currently_approved into previously_approved on the target
	// branch. Assigning instead of folding would clear the history q1
	// just kept these rows alive for, and the next promotion's q1 would
	// then delete them.
	q2, args2 := a.builder.Update("branch_reviewers").
		SetMap(map[string]any{
			"previously_approved": sq.Expr("previously_approved OR currently_approved"),
			"currently_approved":  false,
		}).
		Where(sq.Eq{
			"fk_branch_id":       toBranchID,
			"fk_organization_id": organizationID,
		}).MustSql()

	if _, err := tx.ExecContext(ctx, q2, args2...); err != nil {
		return err
	}

	// Upsert source-branch reviewers into the target branch.
	const q3 = `
		INSERT INTO branch_reviewers (fk_branch_id, fk_user_id, fk_organization_id, previously_approved, currently_approved)
		SELECT $1, fk_user_id, fk_organization_id, false, currently_approved
		FROM branch_reviewers
		WHERE fk_branch_id = $2 AND fk_organization_id = $3
		ON CONFLICT (fk_branch_id, fk_user_id) DO UPDATE SET currently_approved = EXCLUDED.currently_approved
	`

	if _, err := tx.ExecContext(ctx, q3, toBranchID, fromBranchID, organizationID); err != nil {
		return err
	}

	// Clear all reviewers from the source branch.
	q4, args4 := a.builder.Delete("branch_reviewers").
		Where(sq.Eq{
			"fk_branch_id":       fromBranchID,
			"fk_organization_id": organizationID,
		}).MustSql()

	_, err := tx.ExecContext(ctx, q4, args4...)

	return err
}

// selectBranchReviewer prepares a select statement for branch reviewers,
// carrying the organization scope so that no query can forget it.
func (a *agent) selectBranchReviewer(b sq.SelectBuilder, organizationID string) sq.SelectBuilder {
	return b.Columns(
		"fk_branch_id",
		"fk_user_id",
		"fk_organization_id",
		"currently_approved",
		"previously_approved",
	).From("branch_reviewers").
		Where(sq.Eq{"fk_organization_id": organizationID})
}
