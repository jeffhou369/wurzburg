# Würzburg 專案掃描、程式碼審查與 MVP 落差盤點

**歷史審查快照**　下列缺口為修正前的發現。處置、驗證與後續人工核定見[最終工作清單](../task/mvp/43-review-remediation.md)。

2026-12-01，Asia/Taipei。**建議先處理可能誤刪登記、擴大批次操作範圍、覆寫擁有者及降低郵件傳輸保護的問題，再簽核 MVP。** 42 張工作項目中，39 張標為 `resolved`。第 24 張已勾選全部驗收，但現有路由、API 契約與畫面都缺少其中兩個操作。

## 查核版本與掃描

- **主要審查對象**為本機 `fix/mail-layout-width` 的工作樹。基準 `43eab1b`，掃描時有 321 個追蹤檔及 1 個未追蹤的郵件版面測試。11 個追蹤檔有修改。規格來源為 `docs/plan/dev-spec.md`、`mvp-spec.md`、`data-model.md`、專案 ADR 與 42 張工作項目。下表行號指向本機版本。
- **遠端對照**為直接查詢 GitHub 所得的 `main@107a4df`，比本機基準多兩個提交。PR #12 變更 Dockerfile、Go 與 npm 相依及網段錯誤日誌。本機郵件、通知表格與外殼的未提交修改另計。[PR #12](https://github.com/jeffhou369/wurzburg/pull/12)
- **Codespaces** 查詢回傳 HTTP 404，GitHub CLI 提示目前授權缺少 `codespace` scope。儲存庫沒有同名掃描指令。本次實際執行地點為本機與本機隔離容器；另查閱 GitHub Actions 的既有結果。讀取 GitHub Code Scanning 的逐筆開啟警示另回傳 403，因此無法核實 Security 頁籤當下的告警總數。

| 檢查 | 本次結果 |
| --- | --- |
| OSV-Scanner 2.7.1，2026-12-01 查詢 | 逐版掃描 Go 模組與兩個 npm 鎖檔。本機 5 個套件命中 5 筆公告，遠端 2 個套件命中 2 筆；瀏覽器測試專案的鎖檔均未命中。採版本比對，未分析弱點函式是否在產品中可達。 |
| Trivy 0.76.2，工作樹檔案系統 | 以當日下載的資料庫執行弱點、設定及 Secret 掃描。命中 Go 相依 `GO-2026-5932`、Dockerfile 缺 HEALTHCHECK `DS-0026`。此模式預設排除開發相依，npm 部分以 OSV 補查；未掃描執行中的容器。 |
| Semgrep，工作樹靜態分析 | Go、TypeScript、Dockerfile 規則集共執行 123 條規則，掃描 144 檔，工具的排除模式略過 53 檔。5 筆提示包括 Cookie Secure 1 筆、未明訂 TLS 最低版本 4 筆。Cookie 實作有依 HTTPS 設定 Secure 的分支；4 個 TLS 設定位置採用執行環境預設值。這 5 筆提示未單獨列為已證實的產品漏洞；下方 STARTTLS 問題有獨立的寄信流程證據。 |
| Gitleaks 8.30.0 | 工作樹命中 10 筆 generic-api-key，分布於 9 個後端測試檔及 README 金鑰範例。本機 Git 所有 refs 的 45 個提交命中 16 筆，路徑亦為測試與 README，含同一範例的不同版本。未發現可據此確認的正式憑證外洩；這項檢查與第 40 張執行期 Secret 掃描涵蓋的管道不同。 |
| 本機程式檢查 | `gofmt -l src/backend` 無輸出，`git diff --check` 通過。以 TypeScript 5.9.3 分別對 app 與 spec 執行 `tsc --noEmit` 通過；工作樹快照在無外網、唯讀來源的 Linux/arm64 容器，以 Go 1.27.3 執行 `go test -short -count=1 ./...` 全數通過，14 個套件有測試結果。未在此快照重跑完整 Go race／Testcontainers、Angular ChromeHeadless 或 Playwright。 |
| GitHub Actions，本機基準 | CodeQL、Trivy、SBOM 成功；OSV、Code Quality 失敗。後端品質與測試、前端品質與測試均成功。瀏覽器流程 2 通過、1 失敗，後續 7 項未執行。側欄實測 264.00000762939453px，斷言要求精確等於 264px。本機工作樹仍有相同斷言，見 [test/browser/flows/key-flows.spec.ts:208](../../test/browser/flows/key-flows.spec.ts#L208)。建議容許次像素誤差並等待動畫完成。[Code Quality](https://github.com/jeffhou369/wurzburg/actions/runs/43730031185) · [OSV](https://github.com/jeffhou369/wurzburg/actions/runs/43730031443) |
| GitHub Actions，遠端 main | 合併 PR #12 當時 Code Quality、CodeQL、OSV、Trivy、SBOM 五項成功。這批結果涵蓋該提交與當時的公告資料庫。本機未提交修改另需驗證。[Code Quality](https://github.com/jeffhou369/wurzburg/actions/runs/45811412226) · [CodeQL](https://github.com/jeffhou369/wurzburg/actions/runs/45811412184) · [OSV](https://github.com/jeffhou369/wurzburg/actions/runs/45811412787) · [Trivy](https://github.com/jeffhou369/wurzburg/actions/runs/45811412593) · [SBOM](https://github.com/jeffhou369/wurzburg/actions/runs/45811412174) |

### 當日相依套件命中明細

| 套件 | 本機 | 遠端 main | 優先處置 |
| --- | --- | --- | --- |
| cross-spawn 7.0.6 | 命中 | 命中 | 公告為 Critical，npm 鎖檔標記為開發相依。盤查建置／工具鏈使用路徑，更新至修正版本 7.1.0 並重跑建置。[公告](https://osv.dev/vulnerability/GHSA-ghv9-86vm-4v8m) |
| engine.io 6.6.11 | 命中 | 命中 | 公告為 High，npm 鎖檔標記為開發相依。更新至修正版本 6.6.12 並重跑前端測試。[公告](https://osv.dev/vulnerability/GHSA-v775-f652-7rv6) |
| glob 13.0.7 | 命中 | 未命中 | 本次公告為 Moderate。遠端鎖檔已避開當日命中版本。[公告](https://osv.dev/vulnerability/GHSA-qxr8-q827-836c) |
| minimatch 10.2.6 | 命中 | 未命中 | Moderate。遠端已調整相依版本。[公告](https://osv.dev/vulnerability/GHSA-g3hv-75wg-m249) |
| golang.org/x/crypto v0.58.0 | 命中 | 未命中 | 遠端已升至 v0.59.0；Trivy 和 OSV 均辨識出本機版本。[公告](https://osv.dev/vulnerability/GO-2026-5932) |

## Code Review：資料與權限一致性

下列為原始碼可以定位的條件與後果。「優先」按對本產品的操作影響排序，與套件公告的嚴重度各自計算。併發及故障分支由程式流程判讀，未在正式環境或實體設備重現。

| 優先 | 條件與影響 | 本機程式位置 | 修正及驗收方向 |
| --- | --- | --- | --- |
| 高 | **刪除預覽使用過期的網段歸屬。** 已登記 IP 原屬納管 /16，之後手動新增涵蓋它的納管 /24。新增只寫網段，後續看到既有 IP 也未改其 subnet_id。把 /16 改為不納管可能刪掉仍應由 /24 管理的登記；改動 /24 則可能漏算。違反第 12、24 張及開發規格 §3.2–3.3。 | [subnets/scope_views.go:284](../../src/backend/internal/subnets/scope_views.go#L284)、[reconciliation/service.go:392](../../src/backend/internal/reconciliation/service.go#L392)、[subnets/scope_state.go:34](../../src/backend/internal/subnets/scope_state.go#L34)、[subnets/scope_preview.go:34](../../src/backend/internal/subnets/scope_preview.go#L34) | 在同一筆交易以變更後最長前綴決定歸屬與刪除清單。兩種取消納管順序都要比對預覽、登記及稽核明細。 |
| 高 | **批次操作可能超出確認範圍。** 全選已顯示的搜尋結果後，改寫或清空搜尋字但未套用，畫面與確認筆數仍舊；批次釋放與匯出卻讀取輸入中的條件。管理員的操作尤其可能影響其他擁有者。第 15、26、27 張。 | [workbench.page.ts:133,1112,1269](../../src/frontend/src/app/features/workbench/workbench.page.ts#L133)、[iprecords/handler.go:645](../../src/backend/internal/iprecords/handler.go#L645) | 保存已套用及已勾選的條件，用同一份條件顯示筆數、確認與送出；驗收未套用、換頁及回應順序顛倒。 |
| 高 | **登記及編輯的擁有者檢查與寫入分開。** 兩人同時登記同一 IP 可都收到成功；管理員改派時，原擁有者較早通過的編輯也可能寫進新擁有者的紀錄。第 18、27 張、ADR 0012。 | [iprecords/handler.go:605,623,741,753](../../src/backend/internal/iprecords/handler.go#L605) | 每筆在交易中鎖定並重驗擁有者，將異動、去重與稽核一起提交；驗收雙人同時登記及編輯撞上改派。 |
| 高 | **最後一位管理員的保護有競態。** 僅剩兩位時，兩筆停用操作可同時讀到「有兩位」，各自寫入後變成零位。第 07 張、故事 135。 | [accounts/handler.go:511,521](../../src/backend/internal/accounts/handler.go#L511) | 以可序列化的檢查與更新保留至少一人，驗收兩筆停用只有一筆成功。 |
| 高 | **選擇 STARTTLS 仍可能明文寄信。** 未設 SMTP 認證時，若伺服器沒有宣告 STARTTLS，程式仍繼續寄出含 IP、備註與收件資料的通知。第 19 張。 | [mailer/smtp.go:216,231](../../src/backend/internal/mailer/smtp.go#L216) | 強制 STARTTLS 模式下，伺服器未提供必要功能即將寄送記為失敗。補測未提供、協商失敗與成功三種結果。 |
| 高 | **啟停交換器會覆寫無關設定。** 前端只傳部分欄位，後端將省略的埠、逾時還原為 161／3000，並以空值覆寫標籤、備註。使用非預設埠的設備重新啟用後可能停止採集。第 09 張。 | [switches.page.ts:686](../../src/frontend/src/app/features/switches/switches.page.ts#L686)、[switches/handler.go:249,255,399](../../src/backend/internal/switches/handler.go#L249) | 啟停僅變更 enabled；以自訂埠、逾時與備註做啟停往返驗收。 |
| 高 | **自動清除起算日過早。** 查詢以最後見到時間判斷保留期限。VRF 長期讀取失敗時觀測仍保留在線，後來才確認離線，未登記 IP 卻可能立即符合刪除條件。第 14 張及開發規格 §3.7 要求離線超過清除天數。 | [purge/service.go:62](../../src/backend/internal/purge/service.go#L62)、[reconciliation/service.go:682,709](../../src/backend/internal/reconciliation/service.go#L682) | 保存實際轉離線時間；補測長期讀取失敗、恢復後剛離線、達保留期三個時點。 |
| 高 | **驗證與帳號歸屬可能使用不同驗證來源。** 登入處先讀 active_auth_source，驗證模組再讀一次；若正好切換 AD／RADIUS，同名帳號可能經新來源驗證、卻依舊來源找帳號並建立工作階段。 | [accounts/handler.go:223,234,254](../../src/backend/internal/accounts/handler.go#L223)、[authsource/manager.go:29](../../src/backend/internal/authsource/manager.go#L29) | 同一登入作業取得一份一致的來源設定，使用驗證模組已回傳的 OrgUserInfo.AuthSource 識別帳號；測試切換時兩側同名帳號的隔離。 |
| 高 | **AD 允許群組的判斷可能讓非成員登入。** 設定頁指定群組 DN，後端卻也接受字串包含關係。此外，讀取允許群組設定的錯誤會被忽略，空值在登入時代表不限制群組。第 21 張明訂非成員必須拒絕。 | [authsource/ad.go:100,104](../../src/backend/internal/authsource/ad.go#L100)、[authsource/manager.go:55](../../src/backend/internal/authsource/manager.go#L55)、[auth-settings.i18n.ts:27](../../src/frontend/src/app/features/settings/auth-settings.i18n.ts#L27) | 依 LDAP DN 語意精確比較；讀取存取控制設定失敗時中止此次驗證。驗收相似群組及設定讀取失敗。 |
| 中 | **驗證及 SMTP 設定可能部分生效。** 一般設定逐欄寫入且多處忽略錯誤，Secret 最後才存。失敗可能留下新主機配舊密碼，驗證來源也可能先切換才遇到錯誤。一些失敗仍回傳設定頁資料。 | [authsource/manager.go:170](../../src/backend/internal/authsource/manager.go#L170)、[mailer/handler.go:126,138](../../src/backend/internal/mailer/handler.go#L126) | 驗證完整輸入後以一筆交易套用，確認寫入失敗時前一份有效設定仍完整。 |
| 中 | **停用 VRF 後舊的輪詢結果可把觀測寫回。** 排程在讀取前檢查啟用狀態；停用會清觀測，但已在執行的讀取仍可完成整併，該來源後續又不再被輪詢。第 09、11、13 張。 | [scheduler/scheduler.go:319](../../src/backend/internal/scheduler/scheduler.go#L319)、[switches/handler.go:577](../../src/backend/internal/switches/handler.go#L577)、[reconciliation/service.go:310,430](../../src/backend/internal/reconciliation/service.go#L310) | 提交結果時重驗來源啟用狀態或設定版本，讓晚到結果失效。 |

表中 Go 模組路徑相對於 `src/backend/internal/`。前端頁面位於 `src/frontend/src/app/features/` 下對應的功能目錄。

## Code Review：功能缺口與部分實作

| 工作項目 | 已確認的落差與影響 | 程式位置及驗收焦點 |
| --- | --- | --- |
| 07 管理員 | 後端已有管理員清單、建立與停用 API；在目前的前端設定頁與導覽找不到操作入口。 | [accounts/handler.go:75](../../src/backend/internal/accounts/handler.go#L75)、[settings.page.ts:12](../../src/frontend/src/app/features/settings/settings.page.ts#L12)。以管理員從 UI 完成建立、停用及最後一位保護。 |
| 09 交換器及 VRF | 畫面缺完整編輯交換器、修改及停用 VRF 的流程。VRF 新增、更新、刪除的 handler 也未寫入相應稽核，查不到誰改了讀取來源。 | [switches.page.ts:98](../../src/frontend/src/app/features/switches/switches.page.ts#L98)、[switches/handler.go:522,563,605](../../src/backend/internal/switches/handler.go#L522)。驗收 UI、API 與不含憑證的稽核明細。 |
| 09 VRF 異動一致性 | 停用時先以交換器及 VRF 雙重條件更新，未檢查異動筆數，接著單以 VRF ID 清除觀測。兩個 ID 不相屬或更新失敗時，也可能清除仍啟用來源的觀測。更新 SNMP 憑證的加密／寫入錯誤也可能被略過。 | [switches/handler.go:409,563,570,578](../../src/backend/internal/switches/handler.go#L409)。在交易中驗證同一筆來源、檢查更新結果才清理，失敗應保留舊狀態並回報。 |
| 12、13 來源及閘道 | 來源消失以整輪成功結果的 CIDR 聯集計算。一個 VRF 失敗、另一個回報不同網段時，仍存在的來源可被標示消失；成功但全部回空時反而略過更新。閘道只新增或更新，移除的舊介面位址日後當一般主機用時仍遭排除。 | [subnets/scope_discovery.go:61,73,86](../../src/backend/internal/subnets/scope_discovery.go#L61)、[subnets/resolver.go:124](../../src/backend/internal/subnets/resolver.go#L124)。依來源更新成功快照，保留失敗來源，處理空快照與閘道改址。 |
| 12、13 未定前綴 | 原本未知的位址，後來落入待檢視、不納管或閘道範圍時，仍可能在未定前綴清單。清理只涵蓋可建立 IP 紀錄的位址。 | [reconciliation/service.go:345,358](../../src/backend/internal/reconciliation/service.go#L345)、[subnets/scope_views.go:227](../../src/backend/internal/subnets/scope_views.go#L227)。分別驗收「網段已知」與「允許建立 IP 紀錄」。 |
| 15、26、27 工作臺 | 後端已支援交換器篩選，前端篩選器與網址未提供此條件；批次操作結果 API 已回逐筆 IP／失敗原因，畫面只報成功與略過筆數。 | `workbench.filters.ts`、[workbench.page.ts:149,1306,1329,1352](../../src/frontend/src/app/features/workbench/workbench.page.ts#L149)、[iprecords/handler.go:83,684](../../src/backend/internal/iprecords/handler.go#L83)。驗收畫面、網址、匯出與批次條件一致，並可查看逐筆失敗。 |
| 16 儀表板 | 統計失敗 VRF 時只過濾 VRF 本身。曾讀取失敗的交換器停用後，其 VRF 仍可能被計入，造成其餘設備本輪均成功卻顯示失敗。 | [dashboard/handler.go:66](../../src/backend/internal/dashboard/handler.go#L66)。以本輪實際採集對象或記錄計算。 |
| 19、28–30 通知頁 | 重設最後一頁僅存的一筆去重狀態後，仍取原頁並顯示空狀態，其他頁的資料無法用分頁列到達。載入失敗只停止讀取提示；快速切換篩選時較早的回應可能覆蓋新清單。 | [notifications.page.ts:164,449,459,479,502](../../src/frontend/src/app/features/notifications/notifications.page.ts#L164)。驗收 51 筆資料、最後一頁重設、斷線與交錯回應。 |
| 21 AD 傳輸 | 開發規格 §5 與卡 21 要求 LDAPS；實作也允許 ldap:// 關閉 StartTLS，此時查詢帳密與使用者 Bind 走明文。安裝文件把加密列為建議。 | [authsource/ad.go:54,58,69,115](../../src/backend/internal/authsource/ad.go#L54)、[docs/install.md:232](../install.md#L232)。正式環境應強制經驗證的 TLS，並明定隔離模擬環境的需求。 |
| 24 破壞性操作 | **缺修改／擴大既有排除範圍、刪除手動網段的 API 與預覽確認流程。** 前端也缺修正 CIDR 的操作，該項已有後端。工作卡第 14、20、37 行將這些操作列入範圍及驗收。 | [subnets/scope_handler.go:94](../../src/backend/internal/subnets/scope_handler.go#L94)、[docs/api/resources/subnets.yaml:286](../api/resources/subnets.yaml#L286)、[subnets.page.ts:205,616,672](../../src/frontend/src/app/features/subnets/subnets.page.ts#L205)。補齊操作、預覽、確認、逐筆稽核及瀏覽器驗證。 |
| 25、31 衝突 | 詳情依現存 ARP 觀測取每個 MAC 的來源與時間。同一 VRF 換 MAC 時會覆寫原觀測且沿用建立時間，可能遺失原 MAC 來源、把新 MAC 首見日期顯示得過早。UI 未呈現逐 MAC 首見／最近時間；清單只取預設 50 筆且無換頁入口。 | [reconciliation/service.go:325](../../src/backend/internal/reconciliation/service.go#L325)、[conflicts/handler.go:47,171](../../src/backend/internal/conflicts/handler.go#L47)、[conflicts.page.ts:100,305](../../src/frontend/src/app/features/conflicts/conflicts.page.ts#L100)。以歷次來源變化及 51 筆衝突驗收。 |
| 30 到期催認 | SMTP 失敗跨過下一輪後，只計算今天的輪次，先前未成功的輪次被跳過。另在 SMTP 成功後，寫入去重或提交失敗仍累加寄出筆數並回成功，下次可能重寄。 | [notifications/service.go:588,608,750,755,769](../../src/backend/internal/notifications/service.go#L588)。驗收跨輪失敗及寄後持久化失敗，設計可辨識「已寄但登記失敗」的處置。 |
| 30 園區日期 | 以兩個當地午夜相減再除以 24 判斷相差幾天，設定使用夏令時間的園區跨越 23 小時日可能提早或延後進入催認輪次。與台北測試資料無關。 | [notifications/service.go:577](../../src/backend/internal/notifications/service.go#L577)。對日曆日期計數，加入夏令時間切換兩側的驗收。 |
| 32 設定精靈 | 完成後重開直接恢復第 5 步，介面無法回到先前略過的步驟；從第 5 步恢復也未自動載入網段。儲存完成進度失敗仍以完成結果關閉對話框。 | [setup-wizard.dialog.ts:75,599,917,1222,1230](../../src/frontend/src/app/features/settings/setup-wizard.dialog.ts#L75)。以「略過 → 完成 → 重開 → 補設」及最後一步儲存失敗驗收。 |
| 跨頁面時間 | 通知用瀏覽器時區；稽核、交換器與衝突頁固定台北。當園區設定或操作人所在時區不同，同一事件可能顯示不同時間。資料模型要求使用園區時區。 | [docs/plan/data-model.md:31](../plan/data-model.md#L31)、[notifications.page.ts:523](../../src/frontend/src/app/features/notifications/notifications.page.ts#L523)、[audit.page.ts:241](../../src/frontend/src/app/features/audit/audit.page.ts#L241)、[switches.page.ts:770](../../src/frontend/src/app/features/switches/switches.page.ts#L770)、[conflicts.page.ts:346](../../src/frontend/src/app/features/conflicts/conflicts.page.ts#L346)。共用以園區設定格式化的函式。 |
| 35 鍵盤操作 | 工作臺排序、開啟 IP 詳情、開啟衝突裁決僅在 th／tr 綁定點擊。鍵盤使用者沒有可取得焦點的對應操作。 | [workbench.page.ts:274,298](../../src/frontend/src/app/features/workbench/workbench.page.ts#L274)、[conflicts.page.ts:45](../../src/frontend/src/app/features/conflicts/conflicts.page.ts#L45)。加入可聚焦的按鈕，以 Tab、Enter、Space 驗收。 |

## 工作項目與驗收現況

| 卡號 | 目前可採信的證據與待辦 |
| --- | --- |
| 01–06 | 已有 Compose 骨架、SNMP 範例、外殼、SQL 遷移、OpenAPI 與共用機制。第 02 張資料來自文件與公開範例，實機條件歸第 36 張；第 03 張已實作深色切換，開發規格 §11 仍把深色列在 Beta，應同步記錄已提前交付的範圍。 |
| 07–14 | 登入、稽核、採集、輪詢、範圍與整併已有程式及整合測試。管理員保護、VRF、網段歸屬、來源消失及清除期限仍有上列缺口。 |
| 15–23 | 工作臺、儀表板、本地 OUI、登記、郵件、HTTPS、AD、RADIUS 與 NX-OS 均有對應模組。UI 入口、時區、設定寫入、SMTP 模式與實機相容性另見上表及第 36 張；出貨 OUI 檔含 17 條前綴，可離線匯入替換。 |
| 24–32 | 四類破壞性操作尚未齊備；其餘功能在批次目標、衝突詳情、催認重試及精靈重開有具體差距。功能存在與工作卡全部驗收之間仍有上述差異。 |
| **33，ready-for-agent** | 兩項未勾：逐張處理第 07–32 張 Comments 並留下處理結果；將範圍外問題分立工作項目。39–42 已交付。第 41 張另留下四個觀察，見下節。這份盤點未修改各卡狀態或代為結案。 |
| 34，resolved | 安裝及維運文件已存在，待第 35、36 張依實測回填郵件相容性、交換器版本與 ARP 逾時。 |
| **35，ready-for-human** | 5 項未勾；卡片列第 33 張為前置。待實際檢查未登記彙整、每週總表與到期催認在 Outlook 桌面、Gmail 網頁／手機、Apple Mail 的版面、連結與純文字；並完成全頁面四種寬度、鍵盤、對比及缺失追蹤。本機未提交的 900px 郵件改動也須納入。 |
| **36，ready-for-human** | 7 項未勾。需 IOS-XE、NX-OS、v2c／v3 與非全域 VRF 驗證，記錄型號、版本、介面名稱、secondary 位址、虛擬閘道、ARP 逾時與讀取耗時，納入去識別化樣本並回填安裝文件。 |
| 37–40 | 已有共用去重鍵與 SQL 工具、CI、契約檢查、Secret 掃描。第 39 張原留待共用路由組裝，已在第 41 張以 internal/app 收斂。第 40 張的成功紀錄涵蓋測試實際執行且已登錄樣本的管道。 |
| 41–42 | 13 個服務情境與真實後端 Playwright 流程已有程式及 CI 紀錄。LDAP 使用 AD 形狀的 OpenLDAP；RADIUS 有 UDP 測試，未納入 13 情境；SMTP 情境使用無加密的隔離 Mailpit。STARTTLS／SMTPS、實體 AD／交換器、真正郵件客戶端，以及本機未提交修改的完整 CI 都需分開認定。 |

### 已知觀察與待決策

- 第 41 張記錄的四項仍可在程式中定位。直連稽核來源可能包含埠號、信任代理轉送時則只含 IP；單筆 VRF 採集失敗可由 DB／API 查詢但缺對應應用程式日誌；未具擁有權的單筆編輯遇到無效信箱時先回 422；ifName 及備援 ifDescr 讀取失敗時，後續位址表與 ARP 成功仍可將該輪列為成功。前三項由第 33 張決定處置，第四項亦須納入第 36 張的實機觀察。
- 第 33 張規模測試已有 50 台／200 VRF／25,000 IP、真實 MariaDB、採集器替身的歷史數據。首次落地 10.171 秒、穩態 4.657 秒；尚待量測的環節是實體 SNMP 網路往返與設備負載。[規模測試紀錄](review-fixes-2026-11-12.md)
- 開發規格 v0.1 仍待 Jeff 審閱，含標記 ※ 的細節。Q-10 的備份文件、Q-16 的唯讀稽核角色暫依 SA 建議。深色主題已由後續工作提前交付；其他明列 Beta 或範圍外的功能不列入 MVP 缺失。
- 本機未提交的主要變更為 900px 郵件外框、通知表格欄寬與捲動、全站工作區取消 1360px 上限及相應測試。未追蹤檔 `src/backend/internal/mailer/layout_width_test.go` 是驗證的一部分。第 19 張有舊版與新版的歷史記錄，第 35 張仍需真實郵件客戶端結果。

## 建議收斂順序

1. 從已含 PR #12 的基準整合，保留本機工作成果；一併處理當日兩筆開發相依公告，驗收實際待交付的提交。
2. 優先處理網段刪除、批次範圍、登記與管理員競態、驗證來源一致性、清除期限及 SMTP 傳輸。每個修正至少驗收一組異常或交錯順序。
3. 將已勾選但缺功能的項目與既有缺陷分別列入本機工作追蹤，先補第 24 張，並把第 41 張四項觀察逐筆帶回第 33 張。
4. 對整合後提交跑完整 Go race／MariaDB、Angular 元件、Playwright 與安全掃描，之後附上第 35、36 張的人類驗收結果。
