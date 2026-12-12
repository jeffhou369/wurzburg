package accounts

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jeffhou369/wurzburg/backend/internal/audit"
	"github.com/jeffhou369/wurzburg/backend/internal/auth"
	"github.com/jeffhou369/wurzburg/backend/internal/clock"
	"github.com/jeffhou369/wurzburg/backend/internal/interfaces"
	"github.com/jeffhou369/wurzburg/backend/internal/settings"
)

// Handler 實作伺服端驗證、工作階段、系統管理員管理與密碼修改之 API。
type Handler struct {
	db          *sql.DB
	clock       clock.Clock
	sessions    *auth.SessionStore
	settings    *settings.Store
	audit       *audit.Logger
	rateLimiter *RateLimiter
	authSource  interfaces.AuthSource
}

func NewHandler(
	db *sql.DB,
	clk clock.Clock,
	sessions *auth.SessionStore,
	sett *settings.Store,
	aud *audit.Logger,
	authSrc interfaces.AuthSource,
) *Handler {
	if clk == nil {
		clk = clock.NewRealClock()
	}
	return &Handler{
		db:          db,
		clock:       clk,
		sessions:    sessions,
		settings:    sett,
		audit:       aud,
		rateLimiter: NewRateLimiter(clk, 10, 1*time.Minute), // 每分鐘單一 IP 最多 10 次嘗試
		authSource:  authSrc,
	}
}

// CleanupLoginRateLimits 清除已無有效嘗試的來源，由既有維護排程呼叫。
func (h *Handler) CleanupLoginRateLimits() {
	h.rateLimiter.Cleanup()
}

func (h *Handler) SetAuthSource(src interfaces.AuthSource) {
	h.authSource = src
}

func (h *Handler) RegisterRoutes(api chi.Router) {
	// 登入前公開端點
	api.Post("/auth/login/local", h.handleLoginLocal)
	api.Post("/auth/login/org", h.handleLoginOrg)
	api.Post("/auth/logout", h.handleLogout)

	// 需要登入之端點
	api.Group(func(r chi.Router) {
		r.Use(auth.RequireAuth)
		r.Get("/auth/me", h.handleMe)
		r.Post("/auth/change-password", h.handleChangePassword)
	})

	// 系統管理員專屬之管理端點
	api.Group(func(r chi.Router) {
		r.Use(auth.RequireAdmin)
		r.Use(h.requireNoPasswordChangePending)

		r.Get("/admins", h.handleListAdmins)
		r.Post("/admins", h.handleCreateAdmin)
		r.Post("/admins/{id}/toggle", h.handleToggleAdmin)
	})
}

// requireNoPasswordChangePending 若管理員被標記為須強制改密碼，阻擋存取其餘管理功能
func (h *Handler) requireNoPasswordChangePending(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u := auth.UserFromContext(r.Context())
		if u != nil && h.isPasswordChangeRequired(r.Context(), u.ID) {
			auth.WriteError(w, http.StatusForbidden, "password_change_required", "首次登入必須先修改密碼")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *Handler) isPasswordChangeRequired(ctx context.Context, userID int64) bool {
	if h.db == nil {
		return false
	}
	var req bool
	_ = h.db.QueryRowContext(ctx, `SELECT requires_password_change FROM users WHERE id = ?`, userID).Scan(&req)
	return req
}

func (h *Handler) handleLoginLocal(w http.ResponseWriter, r *http.Request) {
	if !h.rateLimiter.Allow(rateLimitKey(r.RemoteAddr)) {
		auth.WriteError(w, http.StatusTooManyRequests, "rate_limited", "嘗試登入過於頻繁，請稍後再試")
		return
	}

	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Username == "" || req.Password == "" {
		auth.WriteError(w, http.StatusBadRequest, "bad_request", "請提供使用者名稱與密碼")
		return
	}

	ctx := r.Context()
	now := h.clock.Now()

	var id int64
	var displayName, hash string
	var enabled, reqPwChange bool
	var failedCount int
	var lockedUntil sql.NullTime

	err := h.db.QueryRowContext(
		ctx,
		`SELECT id, display_name, password_hash, requires_password_change, enabled, failed_login_count, locked_until
		 FROM users
		 WHERE username = ? AND role = 'admin' AND auth_source = 'local'`,
		req.Username,
	).Scan(&id, &displayName, &hash, &reqPwChange, &enabled, &failedCount, &lockedUntil)

	if errors.Is(err, sql.ErrNoRows) {
		h.audit.Log(ctx, req.Username, "admin", r.RemoteAddr, "auth.login_failed", "user", req.Username, "本機管理員帳號不存在", nil)
		auth.WriteError(w, http.StatusUnauthorized, "invalid_credentials", "帳號或密碼錯誤")
		return
	}
	if err != nil {
		auth.WriteError(w, http.StatusInternalServerError, "db_error", "系統異常")
		return
	}

	if !enabled {
		auth.WriteError(w, http.StatusForbidden, "account_disabled", "此管理員帳號已被停用")
		return
	}

	// 檢查暫時鎖定狀態
	if lockedUntil.Valid && lockedUntil.Time.After(now) {
		h.audit.Log(ctx, req.Username, "admin", r.RemoteAddr, "auth.login_locked", "user", req.Username, "管理員處於暫時鎖定狀態嘗試登入", nil)
		auth.WriteError(w, 423, "account_locked", "連續登入失敗過多，帳號暫時鎖定中，請稍後再試")
		return
	}

	matched, _ := VerifyPassword(req.Password, hash)
	if !matched {
		lockoutLimit := h.settings.GetInt(ctx, "admin_lockout_attempts", 5)
		lockoutMinutes := h.settings.GetInt(ctx, "admin_lockout_minutes", 15)

		failedCount++
		var newLockedUntil *time.Time
		if failedCount >= lockoutLimit {
			t := now.Add(time.Duration(lockoutMinutes) * time.Minute)
			newLockedUntil = &t
			failedCount = 0
		}

		_, _ = h.db.ExecContext(
			ctx,
			`UPDATE users SET failed_login_count = ?, locked_until = ?, updated_at = ? WHERE id = ?`,
			failedCount, newLockedUntil, now, id,
		)

		h.audit.Log(ctx, req.Username, "admin", r.RemoteAddr, "auth.login_failed", "user", req.Username, "本機管理員密碼錯誤", nil)
		auth.WriteError(w, http.StatusUnauthorized, "invalid_credentials", "帳號或密碼錯誤")
		return
	}

	idleHours := h.settings.GetInt(ctx, "session_idle_timeout_hours", 8)
	err = h.sessions.StartLocalSession(w, r, id, hash, idleHours)
	if errors.Is(err, auth.ErrSessionCredentialsChanged) {
		auth.WriteError(w, http.StatusUnauthorized, "invalid_credentials", "帳號狀態已變更，請重新登入")
		return
	}
	if err != nil {
		auth.WriteError(w, http.StatusInternalServerError, "session_error", "建立工作階段失敗")
		return
	}
	h.audit.Log(ctx, req.Username, "admin", r.RemoteAddr, "auth.login_success", "user", req.Username, "本機管理員登入成功", nil)

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"user": map[string]any{
			"id":                       id,
			"username":                 req.Username,
			"display_name":             displayName,
			"role":                     "admin",
			"auth_source":              "local",
			"requires_password_change": reqPwChange,
		},
	})
}

func (h *Handler) handleLoginOrg(w http.ResponseWriter, r *http.Request) {
	if !h.rateLimiter.Allow(rateLimitKey(r.RemoteAddr)) {
		auth.WriteError(w, http.StatusTooManyRequests, "rate_limited", "嘗試登入過於頻繁")
		return
	}

	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Username == "" || req.Password == "" {
		auth.WriteError(w, http.StatusBadRequest, "bad_request", "請提供帳號與密碼")
		return
	}

	ctx := r.Context()
	activeSource, err := h.settings.Get(ctx, "active_auth_source")
	if err != nil {
		auth.WriteError(w, http.StatusServiceUnavailable, "auth_unavailable", "無法讀取驗證來源設定")
		return
	}
	if activeSource == "" || activeSource == "none" {
		auth.WriteError(w, http.StatusForbidden, "auth_source_not_configured", "園區尚未啟用組織驗證來源（AD/RADIUS），請聯繫系統管理員")
		return
	}

	if h.authSource == nil {
		auth.WriteError(w, http.StatusServiceUnavailable, "auth_unavailable", "組織驗證服務未就緒")
		return
	}

	userInfo, err := h.authSource.Authenticate(ctx, req.Username, req.Password)
	if err != nil {
		h.audit.Log(ctx, req.Username, "user", r.RemoteAddr, "auth.org_login_failed", "user", req.Username, err.Error(), nil)
		if errors.Is(err, interfaces.ErrGroupRestricted) {
			auth.WriteError(w, http.StatusForbidden, "group_restricted", "此帳號不在允許登入之組織群組中")
			return
		}
		// 驗證來源連不上時不可回報成帳密錯誤：使用者會以為自己打錯密碼而反覆嘗試或要求重設
		if errors.Is(err, interfaces.ErrAuthUnavailable) {
			auth.WriteError(w, http.StatusServiceUnavailable, "auth_unavailable", "組織驗證服務暫時無法使用，請稍後再試或聯繫系統管理員")
			return
		}
		auth.WriteError(w, http.StatusUnauthorized, "invalid_credentials", "組織帳號或密碼錯誤")
		return
	}

	// 帳號歸屬採用完成驗證的來源，以維持不同目錄中同名帳號的隔離。
	if userInfo == nil || (userInfo.AuthSource != "ad" && userInfo.AuthSource != "radius") {
		auth.WriteError(w, http.StatusServiceUnavailable, "auth_unavailable", "驗證服務未回傳有效來源")
		return
	}
	activeSource = userInfo.AuthSource
	now := h.clock.Now()
	// 自動建立或更新使用者
	var id int64
	var enabled bool
	err = h.db.QueryRowContext(ctx, `SELECT id, enabled FROM users WHERE username = ? AND auth_source = ?`, userInfo.Username, activeSource).Scan(&id, &enabled)

	if errors.Is(err, sql.ErrNoRows) {
		res, insErr := h.db.ExecContext(
			ctx,
			`INSERT INTO users (username, display_name, mail, role, auth_source, password_hash, requires_password_change, enabled, last_login_at, created_at, updated_at)
			 VALUES (?, ?, ?, 'user', ?, '', FALSE, TRUE, ?, ?, ?)`,
			userInfo.Username, userInfo.DisplayName, userInfo.Mail, activeSource, now, now, now,
		)
		if insErr != nil {
			auth.WriteError(w, http.StatusInternalServerError, "db_error", "建立使用者紀錄失敗")
			return
		}
		id, _ = res.LastInsertId()
		enabled = true
	} else if err != nil {
		auth.WriteError(w, http.StatusInternalServerError, "db_error", "查詢使用者失敗")
		return
	} else {
		if !enabled {
			auth.WriteError(w, http.StatusForbidden, "account_disabled", "此帳號已被停用")
			return
		}
		_, _ = h.db.ExecContext(
			ctx,
			`UPDATE users SET display_name = ?, mail = ?, last_login_at = ?, updated_at = ? WHERE id = ?`,
			userInfo.DisplayName, userInfo.Mail, now, now, id,
		)
	}

	idleHours := h.settings.GetInt(ctx, "session_idle_timeout_hours", 8)
	if err := h.sessions.StartSession(w, r, id, idleHours); err != nil {
		auth.WriteError(w, http.StatusInternalServerError, "session_error", "建立工作階段失敗")
		return
	}
	h.audit.Log(ctx, userInfo.Username, "user", r.RemoteAddr, "auth.org_login_success", "user", userInfo.Username, "組織帳號登入成功", nil)

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"user": map[string]any{
			"id":           id,
			"username":     userInfo.Username,
			"display_name": userInfo.DisplayName,
			"mail":         userInfo.Mail,
			"role":         "user",
			"auth_source":  activeSource,
		},
	})
}

func (h *Handler) handleLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(auth.CookieName); err == nil && cookie.Value != "" {
		if err := h.sessions.RevokeSession(r.Context(), cookie.Value); err != nil {
			auth.WriteError(w, http.StatusInternalServerError, "session_error", "無法撤銷工作階段，請稍後重試")
			return
		}
	}
	auth.ClearSessionCookie(w, r)
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) handleMe(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	if u == nil {
		auth.WriteError(w, http.StatusUnauthorized, "unauthorized", "未登入")
		return
	}

	reqPwChange := h.isPasswordChangeRequired(r.Context(), u.ID)

	var mail string
	_ = h.db.QueryRowContext(r.Context(), `SELECT mail FROM users WHERE id = ?`, u.ID).Scan(&mail)

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id":                       u.ID,
		"username":                 u.Username,
		"display_name":             u.DisplayName,
		"mail":                     mail,
		"role":                     u.Role,
		"auth_source":              u.AuthSource,
		"requires_password_change": reqPwChange,
	})
}

func (h *Handler) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	if u == nil {
		auth.WriteError(w, http.StatusUnauthorized, "unauthorized", "未登入")
		return
	}
	if u.AuthSource != "local" {
		auth.WriteError(w, http.StatusBadRequest, "unsupported", "組織帳號密碼請至目錄伺服器修改")
		return
	}

	var req struct {
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		auth.WriteError(w, http.StatusBadRequest, "bad_request", "無效的請求資料")
		return
	}

	ctx := r.Context()
	sessionID := auth.SessionIDFromContext(ctx)
	if sessionID == 0 {
		auth.WriteError(w, http.StatusUnauthorized, "unauthorized", "請先登入系統")
		return
	}
	minLen := h.settings.GetInt(ctx, "admin_min_password_length", 12)
	if err := ValidatePasswordPolicy(req.NewPassword, minLen); err != nil {
		auth.WriteError(w, http.StatusUnprocessableEntity, "password_policy_failed", err.Error())
		return
	}

	var current passwordState
	err := h.db.QueryRowContext(ctx, `SELECT password_hash, requires_password_change FROM users WHERE id = ?`, u.ID).
		Scan(&current.hash, &current.requiresChange)
	if err != nil {
		auth.WriteError(w, http.StatusInternalServerError, "db_error", "無法讀取密碼狀態")
		return
	}

	// 若非首次強制改密碼，需比對舊密碼。
	if !current.requiresChange {
		matched, _ := VerifyPassword(req.OldPassword, current.hash)
		if !matched {
			auth.WriteError(w, http.StatusUnauthorized, "invalid_credentials", "目前的密碼不正確")
			return
		}
	}

	newHash, err := HashPassword(req.NewPassword)
	if err != nil {
		auth.WriteError(w, http.StatusInternalServerError, "hash_error", "密碼雜湊失敗")
		return
	}

	err = h.changePassword(ctx, u.ID, sessionID, current, newHash)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		auth.WriteError(w, http.StatusUnauthorized, "unauthorized", "請先登入系統")
		return
	case errors.Is(err, errPasswordStateChanged):
		auth.WriteError(w, http.StatusUnauthorized, "invalid_credentials", "密碼狀態已變更，請重新確認目前的密碼")
		return
	case err != nil:
		auth.WriteError(w, http.StatusInternalServerError, "db_error", "更新密碼失敗")
		return
	}

	h.audit.Log(ctx, u.Username, u.Role, r.RemoteAddr, "auth.password_changed", "user", u.Username, "本機管理員密碼修改成功", nil)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"message":"密碼已成功更新"}`))
}

func (h *Handler) handleListAdmins(w http.ResponseWriter, r *http.Request) {
	rows, err := h.db.QueryContext(
		r.Context(),
		`SELECT id, username, display_name, enabled, last_login_at
		 FROM users
		 WHERE role = 'admin' AND auth_source = 'local'
		 ORDER BY id ASC`,
	)
	if err != nil {
		auth.WriteError(w, http.StatusInternalServerError, "db_error", "查詢管理員失敗")
		return
	}
	defer func() { _ = rows.Close() }()

	var items []map[string]any
	for rows.Next() {
		var id int64
		var username, displayName string
		var enabled bool
		var lastLogin sql.NullTime
		if err := rows.Scan(&id, &username, &displayName, &enabled, &lastLogin); err != nil {
			continue
		}
		item := map[string]any{
			"id":           id,
			"username":     username,
			"display_name": displayName,
			"enabled":      enabled,
		}
		if lastLogin.Valid {
			item["last_login_at"] = lastLogin.Time
		} else {
			item["last_login_at"] = nil
		}
		items = append(items, item)
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
}

func (h *Handler) handleCreateAdmin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username    string `json:"username"`
		Password    string `json:"password"`
		DisplayName string `json:"display_name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Username == "" || req.Password == "" {
		auth.WriteError(w, http.StatusBadRequest, "bad_request", "請提供使用者名稱與密碼")
		return
	}

	ctx := r.Context()
	minLen := h.settings.GetInt(ctx, "admin_min_password_length", 12)
	if err := ValidatePasswordPolicy(req.Password, minLen); err != nil {
		auth.WriteError(w, http.StatusUnprocessableEntity, "password_policy_failed", err.Error())
		return
	}

	hash, err := HashPassword(req.Password)
	if err != nil {
		auth.WriteError(w, http.StatusInternalServerError, "hash_error", "密碼雜湊失敗")
		return
	}

	if req.DisplayName == "" {
		req.DisplayName = req.Username
	}

	now := h.clock.Now()
	_, err = h.db.ExecContext(
		ctx,
		`INSERT INTO users (username, display_name, mail, role, auth_source, password_hash, requires_password_change, enabled, created_at, updated_at)
		 VALUES (?, ?, '', 'admin', 'local', ?, FALSE, TRUE, ?, ?)`,
		req.Username, req.DisplayName, hash, now, now,
	)
	if err != nil {
		auth.WriteError(w, http.StatusConflict, "username_taken", "此管理員使用者名稱已存在")
		return
	}

	u := auth.UserFromContext(ctx)
	h.audit.Log(ctx, u.Username, u.Role, r.RemoteAddr, "admin.create", "user", req.Username, "建立新系統管理員帳號", nil)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write([]byte(`{"message":"管理員帳號建立成功"}`))
}

func (h *Handler) handleToggleAdmin(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	targetID, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		auth.WriteError(w, http.StatusBadRequest, "bad_request", "無效的管理員 ID")
		return
	}

	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		auth.WriteError(w, http.StatusBadRequest, "bad_request", "無效的請求")
		return
	}

	ctx := r.Context()
	err = h.toggleAdmin(ctx, targetID, req.Enabled, r.RemoteAddr, auth.UserFromContext(ctx))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		auth.WriteError(w, http.StatusNotFound, "not_found", "找不到指定管理員")
		return
	case errors.Is(err, errLastAdmin):
		auth.WriteError(w, http.StatusConflict, "cannot_disable_last_admin", "無法停用最後一位啟用中的系統管理員")
		return
	case err != nil:
		auth.WriteError(w, http.StatusInternalServerError, "db_error", "更新狀態失敗")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"message":"狀態已成功更新"}`))
}

var errLastAdmin = errors.New("至少保留一位管理員")

func (h *Handler) toggleAdmin(ctx context.Context, id int64, enabled bool, remote string, actor *auth.User) error {
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// 所有停用作業依主鍵順序鎖定同一批本機管理員，之後才計數與更新。
	rows, err := tx.QueryContext(ctx, `SELECT id,enabled FROM users WHERE role='admin' AND auth_source='local' ORDER BY id FOR UPDATE`)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	var active int
	var found, wasEnabled bool
	for rows.Next() {
		var current int64
		var on bool
		if err := rows.Scan(&current, &on); err != nil {
			return err
		}
		if on {
			active++
		}
		if current == id {
			found = true
			wasEnabled = on
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if !found {
		return sql.ErrNoRows
	}
	if !enabled && wasEnabled && active <= 1 {
		return errLastAdmin
	}
	if _, err := tx.ExecContext(ctx, `UPDATE users SET enabled=?,updated_at=? WHERE id=?`, enabled, h.clock.Now(), id); err != nil {
		return err
	}
	// 停用時一併撤銷既有工作階段，避免重新啟用時恢復舊 Cookie 的效力。
	if !enabled {
		if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, id); err != nil {
			return err
		}
	}
	if err := h.audit.LogTx(ctx, tx, actor.Username, actor.Role, remote, "admin.toggle", "user", strconv.FormatInt(id, 10), "切換管理員啟用狀態", map[string]any{"enabled": enabled}); err != nil {
		return err
	}
	return tx.Commit()
}
