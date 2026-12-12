# Würzburg 選用 HTTPS / TLS 部署指南

預設的 `infra/docker-compose.yml` 僅提供 HTTP 連線（供內部實驗室快速啟動）。在正式或非完全受信任的內網環境中，建議掛載此選用的 Nginx 反向代理設定進行 TLS 終止，保護組織帳號密碼、SNMP 憑證與工作階段 Cookie。

## 1. 準備憑證

倉庫內**不包含**任何憑證或私鑰檔案。請將組織核發之憑證與私鑰放入 `infra/certs/`（已被 `.gitignore` 排除）：

- 憑證檔案：`infra/certs/wurzburg.crt`（需包含完整憑證鏈）
- 私鑰檔案：`infra/certs/wurzburg.key`

或透過環境變數指定主機上的其他路徑：
- `WURZBURG_TLS_CERT_PATH`
- `WURZBURG_TLS_KEY_PATH`

### 產生測試用自簽憑證（僅供測試／實驗室）

```sh
mkdir -p infra/certs
openssl req -x509 -nodes -days 365 -newkey rsa:2048 \
  -keyout infra/certs/wurzburg.key \
  -out infra/certs/wurzburg.crt \
  -subj "/CN=wurzburg.local" \
  -addext "subjectAltName=DNS:wurzburg.local,IP:127.0.0.1"
```

## 2. 啟用 HTTPS

從儲存庫根目錄操作，使用 Docker Compose v2.24 以上版本。HTTPS 沿用 `infra/.env` 的 `WURZBURG_IMAGE`；硬化版設定的預設標籤是 `v0.2.0`，不是已發布的證明。先確認目標映像已核准且可拉取，再啟動三個服務。

| `infra/.env` 變數 | 預設值 | 用途 |
|---|---|---|
| `WURZBURG_HTTPS_HTTP_PORT`／`WURZBURG_HTTPS_PORT` | `80`／`443` | 主機的 HTTP 轉址埠與 HTTPS 對外埠 |
| `WURZBURG_TLS_CERT_PATH`／`WURZBURG_TLS_KEY_PATH` | `./certs/wurzburg.crt`／`./certs/wurzburg.key` | 伺服器憑證鏈與私鑰。相對路徑以 `infra/` 為基準 |
| `WURZBURG_PROXY_SUBNET` | `172.31.250.0/29` | 代理專用網段，不能與主機現有路由或 Docker 網路重疊 |
| `WURZBURG_PROXY_IP_RANGE` | `172.31.250.4/30` | 上述網段內供動態配置的範圍 |
| `WURZBURG_PROXY_NGINX_IP` | `172.31.250.2` | Nginx 固定位址：須在網段內、動態範圍外，且不能是閘道或廣播位址 |

RHEL 9 等啟用 SELinux 的主機，請確認單檔掛載已有相符的標籤及最小讀取權限。覆寫檔內附 `bind.selinux: Z` 的私人標籤說明；不要為了讓容器能啟動而放寬私鑰權限或關閉 SELinux。

```sh
az acr login --name logicalis
docker compose --env-file infra/.env -f infra/docker-compose.yml -f infra/docker-compose.https.yml pull
docker compose --env-file infra/.env -f infra/docker-compose.yml -f infra/docker-compose.https.yml up -d
```

啟用後的效果：
1. `app` 容器停止對主機直接開放 8080 埠，只能透過內部網路的 `nginx` 存取。
2. `nginx` 容器監聽 80 與 443 埠（主機埠可透過 `WURZBURG_HTTPS_HTTP_PORT` 與 `WURZBURG_HTTPS_PORT` 調整），並將所有 HTTP 請求轉址（301）至設定的 HTTPS 主機埠。
3. 後端在直接 TLS 連線，或可信任的 Nginx 送來 `X-Forwarded-Proto: https` 時，才對 Cookie 加上 `Secure`。登入頁的明文警告則看**瀏覽器目前網址**是否為 `https:`；它不讀代理標頭。
4. `nginx` 與 `app` 之間另建專用網路 `wurzburg-proxy-net`（預設 `172.31.250.0/29`），`nginx` 固定使用 `172.31.250.2`，`app` 的 `WURZBURG_TRUSTED_PROXIES` 自動設為這個位址。`app` 只採信它送來的 `X-Real-IP`／`X-Forwarded-For`，登入限流與稽核紀錄才會看到實際的客戶端 IP；其他來源自帶的這些標頭一律忽略。
   - 若網段重疊，請改用部署端已核對可用的網段，並**一起**設定上表的網段、動態範圍及固定位址。不要刪除其他服務的網路。
   - 內附 Nginx 以直接對端位址覆寫來源標頭。若前置負載平衡器，預設記錄的是平衡器位址；只擴大 `app` 的可信任代理清單並不能還原原用戶端位址。

## 3. 從用戶端檢查 TLS 與服務就緒

用瀏覽器開啟正式的 HTTPS 主機名稱，檢查憑證有效期、主機名稱與信任鏈。也可用 `curl --cacert campus-root.crt https://ip.example.com/api/v1/health` 驗證（換成實際主機名稱、埠與信任根）。資料庫已連線時預期 `200` 且 `database` 為 `connected`；`/healthz` 只能證明程序存活。不要使用 `-k` 代替憑證驗證。

## 4. 更換網站憑證

先備份目前可用的憑證鏈與私鑰並限制存取。在維護流程中確認新憑證與私鑰配對且主機名稱正確，不要輸出私鑰。若更新方式讓容器能讀到原掛載路徑的新內容，先測試設定，再通知主程序重載：

```sh
docker compose --env-file infra/.env -f infra/docker-compose.yml -f infra/docker-compose.https.yml exec -T nginx nginx -t && \
  docker compose --env-file infra/.env -f infra/docker-compose.yml -f infra/docker-compose.https.yml exec -T nginx nginx -s reload
```

重載成功時新工作程序接手請求，舊工作程序處理完現有連線後退出。從用戶端**新開連線**核對新憑證與就緒狀態。預設是單檔掛載：若在主機以重新命名或切換連結替換檔案，容器可能仍讀到舊檔。此時應在維護時段用同兩份 Compose 檔執行 `up -d --no-deps --force-recreate nginx` 重新掛載；單一代理重建可能短暫中斷，不能宣稱零中斷。若檢查失敗，保留或恢復上一組可用的憑證，不要以失敗設定重載。

## 5. 停用並切回預設 HTTP

```sh
docker compose --env-file infra/.env -f infra/docker-compose.yml -f infra/docker-compose.https.yml down
docker compose --env-file infra/.env -f infra/docker-compose.yml up -d
```
