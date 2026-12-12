#!/usr/bin/env bash
# ub-mode: зафиксировать фактический запуск crapper/dryer/mutator по изменённым
# исходникам (.sh и .go). Go-инструменты (gofmt/vet/test/cover) тоже фиксируются.
set -uo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT" || exit 1
OUT="${1:-.metrics/tools.txt}"
mkdir -p .metrics

# Список изменённых файлов: bash + Go, без тестов, .metrics, scripts
FILES=()
while IFS= read -r f; do
    [[ -n "$f" ]] && FILES+=("$f")
done < <(git diff --name-only "${UB_BASELINE_COMMIT:-7173678}" -- '*.sh' '*.go' 2>/dev/null | grep -v '^tests/' | grep -v '^\.metrics/' | grep -v '^scripts/' || true)
[[ ${#FILES[@]} -gt 0 ]] || FILES=(ocvpn.sh)

SH_FILES=()
GO_FILES=()
for f in "${FILES[@]}"; do
    case "$f" in
        *.go) GO_FILES+=("$f") ;;
        *.sh) SH_FILES+=("$f") ;;
    esac
done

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
    if [[ ${#SH_FILES[@]} -gt 0 ]]; then
        echo "\$ bash -n ${SH_FILES[*]}"
        bash -n "${SH_FILES[@]}" 2>&1 && echo "bash -n OK"
    else
        echo "\$ bash -n (no bash files changed)"
        echo "bash -n: skip (no changed bash files)"
    fi
    echo
    echo "## gofmt"
    if [[ ${#GO_FILES[@]} -gt 0 ]]; then
        echo "\$ gofmt -l ${GO_FILES[*]}"
        FMT_OUT="$(gofmt -l "${GO_FILES[@]}" 2>&1)"
        if [[ -n "$FMT_OUT" ]]; then
            printf '%s\n' "$FMT_OUT"
            echo "gofmt: FAIL (files need formatting)"
            echo "ub-mode tools: gofmt failed" >&2
            exit 1
        fi
        echo "gofmt: clean"
    else
        echo "\$ gofmt -l (no Go files changed)"
        echo "gofmt: no Go files to check"
    fi
    echo
    echo "## go vet"
    if [[ ${#GO_FILES[@]} -gt 0 || -f go.mod ]]; then
        echo "\$ go vet ./..."
        go vet ./... 2>&1 && echo "go vet: OK"
    else
        echo "\$ go vet ./... (skip: no go module)"
        echo "go vet: skip"
    fi
    echo
    echo "## go test -race -coverprofile"
    if [[ ${#GO_FILES[@]} -gt 0 || -f go.mod ]]; then
        echo "\$ go test ./... -race -count=1 -coverpkg=./... -coverprofile=.metrics/go-cover.out"
        go test ./... -race -count=1 -coverpkg=./... -coverprofile=.metrics/go-cover.out 2>&1 && echo "go test: PASS"
    else
        echo "\$ go test (skip: no go module)"
        echo "go test: skip"
    fi
    echo
    echo "## go tool cover -func"
    if [[ -f .metrics/go-cover.out ]]; then
        echo "\$ go tool cover -func=.metrics/go-cover.out"
        go tool cover -func=.metrics/go-cover.out 2>&1 || true
    else
        echo "\$ go tool cover -func (skip: no coverprofile)"
        echo "go coverage: no coverprofile"
    fi
} > "$OUT"
echo "ub-mode tools → $OUT"