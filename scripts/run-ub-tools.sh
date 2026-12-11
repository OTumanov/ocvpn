#!/usr/bin/env bash
# ub-mode: зафиксировать фактический запуск crapper/dryer/mutator по изменённым
# исходникам. Bash-скрипты эти инструменты не разбирают (это фиксируется как
# факт), поэтому вывод пишется как есть — без выдуманных цифр.
set -uo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT" || exit 1
OUT="${1:-.metrics/tools.txt}"
mkdir -p .metrics

FILES=()
while IFS= read -r f; do
    [[ -n "$f" ]] && FILES+=("$f")
done < <(git diff --name-only "${UB_BASELINE_COMMIT:-7173678}" -- '*.sh' 2>/dev/null | grep -v '^tests/' | grep -v '^\.metrics/' | grep -v '^scripts/' || true)
[[ ${#FILES[@]} -gt 0 ]] || FILES=(ocvpn.sh)

{
    echo "## crapper"
    echo "\$ crapper ${FILES[*]} --no-coverage"
    crapper "${FILES[@]}" --no-coverage 2>&1 || true
    echo
    echo "## dryer"
    echo "\$ dryer ${FILES[*]} --threshold 0.8"
    dryer "${FILES[@]}" --threshold 0.8 2>&1 || true
    echo
    echo "## mutator"
    echo "\$ mutator ${FILES[*]} --scan"
    mutator "${FILES[@]}" --scan 2>&1 || true
    echo
    echo "## bash"
    echo "\$ bash -n ${FILES[*]}"
    bash -n "${FILES[@]}" 2>&1 && echo "bash -n OK"
} > "$OUT"
echo "ub-mode tools → $OUT"
