// Package oui 提供離線 OUI 廠商查詢與 CSV 匯入。
//
// 內建快照於 2026-12-12 從 IEEE MA-L CSV 離線產生，共 40,677 個前綴。
// 來源網址：https://standards-oui.ieee.org/oui/oui.csv
// 來源 CSV 的 SHA-256：0f3d3eee7c3a4cec2723b7554e10e1955bf3d86c71bc1491fb3bee21e34f622e
// 成品 gzip 的 SHA-256：385ea01881e8cf52abe14e40a2d0a39b71c39c0f07707a7a03ceb14d13ff94cd
package oui

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jeffhou369/wurzburg/backend/internal/audit"
	"github.com/jeffhou369/wurzburg/backend/internal/auth"
	"github.com/jeffhou369/wurzburg/backend/internal/clock"
)

//go:embed oui-snapshot.csv.gz
var embeddedSnapshot []byte

type Entry struct {
	Prefix       string
	PrefixLength int
	VendorName   string
}

// Service 實作本地 OUI 廠商查詢與匯入更新，嚴格保持離線零對外連線。
type Service struct {
	db    *sql.DB
	clock clock.Clock
	audit *audit.Logger

	// 載入、匯入與重算互斥，但不阻塞查詢；等待中的請求可以取消。
	operation chan struct{}
	mu        sync.RWMutex
	byLen     map[int]map[string]string // 36 -> prefix9 -> vendor, 28 -> prefix7 -> vendor, 24 -> prefix6 -> vendor
}

func NewService(db *sql.DB, clk clock.Clock, aud *audit.Logger) *Service {
	if clk == nil {
		clk = clock.NewRealClock()
	}
	return &Service{
		db:        db,
		clock:     clk,
		audit:     aud,
		operation: make(chan struct{}, 1),
		byLen: map[int]map[string]string{
			36: make(map[string]string),
			28: make(map[string]string),
			24: make(map[string]string),
		},
	}
}

func (s *Service) beginOperation(ctx context.Context) error {
	select {
	case s.operation <- struct{}{}:
		if err := ctx.Err(); err != nil {
			s.endOperation()
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Service) endOperation() {
	<-s.operation
}

// EnsureLoaded 若資料庫尚未匯入任何 OUI 資料，自動載入隨產品出貨的快照並建立記憶體索引。
func (s *Service) EnsureLoaded(ctx context.Context) error {
	if err := s.beginOperation(ctx); err != nil {
		return err
	}
	defer s.endOperation()

	if s.db != nil {
		var count int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM oui_imports`).Scan(&count); err != nil {
			return fmt.Errorf("檢查 OUI 匯入紀錄失敗: %w", err)
		}
		if count != 0 {
			return s.reloadFromDB(ctx)
		}
	}

	reader, err := gzip.NewReader(bytes.NewReader(embeddedSnapshot))
	if err != nil {
		return fmt.Errorf("開啟內建 OUI gzip 快照失敗: %w", err)
	}
	defer func() { _ = reader.Close() }()

	entries, err := parseOUI(ctx, reader)
	if err != nil {
		return fmt.Errorf("讀取內建 OUI 快照失敗: %w", err)
	}
	if s.db != nil {
		if err := s.saveEntries(ctx, "2026-12-12-builtin", "oui-snapshot.csv.gz", "system", entries); err != nil {
			return err
		}
	}
	s.replaceCache(entries)
	return nil
}

func (s *Service) reloadFromDB(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT prefix, prefix_length, vendor_name FROM oui_entries`)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()

	var entries []Entry
	for rows.Next() {
		var e Entry
		if err := rows.Scan(&e.Prefix, &e.PrefixLength, &e.VendorName); err != nil {
			return err
		}
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	s.replaceCache(entries)
	return nil
}

func (s *Service) replaceCache(entries []Entry) {
	newMap := map[int]map[string]string{
		36: make(map[string]string),
		28: make(map[string]string),
		24: make(map[string]string),
	}
	for _, e := range entries {
		if m, ok := newMap[e.PrefixLength]; ok {
			m[strings.ToUpper(e.Prefix)] = e.VendorName
		}
	}
	s.mu.Lock()
	s.byLen = newMap
	s.mu.Unlock()
}

// Lookup 查詢 MAC 位址對應的廠商名稱，依 36 -> 28 -> 24 位元長前綴優先比對，查不到一律回傳「未知」。
func (s *Service) Lookup(mac string) string {
	clean := NormalizeHex(mac)
	if len(clean) < 6 {
		return "未知"
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	if len(clean) >= 9 {
		if v, ok := s.byLen[36][clean[:9]]; ok {
			return v
		}
	}
	if len(clean) >= 7 {
		if v, ok := s.byLen[28][clean[:7]]; ok {
			return v
		}
	}
	if v, ok := s.byLen[24][clean[:6]]; ok {
		return v
	}
	return "未知"
}

// NormalizeHex 移除冒號、連字號與點，轉為大寫十六進位。
func NormalizeHex(input string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(input) {
		if (r >= '0' && r <= '9') || (r >= 'A' && r <= 'F') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func (s *Service) RegisterRoutes(api chi.Router) {
	api.With(auth.RequireAdmin).Get("/settings/oui", s.handleGetStatus)
	api.With(auth.RequireAdmin).Post("/settings/oui", s.handleUpload)
}

func (s *Service) handleGetStatus(w http.ResponseWriter, r *http.Request) {
	var version, filename, importedBy string
	var count int
	var importedAt time.Time

	err := s.db.QueryRowContext(
		r.Context(),
		`SELECT version, filename, imported_by, entry_count, imported_at FROM oui_imports ORDER BY id DESC LIMIT 1`,
	).Scan(&version, &filename, &importedBy, &count, &importedAt)

	if errors.Is(err, sql.ErrNoRows) {
		auth.WriteError(w, http.StatusNotFound, "not_found", "尚未載入 OUI 資料")
		return
	}
	if err != nil {
		auth.WriteError(w, http.StatusInternalServerError, "db_error", "查詢 OUI 狀態失敗")
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"version":     version,
		"filename":    filename,
		"imported_by": importedBy,
		"entry_count": count,
		"imported_at": importedAt,
	})
}

func (s *Service) handleUpload(w http.ResponseWriter, r *http.Request) {
	// 比 HTTP 伺服器的 30 秒 WriteTimeout 提早停止資料庫工作，保留回應時間。
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		auth.WriteError(w, http.StatusBadRequest, "bad_request", "無法讀取上傳表單")
		return
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		auth.WriteError(w, http.StatusUnprocessableEntity, "file_missing", "請選擇要上傳的 OUI 資料檔")
		return
	}
	defer func() { _ = file.Close() }()

	entries, err := parseOUI(ctx, file)
	if err != nil {
		if ctx.Err() != nil {
			auth.WriteError(w, http.StatusGatewayTimeout, "oui_upload_timeout", "OUI 匯入未開始，請重新上傳")
		} else {
			auth.WriteError(w, http.StatusUnprocessableEntity, "invalid_oui_format", err.Error())
		}
		return
	}
	if err := s.beginOperation(ctx); err != nil {
		auth.WriteError(w, http.StatusGatewayTimeout, "oui_upload_timeout", "OUI 匯入未開始，請重新上傳")
		return
	}
	defer s.endOperation()

	u := auth.UserFromContext(ctx)
	version := s.clock.Now().Format("2006-01-02T15:04:05Z")
	if err := s.saveEntries(ctx, version, header.Filename, u.Username, entries); err != nil {
		auth.WriteError(w, http.StatusInternalServerError, "db_error", "儲存 OUI 資料失敗")
		return
	}

	// 字典一經提交就切換查詢，即使重算失敗也不能讓此程序繼續使用舊字典。
	s.replaceCache(entries)
	if err := s.recomputeExistingIPVendors(ctx); err != nil {
		auth.WriteError(w, http.StatusInternalServerError, "oui_recompute_failed",
			"OUI 字典已更新，但 IP 廠商名稱未全部重算；已完成的批次會保留，請重新上傳同一份檔案重試")
		return
	}

	if s.audit != nil {
		s.audit.Log(ctx, u.Username, u.Role, r.RemoteAddr, "oui.import", "oui", version,
			fmt.Sprintf("匯入本地 OUI 資料檔 %s（共 %d 筆）", header.Filename, len(entries)), nil)
	}

	s.handleGetStatus(w, r.WithContext(ctx))
}
