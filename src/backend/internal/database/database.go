package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

var errInvalidDSN = errors.New("資料庫連線設定無效，請檢查資料庫環境變數")

// Connect 建立與 MariaDB 資料庫的連線池並進行健康探測。
func Connect(ctx context.Context, dsn string) (*sql.DB, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		// 不轉傳驅動程式的原始錯誤，避免將連線設定寫進啟動日誌。
		return nil, errInvalidDSN
	}

	db.SetMaxOpenConns(25)
	db.SetMaxIdleConns(10)
	db.SetConnMaxLifetime(5 * time.Minute)
	db.SetConnMaxIdleTime(2 * time.Minute)

	if err := pingDB(ctx, db); err != nil {
		return nil, err
	}
	slog.InfoContext(ctx, "已成功建立資料庫連線池")
	return db, nil
}

// pingDB 將連線池的所有權交給呼叫端；探測失敗或取消時則負責關閉。
func pingDB(ctx context.Context, db *sql.DB) error {
	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	err := db.PingContext(pingCtx)
	if ctxErr := pingCtx.Err(); ctxErr != nil {
		_ = db.Close()
		return fmt.Errorf("資料庫連線探測未完成: %w", ctxErr)
	}
	if err != nil {
		_ = db.Close()
		return errors.New("資料庫連線探測失敗，請檢查 MariaDB 狀態及資料庫連線設定")
	}
	return nil
}

// ConnectWithRetry 於啟動期間以有限指數退避重試建立資料庫連線池。
// maxWait 涵蓋每次連線探測和 1、2、4、5 秒的退避等待；ctx 取消時也會停止。
// 設定無法解析或逾時仍未連線時回傳錯誤，不進入降級模式。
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
	retryCtx, cancel := context.WithTimeout(ctx, maxWait)
	defer cancel()
	deadline, _ := retryCtx.Deadline()
	backoff := initialBackoff
	if backoff <= 0 {
		backoff = time.Second
	}
	maxBackoff = max(backoff, maxBackoff)

	attempts := 0
	for retryCtx.Err() == nil && time.Until(deadline) > 0 {
		attempts++
		db, err := connectFn(retryCtx)
		// 探測與逾時／取消同時發生時，不將晚到的連線池交給應用程式。
		if err == nil && retryCtx.Err() == nil && time.Until(deadline) > 0 {
			return db, nil
		}
		if db != nil {
			_ = db.Close()
		}
		if retryCtx.Err() != nil || time.Until(deadline) <= 0 {
			break
		}
		if errors.Is(err, errInvalidDSN) {
			return nil, errInvalidDSN
		}

		slog.WarnContext(ctx, "啟動期無法連線至 MariaDB，正在退避等待",
			"attempt", attempts,
			"backoff", backoff.String(),
		)
		timer := time.NewTimer(backoff)
		select {
		case <-retryCtx.Done():
			timer.Stop()
		case <-timer.C:
		}
		backoff += min(backoff, maxBackoff-backoff)
	}

	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("資料庫連線重試中止: %w", err)
	}
	return nil, fmt.Errorf("資料庫連線在 %s 內嘗試 %d 次仍未成功，請檢查 MariaDB 狀態及資料庫連線設定: %w",
		maxWait, attempts, context.DeadlineExceeded)
}
