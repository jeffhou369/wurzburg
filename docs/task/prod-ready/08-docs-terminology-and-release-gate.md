# 08 — 文件全面回寫、術語清零、MVP 封存與雙軌登機把關

Status: ready-for-agent
Blocked by: 02, 03, 04, 05, 06, 07

## 要做什麼

於第 02–07 張全數完成後，全面對齊規格與維運文件至 `v0.2.0`、清零全專案 `CONTEXT.md` 禁詞、完成 MVP 工作清單封存修補，並執行 A 軌工程端全量自動化驗證與交付 B 軌企業實網登機簽核包（其中 B 軌為 `ready-for-human` 實網簽收項目）。

1. **規格與設計文件全面回寫**：
   - `docs/plan/dev-spec.md`：更新版本基準至 `v0.2.0`；於第 2 節差異表補列郵件主要外框寬度 900px（對照 PRD 600px）；步驟 1 補列 `public_base_url`；同步到期催認 `delivery_pending` 核對機制；將設定／密鑰提供方式對齊純環境變數（移除未實作的掛載檔宣稱）；補充 `WURZBURG_EXTRA_CA_FILE` 與健康檢查 503 規格。
   - `docs/plan/data-model.md`：補列 `schema_initial_check`、`poll_config_guard` 與 `notification_logs.recipient`（`TEXT`）等遷移後實際結構。
   - `design-system/ip-mgmt/MASTER.md`：修正導覽結構（與單一工作臺入口一致），並依實測狀態更新交付前檢查清單。
2. **安裝手冊、Runbook 與說明文件更新**：
   - `docs/install.md` 與 `infra/HTTPS-README.md`：
     - 補全完整環境變數總表（含 `WURZBURG_TRUSTED_PROXIES`、`WURZBURG_EXTRA_CA_FILE`、6 個 HTTPS 變數與 `WURZBURG_PORT`／`WURZBURG_DB_*`），並統一加附 `--env-file infra/.env`。
     - 補齊園區內部 CA 掛載與更新步驟（含 RHEL 9 SELinux `:ro,Z` 與 Compose v2.24+ 注意事項）。
     - 補齊 **Day-2 運維 Runbook**：`mariadb-dump --single-transaction --routines --triggers` 熱備與搭配 `WURZBURG_SECRET_KEY` 還原演練指令，以及 `nginx -s reload` 零中斷 TLS 憑證重載流程。
     - 說明內嵌完整官方 IEEE OUI 壓縮庫與離線手動更新流程；修正 `HTTPS-README.md` 對登入頁 HTTPS 警告判斷的描述；更新預設映像版本至 `v0.2.0`。
   - `README.md` 與 `AGENTS.md`：同步版本至 `v0.2.0`、對齊純環境變數部署說明、說明 `docs/task/prod-ready/` 硬化追蹤位置與實測驗證範圍。
3. **術語禁詞清零與測試資料出處補齊**：
   - 依 `CONTEXT.md` 全面檢核 `CONTEXT.md`（含第 3 行自身摘要「負責人」→「擁有者」）、`README.md`、`AGENTS.md`、`docs/`、`src/` 與 `test/testdata/`，清零全部 Avoid 禁詞。
   - 補齊 `test/testdata/snmp/README.md` 中各 RFC 與原廠公開範例文件之來源網址（URL），滿足 `dev-spec.md` 出處紀錄規範。
4. **封存 MVP 01–43 工作清單**：
   - 維持 `docs/task/mvp/` 歷史紀錄封存不動，**僅修復 `docs/task/mvp/33-end-to-end-integration.md` 第 30–32 行遭簽核文字誤插截斷之段落**。
5. **雙軌登機把關**：
   - **A 軌（工程端自動驗證，本卡代理執行）**：依 `docs/plan/prod-readiness.md` §3 A-1 至 A-9 執行最終工作樹全量驗證（後端 `gofmt`/`go vet`/`golangci-lint`/`go test -race`、前端 `lint`/`format:check`/`build`/`test`、OpenAPI 型別零差異、`test/browser/run.sh`、Docker build＋HTTPS 冒煙、`actionlint`、安全掃描與禁詞掃描），留存實際指令與結果於本卡 `## Comments` 並更新檢核表狀態，達成 `v0.2.0` 發佈門檻。
   - **B 軌（企業實網登機簽核，`ready-for-human`）**：產出可供現場運維與產品擁有者填寫之實網簽核表單狀態，待實體 Cisco IOS-XE／NX-OS（型號、韌體、去識別化 `.walk`、實機耗時）、Outlook／Gmail／Apple Mail 實開與垃圾信檢核、真實園區 CA 與 DR 演練逐項簽核後，始升版為 `v1.0.0`。

## 驗收條件

- [ ] `docs/plan/dev-spec.md`、`data-model.md`、`install.md`、`HTTPS-README.md`、`README.md`、`AGENTS.md`、`MASTER.md` 全數與 `v0.2.0` 實碼與 9 項定案決策一致
- [ ] 全專案（程式碼介面、郵件範本、核心文件與 `CONTEXT.md`）零 `CONTEXT.md` Avoid 禁詞
- [ ] `test/testdata/snmp/README.md` 已補齊來源網址；`docs/task/mvp/33-end-to-end-integration.md` 損毀段落已修復且其餘 MVP 卡片完整封存
- [ ] `docs/plan/prod-readiness.md` §3 **A 軌（A-1 至 A-9）** 於最終工作樹全數通過並留存實測證據
- [ ] （`ready-for-human` 現場簽收，升版 `v1.0.0` 前置條件）`docs/plan/prod-readiness.md` §3 **B 軌（B-1 至 B-3）** 實體 Cisco 雙平台、三種郵件用戶端、園區 CA 與備份還原演練完成並留存去識別化佐證

## Comments

## 參考

- `docs/plan/prod-readiness.md`（§3 雙軌上線登機檢核表）
- `CONTEXT.md`
- `docs/task/mvp/33-end-to-end-integration.md`
- `docs/task/mvp/35-mail-client-and-design-review.md`、`docs/task/mvp/36-real-device-verification.md`
