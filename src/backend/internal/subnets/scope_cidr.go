package subnets

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"strconv"
	"strings"

	"github.com/jeffhou369/wurzburg/backend/internal/auth"
)

// parseTargetCIDR 解析 IPv4 CIDR 並以網路位址正規化。
func parseTargetCIDR(raw string) (netip.Prefix, error) {
	prefix, err := netip.ParsePrefix(strings.TrimSpace(raw))
	if err != nil || !prefix.Addr().Is4() {
		return netip.Prefix{}, errors.New("CIDR 格式無效")
	}
	return prefix.Masked(), nil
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
	target, err := parseTargetCIDR(req.CIDR)
	if err != nil {
		auth.WriteError(w, http.StatusUnprocessableEntity, "invalid_cidr", err.Error())
		return
	}

	var recs []affectedRecord
	var token string
	ctx := r.Context()
	err = s.runPreviewTx(ctx, id, func(tx *sql.Tx, row scopeRow) error {
		scope, err := queryScopeRows(ctx, tx, plainScopeRowsSQL)
		if err != nil {
			return err
		}
		impact, _, err := planCIDRChange(ctx, tx, scope, row, target, false)
		if err != nil {
			return err
		}
		recs = impact.deleted
		token = s.previewTokenFor(cidrOpDesc(id, row.cidr, target.String()), recs)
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

	target, err := parseTargetCIDR(req.CIDR)
	if err != nil {
		auth.WriteError(w, http.StatusUnprocessableEntity, "invalid_cidr", err.Error())
		return
	}

	canonical := target.String()
	ctx := r.Context()
	err = s.runScopeTx(ctx, func(tx *sql.Tx, scope []scopeRow) error {
		row, ok := findScopeRow(scope, id)
		if !ok {
			return errSubnetNotFound()
		}

		impact, cleanup, err := planCIDRChange(ctx, tx, scope, row, target, true)
		if err != nil {
			return err
		}
		if err = s.applyImpact(tx, r, id, impact, cidrOpDesc(id, row.cidr, canonical), req.PreviewToken, "subnet.cidr_change_delete", "cidr_change", "修正網段 CIDR 為 "+canonical); err != nil {
			return err
		}

		now := s.clock.Now()
		details := map[string]any{
			"subnet_id": id, "old_cidr": row.cidr, "cidr": canonical,
			"deleted_count": len(impact.deleted), "moved_count": impact.moveCount(),
		}
		var gatewaysRemoved, sourceMissing bool
		if cleanup != nil {
			if err := cleanup.apply(ctx, tx, now); err != nil {
				return err
			}
			if err := clearKnownPrefixRange(ctx, tx, cleanup.first.String(), cleanup.last.String()); err != nil {
				return err
			}
			// 發現網段僅在自己的閘道全數消失時標記來源缺失；其他網段的閘道不算這個網段的來源。
			gatewaysRemoved = len(cleanup.removedGateways) > 0
			sourceMissing = !cleanup.hasRetainedGateway
			details["clipped_exclusions"] = len(cleanup.clippedExclusions)
			details["removed_exclusions"] = len(cleanup.removedExclusions)
			details["removed_gateways"] = len(cleanup.removedGateways)
		}

		updated, err := execScopeRows(ctx, tx, `UPDATE subnets SET cidr = ?, description = ?, updated_at = ?,
			source_missing = CASE WHEN is_discovered AND ? THEN ? ELSE source_missing END WHERE id = ?`,
			canonical, req.Description, now, gatewaysRemoved, sourceMissing, id)
		if isDuplicateEntry(err) {
			return newScopeError(http.StatusUnprocessableEntity, "duplicate_cidr", "CIDR 更新失敗或與現有網段衝突")
		}
		if err != nil {
			return fmt.Errorf("更新網段失敗: %w", err)
		}
		// 同 CIDR 且說明／時間都未變動時，MariaDB 可能回傳零筆。
		if updated > 1 || (cleanup != nil && updated != 1) {
			return fmt.Errorf("更新網段的受影響筆數不符: %d", updated)
		}

		return s.auditTx(ctx, tx, r, "subnet.update", "subnet", strconv.FormatInt(id, 10),
			fmt.Sprintf("更新網段 %d：CIDR %s → %s", id, row.cidr, canonical), details)
	})
	if err != nil {
		writeScopeError(w, r, err, "更新網段失敗")
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "cidr": canonical, "description": req.Description})
}
