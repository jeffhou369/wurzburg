package reconciliation

import (
	"context"
	"database/sql"
	"time"
)

type conflictSource struct {
	sw, vrf              int64
	vrfName, ifName, mac string
	first, last          time.Time
}

// 保存同一來源換 MAC 前的最後一筆資料，僅在本輪真的形成衝突時持久化。
func readPreviousSources(ctx context.Context, tx *sql.Tx, vrf int64) (map[int64]conflictSource, error) {
	rows, err := tx.QueryContext(ctx, `SELECT ip_record_id,switch_id,vrf_name,if_name,mac_address,created_at,last_seen_at FROM arp_sightings WHERE vrf_config_id=?`, vrf)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	byIP := make(map[int64]conflictSource)
	for rows.Next() {
		var id int64
		item := conflictSource{vrf: vrf}
		if err := rows.Scan(&id, &item.sw, &item.vrfName, &item.ifName, &item.mac, &item.first, &item.last); err != nil {
			return nil, err
		}
		byIP[id] = item
	}
	return byIP, rows.Err()
}

func saveConflictSources(ctx context.Context, tx *sql.Tx, conflictID, recordID int64, additional []conflictSource) error {
	const save = `INSERT INTO conflict_sources (conflict_id,vrf_config_id,mac_address,switch_name,vrf_name,if_name,first_seen_at,last_seen_at) `
	const update = ` ON DUPLICATE KEY UPDATE first_seen_at=LEAST(conflict_sources.first_seen_at,VALUES(first_seen_at)),last_seen_at=GREATEST(conflict_sources.last_seen_at,VALUES(last_seen_at))`
	if _, err := tx.ExecContext(ctx, save+`SELECT ?,a.vrf_config_id,a.mac_address,s.name,a.vrf_name,a.if_name,a.created_at,a.last_seen_at FROM arp_sightings a JOIN switches s ON s.id=a.switch_id WHERE a.ip_record_id=?`+update, conflictID, recordID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, save+`SELECT ?,p.vrf_config_id,p.mac_address,p.switch_name,p.vrf_name,p.if_name,p.first_seen_at,p.last_seen_at FROM retired_adopted_sources p JOIN ip_records r ON r.id=p.ip_record_id AND r.mac_address=p.mac_address WHERE p.ip_record_id=?`+update, conflictID, recordID); err != nil {
		return err
	}
	for _, a := range additional {
		if _, err := tx.ExecContext(ctx, save+`SELECT ?,?,?,s.name,?,?,?,? FROM switches s WHERE s.id=?`+update, conflictID, a.vrf, a.mac, a.vrfName, a.ifName, a.first, a.last, a.sw); err != nil {
			return err
		}
	}
	return nil
}
