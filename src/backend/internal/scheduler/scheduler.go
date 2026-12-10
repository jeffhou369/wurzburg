package scheduler

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jeffhou369/wurzburg/backend/internal/audit"
	"github.com/jeffhou369/wurzburg/backend/internal/auth"
	"github.com/jeffhou369/wurzburg/backend/internal/clock"
	"github.com/jeffhou369/wurzburg/backend/internal/crypto"
	"github.com/jeffhou369/wurzburg/backend/internal/interfaces"
	"github.com/jeffhou369/wurzburg/backend/internal/pipeline"
	"github.com/jeffhou369/wurzburg/backend/internal/settings"
)

const pollInterval = 3 * time.Minute

var (
	errStopped         = errors.New("系統正在關閉，無法啟動同步")
	errCycleInProgress = errors.New("上一輪輪詢尚未結束，跳過本次啟動")
)

// Scheduler 負責協調 3 分鐘定期 SNMP 輪詢、重試、並行控管與讀取結果紀錄。
type Scheduler struct {
	db        *sql.DB
	clock     clock.Clock
	cipher    *crypto.Cipher
	settings  *settings.Store
	audit     *audit.Logger
	collector interfaces.Collector
	pipeline  *pipeline.PollPipeline

	serviceCtx context.Context
	cancel     context.CancelFunc
	cycles     sync.WaitGroup
	done       chan struct{}

	mu              sync.Mutex
	stopped         bool
	inProgress      bool
	roundIncomplete bool
	lastSyncAt      *time.Time
	lastSyncSuccess bool
}

// New 建立可獨立使用的排程器，呼叫 Stop 可取消輪次並封住受理入口。
func New(
	db *sql.DB,
	clk clock.Clock,
	cipher *crypto.Cipher,
	sett *settings.Store,
	aud *audit.Logger,
	col interfaces.Collector,
	pipe *pipeline.PollPipeline,
) *Scheduler {
	return NewWithContext(context.Background(), db, clk, cipher, sett, aud, col, pipe)
}

// NewWithContext 從組裝時起綁定服務生命週期；即使未啟動定時迴圈，也能受理及取消手動同步。
func NewWithContext(
	ctx context.Context,
	db *sql.DB,
	clk clock.Clock,
	cipher *crypto.Cipher,
	sett *settings.Store,
	aud *audit.Logger,
	col interfaces.Collector,
	pipe *pipeline.PollPipeline,
) *Scheduler {
	if clk == nil {
		clk = clock.NewRealClock()
	}
	serviceCtx, cancel := context.WithCancel(ctx)
	return &Scheduler{
		db:         db,
		clock:      clk,
		cipher:     cipher,
		settings:   sett,
		audit:      aud,
		collector:  col,
		pipeline:   pipe,
		serviceCtx: serviceCtx,
		cancel:     cancel,
		done:       make(chan struct{}),
	}
}

func (s *Scheduler) RegisterRoutes(api chi.Router) {
	api.With(auth.RequireAdmin).Post("/sync/trigger", s.handleTrigger)
	api.With(auth.RequireAuth).Get("/sync/status", s.handleStatus)
}

func (s *Scheduler) Status() (inProgress, roundIncomplete bool, lastSyncAt *time.Time, lastSyncSuccess bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inProgress, s.roundIncomplete, s.lastSyncAt, s.lastSyncSuccess
}

func (s *Scheduler) handleStatus(w http.ResponseWriter, r *http.Request) {
	inProg, incomplete, last, lastSuccess := s.Status()
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"in_progress":       inProg,
		"round_incomplete":  incomplete,
		"last_sync_at":      last,
		"last_sync_success": lastSuccess,
	})
}

func (s *Scheduler) handleTrigger(w http.ResponseWriter, r *http.Request) {
	// 在回應前完成登錄，讓緊接著查詢狀態的呼叫端能看到這一輪已受理。
	if err := s.begin(s.serviceCtx, false); err != nil {
		if errors.Is(err, errCycleInProgress) {
			auth.WriteError(w, http.StatusConflict, "sync_in_progress", "目前已有同步輪次正在執行中")
		} else {
			auth.WriteError(w, http.StatusServiceUnavailable, "shutting_down", "系統正在關閉，無法啟動立即同步")
		}
		return
	}
	s.launchCycle(3*time.Minute, "手動觸發的同步輪次執行異常")

	u := auth.UserFromContext(r.Context())
	if s.audit != nil && u != nil {
		s.audit.Log(r.Context(), u.Username, u.Role, r.RemoteAddr, "sync.manual_trigger", "sync", "all", "手動觸發立即同步", nil)
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusAccepted)
	_, _ = w.Write([]byte(`{"message":"已觸發立即同步"}`))
}

// StartBackgroundLoop 每 3 分鐘嘗試啟動一輪；輪次執行時仍會處理後續節拍。
// 迴圈停止時會取消輪次，呼叫 Wait 才會等待已受理的工作退出。
func (s *Scheduler) StartBackgroundLoop(ctx context.Context) {
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	defer s.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-s.serviceCtx.Done():
			return
		case <-ticker.C:
			if err := s.begin(ctx, true); err != nil {
				if errors.Is(err, errCycleInProgress) {
					slog.WarnContext(ctx, "上一輪輪詢尚未結束，跳過本次定時啟動")
				}
				continue
			}
			s.launchCycle(0, "輪詢週期執行異常")
		}
	}
}

// Stop 封住受理入口並取消所有輪次，不等待工作退出。
func (s *Scheduler) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return
	}
	s.stopped = true
	s.cancel()

	// begin 與 Stop 共用受理鎖。此後不會再 Add，且所有 Wait 共用這個完成訊號。
	go func() {
		s.cycles.Wait()
		close(s.done)
	}()
}

// Wait 停止排程並等待已受理的輪次退出。等待期限不會改變實際的完成狀態。
func (s *Scheduler) Wait(ctx context.Context) error {
	s.Stop()
	select {
	case <-s.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type switchBatch struct {
	switchID int64
	inputs   []interfaces.VRFReadInput
}

// RunCycle 同步執行一個輪詢節拍，供需要直接驅動輪次的呼叫端使用。
func (s *Scheduler) RunCycle(ctx context.Context) error {
	if err := s.begin(ctx, true); err != nil {
		return err
	}
	success := false
	defer func() { s.finishCycle(success) }()

	// 保留呼叫方的期限與取消訊號，也讓服務關閉能中止這一輪。
	cycleCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cancelDone := make(chan struct{})
	stop := context.AfterFunc(s.serviceCtx, func() {
		cancel()
		close(cancelDone)
	})
	defer func() {
		if !stop() {
			<-cancelDone
		}
	}()
	if s.serviceCtx.Err() != nil {
		cancel()
	}
	err := s.runStarted(cycleCtx)
	success = err == nil
	return err
}

// begin 在同一把鎖內判斷重疊、更新狀態與登錄工作；登錄成功才可執行或啟動 goroutine。
func (s *Scheduler) begin(ctx context.Context, scheduled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped || s.serviceCtx.Err() != nil {
		return errStopped
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.inProgress {
		if scheduled {
			s.roundIncomplete = true
		}
		return errCycleInProgress
	}
	s.inProgress = true
	s.roundIncomplete = false
	s.cycles.Add(1)
	return nil
}

// launchCycle 啟動已登錄的背景輪次，不依賴 HTTP 請求的 context。
func (s *Scheduler) launchCycle(timeout time.Duration, failureMessage string) {
	go func() {
		success := false
		defer func() { s.finishCycle(success) }()
		ctx := s.serviceCtx
		if timeout > 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, timeout)
			defer cancel()
		}
		err := s.runStarted(ctx)
		success = err == nil
		if err != nil && s.serviceCtx.Err() == nil {
			slog.WarnContext(ctx, failureMessage, "error", err)
		}
	}()
}

// finishCycle 在工作完成後才更新狀態並解除登錄，讓下一輪得以進入。
func (s *Scheduler) finishCycle(success bool) {
	now := s.clock.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inProgress = false
	s.lastSyncAt = &now
	s.lastSyncSuccess = success
	s.cycles.Done()
}

// runStarted 執行已由 begin 標記開始的一輪輪詢。
func (s *Scheduler) runStarted(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.db == nil || s.collector == nil {
		return nil
	}

	batches, err := s.loadEnabledBatches(ctx)
	if err != nil {
		return fmt.Errorf("載入交換器讀取清單失敗: %w", err)
	}

	maxConcurrency := 12
	if s.settings != nil {
		maxConcurrency = s.settings.GetInt(ctx, "poll_concurrency", 12)
	}
	if maxConcurrency < 1 {
		maxConcurrency = 1
	}

	sem := make(chan struct{}, maxConcurrency)
	var wg sync.WaitGroup
	var resMu sync.Mutex
	var successOutputs []*interfaces.PollOutput
	var failedVRFConfigIDs []int64

	// 不同交換器之間受上限並行，同一台交換器內部的多筆 VRF 讀取設定循序執行
	for _, batch := range batches {
		wg.Add(1)
		go func(b switchBatch) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()

			for _, input := range b.inputs {
				if ctx.Err() != nil {
					return
				}
				out, ok := s.pollOneWithRetry(ctx, input)
				resMu.Lock()
				if ok && out != nil {
					successOutputs = append(successOutputs, out)
				} else {
					failedVRFConfigIDs = append(failedVRFConfigIDs, input.VRFConfigID)
				}
				resMu.Unlock()
			}
		}(batch)
	}

	wg.Wait()
	if err := ctx.Err(); err != nil {
		// 停止時不將只做了一部分的採集結果送進整併。
		return err
	}

	// 單一 VRF 讀取失敗不算本輪失敗（已記入該 VRF 的狀態，並以 failedVRFConfigIDs 交給整併步驟）；
	// 但管理範圍或狀態整併步驟失敗代表本輪結果沒有正確落地，必須往上傳回，不可只寫日誌。
	var pipelineErr error
	if s.pipeline != nil && (len(successOutputs) > 0 || len(failedVRFConfigIDs) > 0) {
		if err := s.pipeline.Process(ctx, successOutputs, failedVRFConfigIDs); err != nil {
			slog.ErrorContext(ctx, "處理輪詢讀取管線失敗", "error", err)
			pipelineErr = fmt.Errorf("處理輪詢讀取管線失敗: %w", err)
		}
	}

	// 歷史紀錄清理與管線結果無關，即使管線失敗也照常執行
	_, _ = s.CleanupOldPollRuns(ctx)
	if pipelineErr != nil {
		return pipelineErr
	}
	return ctx.Err()
}

// pollOneWithRetry 讀取單一 VRF 設定，失敗時立即重試一次（總嘗試次數固定為 2）。
func (s *Scheduler) pollOneWithRetry(ctx context.Context, input interfaces.VRFReadInput) (*interfaces.PollOutput, bool) {
	startedAt := s.clock.Now()
	_, _ = s.db.ExecContext(ctx, `UPDATE vrf_read_configs SET last_status = 'running', last_poll_at = ? WHERE id = ? AND config_revision = ?`, startedAt, input.VRFConfigID, input.ConfigRevision)
	if ctx.Err() != nil {
		return nil, false
	}

	var out *interfaces.PollOutput
	var err error
	retried := false

	out, err = s.collector.Collect(ctx, input)
	if err != nil && ctx.Err() == nil {
		retried = true
		out, err = s.collector.Collect(ctx, input)
	}
	if ctx.Err() != nil {
		return nil, false
	}

	finishedAt := s.clock.Now()

	if err == nil && out != nil {
		learned := len(out.ARPObservations)
		_, _ = s.db.ExecContext(
			ctx,
			`INSERT INTO poll_runs (vrf_config_id, switch_id, started_at, finished_at, is_success, retried, learned_count, error_class, error_summary, created_at)
			 VALUES (?, ?, ?, ?, TRUE, ?, ?, '', '', ?)`,
			input.VRFConfigID, input.SwitchID, startedAt, finishedAt, retried, learned, finishedAt,
		)
		_, _ = s.db.ExecContext(
			ctx,
			`UPDATE vrf_read_configs SET last_status = 'success', last_poll_at = ?, last_success_at = ?, last_error_class = '', last_error_summary = '', last_learned_count = ? WHERE id = ? AND config_revision = ?`,
			finishedAt, finishedAt, learned, input.VRFConfigID, input.ConfigRevision,
		)
		result := *out
		result.ConfigRevision = input.ConfigRevision
		return &result, true
	}

	errClass := "unknown"
	errMsg := "讀取失敗"
	if err != nil {
		errMsg = err.Error()
		var ce *interfaces.CollectError
		if errors.As(err, &ce) {
			errClass = string(ce.Class)
		}
	}

	_, _ = s.db.ExecContext(
		ctx,
		`INSERT INTO poll_runs (vrf_config_id, switch_id, started_at, finished_at, is_success, retried, learned_count, error_class, error_summary, created_at)
		 VALUES (?, ?, ?, ?, FALSE, ?, 0, ?, ?, ?)`,
		input.VRFConfigID, input.SwitchID, startedAt, finishedAt, retried, errClass, errMsg, finishedAt,
	)
	_, _ = s.db.ExecContext(
		ctx,
		`UPDATE vrf_read_configs SET last_status = 'failed', last_poll_at = ?, last_error_class = ?, last_error_summary = ? WHERE id = ? AND config_revision = ?`,
		finishedAt, errClass, errMsg, input.VRFConfigID, input.ConfigRevision,
	)
	slog.WarnContext(ctx, "VRF 採集失敗", "switch_id", input.SwitchID, "vrf_config_id", input.VRFConfigID, "error_class", errClass, "retried", retried)
	return nil, false
}

// CleanupOldPollRuns 清除超過保留天數（預設 30 天）的讀取歷史紀錄。
func (s *Scheduler) CleanupOldPollRuns(ctx context.Context) (int64, error) {
	if s.db == nil {
		return 0, nil
	}
	days := 30
	if s.settings != nil {
		days = s.settings.GetInt(ctx, "poll_run_retention_days", 30)
	}
	if days <= 0 {
		return 0, nil
	}
	cutoff := s.clock.Now().AddDate(0, 0, -days)
	res, err := s.db.ExecContext(ctx, `DELETE FROM poll_runs WHERE started_at < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *Scheduler) loadEnabledBatches(ctx context.Context) ([]switchBatch, error) {
	rows, err := s.db.QueryContext(
		ctx,
		`SELECT v.config_revision, s.id, v.id, s.mgmt_ip, s.platform, s.snmp_version, s.snmp_port, s.timeout_ms,
		        v.vrf_name, v.snmp_context, COALESCE(v.snmp_community_encrypted, ''),
		        s.v3_username, s.v3_auth_protocol, COALESCE(s.v3_auth_pass_encrypted, ''),
		        s.v3_priv_protocol, COALESCE(s.v3_priv_pass_encrypted, '')
		 FROM switches s
		 JOIN vrf_read_configs v ON s.id = v.switch_id
		 WHERE s.enabled = TRUE AND v.enabled = TRUE
		 ORDER BY s.id ASC, v.is_default DESC, v.id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	batchMap := make(map[int64][]interfaces.VRFReadInput)
	var order []int64

	for rows.Next() {
		var in interfaces.VRFReadInput
		var commEnc, authPassEnc, privPassEnc string
		if err := rows.Scan(
			&in.ConfigRevision, &in.SwitchID, &in.VRFConfigID, &in.MgmtIP, &in.Platform, &in.SNMPVersion, &in.SNMPPort, &in.TimeoutMs,
			&in.VRFName, &in.SNMPContext, &commEnc,
			&in.V3Username, &in.V3AuthProto, &authPassEnc, &in.V3PrivProto, &privPassEnc,
		); err != nil {
			continue
		}
		if h := s.cipher; h != nil {
			if commEnc != "" {
				in.SNMPCommunity, _ = h.Decrypt(commEnc)
			}
			if authPassEnc != "" {
				in.V3AuthPass, _ = h.Decrypt(authPassEnc)
			}
			if privPassEnc != "" {
				in.V3PrivPass, _ = h.Decrypt(privPassEnc)
			}
		}
		if _, seen := batchMap[in.SwitchID]; !seen {
			order = append(order, in.SwitchID)
		}
		batchMap[in.SwitchID] = append(batchMap[in.SwitchID], in)
	}

	var batches []switchBatch
	for _, swID := range order {
		batches = append(batches, switchBatch{switchID: swID, inputs: batchMap[swID]})
	}
	return batches, nil
}
