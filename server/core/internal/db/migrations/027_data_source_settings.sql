-- +goose Up

ALTER TABLE data_sources ADD COLUMN settings JSONB NOT NULL DEFAULT '{}';

-- +goose Down

ALTER TABLE data_sources DROP COLUMN settings;
