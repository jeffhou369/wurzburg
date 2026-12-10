package server

import (
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jeffhou369/wurzburg/backend/internal/auth"
	"github.com/jeffhou369/wurzburg/backend/internal/requestmeta"
	"github.com/jeffhou369/wurzburg/backend/internal/settings"
	"github.com/jeffhou369/wurzburg/backend/internal/wizard"
)

func TestRequestTransportForSessionAndWizard(t *testing.T) {
	const (
		proxyPeer = "192.0.2.20:41000"
		clientIP  = "198.51.100.8"
		direct    = clientIP + ":42000"
		session   = "test-session"
		maxAge    = 28800
	)
	trusted := []netip.Prefix{netip.MustParsePrefix("192.0.2.20/32")}
	cases := []struct {
		name          string
		peer          string
		trusted       []netip.Prefix
		proto         []string
		proxiedClient string
		directTLS     bool
		noMiddleware  bool
		wantHTTPS     bool
	}{
		{name: "direct HTTP", peer: direct},
		{name: "default trust is empty", peer: proxyPeer, proto: []string{"https"}},
		{name: "no usable trust prefix", peer: proxyPeer, trusted: []netip.Prefix{{}}, proto: []string{"https"}},
		{name: "peer outside configured trust", peer: direct, trusted: trusted, proto: []string{"https"}},
		{name: "unparseable direct peer", peer: "invalid-peer", trusted: trusted, proto: []string{"https"}},
		{name: "no middleware ignores forwarded scheme", peer: proxyPeer, proto: []string{"https"}, noMiddleware: true},
		{name: "direct TLS without middleware", peer: direct, directTLS: true, noMiddleware: true, wantHTTPS: true},
		{name: "direct TLS with default trust", peer: direct, directTLS: true, wantHTTPS: true},
		{name: "direct TLS cannot be downgraded", peer: proxyPeer, trusted: trusted, directTLS: true, proto: []string{"http"}, wantHTTPS: true},
		{name: "trusted proxy HTTPS after client IP rewrite", peer: proxyPeer, trusted: trusted, proto: []string{"https"}, proxiedClient: clientIP, wantHTTPS: true},
		{name: "trusted proxy HTTP still rewrites client IP", peer: proxyPeer, trusted: trusted, proto: []string{"http"}, proxiedClient: clientIP},
		{name: "trusted proxy mixed case and HTTP field whitespace", peer: proxyPeer, trusted: trusted, proto: []string{"\tHtTpS "}, wantHTTPS: true},
		{name: "trusted proxy missing scheme", peer: proxyPeer, trusted: trusted},
		{name: "trusted proxy empty scheme", peer: proxyPeer, trusted: trusted, proto: []string{""}},
		{name: "trusted proxy repeated identical fields", peer: proxyPeer, trusted: trusted, proto: []string{"https", "https"}},
		{name: "trusted proxy repeated distinct fields", peer: proxyPeer, trusted: trusted, proto: []string{"https", "http"}},
		{name: "trusted proxy comma-separated schemes", peer: proxyPeer, trusted: trusted, proto: []string{"http, https"}},
		{name: "trusted proxy empty list member", peer: proxyPeer, trusted: trusted, proto: []string{"https,"}},
		{name: "trusted proxy invalid scheme", peer: proxyPeer, trusted: trusted, proto: []string{"https://"}},
		{name: "trusted proxy non-ASCII token", peer: proxyPeer, trusted: trusted, proto: []string{"httpſ"}},
	}

	wizardRoutes := chi.NewRouter()
	wizard.NewHandler(nil, nil, settings.NewStore(nil, nil, nil), nil).RegisterRoutes(wizardRoutes)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/settings/wizard", nil)
			req.RemoteAddr = tc.peer
			if tc.directTLS {
				req.TLS = &tls.ConnectionState{}
			}
			for _, proto := range tc.proto {
				req.Header.Add("X-Forwarded-Proto", proto)
			}
			wantRemoteAddr := tc.peer
			if tc.proxiedClient != "" {
				// 比照 Nginx 對兩個來源位址標頭的設定。
				req.Header.Set("X-Forwarded-For", tc.proxiedClient)
				req.Header.Set("X-Real-IP", tc.proxiedClient)
				wantRemoteAddr = tc.proxiedClient
			}

			issued, cleared := httptest.NewRecorder(), httptest.NewRecorder()
			var handler http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.RemoteAddr != wantRemoteAddr {
					t.Errorf("下游 RemoteAddr = %q，預期 %q", r.RemoteAddr, wantRemoteAddr)
				}
				if got := requestmeta.IsHTTPS(r); got != tc.wantHTTPS {
					t.Errorf("請求 HTTPS 狀態 = %t，預期 %t", got, tc.wantHTTPS)
				}
				auth.SetSessionCookie(issued, r, session, maxAge)
				auth.ClearSessionCookie(cleared, r)
				// 直接注入測試身分，精靈仍經由實際的管理員授權與處理器。
				ctx := auth.WithUser(r.Context(), &auth.User{ID: 1, Role: "admin"})
				wizardRoutes.ServeHTTP(w, r.WithContext(ctx))
			})
			if !tc.noMiddleware {
				handler = clientIPMiddleware(tc.trusted)(handler)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			assertTransportCookie(t, issued.Result(), tc.wantHTTPS, session, maxAge)
			assertTransportCookie(t, cleared.Result(), tc.wantHTTPS, "", -1)
			if rec.Code != http.StatusOK {
				t.Fatalf("讀取精靈回應 %d，預期 %d", rec.Code, http.StatusOK)
			}
			var status wizard.WizardStatus
			if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
				t.Fatalf("解碼精靈狀態失敗：%v", err)
			}
			if len(status.UnfinishedItems) == 0 {
				t.Fatal("尚未設定的精靈應回傳待辦項目")
			}
			gotHTTPSItem := slices.ContainsFunc(status.UnfinishedItems, func(item wizard.UnfinishedSetupItem) bool {
				return item.Key == "https"
			})
			if wantHTTPSItem := !tc.wantHTTPS; gotHTTPSItem != wantHTTPSItem {
				t.Errorf("精靈有 https 待辦 = %t，預期 %t", gotHTTPSItem, wantHTTPSItem)
			}
		})
	}
}

func assertTransportCookie(t *testing.T, resp *http.Response, secure bool, value string, maxAge int) {
	t.Helper()
	cookies := resp.Cookies()
	if len(cookies) != 1 {
		t.Fatalf("MaxAge 預期為 %d 的回應應設定 1 個 Cookie，實際為 %d 個", maxAge, len(cookies))
	}
	c := cookies[0]
	if c.Secure != secure {
		t.Errorf("MaxAge 預期為 %d 的 Cookie：Secure = %t，預期 %t", maxAge, c.Secure, secure)
	}
	if c.Name != auth.CookieName || c.Value != value || c.Path != "/" || c.MaxAge != maxAge ||
		!c.HttpOnly || c.SameSite != http.SameSiteLaxMode {
		t.Errorf("MaxAge 預期為 %d 的 Cookie，其名稱、值、路徑、期限或保護屬性不符", maxAge)
	}
}
