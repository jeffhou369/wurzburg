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
	type healthCase struct {
		status   string
		database string
		withDB   bool
	}
	for _, tc := range []struct {
		method    string
		path      string
		csrf      bool
		status    int
		mediaType string
		cache     string
		errorCode string
		health    *healthCase
	}{
		{http.MethodGet, "/healthz", false, http.StatusOK, jsonType, "no-store", "", &healthCase{status: "ok"}},
		{http.MethodGet, "/api/v1/health", false, http.StatusServiceUnavailable, jsonType, "no-store", "", &healthCase{status: "degraded", database: "unconfigured"}},
		{http.MethodGet, "/api/v1/health", false, http.StatusOK, jsonType, "no-store", "", &healthCase{status: "ok", database: "connected", withDB: true}},
		{http.MethodGet, "/api/v1/auth/me", false, http.StatusUnauthorized, jsonType, "no-store", "unauthorized", nil},
		{http.MethodPost, "/api/v1/auth/login/local", false, http.StatusForbidden, jsonType, "no-store", "csrf_rejected", nil},
		{http.MethodPost, "/api/v1/auth/login/local", true, http.StatusBadRequest, jsonType, "no-store", "bad_request", nil},
		{http.MethodGet, "/api/v1", false, http.StatusNotFound, jsonType, "no-store", "not_found", nil},
		{http.MethodGet, "/api/v1/", false, http.StatusNotFound, jsonType, "no-store", "not_found", nil},
		{http.MethodGet, "/api/v1/missing/path", false, http.StatusNotFound, jsonType, "no-store", "not_found", nil},
		{http.MethodPost, "/api/v1/missing/path", false, http.StatusNotFound, jsonType, "no-store", "not_found", nil},
		{http.MethodGet, "/api/v1%2Fmissing", false, http.StatusNotFound, jsonType, "no-store", "not_found", nil},
		{http.MethodGet, "/api/v10/missing", false, http.StatusOK, htmlType, "no-cache", "", nil},
		{http.MethodGet, "/", false, http.StatusOK, htmlType, "no-cache", "", nil},
		{http.MethodGet, "/index.html", false, http.StatusOK, htmlType, "no-cache", "", nil},
		{http.MethodGet, "/some/angular/route", false, http.StatusOK, htmlType, "no-cache", "", nil},
	} {
		name := tc.method + " " + tc.path
		if tc.csrf {
			name += "（含防偽標頭）"
		}
		withDB := tc.health != nil && tc.health.withDB
		if withDB {
			name += "（資料庫已連線）"
		}
		t.Run(name, func(t *testing.T) {
			requestHandler := handler
			if withDB {
				db := newHealthTestDB(t, &healthTestConn{})
				requestHandler = New(&config.Config{AppEnv: "production"}, db, nil).Router()
			}
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{}`))
			if tc.csrf {
				req.Header.Set("X-Requested-With", "XMLHttpRequest")
			}
			rec := httptest.NewRecorder()
			requestHandler.ServeHTTP(rec, req)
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
					Status   string `json:"status"`
					Database string `json:"database"`
					Code     string `json:"code"`
					Message  string `json:"message"`
				}
				if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
					t.Fatalf("無法解析 JSON 回應：%v", err)
				}
				if tc.errorCode != "" {
					if body.Code != tc.errorCode || body.Message == "" {
						t.Errorf("預期標準 JSON 錯誤 %q，實際回應：%+v", tc.errorCode, body)
					}
				}
				if tc.health != nil {
					if body.Status != tc.health.status {
						t.Errorf("健康檢查 status = %q，預期 %q", body.Status, tc.health.status)
					}
					if body.Database != tc.health.database {
						t.Errorf("健康檢查 database = %q，預期 %q", body.Database, tc.health.database)
					}
				}
			}
		})
	}
}
