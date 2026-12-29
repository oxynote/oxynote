-- +goose Up

ALTER TABLE document_comments
	-- what the comment is on, as it last was in the document.
	ADD COLUMN anchor JSONB NULL,
	-- the edit that took the comment's place out of the document.
	ADD COLUMN lost_edit JSONB NULL,
	-- the comments of a deleted branch stay, because the activity log shows
	-- them.
	DROP CONSTRAINT document_comments_fk_branch_id_fkey;

-- +goose Down

DELETE FROM document_comments
WHERE fk_branch_id NOT IN (SELECT id FROM document_branches);

ALTER TABLE document_comments
	DROP COLUMN anchor,
	DROP COLUMN lost_edit,
	ADD CONSTRAINT document_comments_fk_branch_id_fkey
		FOREIGN KEY (fk_branch_id) REFERENCES document_branches (id) ON DELETE CASCADE;
