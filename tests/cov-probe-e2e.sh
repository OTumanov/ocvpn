#!/usr/bin/env bash
# tests/cov-probe-e2e.sh — E2E стенд для ocvpn-probe.
# Герметично: только 127.0.0.1, без внешней сети, без настоящего xray.
# Сценарии: exit 0 (>=n валидных), 1 (0 валидных), 2 (битые аргументы),
# 3 (частичный успех), report.json с причинами.
set -uo pipefail

# coverage.sh запускает cov-*.sh под BASH_ENV-трейсом ocvpn.sh; e2e гоняет Go-бинарь
# и не должен наследовать трейс (иначе дочерний bash-конвертер ломается).
unset BASH_ENV OCVPN_TRACE_FILE

HERE="$(cd "$(dirname "$0")" && pwd)"
REPO="$(cd "$(dirname "$0")/.." && pwd)"

cleanup() {
    [[ -n "${HTTP_STUB_PID:-}" ]] && kill "$HTTP_STUB_PID" 2>/dev/null || true
    [[ -n "${WORK:-}" ]] && rm -rf "$WORK" 2>/dev/null || true
    pkill -f "tests/fake-xray.py" 2>/dev/null || true
    pkill -f "tests/http-stub.py" 2>/dev/null || true
}
trap cleanup EXIT

command -v go >/dev/null 2>&1 || { echo "FAIL: go не найден"; exit 1; }
command -v python3 >/dev/null 2>&1 || { echo "FAIL: python3 не найден"; exit 1; }
command -v jq >/dev/null 2>&1 || { echo "FAIL: jq не найден"; exit 1; }

WORK="$(mktemp -d /tmp/ocvpn-probe-e2e-XXXXXX)"
PROBE_BIN="$WORK/ocvpn-probe"
echo ">>> Сборка ocvpn-probe..."
go build -o "$PROBE_BIN" "$REPO/cmd/ocvpn-probe/" || { echo "FAIL: сборка ocvpn-probe"; exit 1; }
[[ -x "$PROBE_BIN" ]] || { echo "FAIL: бинарник не создан"; exit 1; }
echo "    Бинарник: $PROBE_BIN"

# --- Извлечение ocvpn.sh из git HEAD ---
OCVPN_SH="$WORK/ocvpn.sh"
git -C "$REPO" show HEAD:ocvpn.sh > "$OCVPN_SH" || { echo "FAIL: не извлекли ocvpn.sh"; exit 1; }
chmod +x "$OCVPN_SH"

# --- Порты (динамически) ---
SOCKS_PORT=$(python3 -c "import socket; s=socket.socket(); s.bind(('127.0.0.1',0)); print(s.getsockname()[1]); s.close()")
HTTP_PORT=$(python3 -c "import socket; s=socket.socket(); s.bind(('127.0.0.1',0)); print(s.getsockname()[1]); s.close()")
REDIRECT_PORT=$(python3 -c "import socket; s=socket.socket(); s.bind(('127.0.0.1',0)); print(s.getsockname()[1]); s.close()")
PROBE_URL="http://127.0.0.1:$HTTP_PORT"

# Переопределяем порты в извлечённом ocvpn.sh
sed -i "s/^SOCKS_PORT=.*$/SOCKS_PORT=$SOCKS_PORT/" "$OCVPN_SH"

# --- Запуск HTTP-стаба ---
python3 "$HERE/http-stub.py" "$HTTP_PORT" normal &
HTTP_STUB_PID=$!
sleep 0.5

PASS=0
FAIL=0

check() { if [[ "$2" == "$3" ]]; then PASS=$((PASS + 1)); else FAIL=$((FAIL + 1)); echo "FAIL: $1 (want=[$2] got=[$3])"; fi }

run_probe() {
    local subs="$1" out="$2" n="$3"; shift 3
    export PATH="$HERE:$PATH"
    SOCKS_PORT="$SOCKS_PORT" HTTP_PORT="$HTTP_PORT" REDIRECT_PORT="$REDIRECT_PORT" \
        OCVPN_STATE_DIR="$WORK/state" \
        "$PROBE_BIN" --subs "$subs" --out "$out" --n "$n" --prefix "node-" \
        --script "$OCVPN_SH" --probe-url "$PROBE_URL" --timeout 5s --startup 2s \
        "$@" 2>/dev/null
    return $?
}

# --- Сценарий (a): >= n валидных -> exit 0 ---
echo ">>> Сценарий (a): >= n валидных -> exit 0"
SUBS_A="$WORK/subs-a.txt"
cat > "$SUBS_A" <<EOF
vless://aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa@127.0.0.1:${HTTP_PORT}?security=none&type=tcp#ok-1
vless://bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb@127.0.0.1:${HTTP_PORT}?security=none&type=tcp#ok-2
vless://cccccccc-cccc-cccc-cccc-cccccccccccc@127.0.0.1:${HTTP_PORT}?security=none&type=tcp#ok-3
EOF
OUT_A="$WORK/nodes-a.json"
REPORT_A="$WORK/report-a.json"
run_probe "$SUBS_A" "$OUT_A" 3 --report "$REPORT_A"
RC_A=$?
check "scenario a: rc=0" "0" "$RC_A"
if [[ -f "$OUT_A" ]]; then
    LEN_A=$(jq 'length' "$OUT_A" 2>/dev/null || echo 0)
    check "scenario a: len(nodes.json)=3" "3" "$LEN_A"
    TAGS_A=$(jq -r '.[].tag' "$OUT_A" 2>/dev/null | tr '\n' ',' | sed 's/,$//')
    check "scenario a: теги node-1,node-2,node-3" "node-1,node-2,node-3" "$TAGS_A"
    PROTO_A=$(jq -r '.[].protocol' "$OUT_A" 2>/dev/null | head -1)
    check "scenario a: protocol не пустой" "vless" "$PROTO_A"
else
    check "scenario a: nodes.json существует" "1" "0"
fi

# --- Сценарий (b): частичный успех (1 из 2) -> exit 3 ---
echo ">>> Сценарий (b): частичный успех -> exit 3"
SUBS_B="$WORK/subs-b.txt"
cat > "$SUBS_B" <<EOF
vless://aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa@127.0.0.1:${HTTP_PORT}?security=none&type=tcp#ok-1
vless://dddddddd-dddd-dddd-dddd-dddddddddddd@127.0.0.1:19999?security=none&type=tcp#dead-1
EOF
OUT_B="$WORK/nodes-b.json"
REPORT_B="$WORK/report-b.json"
run_probe "$SUBS_B" "$OUT_B" 3 --report "$REPORT_B"
RC_B=$?
check "scenario b: rc=3" "3" "$RC_B"
if [[ -f "$OUT_B" ]]; then
    LEN_B=$(jq 'length' "$OUT_B" 2>/dev/null || echo 0)
    check "scenario b: len(nodes.json)=1" "1" "$LEN_B"
fi

# --- Сценарий (c): все мёртвые -> exit 1, nodes.json = [] ---
echo ">>> Сценарий (c): все мёртвые -> exit 1"
SUBS_C="$WORK/subs-c.txt"
cat > "$SUBS_C" <<EOF
vless://eeeeeeee-eeee-eeee-eeee-eeeeeeeeeeee@127.0.0.1:19999?security=none&type=tcp#dead-1
vless://ffffffff-ffff-ffff-ffff-ffffffffffff@127.0.0.1:19998?security=none&type=tcp#dead-2
EOF
OUT_C="$WORK/nodes-c.json"
REPORT_C="$WORK/report-c.json"
run_probe "$SUBS_C" "$OUT_C" 3 --report "$REPORT_C"
RC_C=$?
check "scenario c: rc=1" "1" "$RC_C"
if [[ -f "$OUT_C" ]]; then
    LEN_C=$(jq 'length' "$OUT_C" 2>/dev/null || echo 0)
    check "scenario c: nodes.json=[]" "0" "$LEN_C"
fi

# --- Сценарий (d): битые аргументы -> exit 2 ---
echo ">>> Сценарий (d): битые аргументы -> exit 2"
"$PROBE_BIN" --n 8 2>/dev/null; RC_D1=$?
check "scenario d: --n 8 -> rc=2" "2" "$RC_D1"
"$PROBE_BIN" --subs /nonexistent --out /tmp/out.json 2>/dev/null; RC_D2=$?
check "scenario d: --subs несуществующий -> rc=2" "2" "$RC_D2"

# --- Сценарий (e): report.json содержит причины ---
echo ">>> Сценарий (e): report.json с причинами"
SUBS_E="$WORK/subs-e.txt"
cat > "$SUBS_E" <<EOF
vless://aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa@127.0.0.1:${HTTP_PORT}?security=none&type=tcp#ok-1
vless://dddddddd-dddd-dddd-dddd-dddddddddddd@127.0.0.1:19999?security=none&type=tcp#dead-1
EOF
OUT_E="$WORK/nodes-e.json"
REPORT_E="$WORK/report-e.json"
run_probe "$SUBS_E" "$OUT_E" 3 --report "$REPORT_E"
RC_E=$?
check "scenario e: rc=3" "3" "$RC_E"
if [[ -f "$REPORT_E" ]]; then
    REPORT_LEN=$(jq 'length' "$REPORT_E" 2>/dev/null || echo 0)
    check "scenario e: report имеет 2 записи" "2" "$REPORT_LEN"
    REASON_E1=$(jq -r '.[0].reason' "$REPORT_E" 2>/dev/null)
    REASON_E2=$(jq -r '.[1].reason' "$REPORT_E" 2>/dev/null)
    echo "    report reasons: [$REASON_E1, $REASON_E2]"
    REASONS_SET=$(echo -e "$REASON_E1\n$REASON_E2" | sort -u | tr '\n' ',' | sed 's/,$//')
    check "scenario e: есть разные причины" "2" "$(echo -e "$REASON_E1\n$REASON_E2" | sort -u | wc -l)"
else
    check "scenario e: report.json существует" "1" "0"
fi

# --- Негатив: битый бинарь -> не пишет --out ---
echo ">>> Негатив: битый бинарь -> не пишет --out"
BAD_BIN="$WORK/bad-probe"
echo "#!/bin/bash" > "$BAD_BIN"
echo "echo 'broken probe' >&2" >> "$BAD_BIN"
echo "exit 3" >> "$BAD_BIN"
chmod +x "$BAD_BIN"
"$BAD_BIN" --subs "$SUBS_A" --out "$WORK/bad-out.json" --n 3 2>/dev/null; RC_BAD=$?
if [[ -f "$WORK/bad-out.json" ]]; then
    check "битый бинарь: не пишет --out" "0" "$(wc -l < "$WORK/bad-out.json" 2>/dev/null || echo 0)"
else
    check "битый бинарь: не пишет --out" "1" "1"
fi

echo ""
echo "Итог: PASS=$PASS FAIL=$FAIL"
[[ $FAIL -eq 0 ]]