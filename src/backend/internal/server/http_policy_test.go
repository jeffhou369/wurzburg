package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jeffhou369/wurzburg/backend/internal/accounts"
	"github.com/jeffhou369/wurzburg/backend/internal/config"
)

func TestRouterHTTPResponsePolicy(t *testing.T) {
	srv := New(&config.Config{AppEnv: "production"}, nil, nil)
	srv.Mount(accounts.NewHandler(nil, nil, srv.Sessions, srv.Settings, srv.Audit, nil))
	handler := srv.Router()

	const (
		jsonType = "application/json; charset=utf-8"
		htmlType = "text/html; charset=utf-8"
	)
	for _, tc := range []struct {
		method    string
		path      string
		csrf      bool
		status    int
		mediaType string
		cache     string
		errorCode string
	}{
		{http.MethodGet, "/healthz", false, http.StatusOK, jsonType, "no-store", ""},
		{http.MethodGet, "/api/v1/health", false, http.StatusOK, jsonType, "no-store", ""},
		{http.MethodGet, "/api/v1/auth/me", false, http.StatusUnauthorized, jsonType, "no-store", "unauthorized"},
		{http.MethodPost, "/api/v1/auth/login/local", false, http.StatusForbidden, jsonType, "no-store", "csrf_rejected"},
		{http.MethodPost, "/api/v1/auth/login/local", true, http.StatusBadRequest, jsonType, "no-store", "bad_request"},
		{http.MethodGet, "/api/v1", false, http.StatusNotFound, jsonType, "no-store", "not_found"},
		{http.MethodGet, "/api/v1/", false, http.StatusNotFound, jsonType, "no-store", "not_found"},
		{http.MethodGet, "/api/v1/missing/path", false, http.StatusNotFound, jsonType, "no-store", "not_found"},
		{http.MethodPost, "/api/v1/missing/path", false, http.StatusNotFound, jsonType, "no-store", "not_found"},
		{http.MethodGet, "/api/v1%2Fmissing", false, http.StatusNotFound, jsonType, "no-store", "not_found"},
		{http.MethodGet, "/api/v10/missing", false, http.StatusOK, htmlType, "no-cache", ""},
		{http.MethodGet, "/", false, http.StatusOK, htmlType, "no-cache", ""},
		{http.MethodGet, "/index.html", false, http.StatusOK, htmlType, "no-cache", ""},
		{http.MethodGet, "/some/angular/route", false, http.StatusOK, htmlType, "no-cache", ""},
	} {
		name := tc.method + " " + tc.path
		if tc.csrf {
			name += "（含防偽標頭）"
		}
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{}`))
			if tc.csrf {
				req.Header.Set("X-Requested-With", "XMLHttpRequest")
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			res := rec.Result()
			defer func() { _ = res.Body.Close() }()

			if res.StatusCode != tc.status {
				t.Fatalf("狀態碼 = %d，預期 %d；回應：%s", res.StatusCode, tc.status, rec.Body)
			}
			for header, want := range map[string]string{
				"Content-Type":           tc.mediaType,
				"Cache-Control":          tc.cache,
				"X-Content-Type-Options": "nosniff",
				"X-Frame-Options":        "DENY",
				"Referrer-Policy":        "strict-origin-when-cross-origin",
			} {
				if got := res.Header.Get(header); got != want {
					t.Errorf("%s = %q，預期 %q", header, got, want)
				}
			}
			if tc.mediaType == jsonType {
				var body struct {
					Status  string `json:"status"`
					Code    string `json:"code"`
					Message string `json:"message"`
				}
				if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
					t.Fatalf("無法解析 JSON 回應：%v", err)
				}
				if tc.errorCode != "" {
					if body.Code != tc.errorCode || body.Message == "" {
						t.Errorf("預期標準 JSON 錯誤 %q，實際回應：%+v", tc.errorCode, body)
					}
				} else if body.Status != "ok" {
					t.Errorf("健康檢查 status = %q，預期 ok", body.Status)
				}
			}
		})
	}
}
