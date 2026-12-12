#!/bin/bash
# 离线安装版：把应用包内携带的镜像加载进 Docker。
# 正常安装版没有 docker/image 目录，脚本直接退出，不影响流程。
#
# 输出会写进 TRIM_TEMP_LOGFILE（应用中心安装结果里能看到），
# 方便排查「包是离线版但镜像没加载」的情况。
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

# 生命周期脚本的 PATH 可能很精简，docker 不在里面就退回到常见绝对路径
DOCKER="$(command -v docker 2>/dev/null || true)"
if [ -z "$DOCKER" ]; then
  for p in /usr/bin/docker /usr/local/bin/docker /bin/docker; do
    if [ -x "$p" ]; then
      DOCKER="$p"
      break
    fi
  done
fi
if [ -z "$DOCKER" ]; then
  log "docker 不可用，跳过离线镜像加载（PATH=$PATH）"
  exit 0
fi

if "$DOCKER" image inspect "$IMAGE" >/dev/null 2>&1; then
  log "镜像已存在，跳过加载：$IMAGE"
  exit 0
fi

if [ ! -f "$TARBALL" ]; then
  log "缺少离线镜像文件：$TARBALL"
  exit 0
fi

SIZE="$(du -h "$TARBALL" 2>/dev/null | cut -f1)"
log "开始加载离线镜像：$IMAGE（$SIZE）"
if "$DOCKER" load -i "$TARBALL" >> "$LOG" 2>&1; then
  if "$DOCKER" image inspect "$IMAGE" >/dev/null 2>&1; then
    log "离线镜像加载完成：$IMAGE"
    exit 0
  fi
  log "镜像加载结束但找不到 $IMAGE（包内镜像标签与 compose 不一致）"
  exit 1
fi

log "离线镜像加载失败：$TARBALL"
# 把 docker 的报错与权限信息一起留下来，便于定位（权限、磁盘满、tar 损坏等）
"$DOCKER" info 2>&1 | head -8 >> "$LOG" 2>/dev/null || true
df -h "$APPDEST" 2>/dev/null | tail -1 >> "$LOG" 2>/dev/null || true
exit 1
