-- +goose Up
ALTER TABLE vrf_read_configs ADD COLUMN poll_attempt_owner BINARY(16) NULL DEFAULT NULL;

-- +goose Down
ALTER TABLE vrf_read_configs DROP COLUMN poll_attempt_owner;
