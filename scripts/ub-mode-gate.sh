#!/usr/bin/env bash
# Жёсткий ub-mode гейт для ocvpn (bash + Go).
# Проверяет:
#   1) .metrics/ub-mode.json: дата, файлы, команды, пороги, выжившие.
#   2) .metrics/tools.txt: фактический запуск crapper/dryer/mutator/gofmt/vet/test/cover.
#   3) Полный tests/run.sh (functional + coverage-batch + go test batch) — 0 FAIL.
#   4) tests/coverage.sh: покрытие не ниже baseline и FAIL не больше baseline.
# Возвращает 0 только если всё сошлось.
set -uo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT" || exit 1

BASE_COMMIT="${UB_BASELINE_COMMIT:-7173678}"
COV_BASE="${UB_COV_BASELINE:-95.0}"
FAIL_BASE="${UB_FAIL_BASELINE:-0}"
PROOF=".metrics/ub-mode.json"
TOOLS=".metrics/tools.txt"

fail() { echo "ub-mode-gate: FAIL: $*" >&2; exit 1; }
note() { echo "ub-mode-gate: $*"; }

[[ -f "$PROOF" ]] || fail "нет $PROOF — прогони crapper/dryer/mutator и запиши доказательства"
[[ -f "$TOOLS" ]] || fail "нет $TOOLS — запусти scripts/run-ub-tools.sh"

python3 - "$PROOF" "$BASE_COMMIT" <<'PY' || exit 1
import json, os, subprocess, sys
proof_path, base = sys.argv[1], sys.argv[2]
# Получаем изменённые файлы (.sh/.go, без tests/, .metrics/, scripts/) из git diff
status = subprocess.run(["git", "diff", "--name-only", base, "--", "*.sh", "*.go"],
                        capture_output=True, text=True).stdout.split()
changed = [f for f in status
           if not f.startswith("tests/")
           and not f.startswith(".metrics/")
           and not f.startswith("scripts/")]
# Фильтруем несуществующие
changed = [f for f in changed if os.path.exists(f)]
if not changed:
    sys.exit("ub-mode-gate: FAIL: не найдено изменённых исходников (.sh/.go) относительно baseline")
try:
    p = json.load(open(proof_path, encoding="utf-8"))
except Exception as e:
    sys.exit(f"ub-mode-gate: FAIL: {proof_path} не JSON: {e}")
created = p.get("created_at", "")
try:
    from datetime import datetime, timezone
    pt = datetime.fromisoformat(created.replace("Z", "+00:00"))
    if pt.tzinfo is None:
        pt = pt.replace(tzinfo=timezone.utc)
    ptime = pt.timestamp()
except Exception:
    sys.exit("ub-mode-gate: FAIL: нет корректного created_at")
files = set(p.get("files") or [])
for f in changed:
    if f not in files:
        sys.exit(f"ub-mode-gate: FAIL: в доказательствах нет файла {f}")
    if os.stat(f).st_mtime > ptime + 1:
        sys.exit(f"ub-mode-gate: FAIL: {f} изменён после доказательств ub-mode")
for tool in ("crapper", "dryer", "mutator"):
    e = p.get(tool) or {}
    if tool not in str(e.get("command", "")):
        sys.exit(f"ub-mode-gate: FAIL: {tool}: команда не содержит {tool}")
c = p.get("crapper") or {}
if not isinstance(c.get("new_over_threshold"), list):
    sys.exit("ub-mode-gate: FAIL: crapper.new_over_threshold должен быть массивом")
if c["new_over_threshold"]:
    sys.exit("ub-mode-gate: FAIL: новые функции выше порога: " + ", ".join(c["new_over_threshold"]))
d = p.get("dryer") or {}
mr = d.get("max_rank")
if mr is not None and not isinstance(mr, str) and float(mr) > 0.8:
    sys.exit(f"ub-mode-gate: FAIL: dryer rank {mr} > 0.8")
m = p.get("mutator") or {}
if not isinstance(m.get("survivors"), list):
    sys.exit("ub-mode-gate: FAIL: mutator.survivors должен быть массивом")
if m["survivors"]:
    sys.exit("ub-mode-gate: FAIL: выжили мутанты: " + ", ".join(m["survivors"]))
print(f"ub-mode-gate: evidence OK ({len(changed)} исходников)")
PY
[[ $? -eq 0 ]] || exit 1

grep -q '^## crapper' "$TOOLS" || fail "tools.txt: нет блока crapper"
grep -q '^## dryer' "$TOOLS" || fail "tools.txt: нет блока dryer"
grep -q '^## mutator' "$TOOLS" || fail "tools.txt: нет блока mutator"

# Go-блоки требуются если есть изменённые Go-файлы (diff относительно baseline).
EXISTING_GO=()
while IFS= read -r f; do
    [[ -n "$f" ]] && EXISTING_GO+=("$f")
done < <(git diff --name-only "$BASE_COMMIT" -- '*.go' 2>/dev/null     | grep -v '^tests/' | grep -v '^\.metrics/' | grep -v '^scripts/'     | while IFS= read -r g; do [[ -f "$g" ]] && printf '%s\n' "$g"; done || true)

if [[ ${#EXISTING_GO[@]} -gt 0 ]]; then
    grep -q '^## gofmt' "$TOOLS" || fail "tools.txt: нет блока gofmt (есть изменённые Go-файлы)"
    grep -q '^## go vet' "$TOOLS" || fail "tools.txt: нет блока go vet (есть изменённые Go-файлы)"
    grep -q '^## go test' "$TOOLS" || fail "tools.txt: нет блока go test (есть изменённые Go-файлы)"
    grep -qE '^## go tool cover|go coverage' "$TOOLS" || fail "tools.txt: нет блока go coverage (есть изменённые Go-файлы)"
    note "Go-файлы изменены: ${#EXISTING_GO[@]} шт. — требуются Go-блоки в tools.txt"
else
    note "Только bash-файлы изменены — Go-блоки не требуются"
fi

# bash-субституты: dryer/mutator bash не разбирают, дубли и мутации — отдельными скриптами.
note "bash duplicates…"
python3 scripts/bash-dups.py > .metrics/bash-dups.txt 2>&1 || {
    cat .metrics/bash-dups.txt >&2
    fail "есть дубликаты >= 0.8 (см. .metrics/bash-dups.txt)"
}
note "bash targeted mutants…"
bash scripts/bash-mutants.sh > .metrics/bash-mutants.txt 2>&1 || {
    cat .metrics/bash-mutants.txt >&2
    fail "есть выжившие мутанты (см. .metrics/bash-mutants.txt)"
}

note "полный tests/run.sh…"
if ! bash tests/run.sh 180 > .metrics/gate-tests.txt 2>&1; then
    tail -20 .metrics/gate-tests.txt >&2
    fail "tests/run.sh упал (см. .metrics/gate-tests.txt)"
fi
grep -q 'ВСЕ БАТЧИ: OK' .metrics/gate-tests.txt || fail "tests/run.sh без 'ВСЕ БАТЧИ: OK'"

note "покрытие tests/coverage.sh…"
bash tests/coverage.sh > .metrics/gate-coverage.txt 2>&1 || true
PCT="$(grep -oE 'COVERAGE ocvpn\.sh: [0-9]+/[0-9]+ = [0-9.]+%' .metrics/gate-coverage.txt | grep -oE '[0-9.]+%$' | tr -d '%' | tail -1)"
[[ -n "$PCT" ]] || { tail -20 .metrics/gate-coverage.txt >&2; fail "не удалось прочитать покрытие"; }
FAILS="$(grep -oE 'Тесты суммарно: PASS=[0-9]+ FAIL=[0-9]+' .metrics/gate-coverage.txt | grep -oE 'FAIL=[0-9]+' | cut -d= -f2 | tail -1)"
FAILS="${FAILS:-999}"
awk -v p="$PCT" -v b="$COV_BASE" 'BEGIN{exit !(p+0 >= b+0)}' \
    || fail "покрытие $PCT% ниже порога $COV_BASE%"
(( FAILS <= FAIL_BASE )) || fail "FAIL=$FAILS больше порога $FAIL_BASE"
note "coverage ${PCT}% (порог ${COV_BASE}%), FAIL=${FAILS} (порог ${FAIL_BASE})"

echo "ub-mode-gate: OK — можно завершать задачу"