package database

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestConnectWithRetry_RecoversBeforeDeadline(t *testing.T) {
	attempts := 0
	var started [3]time.Time
	fakeDB := newPingTestDB(t, &pingTestConn{})

	db, err := connectWithRetry(t.Context(), time.Second, 5*time.Millisecond, 20*time.Millisecond,
		func(context.Context) (*sql.DB, error) {
			if attempts < len(started) {
				started[attempts] = time.Now()
			}
			attempts++
			if attempts < 3 {
				return nil, errors.New("資料庫暫時拒絕連線")
			}
			return fakeDB, nil
		})
	if err != nil || db != fakeDB {
		t.Fatal("第三次嘗試未回傳成功建立的連線池")
	}
	if attempts != 3 {
		t.Fatalf("預期嘗試 3 次，實際 %d 次", attempts)
	}
	if started[1].Sub(started[0]) < 5*time.Millisecond || started[2].Sub(started[1]) < 10*time.Millisecond {
		t.Error("前兩次退避應依序至少等待 5 與 10 毫秒")
	}
}

func TestConnectWithRetry_FailFastAfterMaxWait(t *testing.T) {
	attempts := 0
	start := time.Now()
	_, err := connectWithRetry(t.Context(), 100*time.Millisecond, 10*time.Millisecond, 20*time.Millisecond,
		func(context.Context) (*sql.DB, error) {
			attempts++
			return nil, errors.New("資料庫無法連線")
		})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("超過最大等待時間應回傳 DeadlineExceeded")
	}
	if attempts < 2 {
		t.Errorf("預期至少重試多次，實際 %d 次", attempts)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Errorf("逾時後應立即結束，實際耗時 %v", elapsed)
	}
}

func TestConnectWithRetry_DeadlineStopsLongBackoff(t *testing.T) {
	attempts := 0
	_, err := connectWithRetry(t.Context(), 50*time.Millisecond, time.Second, time.Second,
		func(context.Context) (*sql.DB, error) {
			attempts++
			return nil, errors.New("資料庫無法連線")
		})
	if !errors.Is(err, context.DeadlineExceeded) || attempts != 1 {
		t.Fatalf("退避超過總期限時不得再嘗試，實際嘗試 %d 次", attempts)
	}
}

func TestConnectWithRetry_RespectsContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	firstAttempt := make(chan struct{}, 1)
	go func() {
		select {
		case <-firstAttempt:
		case <-ctx.Done():
			return
		}
		time.Sleep(15 * time.Millisecond)
		cancel()
	}()

	start := time.Now()
	attempts := 0
	_, err := connectWithRetry(ctx, 5*time.Second, time.Second, time.Second,
		func(context.Context) (*sql.DB, error) {
			attempts++
			if attempts == 1 {
				firstAttempt <- struct{}{}
			}
			return nil, errors.New("資料庫無法連線")
		})
	if !errors.Is(err, context.Canceled) || attempts != 1 {
		t.Fatalf("取消時應立即終止並且不再嘗試，實際嘗試 %d 次", attempts)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Errorf("取消後應立即停止重試，實際耗時 %v", elapsed)
	}
}

func TestConnectWithRetry_SharesDeadlineAcrossPingsAndBackoff(t *testing.T) {
	var firstDeadline time.Time
	attempts := 0
	budget := 250 * time.Millisecond
	start := time.Now()
	var probes []*pingTestConn
	db, err := connectWithRetry(t.Context(), budget, 5*time.Millisecond, 10*time.Millisecond,
		func(ctx context.Context) (*sql.DB, error) {
			attempts++
			attempt := attempts
			conn := &pingTestConn{ping: func(pingCtx context.Context) error {
				deadline, ok := pingCtx.Deadline()
				if !ok || deadline.After(start.Add(budget+10*time.Millisecond)) {
					t.Fatal("單次 Ping 未受總預算限制")
				}
				if attempt == 1 {
					firstDeadline = deadline
					return errors.New("資料庫暫時無法連線")
				}
				if !deadline.Equal(firstDeadline) {
					t.Fatal("等待退避後的 Ping 不可重設起始期限")
				}
				<-pingCtx.Done()
				return pingCtx.Err()
			}}
			probes = append(probes, conn)
			pool := newPingTestDB(t, conn)
			if err := pingDB(ctx, pool); err != nil {
				return nil, err
			}
			return pool, nil
		})
	if db != nil || !errors.Is(err, context.DeadlineExceeded) || attempts != 2 {
		t.Fatalf("第二次 Ping 應用盡剩餘預算並終止重試，實際嘗試 %d 次", attempts)
	}
	for _, conn := range probes {
		if !conn.closed {
			t.Error("探測失敗或逾時後仍持有資料庫連線")
		}
	}
}

func TestConnectWithRetry_ClosesPoolReturnedAfterCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	conn := &pingTestConn{}
	pool := newPingTestDB(t, conn)
	if err := pool.PingContext(ctx); err != nil {
		t.Fatal("無法建立測試連線")
	}
	db, err := connectWithRetry(ctx, time.Second, time.Millisecond, time.Millisecond,
		func(context.Context) (*sql.DB, error) {
			cancel()
			return pool, nil
		})
	if db != nil || !errors.Is(err, context.Canceled) || !conn.closed {
		t.Fatal("取消後才回傳的連線池應關閉，而非交給呼叫端")
	}
	_, err = connectWithRetry(ctx, time.Second, time.Millisecond, time.Millisecond,
		func(context.Context) (*sql.DB, error) {
			t.Fatal("開始前已取消時不可嘗試連線")
			return nil, nil
		})
	if !errors.Is(err, context.Canceled) {
		t.Fatal("開始前已取消時應回傳 context.Canceled")
	}
}

func TestConnectWithRetry_InvalidDSNFailsWithoutRetry(t *testing.T) {
	// 故意省略 DSN 的資料庫分隔符號，解析會在建立連線前失敗。
	const invalidDSN = "sample-user:example-secret@tcp(localhost:3306)"
	_, err := ConnectWithRetry(t.Context(), invalidDSN, 100*time.Millisecond)
	if !errors.Is(err, errInvalidDSN) || strings.Contains(err.Error(), "example-secret") {
		t.Fatal("無效的連線設定應立即失敗，且錯誤不得含機敏值")
	}
}

func TestPingDB_DoesNotExposeDriverError(t *testing.T) {
	const marker = "example-secret"
	conn := &pingTestConn{ping: func(context.Context) error { return errors.New(marker) }}
	if err := pingDB(t.Context(), newPingTestDB(t, conn)); err == nil || strings.Contains(err.Error(), marker) || !conn.closed {
		t.Fatal("Ping 失敗應關閉連線並回傳不含機敏值的錯誤")
	}
}

type pingTestConn struct {
	ping   func(context.Context) error
	closed bool
}

func (c *pingTestConn) Ping(ctx context.Context) error {
	if c.ping != nil {
		return c.ping(ctx)
	}
	return nil
}

func (c *pingTestConn) Close() error {
	c.closed = true
	return nil
}

func (*pingTestConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (*pingTestConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }

type pingTestConnector struct{ conn *pingTestConn }

func (c pingTestConnector) Connect(context.Context) (driver.Conn, error) { return c.conn, nil }
func (c pingTestConnector) Driver() driver.Driver                        { return c }
func (c pingTestConnector) Open(string) (driver.Conn, error)             { return c.conn, nil }

func newPingTestDB(t *testing.T, conn *pingTestConn) *sql.DB {
	t.Helper()
	db := sql.OpenDB(pingTestConnector{conn})
	t.Cleanup(func() { _ = db.Close() })
	return db
}
