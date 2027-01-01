-- +goose Up

-- a new consent starts restricted, until the user's choices are saved.
ALTER TABLE oauth_consents
	ADD COLUMN name TEXT NULL,
	ADD COLUMN permissions JSONB NOT NULL
		DEFAULT '{"documents": "read", "tags": "read", "variables": "read", "hooks": "read", "dataSources": "off"}',
	ADD COLUMN last_used_at TIMESTAMPTZ NULL;

-- every client may read documents. A user who did not approve that has to
-- approve the client again. Its refresh tokens go too, because they would
-- work without the consent.
DELETE FROM oauth_refresh_tokens t
USING oauth_consents c
WHERE t.client_id = c.client_id
	AND t.fk_user_id = c.fk_user_id
	AND c.scopes NOT LIKE '%"documents:read"%';

DELETE FROM oauth_consents
WHERE scopes NOT LIKE '%"documents:read"%';

UPDATE oauth_consents
SET permissions = permissions || '{"documents": "write", "tags": "write", "variables": "write", "hooks": "write"}'
WHERE scopes LIKE '%"documents:write"%';

UPDATE oauth_consents
SET permissions = permissions || '{"dataSources": "read"}'
WHERE scopes LIKE '%"data-sources:read"%';

-- +goose Down

ALTER TABLE oauth_consents
	DROP COLUMN name,
	DROP COLUMN permissions,
	DROP COLUMN last_used_at;
