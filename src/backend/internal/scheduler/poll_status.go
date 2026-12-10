package scheduler

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jeffhou369/wurzburg/backend/internal/interfaces"
)

const (
	pollWriteTimeout = 5 * time.Second
	// Go 端關閉連線不代表伺服器已停止執行。先限制 MariaDB 執行及列鎖等待，
	// 客戶端再留時間等候回覆，不以輪次的取消直接中斷這些短寫入。
	pollWriteLimit = `SET STATEMENT max_statement_time=2, innodb_lock_wait_timeout=2 FOR `
	pollOwner      = ` WHERE id = ? AND config_revision = ? AND last_status = 'running' AND last_poll_at = ?`
)

// RecoverInterruptedPolls 只供單一 app 部署在啟動時使用：上一個程序已停止，
// 且本程序尚未受理輪次，所以剩下的 running 都不是有效的進行中狀態。
func RecoverInterruptedPolls(ctx context.Context, db *sql.DB) error {
	ctx, cancel := context.WithTimeout(ctx, pollWriteTimeout)
	defer cancel()
	_, err := db.ExecContext(ctx, pollWriteLimit+`UPDATE vrf_read_configs SET last_status = 'pending' WHERE last_status = 'running'`)
	return err
}

func (s *Scheduler) nextPollStamp() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	// last_poll_at 只存到秒。即使同一秒手動觸發下一輪，或時鐘倒退，
	// 同一個排程器也不重用 running 的識別值。完成時仍寫實際完成時間。
	stamp := s.clock.Now().UTC().Truncate(time.Second)
	if !stamp.After(s.lastPollStamp) {
		stamp = s.lastPollStamp.Add(time.Second)
	}
	s.lastPollStamp = stamp
	return stamp
}

func (s *Scheduler) restorePending(ctx context.Context, input interfaces.VRFReadInput, stamp time.Time) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pollWriteTimeout)
	defer cancel()
	_, err := s.db.ExecContext(ctx, pollWriteLimit+`UPDATE vrf_read_configs SET last_status = 'pending'`+pollOwner,
		input.VRFConfigID, input.ConfigRevision, stamp)
	return err
}

// pollOneWithRetry 讀取單一 VRF。未取消的讀取錯誤立即重試一次。
func (s *Scheduler) pollOneWithRetry(ctx context.Context, input interfaces.VRFReadInput, stamp time.Time) (_ *interfaces.PollOutput, storeErr error) {
	if ctx.Err() != nil {
		return nil, nil
	}

	startedAt := s.clock.Now()
	complete := false
	writeError := func(op string, err error) {
		if err != nil {
			slog.ErrorContext(ctx, op, "vrf_config_id", input.VRFConfigID, "error", err)
			storeErr = errors.Join(storeErr, fmt.Errorf("%s（VRF %d）: %w", op, input.VRFConfigID, err))
		}
	}
	defer func() {
		if !complete {
			// 即使 running 寫入沒收到確認，也要嘗試復原：遠端可能已套用。
			// 只碰仍屬於這一輪的 running，不動完成結果、修訂後的設定或歷史紀錄。
			writeError("復原 VRF 輪詢狀態失敗", s.restorePending(ctx, input, stamp))
		}
	}()

	startCtx, cancelStart := context.WithTimeout(context.WithoutCancel(ctx), pollWriteTimeout)
	_, startErr := s.db.ExecContext(startCtx, pollWriteLimit+`UPDATE vrf_read_configs SET last_status = 'running', last_poll_at = ?
		WHERE id = ? AND config_revision = ? AND (last_status <> 'running' OR last_poll_at IS NULL OR last_poll_at < ?)`,
		stamp, input.VRFConfigID, input.ConfigRevision, stamp)
	cancelStart()
	writeError("登記 VRF 輪詢開始失敗", startErr)
	if ctx.Err() != nil {
		return nil, storeErr
	}

	out, err := s.collector.Collect(ctx, input)
	retried := err != nil && ctx.Err() == nil
	if retried {
		out, err = s.collector.Collect(ctx, input)
	}
	if ctx.Err() != nil {
		return nil, storeErr
	}

	// 讀取已結束才受理真實結果的登記；如果取消與登記重疊，仍在限時內等已受理的寫入回覆。
	writeCtx, cancelWrite := context.WithTimeout(context.WithoutCancel(ctx), pollWriteTimeout)
	defer cancelWrite()
	finishedAt := s.clock.Now()
	success := err == nil && out != nil
	learned, errClass, errMsg := 0, "", ""
	if success {
		learned = len(out.ARPObservations)
	} else {
		errClass, errMsg = "unknown", "讀取失敗"
		if err != nil {
			errMsg = err.Error()
			var ce *interfaces.CollectError
			if errors.As(err, &ce) {
				errClass = string(ce.Class)
			}
		}
	}

	_, historyErr := s.db.ExecContext(writeCtx, pollWriteLimit+`INSERT INTO poll_runs
		(vrf_config_id, switch_id, started_at, finished_at, is_success, retried, learned_count, error_class, error_summary, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		input.VRFConfigID, input.SwitchID, startedAt, finishedAt, success, retried, learned, errClass, errMsg, finishedAt)
	writeError("登記輪詢歷史紀錄失敗", historyErr)

	var finishErr error
	if success {
		_, finishErr = s.db.ExecContext(writeCtx, pollWriteLimit+`UPDATE vrf_read_configs SET last_status = 'success',
			last_poll_at = ?, last_success_at = ?, last_error_class = '', last_error_summary = '', last_learned_count = ?`+pollOwner,
			finishedAt, finishedAt, learned, input.VRFConfigID, input.ConfigRevision, stamp)
	} else {
		_, finishErr = s.db.ExecContext(writeCtx, pollWriteLimit+`UPDATE vrf_read_configs SET last_status = 'failed',
			last_poll_at = ?, last_error_class = ?, last_error_summary = ?`+pollOwner,
			finishedAt, errClass, errMsg, input.VRFConfigID, input.ConfigRevision, stamp)
		slog.WarnContext(ctx, "VRF 採集失敗", "switch_id", input.SwitchID, "vrf_config_id", input.VRFConfigID, "error_class", errClass, "retried", retried)
	}
	complete = finishErr == nil
	writeError("登記 VRF 輪詢結果失敗", finishErr)
	if !success {
		return nil, storeErr
	}
	result := *out
	result.ConfigRevision = input.ConfigRevision
	return &result, storeErr
}
