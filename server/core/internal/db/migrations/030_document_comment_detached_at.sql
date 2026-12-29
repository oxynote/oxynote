-- +goose Up

-- set while a comment has no place left in the document's content.
ALTER TABLE document_comments ADD COLUMN detached_at TIMESTAMP NULL;

-- +goose Down

ALTER TABLE document_comments DROP COLUMN detached_at;
