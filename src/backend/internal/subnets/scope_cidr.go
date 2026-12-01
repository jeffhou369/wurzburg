package subnets

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/jeffhou369/wurzburg/backend/internal/auth"
)

// parseTargetCIDR 解析並正規化目標 CIDR，回傳（網段、正規化字串）。
func parseTargetCIDR(raw string) (*net.IPNet, string, error) {
	_, ipNet, err := net.ParseCIDR(strings.TrimSpace(raw))
	if err != nil || ipNet.IP.To4() == nil {
		return nil, "", errors.New("CIDR 格式無效")
	}
	return ipNet, ipNet.String(), nil
}

// HandlePreviewCIDRChange 預覽「把網段 CIDR 修正為 X」會刪除哪些 IP 紀錄，回傳與其他預覽相同形狀的結果。
// 路徑：POST /subnets/{id}/cidr/preview，與確認用 PUT /subnets/{id} 共用相同刪除指紋。
func (s *ScopeService) HandlePreviewCIDRChange(w http.ResponseWriter, r *http.Request) {
	id, ok := parseSubnetID(w, r)
	if !ok {
		return
	}
	var req struct {
		CIDR string `json:"cidr"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		auth.WriteError(w, http.StatusBadRequest, "bad_request", "無效的請求格式")
		return
	}
	_, canonical, err := parseTargetCIDR(req.CIDR)
	if err != nil {
		auth.WriteError(w, http.StatusUnprocessableEntity, "invalid_cidr", err.Error())
		return
	}

	var recs []affectedRecord
	var token string
	err = s.runPreviewTx(r.Context(), id, func(tx *sql.Tx, row scopeRow) error {
		target := row
		target.cidr = canonical
		impact, err := subnetImpact(r.Context(), tx, row, &target, false)
		if err != nil {
			return err
		}
		recs = impact.deleted
		token = s.previewTokenFor(cidrOpDesc(id, row.cidr, canonical), recs)
		return nil
	})
	if err != nil {
		writeScopeError(w, r, err, "預覽修正 CIDR 失敗")
		return
	}
	writePreview(w, token, recs)
}

func writePreview(w http.ResponseWriter, token string, recs []affectedRecord) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"preview_token":    token,
		"total_ip_records": len(recs),
		"owned_ip_records": countOwned(recs),
		"requires_confirm": len(recs) > 0,
	})
}

func (s *ScopeService) handleUpdateSubnet(w http.ResponseWriter, r *http.Request) {
	id, ok := parseSubnetID(w, r)
	if !ok {
		return
	}

	var req struct {
		CIDR         string `json:"cidr"`
		Description  string `json:"description"`
		PreviewToken string `json:"preview_token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		auth.WriteError(w, http.StatusBadRequest, "bad_request", "無效的請求格式")
		return
	}

	newNet, canonical, err := parseTargetCIDR(req.CIDR)
	if err != nil {
		auth.WriteError(w, http.StatusUnprocessableEntity, "invalid_cidr", err.Error())
		return
	}

	err = s.runScopeTx(r.Context(), func(tx *sql.Tx, scope []scopeRow) error {
		row, ok := findScopeRow(scope, id)
		if !ok {
			return errSubnetNotFound()
		}

		target := row
		target.cidr = canonical
		impact, err := subnetImpact(r.Context(), tx, row, &target, true)
		if err != nil {
			return err
		}
		if err = s.applyImpact(tx, r, id, impact, cidrOpDesc(id, row.cidr, canonical), req.PreviewToken, "subnet.cidr_change_delete", "cidr_change", "修正網段 CIDR 為 "+canonical); err != nil {
			return err
		}
		if err = clearKnownPrefixes(r.Context(), tx, newNet); err != nil {
			return err
		}
		if _, err := tx.ExecContext(r.Context(), `UPDATE subnets SET cidr = ?, description = ?, updated_at = ? WHERE id = ?`,
			canonical, req.Description, s.clock.Now(), id); err != nil {
			if isDuplicateEntry(err) {
				return newScopeError(http.StatusUnprocessableEntity, "duplicate_cidr", "CIDR 更新失敗或與現有網段衝突")
			}
			return fmt.Errorf("更新網段失敗: %w", err)
		}

		return s.auditTx(r.Context(), tx, r, "subnet.update", "subnet", strconv.FormatInt(id, 10),
			fmt.Sprintf("更新網段 %d：CIDR %s → %s", id, row.cidr, canonical),
			map[string]any{"subnet_id": id, "old_cidr": row.cidr, "cidr": canonical, "deleted_count": len(impact.deleted), "moved_count": impact.moveCount()})
	})
	if err != nil {
		writeScopeError(w, r, err, "更新網段失敗")
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "cidr": canonical, "description": req.Description})
}
