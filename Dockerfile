# ==========================================
# 階段 1: 建置 Angular 前端
# ==========================================
# 鎖定 node:22-alpine 多架構 manifest list 摘要（支援 linux/amd64、linux/arm64）
FROM node:26-alpine@sha256:86e5f875d14818ce8131f24a3e8936c20694140045b8f03b645e60534852424e AS frontend-builder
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
# 鎖定受支援的 Alpine 3.23 多平台摘要（含 linux/amd64 與 linux/arm64）。
FROM alpine:3.23@sha256:469c9ea410b9215eaee7976ba6c0639039b444be8e5d638f7abbada189971eb2

# 釘選的基底可能早於安全修補；就緒探測使用的 BusyBox 與 TLS 函式庫至少須達下列版本。
RUN apk --no-cache add --upgrade ca-certificates tzdata \
      'busybox>=1.37.0-r31' 'busybox-binsh>=1.37.0-r31' 'ssl_client>=1.37.0-r31' \
      'libcrypto3>=3.5.10-r0' 'libssl3>=3.5.10-r0' && \
    addgroup -S -g 10001 wurzburg && \
    adduser -S -u 10001 -G wurzburg -s /sbin/nologin wurzburg

WORKDIR /app
COPY --from=backend-builder --chown=wurzburg:wurzburg /wurzburg /app/wurzburg

USER 10001:10001

EXPOSE 8080

# 以 busybox wget 探測 Readiness 端點 /api/v1/health（資料庫斷線或未就緒時回傳 503）；
# 埠號隨 WURZBURG_PORT（預設 8080）
HEALTHCHECK --interval=15s --timeout=5s --start-period=30s --retries=3 \
  CMD wget -q -O /dev/null "http://127.0.0.1:${WURZBURG_PORT:-8080}/api/v1/health" || exit 1

ENTRYPOINT ["/app/wurzburg"]
