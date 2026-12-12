#!/usr/bin/env bash
# Покрытие ocvpn.sh по строкам без bashcov/kcov (они виснут на этом тесте).
# Трассируем выполнение через PS4='...BASH_SOURCE:LINENO...' и считаем
# уникальные исполненные строки ocvpn.sh относительно исполняемых строк файла.
#
# Прогоняет ocvpn-coverage.sh + все tests/cov-*.sh под единым трейсом,
# суммирует PASS/FAIL и проверяет порог OCVPN_COV_MIN (по умолчанию 95).
set -uo pipefail
# Покрытие требует BASH_XTRACEFD (bash >= 4.1). На стоковом macOS bash 3.2 —
# трассировка в stderr теряется, покрытие получается заниженным.
if [[ "${BASH_VERSINFO[0]:-0}" -lt 4 ]] \
    || { [[ "${BASH_VERSINFO[0]}" -eq 4 && "${BASH_VERSINFO[1]:-0}" -lt 1 ]]; }; then
    echo "coverage.sh требует bash >= 4.1 (BASH_XTRACEFD)." >&2
    echo "macOS: brew install bash && PATH=\"/opt/homebrew/bin:\$PATH\" bash tests/coverage.sh" >&2
    exit 4
fi
HERE="$(cd "$(dirname "$0")" && pwd)"
REPO="$(cd "$HERE/.." && pwd)"
SRC="$REPO/ocvpn.sh"
TRACE="$(mktemp)"
LOG="$(mktemp)"
SHIM="$(mktemp)"
PYSCRIPT="$(mktemp)"
trap 'if [[ -n "${OCVPN_COV_KEEP:-}" ]]; then cp -f "$LOG" /tmp/ocvpn-cov-last.log 2>/dev/null || true; fi; rm -f "$TRACE" "$LOG" "$SHIM" "$PYSCRIPT"' EXIT

cat > "$SHIM" <<'SHIM_EOF'
if [[ -n "${OCVPN_TRACE_FILE:-}" ]]; then
    exec 19>>"$OCVPN_TRACE_FILE"
    export BASH_XTRACEFD=19
    PS4='+@${BASH_SOURCE}:${LINENO}@'
    export PS4
    set -x
fi
SHIM_EOF

TESTS=("$HERE/ocvpn-coverage.sh")
while IFS= read -r f; do
    [[ -n "$f" ]] && TESTS+=("$f")
done < <(ls -1 "$HERE"/cov-*.sh 2>/dev/null || true)

echo "Запуск тестов с трассировкой (BASH_ENV shim, fd 19)…"
TOTAL_RC=0
for t in "${TESTS[@]}"; do
    name="$(basename "$t")"
    {
        echo ""
        echo "########## $name ##########"
    } >>"$LOG"
    # bash < 4.1 (стоковый macOS) не умеет BASH_XTRACEFD — там `set -x` пишет
    # в stderr, поэтому stderr теста идёт в трейс (на bash 4+ xtrace уже в fd19).
    OCVPN_TRACE_FILE="$TRACE" BASH_ENV="$SHIM" OCVPN_SCRIPT="$SRC" \
        bash "$t" >>"$LOG" 2>>"$TRACE"
    rc=$?
    [[ $rc -ne 0 ]] && TOTAL_RC=1
    res="$(grep -E '^Итог: PASS=' "$LOG" | tail -1)"
    echo "  $name → rc=$rc, ${res:-нет Итога}"
done

SUM_PASS="$(grep -E '^Итог: PASS=' "$LOG" | sed -n 's/.*PASS=\([0-9]*\).*/\1/p' | awk '{s+=$1} END{print s+0}')"
SUM_FAIL="$(grep -E '^Итог: PASS=' "$LOG" | sed -n 's/.*FAIL=\([0-9]*\).*/\1/p' | awk '{s+=$1} END{print s+0}')"
echo "Тесты суммарно: PASS=${SUM_PASS:-0} FAIL=${SUM_FAIL:-0}"

# Python-скрипт пишем в файл: heredoc внутри "$(...)" не парсится bash 3.2
# (стоковый macOS), из-за чего весь coverage.sh падал с syntax error.
cat > "$PYSCRIPT" <<'PY'
import sys, re, os
src, trace = sys.argv[1], sys.argv[2]
real = os.path.realpath(src)
executed = set()
pat = re.compile(r'@([^:@]*):(\d+)@')
with open(trace, errors='replace') as f:
    for line in f:
        m = pat.search(line)
        if not m:
            continue
        fname, lno = m.group(1), int(m.group(2))
        if os.path.realpath(fname) == real:
            executed.add(lno)
coverable = set()
with open(src, errors='replace') as f:
    src_lines = f.read().splitlines()

STRUCT = {'fi', 'done', 'esac', 'else', 'then', 'do', ';;', '}', '{', 'elif', ';;&', ';&', '|', ')'}
FUNC_DEF = re.compile(r'^[A-Za-z_][A-Za-z0-9_]*\s*\(\)\s*\{?\s*(#.*)?$')
ARR_DEF = re.compile(r'^[A-Za-z_][A-Za-z0-9_]*=\(\s*$')
CASE_LABEL = re.compile(r"^[A-Za-z0-9_*?|./\[\]-]+\)\s*;{0,2}\s*$")

struct_re = re.compile(r'^(done|fi|esac|else|elif|\})\b')

def _quote_state(l, state):
    """Состояние кавычек в конце строки. state: None | "'" | '"'.
    Корректно игнорирует кавычки внутри кавычек другого типа."""
    i = 0
    n = len(l)
    while i < n:
        c = l[i]
        if state is None:
            if c == '\\':
                i += 2
                continue
            if c == "'":
                state = "'"
            elif c == '"':
                state = '"'
        elif state == '"':
            if c == '\\':
                i += 2
                continue
            if c == '"':
                state = None
        else:  # "'"
            if c == "'":
                state = None
        i += 1
    return state

heredoc = None
qstate = None
in_array = False
in_cont = False
for i, l in enumerate(src_lines, 1):
    if heredoc is not None:
        # тело heredoc — данные, bash их не трассирует.
        if l.strip() == heredoc or l == heredoc:
            heredoc = None
        continue
    if qstate is not None:
        # продолжение многострочной строки (данные, не отдельная команда).
        qstate = _quote_state(l, qstate)
        continue
    if in_array:
        # элементы массива — литералы, не исполняемые строки.
        if re.match(r'^\)\s*;?\s*$', l.strip()):
            in_array = False
        continue
    if in_cont:
        # продолжение команды (перенос через \) — одна команда.
        # Кавычки на такой строке всё равно открывают строку: например,
        # `| python3 -c "` после переноса, дальше многострочный скрипт.
        if not l.rstrip().endswith('\\'):
            in_cont = False
        qstate = _quote_state(l, None)
        continue
    s = l.strip()
    if s.startswith('#'):
        # комментарий не влияет на состояние кавычек/heredoc
        continue
    if ARR_DEF.match(s):
        in_array = True
        continue
    if s and not s.startswith('#') and s not in STRUCT \
            and not struct_re.match(s) and not re.match(r'^;;(\s*#.*)?$', s) \
            and not CASE_LABEL.match(s) and not FUNC_DEF.match(s):
        coverable.add(i)
    # начало heredoc: <<WORD, <<-WORD, <<'WORD', <<"WORD"
    m = re.findall(r"<<-?\s*(['\"]?)([A-Za-z_][A-Za-z0-9_]*)\1", l)
    if m:
        heredoc = m[-1][1]
        continue
    qstate = _quote_state(l, None)
    if qstate is None and l.rstrip().endswith('\\'):
        in_cont = True
hit = len(executed & coverable)
tot = len(coverable)
pct = 100.0 * hit / tot if tot else 0.0
print(f"COVERAGE ocvpn.sh: {hit}/{tot} = {pct:.1f}%")
missing = sorted(coverable - executed)
print(f"Непокрытых исполняемых строк: {len(missing)}")
if os.environ.get("OCVPN_COV_LIST"):
    groups = []
    for n in missing:
        if groups and n == groups[-1][-1] + 1:
            groups[-1].append(n)
        else:
            groups.append([n])
    for g in groups:
        a, b = g[0], g[-1]
        print(f"--- {a}-{b} ---")
        for n in range(a, b + 1):
            if n <= len(src_lines):
                print(f"{n}: {src_lines[n-1]}")
PY
COV_OUT="$(python3 "$PYSCRIPT" "$SRC" "$TRACE")"
printf '%s\n' "$COV_OUT"

PCT="$(printf '%s\n' "$COV_OUT" | sed -n 's/.* = \([0-9.]*\)%.*/\1/p' | tail -1)"
COV_MIN="${OCVPN_COV_MIN:-95}"
echo "Порог покрытия: ${COV_MIN}% (факт ${PCT:-0}%)"
if awk "BEGIN{exit !(( ${PCT:-0} ) < ( ${COV_MIN} ))}"; then
    echo "ПОРОГ ПОКРЫТИЯ НЕ ПРОЙДЕН: ${PCT:-0}% < ${COV_MIN}%"
    exit 3
fi

# --- Go coverage (если есть go.mod) ---
GO_COV_RC=0
if [[ -f "$REPO/go.mod" ]]; then
    if ! command -v go >/dev/null 2>&1; then
        if [[ -d "$REPO/cmd" ]]; then
            echo "GO COVERAGE: FAIL — go не найден, но cmd/ существует (fail-closed)" >&2
            exit 3
        fi
    else
        GO_COVERPROFILE="${GO_COVERPROFILE:-$REPO/.metrics/go-cover.out}"
        mkdir -p "$(dirname "$GO_COVERPROFILE")"
        echo "Go coverage: запуск go test -race -coverpkg=./... -coverprofile..."
        if ! (cd "$REPO" && go test ./... -race -count=1 -coverpkg=./... -coverprofile="$GO_COVERPROFILE" >"$REPO/.metrics/go-test-coverage.log" 2>&1); then
            echo "GO COVERAGE: go test провалился" >&2
            tail -20 "$REPO/.metrics/go-test-coverage.log" >&2 || true
            exit 3
        fi
        if [[ ! -f "$GO_COVERPROFILE" ]]; then
            echo "GO COVERAGE: нет $GO_COVERPROFILE" >&2
            exit 3
        fi
        GO_COV_REPORT="$(cd "$REPO" && go tool cover -func="$GO_COVERPROFILE")"
        printf '%s\n' "$GO_COV_REPORT" > "$REPO/.metrics/go-coverage.txt"
        # Считаем N/M из профиля и проверяем пороги по пакетам.
        GO_COV_SUMMARY="$(python3 - "$GO_COVERPROFILE" <<'PYGO'
import sys, os
profile = sys.argv[1]
# Собираем покрытие по пакету из профиля.
# Формат: mode line, затем file:start.col,end.col numStmt count
# При -coverpkg=./... один и тот же блок повторяется для каждого пакета тестов,
# поэтому дедуплицируем по (file,pos,numStmt) и берём max(count).
blocks = {}
with open(profile) as f:
    for line in f:
        line=line.strip()
        if not line or line.startswith('mode:'):
            continue
        # e.g. github.com/OTumanov/ocvpn/internal/xray/manager.go:40.32,42.2 1 1
        try:
            left, rest = line.rsplit(':', 1)
            parts = rest.split()
            if len(parts) < 3:
                continue
            pos = parts[0]
            numStmt = int(parts[1])
            count = int(parts[2])
        except Exception:
            continue
        key = (left, pos, numStmt)
        prev = blocks.get(key)
        if prev is None or count > prev:
            blocks[key] = count

pkg_stmts = {}
pkg_hit = {}
for (left, _pos, numStmt), count in blocks.items():
    # package dir relative to module: internal/xray или cmd/ocvpn-probe
    pkg = None
    for marker in ('/internal/', '/cmd/'):
        idx = left.find(marker)
        if idx != -1:
            rest_path = left[idx+1:]  # internal/xray/manager.go
            segs = rest_path.split('/')
            if len(segs) >= 2:
                pkg = '/'.join(segs[:2])  # internal/xray
            else:
                pkg = rest_path
            break
    if pkg is None:
        pkg = os.path.dirname(left).split('/')[-1]
    pkg_stmts[pkg] = pkg_stmts.get(pkg, 0) + numStmt
    pkg_hit[pkg] = pkg_hit.get(pkg, 0) + (numStmt if count > 0 else 0)

critical = {
    'internal/ports',
    'internal/xray',
    'internal/orchestrator',
    'internal/output',
    'internal/cache',
    'internal/probe',
}
total_stmts = 0
total_hit = 0
failures = []
for pkg in sorted(pkg_stmts):
    stmts = pkg_stmts[pkg]
    hit = pkg_hit.get(pkg, 0)
    total_stmts += stmts
    total_hit += hit
    pct = (100.0 * hit / stmts) if stmts else 100.0
    threshold = 100.0 if pkg in critical else 90.0
    status = 'OK' if pct + 1e-9 >= threshold else 'FAIL'
    print(f'GO_PKG {pkg}: {hit}/{stmts} = {pct:.1f}% (threshold {threshold:.0f}%) {status}')
    if status != 'OK':
        failures.append(f'{pkg}={pct:.1f}%<{threshold:.0f}%')

total_pct = (100.0 * total_hit / total_stmts) if total_stmts else 100.0
print(f'COVERAGE go: {total_hit}/{total_stmts} = {total_pct:.1f}%')
if failures:
    print('GO_COVERAGE_FAIL ' + '; '.join(failures))
    sys.exit(2)
sys.exit(0)
PYGO
)"
        GO_COV_RC=$?
        printf '%s\n' "$GO_COV_SUMMARY"
        if [[ $GO_COV_RC -ne 0 ]]; then
            echo "ПОРОГ GO ПОКРЫТИЯ НЕ ПРОЙДЕН" >&2
            exit 3
        fi
    fi
fi

exit $TOTAL_RC
