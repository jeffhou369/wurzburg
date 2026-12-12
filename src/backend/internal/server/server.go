package server

import (
	"database/sql"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jeffhou369/wurzburg/backend/internal/audit"
	"github.com/jeffhou369/wurzburg/backend/internal/auth"
	"github.com/jeffhou369/wurzburg/backend/internal/clock"
	"github.com/jeffhou369/wurzburg/backend/internal/config"
	"github.com/jeffhou369/wurzburg/backend/internal/crypto"
	"github.com/jeffhou369/wurzburg/backend/internal/settings"
	"github.com/jeffhou369/wurzburg/backend/internal/static"
)

// RouteRegistrar 定義各功能模組向核心 API 路由掛載自身端點之介面。
type RouteRegistrar interface {
	RegisterRoutes(api chi.Router)
}

// Server 封裝 HTTP 路由、共用基礎服務與伺服器設定。
type Server struct {
	cfg       *config.Config
	db        *sql.DB
	clock     clock.Clock
	router    chi.Router
	apiRouter chi.Router
	Sessions  *auth.SessionStore
	Settings  *settings.Store
	Audit     *audit.Logger
	Cipher    *crypto.Cipher
}

// Mount 將功能模組之路由掛載至 /api/v1 路由群組下。
func (s *Server) Mount(registrars ...RouteRegistrar) {
	for _, reg := range registrars {
		if reg != nil {
			reg.RegisterRoutes(s.apiRouter)
		}
	}
}

// New 建立並配置一個新的 Server 實例，並掛載傳入的功能路由。
func New(cfg *config.Config, db *sql.DB, clk clock.Clock, registrars ...RouteRegistrar) *Server {
	if clk == nil {
		clk = clock.NewRealClock()
	}

	var cipher *crypto.Cipher
	if cfg.SecretKey != "" {
		if c, err := crypto.NewCipher(cfg.SecretKey); err == nil {
			cipher = c
		}
	}

	s := &Server{
		cfg:      cfg,
		db:       db,
		clock:    clk,
		Sessions: auth.NewSessionStore(db, clk),
		Settings: settings.NewStoreWithDefaults(db, cipher, clk, map[string]string{
			"campus_name": cfg.CampusName,
			"timezone":    cfg.Timezone,
		}),
		Audit:  audit.NewLogger(db, clk),
		Cipher: cipher,
	}

	s.setupRoutes(registrars...)
	return s
}

// Router 回傳配置完成的 chi 路由實例。
func (s *Server) Router() http.Handler {
	return s.router
}

func (s *Server) setupRoutes(registrars ...RouteRegistrar) {
	r := chi.NewRouter()

	// 基礎中介軟體
	r.Use(responseHeaders)
	r.Use(middleware.RequestID)
	r.Use(clientIPMiddleware(s.cfg.TrustedProxies))
	r.Use(middleware.Recoverer)

	// 健康探測不需要工作階段；即使請求帶有 Cookie，也不先查詢資料庫驗證身分。
	r.Get("/healthz", s.handleHealthz)
	r.Get("/api/v1/health", s.handleDetailedHealth)

	allowTestHeaders := s.cfg.AppEnv == "test"

	// API 路由群組
	r.Route("/api/v1", func(router chi.Router) {
		router.NotFound(writeAPINotFound)

		// 身分驗證與 CSRF 僅套用到已匹配的端點，未知路徑直接回傳 JSON 404。
		api := router.Group(nil)
		s.apiRouter = api
		api.Use(auth.AuthenticateMiddleware(s.Sessions, s.Settings, allowTestHeaders))
		api.Use(auth.CSRFMiddleware)
		api.Use(limitAPIRequestBody)

		// 內建權限檢測示範端點（供基礎測試與診斷使用）
		api.With(auth.RequireAuth).Get("/auth/check", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"authenticated":true}`))
		})
		api.With(auth.RequireAdmin).Post("/auth/admin-check", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"admin":true}`))
		})

		// 掛載所有功能模組之路由
		for _, reg := range registrars {
			if reg != nil {
				reg.RegisterRoutes(api)
			}
		}
	})

	// 未掛載的 API 路徑（例如含編碼斜線）也不得回退至前端。
	spa := static.SPAHandler()
	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		if isAPIPath(r.URL.Path) {
			writeAPINotFound(w, r)
			return
		}
		spa.ServeHTTP(w, r)
	})

	s.router = r
}

func limitAPIRequestBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limit := int64(1 << 20)
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/settings/oui" {
			// OUI 上傳沿用表單解析所用的 32 MiB，請求本文上限包含表單欄位與分隔線。
			limit = 32 << 20
		}
		if r.ContentLength > limit {
			auth.WriteError(w, http.StatusRequestEntityTooLarge, "request_too_large", "請求本文超過大小上限")
			return
		}
		if r.Body != nil && r.Body != http.NoBody {
			r.Body = http.MaxBytesReader(w, r.Body, limit)
		}
		next.ServeHTTP(w, r)
	})
}

func isAPIPath(path string) bool {
	return path == "/api/v1" || strings.HasPrefix(path, "/api/v1/")
}

func writeAPINotFound(w http.ResponseWriter, _ *http.Request) {
	auth.WriteError(w, http.StatusNotFound, "not_found", "找不到指定的 API 路徑")
}

func responseHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		// 在路由與驗證前設定，涵蓋公開健康檢查與 API 錯誤，不干涉 SPA 的快取策略。
		if isAPIPath(r.URL.Path) || r.URL.Path == "/healthz" {
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}
