package database

import (
	"context"
	"database/sql"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestConnectWithRetry_RecoversBeforeDeadline(t *testing.T) {
	var attempts atomic.Int32
	fakeDB := &sql.DB{}

	db, err := connectWithRetry(
		context.Background(),
		500*time.Millisecond,
		5*time.Millisecond,
		20*time.Millisecond,
		func(ctx context.Context) (*sql.DB, error) {
			if attempts.Add(1) < 3 {
				return nil, errors.New("connection refused")
			}
			return fakeDB, nil
		},
	)
	if err != nil {
		t.Fatalf("預期第 3 次重試成功，實際錯誤: %v", err)
	}
	if db != fakeDB {
		t.Fatalf("回傳的 DB 實例不符")
	}
	if got := attempts.Load(); got != 3 {
		t.Errorf("預期嘗試 3 次，實際 %d 次", got)
	}
}

func TestConnectWithRetry_FailFastAfterMaxWait(t *testing.T) {
	var attempts atomic.Int32
	start := time.Now()
	_, err := connectWithRetry(
		context.Background(),
		40*time.Millisecond,
		10*time.Millisecond,
		20*time.Millisecond,
		func(ctx context.Context) (*sql.DB, error) {
			attempts.Add(1)
			return nil, errors.New("db unreachable")
		},
	)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("超過最大等待時間應回傳錯誤")
	}
	if attempts.Load() < 2 {
		t.Errorf("預期至少重試多次，實際 %d 次", attempts.Load())
	}
	if elapsed > 300*time.Millisecond {
		t.Errorf("逾時後應立即結束，實際耗時 %v", elapsed)
	}
}

func TestConnectWithRetry_RespectsContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var attempts atomic.Int32
	go func() {
		time.Sleep(15 * time.Millisecond)
		cancel()
	}()

	start := time.Now()
	_, err := connectWithRetry(
		ctx,
		5*time.Second,
		200*time.Millisecond,
		1*time.Second,
		func(ctx context.Context) (*sql.DB, error) {
			attempts.Add(1)
			return nil, errors.New("db down")
		},
	)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("預期回傳 context.Canceled，實際: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Errorf("取消 context 後應立即停止重試，實際耗時 %v", elapsed)
	}
}
