package migrations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/oxynote/oxynote/server/core/pkg/timeutil"
	"github.com/pressly/goose/v3"
	"github.com/rs/xid"
)

// _selectOrganizationRoles lists each organization with whether it has
// editors, and whether it has viewers or invites one.
const _selectOrganizationRoles = `
SELECT o.id,
	EXISTS (
		SELECT 1 FROM organization_members m
		WHERE m.fk_organization_id = o.id AND m.role = 'editor'
	),
	EXISTS (
		SELECT 1 FROM organization_members m
		WHERE m.fk_organization_id = o.id AND m.role = 'viewer'
	) OR EXISTS (
		SELECT 1 FROM organization_invitations i
		WHERE i.fk_organization_id = o.id AND i.role = 'viewer' AND i.status = 'pending' AND i.expires_at > now()
	)
FROM organizations o`

// migrateOwnerMemberRoles replaces the admin, editor and viewer roles
// with owner and member. Editors join an "Editors" group that manages
// tags and variables. Where viewers exist, everyone can only view the
// documents that let everyone edit, and the group edits them instead.
func migrateOwnerMemberRoles() *goose.Migration {
	up := func(ctx context.Context, tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, _selectOrganizationRoles)
		if err != nil {
			return fmt.Errorf("selecting organization roles: %w", err)
		}

		defer rows.Close() //nolint:errcheck // rows.Err reports what went wrong

		// the rows are read in full first, because the transaction cannot
		// run an update while they are open.
		type organization struct {
			id         string
			hasEditors bool
			hasViewers bool
		}

		var orgs []organization

		for rows.Next() {
			var o organization

			if err = rows.Scan(&o.id, &o.hasEditors, &o.hasViewers); err != nil {
				// NOCOV: the select lists the columns in this order.
				return fmt.Errorf("scanning an organization: %w", err)
			}

			orgs = append(orgs, o)
		}

		if err = rows.Err(); err != nil {
			// NOCOV: a test cannot break the connection between two rows.
			return fmt.Errorf("reading organizations: %w", err)
		}

		for _, o := range orgs {
			if err = migrateOrganizationRoles(ctx, tx, o.id, o.hasEditors, o.hasViewers); err != nil {
				return err
			}
		}

		_, err = tx.ExecContext(ctx, "UPDATE organization_members SET role = 'owner' WHERE role = 'admin'")
		if err != nil {
			return fmt.Errorf("renaming admins: %w", err)
		}

		_, err = tx.ExecContext(ctx, "UPDATE organization_members SET role = 'member' WHERE role IN ('editor', 'viewer')")
		if err != nil {
			return fmt.Errorf("renaming editors and viewers: %w", err)
		}

		_, err = tx.ExecContext(ctx, "UPDATE organization_invitations SET role = 'owner' WHERE role = 'admin'")
		if err != nil {
			return fmt.Errorf("renaming admin invitations: %w", err)
		}

		_, err = tx.ExecContext(ctx, "UPDATE organization_invitations SET role = 'member' WHERE role IN ('editor', 'viewer')")
		if err != nil {
			return fmt.Errorf("renaming editor and viewer invitations: %w", err)
		}

		return nil
	}

	// viewers cannot be told apart from editors any more, so every member
	// becomes an editor. The groups and rules stay, since the old roles
	// ignore them.
	down := func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE organization_members SET role = 'admin' WHERE role = 'owner'")
		if err != nil {
			return fmt.Errorf("renaming owners: %w", err)
		}

		_, err = tx.ExecContext(ctx, "UPDATE organization_members SET role = 'editor' WHERE role = 'member'")
		if err != nil {
			return fmt.Errorf("renaming members: %w", err)
		}

		_, err = tx.ExecContext(ctx, "UPDATE organization_invitations SET role = 'admin' WHERE role = 'owner'")
		if err != nil {
			return fmt.Errorf("renaming owner invitations: %w", err)
		}

		_, err = tx.ExecContext(ctx, "UPDATE organization_invitations SET role = 'editor' WHERE role = 'member'")
		if err != nil {
			return fmt.Errorf("renaming member invitations: %w", err)
		}

		return nil
	}

	return goose.NewGoMigration(_versionOwnerMemberRoles, &goose.GoFunc{RunTx: up}, &goose.GoFunc{RunTx: down})
}

// migrateOrganizationRoles gives one organization's editors their group
// and, when it has viewers, narrows what everyone may do on its documents.
func migrateOrganizationRoles(ctx context.Context, tx *sql.Tx, organizationID string, hasEditors, hasViewers bool) error {
	var groupID string

	if hasEditors {
		var err error

		groupID, err = createEditorsGroup(ctx, tx, organizationID)
		if err != nil {
			return err
		}
	}

	if !hasViewers {
		return nil
	}

	// the grants go first, while the documents everyone could edit still
	// say so.
	if hasEditors {
		_, err := tx.ExecContext(
			ctx,
			`INSERT INTO document_group_grants (fk_document_id, fk_group_id, role, maintainer)
			SELECT id, $1, 'editor', FALSE FROM documents
			WHERE fk_organization_id = $2 AND everyone_access = 'editor'
			ON CONFLICT DO NOTHING`,
			groupID,
			organizationID,
		)
		if err != nil {
			return fmt.Errorf("granting editors their documents: %w", err)
		}
	}

	_, err := tx.ExecContext(
		ctx,
		`UPDATE documents SET everyone_access = 'viewer'
		WHERE fk_organization_id = $1 AND everyone_access = 'editor'`,
		organizationID,
	)
	if err != nil {
		return fmt.Errorf("making documents view only: %w", err)
	}

	return narrowViewerGrants(ctx, tx, organizationID)
}

// createEditorsGroup puts the organization's editors in an "Editors"
// group that manages tags and variables, and returns its id. A Down keeps
// the group, so an Up after it reuses the group.
func createEditorsGroup(ctx context.Context, tx *sql.Tx, organizationID string) (string, error) {
	now := timeutil.Now()

	_, err := tx.ExecContext(
		ctx,
		`INSERT INTO access_groups (id, fk_organization_id, name, created_at, updated_at)
		VALUES ($1, $2, 'Editors', $3, $3)
		ON CONFLICT (fk_organization_id, name) DO NOTHING`,
		xid.New().String(),
		organizationID,
		now,
	)
	if err != nil {
		return "", fmt.Errorf("creating the editors group: %w", err)
	}

	var groupID string

	err = tx.QueryRowContext(
		ctx,
		`SELECT id FROM access_groups WHERE fk_organization_id = $1 AND name = 'Editors'`,
		organizationID,
	).Scan(&groupID)
	if err != nil {
		// NOCOV: the insert above has just made sure the group exists.
		return "", fmt.Errorf("selecting the editors group: %w", err)
	}

	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO access_group_members (fk_group_id, fk_member_id)
		SELECT $1, id FROM organization_members
		WHERE fk_organization_id = $2 AND role = 'editor'
		ON CONFLICT DO NOTHING`,
		groupID,
		organizationID,
	)
	if err != nil {
		return "", fmt.Errorf("adding editors to their group: %w", err)
	}

	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO resource_group_managers (resource, fk_group_id)
		VALUES ('tags', $1), ('variables', $1)
		ON CONFLICT DO NOTHING`,
		groupID,
	)
	if err != nil {
		return "", fmt.Errorf("making editors manage tags and variables: %w", err)
	}

	return groupID, nil
}

// narrowViewerGrants keeps a viewer's grants from giving more than view
// access once they are a member. A viewer grant cannot maintain, so a
// document left without a maintainer gets the organization's first admin.
func narrowViewerGrants(ctx context.Context, tx *sql.Tx, organizationID string) error {
	_, err := tx.ExecContext(
		ctx,
		`UPDATE document_member_grants SET role = 'viewer', maintainer = FALSE
		WHERE fk_member_id IN (
			SELECT id FROM organization_members
			WHERE fk_organization_id = $1 AND role = 'viewer'
		)`,
		organizationID,
	)
	if err != nil {
		return fmt.Errorf("narrowing viewer grants: %w", err)
	}

	var adminID string

	err = tx.QueryRowContext(
		ctx,
		`SELECT id FROM organization_members
		WHERE fk_organization_id = $1 AND role = 'admin'
		ORDER BY created_at, id
		LIMIT 1`,
		organizationID,
	).Scan(&adminID)
	if err != nil {
		// better-auth keeps an admin in every organization, but one
		// without can only keep its documents as they are.
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}

		return fmt.Errorf("selecting the first admin: %w", err)
	}

	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO document_member_grants (fk_document_id, fk_member_id, role, maintainer)
		SELECT d.id, $2, 'admin', TRUE
		FROM documents d
		WHERE d.fk_organization_id = $1
			AND d.everyone_access IS NOT NULL
			AND NOT EXISTS (
				SELECT 1 FROM document_member_grants g
				WHERE g.fk_document_id = d.id AND g.maintainer
			)
			AND NOT EXISTS (
				SELECT 1 FROM document_group_grants g
				WHERE g.fk_document_id = d.id AND g.maintainer
			)
		ON CONFLICT (fk_document_id, fk_member_id) DO UPDATE SET role = 'admin', maintainer = TRUE`,
		organizationID,
		adminID,
	)
	if err != nil {
		return fmt.Errorf("giving unmaintained documents a maintainer: %w", err)
	}

	return nil
}
