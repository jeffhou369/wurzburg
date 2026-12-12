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
	"github.com/jeffhou369/wurzburg/backend/internal/pipeline"
)

func TestCanceledPollRestoresOnlyItsOwnRunningStatus(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*pollStatusTestDB)
		want   string
	}{
		{name: "own running", want: "pending"},
		{name: "config edited", change: func(db *pollStatusTestDB) { db.revision++ }, want: "running"},
		{name: "newer round same time", change: func(db *pollStatusTestDB) { db.owner[0] ^= 1 }, want: "running"},
		{name: "already completed", change: func(db *pollStatusTestDB) { db.status = "success" }, want: "success"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				state := newPollStatusState("failed", 3)
				now := time.Now().UTC().Truncate(time.Second)
				started := make(chan struct{})
				col := lifecycleCollector(func(ctx context.Context, _ interfaces.VRFReadInput) (*interfaces.PollOutput, error) {
					close(started)
					<-ctx.Done()
					return nil, ctx.Err()
				})
				s := New(openPollStatusTestDB(t, state), clock.NewTestClock(now), nil, nil, nil, col, nil)
				defer s.Stop()
				done := make(chan error, 1)
				go func() { done <- s.RunCycle(t.Context()) }()
				<-started
				if state.status != "running" || !state.lastPollAt.Equal(now) {
					t.Fatalf("採集開始前應以實際時間登記 running：%+v", state.pollStatusRow)
				}
				if tc.change != nil {
					tc.change(state)
				}
				wantOwner := state.owner
				if tc.want == "pending" {
					wantOwner = [16]byte{}
				}
				s.Stop()
				if err := s.Wait(t.Context()); err != nil {
					t.Fatal(err)
				}
				if err := <-done; !errors.Is(err, context.Canceled) {
					t.Fatalf("輪次應回傳取消：%v", err)
				}
				if state.status != tc.want || state.owner != wantOwner || !state.lastPollAt.Equal(now) || len(state.history) != 3 || state.retention != 0 {
					t.Fatalf("取消不得改動時間、新狀態或歷史：%+v", state.pollStatusRow)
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
		state := newPollStatusState("pending", 0)
		state.beforeStart = func(ctx context.Context) error {
			writing <- ctx
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		calls := 0
		col := lifecycleCollector(func(ctx context.Context, input interfaces.VRFReadInput) (*interfaces.PollOutput, error) {
			calls++
			return successfulLifecyclePoll(ctx, input)
		})
		now := time.Now().UTC().Truncate(time.Second)
		s := New(openPollStatusTestDB(t, state), clock.NewTestClock(now), nil, nil, nil, col, nil)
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
		if state.status != "pending" || state.owner != [16]byte{} || !state.lastPollAt.Equal(now) || len(state.history) != 0 || calls != 0 {
			t.Fatalf("晚到的 running 應復原，且不得開始採集或新增歷史：狀態=%+v、歷史=%d、採集=%d", state.pollStatusRow, len(state.history), calls)
		}
	})
}

func TestPollStatusRecoveryIsBoundedAndCanRetryAtStartup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		state := newPollStatusState("pending", 0)
		state.beforeRestore = func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		}
		db := openPollStatusTestDB(t, state)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		col := lifecycleCollector(func(ctx context.Context, _ interfaces.VRFReadInput) (*interfaces.PollOutput, error) {
			cancel()
			return nil, ctx.Err()
		})
		now := time.Now().UTC().Truncate(time.Second)
		s := New(db, clock.NewTestClock(now), nil, nil, nil, col, nil)
		defer s.Stop()
		started := time.Now()
		err := s.RunCycle(ctx)
		if !errors.Is(err, context.Canceled) || !errors.Is(err, context.DeadlineExceeded) || time.Since(started) != pollWriteTimeout {
			t.Fatalf("應在復原期限屆滿後回報失敗，實際耗時 %v：%v", time.Since(started), err)
		}
		if state.status != "running" || state.owner != state.owners[0] || len(state.history) != 0 || !state.lastPollAt.Equal(now) {
			t.Fatalf("無法確認復原時不應假造結果：%+v", state.pollStatusRow)
		}
		for _, owner := range [][16]byte{state.owner, {}} {
			// 也要復原舊版升級時沒有識別碼的 running。
			state.status, state.owner = "running", owner
			if err := RecoverInterruptedPolls(t.Context(), db); err != nil || state.status != "pending" || state.owner != [16]byte{} || len(state.history) != 0 || !state.lastPollAt.Equal(now) {
				t.Fatalf("啟動應復原殘留的 running 並保留時間：狀態=%+v、錯誤=%v", state.pollStatusRow, err)
			}
		}
		state.status, state.history = "success", []pollStatusHistory{{success: true}}
		if err := RecoverInterruptedPolls(t.Context(), db); err != nil || state.status != "success" || len(state.history) != 1 || !state.lastPollAt.Equal(now) {
			t.Fatalf("啟動不得改寫已完成結果：狀態=%+v、錯誤=%v", state.pollStatusRow, err)
		}
	})
}

func TestPollStatusPreservesNormalRetryAndHistory(t *testing.T) {
	state := newPollStatusState("pending", 0)
	base := time.Date(2026, 12, 11, 12, 0, 0, 100_000_000, time.FixedZone("UTC+8", 8*60*60))
	clk := clock.NewTestClock(base)
	var starts []time.Time
	calls := 0
	failed := 0
	p := pipeline.New(nil, pollStatusReconciler(func(outputs []*interfaces.PollOutput, failures []int64) {
		if len(failures) != 0 {
			if len(outputs) != 0 || len(failures) != 1 || failures[0] != 10 {
				t.Fatalf("採集失敗應以該筆 VRF ID 送交整併：%v、%v", outputs, failures)
			}
			failed++
		} else if len(outputs) != 1 || outputs[0].ConfigRevision != 1 {
			t.Fatalf("成功輸出應保留原修訂號：%v", outputs)
		}
	}))
	col := lifecycleCollector(func(ctx context.Context, input interfaces.VRFReadInput) (*interfaces.PollOutput, error) {
		calls++
		if calls == 1 || calls >= 4 {
			return nil, errors.New("模擬讀取失敗")
		}
		starts = append(starts, state.lastPollAt)
		clk.Advance(100 * time.Millisecond)
		return successfulLifecyclePoll(ctx, input)
	})
	s := New(openPollStatusTestDB(t, state), clk, nil, nil, nil, col, p)
	defer s.Stop()
	for i := range 3 {
		if i == 2 {
			clk.Advance(-30 * time.Second)
		}
		if err := s.RunCycle(t.Context()); err != nil {
			t.Fatal(err)
		}
		want := clk.Now().UTC().Truncate(time.Second)
		if state.lastPollAt != want || state.owner != [16]byte{} || len(state.history) != i+1 {
			t.Fatalf("結案應記錄實際 UTC 秒並清除識別碼：預期 %v，實際 %+v", want, state.pollStatusRow)
		}
		if h := state.history[i]; h.start != want || h.finish != want || h.success != (i < 2) || h.retried != (i != 1) {
			t.Fatalf("歷史應記錄實際時間、完成結果與重試：%+v", h)
		}
	}
	if want := base.UTC().Truncate(time.Second); len(starts) != 2 || starts[0] != want || starts[1] != want || state.lastSuccessAt != want {
		t.Fatalf("同秒開始不得墊高時間，後續失敗不得改寫成功時間：開始=%v、狀態=%+v", starts, state.pollStatusRow)
	}
	if len(state.owners) != 3 || state.owners[0] == state.owners[1] || state.owners[0] == state.owners[2] || state.owners[1] == state.owners[2] {
		t.Fatalf("同秒或時鐘回撥時不得重用輪次識別碼：%v", state.owners)
	}
	if calls != 5 || failed != 1 || state.status != "failed" || state.retention != 3 {
		t.Fatalf("正常失敗應重試一次，並維持歷史清理：採集=%d、整併失敗=%d、資料=%+v", calls, failed, state)
	}
}

func TestPollStatusSkipsUnclaimedOrObsoleteResults(t *testing.T) {
	for _, tc := range []struct {
		name       string
		loseBefore bool
		failedRead bool
		change     func(*pollStatusTestDB)
	}{
		{name: "revision changed before claim", loseBefore: true, change: func(db *pollStatusTestDB) { db.revision++ }},
		{name: "switch disabled before claim", loseBefore: true, change: func(db *pollStatusTestDB) { db.switchDisabled = true }},
		{name: "another owner before claim", loseBefore: true, change: func(db *pollStatusTestDB) { db.status, db.owner = "running", [16]byte{1} }},
		{name: "revision changed during read", change: func(db *pollStatusTestDB) { db.revision++; db.status = "pending" }},
		{name: "VRF disabled during read", change: func(db *pollStatusTestDB) { db.vrfDisabled = true }},
		{name: "lost ownership during failed read", failedRead: true, change: func(db *pollStatusTestDB) { db.owner[0] ^= 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := newPollStatusState("pending", 3)
			now := time.Now().UTC().Truncate(time.Second)
			clk := clock.NewTestClock(now)
			state.lastPollAt = now.Add(-time.Second)
			var want pollStatusRow
			change := func() {
				tc.change(state)
				want = state.pollStatusRow
			}
			if tc.loseBefore {
				change()
			}
			calls := 0
			col := lifecycleCollector(func(ctx context.Context, input interfaces.VRFReadInput) (*interfaces.PollOutput, error) {
				calls++
				if calls == 1 {
					change()
					clk.Advance(time.Second)
				}
				if tc.failedRead {
					return nil, errors.New("模擬失效來源讀取失敗")
				}
				return successfulLifecyclePoll(ctx, input)
			})
			s := New(openPollStatusTestDB(t, state), clk, nil, nil, nil, col, noPollDispatch(t))
			defer s.Stop()
			if err := s.RunCycle(t.Context()); err != nil {
				t.Fatalf("失效設定應略過，不是資料庫或讀取失敗：%v", err)
			}
			if (tc.loseBefore && calls != 0) || (!tc.loseBefore && calls == 0) || state.pollStatusRow != want || len(state.history) != 3 {
				t.Fatalf("失效輪次不得覆寫狀態、時間或新增歷史：採集=%d、資料=%+v、預期=%+v", calls, state.pollStatusRow, want)
			}
		})
	}
}

func TestPollStatusDBErrorsDoNotPublishOrInventTimes(t *testing.T) {
	for _, fault := range []string{"start", "start-rows", "finish", "finish-rows", "history", "commit", "committed"} {
		t.Run(fault, func(t *testing.T) {
			state := newPollStatusState("pending", 3)
			state.fault = fault
			startedAt := time.Now().UTC().Truncate(time.Second)
			clk := clock.NewTestClock(startedAt)
			previous := startedAt.Add(-time.Minute)
			state.lastPollAt, state.lastSuccessAt = previous, previous
			calls := 0
			col := lifecycleCollector(func(ctx context.Context, input interfaces.VRFReadInput) (*interfaces.PollOutput, error) {
				calls++
				clk.Advance(time.Second)
				return successfulLifecyclePoll(ctx, input)
			})
			s := New(openPollStatusTestDB(t, state), clk, nil, nil, nil, col, noPollDispatch(t))
			defer s.Stop()
			if err := s.RunCycle(t.Context()); !errors.Is(err, errPollStatusDB) {
				t.Fatalf("應回報資料庫錯誤：%v", err)
			}
			wantStatus, wantPoll, wantSuccess, wantHistory := "pending", startedAt, previous, 3
			switch fault {
			case "start":
				wantPoll = previous
			case "committed":
				// COMMIT 可能已完成，但回覆遺失：保留真實結果，不整併未確認的結果。
				wantStatus, wantPoll, wantSuccess, wantHistory = "success", clk.Now(), clk.Now(), 4
			}
			if state.status != wantStatus || state.owner != [16]byte{} || state.lastPollAt != wantPoll || state.lastSuccessAt != wantSuccess || len(state.history) != wantHistory {
				t.Fatalf("資料庫錯誤不得污染時間或憑空結案：狀態=%+v、歷史=%d", state.pollStatusRow, len(state.history))
			}
			if strings.HasPrefix(fault, "start") && calls != 0 {
				t.Fatalf("未確認取得所有權不得採集，實際 %d 次", calls)
			}
		})
	}
}

func TestPollStatusCommitIsBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		state := newPollStatusState("pending", 0)
		state.beforeCommit = func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		}
		started := time.Now()
		now := started.UTC().Truncate(time.Second)
		s := New(openPollStatusTestDB(t, state), clock.NewTestClock(now), nil, nil, nil,
			lifecycleCollector(successfulLifecyclePoll), noPollDispatch(t))
		defer s.Stop()
		err := s.RunCycle(t.Context())
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(started) != pollWriteTimeout {
			t.Fatalf("提交應受既有寫入期限限制，實際耗時 %v：%v", time.Since(started), err)
		}
		if state.status != "pending" || state.owner != [16]byte{} || state.lastPollAt != now || !state.lastSuccessAt.IsZero() || len(state.history) != 0 {
			t.Fatalf("提交逾時不得假造結果：%+v", state)
		}
	})
}

func TestPollStatusCanceledAfterClockRollbackKeepsRealAttemptTime(t *testing.T) {
	state := newPollStatusState("pending", 0)
	start := time.Now().UTC().Truncate(time.Second)
	clk := clock.NewTestClock(start)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	col := lifecycleCollector(func(ctx context.Context, input interfaces.VRFReadInput) (*interfaces.PollOutput, error) {
		calls++
		if calls == 1 {
			clk.Advance(time.Second)
			return successfulLifecyclePoll(ctx, input)
		}
		cancel()
		return nil, ctx.Err()
	})
	s := New(openPollStatusTestDB(t, state), clk, nil, nil, nil, col, nil)
	defer s.Stop()
	if err := s.RunCycle(t.Context()); err != nil {
		t.Fatal(err)
	}
	if h := state.history[0]; h.start != start || h.finish != start.Add(time.Second) || state.lastPollAt != h.finish {
		t.Fatalf("完成應記錄獨立於開始的真實時間：%+v", h)
	}
	clk.Advance(-30 * time.Second)
	if err := s.RunCycle(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("輪次應回傳取消：%v", err)
	}
	if state.status != "pending" || state.lastPollAt != clk.Now() || state.lastSuccessAt != start.Add(time.Second) || len(state.history) != 1 || state.retention != 1 {
		t.Fatalf("回撥後取消應保留實際嘗試時間及先前歷史：%+v", state)
	}
}

type pollStatusReconciler func([]*interfaces.PollOutput, []int64)

func (f pollStatusReconciler) ReconcileObservations(_ context.Context, out []*interfaces.PollOutput, failed []int64) error {
	f(out, failed)
	return nil
}

func noPollDispatch(t *testing.T) *pipeline.PollPipeline {
	t.Helper()
	return pipeline.New(nil, pollStatusReconciler(func(out []*interfaces.PollOutput, failed []int64) {
		t.Fatalf("不得送交未受理、失效或未確認的輪次：%v、%v", out, failed)
	}))
}

// 延用單筆設定的讀取替身。寫入另檢查保護條件，並模擬狀態與歷史一起提交或回滾。
type pollStatusRow struct {
	status        string
	revision      int64
	owner         [16]byte
	lastPollAt    time.Time
	lastSuccessAt time.Time
}

type pollStatusHistory struct {
	start, finish    time.Time
	success, retried bool
}

type pollStatusTestDB struct {
	pollStatusRow
	vrfDisabled, switchDisabled bool
	owners                      [][16]byte
	history                     []pollStatusHistory
	retention                   int
	fault                       string
	beforeStart, beforeRestore  func(context.Context) error
	beforeCommit                func(context.Context) error
}

func newPollStatusState(status string, history int) *pollStatusTestDB {
	return &pollStatusTestDB{pollStatusRow: pollStatusRow{status: status, revision: 1}, history: make([]pollStatusHistory, history)}
}

type pollStatusConnector struct {
	lifecycleConnector
	state *pollStatusTestDB
}

func (c pollStatusConnector) Connect(context.Context) (driver.Conn, error) {
	return &pollStatusConn{state: c.state}, nil
}

type pollStatusConn struct {
	lifecycleConn
	state *pollStatusTestDB
	row   *pollStatusRow
	run   *pollStatusHistory
}

var errPollStatusDB = errors.New("模擬輪詢資料庫錯誤")

type pollStatusRowsError struct{}

func (pollStatusRowsError) LastInsertId() (int64, error) { return 0, errPollStatusDB }
func (pollStatusRowsError) RowsAffected() (int64, error) { return 0, errPollStatusDB }

func (c *pollStatusConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	state := c.state
	switch query {
	case "START TRANSACTION":
		row := state.pollStatusRow
		c.row = &row
		return driver.RowsAffected(0), nil
	case "ROLLBACK":
		c.row, c.run = nil, nil
		return driver.RowsAffected(0), nil
	case "COMMIT":
		if c.row == nil || c.run == nil {
			return nil, errors.New("應在同一交易登記終態和歷史")
		}
		if state.beforeCommit != nil {
			if err := state.beforeCommit(ctx); err != nil {
				return nil, err
			}
		}
		if state.fault == "commit" {
			return nil, errPollStatusDB
		}
		state.pollStatusRow = *c.row
		state.history = append(state.history, *c.run)
		c.row, c.run = nil, nil
		if state.fault == "committed" {
			return nil, errPollStatusDB
		}
		return driver.RowsAffected(0), nil
	}
	if strings.HasPrefix(query, "DELETE FROM poll_runs ") {
		state.retention++
		return driver.RowsAffected(1), nil
	}

	query, limited := strings.CutPrefix(query, "SET STATEMENT max_statement_time=2, innodb_lock_wait_timeout=2 FOR ")
	if !limited {
		return nil, fmt.Errorf("狀態與歷史寫入缺少 MariaDB 期限：%s", query)
	}
	const config = "UPDATE vrf_read_configs v JOIN switches s ON s.id = v.switch_id SET "
	const current = " WHERE v.id = ? AND v.switch_id = ? AND v.config_revision = ? AND v.enabled = TRUE AND s.enabled = TRUE"
	const owns = current + " AND v.last_status = 'running' AND v.poll_attempt_owner = ?"
	match := func(key []driver.NamedValue) bool {
		return key[0].Value == int64(10) && key[1].Value == int64(1) && key[2].Value == state.revision && !state.vrfDisabled && !state.switchDisabled
	}
	switch {
	case strings.HasPrefix(query, config+"v.last_status = 'running'"):
		if !strings.HasSuffix(query, current+" AND v.last_status <> 'running'") {
			return nil, fmt.Errorf("取得輪次缺少現行設定保護：%s", query)
		}
		if state.beforeStart != nil {
			if err := state.beforeStart(ctx); err != nil {
				return nil, err
			}
		}
		if state.fault == "start" {
			return nil, errPollStatusDB
		}
		if !match(args[2:]) || state.status == "running" {
			return driver.RowsAffected(0), nil
		}
		owner := args[1].Value.([]byte)
		if len(owner) != 16 {
			return nil, errors.New("輪次識別碼應為 16 位元組")
		}
		state.status, state.lastPollAt, state.owner = "running", args[0].Value.(time.Time), [16]byte(owner)
		state.owners = append(state.owners, state.owner)
		if state.fault == "start-rows" {
			return pollStatusRowsError{}, nil
		}
	case strings.HasPrefix(query, "UPDATE vrf_read_configs\n") && strings.HasSuffix(query, "SET last_status = 'pending', poll_attempt_owner = NULL WHERE last_status = 'running'"):
		if state.status != "running" {
			return driver.RowsAffected(0), nil
		}
		state.status, state.owner = "pending", [16]byte{}
	case strings.HasPrefix(query, config):
		if !strings.HasSuffix(query, owns) {
			return nil, fmt.Errorf("狀態寫入缺少輪次保護：%s", query)
		}
		key := args[len(args)-4:]
		if !match(key) || state.status != "running" || state.owner != [16]byte(key[3].Value.([]byte)) {
			return driver.RowsAffected(0), nil
		}
		if strings.HasPrefix(query, config+"v.last_status = 'pending', v.poll_attempt_owner = NULL") {
			if state.beforeRestore != nil {
				if err := state.beforeRestore(ctx); err != nil {
					return nil, err
				}
			}
			state.status, state.owner = "pending", [16]byte{}
			break
		}
		if c.row == nil || c.run != nil {
			return nil, errors.New("應先在交易內確認輪次並更新狀態")
		}
		if state.fault == "finish" {
			return nil, errPollStatusDB
		}
		c.row.lastPollAt, c.row.owner = args[0].Value.(time.Time), [16]byte{}
		switch {
		case strings.HasPrefix(query, config+"v.last_status = 'success', v.poll_attempt_owner = NULL"):
			c.row.status, c.row.lastSuccessAt = "success", args[1].Value.(time.Time)
		case strings.HasPrefix(query, config+"v.last_status = 'failed', v.poll_attempt_owner = NULL"):
			c.row.status = "failed"
		default:
			return nil, fmt.Errorf("未預期的結案 SQL：%s", query)
		}
		if state.fault == "finish-rows" {
			return pollStatusRowsError{}, nil
		}
	case strings.HasPrefix(query, "INSERT INTO poll_runs"):
		if c.row == nil || (c.row.status != "success" && c.row.status != "failed") {
			return nil, errors.New("不得在確認輪次前新增歷史")
		}
		if state.fault == "history" {
			return nil, errPollStatusDB
		}
		c.run = &pollStatusHistory{start: args[2].Value.(time.Time), finish: args[3].Value.(time.Time), success: args[4].Value.(bool), retried: args[5].Value.(bool)}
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
