#!/bin/bash
# 按域名/IP 限制容器上行带宽：解析目标后用 tc HTB + flower 过滤，默认类不限速。
# 用法：tc-domain-limit.sh <Mbps> <逗号分隔的域名或IP/CIDR> [网卡]
set -uo pipefail

RATE_MBPS="${1:-0}"
ENTRIES="${2:-}"
DEV="${3:-eth0}"
REFRESH="${TC_REFRESH_SECONDS:-300}"
STATUS_FILE=/tmp/tc-status.json

log() {
  printf '%s [tc] %s\n' "$(date '+%Y-%m-%d %H:%M:%S')" "$*"
}

json_safe() {
  printf '%s' "$1" | tr -cd 'A-Za-z0-9.:/,_ -'
}

write_status() {
  printf '{\n  "rate_mbps": "%s",\n  "device": "%s",\n  "entries": "%s",\n  "ip_count": %s,\n  "error": "%s",\n  "updated_at": "%s"\n}\n' "$(json_safe "$RATE_MBPS")" "$(json_safe "$DEV")" "$(json_safe "$ENTRIES")" "$1" "$(json_safe "$2")" "$(date '+%Y-%m-%d %H:%M:%S')" > "$STATUS_FILE"
}

# 域名走 DNS 解析，IP/CIDR 直接使用
resolve_targets() {
  local entry
  local IFS=','
  for entry in $ENTRIES; do
    entry="$(printf '%s' "$entry" | tr -d '[:space:]')"
    [ -z "$entry" ] && continue
    case "$entry" in
      *[!0-9a-fA-F:./]*)
        getent ahosts "$entry" 2>/dev/null | awk '{print $1}'
        ;;
      *)
        printf '%s\n' "$entry"
        ;;
    esac
  done | sort -u
}

apply_rules() {
  local ips="$1" count=0 ip
  tc qdisc del dev "$DEV" root >/dev/null 2>&1 || true
  tc qdisc add dev "$DEV" root handle 1: htb default 10 >/dev/null 2>&1 || return 1
  tc class add dev "$DEV" parent 1: classid 1:10 htb rate 10gbit ceil 10gbit >/dev/null 2>&1 || return 1
  tc class add dev "$DEV" parent 1: classid 1:20 htb rate "${RATE_MBPS}mbit" ceil "${RATE_MBPS}mbit" >/dev/null 2>&1 || return 1
  while read -r ip; do
    [ -z "$ip" ] && continue
    case "$ip" in
      *:*)
        tc filter add dev "$DEV" protocol ipv6 parent 1: prio 1 flower dst_ip "$ip" flowid 1:20 >/dev/null 2>&1 || true
        ;;
      *)
        tc filter add dev "$DEV" protocol ip parent 1: prio 1 flower dst_ip "$ip" flowid 1:20 >/dev/null 2>&1 || true
        ;;
    esac
    count=$((count + 1))
  done <<< "$ips"
  printf '%s' "$count"
}

if [ "$RATE_MBPS" = "0" ]; then
  log "限速为 0，不启用"
  exit 0
fi

while true; do
  ips="$(resolve_targets || true)"
  if [ -z "$ips" ]; then
    log "未解析到任何目标地址"
    write_status 0 "未解析到任何目标地址"
  elif count="$(apply_rules "$ips")"; then
    log "已应用限速 ${RATE_MBPS} Mbps，目标 ${count} 个"
    write_status "$count" ""
  else
    log "创建 qdisc 失败，可能缺少 NET_ADMIN"
    write_status 0 "创建 qdisc 失败"
  fi
  sleep "$REFRESH"
done
