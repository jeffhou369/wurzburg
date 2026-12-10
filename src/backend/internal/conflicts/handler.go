package conflicts

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/jeffhou369/wurzburg/backend/internal/audit"
	"github.com/jeffhou369/wurzburg/backend/internal/auth"
	"github.com/jeffhou369/wurzburg/backend/internal/clock"
	"github.com/jeffhou369/wurzburg/backend/internal/dedupkey"
	"github.com/jeffhou369/wurzburg/backend/internal/interfaces"
)

type Handler struct {
	db        *sql.DB
	clock     clock.Clock
	audit     *audit.Logger
	ouiLookup interfaces.OUILookup
}

func NewHandler(db *sql.DB, clk clock.Clock, aud *audit.Logger, oui interfaces.OUILookup) *Handler {
	if clk == nil {
		clk = clock.NewRealClock()
	}
	return &Handler{db: db, clock: clk, audit: aud, ouiLookup: oui}
}

func (h *Handler) RegisterRoutes(api chi.Router) {
	api.With(auth.RequireAuth).Get("/conflicts", h.handleList)
	api.With(auth.RequireAuth).Get("/conflicts/{id}", h.handleGet)
	api.With(auth.RequireAdmin).Post("/conflicts/{id}/resolve", h.handleResolve)
}

func (h *Handler) handleList(w http.ResponseWriter, r *http.Request) {
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	pageSize, _ := strconv.Atoi(r.URL.Query().Get("page_size"))
	if pageSize < 1 || pageSize > 200 {
		pageSize = 50
	}
	statusFilter := r.URL.Query().Get("status")

	var openCount int
	_ = h.db.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM ip_conflicts WHERE status = 'open'`).Scan(&openCount)

	where := ""
	var args []any
	if statusFilter != "" {
		where = ` WHERE c.status = ?`
		args = append(args, statusFilter)
	}

	var totalItems int
	_ = h.db.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM ip_conflicts c`+where, args...).Scan(&totalItems)

	offset := (page - 1) * pageSize
	query := `SELECT c.id, c.ip_record_id, c.ip_address, c.adopted_mac, c.conflict_macs, c.status, c.resolution,
	                 (r.owner_user_id IS NOT NULL) AS has_owner, COALESCE(u.username, ''),
	                 c.first_detected_at, c.last_detected_at
	          FROM ip_conflicts c
	          JOIN ip_records r ON c.ip_record_id = r.id
	          LEFT JOIN users u ON r.owner_user_id = u.id` + where + ` ORDER BY CASE c.status WHEN 'open' THEN 1 WHEN 'in_progress' THEN 2 ELSE 3 END, c.last_detected_at DESC, c.id DESC LIMIT ? OFFSET ?`
	args = append(args, pageSize, offset)

	rows, err := h.db.QueryContext(r.Context(), query, args...)
	if err != nil {
		auth.WriteError(w, http.StatusInternalServerError, "db_error", "查詢衝突清單失敗")
		return
	}
	defer func() { _ = rows.Close() }()

	items := make([]map[string]any, 0)
	for rows.Next() {
		var id, ipRecID int64
		var ipAddr, adoptedMAC, macsRaw, status, ownerUsername string
		var resNull sql.NullString
		var hasOwner bool
		var firstDet, lastDet time.Time

		if rows.Scan(&id, &ipRecID, &ipAddr, &adoptedMAC, &macsRaw, &status, &resNull, &hasOwner, &ownerUsername, &firstDet, &lastDet) != nil {
			continue
		}
		var macs []string
		_ = json.Unmarshal([]byte(macsRaw), &macs)
		var resVal any
		if resNull.Valid {
			resVal = resNull.String
		}

		items = append(items, map[string]any{
			"id":                id,
			"ip_record_id":      ipRecID,
			"ip_address":        ipAddr,
			"adopted_mac":       adoptedMAC,
			"conflict_macs":     macs,
			"status":            status,
			"resolution":        resVal,
			"has_owner":         hasOwner,
			"owner_username":    ownerUsername,
			"first_detected_at": firstDet,
			"last_detected_at":  lastDet,
		})
	}

	totalPages := 0
	if totalItems > 0 {
		totalPages = (totalItems + pageSize - 1) / pageSize
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"open_count": openCount,
		"items":      items,
		"pagination": map[string]int{
			"page":        page,
			"page_size":   pageSize,
			"total_items": totalItems,
			"total_pages": totalPages,
		},
	})
}

func (h *Handler) handleGet(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		auth.WriteError(w, http.StatusBadRequest, "bad_request", "無效的衝突 ID")
		return
	}

	var ipRecID int64
	var ipAddr, adoptedMAC, macsRaw, status, ownerUsername, note, resolvedBy string
	var resNull sql.NullString
	var resolvedAtNull sql.NullTime
	var hasOwner bool
	var firstDet, lastDet time.Time

	err = h.db.QueryRowContext(
		r.Context(),
		`SELECT c.ip_record_id, c.ip_address, c.adopted_mac, c.conflict_macs, c.status, c.resolution,
		        COALESCE(c.note, ''), c.resolved_by, c.resolved_at,
		        (r.owner_user_id IS NOT NULL) AS has_owner, COALESCE(u.username, ''),
		        c.first_detected_at, c.last_detected_at
		 FROM ip_conflicts c
		 JOIN ip_records r ON c.ip_record_id = r.id
		 LEFT JOIN users u ON r.owner_user_id = u.id
		 WHERE c.id = ?`,
		id,
	).Scan(&ipRecID, &ipAddr, &adoptedMAC, &macsRaw, &status, &resNull, &note, &resolvedBy, &resolvedAtNull, &hasOwner, &ownerUsername, &firstDet, &lastDet)

	if errors.Is(err, sql.ErrNoRows) {
		auth.WriteError(w, http.StatusNotFound, "not_found", "找不到衝突紀錄")
		return
	}

	var macs []string
	_ = json.Unmarshal([]byte(macsRaw), &macs)

	sources := make([]map[string]any, 0)
	sRows, err := h.db.QueryContext(
		r.Context(),
		`SELECT mac_address,switch_name,vrf_name,if_name,first_seen_at,last_seen_at FROM conflict_sources WHERE conflict_id=? ORDER BY mac_address,switch_name,vrf_name,if_name`, id,
	)
	if err == nil {
		defer func() { _ = sRows.Close() }()
		for sRows.Next() {
			var mac, swName, vrfName, ifName string
			var fs, ls time.Time
			if sRows.Scan(&mac, &swName, &vrfName, &ifName, &fs, &ls) == nil {
				sources = append(sources, map[string]any{
					"mac_address":   mac,
					"switch_name":   swName,
					"vrf_name":      vrfName,
					"if_name":       ifName,
					"first_seen_at": fs,
					"last_seen_at":  ls,
				})
			}
		}
	}

	var resVal, resAtVal any
	if resNull.Valid {
		resVal = resNull.String
	}
	if resolvedAtNull.Valid {
		resAtVal = resolvedAtNull.Time
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id":                id,
		"ip_record_id":      ipRecID,
		"ip_address":        ipAddr,
		"adopted_mac":       adoptedMAC,
		"conflict_macs":     macs,
		"status":            status,
		"resolution":        resVal,
		"note":              note,
		"resolved_by":       resolvedBy,
		"resolved_at":       resAtVal,
		"has_owner":         hasOwner,
		"owner_username":    ownerUsername,
		"first_detected_at": firstDet,
		"last_detected_at":  lastDet,
		"sources":           sources,
	})
}

func (h *Handler) handleResolve(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		auth.WriteError(w, http.StatusBadRequest, "bad_request", "無效的衝突 ID")
		return
	}

	var req struct {
		Resolution string `json:"resolution"`
		AdoptedMAC string `json:"adopted_mac"`
		Note       string `json:"note"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		auth.WriteError(w, http.StatusBadRequest, "bad_request", "無效的請求")
		return
	}

	if req.Resolution != "adopt_new_keep_reg" && req.Resolution != "adopt_new_release_reg" && req.Resolution != "keep_adopted" {
		auth.WriteError(w, http.StatusUnprocessableEntity, "invalid_resolution", "無效的衝突裁決類型")
		return
	}

	ctx := r.Context()
	u := auth.UserFromContext(ctx)
	now := h.clock.Now()

	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		auth.WriteError(w, http.StatusInternalServerError, "db_error", "交易啟動失敗")
		return
	}
	defer func() { _ = tx.Rollback() }()

	// 初查只用來定位 IP；依 IP 紀錄、衝突的順序加鎖，與整併流程一致。
	var ipRecID int64
	err = tx.QueryRowContext(ctx, `SELECT ip_record_id FROM ip_conflicts WHERE id = ?`, id).Scan(&ipRecID)
	if errors.Is(err, sql.ErrNoRows) {
		auth.WriteError(w, http.StatusNotFound, "not_found", "找不到衝突紀錄")
		return
	}
	if err != nil {
		auth.WriteError(w, http.StatusInternalServerError, "db_error", "查詢衝突紀錄失敗")
		return
	}

	var lockedIPID int64
	err = tx.QueryRowContext(ctx, `SELECT id FROM ip_records WHERE id = ? FOR UPDATE`, ipRecID).Scan(&lockedIPID)
	if errors.Is(err, sql.ErrNoRows) {
		auth.WriteError(w, http.StatusNotFound, "not_found", "找不到衝突對應之 IP 紀錄")
		return
	}
	if err != nil {
		auth.WriteError(w, http.StatusInternalServerError, "db_error", "鎖定 IP 紀錄失敗")
		return
	}

	var ipAddr, oldMAC, macsRaw, status string
	err = tx.QueryRowContext(
		ctx,
		`SELECT ip_address, adopted_mac, conflict_macs, status FROM ip_conflicts WHERE id = ? AND ip_record_id = ? FOR UPDATE`,
		id, lockedIPID,
	).Scan(&ipAddr, &oldMAC, &macsRaw, &status)
	if errors.Is(err, sql.ErrNoRows) {
		auth.WriteError(w, http.StatusNotFound, "not_found", "找不到衝突紀錄")
		return
	}
	if err != nil {
		auth.WriteError(w, http.StatusInternalServerError, "db_error", "鎖定衝突紀錄失敗")
		return
	}
	if status != "open" && status != "in_progress" {
		auth.WriteError(w, http.StatusConflict, "already_resolved", "此衝突已經解消，不可重複裁決")
		return
	}

	adoptingNew := req.Resolution != "keep_adopted"
	afterMAC := oldMAC
	if adoptingNew || req.AdoptedMAC != "" {
		var macs []string
		if err := json.Unmarshal([]byte(macsRaw), &macs); err != nil {
			auth.WriteError(w, http.StatusInternalServerError, "db_error", "解析衝突 MAC 清單失敗")
			return
		}
		newMAC, macErrCode, macErrMsg := resolveAdoptedMAC(req.AdoptedMAC, oldMAC, macs)
		if macErrCode != "" {
			auth.WriteError(w, http.StatusUnprocessableEntity, macErrCode, macErrMsg)
			return
		}
		if adoptingNew {
			afterMAC = newMAC
		}
	}

	// 未解消狀態已在鎖內確認。資料沒變（例如同秒重送相同裁決）不是已解消。
	if !adoptingNew {
		if _, err := tx.ExecContext(
			ctx,
			`UPDATE ip_conflicts SET status = 'in_progress', resolution = 'keep_adopted', other_mac_absent_rounds = 0, note = ?, resolved_by = ?, updated_at = ? WHERE id = ?`,
			req.Note, u.Username, now, id,
		); err != nil {
			auth.WriteError(w, http.StatusInternalServerError, "db_error", "執行裁決失敗")
			return
		}
	} else {
		vendor := "未知"
		if h.ouiLookup != nil {
			vendor = h.ouiLookup.Lookup(afterMAC)
		}

		if req.Resolution == "adopt_new_keep_reg" {
			if _, execErr := tx.ExecContext(ctx, `UPDATE ip_records SET mac_address = ?, vendor_name = ?, updated_at = ? WHERE id = ?`, afterMAC, vendor, now, lockedIPID); execErr != nil {
				auth.WriteError(w, http.StatusInternalServerError, "db_error", "更新 IP 紀錄採信 MAC 失敗")
				return
			}
		} else {
			// 採信新 MAC 並釋放登記，同時清除未登記與到期催認去重狀態
			if _, execErr := tx.ExecContext(
				ctx,
				`UPDATE ip_records SET mac_address = ?, vendor_name = ?, owner_user_id = NULL, owner_mail = '', registration = 'unregistered', expires_at = NULL, updated_at = ? WHERE id = ?`,
				afterMAC, vendor, now, lockedIPID,
			); execErr != nil {
				auth.WriteError(w, http.StatusInternalServerError, "db_error", "更新 IP 紀錄並釋放登記失敗")
				return
			}
			if _, execErr := tx.ExecContext(
				ctx,
				`DELETE FROM notification_states WHERE dedup_key LIKE ? OR dedup_key LIKE ?`,
				dedupkey.UnregisteredPattern(ipAddr), dedupkey.ExpiryPattern(ipAddr),
			); execErr != nil {
				auth.WriteError(w, http.StatusInternalServerError, "db_error", "清除通知去重狀態失敗")
				return
			}
		}

		if _, err := tx.ExecContext(
			ctx,
			`UPDATE ip_conflicts SET status = 'resolved', resolution = ?, note = ?, resolved_by = ?, resolved_at = ?, updated_at = ? WHERE id = ?`,
			req.Resolution, req.Note, u.Username, now, now, id,
		); err != nil {
			auth.WriteError(w, http.StatusInternalServerError, "db_error", "更新衝突裁決狀態失敗")
			return
		}
	}

	if h.audit != nil && u != nil {
		if auditErr := h.audit.LogTx(ctx, tx, u.Username, u.Role, r.RemoteAddr, "conflict.resolve", "ip_conflict", fmt.Sprintf("%d", id),
			fmt.Sprintf("裁決衝突 %s (%s)", ipAddr, req.Resolution),
			map[string]any{"before_mac": oldMAC, "after_mac": afterMAC, "resolution": req.Resolution, "note": req.Note}); auditErr != nil {
			auth.WriteError(w, http.StatusInternalServerError, "db_error", "寫入裁決稽核紀錄失敗")
			return
		}
	}

	if err := tx.Commit(); err != nil {
		auth.WriteError(w, http.StatusInternalServerError, "db_error", "提交裁決交易失敗")
		return
	}

	h.handleGet(w, r)
}

// resolveAdoptedMAC 驗證指定的 MAC；未指定時，選第一個不同於原採信 MAC 的合法候選。
func resolveAdoptedMAC(raw, oldMAC string, conflictMACs []string) (mac, errCode, errMsg string) {
	original := normalizeMAC(oldMAC)
	requested := normalizeMAC(raw)
	if raw != "" && requested == "" {
		return "", "invalid_mac", "指定的 MAC 位址格式不正確"
	}
	for _, m := range conflictMACs {
		candidate := normalizeMAC(m)
		if candidate != "" && (candidate == requested || (raw == "" && candidate != original)) {
			return candidate, "", ""
		}
	}
	if raw != "" {
		return "", "invalid_mac", "指定的 MAC 位址不在本次衝突候選清單內"
	}
	return "", "missing_mac", "請指定要採信的新 MAC 位址"
}

func normalizeMAC(raw string) string {
	hw, err := net.ParseMAC(strings.TrimSpace(raw))
	if err != nil || len(hw) != 6 {
		return ""
	}
	return hw.String()
}
