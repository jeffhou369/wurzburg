package oui

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

const entryBatchSize = 500

// saveEntries 必須持有作業閘門。字典與匯入紀錄共用同一筆交易，任何一批失敗都不發布新版本。
func (s *Service) saveEntries(ctx context.Context, version, filename, importedBy string, entries []Entry) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `DELETE FROM oui_entries`); err != nil {
		return fmt.Errorf("清除舊 OUI 字典失敗: %w", err)
	}

	now := s.clock.Now()
	args := make([]any, 0, entryBatchSize*4)
	for batch := range slices.Chunk(entries, entryBatchSize) {
		args = args[:0]
		for _, e := range batch {
			args = append(args, e.Prefix, e.PrefixLength, e.VendorName, now)
		}
		// 不重排自訂資料列；同前綴同長度仍由最後一列覆蓋，與記憶體索引一致。
		query := `INSERT INTO oui_entries (prefix, prefix_length, vendor_name, created_at) VALUES (?, ?, ?, ?)` +
			strings.Repeat(`, (?, ?, ?, ?)`, len(batch)-1) + ` ON DUPLICATE KEY UPDATE vendor_name = VALUES(vendor_name)`
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			return fmt.Errorf("批次寫入 OUI 字典失敗: %w", err)
		}
	}

	// 保留自訂格式原本的匯入筆數語意；IEEE 資料列已依指派前綴合併。
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO oui_imports (version, filename, imported_by, entry_count, imported_at) VALUES (?, ?, ?, ?, ?)`,
		version, filename, importedBy, len(entries), now,
	); err != nil {
		return fmt.Errorf("記錄 OUI 匯入版本失敗: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交 OUI 字典與匯入版本失敗: %w", err)
	}
	return nil
}
