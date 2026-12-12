package authsource

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"time"

	"github.com/go-ldap/ldap/v3"
	"github.com/jeffhou369/wurzburg/backend/internal/interfaces"
	"github.com/jeffhou369/wurzburg/backend/internal/tlsutil"
)

const adAuthTimeout = 10 * time.Second

type ADConfig struct {
	URL          string // LDAPS 網址或啟用 StartTLS 的 LDAP 網址
	UseTLS       bool
	RootCAs      *x509.CertPool
	BindDN       string
	BindPassword string
	BaseDN       string
	AllowedGroup string // 留空代表不限制
	UserAttr     string // sAMAccountName 或 userPrincipalName
	MailAttr     string // 預設為 mail
	NameAttr     string // 預設為 displayName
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

	ctx, cancel := context.WithTimeout(ctx, adAuthTimeout)
	defer cancel()

	u, err := secureADURL(c.cfg.URL, c.cfg.UseTLS)
	if err != nil {
		return nil, authUnavailable(err.Error())
	}
	if !ldapAttributeType.MatchString(c.cfg.UserAttr) {
		return nil, authUnavailable("AD 帳號屬性名稱無效")
	}
	if !validLDAPDN(c.cfg.BaseDN) {
		return nil, authUnavailable("AD 搜尋基底必須是有效的 DN")
	}
	if c.cfg.AllowedGroup != "" && !validLDAPDN(c.cfg.AllowedGroup) {
		return nil, authUnavailable("AD 允許登入群組必須是有效的 DN")
	}
	if c.cfg.BindDN != "" && c.cfg.BindPassword == "" {
		return nil, authUnavailable("未設定 AD 服務帳號繫結密碼")
	}

	// 已由呼叫端載入的信任庫優先，否則由共用工具載入系統與園區 CA。
	var extraCAFile string
	if c.cfg.RootCAs == nil {
		extraCAFile = os.Getenv(tlsutil.EnvExtraCAFile)
	}
	tlsConfig, err := tlsutil.BuildTLSConfig(u.Hostname(), extraCAFile, 0)
	if err != nil {
		return nil, authUnavailable("無法載入 AD 的 TLS 信任庫")
	}
	if c.cfg.RootCAs != nil {
		tlsConfig.RootCAs = c.cfg.RootCAs
	}

	port := u.Port()
	if port == "" {
		port = "389"
		if u.Scheme == "ldaps" {
			port = "636"
		}
	}
	dialer := net.Dialer{}
	raw, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(u.Hostname(), port))
	if err != nil {
		return nil, authUnavailable("AD 連線失敗")
	}
	defer func() { _ = raw.Close() }()

	// LDAP 的同步操作不接受 context：同一個連線截止時間涵蓋所有讀寫，取消時也立即關閉底層連線。
	stop := context.AfterFunc(ctx, func() { _ = raw.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	if err := raw.SetDeadline(deadline); err != nil {
		return nil, authUnavailable("無法設定 AD 連線逾時")
	}

	var transport net.Conn = raw
	if u.Scheme == "ldaps" {
		secure := tls.Client(raw, tlsConfig)
		if err := secure.HandshakeContext(ctx); err != nil {
			return nil, authUnavailable("AD 的 LDAPS 交握失敗")
		}
		transport = secure
	}
	conn := ldap.NewConn(transport, u.Scheme == "ldaps")
	conn.Start()
	defer func() { _ = conn.Close() }()
	if u.Scheme == "ldap" {
		if err := conn.StartTLS(tlsConfig); err != nil {
			return nil, authUnavailable("AD 的 StartTLS 失敗")
		}
	}

	if c.cfg.BindDN != "" {
		if err := conn.Bind(c.cfg.BindDN, c.cfg.BindPassword); err != nil {
			return nil, authUnavailable("AD 服務帳號繫結失敗")
		}
	}

	// 屬性名稱已驗證，帳號值則必須跳脫才能組合成 LDAP 篩選條件。
	filter := fmt.Sprintf("(&(objectClass=user)(%s=%s))", c.cfg.UserAttr, ldap.EscapeFilter(username))
	searchReq := ldap.NewSearchRequest(
		c.cfg.BaseDN,
		ldap.ScopeWholeSubtree,
		ldap.NeverDerefAliases,
		1,
		int(adAuthTimeout/time.Second),
		false,
		filter,
		[]string{"dn", c.cfg.UserAttr, c.cfg.MailAttr, c.cfg.NameAttr, "memberOf"},
		nil,
	)
	sr, err := conn.Search(searchReq)
	if err != nil {
		return nil, authUnavailable("AD 使用者搜尋失敗")
	}
	if len(sr.Referrals) != 0 || len(sr.Entries) > 1 {
		return nil, authUnavailable("AD 未回傳明確的使用者搜尋結果")
	}
	if len(sr.Entries) == 0 {
		return nil, interfaces.ErrInvalidCredentials
	}

	entry := sr.Entries[0]
	if entry.DN == "" {
		return nil, authUnavailable("AD 未回傳使用者 DN")
	}
	if c.cfg.AllowedGroup != "" && !memberOfGroup(entry.GetAttributeValues("memberOf"), c.cfg.AllowedGroup) {
		return nil, interfaces.ErrGroupRestricted
	}

	if err := conn.Bind(entry.DN, password); err != nil {
		if ldap.IsErrorWithCode(err, ldap.LDAPResultInvalidCredentials) {
			return nil, interfaces.ErrInvalidCredentials
		}
		return nil, authUnavailable("AD 使用者繫結失敗")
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
	if _, err := parseAuthPort(u.Port(), 389); err != nil {
		return nil, errors.New("AD 埠號必須介於 1 至 65535")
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
