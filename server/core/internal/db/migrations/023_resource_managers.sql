-- +goose Up

CREATE TABLE resource_member_managers (
	resource TEXT NOT NULL CHECK (resource IN ('tags', 'variables', 'data-sources')),
	fk_member_id TEXT NOT NULL REFERENCES organization_members ON DELETE CASCADE,
	PRIMARY KEY (resource, fk_member_id)
);
CREATE INDEX resource_member_managers_fk_member_id_idx ON resource_member_managers (fk_member_id);

CREATE TABLE resource_group_managers (
	resource TEXT NOT NULL CHECK (resource IN ('tags', 'variables', 'data-sources')),
	fk_group_id TEXT NOT NULL REFERENCES access_groups ON DELETE CASCADE,
	PRIMARY KEY (resource, fk_group_id)
);
CREATE INDEX resource_group_managers_fk_group_id_idx ON resource_group_managers (fk_group_id);

-- +goose Down

DROP TABLE resource_group_managers;
DROP TABLE resource_member_managers;
