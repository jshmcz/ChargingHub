FROM golang:1.22-alpine AS build-go
ENV GOPROXY=https://goproxy.cn,direct CGO_ENABLED=0
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN go build -trimpath -ldflags="-s -w" -o /out/server ./cmd/server

FROM node:22-alpine AS build-web
WORKDIR /src/admin
COPY web/admin/package.json web/admin/package-lock.json* ./
# --ignore-scripts：不执行依赖包的 install/postinstall 脚本（供应链投毒入口）。
# 已实测 esbuild 直接从平台包解析二进制，不依赖 postinstall 产物。
RUN npm ci --ignore-scripts --registry=https://registry.npmmirror.com
COPY web/admin/ ./
RUN npm run build && mkdir -p /out/admin && cp -r dist/. /out/admin/
WORKDIR /src/mobile
COPY web/mobile/package.json web/mobile/package-lock.json* ./
RUN npm ci --ignore-scripts --registry=https://registry.npmmirror.com
COPY web/mobile/ ./
RUN npm run build && mkdir -p /out/mobile && cp -r dist/. /out/mobile/

FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata wget su-exec \
    && addgroup -g 10001 -S app \
    && adduser -u 10001 -S app -G app \
    && mkdir -p /app/data \
    && chown -R app:app /app
ENV TZ=Asia/Shanghai \
    PORT=8080 \
    DEVICE_PORT=35447 \
    DB_PATH=/app/data/charginghub.db \
    DB_DIR=/app/data \
    STATIC_DIR=/app/web/admin \
    MOBILE_DIR=/app/web/mobile
COPY --from=build-go --chown=app:app /out/server /app/server
COPY --from=build-web --chown=app:app /out/admin /app/web/admin
COPY --from=build-web --chown=app:app /out/mobile /app/web/mobile
# 启动入口：以 root 进入只用于修正 bind mount 数据目录的属主，
# 随即用 su-exec 降权到 uid 10001 执行真正的服务进程。
# 详见 docker/entrypoint.sh 顶部说明。
COPY --chown=root:root docker/entrypoint.sh /app/entrypoint.sh
RUN chmod +x /app/entrypoint.sh
EXPOSE 8080 35447
VOLUME ["/app/data"]
WORKDIR /app
# 健康检查探针：DB 损坏/锁死时进程仍存活，必须靠 /healthz 判断真实可用性。
HEALTHCHECK --interval=30s --timeout=5s --retries=3 --start-period=10s \
  CMD wget -qO- http://127.0.0.1:8080/healthz || exit 1
# 注意：这里保持 root（entrypoint 需要 chown），服务进程本身由 entrypoint 降权到 app 用户。
USER root
ENTRYPOINT ["/app/entrypoint.sh"]
CMD ["/app/server"]
