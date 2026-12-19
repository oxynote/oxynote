package db

import (
	"context"
	"database/sql"
	"strconv"
	"testing"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/oxynote/oxynote/server/core/internal/org"
	"github.com/oxynote/oxynote/server/core/pkg/sqlutil"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/oxynote/oxynote/server/core/pkg/timeutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func prepOrganizations(t *testing.T, db *DB, count int) []string {
	t.Helper()

	res := make([]string, count)

	for i := range count {
		id := xid.New().String()

		res[i] = id

		// the slug embeds the random ID so repeated fixture calls
		// within one database never collide on the unique constraint.
		q, args := db.builder.Insert("organizations").Values(
			id,
			"Organization "+strconv.Itoa(i),
			"org-"+id,
			"",
			timeutil.Now().Truncate(time.Second),
			"",
		).MustSql()

		_, err := db.sql.Exec(q, args...)
		require.NoError(t, err)
	}

	return res
}

func prepOrganizationMembers(t *testing.T, db *DB, organizationID string, userIDs []string) {
	t.Helper()

	now := timeutil.Now().Truncate(time.Second)

	for i, userID := range userIDs {
		q, args := db.builder.Insert("organization_members").
			SetMap(map[string]any{
				"id":                 xid.New().String(),
				"fk_organization_id": organizationID,
				"fk_user_id":         userID,
				"role":               "member",
				// distinct timestamps keep the fetch order deterministic.
				"created_at": now.Add(time.Duration(i) * time.Second),
			}).MustSql()

		_, err := db.sql.Exec(q, args...)
		require.NoError(t, err)
	}
}

func Test_agent_FetchOrganizationMembers(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		OrganizationID   string
		Result           []string
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(_ *testing.T, _ *DB) tcase {
			return tcase{
				CancelledContext: true,
				OrganizationID:   "org-id",
				Err:              assert.AnError,
			}
		},
		"Organization without members": func(_ *testing.T, _ *DB) tcase {
			return tcase{
				OrganizationID: "non-existent-org-id",
			}
		},
		"Successful fetch": func(t *testing.T, db *DB) tcase {
			org := prepOrganizations(t, db, 1)[0]
			users := prepUsers(t, db, 3)
			prepOrganizationMembers(t, db, org, users)

			return tcase{
				OrganizationID: org,
				Result:         users,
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

			res, err := db.FetchOrganizationMembers(ctx, c.OrganizationID)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				assert.Nil(t, res)

				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_agent_FetchOrganizationOwners(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		OrganizationID   string
		Result           []string
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(_ *testing.T, _ *DB) tcase {
			return tcase{
				CancelledContext: true,
				OrganizationID:   "org-id",
				Err:              assert.AnError,
			}
		},
		"Organization without owners": func(t *testing.T, db *DB) tcase {
			org := prepOrganizations(t, db, 1)[0]
			prepOrganizationMembers(t, db, org, prepUsers(t, db, 2))

			return tcase{
				OrganizationID: org,
				Result:         []string{},
			}
		},
		"Successful fetch": func(t *testing.T, db *DB) tcase {
			org := prepOrganizations(t, db, 1)[0]
			users := prepUsers(t, db, 3)
			prepOrganizationMembers(t, db, org, users)
			prepOrganizationOwner(t, db, org, users[0])
			prepOrganizationOwner(t, db, org, users[2])

			// an owner of another organization is no owner here.
			other := prepOrganizations(t, db, 1)[0]
			prepOrganizationMembers(t, db, other, users[1:2])
			prepOrganizationOwner(t, db, other, users[1])

			return tcase{
				OrganizationID: org,
				Result:         []string{users[0], users[2]},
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

			res, err := db.FetchOrganizationOwners(ctx, c.OrganizationID)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_agent_CheckOrganizationMember(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		OrganizationID   string
		UserID           string
		Result           bool
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			org := prepOrganizations(t, db, 1)[0]
			users := prepUsers(t, db, 1)

			return tcase{
				CancelledContext: true,
				OrganizationID:   org,
				UserID:           users[0],
				Err:              assert.AnError,
			}
		},
		"User is not a member": func(t *testing.T, db *DB) tcase {
			org := prepOrganizations(t, db, 1)[0]
			users := prepUsers(t, db, 1)

			return tcase{
				OrganizationID: org,
				UserID:         users[0],
			}
		},
		"User is a member": func(t *testing.T, db *DB) tcase {
			org := prepOrganizations(t, db, 1)[0]
			users := prepUsers(t, db, 1)
			prepOrganizationMembers(t, db, org, users)

			return tcase{
				OrganizationID: org,
				UserID:         users[0],
				Result:         true,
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

			ok, err := db.CheckOrganizationMember(ctx, c.OrganizationID, c.UserID)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				assert.False(t, ok)

				return
			}

			assert.Equal(t, c.Result, ok)
		})
	}
}

func Test_agent_FetchOrganizationMemberRole(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		OrganizationID   string
		UserID           string
		Result           org.Role
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			organizationID := prepOrganizations(t, db, 1)[0]
			users := prepUsers(t, db, 1)
			prepOrganizationMembers(t, db, organizationID, users)

			return tcase{
				CancelledContext: true,
				OrganizationID:   organizationID,
				UserID:           users[0],
				Err:              assert.AnError,
			}
		},
		"User is not a member": func(t *testing.T, db *DB) tcase {
			organizationID := prepOrganizations(t, db, 1)[0]
			users := prepUsers(t, db, 1)

			return tcase{
				OrganizationID: organizationID,
				UserID:         users[0],
				Err:            sql.ErrNoRows,
			}
		},
		"User is a member of another organization": func(t *testing.T, db *DB) tcase {
			organizationIDs := prepOrganizations(t, db, 2)
			users := prepUsers(t, db, 1)
			prepOrganizationMembers(t, db, organizationIDs[1], users)

			return tcase{
				OrganizationID: organizationIDs[0],
				UserID:         users[0],
				Err:            sql.ErrNoRows,
			}
		},
		"Successful fetch": func(t *testing.T, db *DB) tcase {
			organizationID := prepOrganizations(t, db, 1)[0]
			users := prepUsers(t, db, 2)
			prepOrganizationMembers(t, db, organizationID, users)

			q, args := db.builder.Update("organization_members").
				Set("role", "owner").
				Where(sq.Eq{"fk_user_id": users[1]}).
				MustSql()

			_, err := db.sql.Exec(q, args...)
			require.NoError(t, err)

			return tcase{
				OrganizationID: organizationID,
				UserID:         users[1],
				Result:         org.RoleOwner,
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

			res, err := db.FetchOrganizationMemberRole(ctx, c.OrganizationID, c.UserID)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_agent_FetchOrganizationSlug(t *testing.T) {
	type tcase struct {
		OrganizationID string
		Result         string
		Err            error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Non-existent organization": func(_ *testing.T, _ *DB) tcase {
			return tcase{
				OrganizationID: "non-existent-org-id",
				Err:            sql.ErrNoRows,
			}
		},
		"Successful fetch": func(t *testing.T, db *DB) tcase {
			org := prepOrganizations(t, db, 1)[0]

			return tcase{
				OrganizationID: org,
				Result:         "org-" + org,
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			slug, err := db.FetchOrganizationSlug(t.Context(), c.OrganizationID)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				assert.Empty(t, slug)

				return
			}

			assert.Equal(t, c.Result, slug)
		})
	}
}

func Test_agent_UpdateOrganizationLogo(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		OrganizationID   string
		Logo             string
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			org := prepOrganizations(t, db, 1)[0]

			return tcase{
				CancelledContext: true,
				OrganizationID:   org,
				Logo:             "new-logo",
				Err:              assert.AnError,
			}
		},
		"Successful update": func(t *testing.T, db *DB) tcase {
			org := prepOrganizations(t, db, 1)[0]

			return tcase{
				OrganizationID: org,
				Logo:           "new-logo",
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

			err := db.UpdateOrganizationLogo(ctx, c.OrganizationID, c.Logo)
			testutil.RequireEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			var logo string

			q, args := db.builder.Select("logo").
				From("organizations").
				Where(sq.Eq{
					"id": c.OrganizationID,
				}).MustSql()

			err = db.sql.Get(&logo, q, args...)
			require.NoError(t, err)
			assert.Equal(t, c.Logo, logo)
		})
	}
}

func Test_agent_LockOrganization(t *testing.T) {
	t.Parallel()

	db := prepTempDB(t)
	orgID := prepOrganizations(t, db, 1)[0]

	testutil.AssertEqualError(t, sql.ErrNoRows, db.LockOrganization(t.Context(), "unknown"))

	tx, err := sqlutil.BeginTx[*Tx](t.Context(), db)
	require.NoError(t, err)

	defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

	require.NoError(t, tx.LockOrganization(t.Context(), orgID))

	// the lock outlives the call and ends with the transaction.
	const lock = "SELECT id FROM organizations WHERE id = $1 FOR NO KEY UPDATE NOWAIT"

	_, err = db.sql.Exec(lock, orgID)
	require.Error(t, err)

	require.NoError(t, tx.Rollback())

	_, err = db.sql.Exec(lock, orgID)
	assert.NoError(t, err)
}

func Test_agent_lockOrganization(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		OrganizationID   string
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			return tcase{
				CancelledContext: true,
				OrganizationID:   prepOrganizations(t, db, 1)[0],
				Err:              assert.AnError,
			}
		},
		"Unknown organization": func(*testing.T, *DB) tcase {
			return tcase{
				OrganizationID: "unknown",
				Err:            sql.ErrNoRows,
			}
		},
		"Successful lock": func(t *testing.T, db *DB) tcase {
			return tcase{
				OrganizationID: prepOrganizations(t, db, 1)[0],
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

			tx, err := db.sql.BeginTxx(t.Context(), nil)
			require.NoError(t, err)

			defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

			if c.CancelledContext {
				cancel()
			}

			err = db.lockOrganization(ctx, tx, c.OrganizationID)
			testutil.RequireEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			// a second change waits, and an insert of a row that
			// references the organization does not.
			_, err = db.sql.Exec("SELECT id FROM organizations WHERE id = $1 FOR NO KEY UPDATE NOWAIT", c.OrganizationID)
			assert.Error(t, err)

			_, err = db.sql.Exec("SELECT id FROM organizations WHERE id = $1 FOR KEY SHARE NOWAIT", c.OrganizationID)
			assert.NoError(t, err)
		})
	}
}

// prepOrganizationOwner makes a member own the organization.
func prepOrganizationOwner(t *testing.T, db *DB, organizationID, userID string) {
	t.Helper()

	q, args := db.builder.Update("organization_members").
		Set("role", org.RoleOwner).
		Where(sq.Eq{
			"fk_organization_id": organizationID,
			"fk_user_id":         userID,
		}).
		MustSql()

	_, err := db.sql.Exec(q, args...)
	require.NoError(t, err)
}
