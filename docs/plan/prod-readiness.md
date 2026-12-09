# Würzburg 正式環境硬化計畫與登機檢核表（v0.2.0）

| 項目 | 內容 |
| --- | --- |
| 目標版本 | `v0.2.0`（工程硬化版；完成企業實網登機簽核後可升版 `v1.0.0`） |
| 基準版本 | `v0.1.0`（MVP 核定基準，commit `486ed05`） |
| 開發分支 | `feat/prod-hardening` |
| 範疇來源 | 2026-12-09 四維度原始碼與基礎設施全面稽核暨 9 項定案決策 |
| 名詞規範 | 全文一律遵循根目錄 [CONTEXT.md](../../CONTEXT.md) 繁體中文（台灣用語） |

---

## 1. 目標與 9 項定案規格基準

本計畫針對 Würzburg 自 MVP（`v0.1.0`）推進至企業正式環境部署所需補齊之 **2 項 Blocker、15 項 High 與關鍵穩定性 Medium** 項目，建立可平行施工、可自動驗證且界線明確的硬化基準：

| 編號 | 決策面向 | 定案基準 |
| --- | --- | --- |
| D-1 | 範圍與版本 | 採完整正式環境硬化包（2 Blocker + 15 High + 關鍵穩定性 Medium），發佈目標為 `v0.2.0`；待實網設備與郵件用戶端簽收齊備後，再升版為 `v1.0.0`。 |
| D-2 | 部署與園區 CA | 維持標準內附 Docker Compose（內建 MariaDB＋選用 Nginx HTTPS）；後端新增 `WURZBURG_EXTRA_CA_FILE` 原生載入並附加園區內部 CA 至系統根憑證信任庫；Compose 語法與掛載標註相容 RHEL 9 SELinux（`:ro,Z`）與 Compose v2.24+。 |
| D-3 | 資料庫連線與健康檢查 | 啟動期以 30 秒內指數退避重試連線 MariaDB，逾時即 Fail-Fast 退出交由容器重啟策略復原。分離 Liveness（`GET /healthz`，固定回 `200`）與 Readiness（`GET /api/v1/health`，資料庫斷線或未設定時回 `503` 且 `status: "degraded"`，正常時動態自資料庫讀取最新 `campus_name`），並將容器 `HEALTHCHECK` 導向 Readiness 端點。 |
| D-4 | 密鑰與安全（精簡修補） | 正式環境啟動時嚴格拒絕空白、格式錯誤或佔位值之 `WURZBURG_SECRET_KEY`；SNMP／AD／SMTP 憑證解密失敗時回傳明確錯誤，絕不以空憑證送出；Compose 強制要求 `WURZBURG_DB_PASSWORD` 與 `WURZBURG_DB_ROOT_PASSWORD`；檢核首次系統管理員密碼；`X-Forwarded-Proto` 僅在來源屬於 `WURZBURG_TRUSTED_PROXIES` 時採信；正式二進位徹底移除 `WURZBURG_ENV=test` 測試身分標頭繞過。**不做 `*_FILE` 掛載檔與金鑰輪換**，相關規格與安裝文件對齊純環境變數模式。 |
| D-5 | 後端穩定性與業務正確性 | (1) `WaitGroup` 追蹤所有背景迴圈與手動同步，確保優雅關閉不中斷寫入；(2) 自動輪詢非同步觸發且不重疊，確保超時 3 分鐘時正確標記 `round_incomplete`；(3) 衝突裁決於交易內 `FOR UPDATE`、檢查所有資料庫寫入錯誤、釋放登記時一併刪除 `ExpiryPattern`、驗證採信 MAC 合法性並於稽核記錄實際採信 MAC；(4) 更換驗證來源後同名帳號改派／代登記優先對應目前啟用來源；(5) 多來源部分讀取失敗時不加計 `in_progress` 衝突缺席輪數；(6) 工作階段滑動延長同步更新 Cookie `MaxAge`、定期清理限流器記憶體與逾時工作階段、修改密碼作廢同帳號其他工作階段；(7) `FormatDSN()` 取代字串串接並補設 `SetConnMaxIdleTime`；(8) AD 連線與搜尋受請求逾時控制，區分來源故障（`503`）與帳密錯誤（`401`），並檢核 `ad_user_attr` 與 `ad_base_dn`；(9) 郵件補齊 RFC 5322 `Date` 與 `Message-ID`、防標頭注入、遷移 `notification_logs.recipient` 為 `TEXT`、到期催認成功寄出才鎖定當日去重，`/api/v1/notifications/states` 回傳明確 `delivery_pending` 欄位；(10) 未知 `/api/v1/*` 回 JSON 404、`http.MaxBytesReader` 限制請求體、修改網段 CIDR 清理越界排除範圍與閘道位址、CSRF 補強 `Origin`/`Sec-Fetch-Site`、Excel 改採 `StreamWriter` 並防公式注入（含 `\t`/`\r`）、OUI 重算改分批並對齊 `WriteTimeout`。 |
| D-6 | 前端硬化、快取與體驗 | (1) 靜態資源與 API 快取策略：`index.html` 設 `Cache-Control: no-cache`、hashed 產物設 `immutable`、`/api/v1/*` 設 `no-store`；(2) 設定精靈步驟 4 對齊 OpenAPI 交換器契約欄位與大寫協定值、步驟 5 網段狀態變更走 `/state/preview` 兩階段確認並禁止選回待檢視且提供原因選單；(3) 新增全域 HTTP 401 攔截器、為管理頁與 `/change-password` 加上路由守衛、徹底移除 `/showcase` 與 `auth.setRole`；(4) 補齊 `.status-registered` 樣式、修補 2 處未套用園區時區之顯示、工作臺補顯示 `round_incomplete`、補齊 IP 紀錄與衝突詳情欄位、不納管支援 `exclude_comment`、側欄徽章與園區名稱即時刷新、補齊深色模式 token、補全錯誤提示與 `OnDestroy` 清除計時器、修正 A11y 屬性並補齊回歸測試。 |
| D-7 | OUI 離線資料庫 | 內嵌精簡壓縮版完整官方 IEEE OUI 資料集（`.csv.gz`）取代原有 17 筆測試快照，附可重跑更新腳本，並保留系統設定頁離線手動上傳更新機制。 |
| D-8 | CI、容器與維運 | 新增 `.dockerignore`；CI `gate` 納入 `detect` 檢查、補 `go test -timeout`、Node 固定 22、新增 Docker 建置與 HTTPS Nginx 容器端到端冒煙、Trivy 映像掃描、排程 CVE 與 Dependabot；Compose 補上日誌輪轉、權限硬化、資源上限、資料庫網路 `internal: true`、Nginx `healthcheck`；Nginx 與 Go 補齊安全標頭；基礎映像鎖定 `@sha256` 摘要；新增 `v*` tag 自動推送 ACR Release 工作流程；補齊 `mariadb-dump` 熱備還原演練與 `nginx -s reload` 零中斷憑證重載 Runbook。 |
| D-9 | 文件回寫與工作清單封存 | 全面回寫規格、資料模型、安裝手冊與 API 契約至 `v0.2.0`；清零全專案 `CONTEXT.md` 禁詞；封存 `docs/task/mvp/` 01–43（僅修復第 33 張誤插損毀段落）；新建 `docs/task/prod-ready/` 01–08 與雙軌上線登機檢核表。 |

---

## 2. 分區施工設計與相依順序

為支援多代理安全平行開發並嚴格隔離檔案邊界，全案切分為 8 張工作卡片（詳見 `docs/task/prod-ready/`）：

```mermaid
flowchart LR
  T01["01 地基計畫、契約與 tlsutil"] --> T02["02 後端啟動、安全與健康檢查"]
  T01 --> T03["03 後端工作階段、驗證來源與郵件"]
  T01 --> T04["04 後端輪詢、衝突、範圍與匯出"]
  T01 --> T05["05 內嵌完整 IEEE OUI 與分批重算"]
  T02 --> T06["06 前端硬化、快取體驗與回歸測試"]
  T03 --> T06
  T04 --> T06
  T02 --> T07["07 容器、Compose、Nginx 與 CI/Release"]
  T02 --> T08["08 文件回寫、術語清零與登機把關"]
  T03 --> T08
  T04 --> T08
  T05 --> T08
  T06 --> T08
  T07 --> T08
```

| 卡片 | 主責範圍 | 主要觸及路徑（禁止跨界修改共用檔案） | 相依 |
| --- | --- | --- | --- |
| [01](../task/prod-ready/01-foundation-contract-and-tlsutil.md) | 計畫、工作卡片、OpenAPI `v0.2.0`、前端型別、`tlsutil` | `docs/plan/prod-readiness.md`、`docs/task/prod-ready/*`、`docs/api/*`、`src/frontend/src/app/core/api.types.ts`、`src/backend/internal/tlsutil/*` | 無 |
| [02](../task/prod-ready/02-backend-startup-security-and-health.md) | 啟動 DB 重試、健康檢查、密鑰檢核、安全標頭與快取、優雅關閉 | `src/backend/cmd/wurzburg/*`、`internal/{config,database,server,static,crypto,auth/middleware*,app}/*` | 01 |
| [03](../task/prod-ready/03-backend-session-authsource-and-mail.md) | 工作階段滑動與清理、AD／RADIUS 逾時與 CA、郵件 RFC 標頭與 `delivery_pending` | `src/backend/internal/{auth/session*,accounts,authsource,mailer,notifications}/*`、`src/backend/migrations/*` | 01 |
| [04](../task/prod-ready/04-backend-polling-conflicts-scope-and-export.md) | 輪詢 `round_incomplete`、衝突鎖定與修補、跨來源改派、CIDR 清理、Excel 串流、交換器契約 | `src/backend/internal/{scheduler,reconciliation,conflicts,subnets,switches,iprecords}/*` | 01 |
| [05](../task/prod-ready/05-oui-embedded-ieee-dataset.md) | 內嵌壓縮版官方 IEEE OUI、更新腳本、分批重算廠商名稱 | `src/backend/internal/oui/*`、`scripts/` | 01 |
| [06](../task/prod-ready/06-frontend-hardening-and-ux.md) | 401 攔截、路由守衛、移 `/showcase`、精靈 4/5 修復、狀態／時區／深色 token／A11y 與測試 | `src/frontend/**`、`test/browser/**` | 01, 02, 03, 04 |
| [07](../task/prod-ready/07-infra-compose-nginx-and-ci-release.md) | `.dockerignore`、映像鎖 `@sha256`、Compose/Nginx 硬化、CI Gate 與 ACR Release | `.dockerignore`、`Dockerfile`、`infra/*`、`.github/**` | 01, 02 |
| [08](../task/prod-ready/08-docs-terminology-and-release-gate.md) | 文件全面回寫、禁詞清零、MVP 33 卡修復、Runbook 與雙軌登機把關 | `README.md`、`AGENTS.md`、`CONTEXT.md`、`docs/**`、`design-system/**`、`test/testdata/**` | 02–07 |

---

## 3. 雙軌上線登機檢核表

為明確區分工程交付品質與企業現場實測責任，將發佈把關切分為 **A 軌（工程端自動驗證，發佈 `v0.2.0` 必過）** 與 **B 軌（企業實網登機簽核，升版 `v1.0.0` 或正式啟用必過）**。

### A. 工程端自動驗證清單（發佈 `v0.2.0` 必達）

| 類別 | 檢核項目 | 驗證方式／指令 | 狀態 |
| --- | --- | --- | --- |
| A-1 API 契約與型別 | OpenAPI 3.0.3 合法、路由 1:1 吻合、`api.types.ts` 零飄移 | `go test -short ./internal/testutil/apicontract/... ./test -run TestRegisteredRoutesMatchSpec`；`cd src/frontend && npm run generate:api` 後比對無差異 | 待驗 |
| A-2 後端品質與競態 | 排版、靜態檢查、全量單元與 Testcontainers 整合測試（含 13 個端到端情境與 Secret 全管道掃描） | `gofmt -l .`、`go vet ./...`、`golangci-lint run`、`go test -race -count=1 -timeout=15m ./...` | 待驗 |
| A-3 啟動與健康檢查 | 啟動期 DB 暫不可達可於 30 秒內重試成功、逾時 Fail-Fast；DB 斷線時 `/api/v1/health` 回 `503 degraded`、`/healthz` 回 `200 ok`；園區名稱動態即時生效 | 後端整合測試＋Docker Compose 故障注入實測 | 待驗 |
| A-4 密鑰與傳輸安全 | 佔位／無效 `WURZBURG_SECRET_KEY` 拒絕啟動；正式建置無 `WURZBURG_ENV=test` 繞過；`X-Forwarded-Proto` 受 `TrustedProxies` 約束；`WURZBURG_EXTRA_CA_FILE` 載入自簽 CA 通過 TLS 交握 | 單元與整合測試（`internal/tlsutil`、`internal/server`、`internal/auth`） | 待驗 |
| A-5 前端建置與單元測試 | TypeScript 型別、Prettier 格式、正式建置、全量 Karma／ChromeHeadless 測試通過；無 `/showcase` 路由與 `auth.setRole` | `cd src/frontend && npm run lint && npm run format:check && npm run build && npm test` | 待驗 |
| A-6 瀏覽器關鍵流程 | 真實後端＋模擬器（MariaDB、snmpsim、OpenLDAP、Mailpit）跑通所有關鍵流程（含精靈步驟 4/5、401 逾時導回、權限阻擋與匯出） | `test/browser/run.sh`（連續兩次皆通過） | 待驗 |
| A-7 容器、HTTPS 與快取 | `.dockerignore` 生效；`docker build` 零機敏外洩；Nginx HTTPS 覆寫端到端實測（登入、`Secure` Cookie、安全標頭、`index.html` `no-cache`、API `no-store`） | CI Docker build＋HTTPS 冒煙腳本 | 待驗 |
| A-8 供應鏈與安全掃描 | CodeQL、OSV-Scanner、Trivy（檔案系統＋容器映像）、actionlint 全數通過；所有基礎映像鎖 `@sha256`、GitHub Actions 鎖 40 字元 SHA | `.github/workflows/*` 全綠 | 待驗 |
| A-9 術語與文件一致 | 全專案 `CONTEXT.md` Avoid 禁詞清零；所有環境變數、Runbook、規格、API 契約與 `v0.2.0` 一致 | 自動關鍵字掃描＋第 08 張人工核對 | 待驗 |

### B. 企業實網登機簽核清單（由園區運維與產品擁有者現場完成）

> [!IMPORTANT]
> 本清單項目無法由容器模擬器替代，必須於真實企業網路、真實 Cisco 設備與真實郵件系統中逐項留存去識別化佐證，始得完成企業正式環境登機簽核。

#### B-1 實體 Cisco ARP 來源交換器實機採集驗證（IOS-XE 與 NX-OS）

| 項目 | 查核內容 | 須留存佐證 | 簽核 |
| --- | --- | --- | --- |
| B-1.1 設備清冊 | 至少各一台實體 Cisco IOS-XE 與 NX-OS 交換器（具實際 L3 介面、主機與非全域 VRF） | 設備型號、作業系統與韌體版本、SNMP 版本（v2c／v3） | 待現場簽核 |
| B-1.2 原始採集樣本 | 以 `cmd/snmp-capture` 逐台、逐 VRF 擷取 ARP 表、介面位址表與介面名稱 | 去識別化後之 `.walk` 樣本（已遮罩 community、真實主機名稱、敏感 IP／MAC） | 待現場簽核 |
| B-1.3 VRF 與特殊位址 | 確認 v2c VRF community 與 v3 context 均可讀出對應 VRF ARP；確認 secondary IP、交換器自身閘道位址、HSRP／VRRP 虛擬位址之判定皆符合現場 | 實機對照紀錄（含任何與規格推論差異之開單編號） | 待現場簽核 |
| B-1.4 實機耗時與逾時 | 記錄千筆級 ARP 單台與整輪實機輪詢耗時、並行數（`poll_concurrency`）設定與交換器 ARP 逾時預設值 | 實機耗時紀錄表與建議 ARP 逾時值回寫安裝手冊 | 待現場簽核 |

#### B-2 企業郵件用戶端實開與垃圾信檢核

| 項目 | 查核內容 | 須留存佐證 | 簽核 |
| --- | --- | --- | --- |
| B-2.1 三類通知實寄 | 透過企業正式 SMTP（TLS＋園區內部 CA）實際寄出「未登記彙整」、「未登記總表」與「到期催認」（含合併多筆與已到期） | SMTP 中繼成功紀錄與實際收信時間 | 待現場簽核 |
| B-2.2 用戶端呈現矩陣 | 於 **Microsoft Outlook（桌面版）**、**Gmail（網頁／手機 App）**、**Apple Mail** 逐一開啟檢核：900px 外框與窄視窗換行、表格對齊、IP/MAC 未遭誤轉連結或截斷、主要 CTA 按鈕與純文字備援連結皆可開啟且先要求登入、灰階狀態文字可讀、純文字版本與 HTML 對等、中文無亂碼 | 各用戶端版本號、逐項結果表與去識別化截圖 | 待現場簽核 |
| B-2.3 垃圾信與郵件驗證 | 確認未遭企業防垃圾信閘道或收件箱判定為垃圾信（檢核 SPF／DKIM／DMARC、`Date`、`Message-ID` 與連結網域） | 垃圾信檢核結果；若有過濾規則需白名單則記入運維手冊 | 待現場簽核 |

#### B-3 企業 PKI、身分驗證與災難復原現場演練

| 項目 | 查核內容 | 須留存佐證 | 簽核 |
| --- | --- | --- | --- |
| B-3.1 園區 CA 與驗證來源 | 掛載真實園區 CA（`WURZBURG_EXTRA_CA_FILE`），實測 LDAPS／StartTLS 連向企業 AD（含群組限制、帳號停用／錯誤密碼回 `401`）或企業 RADIUS，並實測 SMTP TLS 驗憑證鏈 | 測試連線成功紀錄與稽核紀錄截圖 | 待現場簽核 |
| B-3.2 HTTPS 與憑證重載 | 於正式目標主機（含 RHEL 9 SELinux，若適用）啟用 Nginx HTTPS，實測 `nginx -s reload` 零中斷替換憑證 | 憑證有效期確認與重載無 5xx 紀錄 | 待現場簽核 |
| B-3.3 熱備與還原演練 | 依安裝手冊 Runbook 執行一次完整 `mariadb-dump` 備份與隔離環境還原，並驗證加密設定可搭配原 `WURZBURG_SECRET_KEY` 正常解密 | 備份檔案大小、還原耗時與演練簽核日期 | 待現場簽核 |

---

## 4. 明確不在本次範圍（維持 MVP／Beta 邊界）

- 不實作 `*_FILE` 密鑰掛載檔與線上金鑰輪換（依決策 D-4，維持純環境變數並同步修正文件）。
- 不提前納入 Beta 功能（衝突批次裁決、檔案匯入登記、儀表板數字點擊連動篩選、稽核紀錄篩選與匯出、暖沙主題、唯讀稽核角色）。
- 維持既有明確不做項目（IPv6、內建備份 UI、DHCP／DNS 整合、非 Cisco 設備、SSH／CLI 採集、外部 OUI／Whois API、跨園區多租戶管理）。
