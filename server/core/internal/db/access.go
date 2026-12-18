package db

import (
	"context"
	"database/sql"
	"maps"
	"slices"

	sq "github.com/Masterminds/squirrel"
	"github.com/guregu/null/v5"
	"github.com/jmoiron/sqlx"
	"github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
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

// grantKey names a group grant by its document and its group.
type grantKey struct {
	documentID xid.ID
	groupID    string
}

// documentGrant is a grant with the document that owns it.
type documentGrant struct {
	DocumentID xid.ID       `db:"document_id"`
	Grant      access.Grant `db:"grant"`
}

// grantMaintainers maps group grants to the users they list as
// maintainers.
type grantMaintainers map[grantKey][]string

// of returns the users the group grant lists as maintainers.
func (gm grantMaintainers) of(documentID xid.ID, groupID string) []string {
	if ids, ok := gm[grantKey{documentID: documentID, groupID: groupID}]; ok {
		return ids
	}

	return []string{}
}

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

	grants, err := a.fetchDocumentGrants(ctx, a.sql, []xid.ID{sourceID}, organizationID)
	if err != nil {
		return access.Rules{}, err
	}

	return access.Rules{
		SourceDocumentID: sourceID,
		Everyone:         access.Role(everyone.String),
		Grants:           grants[sourceID],
	}, nil
}

// ownedRules holds the rules documents own, and the names of the
// organization's groups, read before a change can delete one.
type ownedRules struct {
	rules      map[xid.ID]access.Rules
	groupNames map[string]string
}

// lockOwnedRules locks documents in id order and retrieves the rules each
// one owns. A document that inherits its rules has empty ones, and one that
// is gone is left out.
func (a *agent) lockOwnedRules(ctx context.Context, tx *sqlx.Tx, ids []xid.ID, organizationID string) (ownedRules, error) {
	res := ownedRules{
		rules:      make(map[xid.ID]access.Rules, len(ids)),
		groupNames: map[string]string{},
	}

	q, args := a.builder.Select("id", "everyone_access").
		From("documents").
		Where(sq.Eq{
			"id":                 ids,
			"fk_organization_id": organizationID,
		}).
		OrderBy("id").
		Suffix("FOR NO KEY UPDATE").
		MustSql()

	var docs []struct {
		ID       xid.ID      `db:"id"`
		Everyone null.String `db:"everyone_access"`
	}

	if err := sqlx.SelectContext(ctx, tx, &docs, q, args...); err != nil {
		return ownedRules{}, err
	}

	grants, err := a.fetchDocumentGrants(ctx, tx, ids, organizationID)
	if err != nil {
		return ownedRules{}, err
	}

	for _, d := range docs {
		res.rules[d.ID] = access.Rules{
			Everyone: access.Role(d.Everyone.String),
			Grants:   grants[d.ID],
		}
	}

	q, args = a.builder.Select("id", "name").
		From("access_groups").
		Where(sq.Eq{"fk_organization_id": organizationID}).
		MustSql()

	var groups []struct {
		ID   string `db:"id"`
		Name string `db:"name"`
	}

	if err := sqlx.SelectContext(ctx, tx, &groups, q, args...); err != nil {
		return ownedRules{}, err
	}

	for _, g := range groups {
		res.groupNames[g.ID] = g.Name
	}

	return res, nil
}

// insertRulesChanges records an entry for each document whose own rules
// differ from before.
func (a *agent) insertRulesChanges(ctx context.Context, tx *sqlx.Tx, actor activity.Actor, organizationID string, before ownedRules) error {
	after, err := a.lockOwnedRules(ctx, tx, slices.Collect(maps.Keys(before.rules)), organizationID)
	if err != nil {
		return err
	}

	entries := []activity.Entry{}

	for id, rules := range after.rules {
		e, ok := activity.NewRulesChanged(actor, organizationID, id, before.rules[id], rules, before.groupNames)
		if ok {
			entries = append(entries, e)
		}
	}

	return a.insertDocumentActivityEntries(ctx, tx, entries...)
}

// fetchDocumentGrants retrieves the grants each document owns: members
// first, in the order they joined, then groups by name.
func (a *agent) fetchDocumentGrants(ctx context.Context, q sqlx.QueryerContext, documentIDs []xid.ID, organizationID string) (map[xid.ID][]access.Grant, error) {
	q1, args := a.builder.Select(
		`document_member_grants.fk_document_id AS "document_id"`,
		`'user' AS "grant.subject.type"`,
		`organization_members.fk_user_id AS "grant.subject.id"`,
		`document_member_grants.role AS "grant.role"`,
		`document_member_grants.maintainer AS "grant.maintainer"`,
	).
		From("document_member_grants").
		Join("organization_members ON organization_members.id = document_member_grants.fk_member_id").
		Where(sq.Eq{
			"document_member_grants.fk_document_id":   documentIDs,
			"organization_members.fk_organization_id": organizationID,
		}).
		OrderBy("organization_members.created_at", "organization_members.id").
		MustSql()

	var memberGrants []documentGrant

	if err := sqlx.SelectContext(ctx, q, &memberGrants, q1, args...); err != nil {
		return nil, err
	}

	q2, args := a.builder.Select(
		`document_group_grants.fk_document_id AS "document_id"`,
		`'group' AS "grant.subject.type"`,
		`document_group_grants.fk_group_id AS "grant.subject.id"`,
		`document_group_grants.role AS "grant.role"`,
		`document_group_grants.maintainer AS "grant.maintainer"`,
	).
		From("document_group_grants").
		Join("access_groups ON access_groups.id = document_group_grants.fk_group_id").
		Where(sq.Eq{
			"document_group_grants.fk_document_id": documentIDs,
			"access_groups.fk_organization_id":     organizationID,
		}).
		OrderBy("access_groups.name", "access_groups.id").
		MustSql()

	var groupGrants []documentGrant

	if err := sqlx.SelectContext(ctx, q, &groupGrants, q2, args...); err != nil {
		return nil, err
	}

	listed, err := a.fetchGrantMaintainers(ctx, q, sq.Eq{
		"document_group_grant_maintainers.fk_document_id": documentIDs,
		"organization_members.fk_organization_id":         organizationID,
	})
	if err != nil {
		return nil, err
	}

	res := make(map[xid.ID][]access.Grant, len(documentIDs))
	for _, id := range documentIDs {
		res[id] = []access.Grant{}
	}

	for _, g := range memberGrants {
		res[g.DocumentID] = append(res[g.DocumentID], g.Grant)
	}

	for _, g := range groupGrants {
		g.Grant.Options = access.GroupOptions{MaintainerIDs: listed.of(g.DocumentID, g.Grant.Subject.ID)}
		res[g.DocumentID] = append(res[g.DocumentID], g.Grant)
	}

	return res, nil
}

// FetchDocumentMaintainers retrieves the users who maintain a document,
// in the order they joined the organization. A maintainer group counts
// each of its members, and a group grant the users it lists.
func (a *agent) FetchDocumentMaintainers(ctx context.Context, documentID xid.ID, organizationID string) ([]string, error) {
	return a.fetchDocumentGrantUserIDs(ctx, documentID, organizationID, sq.Eq{"maintainer": true}, true)
}

// FetchDocumentAdmins retrieves the users who are admins of a document, in
// the order they joined the organization. An admin group counts each of
// its members.
func (a *agent) FetchDocumentAdmins(ctx context.Context, documentID xid.ID, organizationID string) ([]string, error) {
	return a.fetchDocumentGrantUserIDs(ctx, documentID, organizationID, sq.Eq{"role": access.RoleAdmin}, false)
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

// FetchSubtreeAccess retrieves who created a document and each document
// below it, and the rules they follow: those of the document, and those
// of every document below it that owns rules.
func (a *agent) FetchSubtreeAccess(ctx context.Context, id xid.ID, organizationID string) (access.Subtree, error) {
	const q = `
		WITH RECURSIVE subtree AS (
			SELECT id, fk_created_by, everyone_access
			FROM documents
			WHERE id = $1 AND fk_organization_id = $2
			UNION ALL
			SELECT d.id, d.fk_created_by, d.everyone_access
			FROM documents d
			JOIN subtree s ON d.fk_parent_id = s.id
			WHERE d.fk_organization_id = $2
		)
		SELECT id, fk_created_by, everyone_access IS NOT NULL FROM subtree`

	rows, err := a.sql.QueryContext(ctx, q, id, organizationID)
	if err != nil {
		return access.Subtree{}, err
	}

	defer rows.Close() //nolint:errcheck // rows.Err reports what went wrong

	var (
		res       access.Subtree
		sourceIDs []xid.ID
	)

	for rows.Next() {
		var (
			docID     xid.ID
			createdBy null.String
			ownsRules bool
		)

		if err = rows.Scan(&docID, &createdBy, &ownsRules); err != nil {
			// NOCOV: the select lists the columns in this order.
			return access.Subtree{}, err
		}

		res.CreatorIDs = append(res.CreatorIDs, createdBy)

		if docID == id || ownsRules {
			sourceIDs = append(sourceIDs, docID)
		}
	}

	if err = rows.Err(); err != nil {
		// NOCOV: a test cannot break the connection between two rows.
		return access.Subtree{}, err
	}

	if len(res.CreatorIDs) == 0 {
		return access.Subtree{}, sql.ErrNoRows
	}

	for _, sourceID := range sourceIDs {
		var rules access.Rules

		rules, err = a.FetchDocumentRules(ctx, sourceID, organizationID)
		if err != nil {
			// NOCOV: the walk has just read these documents, so only a
			// concurrent change or a lost connection fails here.
			return access.Subtree{}, err
		}

		res.Rules = append(res.Rules, rules)
	}

	return res, nil
}

// FetchInheritingDocumentIDs retrieves the IDs of a document and of every
// document below it that follows the same rules, so it stops at each
// document that owns rules.
func (a *agent) FetchInheritingDocumentIDs(ctx context.Context, id xid.ID, organizationID string) ([]xid.ID, error) {
	const q = `
		WITH RECURSIVE inheriting AS (
			SELECT id
			FROM documents
			WHERE id = $1 AND fk_organization_id = $2
			UNION ALL
			SELECT d.id
			FROM documents d
			JOIN inheriting i ON d.fk_parent_id = i.id
			WHERE d.fk_organization_id = $2 AND d.everyone_access IS NULL
		)
		SELECT id FROM inheriting`

	ids := []xid.ID{}

	if err := sqlx.SelectContext(ctx, a.sql, &ids, q, id, organizationID); err != nil {
		return nil, err
	}

	return ids, nil
}

// FetchAccessIndex retrieves the parent of every document in the
// organization and the rules of each one that owns them.
func (a *agent) FetchAccessIndex(ctx context.Context, organizationID string) (access.Index, error) {
	q, args := a.builder.Select("id", "fk_parent_id", "everyone_access").
		From("documents").
		Where(sq.Eq{"fk_organization_id": organizationID}).
		MustSql()

	rows, err := a.sql.QueryContext(ctx, q, args...)
	if err != nil {
		return access.Index{}, err
	}

	defer rows.Close() //nolint:errcheck // rows.Err reports what went wrong

	ix := access.Index{
		Parents: make(map[xid.ID]null.Value[xid.ID]),
		Rules:   make(map[xid.ID]access.Rules),
	}

	for rows.Next() {
		var (
			id       xid.ID
			parentID null.Value[xid.ID]
			everyone null.String
		)

		if err = rows.Scan(&id, &parentID, &everyone); err != nil {
			// NOCOV: the select lists the columns in this order.
			return access.Index{}, err
		}

		ix.Parents[id] = parentID

		if everyone.Valid {
			ix.Rules[id] = access.Rules{
				SourceDocumentID: id,
				Everyone:         access.Role(everyone.String),
				Grants:           []access.Grant{},
			}
		}
	}

	if err = rows.Err(); err != nil {
		// NOCOV: a test cannot break the connection between two rows.
		return access.Index{}, err
	}

	q1, args := a.builder.Select(
		"document_member_grants.fk_document_id",
		"organization_members.fk_user_id",
		"document_member_grants.role",
		"document_member_grants.maintainer",
	).
		From("document_member_grants").
		Join("organization_members ON organization_members.id = document_member_grants.fk_member_id").
		Where(sq.Eq{"organization_members.fk_organization_id": organizationID}).
		OrderBy("organization_members.created_at", "organization_members.id").
		MustSql()

	if err = a.appendIndexGrants(ctx, ix, access.SubjectUser, q1, args...); err != nil {
		return access.Index{}, err
	}

	q2, args := a.builder.Select(
		"document_group_grants.fk_document_id",
		"document_group_grants.fk_group_id",
		"document_group_grants.role",
		"document_group_grants.maintainer",
	).
		From("document_group_grants").
		Join("access_groups ON access_groups.id = document_group_grants.fk_group_id").
		Where(sq.Eq{"access_groups.fk_organization_id": organizationID}).
		OrderBy("access_groups.name", "access_groups.id").
		MustSql()

	if err = a.appendIndexGrants(ctx, ix, access.SubjectGroup, q2, args...); err != nil {
		return access.Index{}, err
	}

	listed, err := a.fetchGrantMaintainers(ctx, a.sql, sq.Eq{"organization_members.fk_organization_id": organizationID})
	if err != nil {
		return access.Index{}, err
	}

	for id, rules := range ix.Rules {
		for i, g := range rules.Grants {
			if g.Subject.Type == access.SubjectGroup {
				rules.Grants[i].Options = access.GroupOptions{MaintainerIDs: listed.of(id, g.Subject.ID)}
			}
		}
	}

	return ix, nil
}

// ReplaceDocumentRules gives a document the rules it owns, replacing the
// ones it had. Every grant must name a member or an access group of the
// organization. A group without members is no admin or maintainer.
func (a *agent) ReplaceDocumentRules(ctx context.Context, actor activity.Actor, rules access.Rules, organizationID string) error {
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

		// the lock keeps two replacements from mixing their grants.
		before, err := a.lockOwnedRules(ctx, tx, []xid.ID{rules.SourceDocumentID}, organizationID)
		if err != nil {
			return err
		}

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

		if err = a.checkGrantHolders(ctx, tx, rules, groupIDs); err != nil {
			return err
		}

		return a.insertRulesChanges(ctx, tx, actor, organizationID, before)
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
func (a *agent) ClearDocumentRules(ctx context.Context, actor activity.Actor, documentID xid.ID, organizationID string) error {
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

		before, err := a.lockOwnedRules(ctx, tx, []xid.ID{documentID}, organizationID)
		if err != nil {
			return err
		}

		q, args = a.builder.Update("documents").
			Set("everyone_access", nil).
			Where(sq.Eq{
				"id":                 documentID,
				"fk_organization_id": organizationID,
			}).
			MustSql()

		if _, err = tx.ExecContext(ctx, q, args...); err != nil {
			return err
		}

		if err = a.deleteDocumentGrants(ctx, tx, documentID); err != nil {
			return err
		}

		return a.insertRulesChanges(ctx, tx, actor, organizationID, before)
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
// members hold the admin or the maintainer grant of the rules. A group
// that lists maintainers has members. The given groups are the ones the
// rules grant.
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
		maintainer = maintainer || g.HasMaintainer()
	}

	if !admin {
		return access.ErrNoAdmin
	}

	if !maintainer {
		return access.ErrNoMaintainer
	}

	return nil
}

// DeleteMemberAccess deletes a member's grants and group memberships. It
// returns the documents the member maintained, and those this leaves
// without a maintainer or an admin.
func (a *agent) DeleteMemberAccess(ctx context.Context, actor activity.Actor, organizationID, userID string) (access.Departure, error) {
	var res access.Departure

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

		// the locks follow the order of a rules replacement: groups, then
		// documents.
		q, args = a.builder.Select("id").
			From("access_groups").
			Where(a.builder.Select("fk_group_id").
				From("access_group_members").
				Where(sq.Eq{"fk_member_id": memberID}).
				Prefix("id IN (").
				Suffix(")")).
			OrderBy("id").
			Suffix("FOR NO KEY UPDATE").
			MustSql()

		if _, err := tx.ExecContext(ctx, q, args...); err != nil {
			return err
		}

		granted, err := a.fetchMemberDocumentIDs(ctx, tx, memberID, organizationID, sq.Eq{}, true)
		if err != nil {
			return err
		}

		before, err := a.lockOwnedRules(ctx, tx, granted, organizationID)
		if err != nil {
			return err
		}

		res.MaintainedIDs, err = a.fetchMemberDocumentIDs(ctx, tx, memberID, organizationID, sq.Eq{"maintainer": true}, true)
		if err != nil {
			return err
		}

		administered, err := a.fetchMemberDocumentIDs(ctx, tx, memberID, organizationID, sq.Eq{"role": access.RoleAdmin}, false)
		if err != nil {
			return err
		}

		q, args = a.builder.Delete("document_member_grants").
			Where(sq.Eq{"fk_member_id": memberID}).
			MustSql()

		if _, err = tx.ExecContext(ctx, q, args...); err != nil {
			return err
		}

		q, args = a.builder.Delete("access_group_members").
			Where(sq.Eq{"fk_member_id": memberID}).
			MustSql()

		if _, err = tx.ExecContext(ctx, q, args...); err != nil {
			return err
		}

		// the member's listed rows go with their group memberships.
		res.NoMaintainerIDs, err = a.fetchUngrantedDocumentIDs(ctx, tx, res.MaintainedIDs, sq.Eq{"maintainer": true}, true)
		if err != nil {
			return err
		}

		res.NoAdminIDs, err = a.fetchUngrantedDocumentIDs(ctx, tx, administered, sq.Eq{"role": access.RoleAdmin}, false)
		if err != nil {
			return err
		}

		return a.insertRulesChanges(ctx, tx, actor, organizationID, before)
	})
	if err != nil {
		return access.Departure{}, err
	}

	return res, nil
}

// fetchMemberDocumentIDs retrieves the documents whose grants that match
// the filter name a member, directly or through a group. With listed, the
// documents whose group grants list the member as a maintainer count too.
// The filter columns are not qualified, so both grant tables must have
// them.
func (a *agent) fetchMemberDocumentIDs(ctx context.Context, tx *sqlx.Tx, memberID, organizationID string, filter sq.Sqlizer, listed bool) ([]xid.ID, error) {
	granted := sq.Or{
		a.builder.Select("fk_document_id").
			From("document_member_grants").
			Where(sq.Eq{"fk_member_id": memberID}).
			Where(filter).
			Prefix("id IN (").
			Suffix(")"),
		a.builder.Select("document_group_grants.fk_document_id").
			From("document_group_grants").
			Join("access_group_members ON access_group_members.fk_group_id = document_group_grants.fk_group_id").
			Where(sq.Eq{"access_group_members.fk_member_id": memberID}).
			Where(filter).
			Prefix("id IN (").
			Suffix(")"),
	}

	if listed {
		granted = append(granted, a.builder.Select("fk_document_id").
			From("document_group_grant_maintainers").
			Where(sq.Eq{"fk_member_id": memberID}).
			Prefix("id IN (").
			Suffix(")"))
	}

	q, args := a.builder.Select("id").
		From("documents").
		Where(sq.Eq{"fk_organization_id": organizationID}).
		Where(granted).
		OrderBy("id").
		MustSql()

	ids := []xid.ID{}

	if err := sqlx.SelectContext(ctx, tx, &ids, q, args...); err != nil {
		return nil, err
	}

	return ids, nil
}

// fetchUngrantedDocumentIDs retrieves the given documents that no grant
// matching the filter names a member through. A group grant counts only
// with members. With listed, a document whose group grants list a
// maintainer is left out too. The filter columns are not qualified, so
// both grant tables must have them.
func (a *agent) fetchUngrantedDocumentIDs(ctx context.Context, tx *sqlx.Tx, ids []xid.ID, filter sq.Eq, listed bool) ([]xid.ID, error) {
	res := []xid.ID{}

	if len(ids) == 0 {
		return res, nil
	}

	b := a.builder.Select("id").
		From("documents").
		Where(sq.Eq{"id": ids}).
		Where(a.builder.Select("1").
			From("document_member_grants").
			Where("document_member_grants.fk_document_id = documents.id").
			Where(filter).
			Prefix("NOT EXISTS (").
			Suffix(")")).
		Where(a.builder.Select("1").
			From("document_group_grants").
			Join("access_group_members ON access_group_members.fk_group_id = document_group_grants.fk_group_id").
			Where("document_group_grants.fk_document_id = documents.id").
			Where(filter).
			Prefix("NOT EXISTS (").
			Suffix(")")).
		OrderBy("id")

	if listed {
		b = b.Where(a.builder.Select("1").
			From("document_group_grant_maintainers").
			Where("document_group_grant_maintainers.fk_document_id = documents.id").
			Prefix("NOT EXISTS (").
			Suffix(")"))
	}

	q, args := b.MustSql()

	if err := sqlx.SelectContext(ctx, tx, &res, q, args...); err != nil {
		return nil, err
	}

	return res, nil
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

	o, ok := g.Options.(access.GroupOptions)
	if !ok || len(o.MaintainerIDs) == 0 {
		return nil
	}

	return a.insertGrantMaintainers(ctx, tx, documentID, g.Subject.ID, o.MaintainerIDs)
}

// insertGrantMaintainers stores the users a group grant lists as
// maintainers. A user outside the group inserts nothing and fails.
func (a *agent) insertGrantMaintainers(ctx context.Context, tx *sqlx.Tx, documentID xid.ID, groupID string, userIDs []string) error {
	q, args := a.builder.Insert("document_group_grant_maintainers").
		Columns("fk_document_id", "fk_group_id", "fk_member_id").
		Select(
			a.builder.Select().
				Column("?", documentID).
				Columns("access_group_members.fk_group_id", "access_group_members.fk_member_id").
				From("access_group_members").
				Join("organization_members ON organization_members.id = access_group_members.fk_member_id").
				Where(sq.Eq{
					"access_group_members.fk_group_id": groupID,
					"organization_members.fk_user_id":  userIDs,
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
		return access.ErrUnknownMaintainer
	}

	return nil
}

// copyDocumentRules gives a document without rules the rules fromID owns.
// The source row lock keeps a rules change on it from landing between the
// copies.
func (a *agent) copyDocumentRules(ctx context.Context, tx *sqlx.Tx, fromID, documentID xid.ID, organizationID string) error {
	q, args := a.builder.Select("id").
		From("documents").
		Where(sq.Eq{
			"id":                 fromID,
			"fk_organization_id": organizationID,
		}).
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

	if _, err = tx.ExecContext(ctx, q, args...); err != nil {
		return err
	}

	q, args = a.builder.Insert("document_group_grant_maintainers").
		Columns("fk_document_id", "fk_group_id", "fk_member_id").
		Select(a.builder.Select().
			Column("?", documentID).
			Columns("fk_group_id", "fk_member_id").
			From("document_group_grant_maintainers").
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

// appendIndexGrants adds the grants the query selects to the rules of
// their documents. The query selects the document id, the subject id, the
// role and the maintainer flag, in that order.
func (a *agent) appendIndexGrants(ctx context.Context, ix access.Index, subjectType access.SubjectType, q string, args ...any) error {
	rows, err := a.sql.QueryContext(ctx, q, args...)
	if err != nil {
		return err
	}

	defer rows.Close() //nolint:errcheck // rows.Err reports what went wrong

	for rows.Next() {
		var (
			documentID xid.ID
			g          access.Grant
		)

		g.Subject.Type = subjectType

		if err = rows.Scan(&documentID, &g.Subject.ID, &g.Role, &g.Maintainer); err != nil {
			return err
		}

		// a rules write between the index's selects can name a document
		// the first select saw without rules. The grant is dropped, and
		// the next read sees both.
		rules, ok := ix.Rules[documentID]
		if !ok {
			continue
		}

		rules.Grants = append(rules.Grants, g)
		ix.Rules[documentID] = rules
	}

	return rows.Err()
}

// fetchDocumentGrantUserIDs retrieves the users the rules of a document
// name in grants that match the filter, directly or through a group, in
// the order they joined the organization. With listed, the users group
// grants list as maintainers count too. The filter columns are not
// qualified, so both grant tables must have them. Otherwise they would
// match organization_members, which has a role column too.
func (a *agent) fetchDocumentGrantUserIDs(ctx context.Context, documentID xid.ID, organizationID string, filter sq.Eq, listed bool) ([]string, error) {
	source := a.builder.Select("id").
		From("ancestors").
		Where("everyone_access IS NOT NULL").
		Prefix("fk_document_id = (").
		Suffix(")")

	granted := sq.Or{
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
	}

	if listed {
		granted = append(granted, a.builder.Select("fk_member_id").
			From("document_group_grant_maintainers").
			Where(source).
			Prefix("id IN (").
			Suffix(")"))
	}

	q, args := a.builder.Select("fk_user_id").
		Prefix(_rulesSourceCTE, documentID, organizationID, organizationID).
		From("organization_members").
		Where(sq.Eq{"fk_organization_id": organizationID}).
		Where(granted).
		OrderBy("created_at", "id").
		MustSql()

	userIDs := []string{}

	if err := sqlx.SelectContext(ctx, a.sql, &userIDs, q, args...); err != nil {
		return nil, err
	}

	return userIDs, nil
}

// fetchGrantMaintainers retrieves the users group grants list as
// maintainers, in the order they joined the organization. The filter
// picks the rows.
func (a *agent) fetchGrantMaintainers(ctx context.Context, q sqlx.QueryerContext, filter sq.Eq) (grantMaintainers, error) {
	sqlq, args := a.builder.Select(
		`document_group_grant_maintainers.fk_document_id AS "document_id"`,
		`document_group_grant_maintainers.fk_group_id AS "group_id"`,
		`organization_members.fk_user_id AS "user_id"`,
	).
		From("document_group_grant_maintainers").
		Join("organization_members ON organization_members.id = document_group_grant_maintainers.fk_member_id").
		Where(filter).
		OrderBy("organization_members.created_at", "organization_members.id").
		MustSql()

	var rows []struct {
		DocumentID xid.ID `db:"document_id"`
		GroupID    string `db:"group_id"`
		UserID     string `db:"user_id"`
	}

	if err := sqlx.SelectContext(ctx, q, &rows, sqlq, args...); err != nil {
		return nil, err
	}

	res := make(grantMaintainers)

	for _, r := range rows {
		key := grantKey{documentID: r.DocumentID, groupID: r.GroupID}
		res[key] = append(res[key], r.UserID)
	}

	return res, nil
}
