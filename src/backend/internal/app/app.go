// Package app 組裝 Würzburg 的全部功能模組。
//
// 正式執行檔（cmd/wurzburg）與端到端測試使用同一份組裝：真正的 SNMP 採集、SMTP 寄信、AD／RADIUS 驗證，
// 差別只在時鐘與背景迴圈——正式環境以實際時間驅動背景迴圈，測試則推進測試時鐘後直接觸發到期工作。
package app

import (
	"context"
	"crypto/x509"
	"database/sql"
	"log/slog"
	"sync"

	"github.com/jeffhou369/wurzburg/backend/internal/accounts"
	"github.com/jeffhou369/wurzburg/backend/internal/audit"
	"github.com/jeffhou369/wurzburg/backend/internal/authsource"
	"github.com/jeffhou369/wurzburg/backend/internal/clock"
	"github.com/jeffhou369/wurzburg/backend/internal/collector"
	"github.com/jeffhou369/wurzburg/backend/internal/conflicts"
	"github.com/jeffhou369/wurzburg/backend/internal/dashboard"
	"github.com/jeffhou369/wurzburg/backend/internal/iprecords"
	"github.com/jeffhou369/wurzburg/backend/internal/mailer"
	"github.com/jeffhou369/wurzburg/backend/internal/notifications"
	"github.com/jeffhou369/wurzburg/backend/internal/oui"
	"github.com/jeffhou369/wurzburg/backend/internal/pipeline"
	"github.com/jeffhou369/wurzburg/backend/internal/purge"
	"github.com/jeffhou369/wurzburg/backend/internal/reconciliation"
	"github.com/jeffhou369/wurzburg/backend/internal/scheduler"
	"github.com/jeffhou369/wurzburg/backend/internal/server"
	"github.com/jeffhou369/wurzburg/backend/internal/subnets"
	"github.com/jeffhou369/wurzburg/backend/internal/switches"
	"github.com/jeffhou369/wurzburg/backend/internal/wizard"
)

// Modules 是組裝完成的功能模組中，需要由外部驅動的排程入口。
type Modules struct {
	// Scheduler 的 RunCycle 執行一輪 SNMP 輪詢。
	Scheduler *scheduler.Scheduler
	// Notifications 的 Tick 依時鐘觸發到期的通知工作（未登記彙整、每週總表、到期催認）。
	Notifications *notifications.SchedulerTracker
	// Maintenance 的 Tick 清理工作階段與登入限流，並依園區日期觸發 IP 紀錄自動清除。
	Maintenance *purge.MaintenanceScheduler

	loopsOnce sync.Once
	loopsDone chan struct{}
}

// Mount 建立所有業務功能模組並把路由掛載到 srv。
func Mount(ctx context.Context, srv *server.Server, db *sql.DB, clk clock.Clock) *Modules {
	return MountWithADRoots(ctx, srv, db, clk, nil)
}

// MountWithADRoots 可指定此執行個體信任的目錄服務憑證；正式環境預設沿用系統信任庫。
// ctx 也是輪詢排程器的服務生命週期，即使未啟動定時迴圈也適用。
func MountWithADRoots(ctx context.Context, srv *server.Server, db *sql.DB, clk clock.Clock, roots *x509.CertPool) *Modules {
	ouiSvc := oui.NewService(db, clk, srv.Audit)
	if err := ouiSvc.EnsureLoaded(ctx); err != nil {
		slog.Warn("初始化本地 OUI 資料庫失敗", "error", err)
	}

	authSrcMgr := authsource.NewDynamicManager(db, srv.Settings, srv.Audit)
	authSrcMgr.ADRoots = roots
	accountsHandler := accounts.NewHandler(db, clk, srv.Sessions, srv.Settings, srv.Audit, authSrcMgr)
	auditHandler := audit.NewHandler(db)
	purgeSvc := purge.NewService(db, clk, srv.Settings, srv.Audit)

	scopeSvc := subnets.NewScopeService(db, clk, srv.Audit, "")
	resolver := subnets.NewResolver(db)
	reconcileSvc := reconciliation.NewService(db, clk, srv.Settings, resolver, ouiSvc)
	conflictsHandler := conflicts.NewHandler(db, clk, srv.Audit, ouiSvc)

	snmpCol := collector.NewSNMPCollector(clk)
	switchesHandler := switches.NewHandler(db, clk, srv.Cipher, srv.Audit, snmpCol)
	pipe := pipeline.New(scopeSvc, reconcileSvc)
	sched := scheduler.NewWithContext(ctx, db, clk, srv.Cipher, srv.Settings, srv.Audit, snmpCol, pipe)
	dashHandler := dashboard.NewHandler(db, clk, sched)
	ipHandler := iprecords.NewHandler(db, clk, srv.Settings, srv.Audit)

	smtpMailer := mailer.NewSMTPMailer(db, clk, srv.Settings)
	mailHandler := mailer.NewHandler(db, clk, srv.Settings, srv.Audit, smtpMailer)
	notifSvc := notifications.NewService(db, clk, srv.Settings, srv.Audit, smtpMailer)
	notifTracker := notifications.NewSchedulerTracker(notifSvc)
	wizardHandler := wizard.NewHandler(db, clk, srv.Settings, srv.Audit)

	srv.Mount(
		accountsHandler,
		authSrcMgr,
		auditHandler,
		ouiSvc,
		purgeSvc,
		switchesHandler,
		sched,
		scopeSvc,
		conflictsHandler,
		dashHandler,
		ipHandler,
		mailHandler,
		wizardHandler,
	)

	maintenance := purge.NewMaintenanceScheduler(purgeSvc, clk)
	maintenance.SetLoginRateCleanup(accountsHandler.CleanupLoginRateLimits)
	return &Modules{
		Scheduler:     sched,
		Notifications: notifTracker,
		Maintenance:   maintenance,
	}
}

// StartBackgroundLoops 啟動以實際時間驅動的背景迴圈：每 3 分鐘一輪 SNMP 輪詢，另有通知排程與定期維護（含工作階段清理與每日 IP 紀錄自動清除）。
// 各迴圈在 ctx 結束時停止，可透過 Wait 等待全部背景任務安全收束。
func (m *Modules) StartBackgroundLoops(ctx context.Context) {
	var loops []func(context.Context)
	if m.Scheduler != nil {
		loops = append(loops, m.Scheduler.StartBackgroundLoop)
	}
	if m.Notifications != nil {
		loops = append(loops, m.Notifications.StartBackgroundLoop)
	}
	if m.Maintenance != nil {
		loops = append(loops, m.Maintenance.StartBackgroundLoop)
	}
	m.startLoops(ctx, loops...)
}

func (m *Modules) startLoops(ctx context.Context, loops ...func(context.Context)) <-chan struct{} {
	m.loopsOnce.Do(func() {
		m.loopsDone = make(chan struct{})
		if len(loops) == 0 {
			close(m.loopsDone)
			return
		}

		var wg sync.WaitGroup
		for _, loop := range loops {
			if loop == nil {
				continue
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				loop(ctx)
			}()
		}
		// 登錄完畢才等待；重複呼叫 Wait 只共用完成訊號，不另外建立 goroutine。
		go func() {
			wg.Wait()
			close(m.loopsDone)
		}()
	})
	return m.loopsDone
}

// Wait 封住尚未啟動的迴圈入口，停止輪詢排程，並等待迴圈和已受理的輪次退出。
// 通知與維護迴圈由啟動時傳入的 context 停止。若等待期限先到，回傳 ctx 的錯誤。
func (m *Modules) Wait(ctx context.Context) error {
	loopsDone := m.startLoops(ctx)
	if m.Scheduler != nil {
		m.Scheduler.Stop()
	}
	select {
	case <-loopsDone:
	case <-ctx.Done():
		return ctx.Err()
	}
	if m.Scheduler != nil {
		return m.Scheduler.Wait(ctx)
	}
	return nil
}
