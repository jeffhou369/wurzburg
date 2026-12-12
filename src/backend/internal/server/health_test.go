package server

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jeffhou369/wurzburg/backend/internal/auth"
	"github.com/jeffhou369/wurzburg/backend/internal/clock"
	"github.com/jeffhou369/wurzburg/backend/internal/config"
)

func TestHealthReadinessUnconfiguredAndSingleRoute(t *testing.T) {
	const campus = "新竹測試園區"
	now := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	srv := New(&config.Config{CampusName: campus}, nil, clock.NewTestClock(now))
	router := srv.Router()
	checkLiveness(t, router)
	checkReadiness(t, t.Context(), router, http.StatusServiceUnavailable, HealthResponse{
		Status: "degraded", Database: "unconfigured", Campus: campus, Timestamp: now,
	})

	healthCount := 0
	if err := chi.Walk(router.(chi.Routes), func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if method == http.MethodGet && route == "/api/v1/health" {
			healthCount++
		}
		return nil
	}); err != nil || healthCount != 1 {
		t.Fatalf("就緒探測應只註冊一次，實際註冊 %d 次", healthCount)
	}
}

func TestHealthReadinessUsesLatestCampusAndFallsBack(t *testing.T) {
	const fallback = "環境預設園區"
	now := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	conn := &healthTestConn{}
	db := newHealthTestDB(t, conn)
	router := New(&config.Config{CampusName: fallback}, db, clock.NewTestClock(now)).Router()
	checkOK := func(campus string) {
		t.Helper()
		checkReadiness(t, t.Context(), router, http.StatusOK, HealthResponse{
			Status: "ok", Database: "connected", Campus: campus, Timestamp: now,
		})
		if remaining := time.Until(conn.pingDeadline); remaining <= 0 || remaining > 2*time.Second || !conn.queryDeadline.Equal(conn.pingDeadline) {
			t.Error("Ping 與讀取園區名稱應共用兩秒探測期限")
		}
	}
	checkDegraded := func() {
		t.Helper()
		before := conn.queries
		checkReadiness(t, t.Context(), router, http.StatusServiceUnavailable, HealthResponse{
			Status: "degraded", Database: "disconnected", Campus: fallback, Timestamp: now,
		})
		checkLiveness(t, router)
		if conn.queries != before {
			t.Error("資料庫斷線時不應因工作階段 Cookie 或園區名稱查詢資料庫")
		}
	}

	checkOK(fallback)
	conn.campus, conn.hasCampus = "原園區名稱", true
	checkOK(conn.campus)
	conn.campus = "更新後的園區名稱"
	checkOK(conn.campus)
	conn.queryErr = errors.New("園區設定暫時無法讀取")
	checkOK(fallback)
	conn.queryErr = nil
	conn.pingErr = errors.New("資料庫斷線")
	checkDegraded()
	conn.pingErr = nil
	checkOK(conn.campus)
	if err := db.Close(); err != nil {
		t.Fatal("測試資料庫連線池無法關閉")
	}
	checkDegraded()
}

func TestHealthReadinessCancelsBlockedPing(t *testing.T) {
	const campus = "環境預設園區"
	now := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var pingErr error
	conn := &healthTestConn{ping: func(ctx context.Context) error {
		cancel()
		<-ctx.Done()
		pingErr = ctx.Err()
		return pingErr
	}}
	router := New(&config.Config{CampusName: campus}, newHealthTestDB(t, conn), clock.NewTestClock(now)).Router()
	checkReadiness(t, ctx, router, http.StatusServiceUnavailable, HealthResponse{
		Status: "degraded", Database: "disconnected", Campus: campus, Timestamp: now,
	})
	if conn.pingDeadline.IsZero() || !errors.Is(pingErr, context.Canceled) || conn.queries != 0 {
		t.Error("探測應將請求取消傳給 Ping，且逾時或取消後不查詢園區名稱")
	}
}

func checkLiveness(t *testing.T, router http.Handler) {
	t.Helper()
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil).WithContext(t.Context()))
	if rec.Code != http.StatusOK || rec.Body.String() != `{"status":"ok"}` {
		t.Fatalf("存活探測應固定回傳 200 與 status ok，實際狀態碼 %d", rec.Code)
	}
}

func checkReadiness(t *testing.T, ctx context.Context, router http.Handler, code int, want HealthResponse) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil).WithContext(ctx)
	req.AddCookie(&http.Cookie{Name: auth.CookieName, Value: "sample-session-cookie"})
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != code || rec.Header().Get("Content-Type") != "application/json; charset=utf-8" {
		t.Fatalf("就緒探測應回傳 %d 與 JSON，實際狀態碼 %d", code, rec.Code)
	}
	var got HealthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal("就緒探測的 JSON 無法解碼")
	}
	if got.Status != want.Status || got.Database != want.Database || got.Campus != want.Campus || !got.Timestamp.Equal(want.Timestamp) {
		t.Error("就緒探測的服務狀態、資料庫狀態、園區或時間不符")
	}
}

type healthTestConn struct {
	campus        string
	hasCampus     bool
	ping          func(context.Context) error
	pingErr       error
	queryErr      error
	queries       int
	pingDeadline  time.Time
	queryDeadline time.Time
}

func (c *healthTestConn) Ping(ctx context.Context) error {
	c.pingDeadline, _ = ctx.Deadline()
	if c.ping != nil {
		return c.ping(ctx)
	}
	return c.pingErr
}

func (c *healthTestConn) QueryContext(ctx context.Context, _ string, args []driver.NamedValue) (driver.Rows, error) {
	c.queries++
	c.queryDeadline, _ = ctx.Deadline()
	if len(args) != 1 || args[0].Value != "campus_name" {
		return nil, errors.New("就緒探測只應查詢園區名稱")
	}
	if c.queryErr != nil {
		return nil, c.queryErr
	}
	return &healthTestRows{campus: c.campus, available: c.hasCampus}, nil
}

func (*healthTestConn) Close() error                        { return nil }
func (*healthTestConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (*healthTestConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }

type healthTestRows struct {
	campus    string
	available bool
}

func (*healthTestRows) Columns() []string { return []string{"setting_value", "is_secret"} }
func (*healthTestRows) Close() error      { return nil }
func (r *healthTestRows) Next(dest []driver.Value) error {
	if !r.available {
		return io.EOF
	}
	r.available = false
	dest[0], dest[1] = r.campus, false
	return nil
}

type healthTestConnector struct{ conn *healthTestConn }

func (c healthTestConnector) Connect(context.Context) (driver.Conn, error) { return c.conn, nil }
func (c healthTestConnector) Driver() driver.Driver                        { return c }
func (c healthTestConnector) Open(string) (driver.Conn, error)             { return c.conn, nil }

func newHealthTestDB(t *testing.T, conn *healthTestConn) *sql.DB {
	t.Helper()
	db := sql.OpenDB(healthTestConnector{conn})
	t.Cleanup(func() { _ = db.Close() })
	return db
}
