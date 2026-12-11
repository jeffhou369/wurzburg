package server

import (
	"context"
	"encoding/json"
	"net/http"
	"time"
)

// HealthResponse 定義健康檢查端點之回應資料結構。
type HealthResponse struct {
	Status    string    `json:"status"`
	Timestamp time.Time `json:"timestamp"`
	Database  string    `json:"database"`
	Campus    string    `json:"campus"`
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"status":"ok"}`))
}

func (s *Server) handleDetailedHealth(w http.ResponseWriter, r *http.Request) {
	dbStatus := "connected"
	status := "ok"
	httpCode := http.StatusOK
	campus := s.cfg.CampusName

	if s.db != nil {
		// Ping 與讀取園區名稱共用同一段探測期限。
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()

		if err := s.db.PingContext(ctx); err != nil {
			dbStatus = "disconnected"
			status = "degraded"
			httpCode = http.StatusServiceUnavailable
		} else if s.Settings != nil {
			if name, err := s.Settings.Get(ctx, "campus_name"); err == nil && name != "" {
				campus = name
			}
		}
	} else {
		dbStatus = "unconfigured"
		status = "degraded"
		httpCode = http.StatusServiceUnavailable
	}

	resp := HealthResponse{
		Status:    status,
		Timestamp: s.clock.Now(),
		Database:  dbStatus,
		Campus:    campus,
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(httpCode)
	_ = json.NewEncoder(w).Encode(resp)
}
