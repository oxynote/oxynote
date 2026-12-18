package db

import (
	"context"
	"database/sql"
	"testing"

	sq "github.com/Masterminds/squirrel"
	"github.com/jmoiron/sqlx"
	"github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	"github.com/oxynote/oxynote/server/core/pkg/sqlutil"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// prepResourceManagers makes the subjects the managers of a resource.
func prepResourceManagers(t *testing.T, db *DB, organizationID string, resource access.Resource, subjects ...access.Subject) {
	t.Helper()

	require.NoError(t, db.ReplaceResourceManagers(t.Context(), access.Managers{
		Resource: resource,
		Subjects: subjects,
	}, organizationID))
}

// emptyResourceManagers returns the managers of an organization that
// stored none.
func emptyResourceManagers() []access.Managers {
	return []access.Managers{
		{Resource: access.ResourceTags, Subjects: []access.Subject{}},
		{Resource: access.ResourceVariables, Subjects: []access.Subject{}},
		{Resource: access.ResourceDataSources, Subjects: []access.Subject{}},
	}
}

// userSubject returns the subject of a user.
func userSubject(userID string) access.Subject {
	return access.Subject{Type: access.SubjectUser, ID: userID}
}

// groupSubject returns the subject of an access group.
func groupSubject(groupID xid.ID) access.Subject {
	return access.Subject{Type: access.SubjectGroup, ID: groupID.String()}
}

func Test_agent_FetchResourceManagers(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		OrganizationID   string
		Result           []access.Managers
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
		"No managers": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)

			return tcase{
				OrganizationID: org,
				Result:         emptyResourceManagers(),
			}
		},
		"Managers of another organization": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			other, otherUsers := prepAccessGroupOrganization(t, db, 1)
			g := prepAccessGroup(t, db, other, "Writers")
			prepResourceManagers(t, db, other, access.ResourceTags,
				userSubject(otherUsers[0]),
				groupSubject(g.ID),
			)

			return tcase{
				OrganizationID: org,
				Result:         emptyResourceManagers(),
			}
		},
		"Group deleted": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			g := prepAccessGroup(t, db, org, "Writers")
			prepResourceManagers(t, db, org, access.ResourceTags,
				userSubject(users[0]),
				groupSubject(g.ID),
			)
			require.NoError(t, db.DeleteAccessGroup(t.Context(), activity.SystemActor(), g.ID, org))

			res := emptyResourceManagers()
			res[0].Subjects = []access.Subject{userSubject(users[0])}

			return tcase{
				OrganizationID: org,
				Result:         res,
			}
		},
		"Member removed from the organization": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			prepResourceManagers(t, db, org, access.ResourceTags,
				userSubject(users[0]),
				userSubject(users[1]),
			)

			q, args := db.builder.Delete("organization_members").
				Where(sq.Eq{"fk_user_id": users[1]}).
				MustSql()

			_, err := db.sql.Exec(q, args...)
			require.NoError(t, err)

			res := emptyResourceManagers()
			res[0].Subjects = []access.Subject{userSubject(users[0])}

			return tcase{
				OrganizationID: org,
				Result:         res,
			}
		},
		"Members by join order, then groups by name": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			writers := prepAccessGroup(t, db, org, "Writers")
			admins := prepAccessGroup(t, db, org, "Admins")
			prepResourceManagers(t, db, org, access.ResourceTags,
				groupSubject(writers.ID),
				userSubject(users[1]),
				groupSubject(admins.ID),
				userSubject(users[0]),
			)
			prepResourceManagers(t, db, org, access.ResourceDataSources,
				userSubject(users[1]),
			)

			res := emptyResourceManagers()
			res[0].Subjects = []access.Subject{
				userSubject(users[0]),
				userSubject(users[1]),
				groupSubject(admins.ID),
				groupSubject(writers.ID),
			}
			res[2].Subjects = []access.Subject{userSubject(users[1])}

			return tcase{
				OrganizationID: org,
				Result:         res,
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

			res, err := db.FetchResourceManagers(ctx, c.OrganizationID)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_agent_CanManageResource(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		OrganizationID   string
		UserID           string
		Result           bool
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			prepResourceManagers(t, db, org, access.ResourceTags, userSubject(users[0]))

			return tcase{
				CancelledContext: true,
				OrganizationID:   org,
				UserID:           users[0],
				Err:              assert.AnError,
			}
		},
		"Listed member": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			prepResourceManagers(t, db, org, access.ResourceTags, userSubject(users[0]))

			return tcase{
				OrganizationID: org,
				UserID:         users[0],
				Result:         true,
			}
		},
		"Member of a listed group": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			g := prepAccessGroup(t, db, org, "Writers", users[1])
			prepResourceManagers(t, db, org, access.ResourceTags, groupSubject(g.ID))

			return tcase{
				OrganizationID: org,
				UserID:         users[1],
				Result:         true,
			}
		},
		"Member outside the listed group": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			g := prepAccessGroup(t, db, org, "Writers", users[1])
			prepResourceManagers(t, db, org, access.ResourceTags, groupSubject(g.ID))

			return tcase{
				OrganizationID: org,
				UserID:         users[0],
			}
		},
		"Manager of another resource": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			g := prepAccessGroup(t, db, org, "Writers", users[0])
			prepResourceManagers(t, db, org, access.ResourceVariables,
				userSubject(users[0]),
				groupSubject(g.ID),
			)

			return tcase{
				OrganizationID: org,
				UserID:         users[0],
			}
		},
		"Manager in another organization": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			other := prepOrganizations(t, db, 1)[0]
			prepOrganizationMembers(t, db, other, users)
			prepResourceManagers(t, db, other, access.ResourceTags, userSubject(users[0]))

			return tcase{
				OrganizationID: org,
				UserID:         users[0],
			}
		},
		"User outside the organization": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)

			return tcase{
				OrganizationID: org,
				UserID:         prepUsers(t, db, 1)[0],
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

			res, err := db.CanManageResource(ctx, access.ResourceTags, c.UserID, c.OrganizationID)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_agent_ReplaceResourceManagers(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		Managers         access.Managers
		OrganizationID   string
		Result           []access.Managers
		Err              error
		Check            func(t *testing.T, db *DB)
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			prepResourceManagers(t, db, org, access.ResourceTags, userSubject(users[0]))

			res := emptyResourceManagers()
			res[0].Subjects = []access.Subject{userSubject(users[0])}

			return tcase{
				CancelledContext: true,
				Managers: access.Managers{
					Resource: access.ResourceTags,
					Subjects: []access.Subject{userSubject(users[1])},
				},
				OrganizationID: org,
				Result:         res,
				Err:            assert.AnError,
			}
		},
		"Missing organization": func(_ *testing.T, _ *DB) tcase {
			return tcase{
				Managers: access.Managers{
					Resource: access.ResourceTags,
					Subjects: []access.Subject{},
				},
				OrganizationID: "missing",
				Err:            sql.ErrNoRows,
			}
		},
		// the replacement is one transaction, so the old managers stay.
		"User outside the organization": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			_, outsiders := prepAccessGroupOrganization(t, db, 1)
			prepResourceManagers(t, db, org, access.ResourceTags, userSubject(users[0]))

			res := emptyResourceManagers()
			res[0].Subjects = []access.Subject{userSubject(users[0])}

			return tcase{
				Managers: access.Managers{
					Resource: access.ResourceTags,
					Subjects: []access.Subject{userSubject(users[1]), userSubject(outsiders[0])},
				},
				OrganizationID: org,
				Result:         res,
				Err:            access.ErrUnknownManager,
			}
		},
		"Group of another organization": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			other, _ := prepAccessGroupOrganization(t, db, 0)
			g := prepAccessGroup(t, db, other, "Writers")
			prepResourceManagers(t, db, org, access.ResourceTags, userSubject(users[0]))

			res := emptyResourceManagers()
			res[0].Subjects = []access.Subject{userSubject(users[0])}

			return tcase{
				Managers: access.Managers{
					Resource: access.ResourceTags,
					Subjects: []access.Subject{groupSubject(g.ID)},
				},
				OrganizationID: org,
				Result:         res,
				Err:            access.ErrUnknownManager,
			}
		},
		"Empty list": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			prepResourceManagers(t, db, org, access.ResourceTags, userSubject(users[0]))

			return tcase{
				Managers: access.Managers{
					Resource: access.ResourceTags,
					Subjects: []access.Subject{},
				},
				OrganizationID: org,
				Result:         emptyResourceManagers(),
			}
		},
		"Successful replacement": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			other, otherUsers := prepAccessGroupOrganization(t, db, 1)
			g := prepAccessGroup(t, db, org, "Writers")
			prepResourceManagers(t, db, org, access.ResourceTags, userSubject(users[0]))
			prepResourceManagers(t, db, org, access.ResourceVariables, userSubject(users[0]))
			prepResourceManagers(t, db, other, access.ResourceTags, userSubject(otherUsers[0]))

			res := emptyResourceManagers()
			res[0].Subjects = []access.Subject{userSubject(users[1]), groupSubject(g.ID)}
			res[1].Subjects = []access.Subject{userSubject(users[0])}

			return tcase{
				Managers: access.Managers{
					Resource: access.ResourceTags,
					Subjects: []access.Subject{groupSubject(g.ID), userSubject(users[1])},
				},
				OrganizationID: org,
				Result:         res,
				Check: func(t *testing.T, db *DB) {
					t.Helper()

					otherRes := emptyResourceManagers()
					otherRes[0].Subjects = []access.Subject{userSubject(otherUsers[0])}

					res, err := db.FetchResourceManagers(t.Context(), other)
					require.NoError(t, err)
					assert.Equal(t, otherRes, res)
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

			err := db.ReplaceResourceManagers(ctx, c.Managers, c.OrganizationID)
			testutil.AssertEqualError(t, c.Err, err)

			if c.Result != nil {
				res, err := db.FetchResourceManagers(t.Context(), c.OrganizationID)
				require.NoError(t, err)
				assert.Equal(t, c.Result, res)
			}

			if c.Check != nil {
				c.Check(t, db)
			}
		})
	}
}

func Test_agent_insertResourceManager(t *testing.T) {
	type tcase struct {
		Subject access.Subject
		Result  []access.Subject
		Err     error
	}

	cc := map[string]func(*testing.T, *DB, string) tcase{
		"Unknown subject type": func(_ *testing.T, _ *DB, _ string) tcase {
			return tcase{
				Subject: access.Subject{Type: "team", ID: "user-1"},
				Result:  []access.Subject{},
				Err:     access.ErrInvalidManager,
			}
		},
		"User outside the organization": func(t *testing.T, db *DB, _ string) tcase {
			_, outsiders := prepAccessGroupOrganization(t, db, 1)

			return tcase{
				Subject: userSubject(outsiders[0]),
				Result:  []access.Subject{},
				Err:     access.ErrUnknownManager,
			}
		},
		"Successful user insert": func(t *testing.T, db *DB, org string) tcase {
			users := prepUsers(t, db, 1)
			prepOrganizationMembers(t, db, org, users)

			return tcase{
				Subject: userSubject(users[0]),
				Result:  []access.Subject{userSubject(users[0])},
			}
		},
		"Successful group insert": func(t *testing.T, db *DB, org string) tcase {
			g := prepAccessGroup(t, db, org, "Writers")

			return tcase{
				Subject: groupSubject(g.ID),
				Result:  []access.Subject{groupSubject(g.ID)},
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			org, _ := prepAccessGroupOrganization(t, db, 0)
			c := cfn(t, db, org)

			err := sqlutil.WrapTx(t.Context(), db.sql, func(tx *sqlx.Tx) error {
				return db.insertResourceManager(t.Context(), tx, access.ResourceTags, org, c.Subject)
			})
			testutil.AssertEqualError(t, c.Err, err)

			res, err := db.FetchResourceManagers(t.Context(), org)
			require.NoError(t, err)
			assert.Equal(t, c.Result, res[0].Subjects)
		})
	}
}
