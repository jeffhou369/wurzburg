package requestmeta

import (
	"context"
	"net/http"
)

type httpsKey struct{}

// WithHTTPS 記錄伺服器中介層已依直接連線判定的 HTTPS 狀態。
func WithHTTPS(r *http.Request, https bool) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), httpsKey{}, https))
}

// IsHTTPS 讀取中介層的判定。未經中介層時只認定直接 TLS，不讀取任何轉送標頭。
func IsHTTPS(r *http.Request) bool {
	if https, ok := r.Context().Value(httpsKey{}).(bool); ok {
		return https
	}
	return r.TLS != nil
}
