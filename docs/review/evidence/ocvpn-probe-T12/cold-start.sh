#!/usr/bin/env bash
# T12 cold start measurement script.
# 10 candidates (8 live on UNIQUE ports 41001-41008 + 2 dead on 19998/19999), n=5, jobs=8, --timeout 4s.
# 5 runs, median wall time.
set -uo pipefail

REPO="/home/it-2/ocvpn-probe"
BIN="/tmp/ocvpn-probe-bin"
WORK="$(mktemp -d /tmp/t12-cold-XXXXXX)"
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

# Start fake-xray (SOCKS proxy stub)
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

echo "=== Cold start 5 runs (n=5, jobs=8, --timeout 4s) ==="
echo "Candidates: 8 live on 127.0.0.1:41001-41008, 2 dead on 19998/19999"
TIMES=()
for run in 1 2 3 4 5; do
    echo "--- Run $run ---"
    START_NS=$(date +%s%N)
    PATH="$REPO/tests:$PATH" \
    "$BIN" --subs "$SUBS" --out "$WORK/nodes-cold-$run.json" --n 5 --prefix "node-" \
        --script "$OCVPN_SH" --probe-url "http://127.0.0.1:${LIVE_PORTS[0]}" --timeout 4s --startup 2s --jobs 8 \
        2>/dev/null
    RC=$?
    END_NS=$(date +%s%N)
    ELAPSED_MS=$(( (END_NS - START_NS) / 1000000 ))
    TIMES+=("$ELAPSED_MS")
    echo "rc=$RC elapsed_ms=${ELAPSED_MS}"
    if [[ -f "$WORK/nodes-cold-$run.json" ]]; then
        echo "--- tags: $(jq -r '.[].tag' "$WORK/nodes-cold-$run.json" 2>/dev/null | tr '\n' ',' | sed 's/,$//') ---"
    fi
done

# Median
SORTED_TIMES=($(printf '%s\n' "${TIMES[@]}" | sort -n))
MEDIAN="${SORTED_TIMES[2]}"
echo ""
echo "=== Cold start results ==="
echo "Times (ms): ${TIMES[*]}"
echo "Median: ${MEDIAN} ms"
echo "Budget: 3000 ms"
if [[ "$MEDIAN" -le 3000 ]]; then
    echo "PASS: median ${MEDIAN}ms <= 3000ms"
else
    echo "FAIL: median ${MEDIAN}ms > 3000ms"
fi

# Cleanup stubs
kill "$FX_PID" "${HTTP_PIDS[@]}" 2>/dev/null || true
rm -rf "$WORK"
