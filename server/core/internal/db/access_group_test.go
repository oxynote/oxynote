package db

import (
	"context"
	"testing"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/guregu/null/v5"
	"github.com/jmoiron/sqlx"
	"github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/internal/access/group"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// prepAccessGroup stores a group in the organization holding the given
// users, who must already be members.
func prepAccessGroup(t *testing.T, db *DB, organizationID, name string, userIDs ...string) group.Group {
	t.Helper()

	g, err := group.NewGroup(group.Input{Name: name}, organizationID)
	require.NoError(t, err)

	g.CreatedAt = g.CreatedAt.Truncate(time.Microsecond)
	g.UpdatedAt = g.CreatedAt

	if len(userIDs) > 0 {
		g.UserIDs = userIDs
	}

	require.NoError(t, db.InsertAccessGroup(t.Context(), g))

	for _, userID := range userIDs {
		q, args := db.builder.Insert("access_group_members").
			Columns("fk_group_id", "fk_member_id").
			Select(
				db.builder.Select().
					Column("?", g.ID).
					Column("id").
					From("organization_members").
					Where(sq.Eq{
						"fk_organization_id": organizationID,
						"fk_user_id":         userID,
					}),
			).
			MustSql()

		_, err = db.sql.Exec(q, args...)
		require.NoError(t, err)
	}

	return g
}

// emptyAccessGroup removes every member of an access group, as members
// leaving the organization do.
func emptyAccessGroup(t *testing.T, db *DB, id xid.ID) {
	t.Helper()

	_, err := db.sql.Exec("DELETE FROM access_group_members WHERE fk_group_id = $1", id)
	require.NoError(t, err)
}

// prepAccessGroupOrganization stores an organization with the given number
// of members, in joining order.
func prepAccessGroupOrganization(t *testing.T, db *DB, members int) (string, []string) {
	t.Helper()

	org := prepOrganizations(t, db, 1)[0]
	users := prepUsers(t, db, members)
	prepOrganizationMembers(t, db, org, users)

	return org, users
}

func Test_agent_InsertAccessGroup(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		Group            group.Group
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			g, err := group.NewGroup(group.Input{Name: "Writers"}, org)
			require.NoError(t, err)

			return tcase{
				CancelledContext: true,
				Group:            g,
				Err:              assert.AnError,
			}
		},
		"Duplicate name": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			prepAccessGroup(t, db, org, "Writers")
			g, err := group.NewGroup(group.Input{Name: "Writers"}, org)
			require.NoError(t, err)

			return tcase{
				Group: g,
				Err:   group.ErrDuplicateGroupName,
			}
		},
		"Successful insertion": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			// another organization may use the same name.
			other, _ := prepAccessGroupOrganization(t, db, 0)
			prepAccessGroup(t, db, other, "Writers")

			g, err := group.NewGroup(group.Input{Name: "Writers"}, org)
			require.NoError(t, err)

			g.Image = null.StringFrom("http://test.com/image")
			g.CreatedAt = g.CreatedAt.Truncate(time.Microsecond)
			g.UpdatedAt = g.CreatedAt

			return tcase{
				Group: g,
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if c.CancelledContext {
				cancel()
			}

			err := db.InsertAccessGroup(ctx, c.Group)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			res, err := db.FetchAccessGroup(t.Context(), c.Group.ID, c.Group.OrganizationID)
			require.NoError(t, err)
			assert.Equal(t, c.Group, *res)
		})
	}
}

func Test_agent_FetchAccessGroup(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		ID               xid.ID
		OrganizationID   string
		Result           *group.Group
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			g := prepAccessGroup(t, db, org, "Writers")

			return tcase{
				CancelledContext: true,
				ID:               g.ID,
				OrganizationID:   org,
				Err:              assert.AnError,
			}
		},
		"Group of another organization": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			other, _ := prepAccessGroupOrganization(t, db, 0)
			g := prepAccessGroup(t, db, other, "Writers")

			return tcase{
				ID:             g.ID,
				OrganizationID: org,
				Err:            assert.AnError,
			}
		},
		"Successful fetch": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 3)
			g := prepAccessGroup(t, db, org, "Writers", users[2], users[0])
			g.UserIDs = []string{users[0], users[2]}

			return tcase{
				ID:             g.ID,
				OrganizationID: org,
				Result:         &g,
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if c.CancelledContext {
				cancel()
			}

			res, err := db.FetchAccessGroup(ctx, c.ID, c.OrganizationID)
			testutil.AssertEqualError(t, c.Err, err)
			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_agent_FetchAccessGroups(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		OrganizationID   string
		Result           []group.Group
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)

			return tcase{
				CancelledContext: true,
				OrganizationID:   org,
				Err:              assert.AnError,
			}
		},
		"Organization without groups": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)

			return tcase{
				OrganizationID: org,
				Result:         []group.Group{},
			}
		},
		"Successful fetch": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 3)
			other, otherUsers := prepAccessGroupOrganization(t, db, 1)
			writers := prepAccessGroup(t, db, org, "Writers", users[1], users[0])
			empty := prepAccessGroup(t, db, org, "Empty")
			admins := prepAccessGroup(t, db, org, "Admins", users[2])
			prepAccessGroup(t, db, other, "Other", otherUsers[0])

			writers.UserIDs = []string{users[0], users[1]}

			return tcase{
				OrganizationID: org,
				Result:         []group.Group{admins, empty, writers},
			}
		},
		// the membership cascades from the organization_members row.
		"Member removed from the organization": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			g := prepAccessGroup(t, db, org, "Writers", users[0], users[1])

			q, args := db.builder.Delete("organization_members").
				Where(sq.Eq{"fk_user_id": users[0]}).
				MustSql()

			_, err := db.sql.Exec(q, args...)
			require.NoError(t, err)

			g.UserIDs = []string{users[1]}

			return tcase{
				OrganizationID: org,
				Result:         []group.Group{g},
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if c.CancelledContext {
				cancel()
			}

			res, err := db.FetchAccessGroups(ctx, c.OrganizationID)
			testutil.AssertEqualError(t, c.Err, err)
			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_agent_UpdateAccessGroup(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		Group            group.Group
		Result           group.Group
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			g := prepAccessGroup(t, db, org, "Writers")
			upd := g
			upd.Name = "Editors"

			return tcase{
				CancelledContext: true,
				Group:            upd,
				Result:           g,
				Err:              assert.AnError,
			}
		},
		"Group of another organization": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			other, _ := prepAccessGroupOrganization(t, db, 0)
			g := prepAccessGroup(t, db, other, "Writers")
			upd := g
			upd.OrganizationID = org
			upd.Name = "Editors"

			return tcase{
				Group:  upd,
				Result: g,
				Err:    errutil.ErrNotFound,
			}
		},
		"Duplicate name": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			prepAccessGroup(t, db, org, "Editors")
			g := prepAccessGroup(t, db, org, "Writers")
			upd := g
			upd.Name = "Editors"

			return tcase{
				Group:  upd,
				Result: g,
				Err:    group.ErrDuplicateGroupName,
			}
		},
		"Successful update": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			g := prepAccessGroup(t, db, org, "Writers", users[0])
			upd := g
			upd.Name = "Editors"
			upd.UpdatedAt = g.UpdatedAt.Add(time.Hour)

			return tcase{
				Group:  upd,
				Result: upd,
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if c.CancelledContext {
				cancel()
			}

			err := db.UpdateAccessGroup(ctx, c.Group)
			testutil.AssertEqualError(t, c.Err, err)

			res, err := db.FetchAccessGroup(t.Context(), c.Result.ID, c.Result.OrganizationID)
			require.NoError(t, err)
			assert.Equal(t, c.Result, *res)
		})
	}
}

func Test_agent_UpdateAccessGroupImage(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		ID               xid.ID
		OrganizationID   string
		Result           group.Group
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			g := prepAccessGroup(t, db, org, "Writers")

			return tcase{
				CancelledContext: true,
				ID:               g.ID,
				OrganizationID:   org,
				Result:           g,
				Err:              assert.AnError,
			}
		},
		"Group of another organization": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			other, _ := prepAccessGroupOrganization(t, db, 0)
			g := prepAccessGroup(t, db, other, "Writers")

			return tcase{
				ID:             g.ID,
				OrganizationID: org,
				Result:         g,
				Err:            errutil.ErrNotFound,
			}
		},
		"Successful update": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			g := prepAccessGroup(t, db, org, "Writers", users[0])
			upd := g
			upd.Image = null.StringFrom("http://test.com/image")

			return tcase{
				ID:             g.ID,
				OrganizationID: org,
				Result:         upd,
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if c.CancelledContext {
				cancel()
			}

			err := db.UpdateAccessGroupImage(ctx, c.ID, c.OrganizationID, "http://test.com/image")
			testutil.AssertEqualError(t, c.Err, err)

			res, err := db.FetchAccessGroup(t.Context(), c.Result.ID, c.Result.OrganizationID)
			require.NoError(t, err)
			assert.Equal(t, c.Result, *res)
		})
	}
}

func Test_agent_FetchGroupGrantedDocumentIDs(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		GroupID          xid.ID
		OrganizationID   string
		Result           []xid.ID
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			g := prepAccessGroup(t, db, org, "Writers")

			return tcase{
				CancelledContext: true,
				GroupID:          g.ID,
				OrganizationID:   org,
				Err:              assert.AnError,
			}
		},
		"Group of another organization": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			other, users := prepAccessGroupOrganization(t, db, 1)
			g := prepAccessGroup(t, db, other, "Writers", users[0])
			doc := prepAccessChain(t, db, other, 1)[0]
			prepAccessRules(t, db, doc.ID, other, access.RoleViewer, groupGrant(g.ID, access.RoleAdmin, true))

			return tcase{
				GroupID:        g.ID,
				OrganizationID: org,
				Result:         []xid.ID{},
			}
		},
		"Group without grants": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			g := prepAccessGroup(t, db, org, "Writers", users[0])
			doc := prepAccessChain(t, db, org, 1)[0]
			prepAccessRules(t, db, doc.ID, org, access.RoleViewer, userGrant(users[0], access.RoleAdmin, true))

			return tcase{
				GroupID:        g.ID,
				OrganizationID: org,
				Result:         []xid.ID{},
			}
		},
		"Granted documents only": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			g := prepAccessGroup(t, db, org, "Writers", users[0])
			other := prepAccessGroup(t, db, org, "Readers", users[0])
			docs := prepDocuments(t, db, 4, func(_ int, d *document.Document) {
				d.OrganizationID = org
			})
			prepAccessRules(t, db, docs[0].ID, org, access.RoleViewer, groupGrant(g.ID, access.RoleAdmin, true))
			prepAccessRules(t, db, docs[1].ID, org, access.RoleViewer, userGrant(users[0], access.RoleAdmin, true), groupGrant(g.ID, access.RoleEditor, false))
			prepAccessRules(t, db, docs[2].ID, org, access.RoleViewer, userGrant(users[0], access.RoleAdmin, false), listedGrant(g.ID, access.RoleEditor, users[0]))
			prepAccessRules(t, db, docs[3].ID, org, access.RoleViewer, userGrant(users[0], access.RoleAdmin, true), groupGrant(other.ID, access.RoleViewer, false))

			return tcase{
				GroupID:        g.ID,
				OrganizationID: org,
				Result:         []xid.ID{docs[0].ID, docs[1].ID, docs[2].ID},
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if c.CancelledContext {
				cancel()
			}

			res, err := db.FetchGroupGrantedDocumentIDs(ctx, c.GroupID, c.OrganizationID)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_agent_fetchGroupGrantedDocumentIDs(t *testing.T) {
	t.Parallel()

	db := prepTempDB(t)
	org, users := prepAccessGroupOrganization(t, db, 1)
	g := prepAccessGroup(t, db, org, "Writers", users[0])
	doc := prepAccessChain(t, db, org, 1)[0]
	prepAccessRules(t, db, doc.ID, org, access.RoleViewer, groupGrant(g.ID, access.RoleAdmin, true))

	tx, err := db.sql.BeginTxx(t.Context(), nil)
	require.NoError(t, err)

	defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

	_, err = tx.Exec("DELETE FROM document_group_grants WHERE fk_group_id = $1", g.ID)
	require.NoError(t, err)

	// success - reads through the given queryer
	res, err := db.fetchGroupGrantedDocumentIDs(t.Context(), tx, g.ID, org)
	require.NoError(t, err)
	assert.Empty(t, res)

	res, err = db.fetchGroupGrantedDocumentIDs(t.Context(), db.sql, g.ID, org)
	require.NoError(t, err)
	assert.Equal(t, []xid.ID{doc.ID}, res)

	// error
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err = db.fetchGroupGrantedDocumentIDs(ctx, tx, g.ID, org)
	require.Error(t, err)
}

func Test_agent_ReplaceAccessGroupMembers(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		Group            group.Group
		OrganizationID   string
		UserIDs          []string
		Hold             func(*testing.T, *sqlx.Tx)
		Result           []string
		Err              error
		Check            func(*testing.T, *DB)
		// Recorded holds the data of the entry the replacement adds to
		// each document. Nil means it adds none.
		Recorded map[xid.ID]*activity.AccessChange
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			g := prepAccessGroup(t, db, org, "Writers", users[0])

			return tcase{
				CancelledContext: true,
				Group:            g,
				OrganizationID:   org,
				UserIDs:          []string{users[1]},
				Result:           []string{users[0]},
				Err:              assert.AnError,
			}
		},
		"Group of another organization": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			other, otherUsers := prepAccessGroupOrganization(t, db, 2)
			g := prepAccessGroup(t, db, other, "Writers", otherUsers[0])

			return tcase{
				Group:          g,
				OrganizationID: org,
				UserIDs:        []string{otherUsers[1]},
				Result:         []string{otherUsers[0]},
				Err:            errutil.ErrNotFound,
			}
		},
		// the replacement is one transaction, so the old members stay.
		"User outside the organization": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			_, outsiders := prepAccessGroupOrganization(t, db, 1)
			g := prepAccessGroup(t, db, org, "Writers", users[0])

			return tcase{
				Group:          g,
				OrganizationID: org,
				UserIDs:        []string{users[1], outsiders[0]},
				Result:         []string{users[0]},
				Err:            group.ErrUnknownMember,
			}
		},
		"Emptied group that is a document's only maintainer": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			g := prepAccessGroup(t, db, org, "Writers", users[1])
			doc := prepAccessChain(t, db, org, 1)[0]
			prepAccessRules(t, db, doc.ID, org, access.RoleViewer,
				userGrant(users[0], access.RoleAdmin, false),
				groupGrant(g.ID, access.RoleEditor, true),
			)

			return tcase{
				Group:          g,
				OrganizationID: org,
				Result:         []string{users[1]},
				Err:            group.ErrLastMaintainer,
			}
		},
		"Removed member who is a document's only listed maintainer": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			g := prepAccessGroup(t, db, org, "Writers", users[0], users[1])
			doc := prepAccessChain(t, db, org, 1)[0]
			prepAccessRules(t, db, doc.ID, org, access.RoleViewer,
				userGrant(users[0], access.RoleAdmin, false),
				listedGrant(g.ID, access.RoleEditor, users[1]),
			)

			return tcase{
				Group:          g,
				OrganizationID: org,
				UserIDs:        []string{users[0]},
				Result:         []string{users[0], users[1]},
				Err:            group.ErrLastMaintainer,
			}
		},
		"Removed listed maintainer beside another group's": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 3)
			g := prepAccessGroup(t, db, org, "Writers", users[0], users[1])
			other := prepAccessGroup(t, db, org, "Editors", users[2])
			doc := prepAccessChain(t, db, org, 1)[0]
			prepAccessRules(t, db, doc.ID, org, access.RoleViewer,
				userGrant(users[0], access.RoleAdmin, false),
				listedGrant(g.ID, access.RoleEditor, users[1]),
				listedGrant(other.ID, access.RoleEditor, users[2]),
			)

			return tcase{
				Group:          g,
				OrganizationID: org,
				UserIDs:        []string{users[0]},
				Result:         []string{users[0]},
				Recorded: map[xid.ID]*activity.AccessChange{
					doc.ID: {
						Added:   []activity.Grant{},
						Removed: []activity.Grant{},
						Changed: []activity.GrantChange{{
							From: recordedGrant(listedGrant(g.ID, access.RoleEditor, users[1]), "Writers"),
							To:   recordedGrant(groupGrant(g.ID, access.RoleEditor, false), "Writers"),
						}},
					},
				},
				Check: func(t *testing.T, db *DB) {
					res, err := db.FetchDocumentMaintainers(t.Context(), doc.ID, org)
					require.NoError(t, err)
					assert.Equal(t, []string{users[2]}, res)
				},
			}
		},
		"Maintainer group that keeps a member": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			g := prepAccessGroup(t, db, org, "Writers", users[0], users[1])
			doc := prepAccessChain(t, db, org, 1)[0]
			prepAccessRules(t, db, doc.ID, org, access.RoleViewer, groupGrant(g.ID, access.RoleAdmin, true))

			return tcase{
				Group:          g,
				OrganizationID: org,
				UserIDs:        []string{users[1]},
				Result:         []string{users[1]},
				Recorded:       map[xid.ID]*activity.AccessChange{doc.ID: nil},
			}
		},
		"Emptied group that is a document's only admin": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			g := prepAccessGroup(t, db, org, "Writers", users[1])
			doc := prepAccessChain(t, db, org, 1)[0]
			prepAccessRules(t, db, doc.ID, org, access.RoleViewer,
				userGrant(users[0], access.RoleEditor, true),
				groupGrant(g.ID, access.RoleAdmin, false),
			)

			return tcase{
				Group:          g,
				OrganizationID: org,
				Result:         []string{users[1]},
				Err:            group.ErrLastAdmin,
			}
		},
		"Emptied group that is a document's only admin and maintainer": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			g := prepAccessGroup(t, db, org, "Writers", users[0])
			doc := prepAccessChain(t, db, org, 1)[0]
			prepAccessRules(t, db, doc.ID, org, access.RoleViewer,
				groupGrant(g.ID, access.RoleAdmin, true),
			)

			return tcase{
				Group:          g,
				OrganizationID: org,
				Result:         []string{users[0]},
				Err:            group.ErrLastAdmin,
			}
		},
		"Emptied admin group beside an empty one": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			g := prepAccessGroup(t, db, org, "Writers", users[0])
			empty := prepAccessGroup(t, db, org, "Empty", users[1])
			doc := prepAccessChain(t, db, org, 1)[0]
			prepAccessRules(t, db, doc.ID, org, access.RoleViewer,
				userGrant(users[0], access.RoleEditor, true),
				groupGrant(g.ID, access.RoleAdmin, false),
				groupGrant(empty.ID, access.RoleAdmin, false),
			)
			emptyAccessGroup(t, db, empty.ID)

			return tcase{
				Group:          g,
				OrganizationID: org,
				Result:         []string{users[0]},
				Err:            group.ErrLastAdmin,
			}
		},
		"Emptied maintainer group beside an empty one": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			g := prepAccessGroup(t, db, org, "Writers", users[0])
			empty := prepAccessGroup(t, db, org, "Empty", users[1])
			doc := prepAccessChain(t, db, org, 1)[0]
			prepAccessRules(t, db, doc.ID, org, access.RoleViewer,
				userGrant(users[0], access.RoleAdmin, false),
				groupGrant(g.ID, access.RoleEditor, true),
				groupGrant(empty.ID, access.RoleEditor, true),
			)
			emptyAccessGroup(t, db, empty.ID)

			return tcase{
				Group:          g,
				OrganizationID: org,
				Result:         []string{users[0]},
				Err:            group.ErrLastMaintainer,
			}
		},
		"Emptied group beside one with members": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			g := prepAccessGroup(t, db, org, "Writers", users[0])
			other := prepAccessGroup(t, db, org, "Admins", users[1])
			doc := prepAccessChain(t, db, org, 1)[0]
			prepAccessRules(t, db, doc.ID, org, access.RoleViewer,
				groupGrant(g.ID, access.RoleAdmin, true),
				groupGrant(other.ID, access.RoleAdmin, true),
			)

			return tcase{
				Group:          g,
				OrganizationID: org,
				Result:         []string{},
			}
		},
		"Emptied group beside a member": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			g := prepAccessGroup(t, db, org, "Writers", users[1])
			doc := prepAccessChain(t, db, org, 1)[0]
			prepAccessRules(t, db, doc.ID, org, access.RoleViewer,
				userGrant(users[0], access.RoleAdmin, true),
				groupGrant(g.ID, access.RoleAdmin, true),
			)

			return tcase{
				Group:          g,
				OrganizationID: org,
				Result:         []string{},
			}
		},
		"Listed maintainer leaves beside one who stays": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			g := prepAccessGroup(t, db, org, "Writers", users[0], users[1])
			doc := prepAccessChain(t, db, org, 1)[0]
			prepAccessRules(t, db, doc.ID, org, access.RoleViewer,
				userGrant(users[0], access.RoleAdmin, false),
				listedGrant(g.ID, access.RoleEditor, users[0], users[1]),
			)

			return tcase{
				Group:          g,
				OrganizationID: org,
				UserIDs:        []string{users[0]},
				Result:         []string{users[0]},
			}
		},
		"Group without members that is a document's only admin": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			g := prepAccessGroup(t, db, org, "Writers", users[0])
			doc := prepAccessChain(t, db, org, 1)[0]
			prepAccessRules(t, db, doc.ID, org, access.RoleViewer,
				userGrant(users[0], access.RoleEditor, true),
				groupGrant(g.ID, access.RoleAdmin, false),
			)
			emptyAccessGroup(t, db, g.ID)

			return tcase{
				Group:          g,
				OrganizationID: org,
				Result:         []string{},
				Err:            group.ErrLastAdmin,
			}
		},
		// the replacement waits for the group, then sees the new grant.
		"Group granted while held": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			g := prepAccessGroup(t, db, org, "Writers", users[1])
			doc := prepAccessChain(t, db, org, 1)[0]
			prepAccessRules(t, db, doc.ID, org, access.RoleViewer, userGrant(users[0], access.RoleAdmin, true))

			return tcase{
				Group:          g,
				OrganizationID: org,
				Hold:           holdGroupGranted(org, g.ID, doc.ID),
				Result:         []string{users[1]},
				Err:            group.ErrLastAdmin,
			}
		},
		"No users": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			g := prepAccessGroup(t, db, org, "Writers", users[0])

			return tcase{
				Group:          g,
				OrganizationID: org,
				Result:         []string{},
			}
		},
		"Successful replacement": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 3)
			g := prepAccessGroup(t, db, org, "Writers", users[0], users[1])
			doc := prepAccessChain(t, db, org, 1)[0]
			prepAccessRules(t, db, doc.ID, org, access.RoleViewer,
				userGrant(users[0], access.RoleAdmin, false),
				listedGrant(g.ID, access.RoleEditor, users[1]),
			)

			return tcase{
				Group:          g,
				OrganizationID: org,
				UserIDs:        []string{users[2], users[1]},
				Result:         []string{users[1], users[2]},
				Recorded:       map[xid.ID]*activity.AccessChange{doc.ID: nil},
				// a member who stays keeps being listed.
				Check: func(t *testing.T, db *DB) {
					res, err := db.FetchDocumentMaintainers(t.Context(), doc.ID, org)
					require.NoError(t, err)
					assert.Equal(t, []string{users[1]}, res)
				},
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if c.CancelledContext {
				cancel()
			}

			counts := map[xid.ID]int{}
			for id := range c.Recorded {
				counts[id] = len(fetchStoredEntries(t, db, c.OrganizationID, id, activity.CategoryAccess))
			}

			replace := func() error {
				return db.ReplaceAccessGroupMembers(ctx, document.SystemActor(), c.Group.ID, c.OrganizationID, c.UserIDs)
			}

			var err error

			if c.Hold != nil {
				err = runWhileHeld(t, db, c.Hold, replace)
			} else {
				err = replace()
			}

			testutil.AssertEqualError(t, c.Err, err)

			res, err := db.FetchAccessGroup(t.Context(), c.Group.ID, c.Group.OrganizationID)
			require.NoError(t, err)
			assert.Equal(t, c.Result, res.UserIDs)

			if c.Check != nil {
				c.Check(t, db)
			}

			for id, md := range c.Recorded {
				checkRecorded(t, db, c.OrganizationID, id, counts[id], activity.TypeAccessRulesChanged, md)
			}
		})
	}
}

func Test_agent_DeleteAccessGroup(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		Group            group.Group
		OrganizationID   string
		Hold             func(*testing.T, *sqlx.Tx)
		Remaining        []group.Group
		Err              error
		// Recorded holds the data of the entry the deletion adds to
		// each document. Nil means it adds none.
		Recorded map[xid.ID]*activity.AccessChange
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			g := prepAccessGroup(t, db, org, "Writers")

			return tcase{
				CancelledContext: true,
				Group:            g,
				OrganizationID:   org,
				Remaining:        []group.Group{g},
				Err:              assert.AnError,
			}
		},
		"Group of another organization": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			other, _ := prepAccessGroupOrganization(t, db, 0)
			g := prepAccessGroup(t, db, other, "Writers")

			return tcase{
				Group:          g,
				OrganizationID: org,
				Remaining:      []group.Group{g},
				Err:            errutil.ErrNotFound,
			}
		},
		"Only admin of a document": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			g := prepAccessGroup(t, db, org, "Writers", users[0])
			doc := prepAccessChain(t, db, org, 1)[0]
			prepAccessRules(t, db, doc.ID, org, access.RoleViewer,
				userGrant(users[0], access.RoleEditor, true),
				groupGrant(g.ID, access.RoleAdmin, false),
			)

			return tcase{
				Group:          g,
				OrganizationID: org,
				Remaining:      []group.Group{g},
				Err:            group.ErrLastAdmin,
			}
		},
		"Only listed maintainer of a document": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			g := prepAccessGroup(t, db, org, "Writers", users[0])
			doc := prepAccessChain(t, db, org, 1)[0]
			prepAccessRules(t, db, doc.ID, org, access.RoleViewer,
				userGrant(users[0], access.RoleAdmin, false),
				listedGrant(g.ID, access.RoleEditor, users[0]),
			)

			return tcase{
				Group:          g,
				OrganizationID: org,
				Remaining:      []group.Group{g},
				Err:            group.ErrLastMaintainer,
			}
		},
		"Only maintainer of a document": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			g := prepAccessGroup(t, db, org, "Writers", users[0])
			doc := prepAccessChain(t, db, org, 1)[0]
			prepAccessRules(t, db, doc.ID, org, access.RoleViewer,
				userGrant(users[0], access.RoleAdmin, false),
				groupGrant(g.ID, access.RoleEditor, true),
			)

			return tcase{
				Group:          g,
				OrganizationID: org,
				Remaining:      []group.Group{g},
				Err:            group.ErrLastMaintainer,
			}
		},
		// its last member left the organization, but the group is still the
		// only admin the document names.
		"Group without members that is a document's only admin": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			g := prepAccessGroup(t, db, org, "Writers", users[0])
			doc := prepAccessChain(t, db, org, 1)[0]
			prepAccessRules(t, db, doc.ID, org, access.RoleViewer,
				userGrant(users[0], access.RoleEditor, true),
				groupGrant(g.ID, access.RoleAdmin, false),
			)
			emptyAccessGroup(t, db, g.ID)

			g.UserIDs = []string{}

			return tcase{
				Group:          g,
				OrganizationID: org,
				Remaining:      []group.Group{g},
				Err:            group.ErrLastAdmin,
			}
		},
		// the deletion waits for the group, then sees the new grant.
		"Group granted while held": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			g := prepAccessGroup(t, db, org, "Writers", users[0])
			doc := prepAccessChain(t, db, org, 1)[0]
			prepAccessRules(t, db, doc.ID, org, access.RoleViewer, userGrant(users[0], access.RoleAdmin, true))

			return tcase{
				Group:          g,
				OrganizationID: org,
				Hold:           holdGroupGranted(org, g.ID, doc.ID),
				Remaining:      []group.Group{g},
				Err:            group.ErrLastAdmin,
			}
		},
		"Document deleted while held": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			g := prepAccessGroup(t, db, org, "Writers", users[0])
			doc := prepAccessChain(t, db, org, 1)[0]
			prepAccessRules(t, db, doc.ID, org, access.RoleViewer,
				userGrant(users[0], access.RoleAdmin, true),
				groupGrant(g.ID, access.RoleViewer, false),
			)

			return tcase{
				Group:          g,
				OrganizationID: org,
				Hold:           holdDocumentDeleted(org, doc.ID),
				Remaining:      []group.Group{},
			}
		},
		"Successful deletion": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			g := prepAccessGroup(t, db, org, "Writers", users[0])
			doc := prepAccessChain(t, db, org, 1)[0]
			prepAccessRules(t, db, doc.ID, org, access.RoleViewer,
				userGrant(users[0], access.RoleAdmin, true),
				groupGrant(g.ID, access.RoleEditor, false),
			)

			return tcase{
				Group:          g,
				OrganizationID: org,
				Remaining:      []group.Group{},
				// the entry names the group read before it is gone.
				Recorded: map[xid.ID]*activity.AccessChange{
					doc.ID: {
						Added:   []activity.Grant{},
						Removed: []activity.Grant{recordedGrant(groupGrant(g.ID, access.RoleEditor, false), "Writers")},
						Changed: []activity.GrantChange{},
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

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if c.CancelledContext {
				cancel()
			}

			counts := map[xid.ID]int{}
			for id := range c.Recorded {
				counts[id] = len(fetchStoredEntries(t, db, c.OrganizationID, id, activity.CategoryAccess))
			}

			del := func() error {
				return db.DeleteAccessGroup(ctx, document.SystemActor(), c.Group.ID, c.OrganizationID)
			}

			var err error

			if c.Hold != nil {
				err = runWhileHeld(t, db, c.Hold, del)
			} else {
				err = del()
			}

			testutil.AssertEqualError(t, c.Err, err)

			res, err := db.FetchAccessGroups(t.Context(), c.Group.OrganizationID)
			require.NoError(t, err)
			assert.Equal(t, c.Remaining, res)

			var members int

			require.NoError(t, db.sql.Get(&members, "SELECT COUNT(*) FROM access_group_members"))
			assert.Equal(t, len(c.Group.UserIDs)*len(c.Remaining), members)

			for id, md := range c.Recorded {
				checkRecorded(t, db, c.OrganizationID, id, counts[id], activity.TypeAccessRulesChanged, md)
			}
		})
	}
}

func Test_agent_checkAccessGroupExists(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		GroupID          xid.ID
		OrganizationID   string
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			g := prepAccessGroup(t, db, org, "Writers")

			return tcase{
				CancelledContext: true,
				GroupID:          g.ID,
				OrganizationID:   org,
				Err:              assert.AnError,
			}
		},
		"Group of another organization": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			other, _ := prepAccessGroupOrganization(t, db, 0)
			g := prepAccessGroup(t, db, other, "Writers")

			return tcase{
				GroupID:        g.ID,
				OrganizationID: org,
				Err:            errutil.ErrNotFound,
			}
		},
		"Group of the organization": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			g := prepAccessGroup(t, db, org, "Writers")

			return tcase{
				GroupID:        g.ID,
				OrganizationID: org,
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if c.CancelledContext {
				cancel()
			}

			tx, err := db.sql.BeginTxx(t.Context(), nil)
			require.NoError(t, err)

			defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

			err = db.checkAccessGroupExists(ctx, tx, c.GroupID, c.OrganizationID)
			testutil.AssertEqualError(t, c.Err, err)
		})
	}
}

func Test_agent_fetchGroupRules(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		GroupID          xid.ID
		OrganizationID   string
		Result           ownedRules
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			g := prepAccessGroup(t, db, org, "Writers")

			return tcase{
				CancelledContext: true,
				GroupID:          g.ID,
				OrganizationID:   org,
				Err:              assert.AnError,
			}
		},
		"Group without members counts as populated": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			g := prepAccessGroup(t, db, org, "Writers")
			other := prepAccessGroup(t, db, org, "Readers")

			return tcase{
				GroupID:        g.ID,
				OrganizationID: org,
				Result: ownedRules{
					rules: map[xid.ID]access.Rules{},
					groupNames: map[string]string{
						g.ID.String():     "Writers",
						other.ID.String(): "Readers",
					},
					populated: map[string]bool{g.ID.String(): true},
				},
			}
		},
		"Only documents that grant the group a role": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			g := prepAccessGroup(t, db, org, "Writers", users[0])
			docs := prepDocuments(t, db, 2, func(_ int, d *document.Document) {
				d.OrganizationID = org
			})
			grants := []access.Grant{
				userGrant(users[0], access.RoleAdmin, true),
				groupGrant(g.ID, access.RoleEditor, false),
			}
			prepAccessRules(t, db, docs[0].ID, org, access.RoleViewer, grants...)
			prepAccessRules(t, db, docs[1].ID, org, access.RoleViewer, grants[0])

			return tcase{
				GroupID:        g.ID,
				OrganizationID: org,
				Result: ownedRules{
					rules: map[xid.ID]access.Rules{
						docs[0].ID: {Everyone: access.RoleViewer, Grants: grants},
					},
					groupNames: map[string]string{g.ID.String(): "Writers"},
					populated:  map[string]bool{g.ID.String(): true},
				},
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if c.CancelledContext {
				cancel()
			}

			tx, err := db.sql.BeginTxx(t.Context(), nil)
			require.NoError(t, err)

			defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

			res, err := db.fetchGroupRules(ctx, tx, c.GroupID, c.OrganizationID)
			testutil.AssertEqualError(t, c.Err, err)
			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_agent_recordGroupChange(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		Grants           func(userID string, groupID xid.ID) []access.Grant
		// Query changes the group between the two reads.
		Query string
		Err   error
	}

	const (
		emptyGroup  = "DELETE FROM access_group_members WHERE fk_group_id = $1"
		deleteGroup = "DELETE FROM access_groups WHERE id = $1"
	)

	cc := map[string]tcase{
		"Cancelled context": {
			CancelledContext: true,
			Grants: func(userID string, groupID xid.ID) []access.Grant {
				return []access.Grant{userGrant(userID, access.RoleAdmin, true), groupGrant(groupID, access.RoleEditor, false)}
			},
			Query: deleteGroup,
			Err:   assert.AnError,
		},
		"Lost admin": {
			Grants: func(userID string, groupID xid.ID) []access.Grant {
				return []access.Grant{userGrant(userID, access.RoleEditor, true), groupGrant(groupID, access.RoleAdmin, false)}
			},
			Query: emptyGroup,
			Err:   group.ErrLastAdmin,
		},
		"Lost maintainer": {
			Grants: func(userID string, groupID xid.ID) []access.Grant {
				return []access.Grant{userGrant(userID, access.RoleAdmin, false), groupGrant(groupID, access.RoleEditor, true)}
			},
			Query: emptyGroup,
			Err:   group.ErrLastMaintainer,
		},
		"Lost admin and maintainer": {
			Grants: func(_ string, groupID xid.ID) []access.Grant {
				return []access.Grant{groupGrant(groupID, access.RoleAdmin, true)}
			},
			Query: emptyGroup,
			Err:   group.ErrLastAdmin,
		},
		"Successful change": {
			Grants: func(userID string, groupID xid.ID) []access.Grant {
				return []access.Grant{userGrant(userID, access.RoleAdmin, true), groupGrant(groupID, access.RoleEditor, false)}
			},
			Query: deleteGroup,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			org, users := prepAccessGroupOrganization(t, db, 1)
			g := prepAccessGroup(t, db, org, "Writers", users[0])
			doc := prepAccessChain(t, db, org, 1)[0]
			prepAccessRules(t, db, doc.ID, org, access.RoleViewer, c.Grants(users[0], g.ID)...)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			tx, err := db.sql.BeginTxx(t.Context(), nil)
			require.NoError(t, err)

			defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

			before, err := db.fetchGroupRules(t.Context(), tx, g.ID, org)
			require.NoError(t, err)

			_, err = tx.Exec(c.Query, g.ID)
			require.NoError(t, err)

			if c.CancelledContext {
				cancel()
			}

			err = db.recordGroupChange(ctx, tx, document.SystemActor(), org, before)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			require.NoError(t, tx.Commit())

			// the prepared rules wrote the first entry.
			checkRecorded(t, db, org, doc.ID, 1, activity.TypeAccessRulesChanged, &activity.AccessChange{
				Added:   []activity.Grant{},
				Removed: []activity.Grant{recordedGrant(groupGrant(g.ID, access.RoleEditor, false), "Writers")},
				Changed: []activity.GrantChange{},
			})
		})
	}
}

func Test_agent_fetchAccessGroupUserIDs(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		GroupIDs         []xid.ID
		Result           map[xid.ID][]string
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			g := prepAccessGroup(t, db, org, "Writers")

			return tcase{
				CancelledContext: true,
				GroupIDs:         []xid.ID{g.ID},
				Err:              assert.AnError,
			}
		},
		"No groups": func(_ *testing.T, _ *DB) tcase {
			return tcase{
				Result: map[xid.ID][]string{},
			}
		},
		"Successful fetch": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			writers := prepAccessGroup(t, db, org, "Writers", users[1], users[0])
			empty := prepAccessGroup(t, db, org, "Empty")
			prepAccessGroup(t, db, org, "Unasked", users[0])

			return tcase{
				GroupIDs: []xid.ID{writers.ID, empty.ID},
				Result: map[xid.ID][]string{
					writers.ID: {users[0], users[1]},
					empty.ID:   {},
				},
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if c.CancelledContext {
				cancel()
			}

			res, err := db.fetchAccessGroupUserIDs(ctx, c.GroupIDs...)
			testutil.AssertEqualError(t, c.Err, err)
			assert.Equal(t, c.Result, res)
		})
	}
}
