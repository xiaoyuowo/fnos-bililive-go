#!/bin/bash
# 构建镜像与 fpk。版本号统一取自 manifest（见 scripts/env.sh）。
#
#   ./scripts/build.sh                      构建镜像 + 正常安装版 fpk
#   VARIANT=offline ./scripts/build.sh      额外把镜像打进包里（离线安装版）
#   SKIP_IMAGE=1 ./scripts/build.sh         复用已有镜像，只重新打包 fpk
#   FNPACK_KEY=... FNPACK_CERT=... ./scripts/build.sh   使用开发者证书签名
#
# 说明：打包在 .build/stage-<variant> 里进行，不改动 git 工作区；
# 版本号会写进 docker-compose.yaml 的镜像标签和面板的 version.json。
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
# shellcheck source=scripts/env.sh
. "$ROOT/scripts/env.sh"

VARIANT="${VARIANT:-normal}"   # normal | offline
SKIP_IMAGE="${SKIP_IMAGE:-0}"
GOPROXY="${GOPROXY:-https://goproxy.cn,https://proxy.golang.org,direct}"
OUT_DIR="${OUT_DIR:-$ROOT/dist}"
STAGE="$ROOT/.build/stage-$VARIANT"

case "$VARIANT" in
  normal|offline) ;;
  *) echo "VARIANT 只支持 normal 或 offline（当前：$VARIANT）" >&2; exit 2 ;;
esac

cd "$ROOT"

if [ "$SKIP_IMAGE" != "1" ]; then
  # 基础镜像需先在目标机器上拉取；--pull=false 避免构建期远端元数据检查失败
  docker build \
    --pull=false \
    -f app/docker/Dockerfile \
    -t "$IMAGE" \
    --build-arg BILILIVE_COMMIT="$BILILIVE_COMMIT" \
    --build-arg BILILIVE_VERSION="$BILILIVE_VERSION" \
    --build-arg APP_VERSION="$APP_VERSION" \
    --build-arg GOPROXY="$GOPROXY" \
    app/
fi

if ! docker image inspect "$IMAGE" >/dev/null 2>&1; then
  echo "找不到镜像 $IMAGE：离线包需要先构建镜像或 docker pull $IMAGE" >&2
  exit 3
fi

# ---------- 舞台目录 ----------
rm -rf "$STAGE"
mkdir -p "$STAGE"
tar -C "$ROOT" \
  --exclude=./.git --exclude=./.build --exclude=./dist --exclude=./.github \
  -cf - . | tar -C "$STAGE" -xf -

# 镜像标签按 manifest 版本写入：应用中心升级时标签跟着变，compose 才会拉新镜像
sed -i "s|^[[:space:]]*image: .*|    image: $IMAGE|" "$STAGE/app/docker/docker-compose.yaml"
if ! grep -q "^    image: $IMAGE$" "$STAGE/app/docker/docker-compose.yaml"; then
  echo "docker-compose.yaml 的镜像标签替换失败（期望 $IMAGE）" >&2
  exit 4
fi

# 面板显示包版本（应用中心里的版本），不再照抄镜像内版本
printf '{\n  "version": "%s"\n}\n' "${PANEL_VERSION:-$APP_VERSION}" > "$STAGE/app/panel/version.json"
chmod 0644 "$STAGE/app/panel/version.json"

# ---------- 离线版：把镜像打进包 ----------
if [ "$VARIANT" = "offline" ]; then
  mkdir -p "$STAGE/app/docker/image"
  printf '%s\n' "$IMAGE" > "$STAGE/app/docker/image/image.ref"
  chmod 0644 "$STAGE/app/docker/image/image.ref"
  echo "正在导出镜像 $IMAGE（docker save + gzip，约 1-3 分钟）..."
  docker save "$IMAGE" | gzip -6 > "$STAGE/app/docker/image/bililivego-image.tar.gz"
  chmod 0644 "$STAGE/app/docker/image/bililivego-image.tar.gz"
  echo "镜像已打包：$(du -h "$STAGE/app/docker/image/bililivego-image.tar.gz" | cut -f1)"
fi

# ---------- 打包 ----------
mkdir -p "$OUT_DIR"
(
  cd "$STAGE"
  if [ -n "${FNPACK_KEY:-}" ] && [ -n "${FNPACK_CERT:-}" ]; then
    fnpack build --key "$FNPACK_KEY" --cert "$FNPACK_CERT"
  else
    echo "未提供 FNPACK_KEY/FNPACK_CERT，生成无签名调试包（不能上架）"
    fnpack build --nosign
  fi
)

FPK_SRC="$(find "$STAGE" -maxdepth 1 -name '*.fpk' | head -1)"
if [ -z "$FPK_SRC" ]; then
  echo "fnpack 没有产出 fpk" >&2
  exit 5
fi

SUFFIX=""
[ "$VARIANT" = "offline" ] && SUFFIX="-offline"
TARGET="$OUT_DIR/${APP_NAME}-${APP_VERSION}${SUFFIX}.fpk"
mv -f "$FPK_SRC" "$TARGET"

# 舞台目录在离线版里有几百 MB 镜像，打包成功后清掉；失败时保留便于排查
rm -rf "$STAGE"

echo "版本：$APP_VERSION  镜像：$IMAGE"
echo "已生成：$TARGET ($(du -h "$TARGET" | cut -f1))"
