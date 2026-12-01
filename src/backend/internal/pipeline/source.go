package pipeline

import (
	"context"
	"database/sql"
	"errors"
)

// LockPollSource 在提交觀測的交易內鎖定該讀取設定。停用、刪除或改過設定的舊結果必須捨棄。
func LockPollSource(ctx context.Context, tx *sql.Tx, switchID, vrfID, revision int64) (bool, error) {
	var enabled bool
	var current int64
	err := tx.QueryRowContext(ctx, `SELECT s.enabled AND v.enabled, v.config_revision FROM switches s
 JOIN vrf_read_configs v ON v.switch_id=s.id WHERE s.id=? AND v.id=? LOCK IN SHARE MODE`, switchID, vrfID).Scan(&enabled, &current)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return enabled && (revision == 0 || revision == current), err
}
