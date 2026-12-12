package db

import (
	"context"
	"database/sql"
	"slices"
	"testing"
	"time"

	"github.com/guregu/null/v5"
	"github.com/jellydator/xync"
	"github.com/jmoiron/sqlx"
	"github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/internal/document"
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

// prepAccessRules gives a document its own rules.
func prepAccessRules(t *testing.T, db *DB, documentID xid.ID, organizationID string, everyone access.Role, grants ...access.Grant) {
	t.Helper()

	require.NoError(t, db.ReplaceDocumentRules(
		t.Context(),
		access.Rules{
			SourceDocumentID: documentID,
			Everyone:         everyone,
			Grants:           grants,
		},
		organizationID,
	))
}

// runWhileHeld runs run while hold's changes sit in an open transaction,
// and commits them once run waits on a lock.
func runWhileHeld(t *testing.T, db *DB, hold func(*testing.T, *sqlx.Tx), run func() error) error {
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

	require.NoError(t, tx.Commit())
	supv.Wait()

	return runErr
}

// tryAccessGroupLock takes the lock of the given mode on an access group
// without waiting, and returns the error of a lock held elsewhere.
func tryAccessGroupLock(t *testing.T, db *DB, id xid.ID, mode string) error {
	t.Helper()

	_, err := db.sql.Exec("SELECT id FROM access_groups WHERE id = $1 FOR "+mode+" NOWAIT", id)

	return err
}

// holdGroupEmptied removes every member of an access group the way a
// member replacement does, group lock first.
func holdGroupEmptied(groupID xid.ID) func(*testing.T, *sqlx.Tx) {
	return func(t *testing.T, tx *sqlx.Tx) {
		t.Helper()

		_, err := tx.Exec("SELECT id FROM access_groups WHERE id = $1 FOR NO KEY UPDATE", groupID)
		require.NoError(t, err)

		_, err = tx.Exec("DELETE FROM access_group_members WHERE fk_group_id = $1", groupID)
		require.NoError(t, err)
	}
}

// holdGroupGranted makes an access group the only admin and maintainer
// of a document the way a rules replacement does, group lock first.
func holdGroupGranted(groupID, documentID xid.ID) func(*testing.T, *sqlx.Tx) {
	return func(t *testing.T, tx *sqlx.Tx) {
		t.Helper()

		_, err := tx.Exec("SELECT id FROM access_groups WHERE id = $1 FOR SHARE", groupID)
		require.NoError(t, err)

		_, err = tx.Exec("UPDATE documents SET everyone_access = 'viewer' WHERE id = $1", documentID)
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
					Everyone: access.RoleEditor,
					Grants:   []access.Grant{},
				},
			}
		},
		"Own rules in grant order": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 2)
			readers := prepAccessGroup(t, db, org, "Readers")
			admins := prepAccessGroup(t, db, org, "Admins", users[0])
			docs := prepAccessChain(t, db, org, 1)
			prepAccessRules(t, db, docs[0].ID, org, access.RoleHidden,
				groupGrant(readers.ID, access.RoleViewer, false),
				userGrant(users[1], access.RoleEditor, true),
				groupGrant(admins.ID, access.RoleAdmin, false),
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
						groupGrant(admins.ID, access.RoleAdmin, false),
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
			require.NoError(t, db.DeleteAccessGroup(t.Context(), g.ID, org))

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

func Test_agent_ReplaceDocumentRules(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		DocumentID       xid.ID
		OrganizationID   string
		Inp              access.RulesInput
		Hold             func(*testing.T, *sqlx.Tx)
		Result           access.Rules
		Err              error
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
				Hold:   holdGroupEmptied(g.ID),
				Result: rules,
				Err:    access.ErrNoAdmin,
			}
		},
		"Successful replacement": func(t *testing.T, db *DB) tcase {
			org, users, doc, _ := prepReplaced(t, db)
			g := prepAccessGroup(t, db, org, "Writers", users[0])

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
				Result: access.Rules{
					SourceDocumentID: doc.ID,
					Everyone:         access.RoleHidden,
					Grants: []access.Grant{
						userGrant(users[1], access.RoleAdmin, false),
						groupGrant(g.ID, access.RoleEditor, true),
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

			replace := func() error {
				return db.ReplaceDocumentRules(
					ctx,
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
		})
	}
}

func Test_agent_ClearDocumentRules(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		DocumentID       xid.ID
		OrganizationID   string
		Result           access.Rules
		Err              error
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
					Everyone: access.RoleEditor,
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

			err := db.ClearDocumentRules(ctx, c.DocumentID, c.OrganizationID)
			testutil.AssertEqualError(t, c.Err, err)

			res, err := db.FetchDocumentRules(t.Context(), c.DocumentID, documentOrganization(t, db, c.DocumentID))
			require.NoError(t, err)
			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_agent_lockAccessGroupsShared(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		IDs              []string
		OrganizationID   string
		Locked           []xid.ID
		Unlocked         []xid.ID
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			g := prepAccessGroup(t, db, org, "Writers")

			return tcase{
				CancelledContext: true,
				IDs:              []string{g.ID.String()},
				OrganizationID:   org,
				Unlocked:         []xid.ID{g.ID},
				Err:              assert.AnError,
			}
		},
		"No groups": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			g := prepAccessGroup(t, db, org, "Writers")

			return tcase{
				OrganizationID: org,
				Unlocked:       []xid.ID{g.ID},
			}
		},
		"Groups of the organization only": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			other, _ := prepAccessGroupOrganization(t, db, 0)
			writers := prepAccessGroup(t, db, org, "Writers")
			readers := prepAccessGroup(t, db, org, "Readers")
			foreign := prepAccessGroup(t, db, other, "Writers")

			return tcase{
				IDs:            []string{writers.ID.String(), readers.ID.String(), foreign.ID.String()},
				OrganizationID: org,
				Locked:         []xid.ID{writers.ID, readers.ID},
				Unlocked:       []xid.ID{foreign.ID},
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

			err = db.lockAccessGroupsShared(ctx, tx, c.IDs, c.OrganizationID)
			testutil.AssertEqualError(t, c.Err, err)

			for _, id := range c.Locked {
				assert.Error(t, tryAccessGroupLock(t, db, id, "NO KEY UPDATE"))
				assert.NoError(t, tryAccessGroupLock(t, db, id, "KEY SHARE"))
			}

			for _, id := range c.Unlocked {
				assert.NoError(t, tryAccessGroupLock(t, db, id, "NO KEY UPDATE"))
			}
		})
	}
}

func Test_agent_checkGrantHolders(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		Grants           []access.Grant
		GroupIDs         []string
		Err              error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			org, _ := prepAccessGroupOrganization(t, db, 0)
			g := prepAccessGroup(t, db, org, "Writers")

			return tcase{
				CancelledContext: true,
				Grants:           []access.Grant{groupGrant(g.ID, access.RoleAdmin, true)},
				GroupIDs:         []string{g.ID.String()},
				Err:              assert.AnError,
			}
		},
		"No groups": func(t *testing.T, db *DB) tcase {
			_, users := prepAccessGroupOrganization(t, db, 1)

			return tcase{
				Grants: []access.Grant{userGrant(users[0], access.RoleAdmin, true)},
			}
		},
		"Group without members as the only admin": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			g := prepAccessGroup(t, db, org, "Writers")

			return tcase{
				Grants: []access.Grant{
					groupGrant(g.ID, access.RoleAdmin, false),
					userGrant(users[0], access.RoleEditor, true),
				},
				GroupIDs: []string{g.ID.String()},
				Err:      access.ErrNoAdmin,
			}
		},
		"Group without members as the only maintainer": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			g := prepAccessGroup(t, db, org, "Writers")

			return tcase{
				Grants: []access.Grant{
					groupGrant(g.ID, access.RoleEditor, true),
					userGrant(users[0], access.RoleAdmin, false),
				},
				GroupIDs: []string{g.ID.String()},
				Err:      access.ErrNoMaintainer,
			}
		},
		"Group with members as the admin and maintainer": func(t *testing.T, db *DB) tcase {
			org, users := prepAccessGroupOrganization(t, db, 1)
			g := prepAccessGroup(t, db, org, "Writers", users[0])
			empty := prepAccessGroup(t, db, org, "Empty")

			return tcase{
				Grants: []access.Grant{
					groupGrant(g.ID, access.RoleAdmin, true),
					groupGrant(empty.ID, access.RoleAdmin, true),
				},
				GroupIDs: []string{g.ID.String(), empty.ID.String()},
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
				return db.checkGrantHolders(ctx, tx, access.Rules{Grants: c.Grants}, c.GroupIDs)
			})
			testutil.AssertEqualError(t, c.Err, err)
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
