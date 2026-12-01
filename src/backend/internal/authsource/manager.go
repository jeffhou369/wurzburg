package authsource

import (
	"context"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/go-ldap/ldap/v3"
	"github.com/jeffhou369/wurzburg/backend/internal/audit"
	"github.com/jeffhou369/wurzburg/backend/internal/auth"
	"github.com/jeffhou369/wurzburg/backend/internal/interfaces"
	"github.com/jeffhou369/wurzburg/backend/internal/settings"
)

// DynamicManager 動態根據 settings.Store 設定的 active_auth_source 呼叫對應的 AD 或 RADIUS 驗證客戶端。
type DynamicManager struct {
	db       *sql.DB
	settings *settings.Store
	audit    *audit.Logger
	ADRoots  *x509.CertPool // 留空時使用作業系統的信任根憑證
}

func NewDynamicManager(db *sql.DB, sett *settings.Store, aud *audit.Logger) *DynamicManager {
	return &DynamicManager{db: db, settings: sett, audit: aud}
}

func (m *DynamicManager) Authenticate(ctx context.Context, username, password string) (*interfaces.OrgUserInfo, error) {
	v, err := m.settings.ReadValues(ctx, "active_auth_source", "ad_url", "ad_use_tls", "ad_bind_dn",
		"ad_bind_password", "ad_base_dn", "ad_allowed_group", "ad_user_attr", "ad_mail_attr", "ad_name_attr",
		"radius_host", "radius_port", "radius_secret", "radius_timeout_ms")
	if err != nil {
		return nil, fmt.Errorf("%w: 無法讀取驗證來源設定", interfaces.ErrAuthUnavailable)
	}
	switch v["active_auth_source"] {
	case "ad":
		client := NewADClient(ADConfig{
			URL: v["ad_url"], UseTLS: v["ad_use_tls"] != "false", RootCAs: m.ADRoots,
			BindDN: v["ad_bind_dn"], BindPassword: v["ad_bind_password"], BaseDN: v["ad_base_dn"],
			AllowedGroup: v["ad_allowed_group"], UserAttr: v["ad_user_attr"],
			MailAttr: v["ad_mail_attr"], NameAttr: v["ad_name_attr"],
		})
		return client.Authenticate(ctx, username, password)
	case "radius":
		port, _ := strconv.Atoi(v["radius_port"])
		timeout, _ := strconv.Atoi(v["radius_timeout_ms"])
		client := NewRADIUSClient(RADIUSConfig{Host: v["radius_host"], Port: port, TimeoutMs: timeout, Secret: v["radius_secret"]})
		return client.Authenticate(ctx, username, password)
	default:
		return nil, errors.New("園區尚未設定啟用之組織驗證來源")
	}
}

func (m *DynamicManager) RegisterRoutes(api chi.Router) {
	api.With(auth.RequireAdmin).Get("/settings/auth-source", m.handleGetConfig)
	api.With(auth.RequireAdmin).Put("/settings/auth-source", m.handleUpdateConfig)
	api.With(auth.RequireAdmin).Post("/settings/auth-source/test", m.handleTestAuth)
}

func (m *DynamicManager) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	activeSource, _ := m.settings.Get(ctx, "active_auth_source")
	if activeSource == "" {
		activeSource = "none"
	}
	adURL, _ := m.settings.Get(ctx, "ad_url")
	adUseTLS, _ := m.settings.Get(ctx, "ad_use_tls")
	adBindDN, _ := m.settings.Get(ctx, "ad_bind_dn")
	adBaseDN, _ := m.settings.Get(ctx, "ad_base_dn")
	adAllowedGroup, _ := m.settings.Get(ctx, "ad_allowed_group")
	adUserAttr, _ := m.settings.Get(ctx, "ad_user_attr")
	adMailAttr, _ := m.settings.Get(ctx, "ad_mail_attr")
	adNameAttr, _ := m.settings.Get(ctx, "ad_name_attr")
	adHasBindPass, _ := m.settings.HasSecret(ctx, "ad_bind_password")

	radHost, _ := m.settings.Get(ctx, "radius_host")
	radPort := m.settings.GetInt(ctx, "radius_port", 1812)
	radTimeoutMs := m.settings.GetInt(ctx, "radius_timeout_ms", 5000)
	radHasSecret, _ := m.settings.HasSecret(ctx, "radius_secret")

	var affectedCount int
	if m.db != nil && activeSource != "none" {
		_ = m.db.QueryRowContext(
			ctx,
			`SELECT COUNT(*) FROM ip_records ip JOIN users u ON ip.owner_user_id = u.id WHERE u.auth_source = ?`,
			activeSource,
		).Scan(&affectedCount)
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"active_source":             activeSource,
		"affected_registered_count": affectedCount,
		"ad_url":                    adURL,
		"ad_use_tls":                adUseTLS != "false",
		"ad_bind_dn":                adBindDN,
		"ad_has_bind_password":      adHasBindPass,
		"ad_base_dn":                adBaseDN,
		"ad_allowed_group":          adAllowedGroup,
		"ad_user_attr":              adUserAttr,
		"ad_mail_attr":              adMailAttr,
		"ad_name_attr":              adNameAttr,
		"radius_host":               radHost,
		"radius_port":               radPort,
		"radius_timeout_ms":         radTimeoutMs,
		"radius_has_secret":         radHasSecret,
	})
}

func (m *DynamicManager) handleUpdateConfig(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ActiveSource   string `json:"active_source"`
		ADURL          string `json:"ad_url"`
		ADUseTLS       *bool  `json:"ad_use_tls"`
		ADBindDN       string `json:"ad_bind_dn"`
		ADBindPassword string `json:"ad_bind_password"`
		ADBaseDN       string `json:"ad_base_dn"`
		ADAllowedGroup string `json:"ad_allowed_group"`
		ADUserAttr     string `json:"ad_user_attr"`
		ADMailAttr     string `json:"ad_mail_attr"`
		ADNameAttr     string `json:"ad_name_attr"`
		RadiusHost     string `json:"radius_host"`
		RadiusPort     int    `json:"radius_port"`
		RadiusSecret   string `json:"radius_secret"`
		RadiusTimeout  int    `json:"radius_timeout_ms"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		auth.WriteError(w, http.StatusBadRequest, "bad_request", "無效的請求格式")
		return
	}
	if req.ActiveSource != "ad" && req.ActiveSource != "radius" {
		auth.WriteError(w, http.StatusUnprocessableEntity, "invalid_source", "驗證來源必須為 ad 或 radius")
		return
	}

	ctx := r.Context()
	values := map[string]string{"active_auth_source": req.ActiveSource}
	secrets := map[string]string{}
	if req.ActiveSource == "ad" {
		useTLS := req.ADUseTLS == nil || *req.ADUseTLS
		if _, err := secureADURL(req.ADURL, useTLS); err != nil {
			auth.WriteError(w, http.StatusUnprocessableEntity, "invalid_ad_url", err.Error())
			return
		}
		if req.ADAllowedGroup != "" {
			if _, err := ldap.ParseDN(req.ADAllowedGroup); err != nil {
				auth.WriteError(w, http.StatusUnprocessableEntity, "invalid_group", "允許登入群組必須是有效的 DN")
				return
			}
		}
		values["ad_url"] = req.ADURL
		values["ad_use_tls"] = "true"
		values["ad_bind_dn"] = req.ADBindDN
		values["ad_base_dn"] = req.ADBaseDN
		values["ad_allowed_group"] = req.ADAllowedGroup
		values["ad_user_attr"] = req.ADUserAttr
		values["ad_mail_attr"] = req.ADMailAttr
		values["ad_name_attr"] = req.ADNameAttr
		if req.ADBindPassword != "" {
			secrets["ad_bind_password"] = req.ADBindPassword
		}
	} else {
		values["radius_host"] = req.RadiusHost
		if req.RadiusPort > 0 {
			values["radius_port"] = strconv.Itoa(req.RadiusPort)
		}
		if req.RadiusTimeout > 0 {
			values["radius_timeout_ms"] = strconv.Itoa(req.RadiusTimeout)
		}
		if req.RadiusSecret != "" {
			secrets["radius_secret"] = req.RadiusSecret
		}
	}
	if err := m.settings.SetManyWithSecrets(ctx, values, secrets); err != nil {
		auth.WriteError(w, http.StatusInternalServerError, "settings_error", "驗證來源設定儲存失敗")
		return
	}
	u := auth.UserFromContext(ctx)
	if m.audit != nil && u != nil {
		m.audit.Log(ctx, u.Username, u.Role, r.RemoteAddr, "settings.auth_source_update", "settings", "auth_source",
			fmt.Sprintf("更新驗證來源為 %s", req.ActiveSource), map[string]any{"active_source": req.ActiveSource})
	}

	m.handleGetConfig(w, r)
}

func (m *DynamicManager) handleTestAuth(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Username == "" || req.Password == "" {
		auth.WriteError(w, http.StatusBadRequest, "bad_request", "請輸入測試帳號與密碼")
		return
	}

	info, err := m.Authenticate(r.Context(), req.Username, req.Password)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if err != nil {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": false,
			"message": err.Error(),
		})
		return
	}

	_ = json.NewEncoder(w).Encode(map[string]any{
		"success":      true,
		"message":      "驗證測試成功",
		"mail":         info.Mail,
		"display_name": info.DisplayName,
	})
}
