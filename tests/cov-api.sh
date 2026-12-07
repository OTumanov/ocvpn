#!/usr/bin/env bash
# TDD: Xray HandlerService — add/remove/swap outbounds без рестарта.
. "$(dirname "$0")/lib.sh"

mk() { mktemp -d "$WORK/api.XXXXXX"; }
d="$(mk)"; TMPDIR="$d"; mkdir -p "$TMPDIR"
export OCVPN_API_PORT=10099

# build с prefix генерации
cat > "$d/subs.txt" <<'EOF'
vless://11111111-1111-1111-1111-111111111111@h1.example:443?security=tls&sni=h1&type=tcp#a
vless://22222222-2222-2222-2222-222222222222@h2.example:443?security=tls&sni=h2&type=tcp#b
EOF
quarantine_blocked() { return 1; }
build_balanced_nodes "$d/subs.txt" "$d/nodes.json" 2 "node-g-" >/dev/null 2>&1
check "build: prefix тегов" "node-g-1,node-g-2" "$(jget "$d/nodes.json" "','.join(o['tag'] for o in d)")"

# api_add_nodes: формирует {"outbounds":[...]} и зовёт ado
log="$d/api.log"; : > "$log"; adof="$d/ado.json"; : > "$adof"
xray_api() { local cmd="$1"; shift; printf '%s\n' "$cmd $*" >> "$log"; if [[ "$cmd" == "ado" ]]; then cp "$1" "$adof"; fi; return 0; }
printf '%s' '[{"tag":"node-x-1","protocol":"freedom"}]' > "$d/n.json"
api_add_nodes "$d/n.json"; rc=$?
check "api_add: rc0" "0" "$rc"
check "api_add: ado вызван" "1" "$(grep -c '^ado ' "$log" 2>/dev/null)"
check "api_add: body outbounds" "node-x-1" "$(jget "$adof" "d['outbounds'][0]['tag']")"

# api_remove_tags
: > "$log"
api_remove_tags node-1 node-2; rc=$?
check "api_rm: rc0" "0" "$rc"
check "api_rm: rmo с тегами" "rmo node-1 node-2" "$(tail -1 "$log")"

# api_swap_pool: add new -> remove old -> replace nodes.json
out="$d/bal"; mkdir -p "$out"
printf '%s' '[{"tag":"node-1"},{"tag":"node-2"}]' > "$out/nodes.json"
printf '%s' '[{"tag":"node-g-1"}]' > "$out/nodes.new.json"
rmlog="$d/rm.log"; : > "$rmlog"
api_add_nodes() { return 0; }
api_remove_tags() { printf '%s\n' "$*" >> "$rmlog"; return 0; }
sleep() { :; }
api_swap_pool "$out/nodes.new.json" "$out"; rc=$?
check "api_swap: rc0" "0" "$rc"
check "api_swap: старые удалены" "node-1 node-2" "$(cat "$rmlog")"
check "api_swap: nodes.json заменён" "node-g-1" "$(jget "$out/nodes.json" "d[0]['tag']")"

# rebuild выбирает API-путь и не рестартит xray
fetch_subscription() { return 0; }
merge_dynamic_subs() { return 0; }
api_available() { return 0; }
build_balanced_nodes() { printf '[{"tag":"g1"},{"tag":"g2"},{"tag":"g3"}]' > "$2"; return 0; }
api_swap_pool() { return 0; }
reset_opencode_conns() { return 0; }
XRAY_PID="ORIG"
OCVPN_BALANCE_STRATEGY=roundRobin OCVPN_ZERO_GAP=1 rebuild_balanced_pool >/dev/null 2>&1; rc=$?
check "rebuild: api путь rc0" "0" "$rc"
check "rebuild: xray не рестартнут" "ORIG" "$XRAY_PID"

finish
