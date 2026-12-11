#!/usr/bin/env bash
# TDD: balanced egress — эмиттер конфига с несколькими outbound + balancer.
. "$(dirname "$0")/lib.sh"

mk() { mktemp -d "$WORK/cfg.XXXXXX"; }

nodes_file() { # dir
    cat > "$1/nodes.json" <<'JSON'
[{"tag":"node-1","protocol":"vless","settings":{"vnext":[]}},
 {"tag":"node-2","protocol":"vless","settings":{"vnext":[]}}]
JSON
}

# --- базовый конфиг: 2 ноды + direct, roundRobin по умолчанию ---
d="$(mk)"; nodes_file "$d"
OCVPN_BALANCE_STRATEGY= emit_balanced_config "$d/nodes.json" "$d" >/dev/null 2>&1
check "balanced: валидный JSON" "OK" "$(python3 -m json.tool "$d/config.json" >/dev/null 2>&1 && echo OK || echo BAD)"
check "balanced: outbounds = N+direct" "3" "$(jget "$d/config.json" "len(d['outbounds'])")"
check "balanced: теги нод сохранены" "node-1,node-2" "$(jget "$d/config.json" "','.join(o['tag'] for o in d['outbounds'] if o['tag'].startswith('node-'))")"
check "balanced: direct присутствует" "1" "$(jget "$d/config.json" "sum(1 for o in d['outbounds'] if o.get('tag')=='direct')")"
check "balanced: стратегия по умолчанию leastPing" "leastPing" "$(jget "$d/config.json" "d['routing']['balancers'][0]['strategy']['type']")"
check "balanced: селектор нод" "node-" "$(jget "$d/config.json" "','.join(d['routing']['balancers'][0]['selector'])")"
check "balanced: balancer-правило" "balanced" "$(jget "$d/config.json" "','.join(r['balancerTag'] for r in d['routing']['rules'] if r.get('balancerTag'))")"
check "balanced: приватные IP -> direct" "1" "$(jget "$d/config.json" "sum(1 for r in d['routing']['rules'] if r.get('outboundTag')=='direct' and r.get('ip'))")"
check "balanced: api services" "HandlerService,RoutingService" "$(jget "$d/config.json" "','.join(d['api']['services'])")"
check "balanced: api inbound" "1" "$(jget "$d/config.json" "sum(1 for i in d['inbounds'] if i.get('tag')=='api')")"
check "balanced: api rule" "1" "$(jget "$d/config.json" "sum(1 for r in d['routing']['rules'] if r.get('inboundTag')==['api'] and r.get('outboundTag')=='api')")"
check "balanced: без gnodes нет observatory" "0" "$(jget "$d/config.json" "1 if 'observatory' in d else 0")"

# --- observatory: фоновый health-check ---
check "balanced: burstObservatory есть" "1" "$(jget "$d/config.json" "1 if 'burstObservatory' in d else 0")"
check "balanced: observatory subjectSelector" "node-" "$(jget "$d/config.json" "','.join(d['burstObservatory']['subjectSelector'])")"
check "balanced: probe URL по умолчанию" "https://api.opencode.ai" "$(jget "$d/config.json" "d['burstObservatory']['pingConfig']['destination']")"
check "balanced: probe interval по умолчанию" "30s" "$(jget "$d/config.json" "d['burstObservatory']['pingConfig']['interval']")"

# --- стратегия: override и неизвестное значение ---
d="$(mk)"; nodes_file "$d"
OCVPN_BALANCE_STRATEGY=leastPing emit_balanced_config "$d/nodes.json" "$d" >/dev/null 2>&1
check "balanced: leastPing override" "leastPing" "$(jget "$d/config.json" "d['routing']['balancers'][0]['strategy']['type']")"

d="$(mk)"; nodes_file "$d"
OCVPN_BALANCE_STRATEGY=bogus emit_balanced_config "$d/nodes.json" "$d" >/dev/null 2>&1
check "balanced: неизвестная стратегия -> leastPing" "leastPing" "$(jget "$d/config.json" "d['routing']['balancers'][0]['strategy']['type']")"

d="$(mk)"; nodes_file "$d"
OCVPN_BALANCE_STRATEGY=roundRobin emit_balanced_config "$d/nodes.json" "$d" >/dev/null 2>&1
check "balanced: roundRobin override" "roundRobin" "$(jget "$d/config.json" "d['routing']['balancers'][0]['strategy']['type']")"

# --- probe URL override ---
d="$(mk)"; nodes_file "$d"
OCVPN_BALANCE_PROBE_URL="https://example.org/204" emit_balanced_config "$d/nodes.json" "$d" >/dev/null 2>&1
check "balanced: probe URL override" "https://example.org/204" "$(jget "$d/config.json" "d['burstObservatory']['pingConfig']['destination']")"

# --- регресс: одиночный конфиг не должен обзавестись балансером ---
d="$(mk)"
emit_xray_config '{"tag":"proxy","protocol":"freedom"}' "$d" >/dev/null 2>&1
check "single: без balancers" "0" "$(jget "$d/config.json" "len(d.get('routing',{}).get('balancers',[]))")"

# --- размер пула: 3..7, дефолт 5 ---
check "pool: дефолт 5" "5" "$(OCVPN_BALANCE_POOL= balance_pool_size)"
check "pool: минимум 3" "3" "$(OCVPN_BALANCE_POOL=2 balance_pool_size)"
check "pool: максимум 7" "7" "$(OCVPN_BALANCE_POOL=99 balance_pool_size)"
check "pool: значение 4" "4" "$(OCVPN_BALANCE_POOL=4 balance_pool_size)"
check "pool: мусор -> 5" "5" "$(OCVPN_BALANCE_POOL=abc balance_pool_size)"

# --- error-ветки emit_balanced_config (критичное) ---
d="$(mk)"; nodes_file "$d"
OCVPN_BALANCE_STRATEGY= emit_balanced_config "$d/missing.json" "$d" >/dev/null 2>&1; rc=$?
check "balanced: нет файла нод -> rc1" "1" "$rc"

printf 'not json' > "$d/bad.json"
OCVPN_BALANCE_STRATEGY= emit_balanced_config "$d/bad.json" "$d" >/dev/null 2>&1; rc=$?
check "balanced: битый json -> rc1" "1" "$rc"

printf '[]' > "$d/empty.json"
OCVPN_BALANCE_STRATEGY= emit_balanced_config "$d/empty.json" "$d" >/dev/null 2>&1; rc=$?
check "balanced: пустой список -> rc1" "1" "$rc"

# --- leastLoad покрыть ---
d="$(mk)"; nodes_file "$d"
OCVPN_BALANCE_STRATEGY=leastLoad emit_balanced_config "$d/nodes.json" "$d" >/dev/null 2>&1
check "balanced: leastLoad" "leastLoad" "$(jget "$d/config.json" "d['routing']['balancers'][0]['strategy']['type']")"

# --- google-пул: отдельный observatory + balancer + правило ---
d="$(mk)"; nodes_file "$d"
printf '%s' '[{"tag":"gnode-1","protocol":"freedom"}]' > "$d/gnodes.json"
OCVPN_BALANCE_STRATEGY=leastPing emit_balanced_config "$d/nodes.json" "$d" "$d/gnodes.json" >/dev/null 2>&1
check "balanced: google observatory" "1" "$(jget "$d/config.json" "1 if 'observatory' in d else 0")"
check "balanced: google balancer" "1" "$(jget "$d/config.json" "sum(1 for b in d['routing']['balancers'] if b['tag']=='google')")"
check "balanced: google rule" "1" "$(jget "$d/config.json" "sum(1 for r in d['routing']['rules'] if r.get('balancerTag')=='google' and r.get('domainSuffix'))")"
check "balanced: gnode outbound" "1" "$(jget "$d/config.json" "sum(1 for o in d['outbounds'] if o.get('tag')=='gnode-1')")"

# --- balanced rotation: карантиним текущие ноды пула перед rebuild ---
echo "=== [B-y] balanced rotation quarantine ==="
d="$(mk)"
printf '%s' '[{"tag":"node-1","protocol":"vless","settings":{"address":"10.0.0.1","port":10001}},
             {"tag":"node-2","protocol":"vless","settings":{"address":"10.0.0.2","port":10002}}]' > "$d/nodes.json"
mkdir -p "$TMPDIR/balanced"
cp "$d/nodes.json" "$TMPDIR/balanced/nodes.json"
export OCVPN_BALANCED_ACTIVE=1
export ACTIVE_EXIT_IP="1.2.3.4"
: > "$WORK/q_calls.log"
quarantine_add() { printf '%s %s %s %s %s\n' "$1" "$2" "$3" "$4" "$5" >> "$WORK/q_calls.log"; return 0; }
rebuild_balanced_pool() { return 0; }
ROTATING=0
rotate_now >/dev/null 2>&1
check "quarantine: node-1 вызван" "1" "$(grep -c '^10.0.0.1 10001 1.2.3.4 manual rotate 1$' "$WORK/q_calls.log")"
check "quarantine: node-2 вызван" "1" "$(grep -c '^10.0.0.2 10002 1.2.3.4 manual rotate 1$' "$WORK/q_calls.log")"
unset OCVPN_BALANCED_ACTIVE

# --- balanced rotation: нет nodes.json — не падает ---
d2="$(mk)"
rm -f "$TMPDIR/balanced/nodes.json"
export OCVPN_BALANCED_ACTIVE=1
rebuild_balanced_pool() { return 0; }
ROTATING=0
rotate_now >/dev/null 2>&1; rc=$?
check "quarantine: нет nodes.json rc=0" "0" "$rc"
unset OCVPN_BALANCED_ACTIVE

# --- balanced rotation: неудачный rebuild НЕ карантинит старый пул ---
echo "=== [B-y2] неудачный rebuild: карантина нет ==="
d3="$(mk)"
printf '%s' '[{"tag":"node-1","protocol":"vless","settings":{"address":"10.0.0.3","port":10003}}]' > "$d3/nodes.json"
mkdir -p "$TMPDIR/balanced"
cp "$d3/nodes.json" "$TMPDIR/balanced/nodes.json"
export OCVPN_BALANCED_ACTIVE=1
: > "$WORK/q_fail.log"
quarantine_add() { printf '%s %s %s %s %s\n' "$1" "$2" "$3" "$4" "$5" >> "$WORK/q_fail.log"; return 0; }
rebuild_balanced_pool() { return 1; }
ROTATING=0
rotate_now >/dev/null 2>&1
check "quarantine: при провале rebuild не вызван" "0" "$(grep -c . "$WORK/q_fail.log" || true)"
unset OCVPN_BALANCED_ACTIVE

# --- balanced rotation: пустой ACTIVE_EXIT_IP -> маркер balanced ---
echo "=== [B-y3] пустой ACTIVE_EXIT_IP -> balanced ==="
export OCVPN_BALANCED_ACTIVE=1
unset ACTIVE_EXIT_IP
: > "$WORK/q_mark.log"
quarantine_add() { printf '%s %s %s %s %s\n' "$1" "$2" "$3" "$4" "$5" >> "$WORK/q_mark.log"; return 0; }
rebuild_balanced_pool() { return 0; }
ROTATING=0
rotate_now >/dev/null 2>&1
check "quarantine: маркер balanced вместо пустого IP" "1" \
    "$(grep -c '^10.0.0.3 10003 balanced manual rotate 1$' "$WORK/q_mark.log")"
unset OCVPN_BALANCED_ACTIVE

finish
