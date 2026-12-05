package db

import (
	"context"

	sq "github.com/Masterminds/squirrel"
	"github.com/jmoiron/sqlx"
	"github.com/oxynote/oxynote/server/core/internal/access/group"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/sqlutil"
	"github.com/rs/xid"
)

// InsertAccessGroup inserts a new access group without members.
func (a *agent) InsertAccessGroup(ctx context.Context, g group.Group) error {
	q, args := a.builder.Insert("access_groups").
		SetMap(map[string]any{
			"id":                 g.ID,
			"fk_organization_id": g.OrganizationID,
			"name":               g.Name,
			"created_at":         g.CreatedAt,
			"updated_at":         g.UpdatedAt,
		}).
		MustSql()

	_, err := a.sql.ExecContext(ctx, q, args...)

	return err
}

// FetchAccessGroup retrieves one access group of the organization with its
// members.
func (a *agent) FetchAccessGroup(ctx context.Context, id xid.ID, organizationID string) (*group.Group, error) {
	q, args := a.selectAccessGroup(a.builder.Select(), organizationID).
		Where(sq.Eq{"access_groups.id": id}).
		MustSql()

	var g group.Group

	if err := sqlx.GetContext(ctx, a.sql, &g, q, args...); err != nil {
		return nil, err
	}

	userIDs, err := a.fetchAccessGroupUserIDs(ctx, g.ID)
	if err != nil {
		return nil, err
	}

	g.UserIDs = userIDs[g.ID]

	return &g, nil
}

// FetchAccessGroups retrieves the access groups of an organization with
// their members, ordered by name.
func (a *agent) FetchAccessGroups(ctx context.Context, organizationID string) ([]group.Group, error) {
	q, args := a.selectAccessGroup(a.builder.Select(), organizationID).
		MustSql()

	groups := []group.Group{}

	if err := sqlx.SelectContext(ctx, a.sql, &groups, q, args...); err != nil {
		return nil, err
	}

	ids := make([]xid.ID, len(groups))

	for i, g := range groups {
		ids[i] = g.ID
	}

	userIDs, err := a.fetchAccessGroupUserIDs(ctx, ids...)
	if err != nil {
		return nil, err
	}

	for i := range groups {
		groups[i].UserIDs = userIDs[groups[i].ID]
	}

	return groups, nil
}

// UpdateAccessGroup updates the name of an access group.
func (a *agent) UpdateAccessGroup(ctx context.Context, g group.Group) error {
	q, args := a.builder.Update("access_groups").
		SetMap(map[string]any{
			"name":       g.Name,
			"updated_at": g.UpdatedAt,
		}).
		Where(sq.Eq{
			"id":                 g.ID,
			"fk_organization_id": g.OrganizationID,
		}).
		MustSql()

	res, err := a.sql.ExecContext(ctx, q, args...)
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

	return nil
}

// ReplaceAccessGroupMembers makes the given users the only members of an
// access group. Every user must be a member of the group's organization,
// and appear once.
func (a *agent) ReplaceAccessGroupMembers(ctx context.Context, id xid.ID, organizationID string, userIDs []string) error {
	return sqlutil.WrapTx(ctx, a.sql, func(tx *sqlx.Tx) error {
		// the row lock keeps two replacements of one group from mixing
		// their members.
		q, args := a.builder.Select("id").
			From("access_groups").
			Where(sq.Eq{
				"id":                 id,
				"fk_organization_id": organizationID,
			}).
			Suffix("FOR UPDATE").
			MustSql()

		var locked xid.ID

		if err := sqlx.GetContext(ctx, tx, &locked, q, args...); err != nil {
			return err
		}

		q, args = a.builder.Delete("access_group_members").
			Where(sq.Eq{"fk_group_id": id}).
			MustSql()

		if _, err := tx.ExecContext(ctx, q, args...); err != nil {
			return err
		}

		if len(userIDs) == 0 {
			return nil
		}

		q, args = a.builder.Insert("access_group_members").
			Columns("fk_group_id", "fk_member_id").
			Select(
				a.builder.Select().
					Column("?", id).
					Column("id").
					From("organization_members").
					Where(sq.Eq{
						"fk_organization_id": organizationID,
						"fk_user_id":         userIDs,
					}),
			).
			MustSql()

		res, err := tx.ExecContext(ctx, q, args...)
		if err != nil {
			return err
		}

		n, err := res.RowsAffected()
		if err != nil {
			return err
		}

		if n != int64(len(userIDs)) {
			return group.ErrUnknownMember
		}

		return nil
	})
}

// DeleteAccessGroup deletes an access group and its memberships.
func (a *agent) DeleteAccessGroup(ctx context.Context, id xid.ID, organizationID string) error {
	q, args := a.builder.Delete("access_groups").
		Where(sq.Eq{
			"id":                 id,
			"fk_organization_id": organizationID,
		}).
		MustSql()

	res, err := a.sql.ExecContext(ctx, q, args...)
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

	return nil
}

// fetchAccessGroupUserIDs retrieves the users of each given access group,
// in the order they joined the organization. A group without members maps
// to an empty slice.
func (a *agent) fetchAccessGroupUserIDs(ctx context.Context, groupIDs ...xid.ID) (map[xid.ID][]string, error) {
	res := make(map[xid.ID][]string, len(groupIDs))

	for _, id := range groupIDs {
		res[id] = []string{}
	}

	if len(groupIDs) == 0 {
		return res, nil
	}

	q, args := a.builder.Select(
		`access_group_members.fk_group_id AS "group_id"`,
		`organization_members.fk_user_id AS "user_id"`,
	).
		From("access_group_members").
		Join("organization_members ON organization_members.id = access_group_members.fk_member_id").
		Where(sq.Eq{"access_group_members.fk_group_id": groupIDs}).
		OrderBy("organization_members.created_at", "organization_members.id").
		MustSql()

	var rows []struct {
		GroupID xid.ID `db:"group_id"`
		UserID  string `db:"user_id"`
	}

	if err := sqlx.SelectContext(ctx, a.sql, &rows, q, args...); err != nil {
		return nil, err
	}

	for _, r := range rows {
		res[r.GroupID] = append(res[r.GroupID], r.UserID)
	}

	return res, nil
}

// selectAccessGroup prepares a select statement for access groups ordered
// by name, carrying the organization scope.
func (a *agent) selectAccessGroup(b sq.SelectBuilder, organizationID string) sq.SelectBuilder {
	return b.Columns(
		`access_groups.id AS "id"`,
		`access_groups.fk_organization_id AS "fk_organization_id"`,
		`access_groups.name AS "name"`,
		`access_groups.created_at AS "created_at"`,
		`access_groups.updated_at AS "updated_at"`,
	).From("access_groups").
		Where(sq.Eq{"access_groups.fk_organization_id": organizationID}).
		OrderBy("access_groups.name", "access_groups.id")
}
