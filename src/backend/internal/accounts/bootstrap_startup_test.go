package accounts

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"io"
	"strings"
	"testing"
)

func TestEnsureFirstAdminOnProductionStartup(t *testing.T) {
	for _, tc := range []struct {
		name        string
		adminCount  int64
		username    string
		password    string
		wantError   bool
		wantInserts int
	}{
		{name: "拒絕空密碼", username: "admin", wantError: true},
		{name: "拒絕 11 字元", username: "admin", password: "abc123def45", wantError: true},
		{name: "依字元而非位元組計算", username: "admin", password: strings.Repeat("密", 11), wantError: true},
		{name: "接受 12 字元", username: "admin", password: "abc123def456", wantInserts: 1},
		{name: "已有管理員時不要求密碼", adminCount: 1, username: "admin"},
		{name: "已有管理員時不套用初始密碼規則", adminCount: 1, username: "admin", password: "abc123def45"},
		{name: "未指定初始帳號時不建立"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn := &bootstrapTestDB{adminCount: tc.adminCount}
			db := sql.OpenDB(conn)
			t.Cleanup(func() { _ = db.Close() })

			err := EnsureFirstAdminOnProductionStartup(t.Context(), db, nil, tc.username, tc.password)
			if tc.wantError {
				if err == nil || !strings.Contains(err.Error(), "WURZBURG_ADMIN_PASSWORD") {
					t.Fatal("應回傳初始密碼環境變數的驗證錯誤")
				}
				if tc.password != "" && strings.Contains(err.Error(), tc.password) {
					t.Fatal("驗證錯誤不應包含初始密碼值")
				}
			} else if err != nil {
				t.Fatal("不應拒絕本次管理員初始化")
			}
			if conn.inserts != tc.wantInserts {
				t.Errorf("管理員新增操作預期 %d 次，實際 %d 次", tc.wantInserts, conn.inserts)
			}
		})
	}
}

type bootstrapTestDB struct {
	adminCount int64
	inserts    int
}

func (c *bootstrapTestDB) Connect(context.Context) (driver.Conn, error) { return c, nil }
func (c *bootstrapTestDB) Driver() driver.Driver                        { return c }
func (c *bootstrapTestDB) Open(string) (driver.Conn, error)             { return c, nil }
func (*bootstrapTestDB) Prepare(string) (driver.Stmt, error)            { return nil, driver.ErrSkip }
func (*bootstrapTestDB) Begin() (driver.Tx, error)                      { return nil, driver.ErrSkip }
func (*bootstrapTestDB) Close() error                                   { return nil }

func (c *bootstrapTestDB) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	return &bootstrapCountRows{count: c.adminCount}, nil
}

func (c *bootstrapTestDB) ExecContext(context.Context, string, []driver.NamedValue) (driver.Result, error) {
	c.inserts++
	return driver.RowsAffected(1), nil
}

type bootstrapCountRows struct {
	count int64
	done  bool
}

func (*bootstrapCountRows) Columns() []string { return []string{"COUNT(*)"} }
func (*bootstrapCountRows) Close() error      { return nil }

func (r *bootstrapCountRows) Next(dest []driver.Value) error {
	if r.done {
		return io.EOF
	}
	dest[0] = r.count
	r.done = true
	return nil
}
