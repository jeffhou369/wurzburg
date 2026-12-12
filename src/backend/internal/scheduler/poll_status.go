package scheduler

import (
	"context"
	"crypto/rand"
	"database/sql"
	"database/sql/driver"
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
	pollConfig     = `UPDATE vrf_read_configs v JOIN switches s ON s.id = v.switch_id SET `
	pollCurrent    = ` WHERE v.id = ? AND v.switch_id = ? AND v.config_revision = ? AND v.enabled = TRUE AND s.enabled = TRUE`
	pollOwner      = pollCurrent + ` AND v.last_status = 'running' AND v.poll_attempt_owner = ?`
)

// RecoverInterruptedPolls 只供單一 app 部署在啟動時使用：上一個程序已停止，
// 且本程序尚未受理輪次，所以剩下的 running 都不是有效的進行中狀態（含升級前沒有識別碼的列）。
func RecoverInterruptedPolls(ctx context.Context, db *sql.DB) error {
	ctx, cancel := context.WithTimeout(ctx, pollWriteTimeout)
	defer cancel()
	res, err := db.ExecContext(ctx, pollWriteLimit+`UPDATE vrf_read_configs
		SET last_status = 'pending', poll_attempt_owner = NULL WHERE last_status = 'running'`)
	if err != nil {
		return err
	}
	_, err = res.RowsAffected()
	return err
}

func pollRowChanged(res sql.Result, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n != 0 && n != 1 {
		return false, fmt.Errorf("預期至多一筆輪詢資料異動，實際 %d 筆", n)
	}
	return n == 1, nil
}

func (s *Scheduler) restorePending(ctx context.Context, input interfaces.VRFReadInput, owner []byte) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pollWriteTimeout)
	defer cancel()
	_, err := pollRowChanged(s.db.ExecContext(ctx, pollWriteLimit+pollConfig+`v.last_status = 'pending', v.poll_attempt_owner = NULL`+pollOwner,
		input.VRFConfigID, input.SwitchID, input.ConfigRevision, owner))
	return err
}

type unrestoredPoll struct {
	switchID int64
	revision int64
	owner    [16]byte
}

func (p unrestoredPoll) matches(input interfaces.VRFReadInput) bool {
	return p.switchID == input.SwitchID && p.revision == input.ConfigRevision
}

func (s *Scheduler) pruneUnrestoredPolls(batches []switchBatch) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.unrestoredPolls) == 0 {
		return
	}
	var current map[int64]unrestoredPoll
	for _, batch := range batches {
		for _, input := range batch.inputs {
			if p, ok := s.unrestoredPolls[input.VRFConfigID]; ok && p.matches(input.VRFReadInput) {
				if current == nil {
					current = make(map[int64]unrestoredPoll)
				}
				current[input.VRFConfigID] = p
			}
		}
	}
	// 設定變更（含停用）會推進修訂號並重設狀態；刪除的設定也不必再送寫入。
	s.unrestoredPolls = current
}

func (s *Scheduler) retryPollRestore(ctx context.Context, input interfaces.VRFReadInput) error {
	id := input.VRFConfigID
	s.mu.Lock()
	p, ok := s.unrestoredPolls[id]
	s.mu.Unlock()
	if !ok {
		return nil
	}
	if p.matches(input) {
		// 每輪僅重試一次，不在持鎖時等資料庫。成功回覆的零列也表示已無這筆可復原的 running。
		if err := s.restorePending(ctx, input, p.owner[:]); err != nil {
			return err
		}
	}
	// 輪次不重疊，且同一筆設定在輪次內只由一個工作處理，不會刪到其他工作的紀錄。
	s.mu.Lock()
	delete(s.unrestoredPolls, id)
	if len(s.unrestoredPolls) == 0 {
		s.unrestoredPolls = nil
	}
	s.mu.Unlock()
	return nil
}

// pollOneWithRetry 讀取單一 VRF。未取消的讀取錯誤立即重試一次。
// 只有已確認結案的成功或失敗才送整併；失效、取消或無法登記的輪次都不送。
func (s *Scheduler) pollOneWithRetry(ctx context.Context, attempt pollInput) (_ *interfaces.PollOutput, _ bool, storeErr error) {
	input := attempt.VRFReadInput
	if ctx.Err() != nil {
		return nil, false, nil
	}
	writeError := func(op string, err error) error {
		slog.ErrorContext(ctx, op, "vrf_config_id", input.VRFConfigID, "error", err)
		return fmt.Errorf("%s（VRF %d）: %w", op, input.VRFConfigID, err)
	}
	if err := s.retryPollRestore(ctx, input); err != nil {
		return nil, false, writeError("再次復原 VRF 輪詢狀態失敗", err)
	}
	if ctx.Err() != nil {
		return nil, false, nil
	}

	var owner [16]byte
	if _, err := rand.Read(owner[:]); err != nil {
		return nil, false, fmt.Errorf("產生 VRF 輪詢識別碼失敗（VRF %d）: %w", input.VRFConfigID, err)
	}

	startedAt := s.clock.Now().UTC().Truncate(time.Second)
	needsRestore := true
	defer func() {
		if needsRestore {
			// 未收到寫入確認時，遠端可能已套用。只復原仍屬於這一輪的 running。
			if err := s.restorePending(ctx, input, owner[:]); err != nil {
				s.mu.Lock()
				if s.unrestoredPolls == nil {
					s.unrestoredPolls = make(map[int64]unrestoredPoll)
				}
				s.unrestoredPolls[input.VRFConfigID] = unrestoredPoll{switchID: input.SwitchID, revision: input.ConfigRevision, owner: owner}
				s.mu.Unlock()
				storeErr = errors.Join(storeErr, writeError("復原 VRF 輪詢狀態失敗", err))
			}
		}
	}()

	startCtx, cancelStart := context.WithTimeout(context.WithoutCancel(ctx), pollWriteTimeout)
	claimed, err := pollRowChanged(s.db.ExecContext(startCtx, pollWriteLimit+pollConfig+
		`v.last_status = 'running', v.last_poll_at = ?, v.poll_attempt_owner = ?`+pollCurrent+` AND v.last_status <> 'running'`,
		startedAt, owner[:], input.VRFConfigID, input.SwitchID, input.ConfigRevision))
	cancelStart()
	if err != nil {
		return nil, false, writeError("登記 VRF 輪詢開始失敗", err)
	}
	if !claimed {
		needsRestore = false
		return nil, false, nil
	}
	if ctx.Err() != nil {
		return nil, false, nil
	}

	// 本機解密失敗直接登記這筆 VRF 的讀取失敗，不發出請求或重試。
	readInput, err := attempt.credentials.Resolve(s.cipher, input)
	var out *interfaces.PollOutput
	retried := false
	if err == nil {
		out, err = s.collector.Collect(ctx, readInput)
		retried = err != nil && ctx.Err() == nil
		if retried {
			out, err = s.collector.Collect(ctx, readInput)
		}
	}
	if ctx.Err() != nil {
		return nil, false, nil
	}

	// 讀取已結束才受理真實結果的登記；如果取消與登記重疊，仍在限時內等已受理的寫入回覆。
	finishedAt := s.clock.Now().UTC().Truncate(time.Second)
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

	writeCtx, cancelWrite := context.WithTimeout(context.WithoutCancel(ctx), pollWriteTimeout)
	defer cancelWrite()
	finished, finishErr := s.finishPoll(writeCtx, input, owner[:], startedAt, finishedAt, success, retried, learned, errClass, errMsg)
	if finishErr != nil {
		return nil, false, writeError("登記 VRF 輪詢結果失敗", finishErr)
	}
	needsRestore = false
	if !finished {
		return nil, false, nil
	}
	if !success {
		slog.WarnContext(ctx, "VRF 採集失敗", "switch_id", input.SwitchID, "vrf_config_id", input.VRFConfigID, "error_class", errClass, "retried", retried)
		return nil, true, nil
	}
	result := *out
	result.ConfigRevision = input.ConfigRevision
	return &result, false, nil
}

func (s *Scheduler) finishPoll(ctx context.Context, input interfaces.VRFReadInput, owner []byte, startedAt, finishedAt time.Time,
	success, retried bool, learned int, errClass, errMsg string,
) (_ bool, resultErr error) {
	// 使用同一條專用連線，讓交易的 COMMIT／ROLLBACK 也能沿用寫入期限（sql.Tx.Commit 不接受 context）。
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = conn.Close() }()
	committed := false
	defer func() {
		if committed {
			return
		}
		if _, err := conn.ExecContext(ctx, `ROLLBACK`); err != nil && !errors.Is(err, sql.ErrConnDone) {
			// 無法確認回滾時，不把可能仍有未提交交易的連線還給連線池。
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
			resultErr = errors.Join(resultErr, fmt.Errorf("回滾輪詢交易失敗: %w", err))
		}
	}()
	if _, err := conn.ExecContext(ctx, `START TRANSACTION`); err != nil {
		return false, err
	}

	// 先以帶條件的 UPDATE 鎖住並確認仍是現行輪次，再寫歷史；任一步失敗都不發布結果。
	var changed bool
	if success {
		changed, err = pollRowChanged(conn.ExecContext(ctx, pollWriteLimit+pollConfig+`v.last_status = 'success', v.poll_attempt_owner = NULL,
			v.last_poll_at = ?, v.last_success_at = ?, v.last_error_class = '', v.last_error_summary = '', v.last_learned_count = ?`+pollOwner,
			finishedAt, finishedAt, learned, input.VRFConfigID, input.SwitchID, input.ConfigRevision, owner))
	} else {
		changed, err = pollRowChanged(conn.ExecContext(ctx, pollWriteLimit+pollConfig+`v.last_status = 'failed', v.poll_attempt_owner = NULL,
			v.last_poll_at = ?, v.last_error_class = ?, v.last_error_summary = ?`+pollOwner,
			finishedAt, errClass, errMsg, input.VRFConfigID, input.SwitchID, input.ConfigRevision, owner))
	}
	if err != nil || !changed {
		return false, err
	}

	inserted, err := pollRowChanged(conn.ExecContext(ctx, pollWriteLimit+`INSERT INTO poll_runs
		(vrf_config_id, switch_id, started_at, finished_at, is_success, retried, learned_count, error_class, error_summary, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		input.VRFConfigID, input.SwitchID, startedAt, finishedAt, success, retried, learned, errClass, errMsg, finishedAt))
	if err != nil {
		return false, fmt.Errorf("登記輪詢歷史紀錄失敗: %w", err)
	}
	if !inserted {
		return false, errors.New("未新增輪詢歷史紀錄")
	}
	if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
		return false, fmt.Errorf("提交輪詢交易失敗: %w", err)
	}
	committed = true
	return true, nil
}
