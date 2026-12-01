package subnets

import (
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/jeffhou369/wurzburg/backend/internal/auth"
)

// exclusionRange 是通過語法檢查、已正規化的排除範圍。
type exclusionRange struct {
	startIP, endIP     string
	startUint, endUint uint32
	reason             string
}

// parseExclusionRange 檢查不需要資料庫的部分：原因、IPv4 格式與起訖順序。位址以點分十進位正規化。
func parseExclusionRange(startStr, endStr, reason string) (exclusionRange, error) {
	if reason != "dhcp" && reason != "wireless" && reason != "other" {
		return exclusionRange{}, errors.New("必須選擇排除原因（dhcp、wireless 或 other）")
	}
	sIP := net.ParseIP(strings.TrimSpace(startStr)).To4()
	eIP := net.ParseIP(strings.TrimSpace(endStr)).To4()
	if sIP == nil || eIP == nil {
		return exclusionRange{}, errors.New("起始或結束 IP 必須為有效的 IPv4 位址")
	}
	rng := exclusionRange{
		startIP: sIP.String(), endIP: eIP.String(),
		startUint: binary.BigEndian.Uint32(sIP), endUint: binary.BigEndian.Uint32(eIP),
		reason: reason,
	}
	if rng.startUint > rng.endUint {
		return exclusionRange{}, errors.New("起始 IP 不可大於結束 IP")
	}
	return rng, nil
}

// checkRangeInCIDR 檢查起訖位址完全落在網段 CIDR 內；網段 CIDR 來自資料庫，無法解析時視為系統錯誤。
func checkRangeInCIDR(cidr string, rng exclusionRange) error {
	_, ipNet, err := net.ParseCIDR(cidr)
	if err != nil {
		return fmt.Errorf("網段 CIDR %q 無法解析: %w", cidr, err)
	}
	if !ipNet.Contains(net.ParseIP(rng.startIP)) || !ipNet.Contains(net.ParseIP(rng.endIP)) {
		return newScopeError(http.StatusUnprocessableEntity, "validation_error", "排除範圍的起訖位址必須完全落在網段 CIDR 內")
	}
	return nil
}

type exclusionInput struct {
	StartIP      string `json:"start_ip"`
	EndIP        string `json:"end_ip"`
	Reason       string `json:"reason"`
	Comment      string `json:"comment"`
	PreviewToken string `json:"preview_token"`
}

func readExclusion(w http.ResponseWriter, r *http.Request) (int64, int64, exclusionInput, exclusionRange, bool) {
	var req exclusionInput
	id, ok := parseSubnetID(w, r)
	if !ok {
		return 0, 0, req, exclusionRange{}, false
	}
	var eid int64
	if raw := chi.URLParam(r, "exclusionId"); raw != "" {
		var err error
		eid, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || eid < 1 {
			auth.WriteError(w, http.StatusBadRequest, "bad_request", "無效的排除範圍 ID")
			return 0, 0, req, exclusionRange{}, false
		}
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		auth.WriteError(w, http.StatusBadRequest, "bad_request", "無效的請求格式")
		return 0, 0, req, exclusionRange{}, false
	}
	rng, err := parseExclusionRange(req.StartIP, req.EndIP, req.Reason)
	if err != nil {
		auth.WriteError(w, http.StatusUnprocessableEntity, "validation_error", err.Error())
		return 0, 0, req, rng, false
	}
	return id, eid, req, rng, true
}

// exclusionImpact 依最長前綴取得落在目標網段的位址，修改範圍時一併把原範圍綁進預覽憑證。
func exclusionImpact(r *http.Request, tx *sql.Tx, row scopeRow, eid int64, rng exclusionRange, lock bool) (scopeImpact, string, error) {
	var result scopeImpact
	if row.state != StateManaged {
		return result, "", newScopeError(http.StatusUnprocessableEntity, "unmanaged_subnet", "僅可在納管網段設定排除範圍")
	}
	if err := checkRangeInCIDR(row.cidr, rng); err != nil {
		return result, "", err
	}
	ctx := r.Context()
	op := exclusionOpDesc(row.id, row.cidr, rng.startIP, rng.endIP, rng.reason)
	if eid > 0 {
		var start, end, reason string
		err := tx.QueryRowContext(ctx, `SELECT start_ip,end_ip,reason FROM exclusion_ranges WHERE id=? AND subnet_id=?`, eid, row.id).Scan(&start, &end, &reason)
		if errors.Is(err, sql.ErrNoRows) {
			return result, "", newScopeError(http.StatusNotFound, "not_found", "找不到該排除範圍")
		}
		if err != nil {
			return result, "", err
		}
		op += fmt.Sprintf("|%d|%s|%s|%s", eid, start, end, reason)
	}
	scope, err := queryScopeRows(ctx, tx, plainScopeRowsSQL)
	if err != nil {
		return result, "", err
	}
	snap, err := loadSnapshot(ctx, tx, scope, lock)
	if err != nil {
		return result, "", err
	}
	records, err := loadCandidates(ctx, tx, row.id, lock, row.cidr)
	if err != nil {
		return result, "", err
	}
	for _, rec := range records {
		addr := binary.BigEndian.Uint32(net.ParseIP(rec.ip).To4())
		if addr < rng.startUint || addr > rng.endUint {
			continue
		}
		resolved, err := snap.ResolveIP(rec.ip)
		if err != nil {
			return result, "", err
		}
		if resolved.SubnetID == row.id {
			result.deleted = append(result.deleted, rec)
		}
	}
	return result, op, fillOwnerUsernames(ctx, tx, result.deleted)
}
func (s *ScopeService) handlePreviewExclusion(w http.ResponseWriter, r *http.Request) {
	id, eid, _, rng, ok := readExclusion(w, r)
	if !ok {
		return
	}
	var result scopeImpact
	var op string
	err := s.runPreviewTx(r.Context(), id, func(tx *sql.Tx, row scopeRow) error {
		var err error
		result, op, err = exclusionImpact(r, tx, row, eid, rng, false)
		return err
	})
	if err != nil {
		writeScopeError(w, r, err, "預覽排除範圍失敗")
		return
	}
	writePreview(w, s.previewTokenFor(op, result.deleted), result.deleted)
}

func (s *ScopeService) handleSaveExclusion(w http.ResponseWriter, r *http.Request) {
	id, eid, req, rng, ok := readExclusion(w, r)
	if !ok {
		return
	}
	status := http.StatusOK
	err := s.runScopeTx(r.Context(), func(tx *sql.Tx, scope []scopeRow) error {
		row, ok := findScopeRow(scope, id)
		if !ok {
			return errSubnetNotFound()
		}
		impact, op, err := exclusionImpact(r, tx, row, eid, rng, true)
		if err != nil {
			return err
		}
		action := "update"
		if eid == 0 {
			action = "create"
		}
		summary := fmt.Sprintf("設定排除範圍 %s - %s (%s)", rng.startIP, rng.endIP, rng.reason)
		if err = s.applyImpact(tx, r, id, impact, op, req.PreviewToken, "exclusion."+action+"_delete", "exclusion_"+action, summary); err != nil {
			return err
		}
		now := s.clock.Now()
		if eid == 0 {
			status = http.StatusCreated
			res, err := tx.ExecContext(r.Context(), `INSERT INTO exclusion_ranges (subnet_id,start_ip,end_ip,reason,comment,created_at,updated_at) VALUES(?,?,?,?,?,?,?)`, id, rng.startIP, rng.endIP, rng.reason, req.Comment, now, now)
			if err != nil {
				return err
			}
			eid, err = res.LastInsertId()
			if err != nil {
				return err
			}
		} else {
			_, err = tx.ExecContext(r.Context(), `UPDATE exclusion_ranges SET start_ip=?,end_ip=?,reason=?,comment=?,updated_at=? WHERE id=? AND subnet_id=?`, rng.startIP, rng.endIP, rng.reason, req.Comment, now, eid, id)
			if err != nil {
				return err
			}
		}
		return s.auditTx(r.Context(), tx, r, "exclusion."+action, "subnet", strconv.FormatInt(id, 10), summary, map[string]any{"subnet_id": id, "exclusion_id": eid, "start_ip": rng.startIP, "end_ip": rng.endIP, "reason": rng.reason, "deleted_count": len(impact.deleted)})
	})
	if err != nil {
		writeScopeError(w, r, err, "儲存排除範圍失敗")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"id": eid, "start_ip": rng.startIP, "end_ip": rng.endIP, "reason": rng.reason, "comment": req.Comment})
}
func (s *ScopeService) handleDeleteExclusion(w http.ResponseWriter, r *http.Request) {
	id, ok := parseSubnetID(w, r)
	if !ok {
		return
	}
	exID, err := strconv.ParseInt(chi.URLParam(r, "exclusionId"), 10, 64)
	if err != nil {
		auth.WriteError(w, http.StatusBadRequest, "bad_request", "無效的 ID")
		return
	}

	err = s.runScopeTx(r.Context(), func(tx *sql.Tx, scope []scopeRow) error {
		if _, ok := findScopeRow(scope, id); !ok {
			return errSubnetNotFound()
		}
		res, err := tx.ExecContext(r.Context(), `DELETE FROM exclusion_ranges WHERE id = ? AND subnet_id = ?`, exID, id)
		if err != nil {
			return fmt.Errorf("刪除排除範圍失敗: %w", err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("確認刪除筆數失敗: %w", err)
		}
		if affected == 0 {
			return newScopeError(http.StatusNotFound, "not_found", "找不到該排除範圍")
		}
		return s.auditTx(r.Context(), tx, r, "exclusion.delete", "subnet", strconv.FormatInt(id, 10),
			fmt.Sprintf("移除排除範圍 #%d", exID),
			map[string]any{"subnet_id": id, "exclusion_id": exID})
	})
	if err != nil {
		writeScopeError(w, r, err, "刪除排除範圍失敗")
		return
	}

	w.WriteHeader(http.StatusNoContent)
}
