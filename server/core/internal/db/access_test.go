package db

import (
	"context"
	"database/sql"
	"slices"
	"testing"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/guregu/null/v5"
	"github.com/jellydator/xync"
	"github.com/jmoiron/sqlx"
	"github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/sqlutil"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// prepAccessChain stores a chain of documents in the organization, each
// one the child of the one before.
func prepAccessChain(t *testing.T, db *DB, organizationID string, depth int) []*document.Document {
	t.Helper()

	var parentID xid.ID

	return prepDocuments(t, db, depth, func(i int, d *document.Document) {
		d.OrganizationID = organizationID

		if i > 0 {
			d.ParentID = null.ValueFrom(parentID)
		}

		parentID = d.ID
	})
}

// prepAccessTree stores documents in the organization, each under the
// document at its parent index, or at the top level for -1.
func prepAccessTree(t *testing.T, db *DB, organizationID string, parents ...int) []*document.Document {
	t.Helper()

	var docs []*document.Document

	return prepDocuments(t, db, len(parents), func(i int, d *document.Document) {
		d.OrganizationID = organizationID

		if parents[i] >= 0 {
			d.ParentID = null.ValueFrom(docs[parents[i]].ID)
		}

		docs = append(docs, d)
	})
}

// prepAccessRules gives a document its own rules.
func prepAccessRules(t *testing.T, db *DB, documentID xid.ID, organizationID string, everyone access.Role, grants ...access.Grant) {
	t.Helper()

	require.NoError(t, db.ReplaceDocumentRules(
		t.Context(),
		document.SystemActor(),
		access.Rules{
			SourceDocumentID: documentID,
			Everyone:         everyone,
			Grants:           grants,
		},
		organizationID,
	))
}

// fetchStoredEntries reads a document's entries of one category, oldest
// first.
func fetchStoredEntries(t *testing.T, db *DB, organizationID string, documentID xid.ID, category activity.Category) []activity.Entry {
	t.Helper()

	return selectStoredEntries(t, db, organizationID, sq.Eq{
		"fk_document_id": documentID,
		"category":       category,
	})
}

// checkRecorded checks the access entry a change added to a document that
// had n of them before. A nil ac means the change added none.
func checkRecorded(t *testing.T, db *DB, organizationID string, documentID xid.ID, n int, tp activity.Type, ac *activity.AccessChange) {
	t.Helper()

	entries := fetchStoredEntries(t, db, organizationID, documentID, activity.CategoryAccess)
	if ac == nil {
		assert.Len(t, entries, n)

		return
	}

	require.Len(t, entries, n+1)
	assert.Equal(t, tp, entries[n].Type)
	assert.Equal(t, document.SystemActor(), entries[n].Actor)
	assert.False(t, entries[n].Branch.Valid)
	assert.Equal(t, ac, entries[n].Data)
}

// recordedGrant returns the grant as an entry saves it. A user's grant has
// no name.
func recordedGrant(g access.Grant, name string) activity.Grant {
	rg := activity.Grant{
		Subject: activity.SubjectRef{
			Type: g.Subject.Type,
			ID:   g.Subject.ID,
			Name: null.NewString(name, name != ""),
		},
		Role:          g.Role,
		Maintainer:    g.Maintainer,
		MaintainerIDs: []string{},
	}

	if opts, ok := g.Options.(access.GroupOptions); ok {
		rg.MaintainerIDs = opts.MaintainerIDs
	}

	return rg
}

// runWhileHeld runs run while hold's changes sit in an open transaction,
// and commits them once run waits on a lock. The rest runs in between, while
// run still waits.
func runWhileHeld(t *testing.T, db *DB, hold func(*testing.T, *sqlx.Tx), run func() error, rest ...func(*testing.T, *sqlx.Tx)) error {
	t.Helper()

	// deferred first so it runs last: a failed step below rolls back
	// the held rows, and only then can run finish.
	supv := xync.NewSupervisor()
	defer supv.Wait()

	tx, err := db.sql.BeginTxx(t.Context(), nil)
	require.NoError(t, err)

	defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

	hold(t, tx)

	var runErr error

	supv.Go(func(context.Context) {
		runErr = run()
	})

	// nothing reports that run waits on a held row, so the test asks the
	// server until it does. Eventually runs this in its own goroutine, so
	// a failed probe is asserted after it returns.
	var probeErr error

	require.Eventually(t, func() bool {
		var waiting int

		probeErr = db.sql.GetContext(t.Context(), &waiting, `
			SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`)

		return probeErr != nil || waiting > 0
	}, 10*time.Second, 10*time.Millisecond)
	require.NoError(t, probeErr)

	for _, fn := range rest {
		fn(t, tx)
	}

	require.NoError(t, tx.Commit())
	supv.Wait()

	return runErr
}

// holdOrganization takes the lock every change of the tree, the rules and
// the groups takes first.
func holdOrganization(t *testing.T, tx *sqlx.Tx, organizationID string) {
	t.Helper()

	_, err := tx.Exec("SELECT id FROM organizations WHERE id = $1 FOR NO KEY UPDATE", organizationID)
	require.NoError(t, err)
}

// holdGroupEmptied removes every member of an access group the way a
// member replacement does.
func holdGroupEmptied(organizationID string, groupID xid.ID) func(*testing.T, *sqlx.Tx) {
	return func(t *testing.T, tx *sqlx.Tx) {
		t.Helper()

		holdOrganization(t, tx, organizationID)

		_, err := tx.Exec("DELETE FROM access_group_members WHERE fk_group_id = $1", groupID)
		require.NoError(t, err)
	}
}

// holdDocumentDeleted deletes a document.
func holdDocumentDeleted(organizationID string, documentID xid.ID) func(*testing.T, *sqlx.Tx) {
	return func(t *testing.T, tx *sqlx.Tx) {
		t.Helper()

		holdOrganization(t, tx, organizationID)

		_, err := tx.Exec("DELETE FROM documents WHERE id = $1", documentID)
		require.NoError(t, err)
	}
}

// holdGroupGranted makes an access group the only admin and maintainer
// of a document the way a rules replacement does.
func holdGroupGranted(organizationID string, groupID, documentID xid.ID) func(*testing.T, *sqlx.Tx) {
	return func(t *testing.T, tx *sqlx.Tx) {
		t.Helper()

		holdOrganization(t, tx, organizationID)

		_, err := tx.Exec("UPDATE documents SET everyone_access = 'viewer' WHERE id = $1", documentID)
		require.NoError(t, err)

		_, err = tx.Exec("DELETE FROM document_member_grants WHERE fk_document_id = $1", documentID)
		require.NoError(t, err)

		_, err = tx.Exec(`
			INSERT INTO document_group_grants (fk_document_id, fk_group_id, role, maintainer)
			VALUES ($1, $2, 'admin', TRUE)`, documentID, groupID)
		require.NoError(t, err)
	}
}

// userGrant returns a grant to one user.
func userGrant(userID string, role access.Role, maintainer bool) access.Grant {
	return access.Grant{
		Subject:    access.Subject{Type: access.SubjectUser, ID: userID},
		Role:       role,
		Maintainer: maintainer,
	}
}

// groupGrant returns a grant to one access group.
func groupGrant(groupID xid.ID, role access.Role, maintainer bool) access.Grant {
	return access.Grant{
		Subject:    access.Subject{Type: access.SubjectGroup, ID: groupID.String()},
		Role:       role,
		Maintainer: maintainer,
		Options:    access.GroupOptions{MaintainerIDs: []string{}},
	}
}

// listedGrant returns a grant to one access group that lists the given
// users as maintainers.
func listedGrant(groupID xid.ID, role access.Role, userIDs ...string) access.Grant {
	return access.Grant{
		Subject: access.Subject{Type: access.SubjectGroup, ID: groupID.String()},
		Role:    role,
		Options: access.GroupOptions{MaintainerIDs: userIDs},
	}
}

// countDocumentGrants returns how many grants of either kind the document
// holds.
func countDocumentGrants(t *testing.T, db *DB, documentID xid.ID) int {
	t.Helper()

	var n int

	require.NoError(t, db.sql.Get(&n, `
		SELECT
			(SELECT COUNT(*) FROM document_member_grants WHERE fk_document_id = $1) +
			(SELECT COUNT(*) FROM document_group_grants WHERE fk_document_id = $1)
	`, documentID))

	return n
}

// documentOrganization returns the organization a document belongs to.
func documentOrganization(t *testing.T, db *DB, documentID xid.ID) string {
	t.Helper()

	var org string

	require.NoError(t, db.sql.Get(&org, "SELECT fk_organization_id FROM documents WHERE id = $1", documentID))

	return org
}

func Test_grantMaintainers_of(t *testing.T) {
	t.Parallel()

	documentID := xid.New()
	gm := grantMaintainers{
		{documentID: documentID, groupID: "group-1"}: {"user-1", "user-2"},
	}

	cc := map[string]struct {
		DocumentID xid.ID
		GroupID    string
		Result     []string
	}{
		"Grant without listed users": {
			DocumentID: documentID,
			GroupID:    "group-2",
			Result:     []string{},
		},
		"Grant with listed users": {
			DocumentID: documentID,
			GroupID:    "group-1",
			Result:     []string{"user-1", "user-2"},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, gm.of(c.DocumentID, c.GroupID))
		})
	}
}

func Test_agent_FetchDocumentRules(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		DocumentID       xid.ID
		OrganizationID   string
		Result           access.Rules
		Err              error
		Check            func(*testing.T, *DB)
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			docs := prepAccessChain(t, db, org, 1)

			return tcase{
				CancelledContext: true,
				DocumentID:       docs[0].ID,
				OrganizationID:   org,
				Err:              assert.AnError,
			}
		},
		"Document of another organization": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			other, _ := prepAccessGroupOrganization(t, db, 0)
			docs := prepAccessChain(t, db, other, 1)

			return tcase{
				DocumentID:     docs[0].ID,
				OrganizationID: org,
				Err:            sql.ErrNoRows,
			}
		},
		"No rules in the chain": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			docs := prepAccessChain(t, db, org, 3)

			return tcase{
				DocumentID:     docs[2].ID,
				OrganizationID: org,
				Result: access.Rules{
					Everyone: access.RoleHidden,
					Grants:   []access.Grant{},
				},
			}
		},
		"Own rules in grant order": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			readers := prepAccessGroup(t, db, org, "Readers")
			admins := prepAccessGroup(t, db, org, "Admins", users[0], users[1])
			docs := prepAccessChain(t, db, org, 1)
			prepAccessRules(t, db, docs[0].ID, org, access.RoleHidden,
				groupGrant(readers.ID, access.RoleViewer, false),
				userGrant(users[1], access.RoleEditor, true),
				listedGrant(admins.ID, access.RoleAdmin, users[1], users[0]),
				userGrant(users[0], access.RoleViewer, false),
			)

			return tcase{
				DocumentID:     docs[0].ID,
				OrganizationID: org,
				Result: access.Rules{
					SourceDocumentID: docs[0].ID,
					Everyone:         access.RoleHidden,
					Grants: []access.Grant{
						userGrant(users[0], access.RoleViewer, false),
						userGrant(users[1], access.RoleEditor, true),
						listedGrant(admins.ID, access.RoleAdmin, users[0], users[1]),
						groupGrant(readers.ID, access.RoleViewer, false),
					},
				},
			}
		},
		"Nearest ancestor wins": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			docs := prepAccessChain(t, db, org, 4)
			prepAccessRules(t, db, docs[0].ID, org, access.RoleViewer, userGrant(users[0], access.RoleAdmin, true))
			prepAccessRules(t, db, docs[1].ID, org, access.RoleHidden, userGrant(users[1], access.RoleAdmin, true))

			return tcase{
				DocumentID:     docs[3].ID,
				OrganizationID: org,
				Result: access.Rules{
					SourceDocumentID: docs[1].ID,
					Everyone:         access.RoleHidden,
					Grants:           []access.Grant{userGrant(users[1], access.RoleAdmin, true)},
				},
			}
		},
		"Own rules beat an ancestor's": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			docs := prepAccessChain(t, db, org, 2)
			prepAccessRules(t, db, docs[0].ID, org, access.RoleViewer, userGrant(users[0], access.RoleAdmin, true))
			prepAccessRules(t, db, docs[1].ID, org, access.RoleEditor, userGrant(users[1], access.RoleAdmin, true))

			return tcase{
				DocumentID:     docs[1].ID,
				OrganizationID: org,
				Result: access.Rules{
					SourceDocumentID: docs[1].ID,
					Everyone:         access.RoleEditor,
					Grants:           []access.Grant{userGrant(users[1], access.RoleAdmin, true)},
				},
			}
		},
		"Grant of a removed member": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			docs := prepAccessChain(t, db, org, 1)
			prepAccessRules(t, db, docs[0].ID, org, access.RoleViewer,
				userGrant(users[0], access.RoleAdmin, true),
				userGrant(users[1], access.RoleEditor, true),
			)

			_, err := db.sql.Exec("DELETE FROM organization_members WHERE fk_user_id = $1", users[1])
			require.NoError(t, err)

			return tcase{
				DocumentID:     docs[0].ID,
				OrganizationID: org,
				Result: access.Rules{
					SourceDocumentID: docs[0].ID,
					Everyone:         access.RoleViewer,
					Grants:           []access.Grant{userGrant(users[0], access.RoleAdmin, true)},
				},
			}
		},
		"Grants of a deleted child": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			g := prepAccessGroup(t, db, org, "Writers")
			docs := prepAccessChain(t, db, org, 2)
			prepAccessRules(t, db, docs[0].ID, org, access.RoleViewer, userGrant(users[0], access.RoleAdmin, true))
			prepAccessRules(t, db, docs[1].ID, org, access.RoleHidden,
				userGrant(users[0], access.RoleAdmin, true),
				groupGrant(g.ID, access.RoleEditor, true),
			)

			_, err := db.DeleteDocument(t.Context(), docs[1].ID, org)
			require.NoError(t, err)

			return tcase{
				DocumentID:     docs[0].ID,
				OrganizationID: org,
				Result: access.Rules{
					SourceDocumentID: docs[0].ID,
					Everyone:         access.RoleViewer,
					Grants:           []access.Grant{userGrant(users[0], access.RoleAdmin, true)},
				},
				Check: func(t *testing.T, db *DB) {
					t.Helper()

					assert.Equal(t, 0, countDocumentGrants(t, db, docs[1].ID))
				},
			}
		},
		"Grant of a deleted group": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			g := prepAccessGroup(t, db, org, "Writers")
			docs := prepAccessChain(t, db, org, 1)
			prepAccessRules(t, db, docs[0].ID, org, access.RoleViewer,
				userGrant(users[0], access.RoleAdmin, true),
				groupGrant(g.ID, access.RoleEditor, true),
			)
			require.NoError(t, db.DeleteAccessGroup(t.Context(), document.SystemActor(), g.ID, org))

			return tcase{
				DocumentID:     docs[0].ID,
				OrganizationID: org,
				Result: access.Rules{
					SourceDocumentID: docs[0].ID,
					Everyone:         access.RoleViewer,
					Grants:           []access.Grant{userGrant(users[0], access.RoleAdmin, true)},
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

			res, err := db.FetchDocumentRules(ctx, c.DocumentID, c.OrganizationID)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)

			if c.Check != nil {
				c.Check(t, db)
			}
		})
	}
}

func Test_agent_FetchDocumentMaintainers(t *testing.T) {
	t.Parallel()

	db := prepTempDB(t)
	org, users := prepAccessGroupOrganization(t, db, 4)
	g := prepAccessGroup(t, db, org, "Writers", users[2])
	team := prepAccessGroup(t, db, org, "Team", users[0], users[3])
	docs := prepAccessChain(t, db, org, 2)
	prepAccessRules(t, db, docs[0].ID, org, access.RoleViewer,
		userGrant(users[0], access.RoleAdmin, false),
		userGrant(users[1], access.RoleEditor, true),
		groupGrant(g.ID, access.RoleEditor, true),
		listedGrant(team.ID, access.RoleEditor, users[3]),
	)

	res, err := db.FetchDocumentMaintainers(t.Context(), docs[1].ID, org)
	require.NoError(t, err)
	assert.Equal(t, []string{users[1], users[2], users[3]}, res)
}

func Test_agent_FetchDocumentAdmins(t *testing.T) {
	t.Parallel()

	db := prepTempDB(t)
	org, users := prepAccessGroupOrganization(t, db, 3)
	g := prepAccessGroup(t, db, org, "Admins", users[2])
	docs := prepAccessChain(t, db, org, 2)
	prepAccessRules(t, db, docs[0].ID, org, access.RoleViewer,
		userGrant(users[0], access.RoleAdmin, false),
		userGrant(users[1], access.RoleEditor, true),
		groupGrant(g.ID, access.RoleAdmin, false),
	)

	res, err := db.FetchDocumentAdmins(t.Context(), docs[1].ID, org)
	require.NoError(t, err)
	assert.Equal(t, []string{users[0], users[2]}, res)
}

func Test_agent_FetchUserAccessGroupIDs(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		UserID           string
		OrganizationID   string
		Result           []xid.ID
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)

			return tcase{
				CancelledContext: true,
				UserID:           users[0],
				OrganizationID:   org,
				Err:              assert.AnError,
			}
		},
		"No groups": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			prepAccessGroup(t, db, org, "Writers", users[1])

			return tcase{
				UserID:         users[0],
				OrganizationID: org,
				Result:         []xid.ID{},
			}
		},
		"Groups of the organization only": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			other := prepOrganizations(t, db, 1)[0]
			prepOrganizationMembers(t, db, other, users)
			prepAccessGroup(t, db, other, "Writers", users[0])
			a := prepAccessGroup(t, db, org, "Writers", users[0])
			b := prepAccessGroup(t, db, org, "Readers", users[0])
			prepAccessGroup(t, db, org, "Admins")

			ids := []xid.ID{a.ID, b.ID}
			slices.SortFunc(ids, func(x, y xid.ID) int {
				return x.Compare(y)
			})

			return tcase{
				UserID:         users[0],
				OrganizationID: org,
				Result:         ids,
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

			res, err := db.FetchUserAccessGroupIDs(ctx, c.UserID, c.OrganizationID)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_agent_FetchSubtreeAccess(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		OrganizationID   string
		ID               xid.ID
		Result           access.Subtree
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			docs := prepAccessChain(t, db, org, 1)

			return tcase{
				CancelledContext: true,
				OrganizationID:   org,
				ID:               docs[0].ID,
				Err:              assert.AnError,
			}
		},
		"Document of another organization": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			other, _ := prepAccessGroupOrganization(t, db, 0)
			docs := prepAccessChain(t, db, other, 1)

			return tcase{
				OrganizationID: org,
				ID:             docs[0].ID,
				Err:            sql.ErrNoRows,
			}
		},
		"Creators and the rules the subtree follows": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)

			// the subtree starts at the second document, which follows
			// the rules of the first.
			docs := prepAccessTree(t, db, org, -1, 0, 1, 2, 1)
			prepAccessRules(t, db, docs[0].ID, org, access.RoleEditor, userGrant(users[0], access.RoleAdmin, true))
			prepAccessRules(t, db, docs[3].ID, org, access.RoleHidden, userGrant(users[1], access.RoleAdmin, true))

			for i, userID := range []string{users[1], users[0], users[0], ""} {
				_, err := db.sql.Exec(
					"UPDATE documents SET fk_created_by = NULLIF($1, '') WHERE id = $2",
					userID,
					docs[i+1].ID,
				)
				require.NoError(t, err)
			}

			return tcase{
				OrganizationID: org,
				ID:             docs[1].ID,
				Result: access.Subtree{
					CreatorIDs: []null.String{
						null.StringFrom(users[0]),
						null.StringFrom(users[0]),
						null.StringFrom(users[1]),
						{},
					},
					Rules: []access.Rules{
						{
							SourceDocumentID: docs[0].ID,
							Everyone:         access.RoleEditor,
							Grants:           []access.Grant{userGrant(users[0], access.RoleAdmin, true)},
						},
						{
							SourceDocumentID: docs[3].ID,
							Everyone:         access.RoleHidden,
							Grants:           []access.Grant{userGrant(users[1], access.RoleAdmin, true)},
						},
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

			res, err := db.FetchSubtreeAccess(ctx, c.ID, c.OrganizationID)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			// the walk returns the documents in no set order.
			assert.ElementsMatch(t, c.Result.CreatorIDs, res.CreatorIDs)
			assert.ElementsMatch(t, c.Result.Rules, res.Rules)
		})
	}
}

func Test_agent_FetchInheritingDocumentIDs(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		OrganizationID   string
		ID               xid.ID
		Result           []xid.ID
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			docs := prepAccessChain(t, db, org, 1)

			return tcase{
				CancelledContext: true,
				OrganizationID:   org,
				ID:               docs[0].ID,
				Err:              assert.AnError,
			}
		},
		"Document of another organization": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			other, _ := prepAccessGroupOrganization(t, db, 0)
			docs := prepAccessChain(t, db, other, 1)

			return tcase{
				OrganizationID: org,
				ID:             docs[0].ID,
				Result:         []xid.ID{},
			}
		},
		"Stops at documents that own rules": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			docs := prepAccessTree(t, db, org, -1, 0, 1, 2, 0)
			prepAccessRules(t, db, docs[0].ID, org, access.RoleEditor, userGrant(users[0], access.RoleAdmin, true))
			prepAccessRules(t, db, docs[2].ID, org, access.RoleHidden, userGrant(users[0], access.RoleAdmin, true))

			return tcase{
				OrganizationID: org,
				ID:             docs[0].ID,
				Result:         []xid.ID{docs[0].ID, docs[1].ID, docs[4].ID},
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

			res, err := db.FetchInheritingDocumentIDs(ctx, c.ID, c.OrganizationID)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.ElementsMatch(t, c.Result, res)
		})
	}
}

func Test_agent_FetchAccessIndex(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		OrganizationID   string
		Result           access.Index
		Err              error
		Check            func(*testing.T, *DB, access.Index)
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
		"Organization without documents": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)

			return tcase{
				OrganizationID: org,
				Result: access.Index{
					Parents: map[xid.ID]null.Value[xid.ID]{},
					Rules:   map[xid.ID]access.Rules{},
				},
			}
		},
		"Successful fetch": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			readers := prepAccessGroup(t, db, org, "Readers", users[1])
			admins := prepAccessGroup(t, db, org, "Admins", users[0])
			docs := prepAccessChain(t, db, org, 3)
			prepAccessRules(t, db, docs[0].ID, org, access.RoleHidden,
				groupGrant(readers.ID, access.RoleViewer, false),
				userGrant(users[1], access.RoleEditor, true),
				listedGrant(admins.ID, access.RoleAdmin, users[0]),
				userGrant(users[0], access.RoleViewer, false),
			)
			prepAccessRules(t, db, docs[2].ID, org, access.RoleViewer, userGrant(users[0], access.RoleAdmin, true))

			// another organization's documents and grants stay out.
			other, otherUsers := prepAccessGroupOrganization(t, db, 1)
			otherTeam := prepAccessGroup(t, db, other, "Team", otherUsers[0])
			otherDoc := prepAccessChain(t, db, other, 1)[0]
			prepAccessRules(t, db, otherDoc.ID, other, access.RoleEditor, listedGrant(otherTeam.ID, access.RoleAdmin, otherUsers[0]))

			return tcase{
				OrganizationID: org,
				Result: access.Index{
					Parents: map[xid.ID]null.Value[xid.ID]{
						docs[0].ID: {},
						docs[1].ID: null.ValueFrom(docs[0].ID),
						docs[2].ID: null.ValueFrom(docs[1].ID),
					},
					Rules: map[xid.ID]access.Rules{
						docs[0].ID: {
							SourceDocumentID: docs[0].ID,
							Everyone:         access.RoleHidden,
							Grants: []access.Grant{
								userGrant(users[0], access.RoleViewer, false),
								userGrant(users[1], access.RoleEditor, true),
								listedGrant(admins.ID, access.RoleAdmin, users[0]),
								groupGrant(readers.ID, access.RoleViewer, false),
							},
						},
						docs[2].ID: {
							SourceDocumentID: docs[2].ID,
							Everyone:         access.RoleViewer,
							Grants:           []access.Grant{userGrant(users[0], access.RoleAdmin, true)},
						},
					},
				},
				// the index decides every role the way a single
				// document's rules do.
				Check: func(t *testing.T, db *DB, ix access.Index) {
					for _, userID := range users {
						groupIDs, err := db.FetchUserAccessGroupIDs(t.Context(), userID, org)
						require.NoError(t, err)

						caller := access.Caller{UserID: userID, GroupIDs: groupIDs}

						for _, d := range docs {
							rules, err := db.FetchDocumentRules(t.Context(), d.ID, org)
							require.NoError(t, err)
							assert.Equal(t, rules.RoleFor(caller), ix.RoleFor(d.ID, caller), userID)
						}
					}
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

			res, err := db.FetchAccessIndex(ctx, c.OrganizationID)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)

			if c.Check != nil {
				c.Check(t, db, res)
			}
		})
	}
}

func Test_agent_appendIndexGrants(t *testing.T) {
	const q = `
		SELECT document_member_grants.fk_document_id, organization_members.fk_user_id,
			document_member_grants.role, document_member_grants.maintainer
		FROM document_member_grants
		JOIN organization_members ON organization_members.id = document_member_grants.fk_member_id
		WHERE organization_members.fk_organization_id = $1
		ORDER BY organization_members.created_at, organization_members.id`

	type tcase struct {
		CancelledContext bool
		Index            access.Index
		Query            string
		OrganizationID   string
		Result           map[xid.ID]access.Rules
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)

			return tcase{
				CancelledContext: true,
				Index:            access.Index{Rules: map[xid.ID]access.Rules{}},
				Query:            q,
				OrganizationID:   org,
				Err:              assert.AnError,
			}
		},
		"Columns that do not scan": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			doc := prepAccessChain(t, db, org, 1)[0]
			prepAccessRules(t, db, doc.ID, org, access.RoleViewer, userGrant(users[0], access.RoleAdmin, true))

			return tcase{
				Index: access.Index{Rules: map[xid.ID]access.Rules{}},
				Query: `
					SELECT 'not an id', fk_user_id, role, maintainer
					FROM document_member_grants
					JOIN organization_members ON organization_members.id = document_member_grants.fk_member_id
					WHERE organization_members.fk_organization_id = $1`,
				OrganizationID: org,
				Err:            assert.AnError,
			}
		},
		"Grants appended in query order": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			doc := prepAccessChain(t, db, org, 1)[0]
			prepAccessRules(t, db, doc.ID, org, access.RoleViewer,
				userGrant(users[1], access.RoleEditor, false),
				userGrant(users[0], access.RoleAdmin, true),
			)

			return tcase{
				Index: access.Index{Rules: map[xid.ID]access.Rules{
					doc.ID: {SourceDocumentID: doc.ID, Grants: []access.Grant{}},
				}},
				Query:          q,
				OrganizationID: org,
				Result: map[xid.ID]access.Rules{
					doc.ID: {
						SourceDocumentID: doc.ID,
						Grants: []access.Grant{
							userGrant(users[0], access.RoleAdmin, true),
							userGrant(users[1], access.RoleEditor, false),
						},
					},
				},
			}
		},
		"Grant of a document the index saw without rules": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			doc := prepAccessChain(t, db, org, 1)[0]
			prepAccessRules(t, db, doc.ID, org, access.RoleViewer, userGrant(users[0], access.RoleAdmin, true))

			return tcase{
				Index:          access.Index{Rules: map[xid.ID]access.Rules{}},
				Query:          q,
				OrganizationID: org,
				Result:         map[xid.ID]access.Rules{},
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

			err := db.appendIndexGrants(ctx, c.Index, access.SubjectUser, c.Query, c.OrganizationID)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, c.Index.Rules)
		})
	}
}

func Test_agent_ReplaceDocumentRules(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		DocumentID       xid.ID
		OrganizationID   string
		Inp              access.RulesInput
		Hold             func(*testing.T, *sqlx.Tx)
		Result           access.Rules
		// Recorded is the data of the entry the replacement adds. Nil
		// means it adds none.
		Recorded *activity.AccessChange
		Err      error
	}

	// prepReplaced stores a document whose rules hold one admin, so a
	// failed replacement must leave them as they were.
	prepReplaced := func(t *testing.T, db *DB) (string, []string, *document.Document, access.Rules) {
		t.Helper()

		org, users := prepAccessGroupOrganization(t, db, 2)
		doc := prepAccessChain(t, db, org, 1)[0]
		prepAccessRules(t, db, doc.ID, org, access.RoleViewer, userGrant(users[0], access.RoleAdmin, true))

		return org, users, doc, access.Rules{
			SourceDocumentID: doc.ID,
			Everyone:         access.RoleViewer,
			Grants:           []access.Grant{userGrant(users[0], access.RoleAdmin, true)},
		}
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			org, users, doc, rules := prepReplaced(t, db)

			return tcase{
				CancelledContext: true,
				DocumentID:       doc.ID,
				OrganizationID:   org,
				Inp: access.RulesInput{
					Everyone: access.RoleHidden,
					Grants:   []access.Grant{userGrant(users[1], access.RoleAdmin, true)},
				},
				Result: rules,
				Err:    assert.AnError,
			}
		},
		"Document of another organization": func(t *testing.T, db *DB) tcase {
			_, _, doc, rules := prepReplaced(t, db)
			other, users := prepAccessGroupOrganization(t, db, 1)

			return tcase{
				DocumentID:     doc.ID,
				OrganizationID: other,
				Inp: access.RulesInput{
					Everyone: access.RoleHidden,
					Grants:   []access.Grant{userGrant(users[0], access.RoleAdmin, true)},
				},
				Result: rules,
				Err:    errutil.ErrNotFound,
			}
		},
		"User outside the organization": func(t *testing.T, db *DB) tcase {
			org, users, doc, rules := prepReplaced(t, db)
			outsider := prepUsers(t, db, 1)[0]

			return tcase{
				DocumentID:     doc.ID,
				OrganizationID: org,
				Inp: access.RulesInput{
					Everyone: access.RoleHidden,
					Grants: []access.Grant{
						userGrant(users[1], access.RoleAdmin, true),
						userGrant(outsider, access.RoleViewer, false),
					},
				},
				Result: rules,
				Err:    access.ErrUnknownSubject,
			}
		},
		"Group of another organization": func(t *testing.T, db *DB) tcase {
			org, users, doc, rules := prepReplaced(t, db)
			other, _ := prepAccessGroupOrganization(t, db, 0)
			g := prepAccessGroup(t, db, other, "Writers")

			return tcase{
				DocumentID:     doc.ID,
				OrganizationID: org,
				Inp: access.RulesInput{
					Everyone: access.RoleHidden,
					Grants: []access.Grant{
						userGrant(users[1], access.RoleAdmin, true),
						groupGrant(g.ID, access.RoleViewer, false),
					},
				},
				Result: rules,
				Err:    access.ErrUnknownSubject,
			}
		},
		"Listed maintainer outside the group": func(t *testing.T, db *DB) tcase {
			org, users, doc, rules := prepReplaced(t, db)
			g := prepAccessGroup(t, db, org, "Writers", users[0])

			return tcase{
				DocumentID:     doc.ID,
				OrganizationID: org,
				Inp: access.RulesInput{
					Everyone: access.RoleHidden,
					Grants: []access.Grant{
						userGrant(users[0], access.RoleAdmin, false),
						listedGrant(g.ID, access.RoleEditor, users[0], users[1]),
					},
				},
				Result: rules,
				Err:    access.ErrUnknownMaintainer,
			}
		},
		"Group viewer marked as maintainer": func(t *testing.T, db *DB) tcase {
			org, users, doc, rules := prepReplaced(t, db)
			g := prepAccessGroup(t, db, org, "Writers")

			return tcase{
				DocumentID:     doc.ID,
				OrganizationID: org,
				Inp: access.RulesInput{
					Everyone: access.RoleHidden,
					Grants: []access.Grant{
						userGrant(users[1], access.RoleAdmin, true),
						groupGrant(g.ID, access.RoleViewer, true),
					},
				},
				Result: rules,
				Err:    assert.AnError,
			}
		},
		"Viewer marked as maintainer": func(t *testing.T, db *DB) tcase {
			org, users, doc, rules := prepReplaced(t, db)

			return tcase{
				DocumentID:     doc.ID,
				OrganizationID: org,
				Inp: access.RulesInput{
					Everyone: access.RoleHidden,
					Grants:   []access.Grant{userGrant(users[1], access.RoleViewer, true)},
				},
				Result: rules,
				Err:    assert.AnError,
			}
		},
		"Group without members as the only admin": func(t *testing.T, db *DB) tcase {
			org, users, doc, rules := prepReplaced(t, db)
			g := prepAccessGroup(t, db, org, "Writers")

			return tcase{
				DocumentID:     doc.ID,
				OrganizationID: org,
				Inp: access.RulesInput{
					Everyone: access.RoleHidden,
					Grants: []access.Grant{
						groupGrant(g.ID, access.RoleAdmin, false),
						userGrant(users[1], access.RoleEditor, true),
					},
				},
				Result: rules,
				Err:    access.ErrNoAdmin,
			}
		},
		"Group without members as the only maintainer": func(t *testing.T, db *DB) tcase {
			org, users, doc, rules := prepReplaced(t, db)
			g := prepAccessGroup(t, db, org, "Writers")

			return tcase{
				DocumentID:     doc.ID,
				OrganizationID: org,
				Inp: access.RulesInput{
					Everyone: access.RoleHidden,
					Grants: []access.Grant{
						groupGrant(g.ID, access.RoleEditor, true),
						userGrant(users[1], access.RoleAdmin, false),
					},
				},
				Result: rules,
				Err:    access.ErrNoMaintainer,
			}
		},
		// the replacement waits for the group, then sees it empty.
		"Group emptied while held": func(t *testing.T, db *DB) tcase {
			org, users, doc, rules := prepReplaced(t, db)
			g := prepAccessGroup(t, db, org, "Writers", users[1])

			return tcase{
				DocumentID:     doc.ID,
				OrganizationID: org,
				Inp: access.RulesInput{
					Everyone: access.RoleHidden,
					Grants:   []access.Grant{groupGrant(g.ID, access.RoleAdmin, true)},
				},
				Hold:   holdGroupEmptied(org, g.ID),
				Result: rules,
				Err:    access.ErrNoAdmin,
			}
		},
		"Successful replacement": func(t *testing.T, db *DB) tcase {
			org, users, doc, _ := prepReplaced(t, db)
			g := prepAccessGroup(t, db, org, "Writers", users[0])
			team := prepAccessGroup(t, db, org, "Team", users[0], users[1])

			return tcase{
				DocumentID:     doc.ID,
				OrganizationID: org,
				Inp: access.RulesInput{
					Everyone: access.RoleHidden,
					Grants: []access.Grant{
						groupGrant(g.ID, access.RoleEditor, true),
						userGrant(users[1], access.RoleAdmin, false),
						listedGrant(team.ID, access.RoleEditor, users[1]),
					},
				},
				Result: access.Rules{
					SourceDocumentID: doc.ID,
					Everyone:         access.RoleHidden,
					Grants: []access.Grant{
						userGrant(users[1], access.RoleAdmin, false),
						listedGrant(team.ID, access.RoleEditor, users[1]),
						groupGrant(g.ID, access.RoleEditor, true),
					},
				},
				Recorded: &activity.AccessChange{
					Everyone: null.ValueFrom(activity.EveryoneChange{
						From: null.ValueFrom(access.RoleViewer),
						To:   null.ValueFrom(access.RoleHidden),
					}),
					Added: []activity.Grant{
						recordedGrant(userGrant(users[1], access.RoleAdmin, false), ""),
						recordedGrant(listedGrant(team.ID, access.RoleEditor, users[1]), "Team"),
						recordedGrant(groupGrant(g.ID, access.RoleEditor, true), "Writers"),
					},
					Removed: []activity.Grant{recordedGrant(userGrant(users[0], access.RoleAdmin, true), "")},
					Changed: []activity.GrantChange{},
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

			n := len(fetchStoredEntries(t, db, c.OrganizationID, c.DocumentID, activity.CategoryAccess))
			replace := func() error {
				return db.ReplaceDocumentRules(
					ctx,
					document.SystemActor(),
					access.Rules{
						SourceDocumentID: c.DocumentID,
						Everyone:         c.Inp.Everyone,
						Grants:           c.Inp.Grants,
					},
					c.OrganizationID,
				)
			}

			var err error

			if c.Hold != nil {
				err = runWhileHeld(t, db, c.Hold, replace)
			} else {
				err = replace()
			}

			testutil.AssertEqualError(t, c.Err, err)

			res, err := db.FetchDocumentRules(t.Context(), c.DocumentID, documentOrganization(t, db, c.DocumentID))
			require.NoError(t, err)
			assert.Equal(t, c.Result, res)
			checkRecorded(t, db, c.OrganizationID, c.DocumentID, n, activity.TypeAccessRulesChanged, c.Recorded)
		})
	}
}

func Test_agent_CreateDocumentRules(t *testing.T) {
	db := prepTempDB(t)
	org, users := prepAccessGroupOrganization(t, db, 1)
	doc := prepAccessChain(t, db, org, 1)[0]

	// error
	rules := access.Rules{
		SourceDocumentID: doc.ID,
		Everyone:         access.RoleHidden,
		Grants:           []access.Grant{userGrant("unknown", access.RoleAdmin, true)},
	}
	require.Error(t, db.CreateDocumentRules(t.Context(), rules, org))

	// success, without an activity entry.
	rules.Grants = []access.Grant{userGrant(users[0], access.RoleAdmin, true)}
	require.NoError(t, db.CreateDocumentRules(t.Context(), rules, org))

	res, err := db.FetchDocumentRules(t.Context(), doc.ID, org)
	require.NoError(t, err)
	assert.Equal(t, rules, res)
	assert.Empty(t, fetchStoredEntries(t, db, org, doc.ID, activity.CategoryAccess))
}

func Test_agent_CopyDocumentRules(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		FromID           xid.ID
		DocumentID       xid.ID
		OrganizationID   string
		Hold             func(*testing.T, *sqlx.Tx)
		Result           access.Rules
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			docs := prepAccessChain(t, db, org, 2)
			prepAccessRules(t, db, docs[0].ID, org, access.RoleHidden, userGrant(users[0], access.RoleAdmin, true))

			return tcase{
				CancelledContext: true,
				FromID:           docs[0].ID,
				DocumentID:       docs[1].ID,
				OrganizationID:   org,
				Err:              assert.AnError,
			}
		},
		"Source of another organization": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			other, users := prepAccessGroupOrganization(t, db, 1)
			source := prepAccessChain(t, db, other, 1)[0]
			prepAccessRules(t, db, source.ID, other, access.RoleHidden, userGrant(users[0], access.RoleAdmin, true))
			target := prepAccessChain(t, db, org, 1)[0]

			return tcase{
				FromID:         source.ID,
				DocumentID:     target.ID,
				OrganizationID: org,
				Err:            errutil.ErrNotFound,
			}
		},
		"Target of another organization": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			other, _ := prepAccessGroupOrganization(t, db, 0)
			source := prepAccessChain(t, db, org, 1)[0]
			prepAccessRules(t, db, source.ID, org, access.RoleHidden, userGrant(users[0], access.RoleAdmin, true))
			target := prepAccessChain(t, db, other, 1)[0]

			return tcase{
				FromID:         source.ID,
				DocumentID:     target.ID,
				OrganizationID: org,
				Err:            errutil.ErrNotFound,
			}
		},
		"Source that inherits": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			docs := prepAccessChain(t, db, org, 2)
			prepAccessRules(t, db, docs[0].ID, org, access.RoleHidden, userGrant(users[0], access.RoleAdmin, true))

			// the copy sits beside the source, so it inherits the same rules.
			dupl := prepDocuments(t, db, 1, func(_ int, d *document.Document) {
				d.OrganizationID = org
				d.ParentID = null.ValueFrom(docs[0].ID)
			})[0]

			return tcase{
				FromID:         docs[1].ID,
				DocumentID:     dupl.ID,
				OrganizationID: org,
				Result: access.Rules{
					SourceDocumentID: docs[0].ID,
					Everyone:         access.RoleHidden,
					Grants:           []access.Grant{userGrant(users[0], access.RoleAdmin, true)},
				},
			}
		},
		// the copy waits for the source, then takes its new rules whole.
		"Source rules replaced while held": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			docs := prepAccessChain(t, db, org, 2)
			prepAccessRules(t, db, docs[1].ID, org, access.RoleViewer, userGrant(users[0], access.RoleAdmin, true))
			dupl := prepDocuments(t, db, 1, func(_ int, d *document.Document) {
				d.OrganizationID = org
				d.ParentID = null.ValueFrom(docs[0].ID)
			})[0]

			return tcase{
				FromID:         docs[1].ID,
				DocumentID:     dupl.ID,
				OrganizationID: org,
				Hold: func(t *testing.T, tx *sqlx.Tx) {
					holdOrganization(t, tx, org)

					_, err := tx.Exec("UPDATE documents SET everyone_access = 'editor' WHERE id = $1", docs[1].ID)
					require.NoError(t, err)

					_, err = tx.Exec(`
						UPDATE document_member_grants SET fk_member_id = (
							SELECT id FROM organization_members WHERE fk_user_id = $2
						) WHERE fk_document_id = $1`, docs[1].ID, users[1])
					require.NoError(t, err)
				},
				Result: access.Rules{
					SourceDocumentID: dupl.ID,
					Everyone:         access.RoleEditor,
					Grants:           []access.Grant{userGrant(users[1], access.RoleAdmin, true)},
				},
			}
		},
		"Source with rules": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			g := prepAccessGroup(t, db, org, "Readers")
			team := prepAccessGroup(t, db, org, "Team", users[1])
			docs := prepAccessChain(t, db, org, 2)
			prepAccessRules(t, db, docs[1].ID, org, access.RoleViewer,
				userGrant(users[0], access.RoleAdmin, true),
				groupGrant(g.ID, access.RoleViewer, false),
				listedGrant(team.ID, access.RoleEditor, users[1]),
			)
			dupl := prepDocuments(t, db, 1, func(_ int, d *document.Document) {
				d.OrganizationID = org
				d.ParentID = null.ValueFrom(docs[0].ID)
			})[0]

			return tcase{
				FromID:         docs[1].ID,
				DocumentID:     dupl.ID,
				OrganizationID: org,
				Result: access.Rules{
					SourceDocumentID: dupl.ID,
					Everyone:         access.RoleViewer,
					Grants: []access.Grant{
						userGrant(users[0], access.RoleAdmin, true),
						groupGrant(g.ID, access.RoleViewer, false),
						listedGrant(team.ID, access.RoleEditor, users[1]),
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

			copyRules := func() error {
				return db.CopyDocumentRules(ctx, c.FromID, c.DocumentID, c.OrganizationID)
			}

			var err error

			if c.Hold != nil {
				err = runWhileHeld(t, db, c.Hold, copyRules)
			} else {
				err = copyRules()
			}

			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				assert.Equal(t, 0, countDocumentGrants(t, db, c.DocumentID))

				return
			}

			res, err := db.FetchDocumentRules(t.Context(), c.DocumentID, c.OrganizationID)
			require.NoError(t, err)
			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_agent_ClearDocumentRules(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		DocumentID       xid.ID
		OrganizationID   string
		Result           access.Rules
		// Recorded is the data of the entry the clear adds. Nil means
		// it adds none.
		Recorded *activity.AccessChange
		Err      error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			docs := prepAccessChain(t, db, org, 2)
			prepAccessRules(t, db, docs[1].ID, org, access.RoleHidden, userGrant(users[0], access.RoleAdmin, true))

			return tcase{
				CancelledContext: true,
				DocumentID:       docs[1].ID,
				OrganizationID:   org,
				Result: access.Rules{
					SourceDocumentID: docs[1].ID,
					Everyone:         access.RoleHidden,
					Grants:           []access.Grant{userGrant(users[0], access.RoleAdmin, true)},
				},
				Err: assert.AnError,
			}
		},
		"Document of another organization": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			other, _ := prepAccessGroupOrganization(t, db, 0)
			docs := prepAccessChain(t, db, org, 2)
			prepAccessRules(t, db, docs[1].ID, org, access.RoleHidden, userGrant(users[0], access.RoleAdmin, true))

			return tcase{
				DocumentID:     docs[1].ID,
				OrganizationID: other,
				Result: access.Rules{
					SourceDocumentID: docs[1].ID,
					Everyone:         access.RoleHidden,
					Grants:           []access.Grant{userGrant(users[0], access.RoleAdmin, true)},
				},
				Err: sql.ErrNoRows,
			}
		},
		"Top-level document": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			docs := prepAccessChain(t, db, org, 1)
			prepAccessRules(t, db, docs[0].ID, org, access.RoleHidden, userGrant(users[0], access.RoleAdmin, true))

			return tcase{
				DocumentID:     docs[0].ID,
				OrganizationID: org,
				Result: access.Rules{
					SourceDocumentID: docs[0].ID,
					Everyone:         access.RoleHidden,
					Grants:           []access.Grant{userGrant(users[0], access.RoleAdmin, true)},
				},
				Err: access.ErrTopLevelRules,
			}
		},
		"Nested document without rules": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			docs := prepAccessChain(t, db, org, 2)

			return tcase{
				DocumentID:     docs[1].ID,
				OrganizationID: org,
				Result: access.Rules{
					Everyone: access.RoleHidden,
					Grants:   []access.Grant{},
				},
			}
		},
		"Successful clear": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			g := prepAccessGroup(t, db, org, "Writers")
			docs := prepAccessChain(t, db, org, 2)
			prepAccessRules(t, db, docs[0].ID, org, access.RoleViewer, userGrant(users[0], access.RoleAdmin, true))
			prepAccessRules(t, db, docs[1].ID, org, access.RoleHidden,
				userGrant(users[1], access.RoleAdmin, true),
				groupGrant(g.ID, access.RoleViewer, false),
			)

			return tcase{
				DocumentID:     docs[1].ID,
				OrganizationID: org,
				Result: access.Rules{
					SourceDocumentID: docs[0].ID,
					Everyone:         access.RoleViewer,
					Grants:           []access.Grant{userGrant(users[0], access.RoleAdmin, true)},
				},
				Recorded: &activity.AccessChange{
					Everyone: null.ValueFrom(activity.EveryoneChange{
						From: null.ValueFrom(access.RoleHidden),
						To:   null.Value[access.Role]{},
					}),
					Added: []activity.Grant{},
					Removed: []activity.Grant{
						recordedGrant(userGrant(users[1], access.RoleAdmin, true), ""),
						recordedGrant(groupGrant(g.ID, access.RoleViewer, false), "Writers"),
					},
					Changed: []activity.GrantChange{},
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

			n := len(fetchStoredEntries(t, db, c.OrganizationID, c.DocumentID, activity.CategoryAccess))

			err := db.ClearDocumentRules(ctx, document.SystemActor(), c.DocumentID, c.OrganizationID)
			testutil.AssertEqualError(t, c.Err, err)

			res, err := db.FetchDocumentRules(t.Context(), c.DocumentID, documentOrganization(t, db, c.DocumentID))
			require.NoError(t, err)
			assert.Equal(t, c.Result, res)
			checkRecorded(t, db, c.OrganizationID, c.DocumentID, n, activity.TypeAccessRulesInherited, c.Recorded)
		})
	}
}

func Test_agent_DeleteMemberAccess(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		OrganizationID   string
		UserID           string
		Hold             func(*testing.T, *sqlx.Tx)
		Result           access.Departure
		Err              error
		Check            func(*testing.T, *DB)
		// Recorded holds the data of the entry the leave adds to each
		// document. Nil means it adds none.
		Recorded map[xid.ID]*activity.AccessChange
	}

	sorted := func(ids ...xid.ID) []xid.ID {
		slices.SortFunc(ids, func(a, b xid.ID) int { return a.Compare(b) })
		return ids
	}

	none := access.Departure{
		MaintainedIDs:   []xid.ID{},
		NoMaintainerIDs: []xid.ID{},
		NoAdminIDs:      []xid.ID{},
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)

			return tcase{
				CancelledContext: true,
				OrganizationID:   org,
				UserID:           users[0],
				Err:              assert.AnError,
			}
		},
		"User outside the organization": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			_, users := prepAccessGroupOrganization(t, db, 1)

			return tcase{
				OrganizationID: org,
				UserID:         users[0],
				Err:            sql.ErrNoRows,
			}
		},
		"Member who maintains nothing": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			g := prepAccessGroup(t, db, org, "Readers", users[1])
			docs := prepAccessChain(t, db, org, 1)
			prepAccessRules(t, db, docs[0].ID, org, access.RoleViewer,
				userGrant(users[0], access.RoleAdmin, true),
				userGrant(users[1], access.RoleEditor, false),
				groupGrant(g.ID, access.RoleViewer, false),
			)

			return tcase{
				OrganizationID: org,
				UserID:         users[1],
				Result:         none,
				Recorded: map[xid.ID]*activity.AccessChange{
					docs[0].ID: {
						Added:   []activity.Grant{},
						Removed: []activity.Grant{recordedGrant(userGrant(users[1], access.RoleEditor, false), "")},
						Changed: []activity.GrantChange{},
					},
				},
				Check: func(t *testing.T, db *DB) {
					t.Helper()

					// the member's grant and membership go. The group's
					// grant stays.
					assert.Equal(t, 2, countDocumentGrants(t, db, docs[0].ID))

					res, err := db.FetchUserAccessGroupIDs(t.Context(), users[1], org)
					require.NoError(t, err)
					assert.Empty(t, res)
				},
			}
		},
		"Maintainers in this and another organization": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 3)
			solo := prepAccessGroup(t, db, org, "Solo", users[0])
			team := prepAccessGroup(t, db, org, "Team", users[0], users[2])
			docs := prepDocuments(t, db, 7, func(_ int, d *document.Document) {
				d.OrganizationID = org
			})

			// the last maintainer is the member.
			prepAccessRules(t, db, docs[0].ID, org, access.RoleViewer,
				userGrant(users[1], access.RoleAdmin, false),
				userGrant(users[0], access.RoleEditor, true),
			)

			// another member maintains it too.
			prepAccessRules(t, db, docs[1].ID, org, access.RoleViewer,
				userGrant(users[0], access.RoleAdmin, true),
				userGrant(users[1], access.RoleEditor, true),
			)

			// the member's group empties.
			prepAccessRules(t, db, docs[2].ID, org, access.RoleViewer,
				userGrant(users[1], access.RoleAdmin, false),
				groupGrant(solo.ID, access.RoleEditor, true),
			)

			// the member's group keeps a member.
			prepAccessRules(t, db, docs[3].ID, org, access.RoleViewer,
				userGrant(users[1], access.RoleAdmin, false),
				groupGrant(team.ID, access.RoleEditor, true),
			)

			// the member is an admin but not a maintainer.
			prepAccessRules(t, db, docs[4].ID, org, access.RoleViewer,
				userGrant(users[0], access.RoleAdmin, false),
				userGrant(users[1], access.RoleEditor, true),
			)

			// the member is the group's only listed maintainer.
			prepAccessRules(t, db, docs[5].ID, org, access.RoleViewer,
				userGrant(users[1], access.RoleAdmin, false),
				listedGrant(team.ID, access.RoleEditor, users[0]),
			)

			// the group lists another maintainer too.
			prepAccessRules(t, db, docs[6].ID, org, access.RoleViewer,
				userGrant(users[1], access.RoleAdmin, false),
				listedGrant(team.ID, access.RoleEditor, users[0], users[2]),
			)

			other, _ := prepAccessGroupOrganization(t, db, 0)
			prepOrganizationMembers(t, db, other, users[:1])
			otherDocs := prepAccessChain(t, db, other, 1)
			prepAccessRules(t, db, otherDocs[0].ID, other, access.RoleViewer,
				userGrant(users[0], access.RoleAdmin, true),
			)

			return tcase{
				OrganizationID: org,
				UserID:         users[0],
				Result: access.Departure{
					MaintainedIDs:   sorted(docs[0].ID, docs[1].ID, docs[2].ID, docs[3].ID, docs[5].ID, docs[6].ID),
					NoMaintainerIDs: sorted(docs[0].ID, docs[2].ID, docs[5].ID),
					NoAdminIDs:      sorted(docs[1].ID, docs[4].ID),
				},
				Recorded: map[xid.ID]*activity.AccessChange{
					docs[0].ID: {
						Added:   []activity.Grant{},
						Removed: []activity.Grant{recordedGrant(userGrant(users[0], access.RoleEditor, true), "")},
						Changed: []activity.GrantChange{},
					},
					// a group the member leaves keeps its grant.
					docs[3].ID: nil,
					docs[5].ID: {
						Added:   []activity.Grant{},
						Removed: []activity.Grant{},
						Changed: []activity.GrantChange{{
							From: recordedGrant(listedGrant(team.ID, access.RoleEditor, users[0]), "Team"),
							To:   recordedGrant(groupGrant(team.ID, access.RoleEditor, false), "Team"),
						}},
					},
				},
				Check: func(t *testing.T, db *DB) {
					t.Helper()

					assert.Equal(t, 1, countDocumentGrants(t, db, docs[0].ID))
					assert.Equal(t, 1, countDocumentGrants(t, db, docs[1].ID))
					assert.Equal(t, 1, countDocumentGrants(t, db, docs[4].ID))
					assert.Equal(t, 1, countDocumentGrants(t, db, otherDocs[0].ID))

					res, err := db.FetchDocumentMaintainers(t.Context(), docs[3].ID, org)
					require.NoError(t, err)
					assert.Equal(t, []string{users[2]}, res)

					res, err = db.FetchDocumentMaintainers(t.Context(), docs[6].ID, org)
					require.NoError(t, err)
					assert.Equal(t, []string{users[2]}, res)
				},
			}
		},
		"Document deleted while held": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			doc := prepAccessChain(t, db, org, 1)[0]
			prepAccessRules(t, db, doc.ID, org, access.RoleViewer,
				userGrant(users[0], access.RoleAdmin, true),
				userGrant(users[1], access.RoleViewer, false),
			)

			return tcase{
				OrganizationID: org,
				UserID:         users[1],
				Hold:           holdDocumentDeleted(org, doc.ID),
				Result:         none,
			}
		},
		// the leave waits for the group, then finds its new grant.
		"Group granted while held": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			g := prepAccessGroup(t, db, org, "Writers", users[0])
			doc := prepAccessChain(t, db, org, 1)[0]
			prepAccessRules(t, db, doc.ID, org, access.RoleViewer, userGrant(users[1], access.RoleAdmin, true))

			return tcase{
				OrganizationID: org,
				UserID:         users[0],
				Hold:           holdGroupGranted(org, g.ID, doc.ID),
				Result: access.Departure{
					MaintainedIDs:   []xid.ID{doc.ID},
					NoMaintainerIDs: []xid.ID{doc.ID},
					NoAdminIDs:      []xid.ID{doc.ID},
				},
				Recorded: map[xid.ID]*activity.AccessChange{doc.ID: nil},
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

			var res access.Departure

			leave := func() error {
				var err error

				res, err = db.DeleteMemberAccess(ctx, document.SystemActor(), c.OrganizationID, c.UserID)

				return err
			}

			var err error

			if c.Hold != nil {
				err = runWhileHeld(t, db, c.Hold, leave)
			} else {
				err = leave()
			}

			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)

			if c.Check != nil {
				c.Check(t, db)
			}

			for id, md := range c.Recorded {
				checkRecorded(t, db, c.OrganizationID, id, counts[id], activity.TypeAccessRulesChanged, md)
			}
		})
	}
}

func Test_agent_checkGrantHolders(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		OrganizationID   string
		Grants           []access.Grant
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			g := prepAccessGroup(t, db, org, "Writers")

			return tcase{
				CancelledContext: true,
				OrganizationID:   org,
				Grants:           []access.Grant{groupGrant(g.ID, access.RoleAdmin, true)},
				Err:              assert.AnError,
			}
		},
		"No groups": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)

			return tcase{
				OrganizationID: org,
				Grants:         []access.Grant{userGrant(users[0], access.RoleAdmin, true)},
			}
		},
		"Group without members as the only admin": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			g := prepAccessGroup(t, db, org, "Writers")

			return tcase{
				OrganizationID: org,
				Grants: []access.Grant{
					groupGrant(g.ID, access.RoleAdmin, false),
					userGrant(users[0], access.RoleEditor, true),
				},
				Err: access.ErrNoAdmin,
			}
		},
		"Group without members as the only maintainer": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			g := prepAccessGroup(t, db, org, "Writers")

			return tcase{
				OrganizationID: org,
				Grants: []access.Grant{
					groupGrant(g.ID, access.RoleEditor, true),
					userGrant(users[0], access.RoleAdmin, false),
				},
				Err: access.ErrNoMaintainer,
			}
		},
		"Group listing the only maintainer": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			g := prepAccessGroup(t, db, org, "Writers", users[0])

			return tcase{
				OrganizationID: org,
				Grants: []access.Grant{
					userGrant(users[0], access.RoleAdmin, false),
					listedGrant(g.ID, access.RoleEditor, users[0]),
				},
			}
		},
		"Group with members as the admin and maintainer": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			g := prepAccessGroup(t, db, org, "Writers", users[0])
			empty := prepAccessGroup(t, db, org, "Empty")

			return tcase{
				OrganizationID: org,
				Grants: []access.Grant{
					groupGrant(g.ID, access.RoleAdmin, true),
					groupGrant(empty.ID, access.RoleAdmin, true),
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

			err := sqlutil.WrapTx(t.Context(), db.sql, func(tx *sqlx.Tx) error {
				return db.checkGrantHolders(ctx, tx, access.Rules{Grants: c.Grants}, c.OrganizationID)
			})
			testutil.AssertEqualError(t, c.Err, err)
		})
	}
}

func Test_agent_fetchOwnedRules(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		IDs              []xid.ID
		OrganizationID   string
		Result           ownedRules
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			doc := prepAccessChain(t, db, org, 1)[0]
			prepAccessRules(t, db, doc.ID, org, access.RoleViewer, userGrant(users[0], access.RoleAdmin, true))

			return tcase{
				CancelledContext: true,
				IDs:              []xid.ID{doc.ID},
				OrganizationID:   org,
				Err:              assert.AnError,
			}
		},
		"Document of another organization is left out": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 1)
			doc := prepAccessChain(t, db, org, 1)[0]

			return tcase{
				IDs:            []xid.ID{doc.ID},
				OrganizationID: "other",
				Result: ownedRules{
					rules:      map[xid.ID]access.Rules{},
					groupNames: map[string]string{},
					populated:  map[string]bool{},
				},
			}
		},
		"Successful fetch": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			g := prepAccessGroup(t, db, org, "Writers", users[0])
			other := prepAccessGroup(t, db, org, "Readers")
			chain := prepAccessChain(t, db, org, 3)
			prepAccessRules(t, db, chain[0].ID, org, access.RoleViewer, userGrant(users[0], access.RoleAdmin, true), listedGrant(g.ID, access.RoleEditor, users[0]))

			return tcase{
				IDs:            []xid.ID{chain[1].ID, chain[0].ID},
				OrganizationID: org,
				Result: ownedRules{
					rules: map[xid.ID]access.Rules{
						chain[0].ID: {
							Everyone: access.RoleViewer,
							Grants: []access.Grant{
								userGrant(users[0], access.RoleAdmin, true),
								listedGrant(g.ID, access.RoleEditor, users[0]),
							},
						},
						chain[1].ID: {Grants: []access.Grant{}},
					},
					groupNames: map[string]string{
						g.ID.String():     "Writers",
						other.ID.String(): "Readers",
					},
					populated: map[string]bool{g.ID.String(): true},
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

			res, err := db.fetchOwnedRules(ctx, tx, c.IDs, c.OrganizationID)
			testutil.AssertEqualError(t, c.Err, err)

			if c.Err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_agent_fetchPopulatedGroups(t *testing.T) {
	t.Parallel()

	db := prepTempDB(t)
	org, users := prepAccessGroupOrganization(t, db, 2)
	g := prepAccessGroup(t, db, org, "Writers", users[0], users[1])
	prepAccessGroup(t, db, org, "Empty")

	other, otherUsers := prepAccessGroupOrganization(t, db, 1)
	prepAccessGroup(t, db, other, "Writers", otherUsers[0])

	tx, err := db.sql.BeginTxx(t.Context(), nil)
	require.NoError(t, err)

	defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

	// success
	res, err := db.fetchPopulatedGroups(t.Context(), tx, org)
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{g.ID.String(): true}, res)

	// error
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err = db.fetchPopulatedGroups(ctx, tx, org)
	require.Error(t, err)
}

func Test_ownedRules_lostHolders(t *testing.T) {
	t.Parallel()

	groupID := xid.New()
	ids := []xid.ID{xid.New(), xid.New()}
	slices.SortFunc(ids, xid.ID.Compare)

	// owned gives every document the grants.
	owned := func(populated bool, grants ...access.Grant) ownedRules {
		res := ownedRules{
			rules:     map[xid.ID]access.Rules{},
			populated: map[string]bool{groupID.String(): populated},
		}

		for _, id := range ids {
			res.rules[id] = access.Rules{Grants: grants}
		}

		return res
	}

	cc := map[string]struct {
		Before       ownedRules
		After        ownedRules
		NoAdmin      []xid.ID
		NoMaintainer []xid.ID
	}{
		"Same holders": {
			Before:       owned(false, userGrant("u1", access.RoleAdmin, true)),
			After:        owned(false, userGrant("u1", access.RoleAdmin, true)),
			NoAdmin:      []xid.ID{},
			NoMaintainer: []xid.ID{},
		},
		"Holders handed over": {
			Before:       owned(true, groupGrant(groupID, access.RoleAdmin, true)),
			After:        owned(false, userGrant("u1", access.RoleAdmin, true)),
			NoAdmin:      []xid.ID{},
			NoMaintainer: []xid.ID{},
		},
		"Lost admin": {
			Before:       owned(false, userGrant("u1", access.RoleAdmin, false), userGrant("u2", access.RoleEditor, true)),
			After:        owned(false, userGrant("u2", access.RoleEditor, true)),
			NoAdmin:      ids,
			NoMaintainer: []xid.ID{},
		},
		"Lost maintainer": {
			Before:       owned(true, userGrant("u1", access.RoleAdmin, false), listedGrant(groupID, access.RoleEditor, "u2")),
			After:        owned(true, userGrant("u1", access.RoleAdmin, false), groupGrant(groupID, access.RoleEditor, false)),
			NoAdmin:      []xid.ID{},
			NoMaintainer: ids,
		},
		"Group that lost its members": {
			Before:       owned(true, groupGrant(groupID, access.RoleAdmin, true)),
			After:        owned(false, groupGrant(groupID, access.RoleAdmin, true)),
			NoAdmin:      ids,
			NoMaintainer: ids,
		},
		"Nobody held them before": {
			Before:       owned(false, groupGrant(groupID, access.RoleAdmin, true)),
			After:        owned(false),
			NoAdmin:      []xid.ID{},
			NoMaintainer: []xid.ID{},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			noAdmin, noMaintainer := c.Before.lostHolders(c.After)
			assert.Equal(t, c.NoAdmin, noAdmin)
			assert.Equal(t, c.NoMaintainer, noMaintainer)
		})
	}
}

func Test_agent_insertRulesChanges(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		OrganizationID   string
		DocumentID       xid.ID
		// Change changes the rules between the two reads.
		Change func(*testing.T, *sqlx.Tx)
		// Recorded is the data of the entry the call adds. Nil means
		// it adds none.
		Recorded *activity.AccessChange
		Err      error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			doc := prepAccessChain(t, db, org, 1)[0]
			prepAccessRules(t, db, doc.ID, org, access.RoleViewer, userGrant(users[0], access.RoleAdmin, true))

			return tcase{
				CancelledContext: true,
				OrganizationID:   org,
				DocumentID:       doc.ID,
				Change: func(t *testing.T, tx *sqlx.Tx) {
					t.Helper()

					_, err := tx.Exec("UPDATE documents SET everyone_access = $1 WHERE id = $2", access.RoleEditor, doc.ID)
					require.NoError(t, err)
				},
				Err: assert.AnError,
			}
		},
		"Unchanged rules record nothing": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			doc := prepAccessChain(t, db, org, 1)[0]
			prepAccessRules(t, db, doc.ID, org, access.RoleViewer, userGrant(users[0], access.RoleAdmin, true))

			return tcase{
				OrganizationID: org,
				DocumentID:     doc.ID,
			}
		},
		"Deleted group keeps the name read before": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			g := prepAccessGroup(t, db, org, "Writers", users[0])
			doc := prepAccessChain(t, db, org, 1)[0]
			prepAccessRules(t, db, doc.ID, org, access.RoleViewer, userGrant(users[0], access.RoleAdmin, true), groupGrant(g.ID, access.RoleEditor, false))

			return tcase{
				OrganizationID: org,
				DocumentID:     doc.ID,
				Change: func(t *testing.T, tx *sqlx.Tx) {
					t.Helper()

					_, err := tx.Exec("DELETE FROM access_groups WHERE id = $1", g.ID)
					require.NoError(t, err)
				},
				Recorded: &activity.AccessChange{
					Added:   []activity.Grant{},
					Removed: []activity.Grant{recordedGrant(groupGrant(g.ID, access.RoleEditor, false), "Writers")},
					Changed: []activity.GrantChange{},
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

			tx, err := db.sql.BeginTxx(t.Context(), nil)
			require.NoError(t, err)

			defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

			before, err := db.fetchOwnedRules(t.Context(), tx, []xid.ID{c.DocumentID}, c.OrganizationID)
			require.NoError(t, err)

			if c.Change != nil {
				c.Change(t, tx)
			}

			after, err := db.fetchOwnedRules(t.Context(), tx, []xid.ID{c.DocumentID}, c.OrganizationID)
			require.NoError(t, err)

			if c.CancelledContext {
				cancel()
			}

			err = db.insertRulesChanges(ctx, tx, document.SystemActor(), c.OrganizationID, before, after)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			require.NoError(t, tx.Commit())

			// the prepared rules wrote the first entry.
			checkRecorded(t, db, c.OrganizationID, c.DocumentID, 1, activity.TypeAccessRulesChanged, c.Recorded)
		})
	}
}

func Test_agent_fetchDocumentGrants(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		DocumentIDs      []xid.ID
		OrganizationID   string
		Result           map[xid.ID][]access.Grant
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			doc := prepAccessChain(t, db, org, 1)[0]

			return tcase{
				CancelledContext: true,
				DocumentIDs:      []xid.ID{doc.ID},
				OrganizationID:   org,
				Err:              assert.AnError,
			}
		},
		"No grants": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			doc := prepAccessChain(t, db, org, 1)[0]

			return tcase{
				DocumentIDs:    []xid.ID{doc.ID},
				OrganizationID: org,
				Result:         map[xid.ID][]access.Grant{doc.ID: {}},
			}
		},
		"Members in join order, then groups by name, per document": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			writers := prepAccessGroup(t, db, org, "Writers", users[0])
			readers := prepAccessGroup(t, db, org, "Readers", users[1])
			docs := prepAccessTree(t, db, org, -1, -1)
			prepAccessRules(t, db, docs[0].ID, org, access.RoleViewer,
				listedGrant(writers.ID, access.RoleEditor, users[0]),
				userGrant(users[1], access.RoleEditor, false),
				groupGrant(readers.ID, access.RoleViewer, false),
				userGrant(users[0], access.RoleAdmin, true),
			)
			prepAccessRules(t, db, docs[1].ID, org, access.RoleHidden,
				userGrant(users[1], access.RoleAdmin, true),
				listedGrant(writers.ID, access.RoleEditor, users[0]),
			)

			return tcase{
				DocumentIDs:    []xid.ID{docs[0].ID, docs[1].ID},
				OrganizationID: org,
				Result: map[xid.ID][]access.Grant{
					docs[0].ID: {
						userGrant(users[0], access.RoleAdmin, true),
						userGrant(users[1], access.RoleEditor, false),
						groupGrant(readers.ID, access.RoleViewer, false),
						listedGrant(writers.ID, access.RoleEditor, users[0]),
					},
					docs[1].ID: {
						userGrant(users[1], access.RoleAdmin, true),
						listedGrant(writers.ID, access.RoleEditor, users[0]),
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

			res, err := db.fetchDocumentGrants(ctx, db.sql, c.DocumentIDs, c.OrganizationID)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_agent_fetchMemberDocumentIDs(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		UserID           string
		OrganizationID   string
		Filter           sq.Sqlizer
		Result           []xid.ID
		Err              error
	}

	// prepGrants stores a member admin of one document, a maintainer of
	// another through a group, a listed maintainer of a third, and the
	// same in another organization.
	prepGrants := func(t *testing.T, db *DB) (string, string, []*document.Document) {
		t.Helper()

		org, users := prepAccessGroupOrganization(t, db, 2)
		g := prepAccessGroup(t, db, org, "Writers", users[0])
		docs := prepDocuments(t, db, 3, func(_ int, d *document.Document) {
			d.OrganizationID = org
		})
		prepAccessRules(t, db, docs[0].ID, org, access.RoleViewer, userGrant(users[0], access.RoleAdmin, false), userGrant(users[1], access.RoleEditor, true))
		prepAccessRules(t, db, docs[1].ID, org, access.RoleViewer, userGrant(users[1], access.RoleAdmin, false), groupGrant(g.ID, access.RoleEditor, true))
		prepAccessRules(t, db, docs[2].ID, org, access.RoleViewer, userGrant(users[1], access.RoleAdmin, false), listedGrant(g.ID, access.RoleEditor, users[0]))

		other, _ := prepAccessGroupOrganization(t, db, 0)
		prepOrganizationMembers(t, db, other, users[:1])
		otherDoc := prepAccessChain(t, db, other, 1)[0]
		prepAccessRules(t, db, otherDoc.ID, other, access.RoleViewer, userGrant(users[0], access.RoleAdmin, true))

		return org, users[0], docs
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			org, user, _ := prepGrants(t, db)

			return tcase{
				CancelledContext: true,
				UserID:           user,
				OrganizationID:   org,
				Filter:           sq.Eq{"maintainer": true},
				Err:              assert.AnError,
			}
		},
		"Maintained through a group or a listing": func(t *testing.T, db *DB) tcase {
			org, user, docs := prepGrants(t, db)

			return tcase{
				UserID:         user,
				OrganizationID: org,
				Filter:         sq.Eq{"maintainer": true},
				Result:         []xid.ID{docs[1].ID, docs[2].ID},
			}
		},
		"Administered directly, or listed as a maintainer": func(t *testing.T, db *DB) tcase {
			org, user, docs := prepGrants(t, db)

			return tcase{
				UserID:         user,
				OrganizationID: org,
				Filter:         sq.Eq{"role": access.RoleAdmin},
				Result:         []xid.ID{docs[0].ID, docs[2].ID},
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

			var memberID string

			require.NoError(t, db.sql.Get(&memberID, `
				SELECT id FROM organization_members
				WHERE fk_user_id = $1 AND fk_organization_id = $2`, c.UserID, c.OrganizationID))

			var res []xid.ID

			err := sqlutil.WrapTx(t.Context(), db.sql, func(tx *sqlx.Tx) error {
				var err error

				res, err = db.fetchMemberDocumentIDs(ctx, tx, memberID, c.OrganizationID, c.Filter)

				return err
			})
			testutil.AssertEqualError(t, c.Err, err)
			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_agent_insertDocumentGrant(t *testing.T) {
	type tcase struct {
		DocumentID     xid.ID
		OrganizationID string
		Grant          access.Grant
		Grants         int
		Err            error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Unknown subject type": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			docs := prepAccessChain(t, db, org, 1)

			return tcase{
				DocumentID:     docs[0].ID,
				OrganizationID: org,
				Grant: access.Grant{
					Subject: access.Subject{Type: "team", ID: users[0]},
					Role:    access.RoleViewer,
				},
				Err: access.ErrInvalidSubject,
			}
		},
		"User outside the organization": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			docs := prepAccessChain(t, db, org, 1)

			return tcase{
				DocumentID:     docs[0].ID,
				OrganizationID: org,
				Grant:          userGrant(prepUsers(t, db, 1)[0], access.RoleViewer, false),
				Err:            access.ErrUnknownSubject,
			}
		},
		"User grant": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			docs := prepAccessChain(t, db, org, 1)

			return tcase{
				DocumentID:     docs[0].ID,
				OrganizationID: org,
				Grant:          userGrant(users[0], access.RoleEditor, true),
				Grants:         1,
			}
		},
		"Group grant": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			g := prepAccessGroup(t, db, org, "Writers")
			docs := prepAccessChain(t, db, org, 1)

			return tcase{
				DocumentID:     docs[0].ID,
				OrganizationID: org,
				Grant:          groupGrant(g.ID, access.RoleViewer, false),
				Grants:         1,
			}
		},
		"Listed maintainer outside the group": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			g := prepAccessGroup(t, db, org, "Writers", users[0])
			docs := prepAccessChain(t, db, org, 1)

			return tcase{
				DocumentID:     docs[0].ID,
				OrganizationID: org,
				Grant:          listedGrant(g.ID, access.RoleEditor, users[0], users[1]),
				Err:            access.ErrUnknownMaintainer,
			}
		},
		"Group grant with listed maintainers": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			g := prepAccessGroup(t, db, org, "Writers", users[0], users[1])
			docs := prepAccessChain(t, db, org, 1)

			return tcase{
				DocumentID:     docs[0].ID,
				OrganizationID: org,
				Grant:          listedGrant(g.ID, access.RoleEditor, users[0], users[1]),
				Grants:         1,
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			err := sqlutil.WrapTx(t.Context(), db.sql, func(tx *sqlx.Tx) error {
				return db.insertDocumentGrant(t.Context(), tx, c.DocumentID, c.OrganizationID, c.Grant)
			})
			testutil.AssertEqualError(t, c.Err, err)
			assert.Equal(t, c.Grants, countDocumentGrants(t, db, c.DocumentID))
		})
	}
}

func Test_agent_insertGrantMaintainers(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		DocumentID       xid.ID
		GroupID          string
		UserIDs          []string
		Result           grantMaintainers
		Err              error
	}

	// prep returns a document that grants a group of two members, and an
	// organization member outside that group.
	prep := func(t *testing.T, db *DB) (xid.ID, xid.ID, []string) {
		t.Helper()

		org, users := prepAccessGroupOrganization(t, db, 3)
		g := prepAccessGroup(t, db, org, "Writers", users[0], users[1])
		docs := prepAccessChain(t, db, org, 1)
		prepAccessRules(t, db, docs[0].ID, org, access.RoleViewer,
			userGrant(users[2], access.RoleAdmin, true),
			groupGrant(g.ID, access.RoleEditor, false),
		)

		return docs[0].ID, g.ID, users
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			doc, g, users := prep(t, db)

			return tcase{
				CancelledContext: true,
				DocumentID:       doc,
				GroupID:          g.String(),
				UserIDs:          users[:1],
				Result:           grantMaintainers{},
				Err:              assert.AnError,
			}
		},
		"User outside the group": func(t *testing.T, db *DB) tcase {
			doc, g, users := prep(t, db)

			return tcase{
				DocumentID: doc,
				GroupID:    g.String(),
				UserIDs:    []string{users[0], users[2]},
				Result:     grantMaintainers{},
				Err:        access.ErrUnknownMaintainer,
			}
		},
		"Users of the group": func(t *testing.T, db *DB) tcase {
			doc, g, users := prep(t, db)

			return tcase{
				DocumentID: doc,
				GroupID:    g.String(),
				UserIDs:    users[:2],
				Result: grantMaintainers{
					{documentID: doc, groupID: g.String()}: users[:2],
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

			err := sqlutil.WrapTx(ctx, db.sql, func(tx *sqlx.Tx) error {
				return db.insertGrantMaintainers(ctx, tx, c.DocumentID, c.GroupID, c.UserIDs)
			})
			testutil.AssertEqualError(t, c.Err, err)

			res, err := db.fetchGrantMaintainers(t.Context(), db.sql, sq.Eq{"document_group_grant_maintainers.fk_document_id": c.DocumentID})
			require.NoError(t, err)
			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_agent_deleteDocumentGrants(t *testing.T) {
	db := prepTempDB(t)
	org, users := prepAccessGroupOrganization(t, db, 1)
	g := prepAccessGroup(t, db, org, "Writers")
	docs := prepAccessChain(t, db, org, 2)

	for _, doc := range docs {
		prepAccessRules(t, db, doc.ID, org, access.RoleHidden,
			userGrant(users[0], access.RoleAdmin, true),
			groupGrant(g.ID, access.RoleViewer, false),
		)
	}

	err := sqlutil.WrapTx(t.Context(), db.sql, func(tx *sqlx.Tx) error {
		return db.deleteDocumentGrants(t.Context(), tx, docs[1].ID)
	})
	require.NoError(t, err)

	assert.Equal(t, 0, countDocumentGrants(t, db, docs[1].ID))
	assert.Equal(t, 2, countDocumentGrants(t, db, docs[0].ID))
}

func Test_agent_fetchDocumentGrantUserIDs(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		DocumentID       xid.ID
		OrganizationID   string
		Listed           bool
		Result           []string
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			docs := prepAccessChain(t, db, org, 1)

			return tcase{
				CancelledContext: true,
				DocumentID:       docs[0].ID,
				OrganizationID:   org,
				Err:              assert.AnError,
			}
		},
		"Document of another organization": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			other, _ := prepAccessGroupOrganization(t, db, 0)
			docs := prepAccessChain(t, db, other, 1)

			return tcase{
				DocumentID:     docs[0].ID,
				OrganizationID: org,
				Result:         []string{},
			}
		},
		"No rules in the chain": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			docs := prepAccessChain(t, db, org, 2)

			return tcase{
				DocumentID:     docs[1].ID,
				OrganizationID: org,
				Result:         []string{},
			}
		},
		"Nearest rules only": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			docs := prepAccessChain(t, db, org, 3)
			prepAccessRules(t, db, docs[0].ID, org, access.RoleViewer, userGrant(users[0], access.RoleAdmin, true))
			prepAccessRules(t, db, docs[1].ID, org, access.RoleViewer, userGrant(users[1], access.RoleAdmin, true))

			return tcase{
				DocumentID:     docs[2].ID,
				OrganizationID: org,
				Result:         []string{users[1]},
			}
		},
		// a member named directly and through two groups is listed once.
		"Members of matching grants in join order": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 4)
			first := prepAccessGroup(t, db, org, "First", users[3], users[0])
			second := prepAccessGroup(t, db, org, "Second", users[0])
			readers := prepAccessGroup(t, db, org, "Readers", users[1])
			docs := prepAccessChain(t, db, org, 1)
			prepAccessRules(t, db, docs[0].ID, org, access.RoleViewer,
				userGrant(users[0], access.RoleAdmin, true),
				userGrant(users[2], access.RoleEditor, false),
				groupGrant(first.ID, access.RoleEditor, true),
				groupGrant(second.ID, access.RoleEditor, true),
				groupGrant(readers.ID, access.RoleEditor, false),
			)

			return tcase{
				DocumentID:     docs[0].ID,
				OrganizationID: org,
				Result:         []string{users[0], users[3]},
			}
		},
		"Listed maintainers left out": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			team := prepAccessGroup(t, db, org, "Team", users[1])
			docs := prepAccessChain(t, db, org, 1)
			prepAccessRules(t, db, docs[0].ID, org, access.RoleViewer,
				userGrant(users[0], access.RoleAdmin, true),
				listedGrant(team.ID, access.RoleEditor, users[1]),
			)

			return tcase{
				DocumentID:     docs[0].ID,
				OrganizationID: org,
				Result:         []string{users[0]},
			}
		},
		"Listed maintainers in join order": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 3)
			team := prepAccessGroup(t, db, org, "Team", users[1], users[2])
			docs := prepAccessChain(t, db, org, 2)
			prepAccessRules(t, db, docs[0].ID, org, access.RoleViewer,
				userGrant(users[0], access.RoleAdmin, false),
				listedGrant(team.ID, access.RoleEditor, users[2], users[1]),
			)

			return tcase{
				DocumentID:     docs[1].ID,
				OrganizationID: org,
				Listed:         true,
				Result:         []string{users[1], users[2]},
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

			res, err := db.fetchDocumentGrantUserIDs(ctx, c.DocumentID, c.OrganizationID, sq.Eq{"maintainer": true}, c.Listed)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_agent_fetchGrantMaintainers(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		Filter           sq.Eq
		Result           grantMaintainers
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)

			return tcase{
				CancelledContext: true,
				Filter:           sq.Eq{"organization_members.fk_organization_id": org},
				Err:              assert.AnError,
			}
		},
		"No listed users": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			g := prepAccessGroup(t, db, org, "Writers", users[0])
			docs := prepAccessChain(t, db, org, 1)
			prepAccessRules(t, db, docs[0].ID, org, access.RoleViewer,
				userGrant(users[0], access.RoleAdmin, true),
				groupGrant(g.ID, access.RoleEditor, false),
			)

			return tcase{
				Filter: sq.Eq{"organization_members.fk_organization_id": org},
				Result: grantMaintainers{},
			}
		},
		// the filter keeps only the first document, and each grant lists
		// its users in the order they joined.
		"Listed users of the filtered grants in join order": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 3)
			writers := prepAccessGroup(t, db, org, "Writers", users[0], users[1])
			readers := prepAccessGroup(t, db, org, "Readers", users[2])
			docs := prepAccessChain(t, db, org, 2)

			for _, doc := range docs {
				prepAccessRules(t, db, doc.ID, org, access.RoleViewer,
					listedGrant(writers.ID, access.RoleAdmin, users[1], users[0]),
					listedGrant(readers.ID, access.RoleEditor, users[2]),
				)
			}

			return tcase{
				Filter: sq.Eq{"document_group_grant_maintainers.fk_document_id": docs[0].ID},
				Result: grantMaintainers{
					{documentID: docs[0].ID, groupID: writers.ID.String()}: {users[0], users[1]},
					{documentID: docs[0].ID, groupID: readers.ID.String()}: {users[2]},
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

			res, err := db.fetchGrantMaintainers(ctx, db.sql, c.Filter)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}
