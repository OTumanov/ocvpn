#!/usr/bin/env bash
# T10: интеграция ocvpn-probe в build_balanced_nodes.
# Покрывает: rc=0/3 успех (без bash-probe), rc=1/2 fallback на bash-путь,
# карантин из report.json (blocked_country), пустой OCVPN_PROBE_BIN -> старый путь.
# Только stub-бинарь и моки, без сети/iptables/xray.
. "$(dirname "$0")/lib.sh"

mk() { mktemp -d "$WORK/cfg.XXXXXX"; }

seed() { # file
    cat > "$1" <<'EOF'
vless://11111111-1111-1111-1111-111111111111@h1.example:443?security=tls&sni=h1.example&type=tcp#one
vless://22222222-2222-2222-2222-222222222222@h2.example:443?security=tls&sni=h2.example&type=tcp#two
vless://33333333-3333-3333-3333-333333333333@h3.example:443?security=tls&sni=h3.example&type=tcp#three
vless://44444444-4444-4444-4444-444444444444@h4.example:443?security=tls&sni=h4.example&type=tcp#four
vless://55555555-5555-5555-5555-555555555555@h5.example:443?security=tls&sni=h5.example&type=tcp#five
EOF
}

# Счётчик вызовов bash-пути (node_probe_ok). Сбрасываем перед каждым сценарием.
BASH_PROBE_CALLS=0
node_probe_ok() { BASH_PROBE_CALLS=$((BASH_PROBE_CALLS+1)); return 1; }
quarantine_blocked() { return 1; }

# Лог вызовов quarantine_add для проверок.
QUAR_CALLS="$WORK/quarantine.calls"
: > "$QUAR_CALLS"
quarantine_add() {
    printf '%s\t%s\t%s\t%s\t%s\n' "$1" "$2" "$3" "$4" "$5" >> "$QUAR_CALLS"
}

# Stub ocvpn-probe: управляется env.
#   STUB_RC      - код выхода (0/1/2/3)
#   STUB_NODES   - число нод в nodes.json (для rc=0/3)
#   STUB_REPORT  - путь к файлу report.json, который нужно скопировать (или пусто)
#   STUB_ARGS_LOG - файл, куда записать argv
cat > "$WORK/stub-probe" <<'STUB'
#!/usr/bin/env bash
set -euo pipefail
if [[ -n "${STUB_ARGS_LOG:-}" ]]; then
    printf '%s\n' "$@" > "$STUB_ARGS_LOG"
fi
out="" report="" n="0" prefix="node-"
while [[ $# -gt 0 ]]; do
    case "$1" in
        --out) out="$2"; shift 2 ;;
        --report) report="$2"; shift 2 ;;
        --n) n="$2"; shift 2 ;;
        --prefix) prefix="$2"; shift 2 ;;
        --subs) shift 2 ;;
        --cache-ttl) shift 2 ;;
        --validate) shift ;;
        *) shift ;;
    esac
done
# write report if provided
if [[ -n "${STUB_REPORT:-}" && -n "$report" ]]; then
    cp "$STUB_REPORT" "$report"
fi
# write nodes.json for rc 0/3
rc="${STUB_RC:-0}"
if [[ "$rc" == "0" || "$rc" == "3" ]]; then
    count="${STUB_NODES:-${n:-0}}"
    python3 - "$out" "$count" "$prefix" <<'PY'
import json, sys
out, n, prefix = sys.argv[1], int(sys.argv[2]), sys.argv[3]
nodes = []
for i in range(1, n+1):
    nodes.append({"tag": prefix + str(i), "protocol": "vless", "settings": {"address": "h%d.example" % i, "port": 443}})
open(out, "w", encoding="utf-8").write(json.dumps(nodes))
PY
fi
exit "$rc"
STUB
chmod +x "$WORK/stub-probe"

# Значение аргумента, следующего за флагом $2 в argv-дампе $1 (по одному аргументу на строку).
argval() { awk -v f="$2" '$0 == f { getline; print; exit }' "$1"; }

# ---- rc=0: успех, bash-путь не вызывается, nodes.json принят ----
d="$(mk)"; seed "$d/subs.txt"
: > "$QUAR_CALLS"; BASH_PROBE_CALLS=0
STUB_RC=0 STUB_NODES=5 STUB_ARGS_LOG="$d/args.txt" STUB_REPORT="" \
    OCVPN_PROBE_BIN="$WORK/stub-probe" \
    build_balanced_nodes "$d/subs.txt" "$d/nodes.json" 5 >/dev/null 2>&1; rc=$?
check "rc0: rc=0" "0" "$rc"
check "rc0: bash-путь не вызван" "0" "$BASH_PROBE_CALLS"
check "rc0: nodes.json принят (5 нод)" "5" "$(jget "$d/nodes.json" "len(d)")"
check "rc0: тег node-1" "node-1" "$(jget "$d/nodes.json" "d[0]['tag']")"
# проверяем что бинарь вызван с нужными аргументами
check_true "rc0: args содержат --subs" grep -q -- "--subs" "$d/args.txt"
check_true "rc0: args содержат --out" grep -q -- "--out" "$d/args.txt"
check_true "rc0: args содержат --n" grep -q -- "--n" "$d/args.txt"
check_true "rc0: args содержат --prefix" grep -q -- "--prefix" "$d/args.txt"
check_true "rc0: args содержат --report" grep -q -- "--report" "$d/args.txt"
check "rc0: quarantine не вызван (нет report)" "0" "$(wc -l < "$QUAR_CALLS" | tr -d ' ')"

# ---- флаги probe: --jobs/--timeout/--quarantine/--blocked (дефолты и override) ----
dA="$(mk)"; seed "$dA/subs.txt"
: > "$QUAR_CALLS"; BASH_PROBE_CALLS=0
STUB_RC=0 STUB_NODES=3 STUB_ARGS_LOG="$dA/args.txt" STUB_REPORT="" \
    OCVPN_PROBE_BIN="$WORK/stub-probe" \
    build_balanced_nodes "$dA/subs.txt" "$dA/nodes.json" 3 >/dev/null 2>&1; rc=$?
check "flags: rc=0" "0" "$rc"
check "flags: --jobs 12 по умолчанию" "12" "$(argval "$dA/args.txt" --jobs)"
check "flags: --timeout 4s по умолчанию" "4s" "$(argval "$dA/args.txt" --timeout)"
check "flags: --quarantine по умолчанию = \$OCVPN_STATE_DIR/quarantine.tsv" "$OCVPN_STATE_DIR/quarantine.tsv" "$(argval "$dA/args.txt" --quarantine)"
check "flags: --blocked RU,BY по умолчанию" "RU,BY" "$(argval "$dA/args.txt" --blocked)"

dB="$(mk)"; seed "$dB/subs.txt"
: > "$QUAR_CALLS"; BASH_PROBE_CALLS=0
STUB_RC=0 STUB_NODES=3 STUB_ARGS_LOG="$dB/args.txt" STUB_REPORT="" \
    OCVPN_PROBE_JOBS=20 OCVPN_PROBE_TIMEOUT=7s OCVPN_BLOCKED_COUNTRIES=RU \
    OCVPN_STATE_DIR="$dB/custom-state" \
    OCVPN_PROBE_BIN="$WORK/stub-probe" \
    build_balanced_nodes "$dB/subs.txt" "$dB/nodes.json" 3 >/dev/null 2>&1; rc=$?
check "flags(override): rc=0" "0" "$rc"
check "flags(override): --jobs 20" "20" "$(argval "$dB/args.txt" --jobs)"
check "flags(override): --timeout 7s" "7s" "$(argval "$dB/args.txt" --timeout)"
check "flags(override): --quarantine custom OCVPN_STATE_DIR" "$dB/custom-state/quarantine.tsv" "$(argval "$dB/args.txt" --quarantine)"
check "flags(override): --blocked RU" "RU" "$(argval "$dB/args.txt" --blocked)"

# ---- rc=3: частичный успех, warn, без повторного probe ----
d2="$(mk)"; seed "$d2/subs.txt"
: > "$QUAR_CALLS"; BASH_PROBE_CALLS=0
STUB_RC=3 STUB_NODES=2 STUB_ARGS_LOG="$d2/args.txt" STUB_REPORT="" \
    OCVPN_PROBE_BIN="$WORK/stub-probe" \
    build_balanced_nodes "$d2/subs.txt" "$d2/nodes.json" 5 >"$d2/out.log" 2>&1; rc=$?
check "rc3: rc=0 (принят)" "0" "$rc"
check "rc3: bash-путь не вызван" "0" "$BASH_PROBE_CALLS"
check "rc3: nodes.json принят (2 ноды)" "2" "$(jget "$d2/nodes.json" "len(d)")"
check_true "rc3: warn о частичном пуле" grep -q "частичный пул" "$d2/out.log"

# ---- rc=1: откат на bash-путь ----
d3="$(mk)"; seed "$d3/subs.txt"
: > "$QUAR_CALLS"; BASH_PROBE_CALLS=0
# bash-путь в этом тесте использует node_probe_ok который возвращает 1 и инкрементирует счётчик.
# При validate=0 по умолчанию в build_balanced_nodes validate берётся из OCVPN_BALANCE_VALIDATE.
# Чтобы bash-путь реально пошёл по ветке probe, включим validate. Но проще: при validate=0
# bash-путь всё равно строит ноды без probe (через uri_to_xray). Нам важно что он ВЫЗВАЛСЯ.
# Поэтому считаем bash-путь "вызванным" если node_probe_ok вызван ИЛИ если ноды собрались bash-ом.
# Для надёжности: используем validate=1 чтобы bash-путь шёл через node_probe_ok.
STUB_RC=1 STUB_NODES=0 STUB_REPORT="" \
    OCVPN_BALANCE_VALIDATE=1 OCVPN_PROBE_BIN="$WORK/stub-probe" \
    build_balanced_nodes "$d3/subs.txt" "$d3/nodes.json" 3 >"$d3/out.log" 2>&1; rc=$?
check_true "rc1: warn об откате" grep -q "откат на bash-путь" "$d3/out.log"
# bash path was taken: with validate=1 and our node_probe_ok returning 1, it will try candidates
# and fail to build pool (all probes fail) => rc 1 from bash path. That proves fallback happened.
check_true "rc1: bash-путь вызван (node_probe_ok счётчик > 0)" test "$BASH_PROBE_CALLS" -gt 0

# ---- rc=2: откат на bash-путь ----
d4="$(mk)"; seed "$d4/subs.txt"
: > "$QUAR_CALLS"; BASH_PROBE_CALLS=0
STUB_RC=2 STUB_NODES=0 STUB_REPORT="" \
    OCVPN_BALANCE_VALIDATE=1 OCVPN_PROBE_BIN="$WORK/stub-probe" \
    build_balanced_nodes "$d4/subs.txt" "$d4/nodes.json" 3 >"$d4/out.log" 2>&1; rc=$?
check_true "rc2: warn об откате" grep -q "откат на bash-путь" "$d4/out.log"
check_true "rc2: bash-путь вызван" test "$BASH_PROBE_CALLS" -gt 0

# ---- rc=1/2 fallback реально строит пул bash-ом (когда probe ok) ----
# Чтобы доказать что именно bash-путь отработал и дал результат, делаем node_probe_ok успешным.
d4b="$(mk)"; seed "$d4b/subs.txt"
BASH_PROBE_CALLS=0
node_probe_ok() { BASH_PROBE_CALLS=$((BASH_PROBE_CALLS+1)); return 0; }
STUB_RC=2 STUB_NODES=0 STUB_REPORT="" \
    OCVPN_BALANCE_VALIDATE=1 OCVPN_PROBE_BIN="$WORK/stub-probe" \
    build_balanced_nodes "$d4b/subs.txt" "$d4b/nodes.json" 3 >/dev/null 2>&1; rc=$?
check "rc2 fallback: bash собрал пул rc=0" "0" "$rc"
check "rc2 fallback: bash собрал 3 ноды" "3" "$(jget "$d4b/nodes.json" "len(d)")"
check_true "rc2 fallback: node_probe_ok вызывался" test "$BASH_PROBE_CALLS" -gt 0
# restore failing probe for isolation
node_probe_ok() { BASH_PROBE_CALLS=$((BASH_PROBE_CALLS+1)); return 1; }

# ---- карантин из report.json: blocked_country -> quarantine_add, ok/dead -> нет ----
d5="$(mk)"; seed "$d5/subs.txt"
cat > "$d5/report.json" <<'JSON'
[
  {"uri":"vless://a@h1.example:443#1","host":"h1.example","port":443,"class":"blocked_country","exit_ip":"1.2.3.4","country":"RU","latency_ms":100,"reason":"geo: RU"},
  {"uri":"vless://b@h2.example:443#2","host":"h2.example","port":443,"class":"ok","exit_ip":"5.6.7.8","country":"NL","latency_ms":50,"reason":""},
  {"uri":"vless://c@h3.example:443#3","host":"h3.example","port":443,"class":"dead","exit_ip":"","country":"","latency_ms":0,"reason":"timeout"}
]
JSON
: > "$QUAR_CALLS"; BASH_PROBE_CALLS=0
STUB_RC=0 STUB_NODES=2 STUB_REPORT="$d5/report.json" \
    OCVPN_PROBE_BIN="$WORK/stub-probe" \
    build_balanced_nodes "$d5/subs.txt" "$d5/nodes.json" 2 >/dev/null 2>&1; rc=$?
check "quarantine: rc=0" "0" "$rc"
check "quarantine: вызван ровно 1 раз" "1" "$(wc -l < "$QUAR_CALLS" | tr -d ' ')"
check_true "quarantine: host h1.example" grep -q "^h1.example	443	1.2.3.4" "$QUAR_CALLS"
check_true "quarantine: reason передан" grep -q "geo: RU" "$QUAR_CALLS"
check_true "quarantine: hours=GEO_QUARANTINE_HOURS" grep -q "	${GEO_QUARANTINE_HOURS}$" "$QUAR_CALLS"
check "quarantine: ok не карантинен" "0" "$(grep -c "^h2.example" "$QUAR_CALLS" | tr -d ' ')"
check "quarantine: dead не карантинен" "0" "$(grep -c "^h3.example" "$QUAR_CALLS" | tr -d ' ')"

# ---- карантин также при rc=3 ----
d6="$(mk)"; seed "$d6/subs.txt"
cat > "$d6/report.json" <<'JSON'
[
  {"uri":"vless://a@hb.example:443#1","host":"hb.example","port":443,"class":"blocked_country","exit_ip":"9.9.9.9","country":"BY","latency_ms":100,"reason":"geo: BY"}
]
JSON
: > "$QUAR_CALLS"; BASH_PROBE_CALLS=0
STUB_RC=3 STUB_NODES=1 STUB_REPORT="$d6/report.json" \
    OCVPN_PROBE_BIN="$WORK/stub-probe" \
    build_balanced_nodes "$d6/subs.txt" "$d6/nodes.json" 5 >/dev/null 2>&1; rc=$?
check "rc3+quarantine: rc=0" "0" "$rc"
check "rc3+quarantine: вызван 1 раз" "1" "$(wc -l < "$QUAR_CALLS" | tr -d ' ')"
check_true "rc3+quarantine: hb.example" grep -q "^hb.example	443	9.9.9.9" "$QUAR_CALLS"

# ---- пустой OCVPN_PROBE_BIN -> старый путь ----
d7="$(mk)"; seed "$d7/subs.txt"
: > "$QUAR_CALLS"; BASH_PROBE_CALLS=0
node_probe_ok() { BASH_PROBE_CALLS=$((BASH_PROBE_CALLS+1)); return 0; }
OCVPN_PROBE_BIN="" OCVPN_BALANCE_VALIDATE=1 \
    build_balanced_nodes "$d7/subs.txt" "$d7/nodes.json" 3 >/dev/null 2>&1; rc=$?
check "empty bin: rc=0 (bash path)" "0" "$rc"
check "empty bin: собрал 3 ноды bash-ом" "3" "$(jget "$d7/nodes.json" "len(d)")"
check_true "empty bin: bash-путь вызван" test "$BASH_PROBE_CALLS" -gt 0

# ---- OCVPN_PROBE_BIN не задан, auto-detect несуществующего -> старый путь ----
d8="$(mk)"; seed "$d8/subs.txt"
: > "$QUAR_CALLS"; BASH_PROBE_CALLS=0
node_probe_ok() { BASH_PROBE_CALLS=$((BASH_PROBE_CALLS+1)); return 0; }
(
    unset OCVPN_PROBE_BIN
    if [[ -x /usr/local/bin/ocvpn-probe ]]; then
        echo "SKIP"
        exit 0
    fi
    export OCVPN_BALANCE_VALIDATE=1
    build_balanced_nodes "$d8/subs.txt" "$d8/nodes.json" 3 >/dev/null 2>&1
    echo "$?"
    jget "$d8/nodes.json" "len(d)"
    echo "$BASH_PROBE_CALLS"
) > "$d8/res.txt" 2>&1
if grep -q "^SKIP$" "$d8/res.txt"; then
    PASS=$((PASS + 1)) # counted as pass-skip
else
    check "unset bin: rc=0" "0" "$(sed -n '1p' "$d8/res.txt")"
    check "unset bin: 3 ноды bash-ом" "3" "$(sed -n '2p' "$d8/res.txt")"
    check_true "unset bin: bash-путь вызван" test "$(sed -n '3p' "$d8/res.txt")" -gt 0
fi

# ---- rc=0 без report.json: не падает ----
d9="$(mk)"; seed "$d9/subs.txt"
: > "$QUAR_CALLS"; BASH_PROBE_CALLS=0
node_probe_ok() { BASH_PROBE_CALLS=$((BASH_PROBE_CALLS+1)); return 1; }
# stub that exits 0 but does NOT write report
cat > "$WORK/stub-probe-noreport" <<'STUB'
#!/usr/bin/env bash
set -euo pipefail
out="" n="0" prefix="node-"
while [[ $# -gt 0 ]]; do
    case "$1" in
        --out) out="$2"; shift 2 ;;
        --n) n="$2"; shift 2 ;;
        --prefix) prefix="$2"; shift 2 ;;
        *) shift ;;
    esac
done
python3 - "$out" "$n" "$prefix" <<'PY'
import json, sys
out, n, prefix = sys.argv[1], int(sys.argv[2]), sys.argv[3]
nodes = [{"tag": prefix+str(i), "protocol": "vless", "settings": {"address":"h%d.example"%i,"port":443}} for i in range(1,n+1)]
open(out,'w').write(json.dumps(nodes))
PY
exit 0
STUB
chmod +x "$WORK/stub-probe-noreport"
OCVPN_PROBE_BIN="$WORK/stub-probe-noreport" \
    build_balanced_nodes "$d9/subs.txt" "$d9/nodes.json" 3 >/dev/null 2>&1; rc=$?
check "no-report: rc=0" "0" "$rc"
check "no-report: nodes приняты" "3" "$(jget "$d9/nodes.json" "len(d)")"
check "no-report: quarantine не вызван" "0" "$(wc -l < "$QUAR_CALLS" | tr -d ' ')"


# ---- bg revalidate: scheduled on success, cleared after launch, no dup ----
d10="$(mk)"; seed "$d10/subs.txt"
: > "$QUAR_CALLS"; BASH_PROBE_CALLS=0
STUB_RC=0 STUB_NODES=3 STUB_REPORT="" \
    OCVPN_PROBE_BIN="$WORK/stub-probe" \
    build_balanced_nodes "$d10/subs.txt" "$d10/nodes.json" 3 >/dev/null 2>&1
check "reval: scheduled bin set" "$WORK/stub-probe" "$_OCVPN_PROBE_REVALIDATE_BIN"
check_true "reval: scheduled subs is cands.txt" test "${_OCVPN_PROBE_REVALIDATE_SUBS##*/}" = "cands.txt"
check "reval: scheduled n" "3" "$_OCVPN_PROBE_REVALIDATE_N"
check "reval: scheduled prefix" "node-" "$_OCVPN_PROBE_REVALIDATE_PREFIX"
check_true "reval: scheduled report is revalidate" test "${_OCVPN_PROBE_REVALIDATE_REPORT##*/}" = "report.revalidate.json"

# stub that records invocations
REVAL_LOG="$WORK/reval.log"; : > "$REVAL_LOG"
export REVAL_LOG
cat > "$WORK/stub-reval" <<'STUB'
#!/usr/bin/env bash
echo "called:$*" >> "${REVAL_LOG:?}"
exit 0
STUB
chmod +x "$WORK/stub-reval"
# point pending at our logging stub
_OCVPN_PROBE_REVALIDATE_BIN="$WORK/stub-reval"
_OCVPN_PROBE_REVALIDATE_SUBS="$d10/subs.txt"
_OCVPN_PROBE_REVALIDATE_OUT="$d10/nodes.json"
_OCVPN_PROBE_REVALIDATE_N="3"
_OCVPN_PROBE_REVALIDATE_PREFIX="node-"
_OCVPN_PROBE_REVALIDATE_REPORT="$d10/report.revalidate.json"
ocvpn_probe_bg_revalidate
# wait for background job
sleep 0.3
check "reval: cleared after launch" "" "$_OCVPN_PROBE_REVALIDATE_BIN"
check "reval: invoked once" "1" "$(wc -l < "$REVAL_LOG" | tr -d ' ')"
check_true "reval: has --validate" grep -q -- "--validate" "$REVAL_LOG"
check_true "reval: has --cache-ttl 0" grep -q -- "--cache-ttl" "$REVAL_LOG"
check_true "reval: has --subs" grep -q -- "--subs" "$REVAL_LOG"
# second call - no dup
ocvpn_probe_bg_revalidate
sleep 0.1
check "reval: no dup after second call" "1" "$(wc -l < "$REVAL_LOG" | tr -d ' ')"

# ---- no revalidate scheduled on rc=1/2 fallback ----
d11="$(mk)"; seed "$d11/subs.txt"
_OCVPN_PROBE_REVALIDATE_BIN=""
BASH_PROBE_CALLS=0
node_probe_ok() { BASH_PROBE_CALLS=$((BASH_PROBE_CALLS+1)); return 0; }
STUB_RC=1 STUB_NODES=0 STUB_REPORT="" \
    OCVPN_BALANCE_VALIDATE=1 OCVPN_PROBE_BIN="$WORK/stub-probe" \
    build_balanced_nodes "$d11/subs.txt" "$d11/nodes.json" 3 >/dev/null 2>&1
check "rc1: revalidate not scheduled" "" "$_OCVPN_PROBE_REVALIDATE_BIN"

finish
