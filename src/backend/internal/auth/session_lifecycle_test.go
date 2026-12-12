package auth

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jeffhou369/wurzburg/backend/internal/clock"
	"github.com/jeffhou369/wurzburg/backend/internal/requestmeta"
)

func TestSessionRenewalCookie(t *testing.T) {
	base := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name        string
		idle        time.Duration
		absolute    time.Duration
		disabled    bool
		revoked     bool
		writeFails  bool
		commitFails bool
		unchanged   bool
		wantAuth    bool
		wantUntil   time.Duration
	}{
		{name: "延長至閒置上限", idle: time.Hour, absolute: 12 * time.Hour, wantAuth: true, wantUntil: 8 * time.Hour},
		{name: "絕對截止優先", idle: time.Hour, absolute: 2 * time.Hour, wantAuth: true, wantUntil: 2 * time.Hour},
		{name: "MariaDB 同秒沒有變動仍有效", idle: 8 * time.Hour, absolute: 12 * time.Hour, unchanged: true, wantAuth: true},
		{name: "閒置截止當秒", idle: 0, absolute: 12 * time.Hour},
		{name: "絕對截止當秒", idle: time.Hour, absolute: 0},
		{name: "帳號停用", idle: time.Hour, absolute: 12 * time.Hour, disabled: true},
		{name: "鎖定讀取前已撤銷", idle: time.Hour, absolute: 12 * time.Hour, revoked: true},
		{name: "更新失敗", idle: time.Hour, absolute: 12 * time.Hour, writeFails: true},
		{name: "提交失敗", idle: time.Hour, absolute: 12 * time.Hour, commitFails: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const synthetic = "synthetic-session-fixture"
			dbConn := &renewalConn{
				t: t, digest: hashToken(synthetic), idle: base.Add(tc.idle), absolute: base.Add(tc.absolute),
				disabled: tc.disabled, revoked: tc.revoked, writeFails: tc.writeFails,
				commitFails: tc.commitFails, unchanged: tc.unchanged,
			}
			db := sql.OpenDB(renewalConnector{dbConn})
			t.Cleanup(func() { _ = db.Close() })
			clk := clock.NewTestClock(base.Add(250 * time.Millisecond))
			store := NewSessionStore(db, clk)
			h := AuthenticateMiddleware(store, nil, false)(RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if SessionIDFromContext(r.Context()) != 42 {
					t.Error("應傳遞工作階段識別碼")
				}
				w.WriteHeader(http.StatusNoContent)
			})))
			r := requestmeta.WithHTTPS(httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil), true)
			r.AddCookie(&http.Cookie{Name: CookieName, Value: synthetic})
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			wantStatus := http.StatusUnauthorized
			if tc.wantAuth {
				wantStatus = http.StatusNoContent
			}
			if w.Code != wantStatus || strings.Contains(w.Body.String(), synthetic) {
				t.Fatalf("回應狀態或本文有誤：狀態 %d，預期 %d", w.Code, wantStatus)
			}
			cookies := w.Result().Cookies()
			if tc.wantUntil == 0 {
				if len(cookies) != 0 {
					t.Fatal("未延長的工作階段不應更新 Cookie")
				}
			} else {
				if len(cookies) != 1 {
					t.Fatal("應更新一顆工作階段 Cookie")
				}
				c := cookies[0]
				deadline := base.Add(tc.wantUntil)
				if c.Value != synthetic || c.Path != "/" || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode ||
					!c.Expires.Equal(deadline) || c.MaxAge != int(deadline.Sub(clk.Now())/time.Second) || !dbConn.idle.Equal(deadline) {
					t.Fatal("Cookie 的屬性或剩餘壽命與已提交的截止不符")
				}
			}
			if dbConn.committed != tc.wantAuth {
				t.Error("只有成功提交的工作階段可以驗證通過")
			}
			if !tc.wantAuth && !dbConn.idle.Equal(base.Add(tc.idle)) {
				t.Error("失敗時不可更動閒置截止")
			}
		})
	}
}

func TestSessionMiddlewareDoesNotRenewBeforeLoginReplacement(t *testing.T) {
	for _, path := range []string{"/api/v1/auth/login/local", "/api/v1/auth/login/org"} {
		t.Run(path, func(t *testing.T) {
			c := &renewalConn{t: t}
			db := sql.OpenDB(renewalConnector{c})
			t.Cleanup(func() { _ = db.Close() })
			store := NewSessionStore(db, clock.NewTestClock(time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)))
			h := AuthenticateMiddleware(store, nil, false)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				SetSessionCookie(w, r, "synthetic-replacement", 3600)
				w.WriteHeader(http.StatusOK)
			}))
			r := httptest.NewRequest(http.MethodPost, path, nil)
			r.Header.Set("X-Forwarded-Proto", "https")
			r.AddCookie(&http.Cookie{Name: CookieName, Value: "synthetic-previous"})
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			cookies := w.Result().Cookies()
			if c.started || len(cookies) != 1 || cookies[0].Value != "synthetic-replacement" || cookies[0].Secure {
				t.Fatal("重新登入只能寫入替換的 Cookie，不信任未經判定的轉送標頭")
			}
		})
	}
}

type renewalConnector struct{ conn *renewalConn }

func (c renewalConnector) Connect(context.Context) (driver.Conn, error) { return c.conn, nil }
func (renewalConnector) Driver() driver.Driver                          { return nil }

type renewalConn struct {
	t           *testing.T
	digest      string
	idle        time.Time
	absolute    time.Time
	pendingIdle time.Time
	disabled    bool
	revoked     bool
	writeFails  bool
	commitFails bool
	unchanged   bool
	started     bool
	committed   bool
}

func (*renewalConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (*renewalConn) Close() error                        { return nil }
func (c *renewalConn) Begin() (driver.Tx, error) {
	c.started = true
	return c, nil
}

func (c *renewalConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if !c.started || !strings.HasSuffix(query, "FOR UPDATE") || len(args) == 0 || args[0].Value != c.digest {
		c.t.Fatal("查詢應在交易中鎖定資料列且只傳入憑證雜湊")
	}
	if strings.Contains(query, "FROM users") {
		rows := &renewalRows{columns: []string{"id", "username", "display_name", "role", "auth_source", "requires_password_change"}}
		if !c.disabled {
			rows.values = []driver.Value{int64(10), "local-test", "合成帳號", "admin", "local", false}
		}
		return rows, nil
	}
	if len(args) != 2 || args[1].Value != int64(10) {
		c.t.Fatal("工作階段查詢必須限定帳號")
	}
	rows := &renewalRows{columns: []string{"id", "expires_at", "idle_timeout_at"}}
	if !c.revoked {
		rows.values = []driver.Value{int64(42), c.absolute, c.idle}
	}
	return rows, nil
}

func (c *renewalConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if !c.started || c.disabled || c.revoked || !strings.HasPrefix(query, "UPDATE sessions ") || len(args) != 3 || args[2].Value != int64(42) {
		c.t.Fatal("只允許在交易內更新已鎖定的工作階段")
	}
	if c.writeFails {
		return nil, errors.New("合成更新失敗")
	}
	c.pendingIdle = args[1].Value.(time.Time)
	if c.unchanged {
		return driver.RowsAffected(0), nil
	}
	return driver.RowsAffected(1), nil
}

func (c *renewalConn) Commit() error {
	if c.commitFails {
		return errors.New("合成提交失敗")
	}
	c.idle = c.pendingIdle
	c.committed = true
	return nil
}

func (*renewalConn) Rollback() error { return nil }

type renewalRows struct {
	columns []string
	values  []driver.Value
}

func (r *renewalRows) Columns() []string { return r.columns }
func (*renewalRows) Close() error        { return nil }
func (r *renewalRows) Next(dest []driver.Value) error {
	if r.values == nil {
		return io.EOF
	}
	copy(dest, r.values)
	r.values = nil
	return nil
}
