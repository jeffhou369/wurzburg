package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jeffhou369/wurzburg/backend/internal/config"
)

func TestDeploymentDefaultsInitializeCampusSettings(t *testing.T) {
	srv := New(&config.Config{
		AppEnv:     "test",
		CampusName: "Example Campus",
		Timezone:   "America/New_York",
	}, nil, nil)

	for key, want := range map[string]string{
		"campus_name": "Example Campus",
		"timezone":    "America/New_York",
	} {
		got, err := srv.Settings.Get(context.Background(), key)
		if err != nil {
			t.Fatalf("讀取 %s 失敗：%v", key, err)
		}
		if got != want {
			t.Errorf("%s = %q，預期 %q", key, got, want)
		}
	}
}

func TestHealthReadinessDegradedWhenDBUnconfiguredAndSingleRoute(t *testing.T) {
	srv := New(&config.Config{
		AppEnv:     "test",
		CampusName: "新竹測試園區",
	}, nil, nil)

	// 1. /healthz 維持 200 Liveness
	recLive := httptest.NewRecorder()
	srv.Router().ServeHTTP(recLive, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if recLive.Code != http.StatusOK || recLive.Body.String() != `{"status":"ok"}` {
		t.Fatalf("/healthz 回應不符: code=%d body=%s", recLive.Code, recLive.Body.String())
	}

	// 2. /api/v1/health 在無 DB 時應回 503 degraded
	recReady := httptest.NewRecorder()
	srv.Router().ServeHTTP(recReady, httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
	if recReady.Code != http.StatusServiceUnavailable {
		t.Fatalf("/api/v1/health 未設定資料庫應回 503，實際 %d", recReady.Code)
	}
	var resp HealthResponse
	if err := json.NewDecoder(recReady.Body).Decode(&resp); err != nil {
		t.Fatalf("解析回應失敗: %v", err)
	}
	if resp.Status != "degraded" || resp.Database != "unconfigured" || resp.Campus != "新竹測試園區" {
		t.Fatalf("Readiness 回應內容不符: %+v", resp)
	}

	// 3. 確認 /api/v1/health 只註冊單一處（無重複掛載）
	healthCount := 0
	routes := srv.Router().(chi.Routes)
	_ = chi.Walk(routes, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if method == http.MethodGet && route == "/api/v1/health" {
			healthCount++
		}
		return nil
	})
	if healthCount != 1 {
		t.Fatalf("/api/v1/health 應只註冊 1 次，實際註冊 %d 次", healthCount)
	}
}
