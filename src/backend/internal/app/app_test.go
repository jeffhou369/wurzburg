package app

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestModulesWait_CompletesAfterLoopsExit(t *testing.T) {
	m := &Modules{}
	ctx, cancel := context.WithCancel(context.Background())

	var completed atomic.Int32
	loop := func(loopCtx context.Context) {
		<-loopCtx.Done()
		time.Sleep(15 * time.Millisecond)
		completed.Add(1)
	}

	m.startLoops(ctx, loop, loop, loop)
	cancel()

	waitCtx, waitCancel := context.WithTimeout(context.Background(), time.Second)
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

	m.startLoops(context.Background(), func(context.Context) {
		<-release
	})

	waitCtx, waitCancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer waitCancel()
	if err := m.Wait(waitCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("預期回傳 DeadlineExceeded，實際: %v", err)
	}
}

func TestModulesWait_NoLoopsStartedReturnsImmediately(t *testing.T) {
	m := &Modules{}
	if err := m.Wait(context.Background()); err != nil {
		t.Fatalf("未啟動背景迴圈時 Wait 應立即回傳 nil，實際: %v", err)
	}
}
