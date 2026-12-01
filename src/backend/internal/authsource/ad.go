package authsource

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/url"

	"github.com/go-ldap/ldap/v3"
	"github.com/jeffhou369/wurzburg/backend/internal/interfaces"
)

type ADConfig struct {
	URL          string // ldaps://dc.example.com:636 or ldap://...
	UseTLS       bool
	RootCAs      *x509.CertPool
	BindDN       string
	BindPassword string
	BaseDN       string
	AllowedGroup string // 留空代表不限制
	UserAttr     string // sAMAccountName / userPrincipalName
	MailAttr     string // mail
	NameAttr     string // displayName
}

type ADClient struct {
	cfg ADConfig
}

func NewADClient(cfg ADConfig) *ADClient {
	if cfg.UserAttr == "" {
		cfg.UserAttr = "sAMAccountName"
	}
	if cfg.MailAttr == "" {
		cfg.MailAttr = "mail"
	}
	if cfg.NameAttr == "" {
		cfg.NameAttr = "displayName"
	}
	return &ADClient{cfg: cfg}
}

func (c *ADClient) Authenticate(ctx context.Context, username, password string) (*interfaces.OrgUserInfo, error) {
	if username == "" || password == "" {
		return nil, interfaces.ErrInvalidCredentials
	}

	u, err := secureADURL(c.cfg.URL, c.cfg.UseTLS)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", interfaces.ErrAuthUnavailable, err)
	}
	tlsConfig := &tls.Config{ServerName: u.Hostname(), MinVersion: tls.VersionTLS12, RootCAs: c.cfg.RootCAs}
	conn, err := ldap.DialURL(c.cfg.URL, ldap.DialWithTLSConfig(tlsConfig))
	if err == nil && u.Scheme == "ldap" {
		if err = conn.StartTLS(tlsConfig); err != nil {
			_ = conn.Close()
		}
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %v", interfaces.ErrAuthUnavailable, err)
	}
	defer func() { _ = conn.Close() }()

	// 1. 若有指定 BindDN，先以管理帳號 Bind 進行搜尋
	if c.cfg.BindDN != "" {
		if err := conn.Bind(c.cfg.BindDN, c.cfg.BindPassword); err != nil {
			return nil, fmt.Errorf("AD 服務帳號繫結失敗: %w", err)
		}
	}

	// 2. 搜尋使用者 Entry（防止 LDAP 注入）
	escapedUser := ldap.EscapeFilter(username)
	filter := fmt.Sprintf("(&(objectClass=user)(%s=%s))", c.cfg.UserAttr, escapedUser)

	searchReq := ldap.NewSearchRequest(
		c.cfg.BaseDN,
		ldap.ScopeWholeSubtree,
		ldap.NeverDerefAliases,
		1,
		10,
		false,
		filter,
		[]string{"dn", c.cfg.UserAttr, c.cfg.MailAttr, c.cfg.NameAttr, "memberOf"},
		nil,
	)

	sr, err := conn.SearchWithPaging(searchReq, 1)
	if err != nil || len(sr.Entries) == 0 {
		return nil, interfaces.ErrInvalidCredentials
	}

	entry := sr.Entries[0]
	userDN := entry.DN

	// 3. 檢查群組限制
	if c.cfg.AllowedGroup != "" {
		if !memberOfGroup(entry.GetAttributeValues("memberOf"), c.cfg.AllowedGroup) {
			return nil, interfaces.ErrGroupRestricted
		}
	}

	// 4. 以使用者的 DN 與輸入的密碼進行實際 Bind 驗證
	if err := conn.Bind(userDN, password); err != nil {
		return nil, interfaces.ErrInvalidCredentials
	}

	displayName := entry.GetAttributeValue(c.cfg.NameAttr)
	if displayName == "" {
		displayName = username
	}

	return &interfaces.OrgUserInfo{
		Username:    username,
		DisplayName: displayName,
		Mail:        entry.GetAttributeValue(c.cfg.MailAttr),
		AuthSource:  "ad",
	}, nil
}

// secureADURL 在連線前確認會使用經驗證的 LDAPS 或 StartTLS。
func secureADURL(raw string, startTLS bool) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "ldaps" && (u.Scheme != "ldap" || !startTLS)) {
		return nil, errors.New("AD 連線必須使用 LDAPS 或啟用 StartTLS 的 LDAP 網址")
	}
	return u, nil
}

func memberOfGroup(groups []string, allowed string) bool {
	want, err := ldap.ParseDN(allowed)
	if err != nil || len(want.RDNs) == 0 {
		return false
	}
	for _, raw := range groups {
		dn, err := ldap.ParseDN(raw)
		if err == nil && want.EqualFold(dn) {
			return true
		}
	}
	return false
}
