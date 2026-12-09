package migrations

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/pressly/goose/v3"
)

// _selectTopLevelDocuments lists each top-level document without rules,
// with the member who becomes its admin: the creator, else the oldest
// owner of the organization.
const _selectTopLevelDocuments = `
SELECT d.id,
	COALESCE(
		(SELECT m.id FROM organization_members m
		WHERE m.fk_organization_id = d.fk_organization_id AND m.fk_user_id = d.fk_created_by
		ORDER BY m.created_at, m.id LIMIT 1),
		(SELECT m.id FROM organization_members m
		WHERE m.fk_organization_id = d.fk_organization_id AND m.role = 'admin'
		ORDER BY m.created_at, m.id LIMIT 1)
	)
FROM documents d
WHERE d.fk_parent_id IS NULL AND d.everyone_access IS NULL`

// backfillDocumentRules gives every top-level document its own rules:
// everyone an editor, as before, and one member as admin and maintainer.
// Nested documents keep inheriting them.
func backfillDocumentRules() *goose.Migration {
	up := func(ctx context.Context, tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, _selectTopLevelDocuments)
		if err != nil {
			return fmt.Errorf("selecting top-level documents: %w", err)
		}

		defer rows.Close() //nolint:errcheck // rows.Err reports what went wrong

		// the rows are read in full first, because the transaction cannot
		// run an update while they are open.
		type document struct {
			id       string
			memberID sql.NullString
		}

		var docs []document

		for rows.Next() {
			var d document

			if err = rows.Scan(&d.id, &d.memberID); err != nil {
				// NOCOV: the select lists the columns in this order.
				return fmt.Errorf("scanning a document: %w", err)
			}

			docs = append(docs, d)
		}

		if err = rows.Err(); err != nil {
			// NOCOV: a test cannot break the connection between two rows.
			return fmt.Errorf("reading documents: %w", err)
		}

		for _, d := range docs {
			_, err = tx.ExecContext(ctx, "UPDATE documents SET everyone_access = 'editor' WHERE id = $1", d.id)
			if err != nil {
				return fmt.Errorf("setting the rules of a document: %w", err)
			}

			// a creator who left, in an organization with no owner left
			// either, leaves nobody to grant.
			if !d.memberID.Valid {
				continue
			}

			_, err = tx.ExecContext(
				ctx,
				`INSERT INTO document_member_grants (fk_document_id, fk_member_id, role, maintainer)
				VALUES ($1, $2, 'admin', TRUE)`,
				d.id,
				d.memberID.String,
			)
			if err != nil {
				return fmt.Errorf("granting a document admin: %w", err)
			}
		}

		return nil
	}

	// the rules set since cannot be told apart from the backfilled ones,
	// so every top-level document loses its rules.
	down := func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			DELETE FROM document_member_grants
			WHERE fk_document_id IN (SELECT id FROM documents WHERE fk_parent_id IS NULL)`)
		if err != nil {
			return fmt.Errorf("deleting member grants: %w", err)
		}

		_, err = tx.ExecContext(ctx, `
			DELETE FROM document_group_grants
			WHERE fk_document_id IN (SELECT id FROM documents WHERE fk_parent_id IS NULL)`)
		if err != nil {
			return fmt.Errorf("deleting group grants: %w", err)
		}

		_, err = tx.ExecContext(ctx, "UPDATE documents SET everyone_access = NULL WHERE fk_parent_id IS NULL")
		if err != nil {
			return fmt.Errorf("clearing the rules of documents: %w", err)
		}

		return nil
	}

	return goose.NewGoMigration(_versionDocumentRulesBackfill, &goose.GoFunc{RunTx: up}, &goose.GoFunc{RunTx: down})
}
