package oui

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

const ipVendorBatchSize = 500

type ipVendorRow struct {
	id  int64
	mac string
}

// RecomputeExistingIPVendors 以目前字典重算。失敗時保留已提交的批次；可從頭安全重試。
func (s *Service) RecomputeExistingIPVendors(ctx context.Context) error {
	if err := s.beginOperation(ctx); err != nil {
		return err
	}
	defer s.endOperation()
	return s.recomputeExistingIPVendors(ctx)
}

// recomputeExistingIPVendors 必須持有作業閘門，確保所有批次使用同一份字典。
func (s *Service) recomputeExistingIPVendors(ctx context.Context) error {
	if s.db == nil {
		return ctx.Err()
	}
	// 固定掃描上限，避免重算追逐持續新增的 IP；新 IP 由正常採集流程查詢目前字典。
	var maxID int64
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM ip_records`).Scan(&maxID); err != nil {
		return fmt.Errorf("讀取 IP 廠商名稱重算上限失敗: %w", err)
	}

	batch := make([]ipVendorRow, 0, ipVendorBatchSize)
	for lastID := int64(0); lastID < maxID; {
		if err := ctx.Err(); err != nil {
			return err
		}
		var err error
		batch, err = s.readIPVendorBatch(ctx, batch[:0], lastID, maxID)
		if err != nil {
			return fmt.Errorf("讀取 IP 廠商名稱重算批次失敗（id > %d）: %w", lastID, err)
		}
		if len(batch) == 0 {
			break
		}
		if err := s.writeIPVendorBatch(ctx, batch); err != nil {
			return fmt.Errorf("寫入 IP 廠商名稱重算批次失敗（id > %d）: %w", lastID, err)
		}
		lastID = batch[len(batch)-1].id
		if len(batch) < ipVendorBatchSize {
			break
		}
	}
	return ctx.Err()
}

func (s *Service) readIPVendorBatch(ctx context.Context, batch []ipVendorRow, lastID, maxID int64) ([]ipVendorRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, mac_address FROM ip_records
		WHERE id > ? AND id <= ? AND mac_address <> '' ORDER BY id LIMIT ?`, lastID, maxID, ipVendorBatchSize)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var row ipVendorRow
		if err := rows.Scan(&row.id, &row.mac); err != nil {
			return nil, err
		}
		batch = append(batch, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return batch, rows.Close()
}

func (s *Service) writeIPVendorBatch(ctx context.Context, batch []ipVendorRow) error {
	args := make([]any, 0, len(batch)*3)
	for _, row := range batch {
		args = append(args, row.id, row.mac, s.Lookup(row.mac))
	}
	// 由批次資料逐筆以主鍵定位，不從 IP 全表連接。只有 MAC 仍完全相同且廠商不同才更新。
	query := `UPDATE (SELECT CAST(? AS SIGNED) AS ip_id, ? AS mac, ? AS vendor` +
		strings.Repeat(` UNION ALL SELECT CAST(? AS SIGNED), ?, ?`, len(batch)-1) + `) AS batch
		STRAIGHT_JOIN ip_records AS ip FORCE INDEX (PRIMARY) ON ip.id = batch.ip_id
			AND CAST(ip.mac_address AS BINARY) = CAST(batch.mac AS BINARY)
		SET ip.vendor_name = batch.vendor
		WHERE CAST(ip.vendor_name AS BINARY) <> CAST(batch.vendor AS BINARY)`

	// 讀取結果早已關閉；交易內只做單一批次更新，不鎖定讀過的範圍。
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		return err
	}
	return tx.Commit()
}
