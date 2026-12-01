# 43 — MVP 審查修正與驗收工作清單

Status: resolved

[執行計畫](../../plan/mvp-remediation.md) · [問題及程式位置](../../verification/project-review-2026-12-01.md)

|編號|原卡|工作與成功條件|狀態|
|---|---|---|---|
|A|38|整合 PR #12 並保留工作樹；鎖檔更新、乾淨安裝及相依掃描|已驗證。PR #12 快轉至 107a4df；npm ci、npm audit、OSV 均成功。|
|B|12、24|預覽與執行同一範圍，/16、/24 歸屬正確；排除範圍修改、手動網段刪除、CIDR UI 與稽核均有驗證|已驗證。TestScopeRemediation 驗證重疊、回滾、過期預覽、權限與稽核；網段元件與真實後端瀏覽器流程另驗畫面操作。|
|C|07、18、21、22、27|登記／改派併發、至少一位管理員、管理員 UI、AD 加密與群組、來源歸屬及設定交易有測試|已驗證。TestIdentityRemediation 驗證登記、改派、雙管理員與同名帳號；模擬 LDAP 使用受信任憑證；管理員表單在重新整理後仍保留停用結果。|
|D|09、11、13、16|交換器／VRF 編輯啟停保留資料、範圍驗證與稽核、拒收舊讀取，統計排除停用來源|已驗證。TestCollectionSourceLifecycle 與交換器元件涵蓋啟停設定、來源隔離、交易失敗、稽核及儀表板。|
|E|12–14、25、31|每個來源成功／失敗／空結果、閘道移除、未定前綴、實際離線天數、衝突各 MAC 的來源與時間可驗證|已驗證。TestCollectionConflictSourceHistory、TestCollectionUpgradeKeepsKnownOfflineDate、來源生命週期及清除整合回歸通過。|
|F|19、28–30|STARTTLS、設定交易、催認跨輪及夏令時間、寄後狀態失敗及去重有測試|已驗證。TestRequiredSTARTTLS 三種交握結果、TestExpiryCalendarAndRetry 及 TestMailerAndNotificationsE2E/ExpiryDispatchFailureRecovery 通過。寄送結果未知時保留輪次供管理員核對。|
|G|15、26、27、35|草稿不擴大批次／匯出，交換器篩選、逐筆略過及鍵盤入口有驗證|已驗證。工作臺篩選及批次元件測試檢查請求、畫面及逐筆原因；Playwright 驗證登記、批次重新確認與鍵盤開啟詳情。|
|H|16、19、25、31、32|園區時區、一頁以上的衝突、通知空頁／失敗／亂序、精靈重開與儲存失敗有驗證|已驗證。第 51 筆衝突的來源時間、通知末頁與亂序、園區跨日及精靈重開／寫入失敗均有元件回歸。|
|I|33、39–42|更新契約與型別、07–32 Comments 處置、41 四項觀察、次像素回歸與完整自動化測試記錄|已驗證。第 07–32 張已各自記錄處置；第 41 張四項觀察、契約、完整測試與隔離部署結果見下表。|
|J|35|通知收信與人工介面驗收|Jeff 已確認實際收信並核准 MVP 結案。另有 48 張修正後截圖及 6 封合成郵件；未逐一提供各客戶端版本與呈現結果。|
|K|36|雙平台採集|Jeff 已確認測試環境兩個目標平台均可取得資料並核准結案。型號、韌體、原始 walk 與實機效能數值未隨回報提供。|

## 發布決定（2026-12-01）

Jeff 依人工測試核定 MVP 符合規格，同意提交、推送、建立 PR 及發布 GitHub Release。Q-10 由部署環境的系統管理者依需求備份虛擬機或資料 volume。Q-16 採方案 A，唯讀稽核角色排入 Beta。

## 驗收證據

[本輪驗收證據包](../../verification/mvp-remediation-evidence-2026-12-01.zip)內含精簡測試結果、安全掃描摘要、軟體物料清單、48 張修正後截圖與六封合成郵件。可先閱讀包內的 README。

| 驗證 | 實際命令、環境與結果 |
| --- | --- |
| 後端 | 在 src/backend 執行 gofmt、go vet、golangci-lint v2.15.0（0 issues）、go build 及 `go test -race -count=1 -timeout 25m -json ./...`。Go 1.26.0、macOS arm64。260 個測試及子測試回報 pass，test 套件耗時 302.882 秒。TestBrowserFlows 在此命令依設計略過，另以正式入口執行。13 個 API 端到端情境全部通過。 |
| 規模 | 50 台模擬交換器、200 筆 VRF 設定、25,000 筆 IP、真實 MariaDB。首次落地輪 12.728 秒，穩態輪 6.245 秒，首頁 50 筆查詢 127 毫秒。輪詢門檻 180 秒、查詢門檻 5 秒，範圍為採集器替身到 HTTP 回應。 |
| 前端 | Node.js 24.10.0、npm 11.9.0。npm ci、npm run lint、npm run format:check、重新產生 OpenAPI 型別並比對、npm run build 均通過。npm test 以 ChromeHeadless 執行 192 個測試，全數通過。 |
| 真實瀏覽器 | `test/browser/run.sh` 使用正式前後端、MariaDB、含憑證驗證的模擬 LDAP、SNMP 與 Mailpit，最終程式在兩個全新隔離環境中均通過 13 個 Chromium 流程。過程曾因寬鬆標題定位失敗，另一次擷取到登記成功後的舊回應重開已關閉的 Sheet，阻擋下一筆操作。已加入確切定位、關閉時失效處理及刻意延後回應的回歸測試，再從全新環境執行。 |
| 建置與部署 | HTTP 與 HTTPS Compose 設定均可解析。用最終來源建置本機映像並啟動隔離的 HTTP Compose，健康端點及首頁皆回 200，資料庫顯示 connected。驗證後移除專用容器、網路與 volume。HTTPS 覆寫在本輪驗證範圍為設定解析。 |
| 安全掃描 | OSV 重掃 Go 與兩個 npm 鎖檔、npm audit 及含開發相依的 Trivy 皆為 0 筆。CodeQL 的 Go、JS/TS、Actions security-extended 分析均為 0 筆，actionlint 通過。Semgrep 留 1 筆 Cookie Secure 條件提示；Gitleaks 命中 10 筆 README 與測試樣本。已記錄分流理由並產出 SPDX 及 CycloneDX 清單。 |
| 證據界線 | 頁面截圖有 12 種畫面狀態，含工作臺與衝突標示的修正後版面；測試信含已合併催認及最後一次管理員副本。上述數量均無法代替 Outlook、Gmail、Apple Mail 或 Cisco 實機結果。 |

## Comments

本次以 107a4df 加本機修改為交付工作樹。既有的郵件加寬與通知表格修改已一併參與測試。以下條件由測試環境驗證，現場判定由第 35、36 張追蹤。

- 升級舊資料時，仍落在可納管範圍內的記錄遷移到正確網段；修復遷移不會自動刪除既有登記。遇到原本已在範圍外的舊資料，應先預覽並核對登記及稽核明細，再確認範圍變更。無從證明的舊離線起點從升級時保守起算，舊 MAC 來源時間無證據時不回填。
- 連線設定與 Secret 一起提交。原使用明文 LDAP 的園區升級前須準備可信任的 LDAP TLS 服務與憑證；管理員可用本機帳號登入更新設定。SMTP 已接受但未能寫入去重結果時，依安裝文件的「到期催認的投遞結果待核對」處理。
- 11 月的 GitHub Actions 及舊效能數字保留在歷史報告。本表記錄發布前本機工作樹的結果。遠端 CI 與合併提交請以發布 PR 及 GitHub Release 的標籤為準。
