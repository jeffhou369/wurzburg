# 06 — 前端安全守衛、精靈契約修復、介面體驗與回歸測試

Status: ready-for-agent
Blocked by: 01, 02, 03, 04

## 要做什麼

修復前端路由權限與工作階段逾時處理、設定精靈步驟 4/5 契約與預覽缺口、狀態樣式與園區時區落差、詳情頁與側欄同步問題、深色模式 token、錯誤處理與無障礙屬性，並補齊單元與瀏覽器關鍵流程回歸測試。

1. **安全攔截與路由守衛**：
   - 於 `app.config.ts` 掛載全域 HTTP `401` 攔截器：一旦工作階段逾時或遭後端作廢，立即清除前端登入狀態並導回 `/login`（避免畫面停在空白或舊資料）。
   - 為管理員專屬路由（`/switches`、`/notifications`、`/audit`、`/settings`）加上角色守衛，為 `/change-password` 補上登入守衛。
   - 徹底移除開發用 `/showcase` 路由、頁面元件與文字檔，並移除 `auth.service.ts` 中的 `setRole` 方法。
2. **設定精靈步驟 4 與步驟 5 修復**：
   - 步驟 4（交換器）：改用 OpenAPI `v0.2.0` 契約欄位名稱（`snmp_community`、`v3_username`、`v3_auth_protocol`、`v3_priv_protocol`）與大寫協定值（`SHA`／`SHA256`／`MD5`、`AES`／`AES128`／`DES`），使編輯與重測不再靜默掉值。
   - 步驟 5（網段）：切換網段狀態時走 `POST /api/v1/subnets/{id}/state/preview` 取得 `preview_token` 與刪除預覽確認；禁止已決策網段選回「待檢視」；設為「不納管」時提供原因選單（DHCP、無線、其他）與選填說明（`exclude_comment`）。
3. **狀態、時區、詳情與即時同步**：
   - 於全域樣式 `components.scss` 補齊 `.status-registered` 定義，修正工作臺「已登記」狀態膠囊樣式與圓點顯示。
   - 修正 2 處未套用園區時區（`CampusTime`）之時間顯示。
   - 工作臺補上 `round_incomplete` 輪詢未完成狀態提示。
   - 通知狀態分頁改用 OpenAPI `NotificationState.delivery_pending` 欄位判斷待核對狀態（無需靠 `!is_notified` 推測）。
   - 補齊 IP 紀錄詳情與衝突詳情頁面缺漏欄位與介面名稱等寬字族（`.font-mono`）；網段不納管對話框支援 `exclude_comment`。
   - 修正直連或重載管理子頁時側欄待檢視與衝突徽章未初始化的問題；儲存園區名稱後即時刷新側欄標題無需整頁重載。
4. **深色模式 Token、錯誤強健性、A11y 與術語**：
   - 補齊 `tokens.scss` 深色主題缺漏之 `--color-info`／`--color-info-{subtle,border,text}`、`--shadow-{xs,sm,md,lg}` 等上游樣式包 token，並將漏測元件加入 `design-tokens.spec.ts`。
   - 補齊遺漏的寫入錯誤提示（`workbench` 單筆動作、`switches` 刪除、`subnets` 刪除排除範圍），並為 `switches.page.ts` 與 `setup-wizard.dialog.ts` 加上 `OnDestroy` 清除輪詢計時器。
   - 補齊無障礙屬性：`role="tab"` 加上 `aria-selected`、搜尋／篩選表單控制項補 `aria-label` 或 `<label>`、展開按鈕補 `aria-expanded`、非提交按鈕補 `type="button"`、清除未定義樣式類。
   - 清零前端文字檔與畫面中之 `CONTEXT.md` 禁詞與未轉譯英文（`負責人`、`逾期`、`DHCP 網段`、`admin`/`user` 角色原字、`error_class` 原字、「內部存儲」／「生產建議」等），將 `src/frontend/package.json` 版本更新為 `0.2.0`。
5. **單元與瀏覽器回歸測試**：
   - 補齊 401 攔截器、管理員與改密路由守衛、精靈步驟 4/5 契約與預覽、`.status-registered`、園區時區、計時器清理等前端單元測試，以及 `test/browser/` 瀏覽器關鍵流程回歸測試。

## 驗收條件

- [ ] 全域 401 攔截器、路由守衛生效；專案內無 `/showcase` 路由與 `auth.setRole`
- [ ] 設定精靈步驟 4（含 SNMPv3 修改重存）與步驟 5（兩階段預覽確認＋原因選單＋不可選回待檢視）行為完全符合契約與規格
- [ ] `.status-registered`、園區時區、工作臺 `round_incomplete`、詳情欄位、不納管說明、側欄即時刷新、深色模式 token、錯誤提示、計時器清理與 A11y 全部就位
- [ ] 前端零 `CONTEXT.md` Avoid 禁詞；`npm run lint`、`npm run format:check`、`npm run build`、`npm test` 全部通過
- [ ] `test/browser/run.sh` 關鍵流程通過且覆蓋新增之安全與精靈流程

## Comments

## 參考

- `docs/plan/prod-readiness.md`（決策 D-6）
- `docs/api/openapi.yaml`、`src/frontend/src/app/core/api.types.ts`
- `CONTEXT.md`、`AGENTS.md`（UI 規範）
