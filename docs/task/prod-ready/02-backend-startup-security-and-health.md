# 02 — 後端啟動重試、健康檢查、密鑰安全與 HTTP 層硬化

Status: ready-for-agent
Blocked by: 01

## 要做什麼

修復後端啟動期永久降級、健康檢查恆回 200、密鑰與代理信任邊界弱點、優雅關閉未等待背景作業，以及靜態資源與 API 快取／安全標頭缺口。

1. **資料庫連線重試與 Fail-Fast**：
   - `internal/config` 改用 `mysql.Config.FormatDSN()` 組裝 DSN（取代字串串接，正確處理特殊字元密碼），並讀取 `WURZBURG_EXTRA_CA_FILE`。
   - `internal/database` 補設 `SetConnMaxIdleTime`。
   - `cmd/wurzburg/main.go` 啟動期連線 MariaDB 採 30 秒內指數退避重試；逾時仍無法連線則立即 Fail-Fast 退出（非零結束碼），移除無效的降級啟動模式。
   - 啟動期呼叫 `tlsutil.ValidateExtraCAFile(cfg.ExtraCAFile)`，若設定了無法讀取或格式錯誤的園區 CA 檔案立即失敗退出。
2. **分離 Liveness 與 Readiness 健康檢查**：
   - `GET /healthz` 作為 Liveness 探測，固定回傳 `200 {"status":"ok"}`。
   - `GET /api/v1/health` 作為 Readiness 探測（移除 `server.go` 重複掛載）：資料庫斷線或未設定時回傳 `503` 與 `status: "degraded"`；連線正常時回傳 `200` 與 `status: "ok"`，並動態自資料庫讀取最新 `campus_name`（查無或不可用時退回環境變數預設值）。
3. **密鑰、初始帳號與測試繞過硬化（精簡修補，不做 `*_FILE` 與金鑰輪換）**：
   - 正式模式啟動時嚴格拒絕空白、長度不符或佔位字串（例如範例金鑰）之 `WURZBURG_SECRET_KEY`。
   - SNMP／AD／SMTP 憑證解密失敗時明確回報錯誤，絕不以空字串憑證繼續送出。
   - 檢核首次建立系統管理員時之 `WURZBURG_ADMIN_PASSWORD`（不可為空、須符合最小長度與必要檢核）。
   - `X-Forwarded-Proto` 僅於直接來源 IP 落在 `WURZBURG_TRUSTED_PROXIES` 時採信（含大小寫一致化與 Cookie `Secure` 判斷共用同一輔助函式）。
   - 正式執行檔移除 `WURZBURG_ENV=test` 測試身分標頭繞過（測試身分輔助僅限測試編譯或測試套件注入）。
4. **優雅關閉 `WaitGroup`**：
   - 以 `sync.WaitGroup` 追蹤所有背景迴圈（輪詢、通知、維護清理）及手動觸發之同步 goroutine，收到停止訊號後取消 context、關閉 HTTP 伺服器並等待背景任務安全結束。
5. **HTTP 安全、快取與防護中介層**：
   - 未知 `/api/v1/*` 路徑一律回傳標準 JSON `404`（不回退至 SPA `index.html`）。
   - 為 API 請求體加上 `http.MaxBytesReader` 上限（OUI CSV 上傳另給適當上限）。
   - CSRF 中介層補強 `Origin`／`Sec-Fetch-Site` 同源檢核，保留既有標頭保護。
   - Go 層補齊基本安全標頭（`X-Content-Type-Options: nosniff`、`X-Frame-Options: DENY`、`Referrer-Policy`），並設定精準快取：`index.html` 採 `Cache-Control: no-cache`、hashed 靜態檔採 `public, max-age=31536000, immutable`、`/api/v1/*` 採 `Cache-Control: no-store`。
   - 調整 HTTP 伺服器 `WriteTimeout` 以配合大型 Excel 匯出與 OUI 分批重算需求。

## 驗收條件

- [ ] 啟動期 MariaDB 暫時不可用時會於 30 秒內重試並恢復；超過 30 秒則非零退出
- [ ] `GET /healthz` 恆回 `200`；`GET /api/v1/health` 於資料庫斷線回 `503 degraded`、連線時動態回傳最新 `campus_name`
- [ ] 佔位／無效 `WURZBURG_SECRET_KEY` 與不合規首次系統管理員密碼於正式模式拒絕啟動；正式二進位無法透過 `WURZBURG_ENV=test` 偽造身分；未受信任來源的 `X-Forwarded-Proto` 不被採信
- [ ] 優雅關閉等待手動同步與背景迴圈結束；未知 `/api/v1/*` 回 JSON 404；快取標頭與 `MaxBytesReader`、CSRF `Origin`/`Sec-Fetch-Site` 均有自動化測試驗證
- [ ] `go build ./cmd/wurzburg`、`gofmt`、`go vet`、`go test -race ./...` 通過，且不破壞 OpenAPI 契約檢查與 Secret 掃描測試

## Comments

## 參考

- `docs/plan/prod-readiness.md`（決策 D-3、D-4、D-5、D-6）
- `docs/api/resources/health.yaml`
- `src/backend/internal/tlsutil/tlsutil.go`
