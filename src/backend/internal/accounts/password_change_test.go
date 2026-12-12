package accounts

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jeffhou369/wurzburg/backend/internal/auth"
	"github.com/jeffhou369/wurzburg/backend/internal/clock"
	"github.com/jeffhou369/wurzburg/backend/internal/requestmeta"
)

func TestChangePasswordRevokesOnlyOtherSessions(t *testing.T) {
	clk := clock.NewTestClock(time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC))
	prior := passwordState{hash: "合成舊雜湊", requiresChange: true}
	conn := &accountSessionConn{
		now: clk.Now(), password: prior,
		owners: map[int64]int64{101: 1, 102: 1, 201: 2},
	}
	db := openAccountSessionDB(t, conn)
	h := &Handler{db: db, clock: clk}
	ctx := context.Background()

	conn.failDelete = true
	if err := h.changePassword(ctx, 1, 101, prior, "合成新雜湊"); err == nil {
		t.Fatal("應回報撤銷失敗")
	}
	if conn.password != prior || len(conn.owners) != 3 || conn.commits != 0 {
		t.Fatal("撤銷失敗時必須回滾密碼及工作階段")
	}
	conn.failDelete = false

	conn.expired = true
	if err := h.changePassword(ctx, 1, 101, prior, "合成新雜湊"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("已到期的工作階段不能修改密碼")
	}
	conn.expired = false

	if err := h.changePassword(ctx, 1, 101, prior, "合成新雜湊"); err != nil {
		t.Fatalf("修改密碼失敗：%v", err)
	}
	if conn.password != (passwordState{hash: "合成新雜湊"}) || conn.commits != 1 ||
		len(conn.owners) != 2 || conn.owners[101] != 1 || conn.owners[201] != 2 {
		t.Fatal("應提交新密碼、保留當次及另一個帳號的工作階段，僅撤銷同帳號其他工作階段")
	}
	// 模擬另一個請求已通過中介層，但等到第一個請求提交後才取得帳號鎖。
	if err := h.changePassword(ctx, 1, 102, prior, "不應儲存的合成雜湊"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("不能以已被撤銷的工作階段改密")
	}
	if err := h.changePassword(ctx, 1, 101, prior, "不應儲存的合成雜湊"); !errors.Is(err, errPasswordStateChanged) {
		t.Fatal("不能以舊密碼狀態覆寫已更新的密碼")
	}
	if conn.commits != 1 || conn.password.hash != "合成新雜湊" || len(conn.owners) != 2 {
		t.Fatal("不能提交過時請求或復活已撤銷的工作階段")
	}
}

func TestLogoutWritesOnlyClearingCookieOnSuccess(t *testing.T) {
	const synthetic = "synthetic-logout-fixture"
	digest := sha256.Sum256([]byte(synthetic))
	clk := clock.NewTestClock(time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC))
	conn := &accountSessionConn{logoutDigest: hex.EncodeToString(digest[:])}
	db := openAccountSessionDB(t, conn)
	store := auth.NewSessionStore(db, clk)
	h := &Handler{sessions: store}
	handler := auth.AuthenticateMiddleware(store, nil, false)(http.HandlerFunc(h.handleLogout))
	request := func() *httptest.ResponseRecorder {
		r := requestmeta.WithHTTPS(httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", nil), true)
		r.AddCookie(&http.Cookie{Name: auth.CookieName, Value: synthetic})
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}

	conn.failDelete = true
	w := request()
	if w.Code != http.StatusInternalServerError || len(w.Result().Cookies()) != 0 || conn.logoutDigest == "" {
		t.Fatal("撤銷失敗時不得續發 Cookie 或回報登出成功，且應能重試")
	}
	conn.failDelete = false
	w = request()
	cookies := w.Result().Cookies()
	if w.Code != http.StatusNoContent || len(cookies) != 1 || conn.logoutDigest != "" || conn.begins != 0 {
		t.Fatal("成功登出應撤銷工作階段，只發一顆清除 Cookie，且不嘗試續期")
	}
	c := cookies[0]
	if c.Name != auth.CookieName || c.Value != "" || c.MaxAge != -1 || c.Path != "/" || !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode {
		t.Fatal("清除 Cookie 的屬性有誤")
	}
}

func openAccountSessionDB(t *testing.T, conn *accountSessionConn) *sql.DB {
	t.Helper()
	db := sql.OpenDB(accountSessionConnector{conn})
	t.Cleanup(func() { _ = db.Close() })
	return db
}

type accountSessionConnector struct{ conn *accountSessionConn }

func (c accountSessionConnector) Connect(context.Context) (driver.Conn, error) { return c.conn, nil }
func (accountSessionConnector) Driver() driver.Driver                          { return nil }

type accountSessionConn struct {
	now           time.Time
	password      passwordState
	owners        map[int64]int64
	pending       passwordState
	pendingOwners map[int64]int64
	failDelete    bool
	expired       bool
	logoutDigest  string
	begins        int
	commits       int
}

func (*accountSessionConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (*accountSessionConn) Close() error                        { return nil }
func (c *accountSessionConn) Begin() (driver.Tx, error) {
	c.begins++
	c.pending = c.password
	c.pendingOwners = maps.Clone(c.owners)
	return c, nil
}

func (c *accountSessionConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if c.pendingOwners == nil {
		return nil, errors.New("查詢必須在交易中")
	}
	switch query {
	case "SELECT password_hash, requires_password_change FROM users WHERE id = ? AND auth_source = 'local' AND enabled = TRUE FOR UPDATE":
		if len(args) != 1 || args[0].Value != int64(1) {
			return nil, errors.New("不正確的帳號")
		}
		return &passwordRows{[]string{"password_hash", "requires_password_change"}, []driver.Value{c.pending.hash, c.pending.requiresChange}}, nil
	case "SELECT expires_at, idle_timeout_at FROM sessions WHERE id = ? AND user_id = ? FOR UPDATE":
		rows := &passwordRows{columns: []string{"expires_at", "idle_timeout_at"}}
		if len(args) == 2 && c.pendingOwners[args[0].Value.(int64)] == args[1].Value.(int64) {
			idle := c.now.Add(time.Hour)
			if c.expired {
				idle = c.now
			}
			rows.values = []driver.Value{c.now.Add(24 * time.Hour), idle}
		}
		return rows, nil
	default:
		return nil, errors.New("非預期的工作階段查詢")
	}
}

func (c *accountSessionConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	switch query {
	case "UPDATE users SET password_hash = ?, requires_password_change = FALSE, updated_at = ? WHERE id = ?":
		if c.pendingOwners == nil || len(args) != 3 || args[2].Value != int64(1) {
			return nil, errors.New("更新必須在交易中限定帳號")
		}
		c.pending = passwordState{hash: args[0].Value.(string)}
	case "DELETE FROM sessions WHERE user_id = ? AND id <> ?":
		if c.pendingOwners == nil || len(args) != 2 {
			return nil, errors.New("撤銷必須在交易中限定帳號與保留的工作階段")
		}
		for id, owner := range c.pendingOwners {
			if owner == args[0].Value.(int64) && id != args[1].Value.(int64) {
				delete(c.pendingOwners, id)
			}
		}
		if c.failDelete {
			return nil, errors.New("合成撤銷失敗")
		}
	case "DELETE FROM sessions WHERE token_hash = ?":
		if len(args) != 1 || args[0].Value != c.logoutDigest || c.failDelete {
			return nil, errors.New("合成登出撤銷失敗")
		}
		c.logoutDigest = ""
	default:
		return nil, errors.New("非預期的工作階段寫入")
	}
	return driver.RowsAffected(1), nil
}

func (c *accountSessionConn) Commit() error {
	c.commits++
	c.password, c.owners = c.pending, c.pendingOwners
	c.pendingOwners = nil
	return nil
}

func (c *accountSessionConn) Rollback() error {
	c.pendingOwners = nil
	return nil
}

type passwordRows struct {
	columns []string
	values  []driver.Value
}

func (r *passwordRows) Columns() []string { return r.columns }
func (*passwordRows) Close() error        { return nil }
func (r *passwordRows) Next(dest []driver.Value) error {
	if r.values == nil {
		return io.EOF
	}
	copy(dest, r.values)
	r.values = nil
	return nil
}
