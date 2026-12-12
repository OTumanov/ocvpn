# S5b evidence: хук ocvpn.sh передаёт probe нужные флаги

Дата: 2026-12-12. Рабочая директория: /home/it-2/ocvpn-probe (ветка feat/ocvpn-probe, дерево НЕ коммитилось и содержит правки параллельной задачи S4 — см. «Оговорки»).
Сервис/iptables/xray/сеть не трогались; probe-проверки Go бинаря шли через stub `--xray /bin/false` на 127.0.0.1.

## Цель

Хук `build_balanced_nodes` в `ocvpn.sh` вызывает `ocvpn-probe` без `--jobs`, `--timeout`, `--quarantine`, `--blocked`.
Нужно добавить (решение владельца: jobs=12):

- `--jobs "${OCVPN_PROBE_JOBS:-12}"`
- `--timeout "${OCVPN_PROBE_TIMEOUT:-4s}"`
- `--quarantine "${OCVPN_STATE_DIR:-$HOME/.local/share/ocvpn}/quarantine.tsv"` (Go читает, не пишет; файла может не быть)
- `--blocked "${OCVPN_BLOCKED_COUNTRIES:-RU,BY}"`

Без дублирования флагов, без изменений rc 0/3/1/2.

## Изменения (2 файла)

1. `ocvpn.sh` — в вызов `"$_probe_bin" ...` (build_balanced_nodes) добавлен один фрагмент:
   `--jobs "${OCVPN_PROBE_JOBS:-12}" --timeout "${OCVPN_PROBE_TIMEOUT:-4s}" --quarantine "${OCVPN_STATE_DIR:-$HOME/.local/share/ocvpn}/quarantine.tsv" --blocked "${OCVPN_BLOCKED_COUNTRIES:-RU,BY}"`
   Других изменений в ocvpn.sh нет (diff = 1 строка).
2. `tests/cov-probe-integration.sh` — добавлена проверка аргументов stub-бинаря:
   helper `argval()` (значение, следующее за флагом в построчном argv-дампе) + секция
   «флаги probe» с 10 проверками: дефолты (12 / 4s / $OCVPN_STATE_DIR/quarantine.tsv / RU,BY)
   и override (OCVPN_PROBE_JOBS=20, OCVPN_PROBE_TIMEOUT=7s, OCVPN_STATE_DIR=<custom>, OCVPN_BLOCKED_COUNTRIES=RU).

Go-пакеты НЕ трогались. Существующие rc-ветки (0/3 — успех, 1/2 — откат на bash-путь) не менялись.

## RED (до правки ocvpn.sh; тест уже добавлен)

```
$ OCVPN_SCRIPT=$PWD/ocvpn.sh bash tests/cov-probe-integration.sh   # rc=1
FAIL: flags: --jobs 12 по умолчанию (want=[12] got=[])
FAIL: flags: --timeout 4s по умолчанию (want=[4s] got=[])
FAIL: flags: --quarantine по умолчанию = $OCVPN_STATE_DIR/quarantine.tsv (want=[.../state/quarantine.tsv] got=[])
FAIL: flags: --blocked RU,BY по умолчанию (want=[RU,BY] got=[])
FAIL: flags(override): --jobs 20 (want=[20] got=[])
FAIL: flags(override): --timeout 7s (want=[7s] got=[])
FAIL: flags(override): --quarantine custom OCVPN_STATE_DIR (want=[.../custom-state/quarantine.tsv] got=[])
FAIL: flags(override): --blocked RU (want=[RU] got=[])
Итог: PASS=52 FAIL=8
```
Все 8 падений — «флаг отсутствует», ровно ожидаемая причина. См. RED.txt.

## GREEN (после правки)

```
$ bash -n ocvpn.sh   # OK
$ OCVPN_SCRIPT=$PWD/ocvpn.sh bash tests/cov-probe-integration.sh   # rc=0
Итог: PASS=60 FAIL=0
```
Базлайн до правок: PASS=50 FAIL=0 → +10 новых проверок, все зелёные. См. GREEN.txt, baseline-integration.txt.

## Мутант (pointwise, один)

Мутация: из строки вызова удалено `--jobs "${OCVPN_PROBE_JOBS:-12}"` (sed), остальное без изменений.
```
$ OCVPN_SCRIPT=$PWD/ocvpn.sh bash tests/cov-probe-integration.sh   # rc=1
FAIL: flags: --jobs 12 по умолчанию (want=[12] got=[])
FAIL: flags(override): --jobs 20 (want=[20] got=[])
Итог: PASS=58 FAIL=2
```
Мутант убит (2 теста). Файл восстановлен из бэкапа, `cmp` identical, повторный прогон: PASS=60 FAIL=0, `bash -n` OK. См. mutation.txt.

## Отсутствующий quarantine.tsv — проверка на реальном бинаре

`go build -o /tmp/opencode/s5b/ocvpn-probe ./cmd/ocvpn-probe` → BUILD_OK.
```
$ /tmp/opencode/s5b/ocvpn-probe --subs /tmp/opencode/s5b/subs.txt --out .../nodes.json --n 3 \
    --jobs 12 --timeout 1s --quarantine /tmp/opencode/s5b/quarantine-nonexistent.tsv \
    --blocked RU,BY --xray /bin/false --report .../report.json
rc=1   # 0 валидных нод при stub-xray /bin/false
```
Файла нет, программа завершилась штатно, сообщений про отсутствующий quarantine.tsv нет, rc=1 (не 2 — это не ошибка конфигурации/флагов). Флаг до парсера доходит: `--jobs bogus` → rc=2, `ocvpn-probe: флаги: invalid value "bogus" for flag -jobs`.
Дополнительно: `internal/quarantine` уже покрыт юнит-тестом `TestLoadMissingFile` (отсутствующий файл — не ошибка, пустой карантин; quarantine.go: Load возвращает nil,nil при fs.ErrNotExist). В текущем дереве `QuarantinePath` пока только парсится (проводка в оркестратор — отдельная задача волны S5), т.е. отсутствующий файл тем более не может «уронить» запуск.

## Регрессия bash-сьюта

```
$ bash ocvpn-tests.sh   # после правки, rc=0
Итог: PASS=73 FAIL=0     # baseline (до правки): PASS=73 FAIL=0 — новых падений нет
```
См. ocvpn-tests.txt, baseline-ocvpn-tests.txt. `grep -c FAIL` = 1 — это сама строка «Итог … FAIL=0».

## Оговорки честно

- Дерево содержит незакоммиченные правки параллельной задачи S4 (internal/cache/*, cmd/ocvpn-probe/main.go), их автор — не я; первую попытку `go build` я делал внутри чужого mid-edit интервала и получил ошибку компиляции в main.go:80 — не моя регрессия; после завершения чужой правки сборка прошла. Go-файлы я не правил.
- `dist/ocvpn-probe-linux-amd64` не использовался; бинарь собран в /tmp/opencode/s5b/.
- Покрытие: гейт по задаче = bash-критерии выше (bash-хук + интеграционный тест); Go-код не менялся, поэтому Go-coverage/mutation по пакетам не гонялись (критерии задачи их не требуют; полный go-прогон чужой S4-волны могли бы дать ложный сигнал).
- PLANBOARD/status.json не трогал: задача приёмки не моя.

PLANBOARD: обнови S5b -> GREEN, ждёт независимое ревью
LOG: "S5b: хук ocvpn.sh передаёт probe --jobs 12 / --timeout 4s / --quarantine $OCVPN_STATE_DIR/quarantine.tsv / --blocked RU,BY (override через env); RED 8 FAIL -> GREEN PASS=60 FAIL=0 (было 50); мутант --jobs убит (FAIL=2); ocvpn-tests.sh PASS=73 FAIL=0 без регрессий; бинарь переживает отсутствие quarantine.tsv (rc=1, не 2)"
SKILLS: ub-mode d6a1bc32ee3f 2026-12-10 13:51:05 (sha256 SKILL.md; scripts/skill-stamp.sh в репо отсутствует)
SLOTS: 1 субагент (Inkling 2 Small / nvidia), задача S5b одной волны; файлы: ocvpn.sh (1 строка), tests/cov-probe-integration.sh, docs/review/evidence/S5b/*
