#!/usr/bin/env bash
# Integration test. Needs: go, xcaddy (or CADDY_BIN=/path/to/custom/caddy), curl, jq.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT/test"
TMP="$(mktemp -d)"
PIDS=()
cleanup() { for p in "${PIDS[@]:-}"; do kill "$p" 2>/dev/null || true; done; rm -rf "$TMP"; }
trap cleanup EXIT

fail() { echo "FAIL: $*"; exit 1; }

if [ -z "${CADDY_BIN:-}" ]; then
    command -v xcaddy >/dev/null || fail "xcaddy not found (or set CADDY_BIN)"
    xcaddy build --with "github.com/fadedreams/caddy-leasttime=$ROOT" --output "$TMP/caddy"
    CADDY_BIN="$TMP/caddy"
fi

go build -o "$TMP/backend" ./backend
"$TMP/backend" -port 19001 -name a & PIDS+=($!)
"$TMP/backend" -port 19002 -name b -delay 150ms & PIDS+=($!)
"$CADDY_BIN" run --config Caddyfile --adapter caddyfile >"$TMP/caddy.log" 2>&1 & PIDS+=($!)
sleep 1.5

stat() { curl -s http://127.0.0.1:19999/least_time/stats | jq -r "$1"; }

# 1. sequential: the slow peer only gets its cold-start probe
out=$(for i in $(seq 1 40); do curl -s http://127.0.0.1:19000/; echo; done | sort | uniq -c)
a=$(echo "$out" | awk '$2=="a"{print $1}'); a=${a:-0}
b=$(echo "$out" | awk '$2=="b"{print $1}'); b=${b:-0}
echo "sequential: a=$a b=$b"
[ "$b" -le 3 ] || fail "slow peer got $b of 40 requests"

# 2. parallel traffic still works
seq 1 40 | xargs -P 10 -I{} curl -s -o /dev/null http://127.0.0.1:19000/
sleep 0.3

# 3. measured latency: slow peer above fast peer
lat_a=$(stat '.[] | select(.address=="127.0.0.1:19001") | .latency_seconds')
lat_b=$(stat '.[] | select(.address=="127.0.0.1:19002") | .latency_seconds')
echo "latency a=$lat_a b=$lat_b"
awk -v a="$lat_a" -v b="$lat_b" 'BEGIN { exit !(b > a) }' || fail "expected latency of b > a"

# 4. down peer: clients never see an error, every answer comes from the live peer
bad=0
for i in $(seq 1 20); do
    r=$(curl -s -w '%{http_code}' http://127.0.0.1:19010/)
    [ "$r" = "a200" ] || bad=$((bad + 1))
done
echo "down peer: bad responses=$bad"
[ "$bad" = "0" ] || fail "$bad of 20 requests failed or came from the wrong peer"

# 5. the down peer is penalized
lat_dead=$(stat '.[] | select(.address=="127.0.0.1:19099") | .latency_seconds')
echo "dead peer latency=$lat_dead"
awk -v d="$lat_dead" 'BEGIN { exit !(d > 1) }' || fail "down peer was not penalized"

# 6. the down peer is not hammered: only a probe or two reached it
fails=$(stat '.[] | select(.address=="127.0.0.1:19099") | .failures')
echo "failures on down peer: $fails"
[ "$fails" -le 2 ] || fail "down peer was tried $fails times"

echo "PASS"
