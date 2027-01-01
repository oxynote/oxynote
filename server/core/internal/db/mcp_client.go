package db

import (
	"context"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/jmoiron/sqlx"
	"github.com/oxynote/oxynote/server/core/internal/mcp"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
)

// FetchMCPClients retrieves the MCP clients a user approved, oldest first.
func (a *agent) FetchMCPClients(ctx context.Context, userID string) ([]mcp.Client, error) {
	q, args := a.selectMCPClient(a.builder.Select(), userID).MustSql()

	clients := []mcp.Client{}

	if err := sqlx.SelectContext(ctx, a.sql, &clients, q, args...); err != nil {
		return nil, err
	}

	return clients, nil
}

// FetchMCPClient retrieves one MCP client a user approved.
func (a *agent) FetchMCPClient(ctx context.Context, userID, clientID string) (*mcp.Client, error) {
	q, args := a.selectMCPClient(a.builder.Select(), userID).
		Where(sq.Eq{"oauth_consents.client_id": clientID}).
		Limit(1).
		MustSql()

	var c mcp.Client

	if err := sqlx.GetContext(ctx, a.sql, &c, q, args...); err != nil {
		return nil, err
	}

	return &c, nil
}

// UpdateMCPClient rewrites the name and permissions of an MCP client. A
// client the user has not approved is not found.
func (a *agent) UpdateMCPClient(ctx context.Context, userID string, c mcp.Client) error {
	q, args := a.builder.Update("oauth_consents").
		SetMap(map[string]any{
			"name":        c.Name,
			"permissions": c.Permissions,
		}).
		Where(sq.Eq{
			"client_id":  c.ID,
			"fk_user_id": userID,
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

// MarkMCPClientUsed stores when a user's MCP client was last used. A stored
// time younger than mcp.LastUsedInterval is kept.
func (a *agent) MarkMCPClientUsed(ctx context.Context, userID, clientID string, usedAt time.Time) error {
	q, args := a.builder.Update("oauth_consents").
		Set("last_used_at", usedAt).
		Where(sq.Eq{
			"client_id":  clientID,
			"fk_user_id": userID,
		}).
		Where(sq.Or{
			sq.Eq{"last_used_at": nil},
			sq.LtOrEq{"last_used_at": usedAt.Add(-mcp.LastUsedInterval)},
		}).
		MustSql()

	_, err := a.sql.ExecContext(ctx, q, args...)

	return err
}

// selectMCPClient prepares a SQL select statement for fetching the MCP
// clients a user approved.
func (a *agent) selectMCPClient(b sq.SelectBuilder, userID string) sq.SelectBuilder {
	return b.Columns(
		`oauth_consents.client_id AS "id"`,
		`oauth_consents.id AS "consent_id"`,
		`oauth_consents.name AS "name"`,
		`oauth_clients.name AS "registered_name"`,
		`oauth_consents.permissions AS "permissions"`,
		`oauth_consents.created_at AS "authorized_at"`,
		`oauth_consents.last_used_at AS "last_used_at"`,
	).From("oauth_consents").
		Join("oauth_clients ON oauth_clients.client_id = oauth_consents.client_id").
		Where(sq.Eq{"oauth_consents.fk_user_id": userID}).
		OrderBy("oauth_consents.created_at", "oauth_consents.id")
}
