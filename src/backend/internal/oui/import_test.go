package oui

import (
	"bytes"
	"database/sql/driver"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jeffhou369/wurzburg/backend/internal/audit"
	"github.com/jeffhou369/wurzburg/backend/internal/auth"
)

func TestOUIUploadFailureKeepsDictionaryAndStatusConsistent(t *testing.T) {
	for _, phase := range []string{"invalid", "insert", "recompute"} {
		t.Run(phase, func(t *testing.T) {
			injected := errors.New("注入的寫入錯誤")
			begins, inserts, versions, commits, rollbacks, audits := 0, 0, 0, 0, 0, 0
			d := &ouiDBStub{
				begin: func(driver.TxOptions) error { begins++; return nil },
				query: func(query string, _ []driver.NamedValue) (driver.Rows, error) {
					if strings.Contains(query, "MAX(id)") {
						return &ouiTestRows{columns: []string{"max_id"}, rows: [][]driver.Value{{int64(1)}}}, nil
					}
					if strings.HasPrefix(query, "SELECT id, mac_address") {
						return &ouiTestRows{columns: []string{"id", "mac_address"}, rows: [][]driver.Value{{int64(1), "aa:bb:cc:00:00:00"}}}, nil
					}
					return nil, errors.New("不應查詢匯入成功回應")
				},
				exec: func(query string, args []driver.NamedValue) error {
					switch {
					case query == "DELETE FROM oui_entries":
						return nil
					case strings.HasPrefix(query, "INSERT INTO oui_entries"):
						inserts++
						want := 4
						if inserts == 1 {
							want = entryBatchSize * 4
						}
						if len(args) != want || strings.Count(query, "?") != want || !strings.Contains(query, "ON DUPLICATE KEY UPDATE") {
							return fmt.Errorf("第 %d 批參數數量或語句錯誤", inserts)
						}
						if inserts == 2 && phase == "insert" {
							return injected
						}
					case strings.HasPrefix(query, "INSERT INTO oui_imports"):
						versions++
						if args[3].Value != int64(entryBatchSize+1) {
							return errors.New("自訂格式的匯入筆數應計入重複資料列")
						}
					case strings.HasPrefix(query, "UPDATE"):
						if commits != 1 || args[2].Value != "最後一列" {
							return errors.New("應以已提交的新字典重算")
						}
						return injected
					case strings.HasPrefix(query, "INSERT INTO audit_logs"):
						audits++
					}
					return nil
				},
				commit:   func() error { commits++; return nil },
				rollback: func() error { rollbacks++; return nil },
			}
			s, ctx := ouiTestService(t, d)
			s.audit = audit.NewLogger(s.db, s.clock)
			var body bytes.Buffer
			form := multipart.NewWriter(&body)
			file, err := form.CreateFormFile("file", "custom.csv")
			if err != nil {
				t.Fatal(err)
			}
			payload := strings.Repeat("AABBCC,前面的列\n", entryBatchSize) + "AABBCC,最後一列\n"
			if phase == "invalid" {
				payload += "private-invalid-row,AABBCC\n"
			}
			if _, err := fmt.Fprint(file, payload); err != nil {
				t.Fatal(err)
			}
			if err := form.Close(); err != nil {
				t.Fatal(err)
			}
			ctx = auth.WithUser(ctx, &auth.User{Username: "admin", Role: "admin"})
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/settings/oui", &body)
			req.Header.Set("Content-Type", form.FormDataContentType())
			res := httptest.NewRecorder()
			s.handleUpload(res, req)
			wantStatus, wantVendor := http.StatusInternalServerError, "新廠商"
			wantBegins, wantInserts, wantVersions, wantCommits, wantRollbacks := 1, 2, 0, 0, 1
			switch phase {
			case "invalid":
				wantStatus = http.StatusUnprocessableEntity
				wantBegins, wantInserts, wantRollbacks = 0, 0, 0
			case "recompute":
				wantBegins, wantVersions, wantCommits = 2, 1, 1
				wantVendor = "最後一列"
				if !strings.Contains(res.Body.String(), "請重新上傳同一份檔案重試") {
					t.Errorf("重算失敗應說明恢復方式：%s", res.Body.String())
				}
			}
			if res.Code != wantStatus || strings.Contains(res.Body.String(), "private-invalid-row") {
				t.Errorf("不符預期的失敗回應：%d %s", res.Code, res.Body.String())
			}
			if got := s.Lookup("aa:bb:cc:00:00:00"); got != wantVendor {
				t.Errorf("查詢廠商 %q，預期 %q", got, wantVendor)
			}
			if begins != wantBegins || inserts != wantInserts || versions != wantVersions || commits != wantCommits || rollbacks != wantRollbacks || audits != 0 {
				t.Errorf("不符預期的作業順序：啟動 %d 筆、寫前綴 %d 批、寫版本 %d 筆、提交 %d 筆、回滾 %d 筆、成功稽核 %d 筆",
					begins, inserts, versions, commits, rollbacks, audits)
			}
		})
	}
}
