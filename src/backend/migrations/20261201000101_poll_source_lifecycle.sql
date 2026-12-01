-- +goose Up
-- 整併在多筆交易中提交；獨立鎖列保護讀取設定切換，不與觀測的外鍵檢查爭用。
CREATE TABLE poll_config_guard (id TINYINT PRIMARY KEY) ENGINE=InnoDB;
INSERT INTO poll_config_guard(id) VALUES(1);

ALTER TABLE vrf_read_configs ADD COLUMN config_revision BIGINT NOT NULL DEFAULT 1;

ALTER TABLE ip_records ADD COLUMN offline_since TIMESTAMP NULL DEFAULT NULL;
-- 舊版從未為部分停用操作留下離線事件。無法證明起點時，保守地從升級時開始保留。
UPDATE ip_records r SET offline_since = COALESCE(
    (SELECT IF(e.event_type = 'offline', e.occurred_at, NULL) FROM ip_events e
     WHERE e.ip_record_id = r.id AND e.event_type IN ('online', 'offline')
     ORDER BY e.occurred_at DESC, e.id DESC LIMIT 1), CURRENT_TIMESTAMP)
WHERE r.presence = 'offline';

ALTER TABLE subnet_gateways ADD COLUMN vrf_config_id BIGINT NULL;
UPDATE subnet_gateways g JOIN vrf_read_configs v ON g.switch_id=v.switch_id AND g.vrf_name=v.vrf_name
SET g.vrf_config_id=v.id;
DELETE FROM subnet_gateways WHERE vrf_config_id IS NULL;
ALTER TABLE subnet_gateways ADD INDEX idx_gateway_subnet (subnet_id),
    DROP INDEX uq_subnet_gateway_ip,
    ADD UNIQUE KEY uq_gateway_source (subnet_id, ip_address, vrf_config_id),
    ADD CONSTRAINT fk_gateway_vrf FOREIGN KEY (vrf_config_id) REFERENCES vrf_read_configs(id) ON DELETE CASCADE;

-- 保存已撤下之採信 MAC 最後可證明的來源，供離線後換 MAC 的衝突使用。
-- 同一 IP／來源／介面只保留一筆。實際衝突會將相關資料另存為當次快照。
CREATE TABLE retired_adopted_sources (
    ip_record_id BIGINT NOT NULL,
    vrf_config_id BIGINT NOT NULL,
    mac_address VARCHAR(20) NOT NULL,
    switch_name VARCHAR(100) NOT NULL,
    vrf_name VARCHAR(100) NOT NULL,
    if_name VARCHAR(100) NOT NULL,
    first_seen_at TIMESTAMP NOT NULL,
    last_seen_at TIMESTAMP NOT NULL,
    PRIMARY KEY (ip_record_id, vrf_config_id, if_name),
    FOREIGN KEY (ip_record_id) REFERENCES ip_records(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE conflict_sources (
    conflict_id BIGINT NOT NULL,
    vrf_config_id BIGINT NOT NULL,
    mac_address VARCHAR(20) NOT NULL,
    switch_name VARCHAR(150) NOT NULL,
    vrf_name VARCHAR(100) NOT NULL,
    if_name VARCHAR(100) NOT NULL,
    first_seen_at TIMESTAMP NOT NULL,
    last_seen_at TIMESTAMP NOT NULL,
    PRIMARY KEY (conflict_id, vrf_config_id, mac_address, if_name),
    FOREIGN KEY (conflict_id) REFERENCES ip_conflicts(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
-- 只回填仍可證明的觀測；舊觀測 created_at 可能早於最近一次換 MAC。
INSERT INTO conflict_sources
SELECT c.id, a.vrf_config_id, a.mac_address, s.name, a.vrf_name, a.if_name, a.last_seen_at, a.last_seen_at
FROM ip_conflicts c JOIN arp_sightings a ON a.ip_record_id=c.ip_record_id
JOIN switches s ON s.id=a.switch_id
WHERE c.status <> 'resolved' AND JSON_CONTAINS(c.conflict_macs, JSON_QUOTE(a.mac_address));
UPDATE arp_sightings SET created_at=last_seen_at;

-- +goose StatementBegin
CREATE TRIGGER retain_retired_adopted_mac BEFORE DELETE ON arp_sightings
FOR EACH ROW
BEGIN
    INSERT INTO retired_adopted_sources
        (ip_record_id,vrf_config_id,mac_address,switch_name,vrf_name,if_name,first_seen_at,last_seen_at)
    SELECT OLD.ip_record_id,OLD.vrf_config_id,OLD.mac_address,s.name,OLD.vrf_name,
           OLD.if_name,OLD.created_at,OLD.last_seen_at
    FROM switches s JOIN ip_records r ON r.id=OLD.ip_record_id AND r.mac_address=OLD.mac_address
    WHERE s.id=OLD.switch_id
    ON DUPLICATE KEY UPDATE
        first_seen_at=IF(retired_adopted_sources.mac_address=VALUES(mac_address),
                         LEAST(retired_adopted_sources.first_seen_at,VALUES(first_seen_at)),VALUES(first_seen_at)),
        last_seen_at=VALUES(last_seen_at),mac_address=VALUES(mac_address),
        vrf_name=VALUES(vrf_name),switch_name=VALUES(switch_name);
END;
-- +goose StatementEnd

-- +goose Down
DROP TABLE poll_config_guard;
DROP TRIGGER retain_retired_adopted_mac;
DROP TABLE retired_adopted_sources;
DROP TABLE conflict_sources;
DELETE g FROM subnet_gateways g JOIN subnet_gateways older
    ON g.subnet_id=older.subnet_id AND g.ip_address=older.ip_address AND g.id>older.id;
ALTER TABLE subnet_gateways DROP FOREIGN KEY fk_gateway_vrf, DROP INDEX uq_gateway_source,
    DROP COLUMN vrf_config_id, ADD UNIQUE KEY uq_subnet_gateway_ip (subnet_id, ip_address);
ALTER TABLE subnet_gateways DROP INDEX idx_gateway_subnet;
ALTER TABLE ip_records DROP COLUMN offline_since;
ALTER TABLE vrf_read_configs DROP COLUMN config_revision;
