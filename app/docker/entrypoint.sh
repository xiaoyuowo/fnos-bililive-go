#!/bin/bash
# 容器入口：准备配置与直连凭据，按需启动限速脚本，然后同时运行 bililive-go 与 nginx。
set -uo pipefail

CONF_DIR=/etc/bililive-go
CONF_FILE="$CONF_DIR/config.yml"
DEFAULT_CONF=/usr/share/bililive-go/config.yml
DATA_DIR=/appdata
OUT_DIR=/srv/bililive
SOCKET_DIR=/fnos
SOCKET_FILE="$SOCKET_DIR/app.sock"
BGO_BIN=/usr/local/bin/bililive-go
BGO_ADDR=127.0.0.1:8081
TC_SCRIPT=/usr/local/bin/tc-domain-limit.sh

log() {
  printf '%s [entrypoint] %s\n' "$(date '+%Y-%m-%d %H:%M:%S')" "$*"
}

# 向导值只允许字母数字与少量符号，写 JSON 前先过滤，避免破坏结构
json_safe() {
  printf '%s' "$1" | tr -cd 'A-Za-z0-9.:/,_ -'
}

umask "${UMASK:-027}"
export HOME="${HOME:-/appdata}"
export TZ="${TZ:-Asia/Shanghai}"

mkdir -p "$CONF_DIR" "$DATA_DIR" "$OUT_DIR" "$SOCKET_DIR" 2>/dev/null || true
# bililive-go 不会自动创建这些目录，缺失时会直接退出（例如 stat /appdata/log: no such file or directory）
mkdir -p "$DATA_DIR/log" "$DATA_DIR/db" "$DATA_DIR/tools" "$DATA_DIR/openlist" "$DATA_DIR/tmp" 2>/dev/null || true

# ---------- 配置 ----------
if [ ! -f "$CONF_FILE" ]; then
  cp "$DEFAULT_CONF" "$CONF_FILE"
  log "已生成默认配置 $CONF_FILE"
fi

yaml_has_block() {
  grep -Eq "^$1:" "$CONF_FILE"
}

yaml_key_in_block() {
  awk -v b="$1" -v k="$2" '
    /^[^[:space:]#]/ { inblock = ($0 ~ "^" b ":") }
    inblock && $1 == k ":" { found = 1 }
    END { exit(found ? 0 : 1) }
  ' "$CONF_FILE"
}

yaml_set() {
  local block="$1" key="$2" value="$3" tmp="$CONF_FILE.tmp"
  if ! yaml_has_block "$block"; then
    printf '\n%s:\n  %s: %s\n' "$block" "$key" "$value" >> "$CONF_FILE"
    return 0
  fi
  if yaml_key_in_block "$block" "$key"; then
    awk -v b="$block" -v k="$key" -v v="$value" '
      /^[^[:space:]#]/ { inblock = ($0 ~ "^" b ":") }
      { if (inblock && $1 == k ":") print "  " k ": " v; else print }
    ' "$CONF_FILE" > "$tmp"
  else
    awk -v b="$block" -v k="$key" -v v="$value" '
      { print; if ($0 ~ "^" b ":") print "  " k ": " v }
    ' "$CONF_FILE" > "$tmp"
  fi
  if [ -s "$tmp" ]; then
    mv "$tmp" "$CONF_FILE"
  else
    rm -f "$tmp"
    log "写入配置 $block.$key 失败"
  fi
}

# 顶层键（没有缩进层级）单独处理，yaml_set 只适用于 block.key 结构
yaml_set_top() {
  local key="$1" value="$2" tmp="$CONF_FILE.tmp"
  if grep -Eq "^${key}:" "$CONF_FILE"; then
    awk -v k="$key" -v v="$value" '
      $0 ~ "^" k ":" { print k ": " v; next }
      { print }
    ' "$CONF_FILE" > "$tmp"
    if [ -s "$tmp" ]; then
      mv "$tmp" "$CONF_FILE"
    else
      rm -f "$tmp"
      log "写入配置 $key 失败"
    fi
  else
    printf '%s: %s\n' "$key" "$value" >> "$CONF_FILE"
  fi
}

# 面板与直连入口固定反代到内部地址，配置被改动时在启动时纠正
yaml_set rpc enable true
yaml_set rpc bind "$BGO_ADDR"
# 录制目录固定为挂载点 /srv/bililive（对应宿主机授权目录）。
# 改到别处会把录像写进应用数据目录或只读层，升级应用时还可能丢失，因此启动时纠正。
yaml_set_top out_put_path "$OUT_DIR"

# ---------- 自更新 ----------
# bgo 的自更新会把新版本下载到 /appdata（持久化卷），并写 /appdata/launcher-state.json；
# 下次启动时镜像内的旧版本会自动变成启动器，去运行 appdata 里的新版本。
# 这里只处理一种情况：应用包升级后镜像内的版本比用户自更新的版本更新，
# 此时应当回到镜像内版本，否则会一直跑旧版本。
BGO_VERSION_FILE=/usr/share/bililive-go/bgo-version
LAUNCHER_STATE="$DATA_DIR/launcher-state.json"

reset_stale_launcher_state() {
  [ -f "$LAUNCHER_STATE" ] || return 0
  [ -f "$BGO_VERSION_FILE" ] || return 0
  local image_ver active newer
  image_ver="$(tr -d '[:space:]' < "$BGO_VERSION_FILE")"
  image_ver="${image_ver#v}"
  [ -n "$image_ver" ] || return 0
  # 用户主动选择「优先使用镜像内版本」时不做任何处理
  if grep -q '"prefer_entry_binary"[[:space:]]*:[[:space:]]*true' "$LAUNCHER_STATE" 2>/dev/null; then
    return 0
  fi
  active="$(sed -n 's/.*"active_version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$LAUNCHER_STATE" | head -1)"
  active="${active#v}"
  [ -n "$active" ] || return 0
  [ "$active" = "$image_ver" ] && return 0
  newer="$(printf '%s\n%s\n' "$active" "$image_ver" | sort -V | tail -1)"
  if [ "$newer" = "$image_ver" ]; then
    log "镜像内版本 $image_ver 比自更新版本 $active 新，改用镜像内版本"
    rm -f "$LAUNCHER_STATE"
  else
    log "检测到自更新版本 $active（镜像内 $image_ver），继续使用自更新版本"
  fi
}

reset_stale_launcher_state

# ---------- 直连凭据 ----------
if [ -n "${DIRECT_AUTH_USER:-}" ] && [ -n "${DIRECT_AUTH_PASSWORD:-}" ]; then
  # 用 bcrypt（$2y$，cost 10）存哈希：apr1 是 MD5 系快哈希，文件一旦泄露很容易被离线爆破
  printf '%s\n' "$DIRECT_AUTH_PASSWORD" | htpasswd -c -i -B -C 10 /tmp/htpasswd "$DIRECT_AUTH_USER" >/dev/null 2>&1 || log "生成 htpasswd 失败"
else
  printf '%s\n' "$(head -c 24 /dev/urandom | base64 | tr -d '\n')" | htpasswd -c -i -B -C 10 /tmp/htpasswd disabled >/dev/null 2>&1
  log "未提供直连凭据，独立端口拒绝所有访问"
fi
chmod 0600 /tmp/htpasswd 2>/dev/null || true

# ---------- 面板运行时信息 ----------
{
  printf '{\n'
  printf '  "direct_port": "%s",\n' "$(json_safe "${DIRECT_PORT:-}")"
  printf '  "upload_limit_mbps": "%s",\n' "$(json_safe "${UPLOAD_LIMIT_MBPS:-0}")"
  printf '  "upload_limit_domains": "%s"\n' "$(json_safe "${UPLOAD_LIMIT_DOMAINS:-}")"
  printf '}\n'
} > /tmp/runtime.json

# ---------- Socket ----------
rm -f "$SOCKET_FILE"

# ---------- 管理后端 ----------
# 限速、免密白名单与面板设置都由 paneld 负责，它按持久化设置启动限速脚本。
# 先建空文件，保证 nginx 启动时 include 的文件一定存在（空文件 = 全部需要密码）。
: > /tmp/lan-bypass.conf
if ! getent passwd "$(id -u)" >/dev/null 2>&1; then
  log "当前 uid $(id -u) 在 /etc/passwd 中没有条目，依赖 HOME 的子进程（如 bililive-tools）会启动失败"
fi
/usr/local/bin/paneld >> /tmp/paneld.log 2>&1 &
PANELD_PID=$!

# ---------- 进程 ----------
"$BGO_BIN" -c "$CONF_FILE" >> /tmp/bgo-stdout.log 2>&1 &
BGO_PID=$!

# nginx.conf 内已写 daemon off;，不能再用 -g 重复传入（会报 directive is duplicate）
mkdir -p /tmp/nginx/client_body /tmp/nginx/proxy /tmp/nginx/fastcgi /tmp/nginx/uwsgi /tmp/nginx/scgi 2>/dev/null || true
( umask 000; exec nginx ) &
NGINX_PID=$!

# 网关（trim_http_cgi，以 root 运行）需要连接 Socket。
# 只给属主与属组（bililive-go）读写：本机其他用户即使知道路径、伪造 X-Trim-Isadmin
# 也连不上，避免绕过网关登录直接访问面板 API。
for _ in $(seq 1 30); do
  if [ -S "$SOCKET_FILE" ]; then
    chmod 0660 "$SOCKET_FILE" 2>/dev/null || true
    break
  fi
  sleep 1
done

shutdown() {
  kill -TERM "$BGO_PID" "$NGINX_PID" "$PANELD_PID" 2>/dev/null || true
}
trap shutdown TERM INT

wait -n "$BGO_PID" "$NGINX_PID"
EXIT_CODE=$?
# 把退出原因写进容器日志，避免只能看到 code=1
if ! kill -0 "$BGO_PID" 2>/dev/null; then
  log "bililive-go 已退出（code=$EXIT_CODE），最后输出："
  tail -n 20 /tmp/bgo-stdout.log 2>/dev/null >&2 || true
elif ! kill -0 "$NGINX_PID" 2>/dev/null; then
  log "nginx 已退出（code=$EXIT_CODE）"
fi
log "子进程退出（code=$EXIT_CODE），停止容器"
shutdown
wait 2>/dev/null || true
exit "$EXIT_CODE"
