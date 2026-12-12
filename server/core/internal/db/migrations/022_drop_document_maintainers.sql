-- +goose Up
DROP TABLE document_maintainers;

-- +goose Down
CREATE TABLE document_maintainers (
	fk_document_id TEXT NOT NULL REFERENCES documents ON DELETE CASCADE,
	fk_user_id TEXT NOT NULL REFERENCES users ON DELETE CASCADE,
	fk_organization_id TEXT NOT NULL REFERENCES organizations ON DELETE CASCADE,
	PRIMARY KEY (fk_document_id, fk_user_id)
);
CREATE INDEX document_maintainers_fk_document_id_idx ON document_maintainers (fk_document_id);
