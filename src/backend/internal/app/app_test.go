package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jeffhou369/wurzburg/backend/internal/auth"
	"github.com/jeffhou369/wurzburg/backend/internal/clock"
	"github.com/jeffhou369/wurzburg/backend/internal/scheduler"
)

func TestModulesWait_CompletesAfterLoopsExit(t *testing.T) {
	m := &Modules{}
	ctx, cancel := context.WithCancel(t.Context())

	var completed atomic.Int32
	loop := func(loopCtx context.Context) {
		<-loopCtx.Done()
		time.Sleep(15 * time.Millisecond)
		completed.Add(1)
	}

	m.startLoops(ctx, loop, loop, loop)
	cancel()

	waitCtx, waitCancel := context.WithTimeout(t.Context(), time.Second)
	defer waitCancel()
	if err := m.Wait(waitCtx); err != nil {
		t.Fatalf("預期 Wait 正常結束，實際錯誤: %v", err)
	}
	if got := completed.Load(); got != 3 {
		t.Fatalf("預期 3 個背景迴圈均完成收尾，實際 %d", got)
	}
}

func TestModulesWait_TimesOutIfLoopStalls(t *testing.T) {
	m := &Modules{}
	release := make(chan struct{})
	defer close(release)

	m.startLoops(t.Context(), func(context.Context) {
		<-release
	})

	waitCtx, waitCancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer waitCancel()
	if err := m.Wait(waitCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("預期回傳 DeadlineExceeded，實際: %v", err)
	}
}

func TestModulesWait_NoLoopsStartedReturnsImmediately(t *testing.T) {
	m := &Modules{}
	if err := m.Wait(t.Context()); err != nil {
		t.Fatalf("未啟動背景迴圈時 Wait 應立即回傳 nil，實際: %v", err)
	}
}

func TestModulesWait_DoesNotRegisterMoreLoopsOnceWaiting(t *testing.T) {
	m := &Modules{}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started := make(chan struct{}, 1)
	loop := func(ctx context.Context) {
		started <- struct{}{}
		<-ctx.Done()
	}
	done := m.startLoops(ctx, loop)
	waitCtx, stopWaiting := context.WithTimeout(t.Context(), time.Second)
	defer stopWaiting()
	select {
	case <-started:
	case <-waitCtx.Done():
		t.Fatal("背景迴圈未啟動")
	}

	results := make(chan error, 2)
	for range 2 {
		go func() { results <- m.Wait(waitCtx) }()
	}
	if nextDone := m.startLoops(ctx, loop); nextDone != done {
		t.Error("不應重複登錄背景迴圈或更換完成訊號")
	}
	cancel()
	for range 2 {
		if err := <-results; err != nil {
			t.Fatalf("重複等待應共用完成訊號，實際: %v", err)
		}
	}
	select {
	case <-started:
		t.Error("背景迴圈不得啟動第二次")
	default:
	}
}

func TestModulesWait_WaitsForAcceptedManualSync(t *testing.T) {
	clk := &syncFinishClock{
		Clock:     clock.NewRealClock(),
		finishing: make(chan struct{}),
		release:   make(chan struct{}),
	}
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(clk.release) }) }
	defer release()

	// 用正式的同步端點受理工作；不需要資料庫，透過既有時鐘接點停在輪次收尾階段。
	sched := scheduler.New(nil, clk, nil, nil, nil, nil, nil)
	m := &Modules{Scheduler: sched}
	router := chi.NewRouter()
	sched.RegisterRoutes(router)
	req := httptest.NewRequest(http.MethodPost, "/sync/trigger", nil)
	req = req.WithContext(auth.WithUser(t.Context(), &auth.User{Role: "admin"}))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("手動同步應已受理，實際狀態碼 %d", rec.Code)
	}

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	select {
	case <-clk.finishing:
	case <-ctx.Done():
		t.Fatal("手動同步未進入收尾階段")
	}
	waitCtx, stopWaiting := context.WithTimeout(ctx, 30*time.Millisecond)
	defer stopWaiting()
	if err := m.Wait(waitCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("手動同步尚未收尾時，等待不得提前成功")
	}
	release()
	if err := m.Wait(ctx); err != nil {
		t.Fatalf("手動同步收尾後應能完成關閉，實際: %v", err)
	}
}

type syncFinishClock struct {
	clock.Clock
	finishing chan struct{}
	release   chan struct{}
}

func (c *syncFinishClock) Now() time.Time {
	close(c.finishing)
	<-c.release
	return c.Clock.Now()
}
