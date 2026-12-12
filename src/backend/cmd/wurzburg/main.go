package main

import (
	"context"
	"crypto/x509"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jeffhou369/wurzburg/backend/internal/accounts"
	"github.com/jeffhou369/wurzburg/backend/internal/app"
	"github.com/jeffhou369/wurzburg/backend/internal/clock"
	"github.com/jeffhou369/wurzburg/backend/internal/config"
	"github.com/jeffhou369/wurzburg/backend/internal/database"
	"github.com/jeffhou369/wurzburg/backend/internal/scheduler"
	"github.com/jeffhou369/wurzburg/backend/internal/server"
	"github.com/jeffhou369/wurzburg/backend/internal/tlsutil"
	"github.com/jeffhou369/wurzburg/backend/migrations"
)

const testModeStartupError = "正式執行檔不允許 WURZBURG_ENV=test"

func main() {
	if os.Getenv("WURZBURG_ENV") == "test" {
		slog.Error(testModeStartupError)
		os.Exit(1)
	}

	if len(os.Args) >= 2 && os.Args[1] == "reset-password" {
		if err := runResetPassword(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "重設密碼失敗: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("密碼重設完成。")
		return
	}

	if err := run(); err != nil {
		slog.Error("伺服器終止失敗", "error", err)
		os.Exit(1)
	}
}

func runResetPassword(args []string) error {
	if len(args) != 2 {
		return errors.New("用法: wurzburg reset-password <username> <new_password>")
	}
	username, newPassword := args[0], args[1]

	cfg, err := config.LoadFromEnv()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	db, err := database.Connect(ctx, cfg.DSN())
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	return accounts.ResetAdminPassword(ctx, db, clock.NewRealClock(), username, newPassword, 12)
}

func run() error {
	cfg, err := config.LoadFromEnv()
	if err != nil {
		return fmt.Errorf("載入環境變數設定失敗: %w", err)
	}
	if cfg.AppEnv == "test" {
		return errors.New(testModeStartupError)
	}
	if cfg.AppEnv == "production" {
		const readmePlaceholder = "0123456789abcdef0123456789abcdef"
		switch {
		case len(cfg.SecretKey) < 32:
			return errors.New("WURZBURG_SECRET_KEY 不可為空且至少需 32 位元組")
		case cfg.SecretKey == readmePlaceholder || cfg.SecretKey == readmePlaceholder+readmePlaceholder:
			return errors.New("WURZBURG_SECRET_KEY 不可使用 README 的範例金鑰")
		}
	}

	var logHandler slog.Handler
	if cfg.AppEnv == "development" {
		logHandler = slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelDebug})
	} else {
		logHandler = slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})
	}
	slog.SetDefault(slog.New(logHandler))

	slog.Info("正在啟動 Würzburg IP 管理系統...",
		"port", cfg.Port,
		"campus", cfg.CampusName,
		"env", cfg.AppEnv,
	)

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	clk := clock.NewRealClock()
	db, rootCAs, err := connectStartupDB(ctx, cfg, database.ConnectWithRetry)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	if err := database.RunMigrations(db, migrations.FS, "."); err != nil {
		return fmt.Errorf("套用資料庫遷移失敗: %w", err)
	}
	ensureFirstAdmin := accounts.EnsureFirstAdmin
	if cfg.AppEnv == "production" {
		ensureFirstAdmin = accounts.EnsureFirstAdminOnProductionStartup
	}
	if err := ensureFirstAdmin(ctx, db, clk, cfg.AdminUsername, cfg.AdminPassword); err != nil {
		return fmt.Errorf("建立初始管理員失敗: %w", err)
	}
	if err := scheduler.RecoverInterruptedPolls(ctx, db); err != nil {
		return fmt.Errorf("復原中斷的輪詢狀態失敗: %w", err)
	}

	srv := server.New(cfg, db, clk)
	bgCtx, bgCancel := context.WithCancel(ctx)
	defer bgCancel()
	modules := app.MountWithADRoots(bgCtx, srv, db, clk, rootCAs)
	modules.StartBackgroundLoops(bgCtx)

	httpServer := &http.Server{
		Addr:              fmt.Sprintf(":%d", cfg.Port),
		Handler:           srv.Router(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      120 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	serverErr := make(chan error, 1)
	go func() {
		slog.Info("HTTP 伺服器已就緒並開始接收請求", "addr", httpServer.Addr)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- err
		}
	}()

	var serveErr error
	shutdownTimeout := 20 * time.Second
	select {
	case err := <-serverErr:
		serveErr = fmt.Errorf("HTTP 伺服器異常終止: %w", err)
		shutdownTimeout = 15 * time.Second
	case <-ctx.Done():
		slog.Info("接收到停止訊號，正在優雅關閉伺服器...")
	}

	bgCancel()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer shutdownCancel()
	// 背景 context 取消後不再受理輪次；排空 HTTP 後再等已登錄輪次與背景迴圈退出。
	httpErr := httpServer.Shutdown(shutdownCtx)
	if httpErr != nil {
		httpErr = errors.Join(httpErr, httpServer.Close())
	}
	waitErr := modules.Wait(shutdownCtx)
	if err := errors.Join(httpErr, waitErr); err != nil {
		return errors.Join(serveErr, fmt.Errorf("伺服器優雅關閉未完全完成: %w", err))
	}
	if serveErr != nil {
		return serveErr
	}
	slog.Info("Würzburg 伺服器已正常停止")
	return nil
}

func connectStartupDB(ctx context.Context, cfg *config.Config, connect func(context.Context, string, time.Duration) (*sql.DB, error)) (*sql.DB, *x509.CertPool, error) {
	// 先驗證園區額外 CA，再嘗試連線；設定錯誤不能被資料庫的退避等待掩蓋。
	if err := tlsutil.ValidateExtraCAFile(cfg.ExtraCAFile); err != nil {
		return nil, nil, fmt.Errorf("園區額外 CA 憑證設定無效: %w", err)
	}
	rootCAs, err := tlsutil.LoadRootCAs(cfg.ExtraCAFile)
	if err != nil {
		return nil, nil, fmt.Errorf("載入園區額外 CA 憑證失敗: %w", err)
	}

	// 30 秒是完整連線預算，包含單次探測與退避等待。
	db, err := connect(ctx, cfg.DSN(), 30*time.Second)
	if err != nil {
		return nil, nil, fmt.Errorf("無法連線至 MariaDB，拒絕啟動: %w", err)
	}
	return db, rootCAs, nil
}
