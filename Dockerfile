# ==========================================
# 階段 1: 建置 Angular 前端
# ==========================================
# 鎖定 node:22-alpine 多架構 manifest list 摘要（支援 linux/amd64、linux/arm64）
FROM node:22-alpine@sha256:4e5e4d771c83a7427bf92fa7706b43a3bb0e0374ff2583319a4af2e46e05e694 AS frontend-builder
WORKDIR /build/frontend

COPY src/frontend/package*.json ./
RUN npm ci

COPY src/frontend/ ./
RUN npm run build

# ==========================================
# 階段 2: 建置 Go 後端（將前端靜態資源打包內嵌）
# ==========================================
# 鎖定 golang:1.26-alpine 多架構 manifest list 摘要（支援 linux/amd64、linux/arm64）
FROM golang:1.26-alpine@sha256:7092ef53ed1c692a612acc4547cd4f7779deff8936f5e12bd0da12e61fc06b95 AS backend-builder
WORKDIR /build/backend

COPY src/backend/go.mod src/backend/go.sum ./
RUN go mod download

COPY src/backend/ ./
# 將階段 1 產出之前端檔案複製進靜態資源內嵌目錄
COPY --from=frontend-builder /build/frontend/dist/frontend/browser/ ./internal/static/dist/

# 編譯靜態連結之二進位檔
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-w -s" -o /wurzburg ./cmd/wurzburg

# ==========================================
# 階段 3: 最小執行映像檔（以非 root 身份執行）
# ==========================================
# 鎖定 alpine:3.21 多架構 manifest list 摘要（支援 linux/amd64、linux/arm64）
FROM alpine:3.21@sha256:bc21487101ae47172509130ee1092cc273a831968d64b617776d1f69c81e42ab

# 建立專用之非特權系統使用者
RUN addgroup -S -g 10001 wurzburg && \
    adduser -S -u 10001 -G wurzburg -s /sbin/nologin wurzburg && \
    apk --no-cache add ca-certificates tzdata

WORKDIR /app
COPY --from=backend-builder --chown=wurzburg:wurzburg /wurzburg /app/wurzburg

USER 10001:10001

EXPOSE 8080

# 以 busybox wget 探測 Readiness 端點 /api/v1/health（資料庫斷線或未就緒時回傳 503）；
# 埠號隨 WURZBURG_PORT（預設 8080）
HEALTHCHECK --interval=15s --timeout=5s --start-period=30s --retries=3 \
  CMD wget -q -O /dev/null "http://127.0.0.1:${WURZBURG_PORT:-8080}/api/v1/health" || exit 1

ENTRYPOINT ["/app/wurzburg"]
