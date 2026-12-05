-- +goose Up

CREATE TABLE access_groups (
	id TEXT PRIMARY KEY,
	fk_organization_id TEXT NOT NULL REFERENCES organizations ON DELETE CASCADE,
	name TEXT NOT NULL,
	created_at TIMESTAMP NOT NULL,
	updated_at TIMESTAMP NOT NULL,
	UNIQUE (fk_organization_id, name)
);

-- a membership points at the organization_members row, so removing someone
-- from the organization drops them from every group.
CREATE TABLE access_group_members (
	fk_group_id TEXT NOT NULL REFERENCES access_groups ON DELETE CASCADE,
	fk_member_id TEXT NOT NULL REFERENCES organization_members ON DELETE CASCADE,
	PRIMARY KEY (fk_group_id, fk_member_id)
);
CREATE INDEX access_group_members_fk_member_id_idx ON access_group_members (fk_member_id);

-- +goose Down

DROP TABLE access_group_members;
DROP TABLE access_groups;
