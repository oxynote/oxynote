-- +goose Up

ALTER TABLE access_groups ADD COLUMN image TEXT;

-- +goose Down

ALTER TABLE access_groups DROP COLUMN image;
