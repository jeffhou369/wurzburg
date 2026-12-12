package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/jeffhou369/wurzburg/backend/internal/requestmeta"
	"github.com/jeffhou369/wurzburg/backend/internal/settings"
)

type contextKey string

const (
	userContextKey    contextKey = "wurzburg_user"
	sessionContextKey contextKey = "wurzburg_session_id"
)

// SessionIDFromContext 只回傳經 Cookie 驗證的伺服端工作階段識別碼，不含憑證。
func SessionIDFromContext(ctx context.Context) int64 {
	id, _ := ctx.Value(sessionContextKey).(int64)
	return id
}

// WithUser 將通過驗證之使用者放入 Context。
func WithUser(ctx context.Context, user *User) context.Context {
	return context.WithValue(ctx, userContextKey, user)
}

// UserFromContext 從 Context 取出目前登入的使用者，未登入時回傳 nil。
func UserFromContext(ctx context.Context) *User {
	u, _ := ctx.Value(userContextKey).(*User)
	return u
}

// WriteError 以標準格式回傳 API 錯誤 JSON。
func WriteError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code":    code,
		"message": message,
	})
}

// AuthenticateMiddleware 解析工作階段 Cookie（或在測試模式解析測試標頭）並注入使用者資訊。
func AuthenticateMiddleware(sessions *SessionStore, cfgStore *settings.Store, allowTestHeaders bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// 測試環境專用輔助：允許測試以單一標頭指定呼叫身分而不必每次走完整登入流程
			if allowTestHeaders {
				if testUserIDStr := r.Header.Get("X-Test-User-ID"); testUserIDStr != "" {
					if uid, err := strconv.ParseInt(testUserIDStr, 10, 64); err == nil {
						role := r.Header.Get("X-Test-Role")
						if role == "" {
							role = "user"
						}
						username := r.Header.Get("X-Test-Username")
						if username == "" {
							username = "testuser"
						}
						u := &User{
							ID:          uid,
							Username:    username,
							DisplayName: username,
							Role:        role,
							AuthSource:  "local",
						}
						next.ServeHTTP(w, r.WithContext(WithUser(r.Context(), u)))
						return
					}
				}
			}

			// 這些端點自行清除或替換 Cookie，不延長既有工作階段。
			if r.Method == http.MethodPost {
				switch r.URL.Path {
				case "/api/v1/auth/logout", "/api/v1/auth/login/local", "/api/v1/auth/login/org":
					next.ServeHTTP(w, r)
					return
				}
			}

			cookie, err := r.Cookie(CookieName)
			if err != nil || cookie.Value == "" {
				next.ServeHTTP(w, r)
				return
			}

			idleHours := 8
			if cfgStore != nil {
				idleHours = cfgStore.GetInt(r.Context(), "session_idle_timeout_hours", 8)
			}

			session, err := sessions.validateSession(r.Context(), cookie.Value, idleHours)
			if err != nil {
				next.ServeHTTP(w, r)
				return
			}
			if !session.renewUntil.IsZero() {
				sessions.setCookieUntil(w, r, cookie.Value, session.renewUntil, idleHours)
			}
			ctx := context.WithValue(WithUser(r.Context(), &session.user), sessionContextKey, session.id)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// RequireAuth 強制要求使用者必須處於已登入狀態，否則回傳 401。
func RequireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u := UserFromContext(r.Context())
		if u == nil {
			WriteError(w, http.StatusUnauthorized, "unauthorized", "請先登入系統")
			return
		}
		if u.RequiresPasswordChange && !isPasswordChangeAllowedPath(r.URL.Path) {
			WriteError(w, http.StatusForbidden, "password_change_required", "首次登入必須先修改密碼")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireAdmin 強制要求必須為系統管理員角色，否則回傳 403。
func RequireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u := UserFromContext(r.Context())
		if u == nil {
			WriteError(w, http.StatusUnauthorized, "unauthorized", "請先登入系統")
			return
		}
		if u.RequiresPasswordChange && !isPasswordChangeAllowedPath(r.URL.Path) {
			WriteError(w, http.StatusForbidden, "password_change_required", "首次登入必須先修改密碼")
			return
		}
		if u.Role != "admin" {
			WriteError(w, http.StatusForbidden, "forbidden", "權限不足，僅限系統管理員執行此操作")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func isPasswordChangeAllowedPath(path string) bool {
	return path == "/api/v1/auth/me" || path == "/api/v1/auth/logout" || path == "/api/v1/auth/change-password"
}

// CanEditRegistration 依據 ADR 0012 判斷指定使用者是否有權限編輯屬於 ownerUserID 的登記。
func CanEditRegistration(u *User, ownerUserID *int64) bool {
	if u == nil {
		return false
	}
	if u.Role == "admin" {
		return true
	}
	return ownerUserID != nil && *ownerUserID == u.ID
}

// CSRFMiddleware 對所有變更性 HTTP 方法（POST/PUT/PATCH/DELETE）驗證防偽標頭與請求來源。
func CSRFMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
			if r.Header.Get("X-Requested-With") == "" && r.Header.Get("X-CSRF-Token") == "" {
				WriteError(w, http.StatusForbidden, "csrf_rejected", "缺少安全性請求標頭（X-Requested-With 或 X-CSRF-Token）")
				return
			}
			if !csrfSourceAllowed(r) {
				WriteError(w, http.StatusForbidden, "csrf_rejected", "請求來源不符合安全性要求")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func csrfSourceAllowed(r *http.Request) bool {
	if sites := r.Header.Values("Sec-Fetch-Site"); len(sites) != 0 {
		if len(sites) != 1 {
			return false
		}
		switch sites[0] {
		case "same-origin", "same-site", "none":
		default:
			return false
		}
	}

	origins := r.Header.Values("Origin")
	if len(origins) == 0 {
		// 未提供 Origin 的用戶端仍須通過既有防偽標頭及上述跨站檢查。
		return true
	}
	if len(origins) != 1 {
		return false
	}

	// 使用既有中介層判定的 HTTPS 狀態，不直接信任轉送標頭。
	scheme, defaultPort := "http", ":80"
	if requestmeta.IsHTTPS(r) {
		scheme, defaultPort = "https", ":443"
	}
	originHost, ok := strings.CutPrefix(origins[0], scheme+"://")
	if !ok || originHost == "" || strings.ContainsAny(originHost, "/?#@, \t") {
		return false
	}
	return strings.EqualFold(strings.TrimSuffix(originHost, defaultPort), strings.TrimSuffix(r.Host, defaultPort))
}
