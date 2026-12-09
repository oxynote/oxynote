package db

import (
	"context"

	sq "github.com/Masterminds/squirrel"
	"github.com/jmoiron/sqlx"
	"github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/sqlutil"
)

// FetchResourceManagers retrieves the managers of every resource of an
// organization: members in the order they joined, then groups by name.
func (a *agent) FetchResourceManagers(ctx context.Context, organizationID string) ([]access.Managers, error) {
	res := make([]access.Managers, 0, len(access.Resources()))

	for _, resource := range access.Resources() {
		q, args := a.builder.Select(
			`'user' AS "type"`,
			`organization_members.fk_user_id AS "id"`,
		).
			From("resource_member_managers").
			Join("organization_members ON organization_members.id = resource_member_managers.fk_member_id").
			Where(sq.Eq{
				"resource_member_managers.resource":       resource,
				"organization_members.fk_organization_id": organizationID,
			}).
			OrderBy("organization_members.created_at", "organization_members.id").
			MustSql()

		var members []access.Subject

		if err := sqlx.SelectContext(ctx, a.sql, &members, q, args...); err != nil {
			return nil, err
		}

		q, args = a.builder.Select(
			`'group' AS "type"`,
			`access_groups.id AS "id"`,
		).
			From("resource_group_managers").
			Join("access_groups ON access_groups.id = resource_group_managers.fk_group_id").
			Where(sq.Eq{
				"resource_group_managers.resource": resource,
				"access_groups.fk_organization_id": organizationID,
			}).
			OrderBy("access_groups.name", "access_groups.id").
			MustSql()

		var groups []access.Subject

		if err := sqlx.SelectContext(ctx, a.sql, &groups, q, args...); err != nil {
			return nil, err
		}

		subjects := make([]access.Subject, 0, len(members)+len(groups))
		subjects = append(subjects, members...)

		res = append(res, access.Managers{
			Resource: resource,
			Subjects: append(subjects, groups...),
		})
	}

	return res, nil
}

// CanManageResource reports whether a user manages a resource of an
// organization, directly or through one of their access groups.
func (a *agent) CanManageResource(ctx context.Context, resource access.Resource, userID, organizationID string) (bool, error) {
	q, args := a.builder.Select("1").
		From("organization_members").
		Where(sq.Eq{
			"fk_organization_id": organizationID,
			"fk_user_id":         userID,
		}).
		Where(sq.Or{
			sq.Expr(`EXISTS (
				SELECT 1 FROM resource_member_managers
				WHERE resource = ? AND fk_member_id = organization_members.id
			)`, resource),
			sq.Expr(`EXISTS (
				SELECT 1 FROM resource_group_managers
				JOIN access_group_members ON access_group_members.fk_group_id = resource_group_managers.fk_group_id
				WHERE resource_group_managers.resource = ? AND access_group_members.fk_member_id = organization_members.id
			)`, resource),
		}).
		MustSql()

	var exists int

	if err := sqlx.GetContext(ctx, a.sql, &exists, q, args...); err != nil {
		if errutil.IsNotFound(err) {
			return false, nil
		}

		return false, err
	}

	return true, nil
}

// ReplaceResourceManagers makes the given members and groups the only
// managers of a resource. Every subject must be a member or an access
// group of the organization.
func (a *agent) ReplaceResourceManagers(ctx context.Context, m access.Managers, organizationID string) error {
	return sqlutil.WrapTx(ctx, a.sql, func(tx *sqlx.Tx) error {
		// the row lock keeps two replacements from mixing their managers.
		// NO KEY UPDATE still lets rows that reference the organization
		// be inserted meanwhile.
		q, args := a.builder.Select("id").
			From("organizations").
			Where(sq.Eq{"id": organizationID}).
			Suffix("FOR NO KEY UPDATE").
			MustSql()

		var locked string

		if err := sqlx.GetContext(ctx, tx, &locked, q, args...); err != nil {
			return err
		}

		q, args = a.builder.Delete("resource_member_managers").
			Where(sq.Eq{"resource": m.Resource}).
			Where(a.builder.Select("id").
				From("organization_members").
				Where(sq.Eq{"fk_organization_id": organizationID}).
				Prefix("fk_member_id IN (").
				Suffix(")")).
			MustSql()

		if _, err := tx.ExecContext(ctx, q, args...); err != nil {
			return err
		}

		q, args = a.builder.Delete("resource_group_managers").
			Where(sq.Eq{"resource": m.Resource}).
			Where(a.builder.Select("id").
				From("access_groups").
				Where(sq.Eq{"fk_organization_id": organizationID}).
				Prefix("fk_group_id IN (").
				Suffix(")")).
			MustSql()

		if _, err := tx.ExecContext(ctx, q, args...); err != nil {
			return err
		}

		for _, s := range m.Subjects {
			if err := a.insertResourceManager(ctx, tx, m.Resource, organizationID, s); err != nil {
				return err
			}
		}

		return nil
	})
}

// insertResourceManager stores one manager of a resource. A subject
// outside the organization inserts nothing and fails.
func (a *agent) insertResourceManager(ctx context.Context, tx *sqlx.Tx, resource access.Resource, organizationID string, s access.Subject) error {
	var b sq.InsertBuilder

	switch s.Type {
	case access.SubjectUser:
		b = a.builder.Insert("resource_member_managers").
			Columns("resource", "fk_member_id").
			Select(
				a.builder.Select().
					Column("?", resource).
					Column("id").
					From("organization_members").
					Where(sq.Eq{
						"fk_organization_id": organizationID,
						"fk_user_id":         s.ID,
					}),
			)
	case access.SubjectGroup:
		b = a.builder.Insert("resource_group_managers").
			Columns("resource", "fk_group_id").
			Select(
				a.builder.Select().
					Column("?", resource).
					Column("id").
					From("access_groups").
					Where(sq.Eq{
						"fk_organization_id": organizationID,
						"id":                 s.ID,
					}),
			)
	default:
		return access.ErrInvalidManager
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
		return access.ErrUnknownManager
	}

	return nil
}
