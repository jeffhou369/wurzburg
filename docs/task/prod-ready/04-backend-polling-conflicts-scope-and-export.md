# 04 — 後端輪詢排程、衝突裁決、網段範圍與串流匯出硬化

Status: ready-for-agent
Blocked by: 01

## 要做什麼

修復後端核心網路採集、衝突裁決、跨驗證來源改派、網段 CIDR 變更邊界、交換器更新契約與大型 Excel 匯出之高風險與穩定性缺陷。

1. **自動輪詢排程與 `round_incomplete` 修復**：
   - 修正 `internal/scheduler` 之 `StartBackgroundLoop`，使定時觸發不會被執行中的 `RunCycle` 同步阻塞；當上一輪尚未結束而新一輪時間已到時，確實略過重疊啟動並將 `round_incomplete` 標記為 `true`，同時納入第 02 張的優雅關閉生命週期追蹤。
2. **衝突裁決交易原子性與正確性**：
   - `internal/conflicts` 的 `handleResolve` 於交易內對目標 `ip_conflicts` 執行 `SELECT ... FOR UPDATE`，重新確認衝突仍為未解消狀態後再寫入，避免覆寫已自動解消的紀錄。
   - 嚴格檢查並處理所有資料庫寫入錯誤（絕不以 `_, _` 忽略 `UPDATE ip_records` 或 `DELETE FROM notification_states`）。
   - `adopt_new_release_reg` 除刪除 `UnregisteredPattern` 外，補刪 `ExpiryPattern`，避免殘留舊的到期催認去重紀錄。
   - 驗證請求中之 `adopted_mac` 為合法 MAC 格式且實際存在於該筆衝突的 `conflict_macs` 清單。
   - 稽核紀錄寫入實際採信的 `newMAC`（而非可能留空的原始請求值）。
3. **跨驗證來源同名帳號改派與代登記**：
   - `internal/iprecords` 的改派（`handleBatchReassign`）與系統管理員代為登記（`handleBatchRegister`）在查詢 `users` 時，依目前啟用之驗證來源與本機來源正確解析目標帳號，避免更換驗證來源（例如 AD 換成 RADIUS）後命中舊來源的同名帳號。
4. **多來源部分讀取失敗不誤加計衝突缺席輪數**：
   - `internal/reconciliation` 處理 `in_progress` 衝突缺席輪數時，若該 IP 紀錄之相關 VRF 讀取設定本輪讀取失敗，不加計缺席輪數，與離線判定規則一致。
5. **網段 CIDR 變更清理、交換器契約與輔助清理**：
   - 修改網段 CIDR 時，同步清理落於新 CIDR 之外的越界排除範圍與閘道位址（必要時納入交易原子性處理與稽核說明）。
   - 修正 `PUT /api/v1/switches/{id}` 的 SNMPv3 欄位解析順序與協定值正規化／驗證（明確接受 `SHA`／`SHA256`／`MD5` 與 `AES`／`AES128`／`DES` 並統一大寫儲存，避免修改 SNMPv3 帳號或協定遭舊值靜默覆蓋）。
   - 補強交換器憑證解密失敗報錯（不送空憑證）與刪除交換器時清理其對應之 `undetermined_prefixes`。
   - 補檢視 `subnet_gateways.vrf_config_id` 之非空約束與 `ip_records` 清除用索引（若需調整則以獨立時間戳記 Goose 遷移實作）。
6. **Excel 串流匯出與防公式注入補強**：
   - `GET /api/v1/ip-records/export` 改採 `excelize` `StreamWriter` 串流輸出，降低 25,000 筆匯出之記憶體尖峰。
   - 補齊防試算表公式注入字元（除 `=`、`+`、`-`、`@` 外，一併處理前導 `\t` 與 `\r`），並確認與 HTTP `WriteTimeout` 對齊。

## 驗收條件

- [ ] 模擬單輪輪詢超過週期時，自動排程不重疊啟動且 `/api/v1/sync/status` 正確回報 `round_incomplete: true`
- [ ] 衝突裁決於併發／已自動解消／資料庫錯誤／非法 MAC／釋放去重鍵（含 `ExpiryPattern`）與稽核 `newMAC` 皆有測試驗證
- [ ] 更換驗證來源存在同名帳號時，改派與代登記正確指派至現行驗證來源之帳號
- [ ] 多來源部分失敗時，`in_progress` 衝突不誤加計缺席輪數
- [ ] 縮小網段 CIDR 會清理越界排除範圍與閘道位址；`PUT /api/v1/switches/{id}` 更新 SNMPv3 帳號與協定不遭舊值覆蓋且正規化為大寫
- [ ] Excel 串流匯出（含特殊公式字元與 `owner_me`／`sort_by`／`sort_dir`）測試通過；`gofmt`、`go vet`、`go test -race ./...` 全綠

## Comments

- 契約補充：`POST /api/v1/sync/trigger` 明列 `409 sync_in_progress` 與 `503 shutting_down`，兩者皆使用共用 `ErrorResponse`。
- 唯讀檢視：`20261201000101` 將 `subnet_gateways.vrf_config_id` 以可空欄位加入，依交換器與 VRF 名稱回填，當時無法配對的列由該遷移清除；目前採集寫入均帶 VRF 來源 ID，但未證明現存 `NULL` 可無損回填。`ip_records` 已有 `presence`、`registration` 個別索引，沒有涵蓋 `offline_since` 的清除用索引；尚無執行計畫或量測證明需要新增。本次不新增遷移，也不另行清理 `NULL` 歷史資料。

## 參考

- `docs/plan/prod-readiness.md`（決策 D-5）
- `docs/api/resources/switches.yaml`
- `docs/api/resources/ip_records.yaml`
- `docs/api/resources/subnets.yaml`
