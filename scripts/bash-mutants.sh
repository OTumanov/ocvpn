#!/usr/bin/env bash
# Точечные мутации для bash (mutator не умеет bash). Каждый мутант обязан
# умереть на своём целевом тесте. Полный прогон всех мутаций не делается.
set -uo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT" || exit 1

run_mutant() { # name test file old new
    local name="$1" test="$2" old="$3" new="$4" tmp rc
    tmp="$(mktemp /tmp/ocvpn-mutant.XXXXXX)"
    python3 - "$tmp" "$old" "$new" <<'PY' || { rm -f "$tmp"; echo "SURVIVOR $name (pattern not found)"; return 1; }
import sys
src, old, new = sys.argv[1], sys.argv[2], sys.argv[3]
data = open("ocvpn.sh", encoding="utf-8").read()
if data.count(old) < 1:
    sys.exit(1)
open(src, "w", encoding="utf-8").write(data.replace(old, new))
PY
    OCVPN_SCRIPT="$tmp" bash "tests/$test" >/dev/null 2>&1; rc=$?
    rm -f "$tmp"
    if [[ $rc -ne 0 ]]; then
        echo "KILLED   $name ($test rc=$rc)"
        return 0
    fi
    echo "SURVIVOR $name ($test passed)"
    return 1
}

FAIL=0
run_mutant "reset-loop"        cov-hardening.sh \
    '( sleep "$d"; reset_opencode_conns )' '(:)' || FAIL=1
run_mutant "pattern-451"       cov-keys.sh \
    '    "HTTP 451"' '' || FAIL=1
run_mutant "mask-url"          cov-secrets.sh \
    'printf '\''%s://%s/<...>'\'' "$scheme" "$host"' 'printf '\''%s'\'' "$s"' || FAIL=1
run_mutant "stop-all-pattern"  cov-status.sh \
    '_kill_matching "^bash ${self_re}( |$)"' '_kill_matching '\''ocvpn(\.sh)?$'\''' || FAIL=1
run_mutant "quarantine-after"  cov-balancer.sh \
    'if rebuild_balanced_pool; then' 'if false; then' || FAIL=1

if [[ $FAIL -ne 0 ]]; then
    echo "FAIL: есть выжившие мутанты"
    exit 1
fi
echo "OK: все мутанты убиты"
