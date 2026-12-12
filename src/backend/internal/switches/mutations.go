package switches

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/go-sql-driver/mysql"
	"github.com/jeffhou369/wurzburg/backend/internal/auth"
	"github.com/jeffhou369/wurzburg/backend/internal/subnets"
)

type invalidInput string

func (e invalidInput) Error() string { return string(e) }

var errDefaultVRF = errors.New("全域預設 VRF 讀取設定不可刪除")

func (h *Handler) change(w http.ResponseWriter, r *http.Request, action string, fn func(*sql.Tx, int64) (int64, error)) (int64, bool) {
	ctx := r.Context()
	sw, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || sw < 1 {
		auth.WriteError(w, 400, "bad_request", "無效的交換器 ID")
		return 0, false
	}
	tx, err := h.db.BeginTx(ctx, nil)
	if err == nil {
		defer func() { _ = tx.Rollback() }()
		var locked int64
		err = tx.QueryRowContext(ctx, `SELECT id FROM poll_config_guard WHERE id=1 FOR UPDATE`).Scan(&locked)
		if err == nil {
			err = tx.QueryRowContext(ctx, `SELECT id FROM switches WHERE id=? FOR UPDATE`, sw).Scan(&locked)
		}
		if err == nil {
			var vrf int64
			vrf, err = fn(tx, sw)
			if err == nil && h.audit != nil {
				u := auth.UserFromContext(ctx)
				target := "switch"
				id := sw
				if vrf != 0 {
					target = "vrf_read_config"
					id = vrf
				}
				err = h.audit.LogTx(ctx, tx, u.Username, u.Role, r.RemoteAddr, action, target, strconv.FormatInt(id, 10), "更新交換器或 VRF 讀取設定", map[string]any{"switch_id": sw, "vrf_config_id": vrf})
			}
		}
		if err == nil {
			err = tx.Commit()
		}
	}
	if err == nil {
		return sw, true
	}
	var input invalidInput
	var dbErr *mysql.MySQLError
	switch {
	case errors.As(err, &input):
		auth.WriteError(w, 422, "validation_error", input.Error())
	case errors.Is(err, sql.ErrNoRows):
		auth.WriteError(w, 404, "not_found", "找不到指定的交換器或 VRF 讀取設定")
	case errors.Is(err, errDefaultVRF):
		auth.WriteError(w, 409, "cannot_delete_default_vrf", err.Error())
	case errors.As(err, &dbErr) && dbErr.Number == 1062:
		auth.WriteError(w, 409, "duplicate", "管理 IP 或 VRF 名稱重複")
	default:
		auth.WriteError(w, 500, "db_error", "交換器設定寫入失敗")
	}
	return 0, false
}

func (h *Handler) removeSource(ctx context.Context, tx *sql.Tx, sw, vrf int64) error {
	if err := subnets.NewResolver(h.db).LockScope(ctx, tx); err != nil {
		return err
	}
	// 先找出僅由待移除來源觀測到的在線紀錄，事件與離線起點一同提交。
	rows, err := tx.QueryContext(ctx, `SELECT r.id,r.ip_address FROM ip_records r WHERE r.presence='online'
 AND EXISTS(SELECT 1 FROM arp_sightings a WHERE a.ip_record_id=r.id AND a.switch_id=? AND (?=0 OR a.vrf_config_id=?))
 AND NOT EXISTS(SELECT 1 FROM arp_sightings b WHERE b.ip_record_id=r.id AND (b.switch_id<>? OR (?<>0 AND b.vrf_config_id<>?)))
 ORDER BY r.id FOR UPDATE`, sw, vrf, vrf, sw, vrf, vrf)
	if err != nil {
		return err
	}
	type record struct {
		id int64
		ip string
	}
	var records []record
	for rows.Next() {
		var r record
		if err := rows.Scan(&r.id, &r.ip); err != nil {
			_ = rows.Close()
			return err
		}
		records = append(records, r)
	}
	if err = rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err = rows.Close(); err != nil {
		return err
	}
	now := h.clock.Now()
	for _, r := range records {
		if _, err := tx.ExecContext(ctx, `UPDATE ip_records SET presence='offline',offline_since=?,updated_at=? WHERE id=?`, now, now, r.id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO ip_events(ip_record_id,ip_address,event_type,details,occurred_at) VALUES (?,?,'offline','讀取來源已停用或移除',?)`, r.id, r.ip, now); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM arp_sightings WHERE switch_id=? AND (?=0 OR vrf_config_id=?)`, sw, vrf, vrf); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM subnet_gateways WHERE switch_id=? AND (?=0 OR vrf_config_id=?)`, sw, vrf, vrf); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE subnets s SET source_missing=NOT EXISTS(SELECT 1 FROM subnet_gateways g WHERE g.subnet_id=s.id) WHERE s.is_discovered=TRUE`)
	return err
}

func (h *Handler) handleUpdate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	_, ok := h.change(w, r, "switch.update", func(tx *sql.Tx, id int64) (int64, error) {
		var p switchPayload
		var enabled bool
		err := tx.QueryRowContext(ctx, `SELECT name,mgmt_ip,platform,snmp_version,snmp_port,timeout_ms,enabled,role_label,COALESCE(notes,''),v3_username,v3_auth_protocol,v3_priv_protocol FROM switches WHERE id=?`, id).Scan(&p.Name, &p.MgmtIP, &p.Platform, &p.SNMPVersion, &p.SNMPPort, &p.TimeoutMs, &enabled, &p.RoleLabel, &p.Notes, &p.V3Username, &p.V3AuthProtocol, &p.V3PrivProtocol)
		if err != nil {
			return 0, err
		}
		in := switchInput{switchPayload: &p}
		if err = json.NewDecoder(r.Body).Decode(&in); err != nil {
			return 0, invalidInput("無效的設定格式")
		}
		if err = validateSwitchPayload(in, false); err != nil {
			return 0, invalidInput(err.Error())
		}
		if p.Enabled != nil {
			enabled = *p.Enabled
		}
		if _, err = tx.ExecContext(ctx, `UPDATE switches SET name=?,mgmt_ip=?,platform=?,snmp_version=?,snmp_port=?,timeout_ms=?,enabled=?,role_label=?,notes=?,v3_username=?,v3_auth_protocol=?,v3_priv_protocol=?,updated_at=? WHERE id=?`, p.Name, p.MgmtIP, p.Platform, p.SNMPVersion, p.SNMPPort, p.TimeoutMs, enabled, p.RoleLabel, p.Notes, p.V3Username, p.V3AuthProtocol, p.V3PrivProtocol, h.clock.Now(), id); err != nil {
			return 0, err
		}
		for _, secret := range []struct{ value, query string }{
			{p.V3AuthPass, `UPDATE switches SET v3_auth_pass_encrypted=? WHERE id=?`},
			{p.V3PrivPass, `UPDATE switches SET v3_priv_pass_encrypted=? WHERE id=?`},
			{p.SNMPCommunity, `UPDATE vrf_read_configs SET snmp_community_encrypted=? WHERE switch_id=? AND is_default=TRUE`},
		} {
			if secret.value == "" {
				continue
			}
			enc, err := h.encryptSecret(secret.value)
			if err != nil {
				return 0, err
			}
			if _, err = tx.ExecContext(ctx, secret.query, enc, id); err != nil {
				return 0, err
			}
		}
		if _, err = tx.ExecContext(ctx, `UPDATE vrf_read_configs SET config_revision=config_revision+1,last_status='pending' WHERE switch_id=?`, id); err != nil {
			return 0, err
		}
		if !enabled {
			return 0, h.removeSource(ctx, tx, id, 0)
		}
		return 0, nil
	})
	if ok {
		h.handleGet(w, r)
	}
}
func (h *Handler) handleDelete(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	_, ok := h.change(w, r, "switch.delete", func(tx *sql.Tx, id int64) (int64, error) {
		if err := h.removeSource(ctx, tx, id, 0); err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM undetermined_prefixes WHERE switch_id=?`, id); err != nil {
			return 0, err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM switches WHERE id=?`, id)
		return 0, err
	})
	if ok {
		w.WriteHeader(204)
	}
}

type vrfEdit struct {
	Name      string `json:"vrf_name"`
	Context   string `json:"snmp_context"`
	Community string `json:"snmp_community"`
	Enabled   bool   `json:"enabled"`
}

func (h *Handler) handleCreateVRF(w http.ResponseWriter, r *http.Request) { h.saveVRF(w, r, true) }
func (h *Handler) handleUpdateVRF(w http.ResponseWriter, r *http.Request) { h.saveVRF(w, r, false) }
func (h *Handler) saveVRF(w http.ResponseWriter, r *http.Request, create bool) {
	ctx := r.Context()
	action := "vrf.update"
	if create {
		action = "vrf.create"
	}
	sw, ok := h.change(w, r, action, func(tx *sql.Tx, sw int64) (int64, error) {
		req := vrfEdit{Enabled: true}
		var ver, enc string
		var vrf int64
		var isDefault bool
		var err error
		if create {
			err = tx.QueryRowContext(ctx, `SELECT snmp_version FROM switches WHERE id=?`, sw).Scan(&ver)
		} else {
			vrf, err = strconv.ParseInt(chi.URLParam(r, "vrfId"), 10, 64)
			if err != nil {
				return 0, invalidInput("無效的 VRF ID")
			}
			err = tx.QueryRowContext(ctx, `SELECT s.snmp_version,v.vrf_name,v.snmp_context,v.enabled,v.is_default,COALESCE(v.snmp_community_encrypted,'') FROM vrf_read_configs v JOIN switches s ON v.switch_id=s.id WHERE v.id=? AND s.id=? FOR UPDATE`, vrf, sw).Scan(&ver, &req.Name, &req.Context, &req.Enabled, &isDefault, &enc)
		}
		if err != nil {
			return 0, err
		}
		if err = json.NewDecoder(r.Body).Decode(&req); err != nil || req.Name == "" {
			return 0, invalidInput("請提供有效的 VRF 名稱與設定")
		}
		if ver == "v3" && !isDefault && req.Context == "" {
			return 0, invalidInput("SNMPv3 必須指定 Context 名稱")
		}
		if req.Community != "" {
			enc, err = h.encryptSecret(req.Community)
			if err != nil {
				return 0, err
			}
		}
		if ver == "v2c" && create && enc == "" {
			return 0, invalidInput("SNMPv2c 必須指定 Community")
		}
		now := h.clock.Now()
		if create {
			res, err := tx.ExecContext(ctx, `INSERT INTO vrf_read_configs(switch_id,vrf_name,snmp_context,snmp_community_encrypted,is_default,enabled,created_at,updated_at) VALUES(?,?,?,?,FALSE,?,?,?)`, sw, req.Name, req.Context, enc, req.Enabled, now, now)
			if err != nil {
				return 0, err
			}
			return res.LastInsertId()
		}
		if _, err = tx.ExecContext(ctx, `UPDATE vrf_read_configs SET vrf_name=?,snmp_context=?,snmp_community_encrypted=?,enabled=?,config_revision=config_revision+1,last_status='pending',updated_at=? WHERE switch_id=? AND id=?`, req.Name, req.Context, enc, req.Enabled, now, sw, vrf); err != nil {
			return 0, err
		}
		if !req.Enabled {
			err = h.removeSource(ctx, tx, sw, vrf)
		}
		return vrf, err
	})
	if !ok {
		return
	}
	vrfs, err := h.queryVRFs(ctx, sw)
	if err != nil {
		auth.WriteError(w, 500, "db_error", "讀取 VRF 清單失敗")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if create {
		w.WriteHeader(201)
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"items": vrfs})
}

func (h *Handler) handleDeleteVRF(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	_, ok := h.change(w, r, "vrf.delete", func(tx *sql.Tx, sw int64) (int64, error) {
		vrf, err := strconv.ParseInt(chi.URLParam(r, "vrfId"), 10, 64)
		if err != nil {
			return 0, invalidInput("無效的 VRF ID")
		}
		var d bool
		if err = tx.QueryRowContext(ctx, `SELECT is_default FROM vrf_read_configs WHERE switch_id=? AND id=? FOR UPDATE`, sw, vrf).Scan(&d); err != nil {
			return 0, err
		}
		if d {
			return 0, errDefaultVRF
		}
		if err = h.removeSource(ctx, tx, sw, vrf); err != nil {
			return 0, err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM vrf_read_configs WHERE id=? AND switch_id=?`, vrf, sw)
		return vrf, err
	})
	if ok {
		w.WriteHeader(204)
	}
}
