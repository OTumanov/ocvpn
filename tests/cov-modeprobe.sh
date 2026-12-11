#!/usr/bin/env bash
# Покрытие OCVPN_MODEL_PROBE: выключатель проверки free-моделей.
. "$(dirname "$0")/lib.sh"

echo "=== [1] OCVPN_MODEL_PROBE=0 ==="
AUTH_DIR="$HOME/.local/share/opencode"; mkdir -p "$AUTH_DIR"
printf '{"opencode":{"key":"SECRETKEY"}}' > "$AUTH_DIR/auth.json"

: > "$WORK/mp_disabled_calls"
res="$( ( export OCVPN_MODEL_PROBE=0
         curl() { echo x >> "$WORK/mp_disabled_calls"; printf '%s\n%s' '' 200; }
         check_model_available >/dev/null 2>&1; echo $? ) )"
check "probe=0 rc" "0" "$res"
disabled_calls="$(wc -l < "$WORK/mp_disabled_calls" 2>/dev/null || echo 0)"
check "probe=0 curl count" "0" "$disabled_calls"

echo "=== [2] default (probe включён) ==="
: > "$WORK/mp_default_calls"
res="$( ( unset OCVPN_MODEL_PROBE
         curl() { echo x >> "$WORK/mp_default_calls"; printf '%s\n%s' '' 200; }
         check_model_available >/dev/null 2>&1; echo $? ) )"
check "default rc" "0" "$res"
default_calls="$(wc -l < "$WORK/mp_default_calls" 2>/dev/null || echo 0)"
check_true "default curl called" test "$default_calls" -gt 0

finish