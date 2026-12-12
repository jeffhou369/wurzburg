package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/jeffhou369/wurzburg/backend/internal/clock"
	"github.com/jeffhou369/wurzburg/backend/internal/requestmeta"
)

const (
	CookieName         = "wurzburg_session"
	sessionMaxLifetime = 24 * time.Hour
)

// ErrSessionCredentialsChanged 表示本機驗證完成後，帳號已改密、停用或不存在。
var ErrSessionCredentialsChanged = errors.New("本機帳號狀態已變更")

type User struct {
	ID                     int64
	Username               string
	DisplayName            string
	Role                   string // admin | user
	AuthSource             string // local | ad | radius
	RequiresPasswordChange bool
}

type SessionStore struct {
	db    *sql.DB
	clock clock.Clock
}

func NewSessionStore(db *sql.DB, clk clock.Clock) *SessionStore {
	if clk == nil {
		clk = clock.NewRealClock()
	}
	return &SessionStore{db: db, clock: clk}
}

// CreateSession 建立伺服端工作階段。原始憑證僅供呼叫端寫入 Cookie。
func (s *SessionStore) CreateSession(
	ctx context.Context,
	userID int64,
	idleHours int,
	ipAddress, userAgent string,
) (string, error) {
	if s.db == nil {
		return "", errors.New("資料庫未連線")
	}
	token, _, err := s.createSession(ctx, s.db, userID, idleHours, ipAddress, userAgent)
	return token, err
}

// StartLocalSession 在既有本機帳密驗證成功後建立工作階段；驗證後若已改密或停用，不得使用舊狀態建立新紀錄。
func (s *SessionStore) StartLocalSession(w http.ResponseWriter, r *http.Request, userID int64, verifiedHash string, idleHours int) error {
	if s.db == nil {
		return errors.New("資料庫未連線")
	}
	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var currentHash string
	var enabled bool
	err = tx.QueryRowContext(ctx, `SELECT password_hash, enabled FROM users WHERE id = ? AND auth_source = 'local' AND role = 'admin' FOR UPDATE`, userID).
		Scan(&currentHash, &enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrSessionCredentialsChanged
	}
	if err != nil {
		return err
	}
	if !enabled || currentHash != verifiedHash {
		return ErrSessionCredentialsChanged
	}
	if _, err := tx.ExecContext(ctx, `UPDATE users SET failed_login_count = 0, locked_until = NULL, last_login_at = ? WHERE id = ?`, s.clock.Now(), userID); err != nil {
		return err
	}

	token, deadline, err := s.createSession(ctx, tx, userID, idleHours, r.RemoteAddr, r.UserAgent())
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.setCookieUntil(w, r, token, deadline, idleHours)
	return nil
}

type sessionInserter interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func (s *SessionStore) createSession(ctx context.Context, db sessionInserter, userID int64, idleHours int, ipAddress, userAgent string) (string, time.Time, error) {
	idle := sessionIdleDuration(idleHours)
	if idle <= 0 {
		return "", time.Time{}, errors.New("工作階段閒置上限無效")
	}

	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		return "", time.Time{}, fmt.Errorf("產生工作階段憑證失敗: %w", err)
	}
	token := hex.EncodeToString(tokenBytes)
	// 現有 TIMESTAMP 欄位精度為秒，計算時先對齊，避免瀏覽器壽命超過實際儲存的截止時間。
	now := s.clock.Now().UTC().Truncate(time.Second)
	deadline := now.Add(idle)
	_, err := db.ExecContext(ctx,
		`INSERT INTO sessions (token_hash, user_id, expires_at, idle_timeout_at, ip_address, user_agent, created_at, last_active_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		hashToken(token), userID, now.Add(sessionMaxLifetime), deadline, ipAddress, userAgent, now, now,
	)
	if err != nil {
		return "", time.Time{}, errors.New("儲存工作階段失敗")
	}
	return token, deadline, nil
}

func sessionIdleDuration(hours int) time.Duration {
	return time.Duration(max(0, min(hours, int(sessionMaxLifetime/time.Hour)))) * time.Hour
}

// StartSession 建立已驗證帳號的工作階段，只經由 Set-Cookie 送出原始憑證。
func (s *SessionStore) StartSession(w http.ResponseWriter, r *http.Request, userID int64, idleHours int) error {
	if s.db == nil {
		return errors.New("資料庫未連線")
	}
	token, deadline, err := s.createSession(r.Context(), s.db, userID, idleHours, r.RemoteAddr, r.UserAgent())
	if err != nil {
		return err
	}
	s.setCookieUntil(w, r, token, deadline, idleHours)
	return nil
}

// ValidateSession 查驗工作階段是否有效且未閒置逾時，並回傳所屬帳號資訊。
func (s *SessionStore) ValidateSession(ctx context.Context, rawToken string, idleHours int) (*User, error) {
	session, err := s.validateSession(ctx, rawToken, idleHours)
	if err != nil {
		return nil, err
	}
	return &session.user, nil
}

type validatedSession struct {
	user       User
	id         int64
	renewUntil time.Time
}

func (s *SessionStore) validateSession(ctx context.Context, rawToken string, idleHours int) (validatedSession, error) {
	var session validatedSession
	idle := sessionIdleDuration(idleHours)
	if s.db == nil || rawToken == "" || idle <= 0 {
		return session, errors.New("無效的工作階段")
	}
	tokenHash := hashToken(rawToken)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return session, err
	}
	defer func() { _ = tx.Rollback() }()

	// 子查詢只用來定位帳號。先鎖帳號，再以鎖定讀取確認工作階段仍存在，與改密及重設的鎖定順序一致。
	u := &session.user
	err = tx.QueryRowContext(ctx,
		`SELECT id, username, display_name, role, auth_source, requires_password_change
		 FROM users WHERE id = (SELECT user_id FROM sessions WHERE token_hash = ?) AND enabled = TRUE FOR UPDATE`,
		tokenHash,
	).Scan(&u.ID, &u.Username, &u.DisplayName, &u.Role, &u.AuthSource, &u.RequiresPasswordChange)
	if err != nil {
		return validatedSession{}, err
	}

	var expiresAt, idleTimeoutAt time.Time
	err = tx.QueryRowContext(ctx,
		`SELECT id, expires_at, idle_timeout_at FROM sessions WHERE token_hash = ? AND user_id = ? FOR UPDATE`,
		tokenHash, u.ID,
	).Scan(&session.id, &expiresAt, &idleTimeoutAt)
	if err != nil {
		return validatedSession{}, err
	}

	now := s.clock.Now().UTC().Truncate(time.Second)
	if !now.Before(expiresAt) || !now.Before(idleTimeoutAt) {
		return validatedSession{}, errors.New("工作階段已到期")
	}
	deadline := now.Add(idle)
	if expiresAt.Before(deadline) {
		deadline = expiresAt
	}
	// 紀錄已在交易內鎖定並確認有效。同秒更新可能沒有欄位變動，不可用 RowsAffected 判定是否撤銷。
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET last_active_at = GREATEST(last_active_at, ?), idle_timeout_at = ? WHERE id = ?`, now, deadline, session.id); err != nil {
		return validatedSession{}, errors.New("更新工作階段失敗")
	}
	if err := tx.Commit(); err != nil {
		return validatedSession{}, err
	}
	if !s.clock.Now().Before(deadline) {
		return validatedSession{}, errors.New("工作階段已到期")
	}
	if deadline.After(idleTimeoutAt) {
		session.renewUntil = deadline
	}
	return session, nil
}

// RevokeSession 撤銷指定工作階段。
func (s *SessionStore) RevokeSession(ctx context.Context, rawToken string) error {
	if s.db == nil || rawToken == "" {
		return nil
	}
	tokenHash := hashToken(rawToken)
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
	return err
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (s *SessionStore) setCookieUntil(w http.ResponseWriter, r *http.Request, token string, deadline time.Time, idleHours int) {
	remaining := min(deadline.Sub(s.clock.Now()), sessionIdleDuration(idleHours))
	seconds := int(remaining / time.Second)
	if seconds > 0 {
		setSessionCookie(w, r, token, seconds, deadline)
	}
}

// SetSessionCookie 將憑證寫入 HttpOnly Cookie，若為 HTTPS 則設定 Secure。
func SetSessionCookie(w http.ResponseWriter, r *http.Request, token string, maxAgeSeconds int) {
	setSessionCookie(w, r, token, maxAgeSeconds, time.Time{})
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, token string, maxAgeSeconds int, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   requestmeta.IsHTTPS(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   maxAgeSeconds,
		Expires:  expires,
	})
}

// ClearSessionCookie 清除工作階段 Cookie。
func ClearSessionCookie(w http.ResponseWriter, r *http.Request) {
	SetSessionCookie(w, r, "", -1)
}
