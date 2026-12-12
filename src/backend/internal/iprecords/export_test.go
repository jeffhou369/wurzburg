package iprecords

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/xuri/excelize/v2"

	"github.com/jeffhou369/wurzburg/backend/internal/auth"
	"github.com/jeffhou369/wurzburg/backend/internal/clock"
	"github.com/jeffhou369/wurzburg/backend/internal/settings"
)

var exportTestNow = time.Date(2026, 11, 12, 8, 30, 0, 0, time.UTC)

// 測試替身只在 database/sql 邊界提供列並檢查查詢；路由、過濾組裝、掃描與 XLSX 都走正式程式。
type exportTestQuery func(string, []driver.NamedValue) (driver.Rows, error)

type exportTestDB struct{ query exportTestQuery }

func (d exportTestDB) Connect(context.Context) (driver.Conn, error) { return d, nil }
func (d exportTestDB) Driver() driver.Driver                        { return d }
func (d exportTestDB) Open(string) (driver.Conn, error)             { return d, nil }
func (d exportTestDB) Close() error                                 { return nil }
func (d exportTestDB) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("不預期的預備陳述式")
}

func (d exportTestDB) Begin() (driver.Tx, error) { return nil, errors.New("不預期的交易") }

func (d exportTestDB) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	return d.query(query, args)
}

type exportTestRows struct {
	rows [][]driver.Value
	end  error
}

func (*exportTestRows) Columns() []string {
	return []string{"id", "ip", "mac", "subnet_id", "cidr", "vendor", "device_type", "hostname", "owner_id", "owner", "display_name", "mail", "notes", "expires", "first_seen", "last_seen", "sight_cnt", "has_conf", "switch_names", "if_names"}
}

func (*exportTestRows) Close() error { return nil }
func (r *exportTestRows) Next(dest []driver.Value) error {
	if len(r.rows) > 0 {
		copy(dest, r.rows[0])
		r.rows = r.rows[1:]
		return nil
	}
	if r.end != nil {
		return r.end
	}
	return io.EOF
}

func newExportTestHandler(t *testing.T, query exportTestQuery) *Handler {
	t.Helper()
	db := sql.OpenDB(exportTestDB{query: query})
	t.Cleanup(func() { _ = db.Close() })
	clk := clock.NewTestClock(exportTestNow)
	store := settings.NewStoreWithDefaults(nil, nil, clk, map[string]string{"timezone": "Pacific/Honolulu"})
	return NewHandler(db, clk, store, nil)
}

func exportTestRoute(h *Handler) http.Handler {
	r := chi.NewRouter()
	r.Route("/api/v1", h.RegisterRoutes)
	return r
}

func exportTestRequest(query string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/api/v1/ip-records/export"+query, nil)
	return r.WithContext(auth.WithUser(r.Context(), &auth.User{ID: 41, Username: "same-name", Role: "user"}))
}

func exportTestData() [][]driver.Value {
	return [][]driver.Value{
		{int64(9), "192.0.2.9", "02:00:00:00:00:09", int64(4), "192.0.2.0/24", "=", "+", "-", int64(41), "same-name", "測試帳號", "shared@example.invalid", "\t測試備註", time.Date(2026, 11, 13, 9, 15, 0, 0, time.UTC), exportTestNow, exportTestNow, int64(2), true, "@, sw-2", "Gi1, Gi2"},
		{int64(2), "192.0.2.2", "02:00:00:00:00:02", int64(4), "192.0.2.0/24", "測試廠商", "00017", "00123", int64(41), "same-name", "測試帳號", "shared@example.invalid", "\r測試備註", time.Date(2026, 11, 11, 8, 0, 0, 0, time.UTC), exportTestNow, exportTestNow.Add(-time.Hour), int64(0), false, "", ""},
	}
}

func TestExcelExportWorkbook(t *testing.T) {
	headers := []string{"狀態", "IP 位址", "MAC 位址", "廠商", "裝置類型", "主機名稱", "網段", "交換器", "介面", "擁有者", "擁有者信箱", "備註", "到期日", "最後見到"}
	for _, tc := range []struct {
		name      string
		query     string
		sqlSuffix string
		args      []any
		data      [][]driver.Value
		want      [][]string
	}{
		{
			name:  "依登入帳號與其他條件篩選，排序且不受分頁影響",
			query: "?owner_me=true&pending_confirmation=true&subnet_id=4&search=%25_&sort_by=last_seen_at&sort_dir=DESC&page=2&page_size=1",
			sqlSuffix: ` WHERE (r.ip_address LIKE ? OR r.mac_address LIKE ? OR r.owner_mail LIKE ? OR r.hostname LIKE ? OR r.notes LIKE ? OR u.username LIKE ? OR u.display_name LIKE ?)` +
				` AND r.subnet_id = ? AND r.owner_user_id IS NOT NULL AND r.expires_at IS NOT NULL AND r.expires_at < ? AND r.owner_user_id = ? ORDER BY r.last_seen_at DESC`,
			args: []any{"%%_%", "%%_%", "%%_%", "%%_%", "%%_%", "%%_%", "%%_%", int64(4), time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC), int64(41)},
			data: exportTestData(),
			want: [][]string{
				headers,
				{"在線 · 即將到期 · 衝突", "192.0.2.9", "02:00:00:00:00:09", "'=", "'+", "'-", "192.0.2.0/24", "'@, sw-2", "Gi1, Gi2", "same-name", "shared@example.invalid", "'\t測試備註", "2026-11-12 23:15 Pacific/Honolulu", "2026-11-11 22:30 Pacific/Honolulu"},
				{"離線 · 已到期", "192.0.2.2", "02:00:00:00:00:02", "測試廠商", "00017", "00123", "192.0.2.0/24", "", "", "same-name", "shared@example.invalid", "'\r測試備註", "2026-11-10 22:00 Pacific/Honolulu", "2026-11-11 21:30 Pacific/Honolulu"},
			},
		},
		{
			name:      "零筆仍保留完整檔頭",
			query:     "?switch_id=8&presence=offline&registration=unregistered&has_conflict=true&sort_by=expires_at&sort_dir=asc",
			sqlSuffix: ` WHERE EXISTS (SELECT 1 FROM arp_sightings s WHERE s.ip_record_id = r.id AND s.switch_id = ?) AND r.presence = ? AND r.owner_user_id IS NULL AND EXISTS (SELECT 1 FROM ip_conflicts c WHERE c.ip_record_id = r.id AND c.status IN ('open', 'in_progress')) ORDER BY r.expires_at ASC`,
			args:      []any{int64(8), "offline"},
			want:      [][]string{headers},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmp := useExportTestTemp(t)
			queries := 0
			h := newExportTestHandler(t, func(query string, args []driver.NamedValue) (driver.Rows, error) {
				queries++
				if query != ipRecordSelectSQL+tc.sqlSuffix {
					t.Fatalf("匯出 SQL 不符（不應查總數或分頁）：%s", query)
				}
				values := make([]any, len(args))
				for i, arg := range args {
					values[i] = arg.Value
				}
				// 到期界線是在園區時區計算，轉成 UTC 後比較同一時間點。
				for i, value := range values {
					if at, ok := value.(time.Time); ok {
						values[i] = at.UTC()
					}
				}
				if !reflect.DeepEqual(values, tc.args) {
					t.Fatalf("查詢參數 = %#v，預期 %#v", values, tc.args)
				}
				return &exportTestRows{rows: tc.data}, nil
			})
			rec := httptest.NewRecorder()
			exportTestRoute(h).ServeHTTP(rec, exportTestRequest(tc.query))
			if rec.Code != http.StatusOK || queries != 1 {
				t.Fatalf("預期一次查詢與 HTTP 200，實際 %d 次查詢、HTTP %d：%s", queries, rec.Code, rec.Body)
			}
			if got := rec.Header().Get("Content-Type"); got != "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet" {
				t.Errorf("Content-Type = %q", got)
			}
			if got := rec.Header().Get("Content-Disposition"); got != `attachment; filename="wurzburg-ips-20261111-223000.xlsx"` {
				t.Errorf("Content-Disposition = %q", got)
			}
			if got := rec.Header().Get("Content-Length"); got != strconv.Itoa(rec.Body.Len()) {
				t.Errorf("Content-Length = %q，實際為 %d", got, rec.Body.Len())
			}
			assertExportTestTempClean(t, tmp)

			xf, err := excelize.OpenReader(bytes.NewReader(rec.Body.Bytes()))
			if err != nil {
				t.Fatalf("開啟 XLSX 失敗：%v", err)
			}
			defer func() { _ = xf.Close() }()
			const sheet = "IP管理表"
			if got := xf.GetSheetList(); !reflect.DeepEqual(got, []string{sheet}) {
				t.Fatalf("工作表名稱 = %v", got)
			}
			got, err := xf.GetRows(sheet)
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("工作表：%q，預期 %q；錯誤：%v", got, tc.want, err)
			}
			for r, row := range tc.want {
				for c, value := range row {
					if value == "" {
						continue
					}
					cell, err := excelize.CoordinatesToCellName(c+1, r+1)
					if err != nil {
						t.Fatal(err)
					}
					typ, err := xf.GetCellType(sheet, cell)
					if err != nil || (typ != excelize.CellTypeInlineString && typ != excelize.CellTypeSharedString) {
						t.Errorf("%s 不是文字儲存格，型別 %v，錯誤 %v", cell, typ, err)
					}
					if formula, err := xf.GetCellFormula(sheet, cell); err != nil || formula != "" {
						t.Errorf("%s 不應含公式，實際 %q、錯誤 %v", cell, formula, err)
					}
				}
			}
		})
	}
}

func TestExcelExportErrorsBeforeDownload(t *testing.T) {
	internalErr := errors.New("內部錯誤：/private/example/不得出現在回應")
	for _, tc := range []struct {
		name  string
		query exportTestQuery
		code  string
	}{
		{"資料列掃描失敗", func(string, []driver.NamedValue) (driver.Rows, error) {
			rows := exportTestData()
			rows[1][0] = internalErr.Error()
			return &exportTestRows{rows: rows}, nil
		}, "db_error"},
		{"迭代到一半失敗", func(string, []driver.NamedValue) (driver.Rows, error) {
			return &exportTestRows{rows: exportTestData()[:1], end: internalErr}, nil
		}, "db_error"},
		{"暫存位置無法使用", nil, "export_error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmp := useExportTestTemp(t)
			query := tc.query
			if query == nil {
				t.Setenv("TMPDIR", filepath.Join(tmp, "not-present"))
				query = func(string, []driver.NamedValue) (driver.Rows, error) {
					t.Fatal("暫存位置不可用時不應查詢 DB")
					return nil, nil
				}
			}
			rec := httptest.NewRecorder()
			exportTestRoute(newExportTestHandler(t, query)).ServeHTTP(rec, exportTestRequest(""))
			var body struct{ Code string }
			if rec.Code != http.StatusInternalServerError || json.Unmarshal(rec.Body.Bytes(), &body) != nil || body.Code != tc.code {
				t.Fatalf("回應應為 HTTP 500/%s，實際為 %d %s", tc.code, rec.Code, rec.Body)
			}
			if rec.Header().Get("Content-Type") != "application/json; charset=utf-8" || rec.Header().Get("Content-Disposition") != "" || strings.Contains(rec.Body.String(), "/private/") {
				t.Errorf("錯誤回應不應含下載標頭或內部路徑：%v %s", rec.Header(), rec.Body)
			}
			assertExportTestTempClean(t, tmp)
		})
	}
}

func TestExcelExportWorkbookWriteFailure(t *testing.T) {
	h := newExportTestHandler(t, func(string, []driver.NamedValue) (driver.Rows, error) {
		return &exportTestRows{rows: exportTestData()[:1]}, nil
	})
	dir := t.TempDir()
	dst, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dst.Close() }()
	ctx := context.Background()
	q := h.newRecordQuery(ctx, FilterParams{}, 41)
	if err := h.writeExportWorkbook(ctx, dst, dir, q); err == nil {
		t.Fatal("ZIP 寫入唯讀目的地時應回傳錯誤")
	}
	assertExportTestTempClean(t, dir)
}

func TestExcelExportRequiresAuthentication(t *testing.T) {
	h := newExportTestHandler(t, func(string, []driver.NamedValue) (driver.Rows, error) {
		t.Fatal("未驗證身分的請求不應查詢 DB")
		return nil, nil
	})
	rec := httptest.NewRecorder()
	exportTestRoute(h).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/ip-records/export", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("預期 HTTP 401，實際為 %d", rec.Code)
	}
}

type interruptedExportResponse struct {
	*httptest.ResponseRecorder
	cancel context.CancelFunc
	writes int
}

func (w *interruptedExportResponse) Write(p []byte) (int, error) {
	w.writes++
	if w.writes == 1 && len(p) >= 2 {
		_, _ = w.ResponseRecorder.Write(p[:2])
		w.cancel()
		return 2, io.ErrClosedPipe
	}
	return w.ResponseRecorder.Write(p)
}

func TestExcelExportInterruptedDownload(t *testing.T) {
	tmp := useExportTestTemp(t)
	h := newExportTestHandler(t, func(string, []driver.NamedValue) (driver.Rows, error) {
		return &exportTestRows{}, nil
	})
	r := exportTestRequest("")
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	w := &interruptedExportResponse{ResponseRecorder: httptest.NewRecorder(), cancel: cancel}
	exportTestRoute(h).ServeHTTP(w, r.WithContext(ctx))
	if w.Code != http.StatusOK || w.writes != 1 || w.Body.String() != "PK" {
		t.Fatalf("下載中斷後不應附加 JSON；實際：HTTP %d、寫入 %d 次、本文 %q", w.Code, w.writes, w.Body)
	}
	assertExportTestTempClean(t, tmp)
}

type pausedExportResponse struct {
	*httptest.ResponseRecorder
	beforeWrite func() error
}

func (w *pausedExportResponse) Write(p []byte) (int, error) {
	if w.beforeWrite != nil {
		err := w.beforeWrite()
		w.beforeWrite = nil
		if err != nil {
			return 0, err
		}
	}
	return w.ResponseRecorder.Write(p)
}

func TestExcelExportConcurrentDownloads(t *testing.T) {
	tmp := useExportTestTemp(t)
	data := exportTestData()
	data[0][12] = "第一個帳號的備註"
	data[1][8], data[1][12] = int64(42), "第二個帳號的備註"
	route := exportTestRoute(newExportTestHandler(t, func(query string, args []driver.NamedValue) (driver.Rows, error) {
		if query == ipRecordSelectSQL+` WHERE r.owner_user_id = ? ORDER BY INET_ATON(r.ip_address) ASC` && len(args) == 1 {
			switch args[0].Value {
			case int64(41):
				return &exportTestRows{rows: data[:1]}, nil
			case int64(42):
				return &exportTestRows{rows: data[1:]}, nil
			}
		}
		return nil, errors.New("未依登入帳號篩選")
	}))

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	started, resume := make(chan struct{}), make(chan struct{})
	first := &pausedExportResponse{
		ResponseRecorder: httptest.NewRecorder(),
		beforeWrite: func() error {
			close(started)
			select {
			case <-resume:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
	}
	serve := func(w http.ResponseWriter, id int64) <-chan struct{} {
		done := make(chan struct{})
		req := httptest.NewRequest(http.MethodGet, "/api/v1/ip-records/export?owner_me=true", nil)
		req = req.WithContext(auth.WithUser(ctx, &auth.User{ID: id, Username: "same-name", Role: "user"}))
		go func() {
			defer close(done)
			route.ServeHTTP(w, req)
		}()
		return done
	}
	await := func(done <-chan struct{}, stage string) {
		t.Helper()
		select {
		case <-done:
		case <-ctx.Done():
			t.Fatalf("%s逾時：%v", stage, ctx.Err())
		}
	}

	firstDone := serve(first, 41)
	await(started, "等待第一個下載開始寫入")
	second := httptest.NewRecorder()
	await(serve(second, 42), "第一個下載暫停時等待第二個下載完成")
	close(resume)
	await(firstDone, "等待第一個下載完成")
	assertExportTestTempClean(t, tmp)

	for _, tc := range []struct {
		rec   *httptest.ResponseRecorder
		ip    string
		notes string
	}{
		{first.ResponseRecorder, "192.0.2.9", "第一個帳號的備註"},
		{second, "192.0.2.2", "第二個帳號的備註"},
	} {
		if tc.rec.Code != http.StatusOK || tc.rec.Header().Get("Content-Length") != strconv.Itoa(tc.rec.Body.Len()) {
			t.Fatalf("%s 的下載未完整成功：HTTP %d、Content-Length %q、本文 %d 位元組", tc.ip, tc.rec.Code, tc.rec.Header().Get("Content-Length"), tc.rec.Body.Len())
		}
		xf, err := excelize.OpenReader(bytes.NewReader(tc.rec.Body.Bytes()))
		if err != nil {
			t.Fatalf("開啟 %s 的 XLSX 失敗：%v", tc.ip, err)
		}
		rows, err := xf.GetRows(exportSheetName)
		_ = xf.Close()
		if err != nil || len(rows) != 2 || len(rows[1]) != 14 || rows[1][1] != tc.ip || rows[1][11] != tc.notes {
			t.Fatalf("%s 的 XLSX 應僅含自己的紀錄與備註，實際 %q；錯誤：%v", tc.ip, rows, err)
		}
	}
}

func useExportTestTemp(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	return dir
}

func assertExportTestTempClean(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("未清空匯出暫存：%v，錯誤 %v", entries, err)
	}
}
