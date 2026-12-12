package static

import (
	"mime"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

func TestSPACachePolicyWithBuild(t *testing.T) {
	const (
		index     = "<!DOCTYPE html><title>Angular 測試產物</title>"
		js        = "console.log('wurzburg');"
		css       = "body{}"
		svg       = `<svg xmlns="http://www.w3.org/2000/svg"></svg>`
		immutable = "public, max-age=31536000, immutable"
	)
	handler := spaHandler(fstest.MapFS{
		"index.html":               {Data: []byte(index)},
		"main-P7NQ2Y6L.js":         {Data: []byte(js)},
		"chunk-BXW5TRQM.js":        {Data: []byte(js)},
		"polyfills-Q6Q7K5BC.js":    {Data: []byte(js)},
		"styles-CE6P4DJ2.css":      {Data: []byte(css)},
		"media/logo-MXZQ3Z5Y.svg":  {Data: []byte(svg)},
		"assets/logo.svg":          {Data: []byte(svg)},
		"media/font.woff2":         {Data: []byte("wOF2\x00\x00\x00\x00")},
		"main.js":                  {Data: []byte(js)},
		"main-A1B2C3D4.js":         {Data: []byte(js)},
		"main-p7nq2y6l.js":         {Data: []byte(js)},
		"styles.0123456789ab.css":  {Data: []byte(css)},
		"release-P7NQ2Y6L.html":    {Data: []byte(index)},
		"dir-AZ2BCD5F.js/entry.js": {Data: []byte(js)},
	})

	for _, tc := range []struct {
		path      string
		mediaType string
		cache     string
		body      string
	}{
		{"/", "text/html", "no-cache", index},
		{"/index.html", "text/html", "no-cache", index},
		{"/subnets/192.0.2.0", "text/html", "no-cache", index},
		{"/main-P7NQ2Y6L.js?v=1", "text/javascript application/javascript", immutable, js},
		{"/chunk-BXW5TRQM.js", "text/javascript application/javascript", immutable, js},
		{"/polyfills-Q6Q7K5BC.js", "text/javascript application/javascript", immutable, js},
		{"/styles-CE6P4DJ2.css", "text/css", immutable, css},
		{"/media/logo-MXZQ3Z5Y.svg", "image/svg+xml", immutable, svg},
		{"/assets/logo.svg", "image/svg+xml", "no-cache", svg},
		{"/media/font.woff2", "font/woff2 application/font-woff2 application/octet-stream", "no-cache", "wOF2\x00\x00\x00\x00"},
		{"/main.js", "text/javascript application/javascript", "no-cache", js},
		{"/main-A1B2C3D4.js", "text/javascript application/javascript", "no-cache", js},
		{"/main-p7nq2y6l.js", "text/javascript application/javascript", "no-cache", js},
		{"/styles.0123456789ab.css", "text/css", "no-cache", css},
		{"/release-P7NQ2Y6L.html", "text/html", "no-cache", index},
		{"/chunk-R27ZCGQH.js", "text/html", "no-cache", index},
		{"/dir-AZ2BCD5F.js", "text/html", "no-cache", index},
	} {
		t.Run(tc.path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
			res := rec.Result()
			defer func() { _ = res.Body.Close() }()
			if res.StatusCode != http.StatusOK || rec.Body.String() != tc.body {
				t.Fatalf("預期 200 與內容 %q，實際取得 %d 與 %q", tc.body, res.StatusCode, rec.Body.String())
			}
			contentType := res.Header.Get("Content-Type")
			mediaType, _, err := mime.ParseMediaType(contentType)
			if err != nil || !slices.Contains(strings.Fields(tc.mediaType), mediaType) {
				t.Errorf("Content-Type = %q，預期 %s", contentType, tc.mediaType)
			}
			if got := res.Header.Get("Cache-Control"); got != tc.cache {
				t.Errorf("Cache-Control = %q，預期 %q", got, tc.cache)
			}
		})
	}

	t.Run("指紋檔案的無效 Range 不得長效快取", func(t *testing.T) {
		// 即使 Go 保留檔案錯誤回應的快取標頭，也不能出現 immutable。
		t.Setenv("GODEBUG", "httpservecontentkeepheaders=1")
		req := httptest.NewRequest(http.MethodGet, "/main-P7NQ2Y6L.js", nil)
		req.Header.Set("Range", "bytes=999-")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		res := rec.Result()
		defer func() { _ = res.Body.Close() }()
		if res.StatusCode != http.StatusRequestedRangeNotSatisfiable {
			t.Errorf("狀態碼 = %d，預期 416", res.StatusCode)
		}
		if got := res.Header.Get("Content-Type"); got != "text/plain; charset=utf-8" {
			t.Errorf("錯誤回應 Content-Type = %q，預期純文字", got)
		}
		if got := res.Header.Get("Cache-Control"); got != "no-cache" {
			t.Errorf("錯誤回應 Cache-Control = %q，預期 no-cache", got)
		}
	})
}

func TestSPAHTMLCanBeRevalidated(t *testing.T) {
	for _, tc := range []struct {
		name    string
		handler http.Handler
	}{
		{"內嵌入口", SPAHandler()},
		{"測試建置", spaHandler(fstest.MapFS{"index.html": {Data: []byte("<title>前端產物</title>")}})},
		{"沒有產物的基本骨架", spaHandler(fstest.MapFS{})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first := httptest.NewRecorder()
			tc.handler.ServeHTTP(first, httptest.NewRequest(http.MethodGet, "/", nil))
			res := first.Result()
			defer func() { _ = res.Body.Close() }()
			etag := res.Header.Get("ETag")
			if res.StatusCode != http.StatusOK || etag == "" || res.Header.Get("Cache-Control") != "no-cache" || res.Header.Get("Content-Type") != "text/html; charset=utf-8" {
				t.Fatalf("根路徑未回傳可重驗的 HTML：%d %v", res.StatusCode, res.Header)
			}
			if tc.name == "沒有產物的基本骨架" && !strings.Contains(first.Body.String(), "前端骨架與後端核心已成功連通") {
				t.Fatalf("未回傳既有基本骨架：%s", first.Body)
			}

			for _, path := range []string{"/", "/index.html", "/subnets/123"} {
				req := httptest.NewRequest(http.MethodGet, path, nil)
				req.Header.Set("If-None-Match", etag)
				rec := httptest.NewRecorder()
				tc.handler.ServeHTTP(rec, req)
				res := rec.Result()
				_ = res.Body.Close()
				if res.StatusCode != http.StatusNotModified || res.Header.Get("Cache-Control") != "no-cache" || res.Header.Get("ETag") != etag || rec.Body.Len() != 0 {
					t.Errorf("%s 預期可重驗且不帶本文的 304，實際取得 %d %v，本文長度 %d", path, res.StatusCode, res.Header, rec.Body.Len())
				}
			}
		})
	}
}
