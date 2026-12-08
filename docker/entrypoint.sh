#!/bin/sh
# 容器启动入口：修正数据目录属主后降权到非 root 用户运行。
#
# 为什么需要它：
#   镜像以 uid 10001(app) 运行，但 compose 用的是 bind mount（./data:/app/data）。
#   bind mount 会用**宿主目录的属主**覆盖镜像里 /app/data 的属主 ——
#   宿主目录通常是 root(或 NAS 的普通用户) 所有，容器里的 app 用户没有写权限，
#   SQLite 直接报 "unable to open database file"，服务起不来。
#
#   named volume 没这个问题（Docker 会用镜像里的属主初始化卷），
#   但 bind mount 对 NAS 部署更友好（数据目录直接可见、便于备份），
#   所以这里用「启动时自动修正属主」的方案，两种挂载方式都能开箱即用。
#
# 安全说明：容器以 root 进入 entrypoint，只用于一次 chown，
# 随即通过 su-exec 降权到 uid 10001 执行真正的服务进程。

set -e

APP_USER="app"
APP_UID=10001
APP_GID=10001
DATA_DIR="${DB_DIR:-/app/data}"

# 已经是非 root（例如 compose 里显式写了 user: "10001:10001"）→ 直接执行。
if [ "$(id -u)" != "0" ]; then
  exec "$@"
fi

mkdir -p "$DATA_DIR"
# chown 失败不应阻断启动：数据目录可能是只读挂载或已属主正确。
chown -R "$APP_UID:$APP_GID" "$DATA_DIR" 2>/dev/null || true

if command -v su-exec >/dev/null 2>&1; then
  exec su-exec "$APP_USER" "$@"
elif command -v setpriv >/dev/null 2>&1; then
  exec setpriv --reuid="$APP_UID" --regid="$APP_GID" --init-groups "$@"
else
  # 兜底：busybox su
  exec su -s /bin/sh "$APP_USER" -c "exec $*"
fi
