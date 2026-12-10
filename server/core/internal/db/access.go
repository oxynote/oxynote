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

// _rulesSourceCTE walks from a document up to the first one that owns
// rules. It takes the document id, then the organization id twice.
const _rulesSourceCTE = `
	WITH RECURSIVE ancestors AS (
		SELECT id, fk_parent_id, everyone_access
		FROM documents
		WHERE id = ? AND fk_organization_id = ?
		UNION ALL
		SELECT d.id, d.fk_parent_id, d.everyone_access
		FROM documents d
		JOIN ancestors a ON d.id = a.fk_parent_id
		WHERE a.everyone_access IS NULL AND d.fk_organization_id = ?
	)`

// FetchDocumentRules retrieves the access rules a document follows: its
// own, or those of its nearest ancestor that has them. Without any, the
// rules hide the document from everyone but owners.
func (a *agent) FetchDocumentRules(ctx context.Context, documentID xid.ID, organizationID string) (access.Rules, error) {
	// the walk ends on the rules document or on a top-level one without
	// rules.
	q, args := a.builder.Select("id", "everyone_access").
		Prefix(_rulesSourceCTE, documentID, organizationID, organizationID).
		From("ancestors").
		Where("everyone_access IS NOT NULL OR fk_parent_id IS NULL").
		MustSql()

	var (
		sourceID xid.ID
		everyone null.String
	)

	if err := a.sql.QueryRowxContext(ctx, q, args...).Scan(&sourceID, &everyone); err != nil {
		return access.Rules{}, err
	}

	if !everyone.Valid {
		return access.Rules{
			Everyone: access.RoleHidden,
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

// FetchDocumentMaintainers retrieves the users who maintain a document,
// in the order they joined the organization. A maintainer group counts
// each of its members.
func (a *agent) FetchDocumentMaintainers(ctx context.Context, documentID xid.ID, organizationID string) ([]string, error) {
	return a.fetchDocumentGrantUserIDs(ctx, documentID, organizationID, sq.Eq{"maintainer": true})
}

// FetchDocumentAdmins retrieves the users who are admins of a document, in
// the order they joined the organization. An admin group counts each of
// its members.
func (a *agent) FetchDocumentAdmins(ctx context.Context, documentID xid.ID, organizationID string) ([]string, error) {
	return a.fetchDocumentGrantUserIDs(ctx, documentID, organizationID, sq.Eq{"role": access.RoleAdmin})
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

// CopyDocumentRules gives a new document the rules fromID owns, as they
// are. A source that inherits its rules owns none, so nothing is copied
// and the new document inherits too.
func (a *agent) CopyDocumentRules(ctx context.Context, fromID, documentID xid.ID, organizationID string) error {
	return sqlutil.WrapTx(ctx, a.sql, func(tx *sqlx.Tx) error {
		return a.copyDocumentRules(ctx, tx, fromID, documentID, organizationID)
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

// DeleteMemberAccess deletes a member's grants and group memberships, and
// returns the documents with rules this leaves without a maintainer.
func (a *agent) DeleteMemberAccess(ctx context.Context, organizationID, userID string) ([]xid.ID, error) {
	orphaned := []xid.ID{}

	err := sqlutil.WrapTx(ctx, a.sql, func(tx *sqlx.Tx) error {
		q, args := a.builder.Select("id").
			From("organization_members").
			Where(sq.Eq{
				"fk_organization_id": organizationID,
				"fk_user_id":         userID,
			}).
			MustSql()

		var memberID string

		if err := sqlx.GetContext(ctx, tx, &memberID, q, args...); err != nil {
			return err
		}

		// replacing a document's rules locks its row too. So no rules
		// change can add or drop a maintainer while this decides.
		q, args = a.builder.Select("id").
			From("documents").
			Where(sq.Eq{"fk_organization_id": organizationID}).
			Where(sq.Or{
				a.builder.Select("fk_document_id").
					From("document_member_grants").
					Where(sq.Eq{
						"fk_member_id": memberID,
						"maintainer":   true,
					}).
					Prefix("id IN (").
					Suffix(")"),
				a.builder.Select("document_group_grants.fk_document_id").
					From("document_group_grants").
					Join("access_group_members ON access_group_members.fk_group_id = document_group_grants.fk_group_id").
					Where(sq.Eq{
						"access_group_members.fk_member_id": memberID,
						"document_group_grants.maintainer":  true,
					}).
					Prefix("id IN (").
					Suffix(")"),
			}).
			OrderBy("id").
			Suffix("FOR UPDATE").
			MustSql()

		var maintained []xid.ID

		if err := sqlx.SelectContext(ctx, tx, &maintained, q, args...); err != nil {
			return err
		}

		q, args = a.builder.Delete("document_member_grants").
			Where(sq.Eq{"fk_member_id": memberID}).
			MustSql()

		if _, err := tx.ExecContext(ctx, q, args...); err != nil {
			return err
		}

		q, args = a.builder.Delete("access_group_members").
			Where(sq.Eq{"fk_member_id": memberID}).
			MustSql()

		if _, err := tx.ExecContext(ctx, q, args...); err != nil {
			return err
		}

		if len(maintained) == 0 {
			return nil
		}

		q, args = a.builder.Select("documents.id").
			From("documents").
			Where(sq.Eq{"documents.id": maintained}).
			Where(`NOT EXISTS (
				SELECT 1 FROM document_member_grants m
				WHERE m.fk_document_id = documents.id AND m.maintainer
			)`).
			Where(`NOT EXISTS (
				SELECT 1 FROM document_group_grants g
				JOIN access_group_members ON access_group_members.fk_group_id = g.fk_group_id
				WHERE g.fk_document_id = documents.id AND g.maintainer
			)`).
			OrderBy("documents.id").
			MustSql()

		return sqlx.SelectContext(ctx, tx, &orphaned, q, args...)
	})
	if err != nil {
		return nil, err
	}

	return orphaned, nil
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

// copyDocumentRules gives a document without rules the rules fromID owns.
// The source row lock keeps a rules change on it from landing between the
// copies.
func (a *agent) copyDocumentRules(ctx context.Context, tx *sqlx.Tx, fromID, documentID xid.ID, organizationID string) error {
	q, args := a.builder.Select("id").
		From("documents").
		Where(sq.Eq{"id": fromID}).
		Suffix("FOR SHARE").
		MustSql()

	if _, err := tx.ExecContext(ctx, q, args...); err != nil {
		return err
	}

	q, args = a.builder.Update("documents").
		Set("everyone_access", sq.Expr("source.everyone_access")).
		From("documents source").
		Where(sq.Eq{
			"documents.id":                 documentID,
			"documents.fk_organization_id": organizationID,
			"source.id":                    fromID,
			"source.fk_organization_id":    organizationID,
		}).
		MustSql()

	res, err := tx.ExecContext(ctx, q, args...)
	if err != nil {
		return err
	}

	// the grants below are copied only once both documents are known to
	// be in the organization.
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}

	if n == 0 {
		return errutil.ErrNotFound
	}

	q, args = a.builder.Insert("document_member_grants").
		Columns("fk_document_id", "fk_member_id", "role", "maintainer").
		Select(a.builder.Select().
			Column("?", documentID).
			Columns("fk_member_id", "role", "maintainer").
			From("document_member_grants").
			Where(sq.Eq{"fk_document_id": fromID})).
		MustSql()

	if _, err = tx.ExecContext(ctx, q, args...); err != nil {
		return err
	}

	q, args = a.builder.Insert("document_group_grants").
		Columns("fk_document_id", "fk_group_id", "role", "maintainer").
		Select(a.builder.Select().
			Column("?", documentID).
			Columns("fk_group_id", "role", "maintainer").
			From("document_group_grants").
			Where(sq.Eq{"fk_document_id": fromID})).
		MustSql()

	_, err = tx.ExecContext(ctx, q, args...)

	return err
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

// fetchDocumentGrantUserIDs retrieves the users the rules of a document
// name in grants that match the filter, directly or through a group, in
// the order they joined the organization. The filter columns are not
// qualified, so both grant tables must have them. Otherwise they would
// match organization_members, which has a role column too.
func (a *agent) fetchDocumentGrantUserIDs(ctx context.Context, documentID xid.ID, organizationID string, filter sq.Eq) ([]string, error) {
	source := a.builder.Select("id").
		From("ancestors").
		Where("everyone_access IS NOT NULL").
		Prefix("fk_document_id = (").
		Suffix(")")

	q, args := a.builder.Select("fk_user_id").
		Prefix(_rulesSourceCTE, documentID, organizationID, organizationID).
		From("organization_members").
		Where(sq.Eq{"fk_organization_id": organizationID}).
		Where(sq.Or{
			a.builder.Select("fk_member_id").
				From("document_member_grants").
				Where(source).
				Where(filter).
				Prefix("id IN (").
				Suffix(")"),
			a.builder.Select("access_group_members.fk_member_id").
				From("access_group_members").
				Join("document_group_grants ON document_group_grants.fk_group_id = access_group_members.fk_group_id").
				Where(source).
				Where(filter).
				Prefix("id IN (").
				Suffix(")"),
		}).
		OrderBy("created_at", "id").
		MustSql()

	userIDs := []string{}

	if err := sqlx.SelectContext(ctx, a.sql, &userIDs, q, args...); err != nil {
		return nil, err
	}

	return userIDs, nil
}
