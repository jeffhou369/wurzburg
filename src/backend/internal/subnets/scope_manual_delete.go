package subnets

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	"github.com/jeffhou369/wurzburg/backend/internal/auth"
)

func manualDeleteImpact(r *http.Request, tx *sql.Tx, row scopeRow, lock bool) (scopeImpact, string, error) {
	var discovered bool
	if err := tx.QueryRowContext(r.Context(), `SELECT is_discovered FROM subnets WHERE id=?`, row.id).Scan(&discovered); err != nil {
		return scopeImpact{}, "", err
	}
	if discovered {
		return scopeImpact{}, "", newScopeError(http.StatusUnprocessableEntity, "discovered_subnet", "只可刪除手動新增的網段")
	}
	impact, err := subnetImpact(r.Context(), tx, row, nil, lock)
	return impact, fmt.Sprintf("delete|%d|%s|%s", row.id, row.cidr, row.state), err
}

func (s *ScopeService) handlePreviewSubnetDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := parseSubnetID(w, r)
	if !ok {
		return
	}
	var impact scopeImpact
	var op string
	err := s.runPreviewTx(r.Context(), id, func(tx *sql.Tx, row scopeRow) error {
		var err error
		impact, op, err = manualDeleteImpact(r, tx, row, false)
		return err
	})
	if err != nil {
		writeScopeError(w, r, err, "預覽刪除網段失敗")
		return
	}
	writePreview(w, s.previewTokenFor(op, impact.deleted), impact.deleted)
}

func (s *ScopeService) handleDeleteSubnet(w http.ResponseWriter, r *http.Request) {
	id, ok := parseSubnetID(w, r)
	if !ok {
		return
	}
	var req struct {
		PreviewToken string `json:"preview_token"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			auth.WriteError(w, http.StatusBadRequest, "bad_request", "無效的請求格式")
			return
		}
	}
	err := s.runScopeTx(r.Context(), func(tx *sql.Tx, scope []scopeRow) error {
		row, ok := findScopeRow(scope, id)
		if !ok {
			return errSubnetNotFound()
		}
		impact, op, err := manualDeleteImpact(r, tx, row, true)
		if err != nil {
			return err
		}
		if err = s.applyImpact(tx, r, id, impact, op, req.PreviewToken, "subnet.manual_delete_records", "manual_delete", "刪除手動網段 "+row.cidr); err != nil {
			return err
		}
		if _, err := tx.ExecContext(r.Context(), `DELETE FROM subnets WHERE id=?`, id); err != nil {
			return err
		}
		return s.auditTx(r.Context(), tx, r, "subnet.manual_delete", "subnet", strconv.FormatInt(id, 10), "刪除手動網段 "+row.cidr, map[string]any{"subnet_id": id, "cidr": row.cidr, "deleted_count": len(impact.deleted), "moved_count": impact.moveCount()})
	})
	if err != nil {
		writeScopeError(w, r, err, "刪除網段失敗")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
