#!/bin/bash
# 离线安装版：把应用包内携带的镜像加载进 Docker。
# 正常安装版没有 docker/image 目录，脚本直接退出，不影响流程。
#
# 只有镜像不存在时才加载：首次安装、docker 清理过镜像、或用旧的镜像标签启动时各触发一次。
set -uo pipefail

APPDEST="${TRIM_APPDEST:-/var/apps/${TRIM_APPNAME:-bililivegofnos}}"
IMAGE_DIR="$APPDEST/docker/image"
REF_FILE="$IMAGE_DIR/image.ref"
TARBALL="$IMAGE_DIR/bililivego-image.tar.gz"
LOG="${TRIM_TEMP_LOGFILE:-/dev/null}"

log() {
  printf '%s [image-load] %s\n' "$(date '+%Y-%m-%d %H:%M:%S')" "$*" >> "$LOG" 2>/dev/null || true
}

[ -f "$REF_FILE" ] || exit 0
IMAGE="$(head -1 "$REF_FILE" | tr -d '[:space:]')"
[ -n "$IMAGE" ] || exit 0

if ! command -v docker >/dev/null 2>&1; then
  log "docker 不可用，跳过离线镜像加载"
  exit 0
fi

if docker image inspect "$IMAGE" >/dev/null 2>&1; then
  log "镜像已存在，跳过加载：$IMAGE"
  exit 0
fi

if [ ! -f "$TARBALL" ]; then
  log "缺少离线镜像文件：$TARBALL"
  exit 0
fi

log "开始加载离线镜像：$IMAGE"
if docker load -i "$TARBALL" >> "$LOG" 2>&1; then
  if docker image inspect "$IMAGE" >/dev/null 2>&1; then
    log "离线镜像加载完成：$IMAGE"
    exit 0
  fi
  log "镜像加载结束但找不到 $IMAGE（包内镜像标签与 compose 不一致）"
  exit 1
fi

log "离线镜像加载失败：$TARBALL"
exit 1
