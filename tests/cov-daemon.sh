#!/usr/bin/env bash
# TDD: демон-цикл — автоспавн вотчдога и пересборка пула.
. "$(dirname "$0")/lib.sh"

d="$(mktemp -d "$WORK/daemon.XXXXXX")"
TMPDIR="$d"; mkdir -p "$TMPDIR"
OCVPN_LOG="$d/ocvpn.log"
WATCH_PIDFILE="$d/watch.pid"
spawned="$d/spawned.log"; : > "$spawned"
_spawn() { printf 'spawn\n' >> "$spawned"; }

OCVPN_ENABLE_WATCH=0 start_watch_if_enabled
check "watch: disabled no spawn" "0" "$(grep -c spawn "$spawned" 2>/dev/null)"

OCVPN_ENABLE_WATCH=1; echo $$ > "$WATCH_PIDFILE"
start_watch_if_enabled
check "watch: alive no respawn" "0" "$(grep -c spawn "$spawned" 2>/dev/null)"

rm -f "$WATCH_PIDFILE"
OCVPN_ENABLE_WATCH=1 start_watch_if_enabled
check "watch: spawn" "1" "$(grep -c spawn "$spawned" 2>/dev/null)"

SUBS_FILE="$d/subs.txt"; : > "$SUBS_FILE"
XRAY_BIN="$WORK/fake-xray-rb"
printf '#!/usr/bin/env bash\nsleep 30\n' > "$XRAY_BIN"; chmod +x "$XRAY_BIN"
fetch_subscription() { return 0; }
merge_dynamic_subs() { return 0; }
build_balanced_nodes() { printf '[{"tag":"node-1"}]' > "$2"; return 0; }
emit_balanced_config() { mkdir -p "$2"; : > "$2/config.json"; return 0; }
reset_opencode_conns() { return 0; }
sleep() { :; }
XRAY_PID=""

rebuild_balanced_pool >/dev/null 2>&1; rc=$?
check "rebuild: ok -> 0" "0" "$rc"

build_balanced_nodes() { return 1; }
rebuild_balanced_pool >/dev/null 2>&1; rc=$?
check "rebuild: build fail -> 1" "1" "$rc"

finish
