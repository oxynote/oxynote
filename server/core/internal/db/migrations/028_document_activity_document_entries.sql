-- +goose Up

-- an entry about the whole document, such as an access change, has no
-- branch, and every branch's log holds it.
ALTER TABLE document_activity_entries ALTER COLUMN fk_branch_id DROP NOT NULL;

-- the log is read by document, because an index that starts with the branch
-- finds the entries without one in every document.
CREATE INDEX document_activity_entries_document_id_created_at_idx ON document_activity_entries (fk_document_id, created_at DESC, id DESC);
CREATE INDEX document_activity_entries_document_id_category_created_at_idx ON document_activity_entries (fk_document_id, category, created_at DESC, id DESC);
DROP INDEX document_activity_entries_fk_document_id_idx;
DROP INDEX document_activity_entries_fk_branch_id_category_created_at_idx;

-- +goose Down

DELETE FROM document_activity_entries WHERE fk_branch_id IS NULL;

CREATE INDEX document_activity_entries_fk_branch_id_category_created_at_idx ON document_activity_entries (fk_branch_id, category, created_at DESC, id DESC);
CREATE INDEX document_activity_entries_fk_document_id_idx ON document_activity_entries (fk_document_id);
DROP INDEX document_activity_entries_document_id_category_created_at_idx;
DROP INDEX document_activity_entries_document_id_created_at_idx;

ALTER TABLE document_activity_entries ALTER COLUMN fk_branch_id SET NOT NULL;
