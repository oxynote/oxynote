-- +goose Up

-- core locks the organization before it changes the tree, so two siblings
-- never take the same position.
ALTER TABLE documents DROP CONSTRAINT documents_sort_index_key;

-- +goose Down

ALTER TABLE documents ADD CONSTRAINT documents_sort_index_key
	UNIQUE NULLS NOT DISTINCT (fk_organization_id, fk_parent_id, sort_index) DEFERRABLE;
