package server

import (
	"net"
	"net/http"
	"net/netip"
	"strings"

	"github.com/jeffhou369/wurzburg/backend/internal/requestmeta"
)

// clientIPMiddleware 先依原始直接對端判定 HTTPS，再解析客戶端 IP 並寫回 r.RemoteAddr，供登入限流與稽核使用。
//
// 取代 chi 已棄用的 middleware.RealIP：RealIP 無條件採信 X-Forwarded-For 最左側、X-Real-IP 與
// True-Client-IP，任何客戶端都能自帶標頭偽造來源 IP，繞過以 IP 為鍵的登入限流並竄改稽核來源。
//
// 只有直接對端是受信任代理時才讀取轉送標頭；空清單預設不信任任何代理。
func clientIPMiddleware(trusted []netip.Prefix) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			isHTTPS := r.TLS != nil
			if len(trusted) != 0 {
				if peer, ok := parseHostAddr(r.RemoteAddr); ok && isTrusted(peer, trusted) {
					isHTTPS = isHTTPS || hasForwardedHTTPS(r.Header)
					if ip, ok := clientIPFromTrustedProxy(r.Header, trusted); ok {
						r.RemoteAddr = ip.String()
					}
				}
			}
			next.ServeHTTP(w, requestmeta.WithHTTPS(r, isHTTPS))
		})
	}
}

func hasForwardedHTTPS(header http.Header) bool {
	values := header.Values("X-Forwarded-Proto")
	if len(values) != 1 {
		return false
	}
	proto := strings.Trim(values[0], " \t")
	// 只接受單一 ASCII 協定值；長度檢查也排除可折疊成 ASCII 的 Unicode 字元。
	return len(proto) == len("https") && strings.EqualFold(proto, "https")
}

// clientIPFromTrustedProxy 僅用於已確認直接對端受信任的請求。
// X-Forwarded-For 由右往左跳過受信任代理，取第一個非代理位址；只有沒有該標頭時才讀取 X-Real-IP。
func clientIPFromTrustedProxy(header http.Header, trusted []netip.Prefix) (netip.Addr, bool) {
	if xff := header.Values("X-Forwarded-For"); len(xff) > 0 {
		hops := strings.Split(strings.Join(xff, ","), ",")
		for i := len(hops) - 1; i >= 0; i-- {
			addr, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
			if err != nil {
				return netip.Addr{}, false
			}
			addr = addr.Unmap()
			if !isTrusted(addr, trusted) {
				return addr, true
			}
		}
		return netip.Addr{}, false
	}

	if real := strings.TrimSpace(header.Get("X-Real-IP")); real != "" {
		if addr, err := netip.ParseAddr(real); err == nil {
			return addr.Unmap(), true
		}
	}
	return netip.Addr{}, false
}

// parseHostAddr 解析 "host:port" 或單純的位址。
func parseHostAddr(remoteAddr string) (netip.Addr, bool) {
	host := remoteAddr
	if h, _, err := net.SplitHostPort(remoteAddr); err == nil {
		host = h
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}
	return addr.Unmap(), true
}

func isTrusted(addr netip.Addr, trusted []netip.Prefix) bool {
	for _, p := range trusted {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}
