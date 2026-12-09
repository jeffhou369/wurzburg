# 03 — 後端工作階段、驗證來源與郵件通知硬化

Status: ready-for-agent
Blocked by: 01

## 要做什麼

補齊工作階段生命週期安全、AD／RADIUS 連線逾時與園區 CA 支援、SMTP 與通知紀錄強健性，並清零後端使用者可見訊息與郵件範本中的 `CONTEXT.md` 禁詞。

1. **工作階段與本機帳號安全**：
   - 工作階段滑動延長時，同步更新回應 Cookie 之 `MaxAge`／到期屬性，避免瀏覽器提前丟棄仍在伺服器端延長中的 Cookie。
   - 為登入限流器實作定期清理機制避免記憶體長期成長，並於背景維護排程中定期清除已逾時的工作階段紀錄。
   - 系統管理員或本機帳號修改密碼成功時，作廢同一帳號的其他工作階段（僅保留當前或依規格重新登入）。
2. **驗證來源（AD／RADIUS）硬化與園區 CA 接入**：
   - AD 連線、StartTLS、Bind 與搜尋套用明確逾時（依附請求 `context`），避免遠端無回應造成工作階段請求卡死。
   - 明確區分「驗證來源無法連線或設定故障（回傳 `503`）」與「帳密錯誤（回傳 `401`）」。
   - AD TLS 設定改由 `internal/tlsutil.BuildTLSConfig` 建立，原生附加 `WURZBURG_EXTRA_CA_FILE` 所載入之園區內部 CA。
   - 設定儲存與驗證時嚴格檢核 `ad_user_attr`（僅允許合法 LDAP 屬性名稱字元，防止篩選條件破壞）與 `ad_base_dn`（須為合法 DN 格式）；RADIUS 設定補檢核主機與埠號合法性。
   - 密鑰解密失敗時回傳明確錯誤，絕不以空密碼嘗試 Bind 或送出 RADIUS 請求。
3. **郵件傳輸、通知去重與資料庫遷移**：
   - SMTP TLS 設定改由 `internal/tlsutil.BuildTLSConfig` 建立，原生附加園區內部 CA；密鑰解密失敗時直接報錯不以空憑證認證。
   - 郵件建置補齊 RFC 5322 標準 `Date` 與唯一 `Message-ID` 標頭，並對 `From`／`To`／`Cc`／`Subject` 嚴格過濾 CR／LF 防止郵件標頭注入。
   - 新增 Goose 資料庫遷移檔案（`YYYYMMDDHHMMSS_widen_notification_recipient.sql`），將 `notification_logs.recipient` 由 `VARCHAR(255)` 擴容為 `TEXT`，避免多位系統管理員收件信箱超長導致寫入失敗。
   - 到期催認改為「實際成功寄出後」才鎖定當日去重，避免寄信暫時失敗造成當日漏寄。
   - `GET /api/v1/notifications/states` 查詢並回傳明確的 `delivery_pending` 布林欄位，完整對齊 OpenAPI `v0.2.0` 契約。
4. **後端術語合規修正**：
   - 清除 `internal/notifications/service.go` 郵件主旨／本文與 `internal/accounts/handler.go` 錯誤訊息中之禁詞（「逾期」→「已到期」、「到期提醒」→「到期催認」、「負責人」→「擁有者」、「目錄伺服器」→「驗證來源」等）。

## 驗收條件

- [ ] 工作階段滑動延長會同步更新 Cookie `MaxAge`；限流器與逾時工作階段清理、改密作廢其他工作階段均具自動化測試
- [ ] AD 連線受逾時控制且正確區分 `503` 與 `401`；`ad_user_attr`／`ad_base_dn`／RADIUS 參數檢核與自簽 CA 信任均通過測試
- [ ] 郵件含合法 RFC 5322 `Date` 與 `Message-ID`、拒絕含換行字元之標頭、支援多收件人長字串寫入 `notification_logs.recipient`（`TEXT`）、催認失敗不鎖當日、`/api/v1/notifications/states` 回傳 `delivery_pending`
- [ ] 後端使用者可見訊息與郵件範本零 `CONTEXT.md` Avoid 禁詞
- [ ] `gofmt`、`go vet`、`go test -race ./...` 與 OpenAPI 契約／Secret 掃描測試全部通過

## Comments

## 參考

- `docs/plan/prod-readiness.md`（決策 D-2、D-4、D-5）
- `docs/api/resources/notifications.yaml`
- `src/backend/internal/tlsutil/tlsutil.go`
- `CONTEXT.md`
