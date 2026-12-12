package accounts

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type passwordState struct {
	hash           string
	requiresChange bool
}

var errPasswordStateChanged = errors.New("密碼狀態已變更")

// changePassword 提交已驗證的密碼變更，以帳號鎖序列化改密、重設與本機工作階段核發。
func (h *Handler) changePassword(ctx context.Context, userID, sessionID int64, expected passwordState, newHash string) error {
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var current passwordState
	err = tx.QueryRowContext(ctx,
		`SELECT password_hash, requires_password_change FROM users WHERE id = ? AND auth_source = 'local' AND enabled = TRUE FOR UPDATE`, userID,
	).Scan(&current.hash, &current.requiresChange)
	if err != nil {
		return err
	}

	// 保留的必須是這個帳號當下仍有效的工作階段，不可依賴中介層稍早讀取的狀態。
	var absolute, idle time.Time
	err = tx.QueryRowContext(ctx, `SELECT expires_at, idle_timeout_at FROM sessions WHERE id = ? AND user_id = ? FOR UPDATE`, sessionID, userID).
		Scan(&absolute, &idle)
	if err != nil {
		return err
	}
	now := h.clock.Now()
	if !now.Before(absolute) || !now.Before(idle) {
		return sql.ErrNoRows
	}
	// 舊密碼比對與新雜湊計算在鎖外進行；鎖定後必須確認其依據未變更，包括首次改密旗標。
	if current != expected {
		return errPasswordStateChanged
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE users SET password_hash = ?, requires_password_change = FALSE, updated_at = ? WHERE id = ?`, newHash, now, userID,
	); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ? AND id <> ?`, userID, sessionID); err != nil {
		return err
	}
	return tx.Commit()
}
