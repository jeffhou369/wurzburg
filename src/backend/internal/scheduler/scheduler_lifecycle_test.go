package scheduler

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jeffhou369/wurzburg/backend/internal/clock"
	"github.com/jeffhou369/wurzburg/backend/internal/interfaces"
)

func TestManualSyncCancelsWithServiceAndJoinsPendingWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		writing := make(chan context.Context, 1)
		writeExited := make(chan struct{})
		release := make(chan struct{})
		releaseWrite := sync.OnceFunc(func() { close(release) })
		db := openLifecycleTestDB(t, func(ctx context.Context, query string) error {
			if !strings.HasPrefix(query, "DELETE FROM poll_runs ") {
				return nil
			}
			writing <- ctx
			<-ctx.Done()
			// 模擬收到取消後仍須收尾的資料庫寫入。
			<-release
			close(writeExited)
			return ctx.Err()
		})
		defer releaseWrite()
		serviceCtx, cancelService := context.WithCancel(t.Context())
		defer cancelService()
		s := NewWithContext(serviceCtx, db, clock.NewTestClock(time.Now()), nil, nil, nil, lifecycleCollector(successfulLifecyclePoll), nil)

		// 不啟動定時迴圈也能受理手動同步。HTTP 請求結束不會中止輪次。
		requestCtx, cancelRequest := context.WithCancel(t.Context())
		defer cancelRequest()
		checkLifecycleTrigger(t, s, requestCtx, http.StatusAccepted)
		cancelRequest()
		synctest.Wait()

		var writeCtx context.Context
		select {
		case writeCtx = <-writing:
		default:
			t.Fatal("手動同步應已進入輪詢歷史紀錄清理")
		}
		if err := writeCtx.Err(); err != nil {
			t.Fatalf("HTTP 請求結束不應取消手動同步：%v", err)
		}
		checkLifecycleTrigger(t, s, t.Context(), http.StatusConflict)
		if running, incomplete, _, _ := s.Status(); !running || incomplete {
			t.Fatalf("手動觸發衝突不應標記跳過定時輪次，實際 in_progress=%t、round_incomplete=%t", running, incomplete)
		}

		cancelService()
		if err := writeCtx.Err(); !errors.Is(err, context.Canceled) {
			t.Fatalf("取消服務應傳到手動同步的寫入，實際：%v", err)
		}
		checkLifecycleTrigger(t, s, t.Context(), http.StatusServiceUnavailable)

		waitCtx, cancelWait := context.WithTimeout(t.Context(), time.Second)
		defer cancelWait()
		if err := s.Wait(waitCtx); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("寫入尚未退出時，等待應逾時：%v", err)
		}
		if running, _, _, _ := s.Status(); !running {
			t.Fatal("等待逾時不代表輪次已結束")
		}
		releaseWrite()
		for range 2 {
			if err := s.Wait(t.Context()); err != nil {
				t.Fatalf("寫入釋放後，重複等待都應成功：%v", err)
			}
		}
		select {
		case <-writeExited:
		default:
			t.Fatal("等待完成時，寫入必須已退出")
		}
		if running, _, last, success := s.Status(); running || last == nil || success {
			t.Fatalf("已取消的輪次應完成收尾，但不得算成功，實際 in_progress=%t、last_sync_at=%v、last_sync_success=%t", running, last, success)
		}
		checkLifecycleTrigger(t, s, t.Context(), http.StatusServiceUnavailable)
	})
}

func TestBackgroundPollSkipsOverlappingTickAndStartsNextRound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		release := make(chan struct{})
		releaseFirst := sync.OnceFunc(func() { close(release) })
		defer releaseFirst()
		col := lifecycleCollector(func(ctx context.Context, input interfaces.VRFReadInput) (*interfaces.PollOutput, error) {
			if calls.Add(1) == 1 {
				select {
				case <-release:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			return successfulLifecyclePoll(ctx, input)
		})
		clk := clock.NewTestClock(time.Now())
		s := New(openLifecycleTestDB(t, nil), clk, nil, nil, nil, col, nil)
		defer s.Stop()
		loopExited := make(chan struct{})
		go func() {
			defer close(loopExited)
			s.StartBackgroundLoop(t.Context())
		}()
		synctest.Wait()

		tick := func() {
			clk.Advance(3 * time.Minute)
			// synctest 推進的是虛擬時間，實際執行正式的定時迴圈。
			time.Sleep(3 * time.Minute)
			synctest.Wait()
		}
		tick()
		if running, incomplete, _, _ := s.Status(); !running || incomplete || calls.Load() != 1 {
			t.Fatalf("第一個節拍應啟動一輪，實際 in_progress=%t、round_incomplete=%t、採集次數=%d", running, incomplete, calls.Load())
		}
		tick()
		if running, incomplete, _, _ := s.Status(); !running || !incomplete || calls.Load() != 1 {
			t.Fatalf("第二個節拍應略過重疊輪次，實際 in_progress=%t、round_incomplete=%t、採集次數=%d", running, incomplete, calls.Load())
		}

		releaseFirst()
		synctest.Wait()
		if running, incomplete, _, _ := s.Status(); running || !incomplete || calls.Load() != 1 {
			t.Fatalf("第一輪結束後應保留略過紀錄，不補跑，實際 in_progress=%t、round_incomplete=%t、採集次數=%d", running, incomplete, calls.Load())
		}
		tick()
		if running, incomplete, last, success := s.Status(); running || incomplete || last == nil || !success || calls.Load() != 2 {
			t.Fatalf("下一個節拍應正常輪詢並清除略過標記，實際 in_progress=%t、round_incomplete=%t、last_sync_at=%v、採集次數=%d", running, incomplete, last, calls.Load())
		}

		s.Stop()
		<-loopExited
		if err := s.Wait(t.Context()); err != nil {
			t.Fatalf("停止後應能等待輪詢收束：%v", err)
		}
		checkLifecycleTrigger(t, s, t.Context(), http.StatusServiceUnavailable)
	})
}

func TestRunCycleIsCanceledAndJoinedOnStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := make(chan struct{})
		canceled := make(chan struct{})
		release := make(chan struct{})
		releaseCollector := sync.OnceFunc(func() { close(release) })
		defer releaseCollector()
		col := lifecycleCollector(func(ctx context.Context, _ interfaces.VRFReadInput) (*interfaces.PollOutput, error) {
			close(started)
			<-ctx.Done()
			close(canceled)
			<-release
			return nil, ctx.Err()
		})
		s := New(openLifecycleTestDB(t, nil), clock.NewTestClock(time.Now()), nil, nil, nil, col, nil)
		defer s.Stop()
		result := make(chan error, 1)
		go func() { result <- s.RunCycle(t.Context()) }()
		<-started
		s.Stop()
		<-canceled
		if err := s.RunCycle(t.Context()); !errors.Is(err, errStopped) {
			t.Fatalf("停止後 RunCycle 不得受理新輪次，實際：%v", err)
		}
		waitCtx, cancelWait := context.WithTimeout(t.Context(), time.Second)
		defer cancelWait()
		if err := s.Wait(waitCtx); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("採集尚未退出時，等待應逾時：%v", err)
		}
		releaseCollector()
		if err := s.Wait(t.Context()); err != nil {
			t.Fatalf("採集釋放後應能完成等待：%v", err)
		}
		if err := <-result; !errors.Is(err, context.Canceled) {
			t.Fatalf("執行中的 RunCycle 應回傳取消錯誤：%v", err)
		}
	})
}

func TestRunCycleVRFFailureDoesNotMarkRoundIncomplete(t *testing.T) {
	calls := 0
	col := lifecycleCollector(func(context.Context, interfaces.VRFReadInput) (*interfaces.PollOutput, error) {
		calls++
		return nil, errors.New("模擬單筆 VRF 讀取失敗")
	})
	s := New(openLifecycleTestDB(t, nil), clock.NewTestClock(time.Now()), nil, nil, nil, col, nil)
	defer s.Stop()
	if err := s.RunCycle(t.Context()); err != nil {
		t.Fatalf("單筆 VRF 失敗不應讓 RunCycle 回傳錯誤：%v", err)
	}
	if running, incomplete, _, _ := s.Status(); running || incomplete || calls != 2 {
		t.Fatalf("單筆 VRF 失敗應重試一次，不應標記節拍重疊，實際 in_progress=%t、round_incomplete=%t、採集次數=%d", running, incomplete, calls)
	}
}

func checkLifecycleTrigger(t *testing.T, s *Scheduler, ctx context.Context, want int) {
	t.Helper()
	rec := httptest.NewRecorder()
	s.handleTrigger(rec, httptest.NewRequestWithContext(ctx, http.MethodPost, "/sync/trigger", nil))
	if rec.Code != want {
		t.Fatalf("觸發同步應回 %d，實際 %d：%s", want, rec.Code, rec.Body.String())
	}
}

type lifecycleCollector func(context.Context, interfaces.VRFReadInput) (*interfaces.PollOutput, error)

func (f lifecycleCollector) Collect(ctx context.Context, input interfaces.VRFReadInput) (*interfaces.PollOutput, error) {
	return f(ctx, input)
}

func successfulLifecyclePoll(_ context.Context, input interfaces.VRFReadInput) (*interfaces.PollOutput, error) {
	return &interfaces.PollOutput{VRFConfigID: input.VRFConfigID, SwitchID: input.SwitchID}, nil
}

// 使用只有一筆 VRF 的資料庫替身，讓測試能控制寫入退出時機，不需要 Docker。
func openLifecycleTestDB(t *testing.T, exec func(context.Context, string) error) *sql.DB {
	t.Helper()
	db := sql.OpenDB(lifecycleConnector{exec: exec})
	t.Cleanup(func() { _ = db.Close() })
	return db
}

type lifecycleConnector struct {
	exec func(context.Context, string) error
}

func (c lifecycleConnector) Connect(context.Context) (driver.Conn, error) {
	return lifecycleConn(c), nil
}

func (c lifecycleConnector) Driver() driver.Driver { return c }

func (c lifecycleConnector) Open(string) (driver.Conn, error) {
	return c.Connect(context.Background())
}

type lifecycleConn lifecycleConnector

func (lifecycleConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (lifecycleConn) Close() error                        { return nil }
func (lifecycleConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }

func (c lifecycleConn) ExecContext(ctx context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	if c.exec != nil {
		if err := c.exec(ctx, query); err != nil {
			return nil, err
		}
	}
	return driver.RowsAffected(1), nil
}

func (lifecycleConn) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	return &lifecycleRows{}, nil
}

type lifecycleRows struct {
	read bool
}

func (*lifecycleRows) Columns() []string {
	return []string{
		"config_revision", "switch_id", "vrf_id", "mgmt_ip", "platform", "snmp_version", "snmp_port", "timeout_ms",
		"vrf_name", "snmp_context", "snmp_community_encrypted", "v3_username", "v3_auth_protocol", "v3_auth_pass_encrypted",
		"v3_priv_protocol", "v3_priv_pass_encrypted",
	}
}

func (*lifecycleRows) Close() error { return nil }

func (r *lifecycleRows) Next(dest []driver.Value) error {
	if r.read {
		return io.EOF
	}
	r.read = true
	copy(dest, []driver.Value{int64(1), int64(1), int64(10), "192.0.2.1", "ios-xe", "v2c", int64(161), int64(3000), "default", "", "", "", "", "", "", ""})
	return nil
}
