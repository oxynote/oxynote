-- +goose Up

-- a group grant without the maintainer flag can name single members of
-- the group as maintainers. A row goes away with the grant and with the
-- person's membership of the group.
CREATE TABLE document_group_grant_maintainers (
	fk_document_id TEXT NOT NULL,
	fk_group_id TEXT NOT NULL,
	fk_member_id TEXT NOT NULL,
	PRIMARY KEY (fk_document_id, fk_group_id, fk_member_id),
	FOREIGN KEY (fk_document_id, fk_group_id)
		REFERENCES document_group_grants ON DELETE CASCADE,
	FOREIGN KEY (fk_group_id, fk_member_id)
		REFERENCES access_group_members ON DELETE CASCADE
);
CREATE INDEX document_group_grant_maintainers_fk_group_id_fk_member_id_idx
	ON document_group_grant_maintainers (fk_group_id, fk_member_id);

-- +goose Down

DROP TABLE document_group_grant_maintainers;
