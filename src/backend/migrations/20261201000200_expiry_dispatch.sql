-- +goose Up
-- 開始 SMTP 投遞前保留輪次。異常中止時保留待核對狀態，避免自動重寄。
ALTER TABLE notification_states ADD COLUMN delivery_pending BOOLEAN NOT NULL DEFAULT FALSE;

-- +goose Down
ALTER TABLE notification_states DROP COLUMN delivery_pending;
