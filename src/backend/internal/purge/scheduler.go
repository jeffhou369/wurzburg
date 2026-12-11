package purge

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/jeffhou369/wurzburg/backend/internal/clock"
)

// MaintenanceScheduler 在既有背景迴圈清理工作階段與登入限流，並依園區日期清除未登記離線紀錄。
type MaintenanceScheduler struct {
	service          *Service
	clock            clock.Clock
	mu               sync.Mutex
	lastDay          string
	cleanupLoginRate func()
}

func NewMaintenanceScheduler(service *Service, clk clock.Clock) *MaintenanceScheduler {
	if clk == nil {
		clk = clock.NewRealClock()
	}
	return &MaintenanceScheduler{service: service, clock: clk}
}

// SetLoginRateCleanup 接上同一服務的登入限流清理，不另開背景迴圈。
func (s *MaintenanceScheduler) SetLoginRateCleanup(cleanup func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanupLoginRate = cleanup
}

func (s *MaintenanceScheduler) Tick(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.cleanupLoginRate != nil {
		s.cleanupLoginRate()
	}
	if s.service == nil {
		return nil
	}
	// 工作階段每輪處理一批；不受 IP 清除開關、園區日期或前一輪失敗影響。
	sessionErr := s.service.cleanupExpiredSessions(ctx)
	return errors.Join(sessionErr, s.tickIPPurge(ctx))
}

func (s *MaintenanceScheduler) tickIPPurge(ctx context.Context) error {
	tz, err := s.service.settings.Get(ctx, "timezone")
	if err != nil {
		return err
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return err
	}
	day := s.clock.Now().In(loc).Format("2006-01-02")
	if s.lastDay == day {
		return nil
	}
	if _, err := s.service.RunAutoPurge(ctx); err != nil {
		return err
	}
	s.lastDay = day
	return nil
}

func (s *MaintenanceScheduler) StartBackgroundLoop(ctx context.Context) {
	// 啟動時即補做今日維護；失敗時由下一次 tick 重試。
	run := func() {
		if err := s.Tick(ctx); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "自動清除失敗，將於下次維護檢查重試", "error", err)
		}
	}
	run()
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			run()
		}
	}
}
