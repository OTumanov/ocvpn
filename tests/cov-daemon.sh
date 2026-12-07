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
build_balanced_nodes() { printf '[{"tag":"n1"},{"tag":"n2"},{"tag":"n3"}]' > "$2"; return 0; }
emit_balanced_config() { mkdir -p "$2"; : > "$2/config.json"; return 0; }
reset_opencode_conns() { return 0; }
sleep() { :; }
XRAY_PID=""
OCVPN_ZERO_GAP=0

rebuild_balanced_pool >/dev/null 2>&1; rc=$?
check "rebuild: ok -> 0" "0" "$rc"

build_balanced_nodes() { return 1; }
rebuild_balanced_pool >/dev/null 2>&1; rc=$?
check "rebuild: build fail -> 1" "1" "$rc"

# rebuild с живым старым xray -> kill/wait
command sleep 30 &
LIVE=$!
XRAY_PID=$LIVE
build_balanced_nodes() { printf '[{"tag":"n1"},{"tag":"n2"},{"tag":"n3"}]' > "$2"; return 0; }
rebuild_balanced_pool >/dev/null 2>&1; rc=$?
check "rebuild: ok with live old -> 0" "0" "$rc"
kill -0 "$LIVE" 2>/dev/null; rc=$?
check "rebuild: old xray killed" "1" "$rc"

# balanced_tick
rebuild_n=0
rebuild_balanced_pool() { rebuild_n=$((rebuild_n+1)); return 0; }
tg_update_dynamic_subs() { return 2; }
self_update_check() { return 1; }
OCVPN_TELEGRAM_POLL=10; OCVPN_SUBS_REFRESH=1000; OCVPN_SELF_UPDATE=1000
BAL_INIT_MERGED=1; LAST_TG=0; LAST_SUBS=100; LAST_UPD=100
balanced_tick 100; rc=$?
check "tick: no-change -> 0" "0" "$rc"
check "tick: no rebuild" "0" "$rebuild_n"

tg_update_dynamic_subs() { return 0; }
LAST_TG=0; LAST_SUBS=100; LAST_UPD=100
balanced_tick 100; rc=$?
check "tick: tg change -> rebuild" "1" "$rebuild_n"

self_update_check() { return 0; }
LAST_TG=100; LAST_SUBS=100; LAST_UPD=0
OCVPN_SELF_UPDATE=10
balanced_tick 100; rc=$?
check "tick: self-update -> 2" "2" "$rc"

# supervise: dead xray -> 1
XRAY_PID=999999
kill() { if [[ "$1" == "-0" ]]; then return 1; fi; command kill "$@" 2>/dev/null || true; }
supervise_balanced >/dev/null 2>&1; rc=$?
check "supervise: dead xray -> 1" "1" "$rc"

# tick: плановый subs-refresh
rebuild_n=0
tg_update_dynamic_subs() { return 2; }
self_update_check() { return 1; }
OCVPN_TELEGRAM_POLL=1000; OCVPN_SUBS_REFRESH=10; OCVPN_SELF_UPDATE=1000
BAL_INIT_MERGED=1; LAST_TG=100; LAST_SUBS=0; LAST_UPD=100
balanced_tick 100; rc=$?
check "tick: subs refresh -> rebuild" "1" "$rebuild_n"

# maybe_reexec_on_update
exec() { EXEC_CALLED=1; }
_self_path() { printf '/x'; }
EXEC_CALLED=0; maybe_reexec_on_update 2 >/dev/null 2>&1
check "reexec: rc2 -> exec" "1" "$EXEC_CALLED"
EXEC_CALLED=0; maybe_reexec_on_update 0 >/dev/null 2>&1
check "reexec: rc0 -> no exec" "0" "$EXEC_CALLED"

finish
