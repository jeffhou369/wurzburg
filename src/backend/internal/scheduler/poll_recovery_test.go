package scheduler

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jeffhou369/wurzburg/backend/internal/clock"
	"github.com/jeffhou369/wurzburg/backend/internal/interfaces"
	"github.com/jeffhou369/wurzburg/backend/internal/pipeline"
)

func TestPollCycleRecoversAfterFinishAndRestoreFail(t *testing.T) {
	for _, tc := range []struct {
		name     string
		blocked  bool
		readFail bool
	}{
		{name: "資料庫暫斷", readFail: true},
		{name: "寫入與還原逾時", blocked: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				state := newPollStatusState("pending", 0)
				dbFault := func(context.Context) error { return errPollStatusDB }
				if tc.blocked {
					dbFault = func(ctx context.Context) error {
						<-ctx.Done()
						return ctx.Err()
					}
				}
				state.beforeCommit, state.beforeRestore = dbFault, dbFault
				calls, dispatched := 0, 0
				faulted := true
				col := lifecycleCollector(func(ctx context.Context, in interfaces.VRFReadInput) (*interfaces.PollOutput, error) {
					calls++
					if faulted && tc.readFail {
						return nil, errors.New("模擬採集失敗")
					}
					return successfulLifecyclePoll(ctx, in)
				})
				p := pipeline.New(nil, pollStatusReconciler(func(out []*interfaces.PollOutput, failed []int64) {
					if faulted || len(out) != 1 || out[0].VRFConfigID != 10 || len(failed) != 0 {
						t.Fatalf("只可送交下一輪已確認的結果：成功=%v、失敗=%v", out, failed)
					}
					dispatched++
				}))
				started := time.Now()
				now := started.UTC().Truncate(time.Second)
				s := New(openPollStatusTestDB(t, state), clock.NewTestClock(now), nil, nil, nil, col, p)
				defer s.Stop()
				err := s.RunCycle(t.Context())
				wantCalls, wantErr := 1, errPollStatusDB
				if tc.readFail {
					wantCalls++
				}
				if tc.blocked {
					wantErr = context.DeadlineExceeded
					if elapsed := time.Since(started); elapsed != 2*pollWriteTimeout {
						t.Fatalf("提交與還原應各有既有期限：%v", elapsed)
					}
				}
				if !errors.Is(err, wantErr) || state.status != "running" || len(state.owners) != 1 || state.owner != state.owners[0] || len(state.history) != 0 || calls != wantCalls || dispatched != 0 {
					t.Fatalf("第一輪應留下已退出工作的 running，不新增歷史或整併：狀態=%+v、採集=%d、錯誤=%v", state, calls, err)
				}

				faulted = false
				state.beforeCommit, state.beforeRestore = nil, nil
				if err := s.RunCycle(t.Context()); err != nil {
					t.Fatal(err)
				}
				if calls != wantCalls+1 || dispatched != 1 || state.status != "success" || state.owner != [16]byte{} || len(state.history) != 1 || !state.history[0].success {
					t.Fatalf("不重啟的下一輪必須真正採集並結案：狀態=%+v、採集=%d、整併=%d", state, calls, dispatched)
				}
				if len(state.owners) != 2 || state.owners[0] == state.owners[1] || !state.lastPollAt.Equal(now) {
					t.Fatalf("同秒重新受理仍須使用新識別碼與真實時間：%+v", state)
				}
			})
		})
	}
}

func TestPollCycleRestoreLeavesOtherOwnersAndCompletedResultsIntact(t *testing.T) {
	for _, scenario := range []string{"其他 owner 仍在執行", "相同 owner 已完成", "提交成功但回覆遺失"} {
		t.Run(scenario, func(t *testing.T) {
			state := newPollStatusState("pending", 0)
			fixture := &pollRecoveryDB{primary: state, restore: func(context.Context) error { return errPollStatusDB }}
			state.fault = "finish"
			if scenario == "提交成功但回覆遺失" {
				state.fault = "committed"
			}
			calls, dispatched := 0, 0
			col := lifecycleCollector(func(ctx context.Context, in interfaces.VRFReadInput) (*interfaces.PollOutput, error) {
				calls++
				return successfulLifecyclePoll(ctx, in)
			})
			p := pipeline.New(nil, pollStatusReconciler(func(out []*interfaces.PollOutput, failed []int64) {
				if len(out) != 1 || len(failed) != 0 {
					t.Fatalf("不得重送未確認的結果：成功=%v、失敗=%v", out, failed)
				}
				dispatched++
			}))
			s := New(fixture.open(t), clock.NewTestClock(time.Now()), nil, nil, nil, col, p)
			defer s.Stop()
			if err := s.RunCycle(t.Context()); !errors.Is(err, errPollStatusDB) || calls != 1 || dispatched != 0 || fixture.restores != 1 {
				t.Fatalf("第一輪應嘗試還原但不能送出未確認結果：採集=%d、整併=%d、還原=%d、錯誤=%v", calls, dispatched, fixture.restores, err)
			}

			wantNew := 1
			switch scenario {
			case "其他 owner 仍在執行":
				state.owner[0] ^= 1
				wantNew = 0
			case "相同 owner 已完成":
				state.status = "success"
				state.history = append(state.history, pollStatusHistory{success: true})
			case "提交成功但回覆遺失":
				if state.status != "success" || len(state.history) != 1 || state.owner != [16]byte{} {
					t.Fatalf("替身應已真正提交交易：%+v", state)
				}
			}
			wantRow, priorRuns := state.pollStatusRow, len(state.history)
			state.fault, fixture.restore = "", nil
			state.beforeStart = func(context.Context) error {
				if state.pollStatusRow != wantRow || len(state.history) != priorRuns || fixture.restores != 2 {
					return fmt.Errorf("應先按舊 owner 嘗試還原，但不可覆寫現存輪次或歷史：狀態=%+v、還原=%d", state, fixture.restores)
				}
				return nil
			}
			if err := s.RunCycle(t.Context()); err != nil {
				t.Fatal(err)
			}
			if calls != 1+wantNew || dispatched != wantNew || len(state.history) != priorRuns+wantNew {
				t.Fatalf("只允許新受理的採集結案：狀態=%+v、採集=%d、整併=%d", state, calls, dispatched)
			}
			if wantNew == 0 {
				if err := s.RunCycle(t.Context()); err != nil || state.pollStatusRow != wantRow || fixture.restores != 2 || calls != 1 {
					t.Fatalf("確認是其他 owner 後不應反覆清理或接管：狀態=%+v、還原=%d、錯誤=%v", state, fixture.restores, err)
				}
			}
		})
	}
}

func TestPollCycleForgetsObsoleteRecoveryEntries(t *testing.T) {
	for _, change := range []string{"修訂變更", "VRF 刪除", "VRF 停用", "交換器停用"} {
		t.Run(change, func(t *testing.T) {
			state := newPollStatusState("pending", 0)
			state.fault = "finish"
			fixture := &pollRecoveryDB{primary: state, restore: func(context.Context) error { return errPollStatusDB }}
			calls := 0
			col := lifecycleCollector(func(ctx context.Context, in interfaces.VRFReadInput) (*interfaces.PollOutput, error) {
				calls++
				return successfulLifecyclePoll(ctx, in)
			})
			s := New(fixture.open(t), clock.NewTestClock(time.Now()), nil, nil, nil, col, nil)
			defer s.Stop()
			if err := s.RunCycle(t.Context()); !errors.Is(err, errPollStatusDB) || state.status != "running" || fixture.restores != 1 || calls != 1 {
				t.Fatalf("應先留下尚待復原的原輪次：狀態=%+v、錯誤=%v", state, err)
			}
			prior := state.pollStatusRow
			switch change {
			case "修訂變更":
				state.revision++
			case "VRF 刪除":
				fixture.deleted = true
			case "VRF 停用":
				state.vrfDisabled = true
			case "交換器停用":
				state.switchDisabled = true
			}
			current := state.pollStatusRow
			if err := s.RunCycle(t.Context()); err != nil || state.pollStatusRow != current || fixture.restores != 1 || calls != 1 {
				t.Fatalf("失效設定不能繼續清理，也不能覆寫新修訂：狀態=%+v、錯誤=%v", state, err)
			}

			// 只在替身中重新列出原鍵，讓殘留的記憶體重試紀錄能被寫入計數偵測到。
			// 提供的是可正常受理的 pending，不會仿造一筆仍在執行的舊輪次。
			fixture.deleted, state.vrfDisabled, state.switchDisabled = false, false, false
			state.revision, state.status, state.owner, state.fault = prior.revision, "pending", [16]byte{}, ""
			if err := s.RunCycle(t.Context()); err != nil || calls != 2 || fixture.restores != 1 || state.status != "success" || len(state.history) != 1 {
				t.Fatalf("失效紀錄應已遺忘，不能阻礙正常受理：狀態=%+v、還原=%d、採集=%d、錯誤=%v", state, fixture.restores, calls, err)
			}
		})
	}
}

func TestPollCycleBlockedRestoreLetsAnotherSwitchFinish(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		primary, other := newPollStatusState("pending", 0), newPollStatusState("pending", 0)
		primary.fault = "finish"
		fixture := &pollRecoveryDB{primary: primary, other: other, restore: func(context.Context) error { return errPollStatusDB }}
		s := New(fixture.open(t), clock.NewTestClock(time.Now()), nil, nil, nil, lifecycleCollector(successfulLifecyclePoll), nil)
		defer s.Stop()
		if err := s.RunCycle(t.Context()); !errors.Is(err, errPollStatusDB) || len(primary.history) != 0 || len(other.history) != 1 || fixture.restores != 1 {
			t.Fatalf("第一輪應僅有受影響的 VRF 未結案：%v", err)
		}

		primary.fault = ""
		fixture.restore = func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		}
		started := time.Now()
		done := make(chan error, 1)
		go func() { done <- s.RunCycle(t.Context()) }()
		synctest.Wait()
		if fixture.restores != 2 || primary.status != "running" || len(primary.owners) != 1 || len(other.history) != 2 || other.status != "success" {
			t.Fatalf("還原卡住時，另一台交換器應先完成：還原=%d、受阻=%+v、另一筆=%+v", fixture.restores, primary, other)
		}
		select {
		case err := <-done:
			t.Fatalf("尚未解除的還原仍應由本輪等待：%v", err)
		default:
		}
		if err := <-done; !errors.Is(err, context.DeadlineExceeded) || time.Since(started) != pollWriteTimeout || fixture.restores != 2 {
			t.Fatalf("本輪只可限時嘗試一次還原：耗時=%v、還原=%d、錯誤=%v", time.Since(started), fixture.restores, err)
		}

		fixture.restore = nil
		if err := s.RunCycle(t.Context()); err != nil || fixture.restores != 3 || len(primary.owners) != 2 || len(primary.history) != 1 || primary.status != "success" || len(other.history) != 3 {
			t.Fatalf("故障解除後兩筆都應正常結案：受阻=%+v、另一筆=%+v、錯誤=%v", primary, other, err)
		}
	})
}

// 延用既有狀態替身的 SQL 條件與交易檢查；加上第二筆來源及比 WHERE 判斷更早的連線故障。
type pollRecoveryDB struct {
	lifecycleConnector
	primary, other *pollStatusTestDB
	deleted        bool
	restore        func(context.Context) error
	restores       int
}

func (d *pollRecoveryDB) open(t *testing.T) *sql.DB {
	t.Helper()
	db := sql.OpenDB(d)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func (d *pollRecoveryDB) Connect(context.Context) (driver.Conn, error) {
	return &pollRecoveryConn{db: d, primary: pollStatusConn{state: d.primary}, other: pollStatusConn{state: d.other}}, nil
}

type pollRecoveryConn struct {
	lifecycleConn
	db             *pollRecoveryDB
	primary, other pollStatusConn
	inTx           bool
	tx             *pollStatusConn
}

func (c *pollRecoveryConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	switch query {
	case "START TRANSACTION":
		c.inTx = true
		return driver.RowsAffected(0), nil
	case "COMMIT", "ROLLBACK":
		tx := c.tx
		c.inTx, c.tx = false, nil
		if tx != nil {
			return tx.ExecContext(ctx, query, args)
		}
		if query == "ROLLBACK" {
			return driver.RowsAffected(0), nil
		}
		return nil, errors.New("沒有可提交的輪次")
	}

	if strings.Contains(query, "UPDATE vrf_read_configs v JOIN switches s") {
		key := len(args) - 4
		if strings.Contains(query, "v.last_status = 'running', v.last_poll_at = ?") {
			key++
		}
		if key < 0 {
			return nil, fmt.Errorf("輪詢寫入缺少設定鍵：%s", query)
		}
		target := &c.primary
		switch {
		case args[key].Value == int64(20) && args[key+1].Value == int64(2) && c.db.other != nil:
			target = &c.other
			args = append([]driver.NamedValue(nil), args...)
			args[key].Value, args[key+1].Value = int64(10), int64(1)
		case args[key].Value == int64(10) && args[key+1].Value == int64(1):
			if strings.Contains(query, "v.last_status = 'pending', v.poll_attempt_owner = NULL") {
				c.db.restores++
				if c.db.restore != nil {
					if err := c.db.restore(ctx); err != nil {
						return nil, err
					}
				}
			}
			if c.db.deleted {
				return driver.RowsAffected(0), nil
			}
		default:
			return nil, fmt.Errorf("未預期的輪詢寫入：%s、%v", query, args)
		}
		if c.inTx && c.tx == nil {
			// 交易第一次指定 VRF 時，才將該列交給既有的單列交易替身。
			c.tx = target
			if _, err := c.tx.ExecContext(ctx, "START TRANSACTION", nil); err != nil {
				return nil, err
			}
		}
		return target.ExecContext(ctx, query, args)
	}
	if c.tx != nil {
		return c.tx.ExecContext(ctx, query, args)
	}
	return c.primary.ExecContext(ctx, query, args)
}

func (c *pollRecoveryConn) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	rows := &pollRecoveryRows{}
	for i, state := range []*pollStatusTestDB{c.db.primary, c.db.other} {
		if state == nil || state.vrfDisabled || state.switchDisabled || (i == 0 && c.db.deleted) {
			continue
		}
		values := make([]driver.Value, len(rows.Columns()))
		if err := (&lifecycleRows{}).Next(values); err != nil {
			return nil, err
		}
		values[0], values[1], values[2] = state.revision, int64(i+1), int64((i+1)*10)
		rows.values = append(rows.values, values)
	}
	return rows, nil
}

type pollRecoveryRows struct {
	lifecycleRows
	values [][]driver.Value
}

func (r *pollRecoveryRows) Next(dest []driver.Value) error {
	if len(r.values) == 0 {
		return io.EOF
	}
	copy(dest, r.values[0])
	r.values = r.values[1:]
	return nil
}
