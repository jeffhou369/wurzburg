package notifications

import (
	"context"
	"database/sql"
	"time"

	"github.com/jeffhou369/wurzburg/backend/internal/dedupkey"
)

type expiryState struct{ notified, pending bool }

// 使用當地日期的年、月、日計算日數，不受夏令時間影響。
func calendarDay(t time.Time, loc *time.Location) time.Time {
	y, m, d := t.In(loc).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func dueRound(ip, date string, days, advance, interval, limit int, states map[string]expiryState) int {
	if interval < 1 || limit < 0 || days < -advance {
		return 0
	}
	current := 1
	if days >= 0 {
		current = 2 + days/interval
	}
	// 既有登記從曾成功或嘗試的輪次往後補寄。首次遇到舊資料時，保留原本的排程起點。
	lastSent := 0
	for round := 1; round <= min(current, 2+limit); round++ {
		st, exists := states[dedupkey.Expiry(ip, date, round)]
		if !exists {
			continue
		}
		if st.pending {
			return 0
		}
		if !st.notified {
			return round
		}
		lastSent = round
	}
	if lastSent > 0 {
		if lastSent < min(current, 2+limit) {
			return lastSent + 1
		}
		return 0
	}
	if current > 2+limit {
		return 0
	}
	return current
}

func (s *Service) reserveExpiry(ctx context.Context, items []dueReminderRecord, now time.Time) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	for _, it := range items {
		// 以唯一鍵防止兩個執行者同時投遞，已送達或待核對的鍵保持原狀。
		res, err := tx.ExecContext(ctx, `INSERT INTO notification_states (dedup_key,notif_type,is_notified,delivery_pending,notified_at,updated_at)
     VALUES (?, 'expiry_reminder', FALSE, TRUE, ?, ?)
     ON DUPLICATE KEY UPDATE updated_at=IF(is_notified OR delivery_pending,updated_at,VALUES(updated_at)),
         delivery_pending=IF(is_notified,delivery_pending,TRUE)`, it.DedupKey, now, now)
		if err != nil {
			return false, err
		}
		n, err := res.RowsAffected()
		if err != nil || n == 0 {
			return false, err
		}
	}
	return true, tx.Commit()
}

func (s *Service) finishExpiry(ctx context.Context, items []dueReminderRecord, sent bool, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, it := range items {
		res, err := tx.ExecContext(ctx, `UPDATE notification_states SET delivery_pending=FALSE,is_notified=?,notified_at=?,updated_at=? WHERE dedup_key=? AND delivery_pending=TRUE`, sent, now, now, it.DedupKey)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return sql.ErrNoRows
		}
	}
	return tx.Commit()
}
