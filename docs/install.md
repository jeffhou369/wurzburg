# Würzburg 安裝與維運手冊

本文件專為沒有參與系統開發的安裝人員與系統管理員撰寫，說明如何於單一園區部署、設定與長期維運 Würzburg IPv4 管理系統。

> [!WARNING]
> **資料安全與備份重要聲明**
> - 本系統**不內建自動備份與還原功能**。
> - 刪除 Docker Compose 所管理的具名 volume（`wurzburg-db-data`）將會**永久遺失所有 IP 紀錄、登記資料與稽核紀錄**。
> - 若遺失加密金鑰（`WURZBURG_SECRET_KEY`），資料庫內的 SNMP 憑證、AD 查詢密碼、RADIUS 共用金鑰與 SMTP 密碼將無法解密，必須透過網頁介面**重新輸入所有機敏憑證**。

---

## 1. 部署前提條件

在進行安裝步驟之前，請先確認您的園區網路環境符合下列前提條件：

1. **ARP 來源交換器與 L3 閘道位置**
   - 欲追蹤之各網段的 L3 閘道必須位於 **Cisco IOS-XE** 或 **Cisco NX-OS** 交換器上。
   - 若某個網段的 L3 閘道設在防火牆或非 Cisco 路由器上，本系統無法從交換器取得該網段的 ARP table，因此無法追蹤該網段的位址。
2. **園區 IPv4 位址空間**
   - 單一園區內的 IPv4 位址不得重疊（包含不同 VRF 之間）。
   - 一個園區獨立安裝一套 Würzburg，彼此之間不共用資料。
3. **交換器端唯讀 SNMP 與 VRF 對應設定**
   - 擔任 ARP 來源交換器的設備必須已開啟唯讀 SNMP（支援 SNMPv2c 或 SNMPv3，建議採用 SNMPv3 AuthPriv）。
   - **有使用 VRF 時，交換器端必須先替每個 VRF 設定好 SNMP context 對應**，系統才能依 VRF 讀取設定分別讀取不同 VRF 的 ARP table：

   **Cisco IOS-XE（範例設定）：**
   ```ios
   ! 1. 為指定 VRF 建立 SNMP context（假設 VRF 名稱為 CORP）
   snmp-server context vrf-corp vrf CORP
   ! 2. 若使用 SNMPv3，將群組綁定對應 context（或透過 MIB view 控制）
   snmp-server group READ_ONLY v3 priv context vrf-corp read V1DEFAULT
   ! 3. 若使用 SNMPv2c，設定 community 對應至 VRF context
   snmp-server community YOUR_RO_COMMUNITY@vrf-corp RO
   ```

   **Cisco NX-OS（範例設定）：**
   ```ios
   ! 1. 在 NX-OS 上為目標 VRF 綁定 SNMP context
   snmp-server context vrf-prod vrf PROD
   ! 2. 若使用 SNMPv2c，設定 community 與 VRF context 對應
   snmp-server community YOUR_RO_COMMUNITY group network-operator
   snmp-server mib community-map YOUR_RO_COMMUNITY@vrf-prod context vrf-prod
   ```

---

## 2. 安裝步驟

### 2.1 所需軟體

- Linux 主機（建議 Ubuntu 22.04+ / RHEL 9+ / Debian 12+）或可執行容器之伺服器
- **Docker Engine** 24.0 以上版本
- **Docker Compose** v2.20 以上版本（`docker compose` 指令）

### 2.2 取得程式碼與設定環境變數

1. 取得儲存庫並進入 `infra/` 目錄：
   ```sh
   git clone https://github.com/jeffhou369/wurzburg.git wurzburg
   cd wurzburg/infra
   cp .env.example .env
   ```

2. 產生一組隨機加密金鑰（供 `WURZBURG_SECRET_KEY` 使用）：
   ```sh
   openssl rand -hex 32
   ```

3. 編輯剛建立的 `.env`，依照環境需求填入以下環境變數：

| 環境變數名稱 | 說明 | 是否必填 | 預設值 |
| --- | --- | --- | --- |
| `WURZBURG_IMAGE` | Compose 使用的應用程式映像，可指定版本標籤或完整 digest | 選填 | `logicalis.azurecr.io/wurzburg/web:v0.1.0` |
| `WURZBURG_SECRET_KEY` | 用於 AES-256-GCM 加密儲存資料庫內 SNMP/AD/RADIUS/SMTP 機敏密碼之金鑰（建議 32 位元組以上或 64 字元 Hex） | **必填** | 無（空字串將無法儲存任何 Secret） |
| `WURZBURG_ADMIN_USERNAME` | 首次啟動時自動建立的第一位系統管理員帳號（資料庫已有系統管理員後此變數即不再生效） | 首次必填 | 無 |
| `WURZBURG_ADMIN_PASSWORD` | 第一位系統管理員之初始密碼（須至少 12 個字元；**首次登入改完密碼後請自 `.env` 移除**） | 首次必填 | 無 |
| `WURZBURG_DB_NAME` | MariaDB 資料庫名稱 | 選填 | `wurzburg` |
| `WURZBURG_DB_USER` | MariaDB 應用程式連線帳號 | 選填 | `wurzburg` |
| `WURZBURG_DB_PASSWORD` | MariaDB 應用程式連線密碼 | **建議修改** | `wurzburg_dev_password` |
| `WURZBURG_DB_ROOT_PASSWORD` | MariaDB root 帳號密碼 | **建議修改** | `wurzburg_root_dev_password` |
| `WURZBURG_HTTP_PORT` | 主機對外提供 Web 與 API 之 HTTP 連接埠 | 選填 | `8080` |
| `WURZBURG_CAMPUS_NAME` | 園區顯示名稱（亦可在設定精靈或設定頁動態修改） | 選填 | `Würzburg` |
| `WURZBURG_TIMEZONE` | 園區顯示與排程時區（IANA 格式，資料庫一律存 UTC） | 選填 | `Asia/Taipei` |
| `WURZBURG_ENV` | 執行環境模式（`production` 或 `development`） | 選填 | `production` |
| `WURZBURG_TRUSTED_PROXIES` | 可信任的反向代理位址（IPv4 或 CIDR，逗號分隔）。只有直接連線來源在清單內時，才採信 `X-Real-IP`／`X-Forwarded-For` 作為客戶端 IP（登入限流與稽核紀錄使用）。**不要設成園區網段或 `0.0.0.0/0`**，否則任何人都能偽造來源 IP。使用本專案的 HTTPS 覆寫檔時會自動設定，不需手動填寫；格式錯誤時程式拒絕啟動 | 選填 | 空白（不信任任何代理） |

### 2.3 從 Azure Container Registry 啟動

應用程式映像位於 `logicalis.azurecr.io/wurzburg/web`，提供 `linux/amd64` 與 `linux/arm64`。使用具有該儲存庫拉取權限的身分登入。以下指令適用於已執行 `az login` 的 Azure CLI 使用者；已設定 Docker 登入 ACR 的主機可直接執行 Compose 指令。

```sh
cd ..
az acr login --name logicalis
docker compose --env-file infra/.env -f infra/docker-compose.yml pull
docker compose --env-file infra/.env -f infra/docker-compose.yml up -d
docker compose --env-file infra/.env -f infra/docker-compose.yml ps
```

預設標籤為 `v0.1.0`。若要追蹤 `latest`，在 `infra/.env` 將 `WURZBURG_IMAGE` 設為 `logicalis.azurecr.io/wurzburg/web:latest`。若要固定本次發布的多平台映像內容，可使用以下設定。

```env
WURZBURG_IMAGE=logicalis.azurecr.io/wurzburg/web@sha256:1565124697028ecd7048d591f3ed50fe0bdafcaa345576c479c279f094ecadae
```

### 2.4 維護者重建發布映像

從儲存庫根目錄指定已核定的 Git 標籤。下列指令從該標籤取出 Dockerfile 與原始碼，使用支援 Linux AMD64、ARM64 的 Buildx 建置器，將同一份多平台映像推送到兩個標籤。發布身分需要 `wurzburg/web` 的推送權限。

```sh
version=v0.1.0
image=logicalis.azurecr.io/wurzburg/web
revision=$(git rev-parse "${version}^{commit}")
az acr login --name logicalis
git archive "$version" Dockerfile src/backend src/frontend | docker buildx build \
  --platform linux/amd64,linux/arm64 --pull --no-cache-filter backend-builder \
  --label "org.opencontainers.image.revision=$revision" \
  --label "org.opencontainers.image.version=$version" \
  --label org.opencontainers.image.source=https://github.com/jeffhou369/wurzburg \
  -t "$image:$version" -t "$image:latest" --push -
docker buildx imagetools inspect "$image:$version"
docker buildx imagetools inspect "$image:latest"
```

兩次 inspect 顯示的頂層 Digest 應相同，且平台清單應包含 `linux/amd64` 與 `linux/arm64`。

---

## 3. 首次登入與設定精靈

1. 開啟瀏覽器前往 `http://<主機IP>:8080/`。
2. 於登入頁面選擇「**系統管理員**」頁籤，輸入 `.env` 所設定的 `WURZBURG_ADMIN_USERNAME` 與初始密碼。
3. 系統會強制要求修改密碼，請輸入至少 12 個字元的新密碼並送出。
4. **重要安全性動作**：改完密碼後，請立即開啟伺服器上的 `infra/.env`，將 `WURZBURG_ADMIN_USERNAME` 與 `WURZBURG_ADMIN_PASSWORD` 移除或清空。
5. 改完密碼後會自動開啟五步驟**初始設定精靈**（可隨時按「稍後再設定」跳過並於首頁「尚未完成的設定」清單繼續）：
   - **步驟 1 — 園區資訊**：設定顯示名稱、時區與公開網址（`public_base_url`），例如 `https://ip.example.com`；之後亦可在「系統設定 → 園區資訊」修改。網址必須讓收件人實際連線，僅允許 HTTP(S) 根網址，不含帳密、子路徑、查詢參數或片段；正式環境應使用 HTTPS。未設定時三種通知及測試信都不寄送並顯示提示，不使用 `localhost` 或請求 Host 猜測網址。
   - **步驟 2 — 驗證來源**：準備 AD (LDAPS 網址、查詢帳號、Base DN、允許群組) 或 RADIUS (伺服器 IP、連接埠、Shared Secret) 資料並執行測試登入。
   - **步驟 3 — 郵件**：準備 SMTP 主機、連接埠、加密方式、寄件人信箱與系統管理員通知清單，並寄出測試信。
   - **步驟 4 — 第一台交換器**：準備 ARP 來源交換器管理 IP、作業平台（IOS-XE/NX-OS）、SNMP 版本與憑證，新增後點擊「測試讀取」。
   - **步驟 5 — 檢視網段**：系統會觸發同步探索交換器介面上的網段，請將需要追蹤的網段設為「納管」，動態位址或訪客區設為「不納管」（並註記原因）。

### 日常介面與測試寄信

- 桌面可用側欄頂端的「收合側欄／展開側欄」切換 264px 完整導覽與 64px 圖示列，偏好會盡力保存在目前瀏覽器；禁止瀏覽器儲存時仍可操作，但不保證重新載入後保留。手機使用左上角選單開啟完整導覽抽屜，不受桌面折疊偏好影響。
- 主題切換在內容區右上角，登出在它的右邊；側欄底部只顯示登入者資訊。收合後可用滑鼠提示或鍵盤焦點查看導覽名稱及完整身分。導覽不再顯示「元件展示」，既有展示路由仍保留，這不等於移除其原始碼。
- 一般「系統設定 → 郵件與通知」的「儲存並寄出測試信」與精靈一樣，會先儲存畫面上的郵件設定，再執行測試。**這個操作會保存整份目前郵件設定，不只是密碼。** 儲存失敗不寄信；密碼留白保留原值，成功儲存後密碼欄清空且不回顯。若儲存成功而寄信失敗，畫面會分別說明，已儲存的設定不會回滾。
- 測試成功代表該次 SMTP 寄送成功，不保證收件匣投遞、外部服務後續政策或郵件用戶端呈現。`535` 是 SMTP 驗證遭拒，不能只憑這個錯誤判定密碼未儲存；請核對所用服務的驗證方式，勿將密碼貼入錯誤回報。

---

## 4. 啟用 HTTPS / TLS 傳輸加密

> [!CAUTION]
> 在尚未啟用 HTTPS 之前，系統僅限於**完全受信任的內部隔離網段**中使用。以 HTTP 明文連線時，帳號密碼與工作階段 Cookie 皆有遭網路竊聽之風險（系統管理員首頁「尚未完成的設定」亦會持續提醒「尚未啟用 HTTPS」）。

請將組織核發之憑證與私鑰放置於 `infra/certs/`（`wurzburg.crt` 與 `wurzburg.key`），並搭配選用的 Nginx Compose 疊加設定啟動：

```sh
docker compose --env-file infra/.env -f infra/docker-compose.yml -f infra/docker-compose.https.yml pull
docker compose --env-file infra/.env -f infra/docker-compose.yml -f infra/docker-compose.https.yml up -d
```

詳細憑證製作與埠號調整參數請見 [infra/HTTPS-README.md](../infra/HTTPS-README.md)。

---

## 5. 「在線」的意義與交換器 ARP 逾時

在 Würzburg 中，IP 紀錄狀態為「**在線**」代表至少一台 ARP 來源交換器目前的 ARP table 中仍包含該 IP 位址。**「在線」不保證裝置此刻在實體層可回應 ping**；當實體設備關機、拔除網路線或離開園區後，交換器必須等待內部的 ARP 條目逾時老化移除，且 Würzburg 連續 2 輪（約 6 分鐘）未觀測到該位址，才會將其判定為「**離線**」。

各平台預設 ARP 逾時時間如下：

| 平台 | 預設 ARP 逾時 | 建議做法 |
| --- | --- | --- |
| **Cisco IOS-XE** | **4 小時（14,400 秒）** | 預設時間較長；若希望更快偵測裝置離線，建議於各使用者 VLAN 介面 (`interface VlanX`) 調整：`arp timeout 300`（5 分鐘）或 `600`（10 分鐘）。 |
| **Cisco NX-OS** | **25 分鐘（1,500 秒）** | 預設較為適中，通常可維持預設；若有更即時的需求，可於介面下調整 `ip arp timeout 300`。 |

---

## 6. 資料與備份

備份由部署環境的系統管理者依資料留存需求自行決定。可沿用虛擬化平台備份整台虛擬機，或以部署平台既有工具備份 MariaDB 的具名 volume `wurzburg-db-data`。採用 volume 方式時，應在資料庫一致的狀態取得快照，另以受保護的方式保存同一部署的 `WURZBURG_SECRET_KEY` 與設定。還原時需使用相符的資料與金鑰，才能繼續使用已加密儲存的憑證。

刪除具名 volume（例如執行 `docker compose down -v`）會移除登記、設定與稽核資料。是否安排備份、保存多久及是否演練還原，由部署端管理者決定。

---

## 7. 日常維運

### 7.1 忘記系統管理員密碼（主機端重設）

本系統不提供網頁版的「忘記密碼」功能。若所有系統管理員均忘記密碼，請由具有主機權限的管理者執行：

```sh
docker compose -f infra/docker-compose.yml exec app \
  /app/wurzburg reset-password <系統管理員帳號> "<新密碼(至少12字元)>"
```

### 7.2 更新本地 OUI 廠商資料

Würzburg 內建一份離線 IEEE OUI 快照且全程不連外網。如需更新廠商資料庫，請自 IEEE 官網下載最新 `oui.csv`（標準 MA-L / MA-M / MA-S CSV 格式），於「系統設定 → 本地 OUI 資料庫」上傳匯入，系統會自動重新計算既有 IP 紀錄的廠商名稱。

### 7.3 查看應用程式日誌

系統所有結構化日誌皆輸出至標準輸出（stdout），不會包含密碼明文：

```sh
docker compose -f infra/docker-compose.yml logs -f --tail=200 app
```

### 7.4 系統升級步驟

1. 依部署環境的維運政策決定是否先備份虛擬機或資料 volume，方式見第 6 節。
2. 在 `infra/.env` 將 `WURZBURG_IMAGE` 改為要部署的完整映像名稱與版本。採用 `latest` 的園區仍須主動拉取更新。
3. 從儲存庫根目錄下載並套用映像。保留既有資料 volume，應用程式啟動時會自動套用資料庫遷移。
   ```sh
   docker compose --env-file infra/.env -f infra/docker-compose.yml pull app
   docker compose --env-file infra/.env -f infra/docker-compose.yml up -d
   docker compose --env-file infra/.env -f infra/docker-compose.yml ps
   ```
   啟用 HTTPS 的園區請沿用第 4 節的兩份 Compose 設定檔執行升級。

---

## 8. 驗證來源的注意事項

- **Active Directory (AD)**：
  - 必須使用 `ldaps://`（預設埠 636）或 `ldap://` 搭配 StartTLS。應用程式驗證主機名稱及憑證鏈；請將園區 CA 納入 app 容器信任庫。舊有明文 LDAP 設定須先改用加密連線。
  - 升級舊版時可先用本機管理員登入，至「系統設定 → 驗證來源」儲存 LDAPS 網址或支援 StartTLS 的 LDAP 網址，再使用組織測試帳號驗證。既有查詢密碼留白即可沿用。
  - 查詢帳號只需對搜尋 Base DN 有唯讀權限，並能讀取帳號、信箱、顯示名稱及 memberOf 屬性。限制群組時填寫完整 DN，採用目錄回傳的直接群組成員資格。留空則所有通過 AD 驗證的帳號皆可登入。
- **RADIUS**：
  - 僅支援 **PAP** 驗證機制（因需於系統端取得使用者輸入的密碼向伺服器驗證）。
  - 請務必在 RADIUS 伺服器端將 Würzburg 主機／容器所屬的對外來源 IP 列入允許的 NAS Client 清單，並確認 Shared Secret 一致。
  - RADIUS 成功驗證後僅建立帳號，不具備信箱資訊，一般使用者登記時須自行填寫擁有者信箱。
- **上線後更改驗證來源之後果**：
  - 由於擁有者權限嚴格綁定帳號，一旦在系統正式運作後切換驗證來源（例如從 AD 切換成 RADIUS，或更換目錄網域），原有驗證來源的使用者帳號將無法再登入，其名下登記需由系統管理員於系統中「改派」給新帳號。

---

## 9. 郵件軟體的已知限制

本系統寄發的通知信採用標準 `multipart/alternative`（HTML + 對等純文字）、表格版型與 inline CSS。主要外框的 HTML 寬度屬性及 CSS 最大寬度設定為 900px，於 2026-11-16 依使用者要求由 600px 增加 50%，改善九欄明細擁擠的情況；保留 `width:100%`，但窄視窗與長文字仍可能換行，不保證所有欄位單行。

Jeff 已確認可正常收到通知信；各郵件軟體版本的畫面結果未逐項提供。第 35 張另保存合成郵件與版面驗證證據。受限於部分桌面郵件用戶端（特別是 **Microsoft Outlook 傳統桌面版**使用 Word 引擎渲染 HTML）之特性：

- 圓角按鈕與卡片邊框在 Outlook 中將呈現為直角，但不影響排版對齊、按鈕點擊與表格閱讀。
- 所有主要動作連結於純文字區塊中皆會再完整顯示一次網址，確保極端環境下仍可複製使用。

---

## 10. 目前的限制

- **SNMP 驗收範圍**：Jeff 在測試環境確認兩個目標 Cisco 平台均可正常取得資料。型號、韌體版本、ARP 逾時與實體輪詢速度未隨此次回報提供。[實機驗收紀錄](task/mvp/36-real-device-verification.md)
- **明確不支援的項目**：IPv6 位址追蹤、DHCP／DNS 伺服器整合、非 Cisco 廠牌交換器（如 Aruba / Juniper / Arista）、透過 CLI/SSH 抓取 ARP、任何外部 OUI 或 Whois 連線查詢、跨園區集中管理與內建備份功能。

### 到期催認的投遞結果待核對

到期催認在寄出前先保留各筆 IP 的催認輪次。SMTP 明確回覆失敗後，下次排程會重試該輪。寄送過程中服務中止，或信件已被接收但結果無法存入資料庫時，通知紀錄的「去重狀態」會顯示「投遞結果待核對」。請以收件地址、寄送時間與主旨向園區 SMTP 中繼站核對。寄送開始三分鐘後，可對每筆去重鍵選「已核對寄達」或「已核對未寄達，重新排程」。同信箱合併多筆時應逐筆核對。尚未確認的輪次會保留，避免自動重複寄信。
