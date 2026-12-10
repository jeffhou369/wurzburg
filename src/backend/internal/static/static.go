package static

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"strings"
	"time"
)

// DistFS 內嵌前端打包輸出的靜態檔案。
//
//go:embed all:dist
var DistFS embed.FS

// Angular 的 application builder 用連字號接 8 碼大寫 Base32 指紋，不採用十六進位或版本號。
var fingerprintedAsset = regexp.MustCompile(`^.+-[A-Z2-7]{8}\.(js|mjs|css|woff2?|ttf|otf|eot|svg|png|jpe?g|gif|webp|avif)$`)

// SPAHandler 建立適用於 Angular Single Page Application 的 HTTP 處理器。
func SPAHandler() http.Handler {
	dist, err := fs.Sub(DistFS, "dist")
	if err != nil {
		return spaHandler(nil)
	}
	return spaHandler(dist)
}

func spaHandler(dist fs.FS) http.Handler {
	index := []byte(fallbackHTML)
	var files http.Handler
	if dist != nil {
		if data, err := fs.ReadFile(dist, "index.html"); err == nil {
			index = data
			files = http.FileServerFS(dist)
		}
	}
	etag := fmt.Sprintf(`"%x"`, sha256.Sum256(index))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if files != nil && name != "" && name != "index.html" {
			if info, err := fs.Stat(dist, name); err == nil && info.Mode().IsRegular() {
				if fingerprintedAsset.MatchString(path.Base(name)) {
					w = immutableAssetWriter{w}
				}
				files.ServeHTTP(w, r)
				return
			}
		}

		// 根路徑、直接開啟 index.html 與前端深層路由使用同一份 HTML 與內容驗證碼。
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("ETag", etag)
		http.ServeContent(w, r, "index.html", time.Time{}, bytes.NewReader(index))
	})
}

// 只有成功傳送或重驗靜態檔時才設定長效快取；例如無效 Range 不能沿用。
type immutableAssetWriter struct {
	http.ResponseWriter
}

func (w immutableAssetWriter) WriteHeader(status int) {
	switch status {
	case http.StatusOK, http.StatusPartialContent, http.StatusNotModified:
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	w.ResponseWriter.WriteHeader(status)
}

// 尚未打包前端時，保留後端獨立開發使用的基本骨架。
const fallbackHTML = `<!DOCTYPE html>
<html lang="zh-Hant">
<head>
  <meta charset="utf-8">
  <title>Würzburg IP 管理系統</title>
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <style>
    body { font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif; background: #ffffff; color: #0f172a; padding: 2rem; }
    .card { border: 1px solid #e2e8f0; border-radius: 12px; padding: 1.5rem; max-width: 600px; box-shadow: 0 1px 3px rgba(15,23,42,0.05); }
    .badge { display: inline-block; background: #f0fdf4; color: #15803d; border: 1px solid #bbf7d0; border-radius: 9999px; padding: 2px 10px; font-size: 0.875rem; }
  </style>
</head>
<body>
  <div class="card">
    <h2>Würzburg IP 管理系統</h2>
    <p><span class="badge">● 系統正常運作中</span></p>
    <p>前端骨架與後端核心已成功連通。請造訪 <a href="/api/v1/health">/api/v1/health</a> 檢視後端健康狀態。</p>
  </div>
</body>
</html>`
