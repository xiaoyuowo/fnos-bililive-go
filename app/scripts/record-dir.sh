#!/bin/bash
# 录制目录决策与落盘。
# 用法：record-dir.sh install|config|upgrade
#
# 只在「官方授权」范围内选目录，并且必须以应用用户实测可写：
#   1. 应用设置（向导）里填写的路径，必须落在 TRIM_DATA_ACCESSIBLE_PATHS 或应用共享目录内；
#   2. 上次已经选定的授权目录（仍在授权列表里就继续用，避免新增授权时悄悄换目录）；
#   3. TRIM_DATA_ACCESSIBLE_PATHS 里的目录，按顺序取第一个可写的；
#   4. 都没有时用 config/resource 声明的应用共享目录。
# 授权最终体现在 ACL 上，所以「能不能用」以应用用户实际创建文件为准：
# 只读授权、授权没生效、目录权限被改过，都会被拦下并回退到下一个候选。
#
# 落盘方式：把选中的目录写进 @appconf 里的符号链接 record（compose 的挂载源）。
# 符号链接在升级时不会被清空，而且安装回调先于首次启动容器执行，
# 所以升级、重启都不会把录制目录退回共享目录。
# 状态同时写进 @appconf/record-dir.json，容器里的面板据此显示当前目录与「待重启」。
set -uo pipefail

MODE="${1:-config}"
APPNAME="${TRIM_APPNAME:-bililivegofnos}"
APPDEST="${TRIM_APPDEST:-/var/apps/${APPNAME}/target}"
CONFDIR="${TRIM_PKGETC:-/var/apps/${APPNAME}/etc}"
LINK="${CONFDIR}/record"
STATE="${CONFDIR}/record-dir.json"
LOG="${TRIM_TEMP_LOGFILE:-/dev/null}"
APP_UID="${TRIM_UID:-}"
APP_GID="${TRIM_GID:-}"

say() {
  printf '%s\n' "$*" >> "$LOG" 2>/dev/null || true
}

trim() {
  local v="$1"
  v="${v#"${v%%[![:space:]]*}"}"
  v="${v%"${v##*[![:space:]]}"}"
  v="${v%/}"
  printf '%s' "$v"
}

SHARE="$(trim "${TRIM_DATA_SHARE_PATHS%%:*}")"
ACCESSIBLE="${TRIM_DATA_ACCESSIBLE_PATHS:-}"
REQUESTED="$(trim "${wizard_record_dir:-}")"

# 路径必须绝对、位于存储空间 /vol* 下、不是飞牛应用私有目录
safe_path() {
  local p="$1"
  case "$p" in
    /*) ;;
    *) return 1 ;;
  esac
  case "/$p/" in
    */../*) return 1 ;;
  esac
  case "$p" in
    /vol[0-9]*/*) ;;
    *) return 1 ;;
  esac
  case "$p" in
    /vol*/@appconf/*|/vol*/@appcenter/*|/vol*/@apphome/*|/vol*/@apptemp/*|/vol*/@appmeta/*) return 1 ;;
    /vol*/@appdata/*)
      case "$p" in
        /vol*/@appdata/"$APPNAME"/*) ;;
        *) return 1 ;;
      esac
      ;;
  esac
  return 0
}

# 目录边界匹配：p 等于某个授权目录，或位于其下
in_list() {
  local p="$1" item
  local IFS=':'
  for item in $2; do
    item="$(trim "$item")"
    [ -n "$item" ] || continue
    case "$p" in
      "$item"|"$item"/*) return 0 ;;
    esac
  done
  return 1
}

is_allowed() {
  local p="$1"
  safe_path "$p" || return 1
  [ -n "$SHARE" ] && { [ "$p" = "$SHARE" ] || in_list "$p" "$SHARE"; } && return 0
  [ -n "$ACCESSIBLE" ] && in_list "$p" "$ACCESSIBLE" && return 0
  return 1
}

# 以应用用户实测目录是否可写：0=可写，1=不可写，2=无法校验（按可写处理）
probe_write() {
  local p="$1" probe="$1/.bililivegofnos-write-probe"
  if [ "$(id -u)" != "0" ]; then
    if touch "$probe" >/dev/null 2>&1; then
      rm -f "$probe" >/dev/null 2>&1
      return 0
    fi
    return 1
  fi
  if [ -z "$APP_UID" ] || [ -z "$APP_GID" ] || ! command -v setpriv >/dev/null 2>&1; then
    return 2
  fi
  if setpriv --reuid="$APP_UID" --regid="$APP_GID" --clear-groups \
      sh -c 'touch "$1" && rm -f "$1"' _ "$probe" >/dev/null 2>&1; then
    return 0
  fi
  return 1
}

REASONS=""
add_reason() {
  if [ -z "$REASONS" ]; then
    REASONS="$1"
  else
    REASONS="$REASONS；$1"
  fi
}

DIR=""
SOURCE=""

consider() {
  local p="$1" src="$2" rc
  [ -n "$p" ] || return 1
  if ! safe_path "$p"; then
    add_reason "目录 $p 未通过安全校验"
    return 1
  fi
  if [ ! -d "$p" ]; then
    add_reason "目录 $p 不存在"
    return 1
  fi
  probe_write "$p"
  rc=$?
  case "$rc" in
    0) DIR="$p"; SOURCE="$src"; return 0 ;;
    1) add_reason "应用用户对 $p 没有写权限（授权未生效或只有只读权限）"; return 1 ;;
    *) say "录制目录：无法以应用用户校验 $p 的写权限，按可写处理"; DIR="$p"; SOURCE="$src"; return 0 ;;
  esac
}

# 上次选定并已挂载的目录：符号链接当前指向哪里
PREVIOUS=""
if [ -L "$LINK" ]; then
  PREVIOUS="$(trim "$(readlink "$LINK" 2>/dev/null || true)")"
fi

SAVED=""
SAVED_SOURCE=""
if [ -f "$STATE" ]; then
  SAVED="$(sed -n 's/.*"path"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$STATE" | head -1)"
  SAVED_SOURCE="$(sed -n 's/.*"source"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$STATE" | head -1)"
fi
case "$SAVED_SOURCE" in
  wizard|authorized) ;;
  *) SAVED_SOURCE="authorized" ;;
esac

# 1. 向导里填写的路径（必须在授权范围内）
if [ -n "$REQUESTED" ]; then
  if is_allowed "$REQUESTED"; then
    consider "$REQUESTED" wizard
  else
    add_reason "填写的录制目录 $REQUESTED 不在已授权范围内，请先在「应用设置 → 可访问文件」里授权该目录"
  fi
fi

# 2. 上次选定的授权目录仍然有效就继续用（升级、重复保存都不会悄悄换目录）
if [ -z "$DIR" ] && [ -n "$SAVED" ] && [ -n "$ACCESSIBLE" ] && in_list "$SAVED" "$ACCESSIBLE"; then
  consider "$SAVED" "$SAVED_SOURCE"
fi

# 3. 授权目录，按顺序取第一个可写的
if [ -z "$DIR" ] && [ -n "$ACCESSIBLE" ]; then
  ACCESS_LIST=()
  IFS=':' read -r -a ACCESS_LIST <<< "$ACCESSIBLE" || true
  for item in "${ACCESS_LIST[@]}"; do
    item="$(trim "$item")"
    [ -n "$item" ] || continue
    if consider "$item" authorized; then
      break
    fi
  done
fi

# 4. 应用自带共享目录
if [ -z "$DIR" ] && [ -n "$SHARE" ]; then
  consider "$SHARE" share
fi

json_escape() {
  printf '%s' "$1" | sed 's/\\/\\\\/g; s/"/\\"/g'
}

DEV_MAJOR=0
DEV_MINOR=0
if [ -n "$DIR" ]; then
  dev="$(stat -c %d "$DIR" 2>/dev/null || echo 0)"
  case "$dev" in
    ''|*[!0-9]*) dev=0 ;;
  esac
  DEV_MAJOR=$((dev / 256))
  DEV_MINOR=$((dev % 256))
fi

write_state() {
  local path="$1" source="$2" reason="$3"
  {
    printf '{\n'
    printf '  "path": "%s",\n' "$(json_escape "$path")"
    printf '  "previous_path": "%s",\n' "$(json_escape "$PREVIOUS")"
    printf '  "dev_major": %s,\n' "$DEV_MAJOR"
    printf '  "dev_minor": %s,\n' "$DEV_MINOR"
    printf '  "source": "%s",\n' "$(json_escape "$source")"
    printf '  "requested": "%s",\n' "$(json_escape "$REQUESTED")"
    printf '  "fallback_reason": "%s",\n' "$(json_escape "$reason")"
    printf '  "updated_at": "%s"\n' "$(date '+%Y-%m-%d %H:%M:%S')"
    printf '}\n'
  } > "${STATE}.tmp" 2>/dev/null && mv -f "${STATE}.tmp" "$STATE" || say "写入 $STATE 失败"
  # 容器以应用用户运行，状态文件要能被它读到
  chmod 0644 "$STATE" 2>/dev/null || true
}

mkdir -p "$CONFDIR" 2>/dev/null || true

# 一个可用目录都没有：不动挂载源（容器继续用当前目录），只把原因写给面板
if [ -z "$DIR" ]; then
  say "录制目录：没有可用目录，保持现有配置不变。$REASONS"
  write_state "" "" "$REASONS"
  exit 0
fi

if [ "$DIR" != "$PREVIOUS" ]; then
  # 挂载源位置被 docker 建成过普通目录时不能直接覆盖
  if [ -e "$LINK" ] && [ ! -L "$LINK" ]; then
    if ! rmdir "$LINK" 2>/dev/null; then
      mv "$LINK" "${LINK}.orphan-$(date +%Y%m%d%H%M%S)" 2>/dev/null || true
    fi
  fi
  ln -sfn "$DIR" "$LINK" 2>/dev/null || say "写入 $LINK 失败"
fi

write_state "$DIR" "$SOURCE" "$REASONS"

if [ -n "$REASONS" ]; then
  say "录制目录：$DIR（来源 $SOURCE，模式 $MODE）；$REASONS"
else
  say "录制目录：$DIR（来源 $SOURCE，模式 $MODE）"
fi
exit 0
