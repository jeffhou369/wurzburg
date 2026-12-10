package scheduler

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jeffhou369/wurzburg/backend/internal/clock"
	"github.com/jeffhou369/wurzburg/backend/internal/interfaces"
)

func TestCanceledPollRestoresOnlyItsOwnRunningStatus(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*pollStatusTestDB)
		want   string
	}{
		{name: "own running", want: "pending"},
		{name: "config edited", change: func(db *pollStatusTestDB) { db.revision++ }, want: "running"},
		{name: "newer round", change: func(db *pollStatusTestDB) { db.stamp = db.stamp.Add(time.Second) }, want: "running"},
		{name: "already completed", change: func(db *pollStatusTestDB) { db.status = "success" }, want: "success"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				state := &pollStatusTestDB{revision: 1, status: "failed", history: 3}
				started := make(chan struct{})
				col := lifecycleCollector(func(ctx context.Context, _ interfaces.VRFReadInput) (*interfaces.PollOutput, error) {
					close(started)
					<-ctx.Done()
					return nil, ctx.Err()
				})
				s := New(openPollStatusTestDB(t, state), clock.NewTestClock(time.Now()), nil, nil, nil, col, nil)
				defer s.Stop()
				done := make(chan error, 1)
				go func() { done <- s.RunCycle(t.Context()) }()
				<-started
				if state.status != "running" {
					t.Fatalf("採集開始前應登記 running，實際：%s", state.status)
				}
				if tc.change != nil {
					tc.change(state)
				}
				s.Stop()
				if err := s.Wait(t.Context()); err != nil {
					t.Fatal(err)
				}
				if err := <-done; !errors.Is(err, context.Canceled) {
					t.Fatalf("輪次應回傳取消：%v", err)
				}
				if state.status != tc.want || state.history != 3 || state.retention != 0 {
					t.Fatalf("狀態應為 %s，且不新增或清除歷史，實際：%+v", tc.want, state)
				}
			})
		})
	}
}

func TestCanceledPollWaitsForRunningWriteAndRestoresIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		writing := make(chan context.Context, 1)
		release := make(chan struct{})
		releaseWrite := sync.OnceFunc(func() { close(release) })
		defer releaseWrite()
		state := &pollStatusTestDB{revision: 1, status: "pending", beforeStart: func(ctx context.Context) error {
			writing <- ctx
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}}
		calls := 0
		col := lifecycleCollector(func(ctx context.Context, input interfaces.VRFReadInput) (*interfaces.PollOutput, error) {
			calls++
			return successfulLifecyclePoll(ctx, input)
		})
		s := New(openPollStatusTestDB(t, state), clock.NewTestClock(time.Now()), nil, nil, nil, col, nil)
		defer s.Stop()
		done := make(chan error, 1)
		go func() { done <- s.RunCycle(t.Context()) }()
		writeCtx := <-writing
		s.Stop()
		if err := writeCtx.Err(); err != nil {
			t.Fatalf("服務取消不應提前放棄等候 running 寫入的回覆：%v", err)
		}
		waitCtx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if err := s.Wait(waitCtx); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("寫入仍未確認時不應完成等待：%v", err)
		}
		releaseWrite()
		if err := s.Wait(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("輪次應回傳取消：%v", err)
		}
		if state.status != "pending" || state.history != 0 || calls != 0 {
			t.Fatalf("晚到的 running 應復原，且不得開始採集或新增歷史：狀態=%s、歷史=%d、採集=%d", state.status, state.history, calls)
		}
	})
}

func TestPollStatusRecoveryIsBoundedAndCanRetryAtStartup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		state := &pollStatusTestDB{revision: 1, status: "pending", beforeRestore: func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		}}
		db := openPollStatusTestDB(t, state)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		col := lifecycleCollector(func(ctx context.Context, _ interfaces.VRFReadInput) (*interfaces.PollOutput, error) {
			cancel()
			return nil, ctx.Err()
		})
		s := New(db, clock.NewTestClock(time.Now()), nil, nil, nil, col, nil)
		defer s.Stop()
		started := time.Now()
		err := s.RunCycle(ctx)
		if !errors.Is(err, context.Canceled) || !errors.Is(err, context.DeadlineExceeded) || time.Since(started) != pollWriteTimeout {
			t.Fatalf("應在復原期限屆滿後回報失敗，實際耗時 %v：%v", time.Since(started), err)
		}
		if state.status != "running" || state.history != 0 {
			t.Fatalf("無法確認復原時不應假造結果：%+v", state)
		}
		if err := RecoverInterruptedPolls(t.Context(), db); err != nil || state.status != "pending" || state.history != 0 {
			t.Fatalf("啟動應能復原殘留的 running：狀態=%s、錯誤=%v", state.status, err)
		}
		state.status, state.history = "success", 1
		if err := RecoverInterruptedPolls(t.Context(), db); err != nil || state.status != "success" || state.history != 1 {
			t.Fatalf("啟動不得改寫已完成結果：狀態=%s、歷史=%d、錯誤=%v", state.status, state.history, err)
		}
	})
}

func TestPollStatusPreservesNormalRetryAndHistory(t *testing.T) {
	state := &pollStatusTestDB{revision: 1, status: "pending"}
	clk := clock.NewTestClock(time.Now())
	calls := 0
	col := lifecycleCollector(func(ctx context.Context, input interfaces.VRFReadInput) (*interfaces.PollOutput, error) {
		calls++
		if calls == 1 {
			return nil, errors.New("模擬第一次讀取失敗")
		}
		return successfulLifecyclePoll(ctx, input)
	})
	s := New(openPollStatusTestDB(t, state), clk, nil, nil, nil, col, nil)
	defer s.Stop()
	for range 2 {
		if err := s.RunCycle(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 3 || state.status != "success" || state.history != 2 || state.retention != 2 || !state.retried {
		t.Fatalf("正常輪次必須留下真實結果與重試紀錄：採集=%d、資料=%+v", calls, state)
	}
	if want := clk.Now().UTC().Truncate(time.Second).Add(time.Second); !state.stamp.Equal(want) {
		t.Fatalf("同一秒開始的新輪次不得重用識別值：實際 %v，預期 %v", state.stamp, want)
	}
}

// 延用單筆設定的讀取替身；寫入替身另外套用 SQL 的輪次保護條件。
type pollStatusTestDB struct {
	status        string
	revision      int64
	stamp         time.Time
	history       int
	retention     int
	retried       bool
	beforeStart   func(context.Context) error
	beforeRestore func(context.Context) error
}

type pollStatusConnector struct {
	lifecycleConnector
	state *pollStatusTestDB
}

func (c pollStatusConnector) Connect(context.Context) (driver.Conn, error) {
	return pollStatusConn{state: c.state}, nil
}

type pollStatusConn struct {
	lifecycleConn
	state *pollStatusTestDB
}

func (c pollStatusConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	state := c.state
	query = strings.TrimPrefix(query, "SET STATEMENT max_statement_time=2, innodb_lock_wait_timeout=2 FOR ")
	switch {
	case strings.HasPrefix(query, "UPDATE vrf_read_configs SET last_status = 'running'"):
		if state.beforeStart != nil {
			if err := state.beforeStart(ctx); err != nil {
				return nil, err
			}
		}
		state.status, state.stamp = "running", args[0].Value.(time.Time)
	case query == "UPDATE vrf_read_configs SET last_status = 'pending' WHERE last_status = 'running'":
		if state.status == "running" {
			state.status = "pending"
		}
	case strings.HasPrefix(query, "UPDATE vrf_read_configs SET last_status = 'pending'") ||
		strings.HasPrefix(query, "UPDATE vrf_read_configs SET last_status = 'success'"):
		const guard = " WHERE id = ? AND config_revision = ? AND last_status = 'running' AND last_poll_at = ?"
		if !strings.HasSuffix(query, guard) {
			return nil, fmt.Errorf("終態寫入缺少輪次保護：%s", query)
		}
		if state.status != "running" || args[len(args)-3].Value != int64(10) ||
			args[len(args)-2].Value != state.revision || args[len(args)-1].Value != state.stamp {
			return driver.RowsAffected(0), nil
		}
		if strings.Contains(query, "SET last_status = 'pending'") {
			if state.beforeRestore != nil {
				if err := state.beforeRestore(ctx); err != nil {
					return nil, err
				}
			}
			state.status = "pending"
		} else {
			state.status = "success"
		}
	case strings.HasPrefix(query, "INSERT INTO poll_runs"):
		state.history++
		state.retried = state.retried || args[5].Value.(bool)
	case strings.HasPrefix(query, "DELETE FROM poll_runs "):
		state.retention++
	default:
		return nil, fmt.Errorf("未預期的 SQL：%s", query)
	}
	return driver.RowsAffected(1), nil
}

func openPollStatusTestDB(t *testing.T, state *pollStatusTestDB) *sql.DB {
	t.Helper()
	db := sql.OpenDB(pollStatusConnector{state: state})
	t.Cleanup(func() { _ = db.Close() })
	return db
}
