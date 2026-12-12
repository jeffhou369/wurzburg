package accounts

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jeffhou369/wurzburg/backend/internal/clock"
)

func TestRateLimiterCleanupPreservesActiveWindow(t *testing.T) {
	clk := clock.NewTestClock(time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC))
	limiter := NewRateLimiter(clk, 3, time.Minute)
	if !limiter.Allow("expired") || !limiter.Allow("active") {
		t.Fatal("起始嘗試應可用")
	}
	clk.Advance(30 * time.Second)
	if !limiter.Allow("active") || !limiter.Allow("active") {
		t.Fatal("活躍來源應用完視窗內限額")
	}
	clk.Advance(30 * time.Second)

	start := make(chan struct{})
	var wg sync.WaitGroup
	var allowed atomic.Int32
	wg.Go(func() {
		<-start
		limiter.Cleanup()
	})
	for range 32 {
		wg.Go(func() {
			<-start
			if limiter.Allow("active") {
				allowed.Add(1)
			}
		})
	}
	close(start)
	wg.Wait()

	if _, exists := limiter.attempts["expired"]; exists {
		t.Error("視窗截止當秒應回收沒有新嘗試的來源")
	}
	if got := allowed.Load(); got != 1 {
		t.Errorf("不能重設活躍來源的計數，並行取用預期只允許 1 次，實際 %d 次", got)
	}
	limiter.Cleanup()
	if limiter.Allow("active") {
		t.Fatal("清理後已用完的限額仍應生效")
	}
	clk.Advance(time.Minute)
	limiter.Cleanup()
	if len(limiter.attempts) != 0 || !limiter.Allow("active") {
		t.Fatal("所有嘗試離開視窗後應回收鍵，下一次嘗試才可重建")
	}
}
