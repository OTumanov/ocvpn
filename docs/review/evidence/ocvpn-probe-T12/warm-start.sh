#!/usr/bin/env bash
# T12 warm start measurement script.
# Run 1 (cold): creates cache at $OCVPN_STATE_DIR/balance_cache.ndjson with ≥5 unique host:port entries.
# 5 runs with --validate: time to write nodes.json ≤ 2s (warm path, no xray launched).
set -uo pipefail

REPO="/home/it-2/ocvpn-probe"
BIN="/tmp/ocvpn-probe-bin"
WORK="$(mktemp -d /tmp/t12-warm-XXXXXX)"
echo "WORK=$WORK"

# Build probe binary
go build -o "$BIN" "$REPO/cmd/ocvpn-probe/" || { echo "FAIL: build"; exit 1; }

# Extract ocvpn.sh
OCVPN_SH="$WORK/ocvpn.sh"
git -C "$REPO" show HEAD:ocvpn.sh > "$OCVPN_SH" || { echo "FAIL: ocvpn.sh"; exit 1; }
chmod +x "$OCVPN_SH"

# Dynamic SOCKS port for fake-xray
SOCKS_PORT=$(python3 -c "import socket; s=socket.socket(); s.bind(('127.0.0.1',0)); print(s.getsockname()[1]); s.close()")
REDIRECT_PORT=$(python3 -c "import socket; s=socket.socket(); s.bind(('127.0.0.1',0)); print(s.getsockname()[1]); s.close()")
# Live target ports: 41001-41008 (each has its own http-stub)
LIVE_PORTS=(41001 41002 41003 41004 41005 41006 41007 41008)
echo "PORTS: SOCKS=$SOCKS_PORT REDIRECT=$REDIRECT_PORT LIVE=41001-41008"

# Patch ocvpn.sh
sed -i "s/^SOCKS_PORT=.*$/SOCKS_PORT=$SOCKS_PORT/" "$OCVPN_SH"

# Start fake-xray (SOCKS proxy stub) — only needed for cold run
python3 "$REPO/tests/fake-xray.py" "$SOCKS_PORT" > "$WORK/fake-xray.log" 2>&1 &
FX_PID=$!
sleep 0.5
cat "$WORK/fake-xray.log"

# Start 8 http-stub instances on unique live ports
HTTP_PIDS=()
for port in "${LIVE_PORTS[@]}"; do
    python3 "$REPO/tests/http-stub.py" "$port" normal &
    HTTP_PIDS+=("$!")
done
sleep 0.5

# Create 10 candidates (8 live on unique ports + 2 dead)
SUBS="$WORK/subs.txt"
: > "$SUBS"
for i in 1 2 3 4 5 6 7 8; do
    echo "vless://live${i}-aaaa-aaaa-aaaa-aaaaaaaaaaaa@127.0.0.1:${LIVE_PORTS[$((i-1))]}?security=none&type=tcp#ok-${i}" >> "$SUBS"
done
echo "vless://dead1-aaaa-aaaa-aaaa-aaaaaaaaaaaa@127.0.0.1:19999?security=none&type=tcp#dead-1" >> "$SUBS"
echo "vless://dead2-aaaa-aaaa-aaaa-aaaaaaaaaaaa@127.0.0.1:19998?security=none&type=tcp#dead-2" >> "$SUBS"

# Stable cache path via OCVPN_STATE_DIR
STATE_DIR="$WORK/state"
mkdir -p "$STATE_DIR"
export OCVPN_STATE_DIR="$STATE_DIR"
CACHE_PATH="$STATE_DIR/balance_cache.ndjson"
echo "Cache path: $CACHE_PATH"

echo "=== Run 1 (cold, creates cache) ==="
START_NS=$(date +%s%N)
PATH="$REPO/tests:$PATH" OCVPN_STATE_DIR="$STATE_DIR" \
    "$BIN" --subs "$SUBS" --out "$WORK/nodes-warm-1.json" --n 5 --prefix "node-" \
        --script "$OCVPN_SH" --probe-url "http://127.0.0.1:${LIVE_PORTS[0]}" --timeout 4s --startup 2s --jobs 8 \
        --cache "$CACHE_PATH" --validate \
        2>/dev/null
RC1=$?
END_NS=$(date +%s%N)
ELAPSED1_MS=$(( (END_NS - START_NS) / 1000000 ))
echo "rc=$RC1 elapsed_ms=${ELAPSED1_MS}"
echo "Cache exists: $([[ -f "$CACHE_PATH" ]] && echo yes || echo no)"
echo "Cache entries: $(wc -l < "$CACHE_PATH" 2>/dev/null || echo 0)"
echo "Cache host:port entries:"
cat "$CACHE_PATH" 2>/dev/null | jq -r '.host + ":" + (.port | tostring)' | sort -u

echo ""
echo "=== Verify warm start path (no xray should launch) ==="
# Kill fake-xray after cold run — warm start should NOT need it
kill "$FX_PID" 2>/dev/null || true
sleep 0.3
echo "fake-xray killed, warm runs should not need it"

echo ""
echo "=== Warm start 5 runs (--validate) ==="
TIMES=()
for run in 1 2 3 4 5; do
    echo "--- Run $run ---"
    START_NS=$(date +%s%N)
    PATH="$REPO/tests:$PATH" OCVPN_STATE_DIR="$STATE_DIR" \
        "$BIN" --subs "$SUBS" --out "$WORK/nodes-warm-validate-$run.json" --n 5 --prefix "node-" \
            --script "$OCVPN_SH" --probe-url "http://127.0.0.1:${LIVE_PORTS[0]}" --timeout 4s --startup 2s --jobs 8 \
            --cache "$CACHE_PATH" --validate \
            2>/dev/null
    RC=$?
    END_NS=$(date +%s%N)
    ELAPSED_MS=$(( (END_NS - START_NS) / 1000000 ))
    TIMES+=("$ELAPSED_MS")
    echo "rc=$RC elapsed_ms=${ELAPSED_MS}"
    if [[ -f "$WORK/nodes-warm-validate-$run.json" ]]; then
        echo "--- tags: $(jq -r '.[].tag' "$WORK/nodes-warm-validate-$run.json" 2>/dev/null | tr '\n' ',' | sed 's/,$//') ---"
    fi
done

# Median
SORTED_TIMES=($(printf '%s\n' "${TIMES[@]}" | sort -n))
MEDIAN="${SORTED_TIMES[2]}"
echo ""
echo "=== Warm start results ==="
echo "Times (ms): ${TIMES[*]}"
echo "Median: ${MEDIAN} ms"
echo "Budget: 2000 ms"
if [[ "$MEDIAN" -le 2000 ]]; then
    echo "PASS: median ${MEDIAN}ms <= 2000ms"
else
    echo "FAIL: median ${MEDIAN}ms > 2000ms"
fi

# Cleanup stubs
kill "${HTTP_PIDS[@]}" 2>/dev/null || true
rm -rf "$WORK"
