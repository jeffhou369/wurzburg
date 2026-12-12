# 05 — 內嵌壓縮版完整 IEEE OUI 資料集與分批重算

Status: ready-for-agent
Blocked by: 01

## 要做什麼

以精簡壓縮版完整官方 IEEE OUI 清單取代目前僅含 17 筆測試前綴的出貨快照，讓園區開箱即能正確辨識絕大多數網路設備廠商，同時維持離線手動上傳更新能力與大規模重算穩定性。

1. **內嵌精簡壓縮版官方 IEEE OUI（`.csv.gz`）**：
   - 自官方 IEEE Standards Association MA-L（OUI）清單擷取精簡欄位（僅保留 24-bit 前綴與廠商名稱）並以 gzip 壓縮為 `src/backend/internal/oui/oui-snapshot.csv.gz`（透過 `//go:embed` 內嵌於後端二進位）。
   - 於資料夾說明與程式碼註解清楚記錄官方來源網址、擷取日期與總筆數，移除原有僅 17 筆的測試樣本依賴（測試資料維持隔離或使用專屬測試夾具）。
   - `internal/oui` 啟動載入時解壓讀取內嵌 `.csv.gz`，並保留 `POST /api/v1/settings/oui` 離線手動上傳（支援標準 IEEE CSV 格式）覆寫與更新版本資訊之機制。
2. **可重複執行之更新腳本**：
   - 於 `scripts/` 提供離線／維護用更新腳本，供未來發佈新版時自官方 IEEE OUI CSV 精簡、排序、gzip 壓縮並輸出筆數與 SHA-256 摘要。
3. **分批重算既有 `ip_records.vendor_name`**：
   - 當系統管理員上傳新版 OUI 並觸發既有 `ip_records` 廠商名稱重算時，改為分批讀取與分批更新（例如每批 500–1,000 筆），避免 25,000 筆單一大交易造成長時間鎖表或逾時，並確認與 HTTP `WriteTimeout` 對齊。

## 驗收條件

- [ ] `src/backend/internal/oui/oui-snapshot.csv.gz` 內含完整精簡官方 IEEE OUI 清單（數萬筆 24-bit 前綴），且開箱查詢常見廠商（Cisco、Intel、Apple、VMware、Dell 等）皆能命中
- [ ] 更新腳本可正確產出精簡壓縮檔並註明來源網址與日期
- [ ] 系統設定頁手動離線上傳 CSV 仍正常覆寫並觸發分批重算，於大量 IP 紀錄下不鎖表、不逾時
- [ ] `go build ./cmd/wurzburg` 執行檔大小合理；`gofmt`、`go vet`、`go test -race ./internal/oui/... ./test/...` 全部通過

## Comments

- 本次契約收斂只補齊系統管理員離線手動上傳的標準 IEEE MA-L（/24）、MA-M（/28）、MA-S（/36）CSV 解析，並更新 `POST /api/v1/settings/oui` 的說明。維護用 Python 轉檔仍只接受 MA-L，未變更出貨快照、批次重算或錯誤處理；前端 API 型別已從描述檔產生，連續兩次輸出一致。
- 自訂格式恢復有限的 MVP 相容行為：前五個實體行內，即使 `prefix` 標題列前已有資料，也可略過該標題並保留先前資料。
- 待協調者釐清：舊版曾接受宣告的 `bitlen` 與前綴長度不符、帶 `0x` 的前綴、混有非分隔符雜訊的前綴、超過 150 字元的廠商名稱。本次仍依現行檢查拒絕，不將這些輸入視為已核准的規格例外。

## 參考

- `docs/plan/prod-readiness.md`（決策 D-7）
- `docs/api/resources/settings.yaml`
- PRD ADR-004（OUI 離線查詢）
