#!/usr/bin/env bash
# TDD: run_balanced — успех, probe 000 (откат), dead xray (откат).
. "$(dirname "$0")/lib.sh"

d="$(mktemp -d "$WORK/run.XXXXXX")"
TMPDIR="$d"; mkdir -p "$TMPDIR"
SUBS_FILE="$d/subs.txt"; : > "$SUBS_FILE"
XRAY_BIN="$WORK/fake-xray-run"
cat > "$XRAY_BIN" <<'EOF'
#!/usr/bin/env bash
sleep 30
EOF
chmod +x "$XRAY_BIN"

build_balanced_nodes() { printf '[{"tag":"n1"},{"tag":"n2"},{"tag":"n3"}]' > "$2"; return 0; }
emit_balanced_config() { mkdir -p "$2"; : > "$2/config.json"; return 0; }
activate_current() { return 0; }
supervise() { return 0; }
supervise_balanced() { return 0; }
tg_update_dynamic_subs() { return 2; }
merge_dynamic_subs() { return 0; }
sleep() { :; }
SOCKS_PORT=24080

_kill_alive() { if [[ "$1" == "-0" ]]; then return 0; fi; command kill "$@" 2>/dev/null || true; }
_kill_dead()  { if [[ "$1" == "-0" ]]; then return 1; fi; command kill "$@" 2>/dev/null || true; }

kill() { _kill_alive "$@"; }
curl() { printf '200'; }
run_balanced >/dev/null 2>&1; rc=$?
check "run_balanced: probe ok -> 0" "0" "$rc"

curl() { printf '000'; }
run_balanced >/dev/null 2>&1; rc=$?
check "run_balanced: probe 000 -> 1" "1" "$rc"

kill() { _kill_dead "$@"; }
curl() { printf '200'; }
run_balanced >/dev/null 2>&1; rc=$?
check "run_balanced: dead xray -> 1" "1" "$rc"

finish
