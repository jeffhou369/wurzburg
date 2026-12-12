package authsource

import (
	"context"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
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
	ADRoots  *x509.CertPool // 留空時由 AD 用戶端載入系統與園區 CA
}

func NewDynamicManager(db *sql.DB, sett *settings.Store, aud *audit.Logger) *DynamicManager {
	return &DynamicManager{db: db, settings: sett, audit: aud}
}

func (m *DynamicManager) Authenticate(ctx context.Context, username, password string) (*interfaces.OrgUserInfo, error) {
	source, err := m.settings.Get(ctx, "active_auth_source")
	if err != nil {
		return nil, authUnavailable("無法讀取啟用的驗證來源")
	}
	switch source {
	case "ad":
		v, err := m.readSourceValues(ctx, source, "無法讀取 AD 設定或解密服務帳號繫結密碼",
			"ad_url", "ad_use_tls", "ad_bind_dn", "ad_bind_password", "ad_base_dn", "ad_allowed_group",
			"ad_user_attr", "ad_mail_attr", "ad_name_attr")
		if err != nil {
			return nil, err
		}
		if tlsMode := v["ad_use_tls"]; tlsMode != "" && tlsMode != "true" && tlsMode != "false" {
			return nil, authUnavailable("AD 的 StartTLS 設定無效")
		}
		client := NewADClient(ADConfig{
			URL: v["ad_url"], UseTLS: v["ad_use_tls"] != "false", RootCAs: m.ADRoots,
			BindDN: v["ad_bind_dn"], BindPassword: v["ad_bind_password"], BaseDN: v["ad_base_dn"],
			AllowedGroup: v["ad_allowed_group"], UserAttr: v["ad_user_attr"],
			MailAttr: v["ad_mail_attr"], NameAttr: v["ad_name_attr"],
		})
		return client.Authenticate(ctx, username, password)
	case "radius":
		v, err := m.readSourceValues(ctx, source, "無法讀取 RADIUS 設定或解密共享密鑰",
			"radius_host", "radius_port", "radius_secret", "radius_timeout_ms")
		if err != nil {
			return nil, err
		}
		port, err := parseAuthPort(v["radius_port"], defaultRADIUSPort)
		if err != nil {
			return nil, authUnavailable("RADIUS " + err.Error())
		}
		timeout := defaultRADIUSTimeoutMs
		if raw := v["radius_timeout_ms"]; raw != "" {
			timeout, err = strconv.Atoi(raw)
			if err != nil || !validRADIUSTimeout(timeout) {
				return nil, authUnavailable("RADIUS 逾時設定無效")
			}
		}
		client := NewRADIUSClient(RADIUSConfig{Host: v["radius_host"], Port: port, TimeoutMs: timeout, Secret: v["radius_secret"]})
		return client.Authenticate(ctx, username, password)
	default:
		return nil, authUnavailable("園區尚未設定啟用之組織驗證來源")
	}
}

func (m *DynamicManager) readSourceValues(ctx context.Context, source, failureMessage string, keys ...string) (map[string]string, error) {
	// 在同一份快照讀取位址與機敏資料，並確認過程中未切換驗證來源。
	values, err := m.settings.ReadValues(ctx, append(keys, "active_auth_source")...)
	if err != nil {
		// 不公開儲存層錯誤，以免資料庫或解密錯誤帶出機敏資料。
		return nil, authUnavailable(failureMessage)
	}
	if values["active_auth_source"] != source {
		return nil, authUnavailable("驗證來源設定已變更，請重試")
	}
	return values, nil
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
	radPort := m.settings.GetInt(ctx, "radius_port", defaultRADIUSPort)
	radTimeoutMs := m.settings.GetInt(ctx, "radius_timeout_ms", defaultRADIUSTimeoutMs)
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
		ActiveSource   string          `json:"active_source"`
		ADURL          string          `json:"ad_url"`
		ADUseTLS       *bool           `json:"ad_use_tls"`
		ADBindDN       string          `json:"ad_bind_dn"`
		ADBindPassword string          `json:"ad_bind_password"`
		ADBaseDN       string          `json:"ad_base_dn"`
		ADAllowedGroup string          `json:"ad_allowed_group"`
		ADUserAttr     string          `json:"ad_user_attr"`
		ADMailAttr     string          `json:"ad_mail_attr"`
		ADNameAttr     string          `json:"ad_name_attr"`
		RadiusHost     string          `json:"radius_host"`
		RadiusPort     json.RawMessage `json:"radius_port"`
		RadiusSecret   string          `json:"radius_secret"`
		RadiusTimeout  *int            `json:"radius_timeout_ms"`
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
		if req.ADUserAttr != "" && !ldapAttributeType.MatchString(req.ADUserAttr) {
			auth.WriteError(w, http.StatusUnprocessableEntity, "invalid_ad_user_attr", "AD 帳號屬性名稱無效")
			return
		}
		if !validLDAPDN(req.ADBaseDN) {
			auth.WriteError(w, http.StatusUnprocessableEntity, "invalid_ad_base_dn", "AD 搜尋基底必須是有效的 DN")
			return
		}
		if req.ADAllowedGroup != "" && !validLDAPDN(req.ADAllowedGroup) {
			auth.WriteError(w, http.StatusUnprocessableEntity, "invalid_group", "允許登入群組必須是有效的 DN")
			return
		}
		values["ad_url"] = req.ADURL
		values["ad_use_tls"] = strconv.FormatBool(useTLS)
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
		if !validRADIUSHost(req.RadiusHost) {
			auth.WriteError(w, http.StatusUnprocessableEntity, "invalid_radius_host", "RADIUS 主機必須是有效的主機名稱或 IP 位址")
			return
		}
		values["radius_host"] = req.RadiusHost
		if req.RadiusPort != nil {
			port, err := strconv.Atoi(string(req.RadiusPort))
			if err != nil || !validAuthPort(port) {
				auth.WriteError(w, http.StatusUnprocessableEntity, "invalid_radius_port", "RADIUS 埠號必須介於 1 至 65535")
				return
			}
			values["radius_port"] = strconv.Itoa(port)
		} else {
			stored, err := m.settings.Get(ctx, "radius_port")
			if err != nil {
				auth.WriteError(w, http.StatusServiceUnavailable, "auth_unavailable", "無法讀取 RADIUS 埠號設定")
				return
			}
			if _, err := parseAuthPort(stored, defaultRADIUSPort); err != nil {
				auth.WriteError(w, http.StatusUnprocessableEntity, "invalid_radius_port", "請提供介於 1 至 65535 的 RADIUS 埠號")
				return
			}
		}
		if req.RadiusTimeout != nil {
			if !validRADIUSTimeout(*req.RadiusTimeout) {
				auth.WriteError(w, http.StatusUnprocessableEntity, "invalid_radius_timeout", "RADIUS 逾時設定無效")
				return
			}
			values["radius_timeout_ms"] = strconv.Itoa(*req.RadiusTimeout)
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
