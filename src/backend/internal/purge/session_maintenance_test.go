package purge

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/jeffhou369/wurzburg/backend/internal/clock"
	"github.com/jeffhou369/wurzburg/backend/internal/settings"
)

func TestSessionMaintenanceRetriesAndDrainsBoundedBatches(t *testing.T) {
	clk := clock.NewTestClock(time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC))
	now := clk.Now()
	conn := &maintenanceConn{fail: true, wantCutoff: now}
	// 閒置與絕對截止分別以等於截止時間的紀錄測試，另保留仍有效的資料。
	for range sessionCleanupBatchSize {
		conn.rows = append(conn.rows, maintenanceRow{idle: now, absolute: now.Add(24 * time.Hour)})
	}
	conn.rows = append(conn.rows,
		maintenanceRow{idle: now.Add(time.Hour), absolute: now},
		maintenanceRow{idle: now.Add(time.Hour), absolute: now.Add(2 * time.Hour)},
	)
	db := sql.OpenDB(maintenanceConnector{conn})
	t.Cleanup(func() { _ = db.Close() })
	sett := settings.NewStoreWithDefaults(nil, nil, clk, map[string]string{"auto_purge_days": "0"})
	s := NewMaintenanceScheduler(NewService(db, clk, sett, nil), clk)
	cleanups := 0
	s.SetLoginRateCleanup(func() { cleanups++ })
	ctx := context.Background()

	if err := s.Tick(ctx); !errors.Is(err, errMaintenanceOffline) || len(conn.rows) != sessionCleanupBatchSize+2 {
		t.Fatal("資料庫失敗時應回報錯誤，且不移除任何資料")
	}
	conn.fail = false
	clk.Advance(time.Minute)
	conn.wantCutoff = clk.Now()
	if err := s.Tick(ctx); err != nil || len(conn.rows) != 2 {
		t.Fatalf("資料庫恢復後即應重試，每輪只清一批；剩餘 %d 筆，錯誤 %v", len(conn.rows), err)
	}
	clk.Advance(time.Minute)
	conn.wantCutoff = clk.Now()
	if err := s.Tick(ctx); err != nil || !slices.Equal(conn.rows, []maintenanceRow{{idle: now.Add(time.Hour), absolute: now.Add(2 * time.Hour)}}) {
		t.Fatal("同日下一輪仍應清絕對已到期的工作階段，保留有效紀錄")
	}
	if cleanups != 3 {
		t.Fatal("登入限流應與資料庫狀態無關，每輪都清理")
	}
}

type maintenanceRow struct {
	idle     time.Time
	absolute time.Time
}

type maintenanceConnector struct{ conn *maintenanceConn }

func (c maintenanceConnector) Connect(context.Context) (driver.Conn, error) { return c.conn, nil }
func (maintenanceConnector) Driver() driver.Driver                          { return nil }

type maintenanceConn struct {
	fail       bool
	wantCutoff time.Time
	rows       []maintenanceRow
}

var errMaintenanceOffline = errors.New("合成資料庫暫斷")

func (*maintenanceConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (*maintenanceConn) Close() error                        { return nil }
func (*maintenanceConn) Begin() (driver.Tx, error) {
	return nil, errors.New("不應執行 IP 清除交易")
}

func (c *maintenanceConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if query != "DELETE FROM sessions WHERE idle_timeout_at <= ? OR expires_at <= ? ORDER BY id LIMIT ?" ||
		len(args) != 3 || args[0].Value != c.wantCutoff || args[1].Value != c.wantCutoff || args[2].Value != int64(sessionCleanupBatchSize) {
		return nil, errors.New("工作階段清理應使用測試時鐘、兩種截止條件與批次上限")
	}
	if c.fail {
		return nil, errMaintenanceOffline
	}
	var deleted int64
	c.rows = slices.DeleteFunc(c.rows, func(row maintenanceRow) bool {
		if deleted >= sessionCleanupBatchSize || (row.idle.After(c.wantCutoff) && row.absolute.After(c.wantCutoff)) {
			return false
		}
		deleted++
		return true
	})
	return driver.RowsAffected(deleted), nil
}
