package authsource

import (
	"context"
	"errors"
	"net"
	"strconv"
	"time"

	"github.com/jeffhou369/wurzburg/backend/internal/interfaces"
	"layeh.com/radius"
	"layeh.com/radius/rfc2865"
)

const (
	defaultRADIUSPort      = 1812
	defaultRADIUSTimeoutMs = 5000
)

type RADIUSConfig struct {
	Host      string
	Port      int
	Secret    string
	TimeoutMs int
}

type RADIUSClient struct {
	cfg RADIUSConfig
}

func NewRADIUSClient(cfg RADIUSConfig) *RADIUSClient {
	if cfg.TimeoutMs == 0 {
		cfg.TimeoutMs = defaultRADIUSTimeoutMs
	}
	return &RADIUSClient{cfg: cfg}
}

func validRADIUSTimeout(ms int) bool {
	return ms > 0 && int64(ms) <= (1<<63-1)/int64(time.Millisecond)
}

func (c *RADIUSClient) Authenticate(ctx context.Context, username, password string) (*interfaces.OrgUserInfo, error) {
	if username == "" || password == "" {
		return nil, interfaces.ErrInvalidCredentials
	}
	if !validRADIUSHost(c.cfg.Host) || !validAuthPort(c.cfg.Port) || !validRADIUSTimeout(c.cfg.TimeoutMs) {
		return nil, authUnavailable("RADIUS 連線設定無效")
	}
	if c.cfg.Secret == "" {
		return nil, authUnavailable("未設定 RADIUS 共享密鑰")
	}

	packet := radius.New(radius.CodeAccessRequest, []byte(c.cfg.Secret))
	if err := rfc2865.UserName_SetString(packet, username); err != nil {
		return nil, interfaces.ErrInvalidCredentials
	}
	if err := rfc2865.UserPassword_SetString(packet, password); err != nil {
		return nil, interfaces.ErrInvalidCredentials
	}

	addr := net.JoinHostPort(c.cfg.Host, strconv.Itoa(c.cfg.Port))
	timeoutCtx, cancel := context.WithTimeout(ctx, time.Duration(c.cfg.TimeoutMs)*time.Millisecond)
	defer cancel()

	response, err := radius.Exchange(timeoutCtx, packet, addr)
	if err != nil {
		var netErr net.Error
		if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
			return nil, authUnavailable("RADIUS 連線逾時")
		}
		// 共享密鑰不符是驗證來源設定故障，不是使用者的密碼錯誤。
		var nonAuth *radius.NonAuthenticResponseError
		if errors.As(err, &nonAuth) {
			return nil, authUnavailable("RADIUS 共享密鑰驗證不符")
		}
		return nil, authUnavailable("RADIUS 連線失敗")
	}

	if response.Code == radius.CodeAccessReject {
		return nil, interfaces.ErrInvalidCredentials
	}
	if response.Code != radius.CodeAccessAccept {
		return nil, authUnavailable("RADIUS 回傳不支援的驗證結果")
	}

	// RADIUS 只回應驗證成功與否，無電子郵件屬性，顯示名稱即為帳號
	return &interfaces.OrgUserInfo{
		Username:    username,
		DisplayName: username,
		Mail:        "",
		AuthSource:  "radius",
	}, nil
}
