package db

import (
	"context"
	"slices"

	sq "github.com/Masterminds/squirrel"
	"github.com/guregu/null/v5"
	"github.com/jmoiron/sqlx"
	"github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/sqlutil"
	"github.com/rs/xid"
)

// FetchDocumentRules retrieves the access rules a document follows: its
// own, or those of its nearest ancestor that has them. Without any, the
// rules make everyone an editor.
func (a *agent) FetchDocumentRules(ctx context.Context, documentID xid.ID, organizationID string) (access.Rules, error) {
	// the walk stops at the first document that owns rules. So the row
	// it ends on is either that document or a top-level one without rules.
	const q = `
		WITH RECURSIVE ancestors AS (
			SELECT id, fk_parent_id, everyone_access
			FROM documents
			WHERE id = $1 AND fk_organization_id = $2
			UNION ALL
			SELECT d.id, d.fk_parent_id, d.everyone_access
			FROM documents d
			JOIN ancestors a ON d.id = a.fk_parent_id
			WHERE a.everyone_access IS NULL AND d.fk_organization_id = $2
		)
		SELECT id, everyone_access
		FROM ancestors
		WHERE everyone_access IS NOT NULL OR fk_parent_id IS NULL
	`

	var (
		sourceID xid.ID
		everyone null.String
	)

	if err := a.sql.QueryRowxContext(ctx, q, documentID, organizationID).Scan(&sourceID, &everyone); err != nil {
		return access.Rules{}, err
	}

	if !everyone.Valid {
		return access.Rules{
			Everyone: access.RoleEditor,
			Grants:   []access.Grant{},
		}, nil
	}

	q1, args := a.builder.Select(
		`'user' AS "subject.type"`,
		`organization_members.fk_user_id AS "subject.id"`,
		`document_member_grants.role AS "role"`,
		`document_member_grants.maintainer AS "maintainer"`,
	).
		From("document_member_grants").
		Join("organization_members ON organization_members.id = document_member_grants.fk_member_id").
		Where(sq.Eq{
			"document_member_grants.fk_document_id":   sourceID,
			"organization_members.fk_organization_id": organizationID,
		}).
		OrderBy("organization_members.created_at", "organization_members.id").
		MustSql()

	var memberGrants []access.Grant

	if err := sqlx.SelectContext(ctx, a.sql, &memberGrants, q1, args...); err != nil {
		return access.Rules{}, err
	}

	q2, args := a.builder.Select(
		`'group' AS "subject.type"`,
		`document_group_grants.fk_group_id AS "subject.id"`,
		`document_group_grants.role AS "role"`,
		`document_group_grants.maintainer AS "maintainer"`,
	).
		From("document_group_grants").
		Join("access_groups ON access_groups.id = document_group_grants.fk_group_id").
		Where(sq.Eq{
			"document_group_grants.fk_document_id": sourceID,
			"access_groups.fk_organization_id":     organizationID,
		}).
		OrderBy("access_groups.name", "access_groups.id").
		MustSql()

	var groupGrants []access.Grant

	if err := sqlx.SelectContext(ctx, a.sql, &groupGrants, q2, args...); err != nil {
		return access.Rules{}, err
	}

	grants := make([]access.Grant, 0, len(memberGrants)+len(groupGrants))
	grants = append(grants, memberGrants...)

	return access.Rules{
		SourceDocumentID: sourceID,
		Everyone:         access.Role(everyone.String),
		Grants:           append(grants, groupGrants...),
	}, nil
}

// FetchUserAccessGroupIDs retrieves the access groups a user is in within
// an organization.
func (a *agent) FetchUserAccessGroupIDs(ctx context.Context, userID, organizationID string) ([]xid.ID, error) {
	q, args := a.builder.Select("access_group_members.fk_group_id").
		From("access_group_members").
		Join("organization_members ON organization_members.id = access_group_members.fk_member_id").
		Where(sq.Eq{
			"organization_members.fk_user_id":         userID,
			"organization_members.fk_organization_id": organizationID,
		}).
		OrderBy("access_group_members.fk_group_id").
		MustSql()

	ids := []xid.ID{}

	if err := sqlx.SelectContext(ctx, a.sql, &ids, q, args...); err != nil {
		return nil, err
	}

	return ids, nil
}

// ReplaceDocumentRules gives a document the rules it owns, replacing the
// ones it had. Every grant must name a member or an access group of the
// organization. A group without members is no admin or maintainer.
func (a *agent) ReplaceDocumentRules(ctx context.Context, rules access.Rules, organizationID string) error {
	return sqlutil.WrapTx(ctx, a.sql, func(tx *sqlx.Tx) error {
		// the group locks come before the document lock, as in a member
		// replacement or a group deletion. They also keep the groups'
		// members fixed until the grants commit.
		groupIDs := make([]string, 0, len(rules.Grants))

		for _, g := range rules.Grants {
			if g.Subject.Type == access.SubjectGroup {
				groupIDs = append(groupIDs, g.Subject.ID)
			}
		}

		if err := a.lockAccessGroupsShared(ctx, tx, groupIDs, organizationID); err != nil {
			return err
		}

		// the update locks the document row, so two replacements never
		// mix their grants.
		q, args := a.builder.Update("documents").
			Set("everyone_access", rules.Everyone).
			Where(sq.Eq{
				"id":                 rules.SourceDocumentID,
				"fk_organization_id": organizationID,
			}).
			MustSql()

		res, err := tx.ExecContext(ctx, q, args...)
		if err != nil {
			return err
		}

		n, err := res.RowsAffected()
		if err != nil {
			return err
		}

		if n == 0 {
			return errutil.ErrNotFound
		}

		if err = a.deleteDocumentGrants(ctx, tx, rules.SourceDocumentID); err != nil {
			return err
		}

		for _, g := range rules.Grants {
			if err = a.insertDocumentGrant(ctx, tx, rules.SourceDocumentID, organizationID, g); err != nil {
				return err
			}
		}

		return a.checkGrantHolders(ctx, tx, rules, groupIDs)
	})
}

// ClearDocumentRules removes a document's own access rules, so it takes
// its nearest ancestor's again. A top-level document must keep its own.
func (a *agent) ClearDocumentRules(ctx context.Context, documentID xid.ID, organizationID string) error {
	return sqlutil.WrapTx(ctx, a.sql, func(tx *sqlx.Tx) error {
		q, args := a.builder.Select("fk_parent_id").
			From("documents").
			Where(sq.Eq{
				"id":                 documentID,
				"fk_organization_id": organizationID,
			}).
			Suffix("FOR UPDATE").
			MustSql()

		var parentID null.Value[xid.ID]

		if err := sqlx.GetContext(ctx, tx, &parentID, q, args...); err != nil {
			return err
		}

		if !parentID.Valid {
			return access.ErrTopLevelRules
		}

		q, args = a.builder.Update("documents").
			Set("everyone_access", nil).
			Where(sq.Eq{
				"id":                 documentID,
				"fk_organization_id": organizationID,
			}).
			MustSql()

		if _, err := tx.ExecContext(ctx, q, args...); err != nil {
			return err
		}

		return a.deleteDocumentGrants(ctx, tx, documentID)
	})
}

// lockAccessGroupsShared locks the given access groups of the organization
// against member changes and deletion, in a fixed order.
func (a *agent) lockAccessGroupsShared(ctx context.Context, tx *sqlx.Tx, ids []string, organizationID string) error {
	if len(ids) == 0 {
		return nil
	}

	q, args := a.builder.Select("id").
		From("access_groups").
		Where(sq.Eq{
			"id":                 ids,
			"fk_organization_id": organizationID,
		}).
		OrderBy("id").
		Suffix("FOR SHARE").
		MustSql()

	_, err := tx.ExecContext(ctx, q, args...)

	return err
}

// checkGrantHolders returns an error when only access groups without
// members hold the admin or the maintainer grant of the rules. The given
// groups are the ones the rules grant.
func (a *agent) checkGrantHolders(ctx context.Context, tx *sqlx.Tx, rules access.Rules, groupIDs []string) error {
	if len(groupIDs) == 0 {
		return nil
	}

	q, args := a.builder.Select("DISTINCT fk_group_id").
		From("access_group_members").
		Where(sq.Eq{"fk_group_id": groupIDs}).
		MustSql()

	var populated []string

	if err := sqlx.SelectContext(ctx, tx, &populated, q, args...); err != nil {
		return err
	}

	var admin, maintainer bool

	for _, g := range rules.Grants {
		if g.Subject.Type == access.SubjectGroup && !slices.Contains(populated, g.Subject.ID) {
			continue
		}

		admin = admin || g.Role == access.RoleAdmin
		maintainer = maintainer || g.Maintainer
	}

	if !admin {
		return access.ErrNoAdmin
	}

	if !maintainer {
		return access.ErrNoMaintainer
	}

	return nil
}

// insertDocumentGrant stores one grant of a document. A subject outside
// the organization inserts nothing and fails.
func (a *agent) insertDocumentGrant(ctx context.Context, tx *sqlx.Tx, documentID xid.ID, organizationID string, g access.Grant) error {
	var b sq.InsertBuilder

	// the parameters sit in a select list, where Postgres reads them as
	// text. So the boolean is cast.
	switch g.Subject.Type {
	case access.SubjectUser:
		b = a.builder.Insert("document_member_grants").
			Columns("fk_document_id", "fk_member_id", "role", "maintainer").
			Select(
				a.builder.Select().
					Column("?", documentID).
					Column("id").
					Column("?", g.Role).
					Column("CAST(? AS BOOLEAN)", g.Maintainer).
					From("organization_members").
					Where(sq.Eq{
						"fk_organization_id": organizationID,
						"fk_user_id":         g.Subject.ID,
					}),
			)
	case access.SubjectGroup:
		b = a.builder.Insert("document_group_grants").
			Columns("fk_document_id", "fk_group_id", "role", "maintainer").
			Select(
				a.builder.Select().
					Column("?", documentID).
					Column("id").
					Column("?", g.Role).
					Column("CAST(? AS BOOLEAN)", g.Maintainer).
					From("access_groups").
					Where(sq.Eq{
						"fk_organization_id": organizationID,
						"id":                 g.Subject.ID,
					}),
			)
	default:
		return access.ErrInvalidSubject
	}

	q, args := b.MustSql()

	res, err := tx.ExecContext(ctx, q, args...)
	if err != nil {
		return err
	}

	n, err := res.RowsAffected()
	if err != nil {
		return err
	}

	if n == 0 {
		return access.ErrUnknownSubject
	}

	return nil
}

// deleteDocumentGrants deletes every grant of a document.
func (a *agent) deleteDocumentGrants(ctx context.Context, tx *sqlx.Tx, documentID xid.ID) error {
	q, args := a.builder.Delete("document_member_grants").
		Where(sq.Eq{"fk_document_id": documentID}).
		MustSql()

	if _, err := tx.ExecContext(ctx, q, args...); err != nil {
		return err
	}

	q, args = a.builder.Delete("document_group_grants").
		Where(sq.Eq{"fk_document_id": documentID}).
		MustSql()

	_, err := tx.ExecContext(ctx, q, args...)

	return err
}
