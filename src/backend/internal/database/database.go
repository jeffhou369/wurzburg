package database

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

// Connect 建立與 MariaDB 資料庫的連線池並進行健康探測。
func Connect(ctx context.Context, dsn string) (*sql.DB, error) {
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return nil, fmt.Errorf("開啟資料庫連線失敗: %w", err)
	}

	db.SetMaxOpenConns(25)
	db.SetMaxIdleConns(10)
	db.SetConnMaxLifetime(5 * time.Minute)
	db.SetConnMaxIdleTime(2 * time.Minute)

	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	if err := db.PingContext(pingCtx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("資料庫連線探測失敗: %w", err)
	}

	slog.InfoContext(ctx, "已成功建立資料庫連線池")
	return db, nil
}

// ConnectWithRetry 於啟動期間以有限指數退避重試建立資料庫連線池。
// 在 maxWait 時限內依 1s -> 2s -> 4s -> 5s 退避重試並支援 ctx 取消；
// 逾時仍失敗時回傳最後一次錯誤，不進入降級模式。
func ConnectWithRetry(ctx context.Context, dsn string, maxWait time.Duration) (*sql.DB, error) {
	if maxWait <= 0 {
		maxWait = 30 * time.Second
	}
	return connectWithRetry(ctx, maxWait, 1*time.Second, 5*time.Second, func(attemptCtx context.Context) (*sql.DB, error) {
		return Connect(attemptCtx, dsn)
	})
}

func connectWithRetry(
	ctx context.Context,
	maxWait, initialBackoff, maxBackoff time.Duration,
	connectFn func(context.Context) (*sql.DB, error),
) (*sql.DB, error) {
	deadline := time.Now().Add(maxWait)
	backoff := initialBackoff
	if backoff <= 0 {
		backoff = time.Second
	}
	if maxBackoff < backoff {
		maxBackoff = backoff
	}

	var lastErr error
	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			if lastErr != nil {
				return nil, fmt.Errorf("資料庫連線重試遭取消（最後錯誤: %v）: %w", lastErr, err)
			}
			return nil, fmt.Errorf("資料庫連線重試遭取消: %w", err)
		}

		attemptCtx, cancel := context.WithDeadline(ctx, deadline)
		db, err := connectFn(attemptCtx)
		cancel()
		if err == nil {
			return db, nil
		}
		lastErr = err

		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil, fmt.Errorf("已於 %s 內重試 %d 次仍無法連線至資料庫: %w", maxWait.Round(time.Millisecond), attempt, lastErr)
		}

		waitDur := backoff
		if waitDur > remaining {
			waitDur = remaining
		}
		slog.WarnContext(ctx, "啟動期無法連線至 MariaDB，即將退避重試",
			"attempt", attempt,
			"retry_in", waitDur.Round(time.Millisecond).String(),
			"error", lastErr,
		)

		timer := time.NewTimer(waitDur)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, fmt.Errorf("資料庫連線重試遭取消（最後錯誤: %v）: %w", lastErr, ctx.Err())
		case <-timer.C:
		}

		backoff *= 2
		if backoff > maxBackoff {
			backoff = maxBackoff
		}
	}
}
