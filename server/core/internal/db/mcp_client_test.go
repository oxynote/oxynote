package db

import (
	"context"
	"database/sql"
	"testing"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/mcp"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/oxynote/oxynote/server/core/pkg/timeutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// prepMCPClient registers an MCP client and lets every given user approve
// it. It returns the client as each of them sees it.
func prepMCPClient(t *testing.T, db *DB, authorizedAt time.Time, userIDs ...string) []mcp.Client {
	t.Helper()

	clientID := xid.New().String()

	q, args := db.builder.Insert("oauth_clients").
		SetMap(map[string]any{
			"id":            clientID,
			"client_id":     clientID,
			"name":          "Claude Code",
			"redirect_uris": "[]",
		}).MustSql()

	_, err := db.sql.Exec(q, args...)
	require.NoError(t, err)

	clients := make([]mcp.Client, 0, len(userIDs))

	for _, userID := range userIDs {
		consentID := xid.New().String()

		q, args = db.builder.Insert("oauth_consents").
			SetMap(map[string]any{
				"id":         consentID,
				"client_id":  clientID,
				"fk_user_id": userID,
				"scopes":     `["documents:read","documents:write"]`,
				"created_at": authorizedAt,
			}).MustSql()

		_, err = db.sql.Exec(q, args...)
		require.NoError(t, err)

		clients = append(clients, mcp.Client{
			ID:             clientID,
			ConsentID:      consentID,
			RegisteredName: null.StringFrom("Claude Code"),
			Permissions: mcp.Permissions{
				Documents:   mcp.AccessRead,
				Tags:        mcp.AccessRead,
				Variables:   mcp.AccessRead,
				Hooks:       mcp.AccessRead,
				DataSources: mcp.AccessOff,
			},
			AuthorizedAt: authorizedAt,
		})
	}

	return clients
}

func Test_agent_FetchMCPClients(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		UserID           string
		Result           []mcp.Client
		Err              error
	}

	now := timeutil.Now().Truncate(time.Second)

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			return tcase{
				CancelledContext: true,
				UserID:           prepUsers(t, db, 1)[0],
				Err:              assert.AnError,
			}
		},
		"User without clients": func(t *testing.T, db *DB) tcase {
			users := prepUsers(t, db, 2)
			prepMCPClient(t, db, now, users[1])

			return tcase{
				UserID: users[0],
				Result: []mcp.Client{},
			}
		},
		"Own clients, oldest first": func(t *testing.T, db *DB) tcase {
			users := prepUsers(t, db, 2)
			newer := prepMCPClient(t, db, now, users...)
			older := prepMCPClient(t, db, now.Add(-time.Hour), users[0])

			return tcase{
				UserID: users[0],
				Result: []mcp.Client{older[0], newer[0]},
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

			clients, err := db.FetchMCPClients(ctx, c.UserID)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			testutil.AssertFilterEqual(t, c.Result, clients, time.Time{})

			for i := range c.Result {
				assert.True(t, c.Result[i].AuthorizedAt.Equal(clients[i].AuthorizedAt))
			}
		})
	}
}

func Test_agent_FetchMCPClient(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		UserID           string
		ClientID         string
		Result           mcp.Client
		Err              error
	}

	now := timeutil.Now().Truncate(time.Second)

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			users := prepUsers(t, db, 1)

			return tcase{
				CancelledContext: true,
				UserID:           users[0],
				ClientID:         prepMCPClient(t, db, now, users[0])[0].ID,
				Err:              assert.AnError,
			}
		},
		"Client of another user": func(t *testing.T, db *DB) tcase {
			users := prepUsers(t, db, 2)

			return tcase{
				UserID:   users[0],
				ClientID: prepMCPClient(t, db, now, users[1])[0].ID,
				Err:      sql.ErrNoRows,
			}
		},
		"Unreadable permissions": func(t *testing.T, db *DB) tcase {
			users := prepUsers(t, db, 1)
			c := prepMCPClient(t, db, now, users[0])[0]

			_, err := db.sql.Exec(`UPDATE oauth_consents SET permissions = '"all"'`)
			require.NoError(t, err)

			return tcase{
				UserID:   users[0],
				ClientID: c.ID,
				Err:      assert.AnError,
			}
		},
		"Successful fetch": func(t *testing.T, db *DB) tcase {
			users := prepUsers(t, db, 2)
			c := prepMCPClient(t, db, now, users...)[1]
			prepMCPClient(t, db, now, users[1])

			return tcase{
				UserID:   users[1],
				ClientID: c.ID,
				Result:   c,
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

			res, err := db.FetchMCPClient(ctx, c.UserID, c.ClientID)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			testutil.AssertFilterEqual(t, c.Result, *res, time.Time{})
		})
	}
}

func Test_agent_UpdateMCPClient(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		UserID           string
		Client           mcp.Client
		Results          map[string]mcp.Client
		Err              error
	}

	now := timeutil.Now().Truncate(time.Second)

	// updated returns the client with a new name and full permissions.
	updated := func(c mcp.Client) mcp.Client {
		c.Name = null.StringFrom("Laptop")
		c.Permissions = mcp.Permissions{
			Documents:   mcp.AccessWrite,
			Tags:        mcp.AccessWrite,
			Variables:   mcp.AccessWrite,
			Hooks:       mcp.AccessWrite,
			DataSources: mcp.AccessRead,
		}

		return c
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Cancelled context": func(t *testing.T, db *DB) tcase {
			users := prepUsers(t, db, 1)
			c := prepMCPClient(t, db, now, users[0])[0]

			return tcase{
				CancelledContext: true,
				UserID:           users[0],
				Client:           updated(c),
				Results:          map[string]mcp.Client{users[0]: c},
				Err:              assert.AnError,
			}
		},
		"Client of another user": func(t *testing.T, db *DB) tcase {
			users := prepUsers(t, db, 2)
			c := prepMCPClient(t, db, now, users[1])[0]

			return tcase{
				UserID:  users[0],
				Client:  updated(c),
				Results: map[string]mcp.Client{users[1]: c},
				Err:     errutil.ErrNotFound,
			}
		},
		"Other users keep their settings": func(t *testing.T, db *DB) tcase {
			users := prepUsers(t, db, 2)
			clients := prepMCPClient(t, db, now, users...)

			return tcase{
				UserID: users[0],
				Client: updated(clients[0]),
				Results: map[string]mcp.Client{
					users[0]: updated(clients[0]),
					users[1]: clients[1],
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

			err := db.UpdateMCPClient(ctx, c.UserID, c.Client)
			testutil.AssertEqualError(t, c.Err, err)

			for userID, want := range c.Results {
				got, ferr := db.FetchMCPClient(t.Context(), userID, want.ID)
				require.NoError(t, ferr)
				testutil.AssertFilterEqual(t, want, *got, time.Time{})
			}
		})
	}
}

func Test_agent_MarkMCPClientUsed(t *testing.T) {
	type tcase struct {
		CancelledContext bool
		LastUsedAt       null.Time
		Result           null.Time
		Err              error
	}

	now := timeutil.Now().Truncate(time.Second)

	cc := map[string]tcase{
		"Cancelled context": {
			CancelledContext: true,
			Err:              assert.AnError,
		},
		"Never used": {
			Result: null.TimeFrom(now),
		},
		"Recent time is kept": {
			LastUsedAt: null.TimeFrom(now.Add(time.Second - mcp.LastUsedInterval)),
			Result:     null.TimeFrom(now.Add(time.Second - mcp.LastUsedInterval)),
		},
		"Older time is replaced": {
			LastUsedAt: null.TimeFrom(now.Add(-mcp.LastUsedInterval)),
			Result:     null.TimeFrom(now),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			users := prepUsers(t, db, 2)
			client := prepMCPClient(t, db, now, users...)[0]

			q, args := db.builder.Update("oauth_consents").
				Set("last_used_at", c.LastUsedAt).
				Where(sq.Eq{"fk_user_id": users[0]}).
				MustSql()

			_, err := db.sql.Exec(q, args...)
			require.NoError(t, err)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if c.CancelledContext {
				cancel()
			}

			err = db.MarkMCPClientUsed(ctx, users[0], client.ID, now)
			testutil.AssertEqualError(t, c.Err, err)

			got, err := db.FetchMCPClient(t.Context(), users[0], client.ID)
			require.NoError(t, err)
			assert.Equal(t, c.Result.Valid, got.LastUsedAt.Valid)
			assert.True(t, c.Result.Time.Equal(got.LastUsedAt.Time))

			other, err := db.FetchMCPClient(t.Context(), users[1], client.ID)
			require.NoError(t, err)
			assert.False(t, other.LastUsedAt.Valid)
		})
	}
}
