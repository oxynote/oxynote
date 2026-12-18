-- +goose Up

-- a document with everyone_access set owns its access rules. A document
-- without it takes the rules of its nearest ancestor that has them.
ALTER TABLE documents ADD COLUMN everyone_access TEXT
	CHECK (everyone_access IN ('hidden', 'viewer', 'editor'));

CREATE TABLE document_member_grants (
	fk_document_id TEXT NOT NULL REFERENCES documents ON DELETE CASCADE,
	fk_member_id TEXT NOT NULL REFERENCES organization_members ON DELETE CASCADE,
	role TEXT NOT NULL CHECK (role IN ('viewer', 'editor', 'admin')),
	maintainer BOOLEAN NOT NULL,
	CHECK (role <> 'viewer' OR NOT maintainer),
	PRIMARY KEY (fk_document_id, fk_member_id)
);
CREATE INDEX document_member_grants_fk_member_id_idx ON document_member_grants (fk_member_id);

CREATE TABLE document_group_grants (
	fk_document_id TEXT NOT NULL REFERENCES documents ON DELETE CASCADE,
	fk_group_id TEXT NOT NULL REFERENCES access_groups ON DELETE CASCADE,
	role TEXT NOT NULL CHECK (role IN ('viewer', 'editor', 'admin')),
	maintainer BOOLEAN NOT NULL,
	CHECK (role <> 'viewer' OR NOT maintainer),
	PRIMARY KEY (fk_document_id, fk_group_id)
);
CREATE INDEX document_group_grants_fk_group_id_idx ON document_group_grants (fk_group_id);

-- +goose Down

DROP TABLE document_group_grants;
DROP TABLE document_member_grants;
ALTER TABLE documents DROP COLUMN everyone_access;
