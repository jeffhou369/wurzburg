# 07 — 容器建置、Compose／Nginx 硬化與 CI／ACR Release 工作流程

Status: ready-for-agent
Blocked by: 01, 02

## 要做什麼

全面硬化容器建置衛生、Docker Compose 與 Nginx 正式部署設定、RHEL 9 SELinux 與 Compose v2.24+ 相容性，並補齊 CI Quality Gate、HTTPS 容器端到端冒煙、映像安全掃描與自動發佈 ACR 工作流程。

1. **`.dockerignore` 與 `Dockerfile` 硬化**：
   - 建立儲存庫根目錄 `.dockerignore`，排除 `.git`、`**/.env*`、`infra/certs`、`*.key`、`*.pem`、`**/node_modules`、`src/frontend/.angular`、`src/frontend/dist`、`.playwright-cli`、`.project-memory`、`test/browser/test-results` 等，避免機敏外洩與跨平台宿主機相依覆蓋。
   - `Dockerfile` 全部基礎映像（Node、Go、Alpine）鎖定 `@sha256` 摘要；將容器 `HEALTHCHECK` 導向 Readiness 端點 `GET /api/v1/health`（資料庫故障時標示 unhealthy）。
2. **Docker Compose 與 Nginx 正式硬化**：
   - `infra/docker-compose.yml` 與 `infra/docker-compose.https.yml`：
     - 鎖定 `mariadb` 與 `nginx` 基礎映像至 `@sha256` 摘要，預設發佈映像標籤對準 `v0.2.0`。
     - `WURZBURG_DB_PASSWORD` 與 `WURZBURG_DB_ROOT_PASSWORD` 改為必填（`${VAR:?錯誤訊息}`），移除開發用預設弱密碼。
     - 加入選用園區額外 CA 掛載與 `WURZBURG_EXTRA_CA_FILE` 設定（標註與相容 RHEL 9 SELinux `:ro,Z` 與 Compose v2.24+）。
     - 為 `app`、`db`、`nginx` 加入日誌輪轉（`json-file` `max-size`／`max-file`）、容器權限硬化（`security_opt: [no-new-privileges:true]`、`cap_drop: [ALL]` 搭配必要最小能力）、記憶體／CPU 資源上限。
     - 資料庫專屬內部網路設 `internal: true`；為 `nginx` 加上 `healthcheck`。
   - `infra/nginx/default.conf.template`：補齊安全標頭（HSTS、Content-Security-Policy、X-Frame-Options、X-Content-Type-Options、Referrer-Policy）與合適的快取／代理逾時配置（避免覆蓋後端 `no-cache`／`no-store` 標頭）。
   - 更新 `infra/.env.example`：補全 `WURZBURG_TRUSTED_PROXIES`、`WURZBURG_EXTRA_CA_FILE` 與全部 6 個 HTTPS 覆寫環境變數，並移除任何佔位弱密鑰誘導。
3. **CI、資安掃描與 ACR Release 工作流程**：
   - 更新 `.github/workflows/code-quality.yml`：
     - `Code Quality gate` 明確驗證 `detect` job 成功（避免 `detect` 失敗被略過誤判綠燈）。
     - 後端測試加上 `-timeout` 防止無窮卡死；前端與瀏覽器 job 固定 Node `22`（與 `Dockerfile` 一致）；為 `test/browser/package-lock.json` 加上依賴快取；清除過時註解。
     - 新增 Docker 映像建置與 HTTPS Nginx 覆寫容器端到端冒煙驗證（含健康檢查、登入、`Secure` Cookie、安全標頭與快取標頭驗證）。
   - 更新安全掃描工作流程：為 Trivy 補上建置後容器映像 OS 層掃描；新增排程（`schedule`）定期 CVE 掃描；新增 `.github/dependabot.yml` 追蹤 Go、npm、GitHub Actions 與 Docker 依賴。
   - 新增 `.github/workflows/release-acr.yml`：推送 `v*` tag 時自動建置正式映像、執行 Trivy 映像檢查並推送至 Azure Container Registry（`logicalis.azurecr.io/wurzburg/web`）。
   - 所有新增與既有 GitHub Actions 嚴格維持 40 字元 commit SHA 鎖定與最小權限原則。

## 驗收條件

- [ ] `.dockerignore` 生效，`docker build` build context 不含 `.env`、私鑰、`.git` 與宿主機 `node_modules`
- [ ] `Dockerfile` 與兩份 Compose 檔所有基礎映像均鎖定 `@sha256`；未設資料庫密碼時 `docker compose config` 立即報錯
- [ ] HTTP 與 HTTPS 兩套 Compose 均通過 `docker compose config --quiet` 與實際容器啟動端到端冒煙（含 Nginx TLS、安全標頭、`HEALTHCHECK` 與 `WURZBURG_EXTRA_CA_FILE` 掛載驗證）
- [ ] `.github/workflows/*.yml` 全數通過 `actionlint`，所有 `uses:` 均鎖定 40 字元 SHA，且 `gate` 涵蓋 `detect` 與容器冒煙

## Comments

## 參考

- `docs/plan/prod-readiness.md`（決策 D-2、D-3、D-4、D-8）
- `infra/docker-compose.yml`、`infra/docker-compose.https.yml`、`infra/nginx/default.conf.template`
- `.github/workflows/code-quality.yml`
