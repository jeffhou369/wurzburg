# Würzburg 前端

Angular 20 前端以繁體中文提供 IP 工作臺、登記、網段、交換器、衝突與管理設定。正式部署由 Go 後端提供建置完成的靜態檔案。

在本目錄執行下列指令驗證前端；元件測試需要 Chrome 或 Chromium。

```sh
npm ci
npm run lint
npm run format:check
npm run build
npm test
```

修改 API 契約後，執行 `npm run generate:api` 並使用專案的 Prettier 排版產生的型別。整套瀏覽器流程由儲存庫根目錄的 `test/browser/run.sh` 啟動。[瀏覽器測試](../../test/browser/README.md) · [MVP 驗收紀錄](../../docs/task/mvp/43-review-remediation.md)
