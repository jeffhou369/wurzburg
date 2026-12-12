package server

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jeffhou369/wurzburg/backend/internal/config"
)

func TestAPIRequestBodyLimits(t *testing.T) {
	for _, route := range []struct {
		path  string
		limit int64
	}{
		{path: "/settings/oui-other", limit: 1 << 20},
		{path: "/settings/oui", limit: 32 << 20},
	} {
		for _, tc := range []struct {
			name    string
			size    int64
			chunked bool
			status  int
			read    bool
		}{
			{name: "已知長度恰好到上限", size: route.limit, status: http.StatusNoContent, read: true},
			{name: "已知長度超過上限", size: route.limit + 1, status: http.StatusRequestEntityTooLarge},
			{name: "未知長度恰好到上限", size: route.limit, chunked: true, status: http.StatusNoContent, read: true},
			{name: "未知長度超過上限", size: route.limit + 1, chunked: true, status: http.StatusRequestEntityTooLarge, read: true},
		} {
			t.Run(route.path+"/"+tc.name, func(t *testing.T) {
				srv := New(&config.Config{}, nil, nil)
				read := false
				srv.apiRouter.Post(route.path, func(w http.ResponseWriter, r *http.Request) {
					read = true
					n, err := io.Copy(io.Discard, r.Body)
					if n != route.limit {
						t.Fatalf("讀取 %d 位元組，預期 %d", n, route.limit)
					}
					if tc.size > route.limit {
						var limitErr *http.MaxBytesError
						if !errors.As(err, &limitErr) || limitErr.Limit != route.limit {
							t.Fatalf("預期 MaxBytesReader 回報上限 %d，得到 %v", route.limit, err)
						}
						w.WriteHeader(http.StatusRequestEntityTooLarge)
						return
					}
					if err != nil {
						t.Fatalf("讀取上限內請求失敗：%v", err)
					}
					w.WriteHeader(http.StatusNoContent)
				})

				req := httptest.NewRequest(http.MethodPost, "/api/v1"+route.path, io.LimitReader(bodyTestReader{}, tc.size))
				req.Header.Set("X-Requested-With", "XMLHttpRequest")
				if tc.chunked {
					req.ContentLength = -1
					req.TransferEncoding = []string{"chunked"}
				} else {
					req.ContentLength = tc.size
				}
				rec := httptest.NewRecorder()
				srv.Router().ServeHTTP(rec, req)
				if rec.Code != tc.status || read != tc.read {
					t.Errorf("回應 = %d，是否進入處理器 = %t；預期 %d、%t", rec.Code, read, tc.status, tc.read)
				}
			})
		}
	}
}

type bodyTestReader struct{}

func (bodyTestReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}
