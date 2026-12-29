-- +goose Up

-- the old entries do not hold what the new log shows, so it starts empty.
DELETE FROM document_activity_entries;

ALTER TABLE document_activity_entries
	DROP COLUMN target_kind,
	DROP COLUMN target_id,
	DROP COLUMN metadata,
	ADD COLUMN data JSONB NOT NULL,
	-- the entries of a deleted branch stay in the log.
	DROP CONSTRAINT document_activity_entries_fk_branch_id_fkey;

CREATE INDEX document_activity_entries_comment_id_idx
	ON document_activity_entries (fk_document_id, (data -> 'comment' ->> 'id'))
	WHERE category = 'comment';

-- +goose Down

DROP INDEX document_activity_entries_comment_id_idx;

DELETE FROM document_activity_entries;

ALTER TABLE document_activity_entries
	DROP COLUMN data,
	ADD COLUMN target_kind TEXT NULL,
	ADD COLUMN target_id TEXT NULL,
	ADD COLUMN metadata JSONB NOT NULL,
	ADD CONSTRAINT document_activity_entries_fk_branch_id_fkey
		FOREIGN KEY (fk_branch_id) REFERENCES document_branches (id) ON DELETE CASCADE;
