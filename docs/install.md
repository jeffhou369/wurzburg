# Würzburg 安裝與維運手冊

本文件專為沒有參與系統開發的安裝人員與系統管理員撰寫，說明如何於單一園區部署、設定與長期維運 Würzburg IPv4 管理系統。

> [!WARNING]
> **資料安全與備份重要聲明**
> - 本系統**不內建自動備份與還原功能**。
> - 刪除具名 volume `wurzburg-db-data` 會移除 IP 紀錄、登記與稽核紀錄。沒有備份就無法取回資料。
> - 請依[第 6 節](#6-資料與備份)分開保管備份與對應的 `WURZBURG_SECRET_KEY`；只有資料庫備份，無法取回已加密的憑證。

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
- **Docker Compose** v2.20 以上版本（`docker compose` 指令）；使用 HTTPS 覆寫檔須 v2.24 以上。

### 2.2 取得程式碼與設定環境變數

1. 取得儲存庫後，從儲存庫根目錄建立新部署的環境變數檔。若檔案已存在，下面的指令會拒絕覆蓋；升級請沿用既有設定。
   ```sh
   (umask 077; set -C; cat infra/.env.example > infra/.env)
   ```
2. 在受控的密碼管理工具產生兩組獨立的資料庫密碼及一組 32 位元組的隨機加密金鑰（以 64 字元十六進位表示），編輯 `infra/.env` 填入對應欄位。若使用 OpenSSL 產生金鑰，請用 `-out` 寫入權限僅限操作者的暫存檔，不要輸出到終端機；匯入後依園區政策處置暫存檔。將 `infra/.env` 權限限制為 `0600`，不得提交版控或附在錯誤回報中。

| 環境變數名稱 | 說明 | 預設值 |
| --- | --- | --- |
| `WURZBURG_IMAGE` | 應用程式映像；建議使用已核准的固定標籤或完整映像摘要 | `logicalis.azurecr.io/wurzburg/web:v0.2.0` |
| `WURZBURG_SECRET_KEY` | AES-256-GCM 機敏欄位加密金鑰，部署時必填；還原須沿用原值 | 無 |
| `WURZBURG_ADMIN_USERNAME` | 全新資料庫建立第一位系統管理員時使用 | 無 |
| `WURZBURG_ADMIN_PASSWORD` | 全新資料庫建立第一位系統管理員時使用，至少 12 個字元；首次登入改完密碼後移除 | 無 |
| `WURZBURG_DB_NAME` | MariaDB 資料庫名稱 | `wurzburg` |
| `WURZBURG_DB_USER` | MariaDB 應用程式連線帳號 | `wurzburg` |
| `WURZBURG_DB_PASSWORD` | MariaDB 應用程式連線密碼，Compose 必填 | 無 |
| `WURZBURG_DB_ROOT_PASSWORD` | MariaDB root 帳號密碼，Compose 必填 | 無 |
| `WURZBURG_HTTP_PORT` | 僅用主設定檔時，發布到主機的 HTTP 埠 | `8080` |
| `WURZBURG_PORT` | 應用程式的監聽埠；主設定檔固定在容器內設為 `8080`，不是主機埠設定 | `8080` |
| `WURZBURG_DB_HOST`／`WURZBURG_DB_PORT` | 應用程式連線的資料庫主機與埠；主設定檔固定在容器內設定，不從 `infra/.env` 覆寫 | `db`／`3306` |
| `WURZBURG_CAMPUS_NAME` | 園區顯示名稱（亦可在設定精靈或設定頁修改） | `Würzburg` |
| `WURZBURG_TIMEZONE` | 園區顯示與排程時區（IANA 格式，資料庫存 UTC） | `Asia/Taipei` |
| `WURZBURG_ENV` | 執行模式（`production` 或 `development`） | `production` |
| `WURZBURG_TRUSTED_PROXIES` | 可信任的反向代理（IPv4 或 CIDR，以逗號分隔）。僅採信直接連線來源在清單內的 `X-Real-IP`、`X-Forwarded-For` 與 `X-Forwarded-Proto`，請勿填整個園區網段。使用內附 HTTPS 覆寫檔時會固定為 Nginx 的位址 | 空白（不信任任何代理） |
| `WURZBURG_EXTRA_CA_FILE` | `app` 容器內額外 CA 的 PEM 檔路徑；須同時設定唯讀掛載，見[第 8 節](#8-驗證來源的注意事項) | 空白（不附加額外 CA） |

HTTPS 主機埠、憑證路徑及代理網段的變數與預設值，見 [HTTPS 部署指南](../infra/HTTPS-README.md#2-啟用-https)。

### 2.3 從 Azure Container Registry 啟動

應用程式映像位於 `logicalis.azurecr.io/wurzburg/web`，提供 `linux/amd64` 與 `linux/arm64`。使用具有該儲存庫拉取權限的身分登入。以下指令適用於已執行 `az login` 的 Azure CLI 使用者；已設定 Docker 登入 ACR 的主機可直接執行 Compose 指令。

```sh
az acr login --name logicalis
docker compose --env-file infra/.env -f infra/docker-compose.yml pull
docker compose --env-file infra/.env -f infra/docker-compose.yml up -d --wait
docker compose --env-file infra/.env -f infra/docker-compose.yml ps
```

Compose 與設定範例的預設標籤為 `v0.2.0`，不代表映像已發布或已驗收。開始前請確認指定的版本已核准且可拉取；若要固定映像內容，請向發布管道核對該版本的完整多平台映像摘要。

### 2.4 維護者重建發布映像

本機重建不等於發布。先在對應提交的乾淨副本建置並測試候選映像，不指定 `--push`：

```sh
docker build -t wurzburg:local-verify .
```

正式發布時，需核對核准的 Git 標籤、兩個目標平台（`linux/amd64` 與 `linux/arm64`）的成品及其掃描結果；部署使用已驗證的版本標籤或多平台索引摘要。不要把未經驗證的重建成品當成已掃描的成品，也不要在日常安裝或本機驗證時覆寫 `latest`。

---

## 3. 首次登入與設定精靈

1. 開啟瀏覽器前往園區 HTTPS 網址；只在受信任的隔離網段使用 HTTP 時，改用 `http://<主機IP>:8080/`（或設定的主機埠）。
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

正式部署請依 [HTTPS 部署指南](../infra/HTTPS-README.md)準備憑證鏈與私鑰、啟用 Nginx Compose 覆寫檔，並從用戶端驗證憑證和服務就緒狀態。園區 CA 若是供 `app` 驗證 AD 伺服器，請另依[第 8 節](#8-驗證來源的注意事項)設定。

---

## 5. 「在線」的意義與交換器 ARP 逾時

「**在線**」表示至少一台 ARP 來源交換器仍回報該位址，不保證裝置此刻會回應 ping。裝置離開後，需等交換器移除 ARP 條目，且各原有來源連續成功讀取而未回報該位址，達到設定輪數才判定為「**離線**」。預設每 3 分鐘輪詢一次，門檻為 2 輪；讀取失敗不算缺席。請依設備型號、韌體版本與介面設定核對 ARP 逾時；[SNMP 測試資料說明](../test/testdata/snmp/README.md#3-cisco-平台-arp-逾時預設值與出處)列有原廠文件入口與待驗範圍。

---

## 6. 資料與備份

備份週期、保存期限和還原演練由部署端決定。也可沿用虛擬化平台備份整台虛擬機，或在資料庫一致的狀態下備份 `wurzburg-db-data`；不要直接複製正在寫入的資料目錄。以下是不用停 `app` 的 MariaDB 邏輯備份及獨立還原方式。

### 6.1 匯出備份

先確認目前 Docker 連線目標及部署設定。備份期間可繼續對 InnoDB 資料表讀寫，但**不要同時升級、套用遷移或變更資料表結構**。從儲存庫根目錄執行，將 `backup_root` 改為已備妥、限制存取且已加密的備份目錄：

```sh
backup_root=/path/to/encrypted-backups
(
  umask 077
  set -C
  backup_dir=$(mktemp -d "$backup_root/wurzburg.XXXXXXXX") || exit 1
  docker compose --env-file infra/.env -f infra/docker-compose.yml exec -T db sh -ec '
    export MYSQL_PWD="$MARIADB_ROOT_PASSWORD"
    exec mariadb-dump --protocol=socket --user=root --single-transaction \
      --routines --triggers --skip-add-drop-table "$MARIADB_DATABASE"
  ' > "$backup_dir/wurzburg.sql" &&
    test -s "$backup_dir/wurzburg.sql" && printf '備份檔：%s\n' "$backup_dir/wurzburg.sql"
)
```

HTTPS 部署的備份指令請保留正在使用的 HTTPS 覆寫檔（在 `exec` 前加上 `-f infra/docker-compose.https.yml`）。指令失敗或檔案為空時，不得將該檔當成備份。資料庫密碼只在容器內由既有環境變數傳給客戶端，不放在命令列參數；勿開啟 shell 追蹤或輸出容器環境變數。

- SQL 檔包含登記、帳號及稽核等資料，應加密保存並限制存取。另記錄備份時間、資料庫名稱、應用程式資料庫帳號，以及使用的 Compose 設定與兩個映像（`app`、`db`）的版本或摘要。
- 在獨立的機敏資料保管庫保存原 `WURZBURG_SECRET_KEY`，用備份識別碼對應，不將金鑰寫入 SQL 檔或與備份放在同一處。若需備份 `infra/.env` 或 TLS 私鑰，將它們視為機敏資料另行保管。不要為還原產生新金鑰：原金鑰遺失時，舊憑證無法解密，只能依園區程序重新設定。

### 6.2 還原至獨立新環境

1. 準備**另一台隔離主機或虛擬機上的全新 Docker Engine**。這份 Compose 設定固定指定容器、網路和 volume 名稱；在同一個 Engine 換目錄或換 Compose 專案名稱並不能隔離。演練環境須封鎖對正式外部服務的連線，僅允許受控的測試端點。將 `wurzburg-restore` Docker context 設為指向該 Engine，核對主機身分、容器與 volume 清單；若有既有 Würzburg 資源或無法確認目標，請停止，不要刪除或重用任何資源。
   ```sh
   docker --context wurzburg-restore info --format '{{.Name}}'
   docker --context wurzburg-restore ps -a
   docker --context wurzburg-restore volume ls
   ```
2. 在獨立環境的儲存庫副本準備 `infra/.env`：先使用備份時的 Compose 設定與映像，保留原資料庫名稱、應用程式資料庫帳號（資料庫物件可能引用該帳號）和**原加密金鑰**；全新 volume 使用新的資料庫連線及 root 密碼。保留還原資料中既有的系統管理員帳號，初始帳密欄位留白。確認目前 shell 沒有匯出會覆寫此設定的同名變數。若演練 HTTPS，先備妥獨立環境的 TLS 檔案，在下列函式尾端的 `"$@"` 前加入 `-f infra/docker-compose.https.yml`。
   ```sh
   restore_compose() {
     docker --context wurzburg-restore compose --env-file infra/.env \
       -f infra/docker-compose.yml "$@"
   }
   restore_compose up -d --wait db
   ```
3. 確認 `db` 健康且 `app` 尚未啟動。將 `dump_file` 指向已核對的本部署備份。以下步驟會確認目標資料庫沒有資料表、檢視表、預存程序或事件才匯入，不要用在正式環境或已初始化的 `app` 資料庫。
   ```sh
   dump_file=/path/to/verified-backup/wurzburg.sql
   test -s "$dump_file" && restore_compose exec -T db sh -ec '
     export MYSQL_PWD="$MARIADB_ROOT_PASSWORD"
     empty=$(mariadb --protocol=socket --user=root --batch --skip-column-names \
       --database="$MARIADB_DATABASE" --execute="
       SELECT NOT EXISTS (SELECT 1 FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE())
          AND NOT EXISTS (SELECT 1 FROM information_schema.ROUTINES WHERE ROUTINE_SCHEMA = DATABASE())
          AND NOT EXISTS (SELECT 1 FROM information_schema.EVENTS WHERE EVENT_SCHEMA = DATABASE());")
     if [ "$empty" != 1 ]; then
       printf "%s\n" "目標資料庫不是空的，停止匯入。" >&2
       exit 1
     fi
     exec mariadb --protocol=socket --user=root --database="$MARIADB_DATABASE"
   ' < "$dump_file"
   ```
4. 只有匯入成功才執行 `restore_compose up -d --wait`。匯入失敗可能留下部分資料；不要重跑匯入或啟動 `app`，請查明原因後另備全新隔離環境。驗證[就緒端點](#75-確認服務就緒)、既有系統管理員登入及抽樣的 IP 紀錄、登記與稽核紀錄；若需確認憑證可解密，僅對授權的隔離測試端點測試，不要連到正式系統。記錄備份時間、還原耗時及驗證結果，不記錄憑證或密碼。

參考：[MariaDB `mariadb-dump` 官方文件](https://mariadb.com/kb/en/mariadb-dump/)。

---

## 7. 日常維運

### 7.1 系統管理員帳號復原

本系統不提供網頁版的「忘記密碼」功能。請事先依園區政策保管可用的備援系統管理員帳號。若已無法以任何系統管理員帳號登入，請交由有主機權限的維運人員依園區程序處理。目前主機端重設工具要求將新密碼作為程序參數，未提供不經命令列傳入密碼的介面，因此本手冊不列重設指令。修改 `WURZBURG_ADMIN_PASSWORD` 不會重設已有的帳號。

### 7.2 更新本地 OUI 廠商資料

新安裝會從執行檔載入 2026-12-12 的完整 IEEE MA-L 快照，共 40,677 個唯一 `/24` 前綴，不會連網更新。資料庫已有匯入紀錄時，升版也保留原字典，不會覆蓋管理員上傳的內容。

既有園區要更新時，在可連外的工作站取得 [IEEE MA-L CSV](https://standards-oui.ieee.org/oui/oui.csv)，再到「系統設定 → 本地 OUI 資料庫」上傳。手動上傳也支援標準 MA-M／MA-S。檔案是**整份替換**而不是增量更新；請先保存原自訂檔。成功後系統會分批重算既有 IP 的廠商名稱。格式、雜湊及重複指派處理見 [OUI 快照維護](../src/backend/internal/oui/README.md)。

### 7.3 查看應用程式日誌

應用程式將結構化日誌輸出至標準輸出（stdout）。分享紀錄前先確認沒有機敏資訊，不要附上 `infra/.env` 或容器環境變數：

```sh
docker compose --env-file infra/.env -f infra/docker-compose.yml logs -f --tail=200 app
```

### 7.4 系統升級步驟

1. 依部署環境的維運政策決定是否先備份虛擬機或資料 volume，方式見第 6 節。
2. 在 `infra/.env` 將 `WURZBURG_IMAGE` 改為要部署的完整映像名稱與版本。採用 `latest` 的園區仍須主動拉取更新。
3. 從儲存庫根目錄下載並套用映像。保留既有資料 volume，應用程式啟動時會自動套用資料庫遷移。
   ```sh
   docker compose --env-file infra/.env -f infra/docker-compose.yml pull app
   docker compose --env-file infra/.env -f infra/docker-compose.yml up -d --wait
   docker compose --env-file infra/.env -f infra/docker-compose.yml ps
   ```
   啟用 HTTPS 的園區請在 `pull`、`up` 與 `ps` 前加上 `-f infra/docker-compose.https.yml`，並從用戶端確認服務就緒。

### 7.5 確認服務就緒

| 端點 | 用途 | 預期結果 |
| --- | --- | --- |
| `GET /healthz` | 存活：只確認應用程式能回應 | `200`，`status: "ok"`；不查資料庫 |
| `GET /api/v1/health` | 就緒：確認資料庫連線 | 正常時 `200`、`status: "ok"`、`database: "connected"`；資料庫斷線或未設定時 `503`、`status: "degraded"` |

這兩個端點回應不應被快取（`Cache-Control: no-store`）。`app` 映像的健康檢查使用就緒端點；`db` 另檢查 MariaDB 連線和 InnoDB 初始化。啟用 HTTPS 時，Nginx 容器只從迴路介面探測存活，不驗憑證或資料庫；用戶端檢查見 [HTTPS 部署指南](../infra/HTTPS-README.md#3-從用戶端檢查-tls-與服務就緒)。就緒不代表能解密既有憑證，也不代表應用程式已成功連到交換器或驗證來源。

---

## 8. 驗證來源的注意事項

- **Active Directory (AD)**：
  - 必須使用 `ldaps://`（預設埠 636）或 `ldap://` 搭配 StartTLS。應用程式驗證主機名稱及憑證鏈；由園區內部 CA 簽發時，請依下方步驟附加信任。舊有明文 LDAP 設定須先改用加密連線。
  - 升級舊版時可先用系統管理員帳號登入，至「系統設定 → 驗證來源」儲存 LDAPS 網址或支援 StartTLS 的 LDAP 網址，再使用組織測試帳號驗證。既有查詢密碼留白即可沿用。
  - 查詢帳號只需對搜尋 Base DN 有唯讀權限，並能讀取帳號、信箱、顯示名稱及 `memberOf` 屬性。限制群組時填寫完整 DN，採用 AD 回傳的直接群組成員資格。留空則所有通過 AD 驗證的帳號皆可登入。
- **RADIUS**：
  - 僅支援 **PAP** 驗證機制（因需於系統端取得使用者輸入的密碼向伺服器驗證）。
  - 請務必在 RADIUS 伺服器端將 Würzburg 主機／容器所屬的對外來源 IP 列入允許的 NAS Client 清單，並確認 Shared Secret 一致。
  - RADIUS 成功驗證後僅建立帳號，不具備信箱資訊，一般使用者登記時須自行填寫擁有者信箱。
- **上線後更改驗證來源之後果**：
  - 由於擁有者權限嚴格綁定帳號，一旦在系統正式運作後切換驗證來源（例如從 AD 切換成 RADIUS，或更換 AD 網域），原有驗證來源的一般使用者帳號將無法再登入，其名下登記需由系統管理員改派給新帳號。

### 園區 CA 掛載與更新

`WURZBURG_EXTRA_CA_FILE` 會把指定 PEM 檔內的 CA 憑證附加到應用程式使用的系統根憑證信任庫，不是用戶端信任 Würzburg 網站的設定，也不是 Nginx 的伺服器憑證或私鑰。

1. 從園區 PKI 管道取得並核對 CA 憑證，放在主機的 `infra/certs/campus-ca.crt`，檔案只含 PEM 憑證，不含私鑰。檔案須讓 `app` 的 UID `10001` 可讀。
2. 在 `infra/docker-compose.yml` 的 `app` 啟用已註解的唯讀 bind mount：主機來源 `./certs/campus-ca.crt`（相對於 `infra/`），容器目標 `/etc/wurzburg/certs/campus-ca.crt`。保留 `create_host_path: false`，避免來源不存在時建立同名目錄。RHEL 9 等啟用 SELinux 的主機，可在此掛載的 `bind` 下保留 `selinux: Z`（搭配 `read_only: true` 等同 `:ro,Z`）；只對專用檔案重新標記，不要拿系統共用信任庫做此掛載。
3. 在 `infra/.env` 設定 `WURZBURG_EXTRA_CA_FILE=/etc/wurzburg/certs/campus-ca.crt`，填的是**容器內**路徑。檔案不可讀或沒有有效的 PEM 憑證時，`app` 會拒絕啟動。未使用額外 CA 時，可留空並維持掛載註解。
4. 既有部署首次掛載或更新 CA 時，先保存已核對的舊版 CA；安排維護時段重建 `app`，以重新掛載並載入信任庫（包括主機以新檔替換舊檔的情況）。此操作可能短暫中斷服務。從儲存庫根目錄執行；啟用 HTTPS 時，在 `up` 前加上 `-f infra/docker-compose.https.yml`：
   ```sh
   docker compose --env-file infra/.env -f infra/docker-compose.yml up -d --no-deps --force-recreate --wait app
   ```
   確認[服務就緒](#75-確認服務就緒)後，再以授權的測試帳號驗證 LDAPS／StartTLS；網址的主機名稱要符合伺服器憑證。就緒端點不能替代這項檢查。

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
