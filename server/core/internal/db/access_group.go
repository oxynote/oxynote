package db

import (
	"context"
	"database/sql"
	"errors"

	sq "github.com/Masterminds/squirrel"
	"github.com/jmoiron/sqlx"
	"github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/internal/access/group"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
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
			"image":              g.Image,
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

// UpdateAccessGroupImage points an access group at its image.
func (a *agent) UpdateAccessGroupImage(ctx context.Context, id xid.ID, organizationID, image string) error {
	q, args := a.builder.Update("access_groups").
		Set("image", image).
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

// FetchGroupGrantedDocumentIDs retrieves the documents whose rules grant
// an access group a role.
func (a *agent) FetchGroupGrantedDocumentIDs(ctx context.Context, id xid.ID, organizationID string) ([]xid.ID, error) {
	q, args := a.builder.Select("documents.id").
		From("documents").
		Join("document_group_grants ON document_group_grants.fk_document_id = documents.id").
		Where(sq.Eq{
			"document_group_grants.fk_group_id": id,
			"documents.fk_organization_id":      organizationID,
		}).
		OrderBy("documents.id").
		MustSql()

	ids := []xid.ID{}

	if err := sqlx.SelectContext(ctx, a.sql, &ids, q, args...); err != nil {
		return nil, err
	}

	return ids, nil
}

// ReplaceAccessGroupMembers makes the given users the only members of an
// access group. Every user must be a member of the group's organization,
// and appear once. A group that is the only admin or the only maintainer
// of a document keeps at least one member. A replacement that drops a
// member listed as a document's only maintainer fails.
func (a *agent) ReplaceAccessGroupMembers(ctx context.Context, actor activity.Actor, id xid.ID, organizationID string, userIDs []string) error {
	return sqlutil.WrapTx(ctx, a.sql, func(tx *sqlx.Tx) error {
		if err := a.lockAccessGroup(ctx, tx, id, organizationID); err != nil {
			return err
		}

		// the members are locked, so none can leave before the insert
		// below. A member who left would be skipped by the insert.
		q, args := a.builder.Select("id").
			From("organization_members").
			Where(sq.Eq{
				"fk_organization_id": organizationID,
				"fk_user_id":         userIDs,
			}).
			Suffix("FOR SHARE").
			MustSql()

		memberIDs := []string{}

		if err := sqlx.SelectContext(ctx, tx, &memberIDs, q, args...); err != nil {
			return err
		}

		if len(memberIDs) != len(userIDs) {
			return group.ErrUnknownMember
		}

		if err := a.checkGroupRemovable(ctx, tx, id, organizationID, memberIDs); err != nil {
			return err
		}

		// a member who leaves the group also stops being a maintainer of
		// the documents that list them.
		q, args = a.builder.Select("DISTINCT fk_document_id").
			From("document_group_grant_maintainers").
			Where(sq.Eq{"fk_group_id": id}).
			Where(sq.NotEq{"fk_member_id": memberIDs}).
			MustSql()

		var listing []xid.ID

		if err := sqlx.SelectContext(ctx, tx, &listing, q, args...); err != nil {
			return err
		}

		before, err := a.lockOwnedRules(ctx, tx, listing, organizationID)
		if err != nil {
			return err
		}

		// members who stay keep their rows, so the documents that list
		// them as maintainers keep them too.
		q, args = a.builder.Delete("access_group_members").
			Where(sq.Eq{"fk_group_id": id}).
			Where(sq.NotEq{"fk_member_id": memberIDs}).
			MustSql()

		if _, err = tx.ExecContext(ctx, q, args...); err != nil {
			return err
		}

		if err = a.insertRulesChanges(ctx, tx, actor, organizationID, before); err != nil {
			return err
		}

		if len(memberIDs) == 0 {
			return nil
		}

		q, args = a.builder.Insert("access_group_members").
			Columns("fk_group_id", "fk_member_id").
			Select(
				a.builder.Select().
					Column("?", id).
					Column("id").
					From("organization_members").
					Where(sq.Eq{"id": memberIDs}),
			).
			Suffix("ON CONFLICT DO NOTHING").
			MustSql()

		_, err = tx.ExecContext(ctx, q, args...)

		return err
	})
}

// DeleteAccessGroup deletes an access group, its memberships and its
// grants. A group that is the only admin or the only maintainer of a
// document is kept.
func (a *agent) DeleteAccessGroup(ctx context.Context, actor activity.Actor, id xid.ID, organizationID string) error {
	return sqlutil.WrapTx(ctx, a.sql, func(tx *sqlx.Tx) error {
		if err := a.lockAccessGroup(ctx, tx, id, organizationID); err != nil {
			return err
		}

		q, args := a.builder.Select("fk_document_id").
			From("document_group_grants").
			Where(sq.Eq{"fk_group_id": id}).
			MustSql()

		var granting []xid.ID

		if err := sqlx.SelectContext(ctx, tx, &granting, q, args...); err != nil {
			return err
		}

		before, err := a.lockOwnedRules(ctx, tx, granting, organizationID)
		if err != nil {
			return err
		}

		// the check locks some of the same documents. It comes after the
		// lock on all of them, so they are locked in id order.
		if err = a.checkGroupRemovable(ctx, tx, id, organizationID, nil); err != nil {
			return err
		}

		q, args = a.builder.Delete("access_groups").
			Where(sq.Eq{"id": id}).
			MustSql()

		if _, err = tx.ExecContext(ctx, q, args...); err != nil {
			return err
		}

		return a.insertRulesChanges(ctx, tx, actor, organizationID, before)
	})
}

// lockAccessGroup locks an access group of the organization against
// member changes and deletion. Locks on groups come before locks on
// documents. A grant insert only needs the group to exist, so FOR UPDATE
// would make it wait for nothing.
func (a *agent) lockAccessGroup(ctx context.Context, tx *sqlx.Tx, id xid.ID, organizationID string) error {
	q, args := a.builder.Select("id").
		From("access_groups").
		Where(sq.Eq{
			"id":                 id,
			"fk_organization_id": organizationID,
		}).
		Suffix("FOR NO KEY UPDATE").
		MustSql()

	var locked xid.ID

	err := sqlx.GetContext(ctx, tx, &locked, q, args...)
	if errors.Is(err, sql.ErrNoRows) {
		return errutil.ErrNotFound
	}

	return err
}

// checkGroupRemovable returns an error when an access group that keeps
// only the given members would leave a document without an admin or a
// maintainer. Another group counts only with members.
func (a *agent) checkGroupRemovable(ctx context.Context, tx *sqlx.Tx, id xid.ID, organizationID string, keptIDs []string) error {
	// replacing a document's rules locks its row too. So the checks below
	// cannot race a replacement that removes the other admin or
	// maintainer.
	q, args := a.builder.Select("documents.id").
		From("documents").
		Join("document_group_grants ON document_group_grants.fk_document_id = documents.id").
		Where(sq.Eq{
			"document_group_grants.fk_group_id": id,
			"documents.fk_organization_id":      organizationID,
		}).
		Where(sq.Or{
			sq.Eq{"document_group_grants.role": access.RoleAdmin},
			sq.Eq{"document_group_grants.maintainer": true},
			a.builder.Select("1").
				From("document_group_grant_maintainers").
				Where("document_group_grant_maintainers.fk_document_id = document_group_grants.fk_document_id").
				Where("document_group_grant_maintainers.fk_group_id = document_group_grants.fk_group_id").
				Prefix("EXISTS (").
				Suffix(")"),
		}).
		OrderBy("documents.id").
		Suffix("FOR UPDATE OF documents").
		MustSql()

	var locked []xid.ID

	if err := sqlx.SelectContext(ctx, tx, &locked, q, args...); err != nil {
		return err
	}

	// the group is an admin or maintainer only of documents just locked,
	// which are all in the organization. So the checks need no
	// organization scope, and run only when there is something to check.
	if len(locked) == 0 {
		return nil
	}

	if len(keptIDs) == 0 {
		if err := a.checkGroupLastAdmin(ctx, tx, id); err != nil {
			return err
		}
	}

	// the group stops being a maintainer once it has no members. Its
	// listed maintainers stop when they leave it.
	leaving := sq.Or{
		a.builder.Select("1").
			From("document_group_grant_maintainers l").
			Where("l.fk_document_id = g.fk_document_id AND l.fk_group_id = g.fk_group_id").
			Where(sq.NotEq{"l.fk_member_id": keptIDs}).
			Prefix("EXISTS (").
			Suffix(")"),
	}

	if len(keptIDs) == 0 {
		leaving = append(leaving, sq.Eq{"g.maintainer": true})
	}

	q, args = a.builder.Select("1").
		From("document_group_grants g").
		Where(sq.Eq{"g.fk_group_id": id}).
		Where(leaving).
		Where(`NOT EXISTS (
			SELECT 1 FROM document_member_grants m
			WHERE m.fk_document_id = g.fk_document_id AND m.maintainer
		)`).
		Where(`NOT EXISTS (
			SELECT 1 FROM document_group_grants o
			JOIN access_group_members ON access_group_members.fk_group_id = o.fk_group_id
			WHERE o.fk_document_id = g.fk_document_id
			AND o.fk_group_id <> g.fk_group_id AND o.maintainer
		)`).
		Where(a.builder.Select("1").
			From("document_group_grant_maintainers l").
			Where("l.fk_document_id = g.fk_document_id").
			Where(sq.Or{
				sq.Expr("l.fk_group_id <> g.fk_group_id"),
				sq.Eq{"l.fk_member_id": keptIDs},
			}).
			Prefix("NOT EXISTS (").
			Suffix(")")).
		Prefix("SELECT EXISTS (").
		Suffix(")").
		MustSql()

	var lastMaintainer bool

	if err := sqlx.GetContext(ctx, tx, &lastMaintainer, q, args...); err != nil {
		return err
	}

	if lastMaintainer {
		return group.ErrLastMaintainer
	}

	return nil
}

// checkGroupLastAdmin returns an error when an access group is the only
// admin of a document. Another group counts only with members.
func (a *agent) checkGroupLastAdmin(ctx context.Context, tx *sqlx.Tx, id xid.ID) error {
	q, args := a.builder.Select("1").
		From("document_group_grants g").
		Where(sq.Eq{
			"g.fk_group_id": id,
			"g.role":        access.RoleAdmin,
		}).
		Where(`NOT EXISTS (
			SELECT 1 FROM document_member_grants m
			WHERE m.fk_document_id = g.fk_document_id AND m.role = ?
		)`, access.RoleAdmin).
		Where(`NOT EXISTS (
			SELECT 1 FROM document_group_grants o
			JOIN access_group_members ON access_group_members.fk_group_id = o.fk_group_id
			WHERE o.fk_document_id = g.fk_document_id
			AND o.fk_group_id <> g.fk_group_id AND o.role = ?
		)`, access.RoleAdmin).
		Prefix("SELECT EXISTS (").
		Suffix(")").
		MustSql()

	var lastAdmin bool

	if err := sqlx.GetContext(ctx, tx, &lastAdmin, q, args...); err != nil {
		return err
	}

	if lastAdmin {
		return group.ErrLastAdmin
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
		`access_groups.image AS "image"`,
		`access_groups.created_at AS "created_at"`,
		`access_groups.updated_at AS "updated_at"`,
	).From("access_groups").
		Where(sq.Eq{"access_groups.fk_organization_id": organizationID}).
		OrderBy("access_groups.name", "access_groups.id")
}
