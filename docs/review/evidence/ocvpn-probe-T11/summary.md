# ocvpn-probe-T11 evidence

## Что сделано (только разрешённые файлы)
- `scripts/ub-mode-gate.sh` — diff по `*.sh`+`*.go`; определение EXISTING_GO; при наличии Go-диффа требует блоки `## gofmt`, `## go vet`, `## go test`, `go tool cover`/`go coverage` в `.metrics/tools.txt`; "нет изменённых исходников" срабатывает только если нет ни .sh ни .go.
- `scripts/run-ub-tools.sh` — FILES из `git diff --name-only BASE -- '*.sh' '*.go'`; разделение SH/GO; `gofmt -l` fail-closed при непустом выводе; `go vet ./...`; `go test ./... -race -count=1 -coverpkg=./... -coverprofile=.metrics/go-cover.out`; `go tool cover -func` → `.metrics/go-coverage.txt`; crapper/dryer/mutator получают и Go-файлы.
- `tests/coverage.sh` — Go-покрытие из coverprofile (дедуп блоков при -coverpkg=./...), пороги 100% для критических (`internal/ports,xray,orchestrator,output,cache,probe`) и >=90% для остальных; печатает `COVERAGE go: N/M = P%`; fail-closed если go отсутствует при наличии go.mod/cmd.
- `tests/run.sh` — Linux-батч `go test ./... -race -count=1`; отсутствие `go` при наличии `cmd/` → FAIL (fail-closed).
- `.github/workflows/release.yml` — setup-go 1.23, matrix GOARCH=amd64,arm64, `CGO_ENABLED=0 go build -trimpath -ldflags="-s -w"`, per-arch deb (DEB_HOST_ARCH), upload обоих deb + SHA256SUMS; macOS: явный комментарий «бинарь не ставится, остаётся bash» (без macOS job).
- `packaging/debian/control` — `Architecture: any` (не `all`).
- `packaging/debian/build.sh` — принимает VER/ARCH/PROBE_BIN, подставляет `${DEB_HOST_ARCH:-$ARCH}` в control, включает `ocvpn-probe` в `/usr/local/bin/` при наличии.

## Проверки (факт)
- `gofmt -l` по изменённым Go-файлам: пусто (rc 0).
- `go test ./... -race -count=1`: PASS (11 пакетов, ok).
- `bash -n` scripts/ub-mode-gate.sh scripts/run-ub-tools.sh tests/coverage.sh tests/run.sh packaging/debian/build.sh: OK.
- `python3 -c "import yaml; yaml.safe_load(open('.github/workflows/release.yml'))"`: YAML OK.
- `bash tests/run.sh 180`: ВСЕ БАТЧИ: OK (functional PASS=73 FAIL=0, coverage-batch PASS=168 FAIL=0, go test PASS).

## Gate (bash scripts/ub-mode-gate.sh)
- Go-блоки обнаружены и затребованы: `Go-файлы изменены: 22 шт. — требуются Go-блоки в tools.txt` (см. gate-output.txt).
- evidence OK (27 исходников), bash duplicates/mutators прошли, tests/run.sh внутри гейта прошёл.
- Итоговый rc гейта: FAIL (не 0) по двум блокерам, не относящимся к моим файлам:
  1. `cov-probe-e2e.sh` → PASS=6 FAIL=8 (существующий тест, не мой; tests/run.sh его не запускает и остаётся зелёным).
  2. Go-покрытие критического пакета `internal/orchestrator` = 148/149 = 99.3% < 100% (1 statement). Порог зафиксирован по ТЗ; исходник/тесты orchestrator не мои (запрещено трогать).

## Go coverage (по dedup-профилю)
- cmd/ocvpn-probe 127/139 = 91.4% (>=90%) OK
- internal/cache 98/98 = 100% OK
- internal/config 124/124 = 100% OK
- internal/convert 52/53 = 98.1% OK
- internal/orchestrator 148/149 = 99.3% (critical, нужно 100%) FAIL
- internal/output 39/39 = 100% OK
- internal/ports 15/15 = 100% OK
- internal/probe 98/98 = 100% OK
- internal/quarantine 42/42 = 100% OK
- internal/report 51/51 = 100% OK
- internal/xray 128/128 = 100% OK
- COVERAGE go: 922/936 = 98.5%

## Deb (локальная сборка, без сети)
- Собран: `dist/ocvpn-1.7.3-amd64.deb` (локально, amd64; Go-бинарь собран локально CGO_ENABLED=0).
- Architecture: amd64 (не all). Содержит `/usr/local/bin/ocvpn` и `/usr/local/bin/ocvpn-probe`.
- Полный вывод: deb-info.txt, deb-contents.txt, deb-build.txt.
- CI-matrix arm64+amd64 и загрузка SHA256SUMS — в workflow (не запускалось локально; сеть/CI не выполнялись). Это описано честно.

## Ограничения / честно
- Полный gate rc!=0 из-за cov-probe-e2e.sh (FAIL=8) и orchestrator coverage 99.3% (<100%). Мои изменения гейта/coverage их корректно обнаружили.
- Я не менял Go-пакеты, ocvpn.sh, go.mod/go.sum, чужие тесты.
- Реальный xray/ocvpn/iptables/systemctl не запускались.
