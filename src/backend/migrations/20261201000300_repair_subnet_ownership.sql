-- +goose Up
-- 舊版新增較長前綴時沒有更新既有 IP 的歸屬。只搬移仍可納管的位址，保留所有登記與歷程。
UPDATE ip_records AS r
JOIN subnets AS s ON s.id = (
    SELECT candidate.id FROM subnets AS candidate
    WHERE (INET_ATON(r.ip_address) >> (32 - CAST(SUBSTRING_INDEX(candidate.cidr, '/', -1) AS UNSIGNED))) =
          (INET_ATON(SUBSTRING_INDEX(candidate.cidr, '/', 1)) >> (32 - CAST(SUBSTRING_INDEX(candidate.cidr, '/', -1) AS UNSIGNED)))
    ORDER BY CAST(SUBSTRING_INDEX(candidate.cidr, '/', -1) AS UNSIGNED) DESC
    LIMIT 1
)
SET r.subnet_id = s.id
WHERE r.subnet_id <> s.id AND s.state = 'managed'
  AND NOT EXISTS (SELECT 1 FROM subnet_gateways g WHERE g.ip_address = r.ip_address)
  AND NOT EXISTS (SELECT 1 FROM exclusion_ranges e WHERE e.subnet_id = s.id
                  AND INET_ATON(r.ip_address) BETWEEN INET_ATON(e.start_ip) AND INET_ATON(e.end_ip));

-- +goose Down
-- 舊歸屬與之後的合法網段異動無法區分，降版時保留已修正的關聯。
SELECT 1;
