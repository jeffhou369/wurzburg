package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"

	"github.com/jeffhou369/wurzburg/backend/internal/config"
)

func TestAPICSRFRequestSource(t *testing.T) {
	const (
		origin     = "http://wurzburg.example"
		postURL    = origin + "/api/v1/auth/admin-check"
		proxyPeer  = "192.0.2.20:41000"
		ajaxHeader = "X-Requested-With"
		csrfHeader = "X-CSRF-Token"
	)
	router := New(&config.Config{
		AppEnv:         "test",
		TrustedProxies: []netip.Prefix{netip.MustParsePrefix("192.0.2.20/32")},
	}, nil, nil).Router()

	for _, tc := range []struct {
		name          string
		origins       []string
		sites         []string
		safetyHeader  string
		forwardedTLS  bool
		trustedPeer   bool
		wantForbidden bool
	}{
		{name: "既有測試請求未帶來源標頭", safetyHeader: ajaxHeader},
		{name: "同站且未帶 Origin，接受既有 Token 標頭", sites: []string{"same-site"}, safetyHeader: csrfHeader},
		{name: "同源且使用預設埠", origins: []string{origin + ":80"}, sites: []string{"same-origin"}, safetyHeader: ajaxHeader},
		{name: "同源仍須帶既有安全標頭", origins: []string{origin}, sites: []string{"same-origin"}, wantForbidden: true},
		{name: "跨站即使未帶 Origin 仍禁止", sites: []string{"cross-site"}, safetyHeader: ajaxHeader, wantForbidden: true},
		{name: "跨站不得以相符的 Origin 放行", origins: []string{origin}, sites: []string{"cross-site"}, safetyHeader: ajaxHeader, wantForbidden: true},
		{name: "同站但非同源", origins: []string{"http://other.example"}, sites: []string{"same-site"}, safetyHeader: ajaxHeader, wantForbidden: true},
		{name: "相同主機但連接埠不同", origins: []string{origin + ":8080"}, safetyHeader: ajaxHeader, wantForbidden: true},
		{name: "不透明來源", origins: []string{"null"}, safetyHeader: ajaxHeader, wantForbidden: true},
		{name: "重複 Origin", origins: []string{origin, "http://other.example"}, safetyHeader: ajaxHeader, wantForbidden: true},
		{name: "重複 Sec-Fetch-Site", sites: []string{"same-origin", "cross-site"}, safetyHeader: ajaxHeader, wantForbidden: true},
		{name: "可信任代理轉送 HTTPS", origins: []string{"https://wurzburg.example"}, safetyHeader: ajaxHeader, forwardedTLS: true, trustedPeer: true},
		{name: "不可信任來源轉送 HTTPS", origins: []string{"https://wurzburg.example"}, safetyHeader: ajaxHeader, forwardedTLS: true, wantForbidden: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, postURL, nil)
			req.Header.Set("X-Test-User-ID", "1")
			req.Header.Set("X-Test-Role", "admin")
			if tc.safetyHeader != "" {
				req.Header.Set(tc.safetyHeader, "test-value")
			}
			for _, v := range tc.origins {
				req.Header.Add("Origin", v)
			}
			for _, v := range tc.sites {
				req.Header.Add("Sec-Fetch-Site", v)
			}
			if tc.forwardedTLS {
				req.Header.Set("X-Forwarded-Proto", "https")
			}
			if tc.trustedPeer {
				req.RemoteAddr = proxyPeer
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			want := http.StatusOK
			if tc.wantForbidden {
				want = http.StatusForbidden
			}
			if rec.Code != want {
				t.Fatalf("回應狀態 = %d，預期 %d；本文：%s", rec.Code, want, rec.Body)
			}
			if tc.wantForbidden {
				var response struct {
					Code string `json:"code"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil || response.Code != "csrf_rejected" {
					t.Fatalf("預期 csrf_rejected，得到 %s（%v）", rec.Body, err)
				}
			}
		})
	}
}
