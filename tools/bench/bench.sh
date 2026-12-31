#!/usr/bin/env bash
# LiMe 只读压测基线：并发请求几个关键读接口，输出状态码分布与 P50/P95/P99（毫秒）。
#
# 只打只读 GET（不触发扫描/刮削/探测、不改数据），可在任意时刻跑；
# 建议在 NAS 上（或同局域网）低峰期执行，跑完把输出贴进 FACT.md 的基线表。
#
# 用法：
#   BASE=http://127.0.0.1:886 TOKEN=<X-Emby-Token> UID_=<userId> ITEM=<itemId> \
#   CONC=4 N=40 bash tools/bench/bench.sh
#
#   BASE   服务地址，默认 http://127.0.0.1:886
#   TOKEN  X-Emby-Token（登录接口可得）；/health/deep 不需要
#   UID_   用户 id；缺省用 /Users/Me 取
#   ITEM   条目 id；缺省跳过首详情与 PlaybackInfo 两项
#   CONC   并发数，默认 4（约等于家庭多端同时打开）
#   N      每个接口的请求总数，默认 40
set -o pipefail

BASE="${BASE:-http://127.0.0.1:886}"
TOKEN="${TOKEN:-}"
UID_="${UID_:-}"
ITEM="${ITEM:-}"
CONC="${CONC:-4}"
N="${N:-40}"

if ! command -v curl >/dev/null 2>&1; then
  echo "需要 curl" >&2
  exit 1
fi

# 一个请求：输出 "<http_code> <time_total>"；失败记 "000 0" 而不是中断压测。
req() {
  local path="$1" method="${2:-GET}" data="${3:-}"
  local auth=() out
  [ -n "${TOKEN:-}" ] && auth=(-H "X-Emby-Token: $TOKEN")
  if [ -n "$data" ]; then
    out=$(curl -sS -o /dev/null -w '%{http_code} %{time_total}' -m 30 \
      -X "$method" -H 'Content-Type: application/json' ${auth[@]+"${auth[@]}"} \
      -d "$data" "$BASE$path" 2>/dev/null) || out="000 0"
  else
    out=$(curl -sS -o /dev/null -w '%{http_code} %{time_total}' -m 30 \
      -X "$method" ${auth[@]+"${auth[@]}"} "$BASE$path" 2>/dev/null) || out="000 0"
  fi
  echo "${out:-000 0}"
}
export -f req
export BASE TOKEN

# 取用户 id（缺省时）
if [ -z "$UID_" ] && [ -n "$TOKEN" ]; then
  UID_=$(curl -sS -m 10 -H "X-Emby-Token: $TOKEN" "$BASE/Users/Me" 2>/dev/null \
    | sed -n 's/.*"Id":"\([^"]*\)".*/\1/p' | head -1)
fi

# 输出：状态码分布 + 样本数 + P50/P95/P99（毫秒）
report() {
  local name="$1" file="$2"
  local codes total p50 p95 p99
  codes=$(awk '{c[$1]++} END {for (k in c) printf "%s×%d ", k, c[k]}' "$file")
  total=$(wc -l < "$file" | tr -d ' ')
  p50=$(awk '{print $2*1000}' "$file" | sort -n | awk -v n="$total" 'BEGIN{i=int(n*0.50+0.9999); if(i<1)i=1} NR==i{print int($1+0.5)}')
  p95=$(awk '{print $2*1000}' "$file" | sort -n | awk -v n="$total" 'BEGIN{i=int(n*0.95+0.9999); if(i<1)i=1} NR==i{print int($1+0.5)}')
  p99=$(awk '{print $2*1000}' "$file" | sort -n | awk -v n="$total" 'BEGIN{i=int(n*0.99+0.9999); if(i<1)i=1} NR==i{print int($1+0.5)}')
  printf '%-34s n=%-3s codes=%-14s p50=%-5s p95=%-5s p99=%-5s ms\n' \
    "$name" "$total" "${codes:-none}" "${p50:-?}" "${p95:-?}" "${p99:-?}"
}

# 并发打一个接口并出报告
bench() {
  local name="$1" path="$2" method="${3:-GET}" data="${4:-}"
  local file
  file=$(mktemp)
  seq 1 "$N" | xargs -P "$CONC" -I{} bash -c 'req "$1" "$2" "$3"' _ "$path" "$method" "$data" > "$file"
  report "$name" "$file"
  rm -f "$file"
}

echo "LiMe 读接口基线  $(date '+%F %T')  BASE=$BASE CONC=$CONC N=$N"
bench "GET /health/deep" "/health/deep"
if [ -n "$TOKEN" ] && [ -n "$UID_" ]; then
  bench "GET /Users/{id}/Items/Resume" "/Users/$UID_/Items/Resume?Limit=12"
  bench "GET /Items (列表前 40)" "/Items?Recursive=true&IncludeItemTypes=Movie%2CSeries&SortBy=DateCreated&SortOrder=Descending&Limit=40"
  bench "GET /Users/{id}/Views" "/Users/$UID_/Views"
  if [ -n "$ITEM" ]; then
    bench "GET /Items/{itemId} (首详情)" "/Items/$ITEM"
    bench "GET /Items/{itemId}/PlaybackInfo" "/Items/$ITEM/PlaybackInfo"
  fi
else
  echo "（未提供 TOKEN/UID，只测了 /health/deep；补 TOKEN 后测列表与详情）"
fi
