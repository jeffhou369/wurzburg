package authsource

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strconv"
	"strings"

	"github.com/go-ldap/ldap/v3"
	"github.com/jeffhou369/wurzburg/backend/internal/interfaces"
)

var (
	// LDAP 屬性型別可用描述名稱或數字 OID 表示，不接受屬性選項或篩選器字元。
	ldapAttributeType = regexp.MustCompile(`^([a-zA-Z][a-zA-Z0-9-]*|(0|[1-9][0-9]*)(\.(0|[1-9][0-9]*))+)$`)
	hostLabel         = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)
)

func authUnavailable(reason string) error {
	return fmt.Errorf("%w: %s", interfaces.ErrAuthUnavailable, reason)
}

func validLDAPDN(raw string) bool {
	if strings.ContainsRune(raw, '\x00') {
		return false
	}
	// 末尾若有未跳脫的分隔符號，表示缺少下一段 RDN 或屬性值對。
	trimmed := strings.TrimSpace(raw)
	if strings.HasSuffix(trimmed, ",") || strings.HasSuffix(trimmed, "+") || strings.HasSuffix(trimmed, ";") {
		backslashes := 0
		for i := len(trimmed) - 2; i >= 0 && trimmed[i] == '\\'; i-- {
			backslashes++
		}
		if backslashes%2 == 0 {
			return false
		}
	}
	dn, err := ldap.ParseDN(raw)
	if err != nil || len(dn.RDNs) == 0 {
		return false
	}
	for _, rdn := range dn.RDNs {
		if len(rdn.Attributes) == 0 {
			return false
		}
		for _, attr := range rdn.Attributes {
			if !ldapAttributeType.MatchString(attr.Type) {
				return false
			}
		}
	}
	return true
}

func validRADIUSHost(host string) bool {
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.Zone() == ""
	}

	name := strings.TrimSuffix(host, ".")
	if len(name) > 253 || strings.Trim(name, "0123456789.") == "" {
		return false
	}
	for _, label := range strings.Split(name, ".") {
		if !hostLabel.MatchString(label) {
			return false
		}
	}
	return true
}

func validAuthPort(port int) bool {
	return port >= 1 && port <= 65535
}

func parseAuthPort(raw string, fallback int) (int, error) {
	if raw == "" {
		return fallback, nil
	}
	port, err := strconv.Atoi(raw)
	if err != nil || !validAuthPort(port) {
		return 0, errors.New("埠號必須介於 1 至 65535")
	}
	return port, nil
}
