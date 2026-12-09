# 01 — 硬化計畫、OpenAPI 契約升級與共用園區 CA 工具

Status: resolved

## 要做什麼

建立 Würzburg Production Hardening（目標版本 `v0.2.0`）第一階段共用契約與基礎套件，讓後續後端、前端、OUI、基礎設施與文件工作項目能安全平行推進而不發生共用檔案衝突。

1. **硬化計畫與工作清單**：
   - 建立 `docs/plan/prod-readiness.md`，鎖定 9 項定案規格基準、分區施工設計，並切分「A. 工程端自動驗證清單」與「B. 企業實網登機簽核清單」。
   - 建立 `docs/task/prod-ready/01` 至 `08` 共 8 張工作卡片，遵循本機 Markdown 問題追蹤格式與 `CONTEXT.md` 名詞規範。
2. **OpenAPI 契約升級至 `v0.2.0` 與前端型別同步**：
   - 更新 `docs/api/openapi.yaml` 版本為 `0.2.0`；更新 `docs/api/README.md` 補齊五類兩階段刪除保護（含手動網段刪除與排除範圍修改）及 `preview_mismatch` 錯誤碼說明。
   - 更新 `docs/api/resources/health.yaml`：`GET /api/v1/health` 補上 `503` 回應（`status: degraded`、`database: disconnected|unconfigured`）與動態讀取園區名稱說明。
   - 更新 `docs/api/resources/switches.yaml`：修正 `SyncStatus.round_incomplete` 說明為上一輪輪詢未結束而跳過本輪啟動（非單筆 VRF 失敗）；明確宣告 `v3_auth_protocol`（`SHA`／`SHA256`／`MD5`）與 `v3_priv_protocol`（`AES`／`AES128`／`DES`）契約。
   - 更新 `docs/api/resources/ip_records.yaml`：`GET /api/v1/ip-records/export` 補齊 `owner_me`、`sort_by`、`sort_dir` 查詢參數；完整定義 `BatchTargetSelector.filter` 屬性。
   - 更新 `docs/api/resources/notifications.yaml`：`NotificationState` 補上 `delivery_pending` 布林欄位，使前端無需以 `!is_notified` 推測。
   - 更新 `docs/api/resources/subnets.yaml`：移除未實作之 `confirmation_required`，統一為 `preview_mismatch`。
   - 重新產生並格式化 `src/frontend/src/app/core/api.types.ts`。
3. **共用園區額外 CA 信任庫載入套件 `src/backend/internal/tlsutil/`**：
   - 提供 `LoadRootCAs(extraCAFile string)`、`BuildTLSConfig(serverName, extraCAFile string, minVersion uint16)` 與 `ValidateExtraCAFile(path string)`。
   - 先載入系統根憑證（不支援時回退空憑證池），再附加 `WURZBURG_EXTRA_CA_FILE` 指定的 PEM 憑證；檔案無法讀取或無合法 PEM 憑證時回傳明確繁體中文錯誤，絕不靜默忽略。

## 驗收條件

- [x] `docs/plan/prod-readiness.md` 與 `docs/task/prod-ready/01..08` 建立完成且零 `CONTEXT.md` Avoid 禁詞
- [x] OpenAPI 契約通過 `go test -short ./internal/testutil/apicontract/... ./test -run TestRegisteredRoutesMatchSpec`
- [x] `src/frontend` 執行 `npm run generate:api`、`npm run lint`、`npm run format:check` 全部通過
- [x] `src/backend/internal/tlsutil` 通過 `gofmt`、`go vet` 與 `go test -race -v ./internal/tlsutil/...`（含真實自簽 CA TLS 交握驗證）

## Comments

2026-12-09：本卡片交付內容拆分於第一階段三個原子提交完成：`docs(plan)`（計畫與 01–08 工作卡片）、`docs(api)`（OpenAPI v0.2.0 與前端型別重產）、`feat(tls)`（`internal/tlsutil` 與單元／TLS 交握測試）。`NotificationState.delivery_pending` 先以選填欄位宣告於契約中，待第 03 張實作後端回傳欄位後可前後端無縫對接且不中斷既有契約測試。

## 參考

- `docs/plan/prod-readiness.md`
- `docs/api/README.md`
- `CONTEXT.md`
