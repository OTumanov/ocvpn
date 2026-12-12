# План: `ocvpn-probe` — отдельный Go-бинарь для отбора нод (ревизия 2)

Дата: 2026-12-11. Ревизия 2 — после разведки r1/r2 (отчёты
`docs/review/recon-ocvpn-probe-a.md`, `-b.md`) и требований ub-mode.
Реализация НЕ начата: этот файл — план, который принимается до кода.

Факты дерева на момент ревизии: `ocvpn.sh` 3874 строки, 144 функции, mtime 13:53;
незакоммиченный WIP `M ocvpn.sh` (+271), `M tests/cov-pool.sh` (+56), `M tests/cov-keys.sh`;
HEAD `d805f1d` = release v1.7.3. **WIP не является базой** — сначала T0 (ниже).

## 0. Что исправлено относительно ревизии 1

| Было в rev1 | Стало в rev2 |
|---|---|
| `prepare_validate_pool` как заменяемая функция | Функции нет. Заменяется `node_probe_ok` + `probe_worker` + `probe_pool_parallel` (WIP, `ocvpn.sh:847-884`) |
| `ocvpn.sh:819-945`, `1036-1084` и др. ссылки | Ссылки пересчитаны на фактические: `build_balanced_nodes` 904–1031, `_bb_revalidate_bg` 889–902, `try_key` 2364, `quarantine_add` 2140–2150, `quarantine_blocked` 2152–2162 |
| Тёплый старт отдаёт «nodes из кэша» | **P0-1:** кэш содержит `{uri,host,port,ts}`, а `nodes.json` требует outbound'ы. Тёплый путь обязан отдавать полные outbound'ы (`tag`,`protocol`,`settings`,`streamSettings`) — хранить их в кэше или перегенерировать из `uri` |
| §4.1 «rc=2 игнорируется» | **P0-2:** WIP игнорирует все rc≠0; карантин RU/BY из HEAD удалён. Возвращаем (rc, exit_ip, country) из воркера, bash пишет `quarantine_add` |
| exit codes 0/1/2/3 «как в bash» | В bash их нет (только 0/1). Контракт задаём явно ниже и правим bash-мост под него |
| `cache_save_from_out` | Функции нет. Кэш пишет сам Go (tmp+rename), bash кэш не дублирует |
| `OCVPN_NVIDIA_PROBE_URL` | В продукте нет. Не вводим в rev2 (отдельная фича, если понадобится) |
| «коллизия портов при >900» | Коллизия начинается при рассинхроне ~100 кандидатов; каждый остаток делят все 8 воркеров. Порт = base + atomic counter, без modulo, bind-retry |
| «ранняя остановка» в WIP | Stop-файл никто не создаёт — механизм мёртв. В Go: context cancel + kill pgid |
| «warm ≤2 с на текущем кэше» | Кэш в per-run `mktemp -d` (`ocvpn.sh:1679`, `:3840`) — не переживает запуск. Нужен стабильный путь (решение Q1) |

## 1. Цель и границы

**Цель:** сборка пула 5 нод ≤20 с (медиана на живом стенде), тёплый старт ≤2 с до
`nodes.json`, без ложных «живых» нод и без сирот xray.

**Go заменяет только пробу:** `node_probe_ok`, `probe_worker`, `probe_pool_parallel`
(в HEAD их нет — WIP; после T0 фиксируем контракт).

**Остаётся в bash:** `candidate_pool`, `download_subscription`, `ru_filter`,
`SUBS_EXTRA_URL`, `merge_dynamic_subs`, `uri_to_xray` (450 строк конвертеров),
`emit_balanced_config`, запись карантина (`quarantine_add`), ротация/вотчдог,
откат на одиночный ключ.

**Вход Go:** файл кандидатов (по одному URI на строку, результат `candidate_pool`).
**Выход Go:** `nodes.json` (массив outbound'ов), `report.json` (по каждому кандидату),
NDJSON-кэш (формат §2.3).

## 2. Контракт CLI

```
ocvpn-probe
  --subs FILE            # кандидаты, обязательный
  --out FILE             # nodes.json, обязательный
  --report FILE          # report.json, опционально
  --n 5                  # 3..7 (баланс: balance_pool_size, ocvpn.sh:798-806)
  --prefix node-         # tag = prefix + порядковый номер (порядок = порядок принятия)
  --jobs 8               # OCVPN_PROBE_JOBS
  --timeout 4s           # общий контекст пробы (connect+read)
  --startup 400ms        # ожидание готовности SOCKS (dial-retry, не sleep)
  --probe-url URL        # OCVPN_BALANCE_PROBE_URL (дефолт https://api.opencode.ai)
  --blocked RU,BY        # BLOCKED_COUNTRIES
  --xray PATH            # XRAY_BIN
  --tmpdir DIR           # TMPDIR
  --cache FILE           # дефолт: $OCVPN_STATE_DIR/balance_cache.ndjson (Q1)
  --cache-ttl 1800       # секунды (совместимо с OCVPN_CACHE_TTL)
  --quarantine FILE      # TSV, только чтение
  --validate             # OCVPN_BALANCE_VALIDATE=1
```

Env-дубли обязательны: `OCVPN_PROBE_JOBS`, `OCVPN_PROBE_TIMEOUT`, `OCVPN_PROBE_SLEEP`,
`OCVPN_BALANCE_PROBE_URL`, `OCVPN_BLOCKED_COUNTRIES`, `XRAY_BIN`, `TMPDIR`,
`OCVPN_STATE_DIR`, `OCVPN_CACHE_TTL`, `OCVPN_BALANCE_VALIDATE`.

### 2.1 Exit codes (контракт)

- `0` — ≥ n валидных, `nodes.json` записан атомарно.
- `1` — 0 валидных; `nodes.json` = `[]` (пишется всегда, чтобы bash не читал старый файл).
- `2` — ошибка запуска: нет xray/входа/битые аргументы. Bash откатывается на старый путь.
- `3` — частичный успех: 1..n−1 валидных, `nodes.json` записан. **Bash принимает его как
  успех с warn и НЕ перезапускает bash-probe** (иначе двойная работа).

### 2.2 nodes.json

Массив полных outbound'ов в порядке принятия:
`{ "tag": "node-1", "protocol": "...", "settings": {...}, "streamSettings": {...} }`.
Тёплый старт обязан отдавать тот же контракт. Тест проверяет `protocol`/`tag`/`settings`,
а не только `len()`.

### 2.3 Кэш (Q1)

NDJSON, запись на строку: `{"uri","host","port","ts","outbound","v"}`.
- `outbound` — готовый outbound (тёплый старт не конвертирует);
- `v` — версия схемы/формата xray; запись с чужой `v` игнорируется (иначе после апгрейда
  xray получаем тихо битые outbound'ы);
- путь по умолчанию — `${OCVPN_STATE_DIR:-$HOME/.local/share/ocvpn}/balance_cache.ndjson`;
  старый `$TMPDIR/balance_cache.ndjson` читается один раз как fallback и мигрирует;
- возраст — по `ts` записи, не по mtime файла;
- запись атомарная: tmp + `rename`; читатель не видит частичный файл;
- **права 0600 (`umask 077`)**: в кэше полные URI с ключами; тест проверяет `stat -c %a`;
- `OCVPN_CACHE=0` отключает чтение и запись.

### 2.4 Карантин

TSV: `host\tport\texit_ip\texp\treason` (5 полей). Go **только читает**.
Отбор выкидывает пары `host:port` (exit_ip в validate-пути недоступен — см. P2-2).
Go возвращает в `report.json` для каждого кандидата `reason` и `exit_ip`/`country`;
bash сам вызывает `quarantine_add` по `blocked_country` (регрессия P0-2 не повторяется).

## 3. Алгоритм

1. Прочитать кандидатов, отфильтровать пустые, дедуп по `host:port`
   (нормализация IPv6 через bracketed-хост), выкинуть карантинные.
   Лимит `max(n*2, 10)` — сохраняем, но при `0` валидных и непустом входе одна
   повторная волна по остатку (иначе живые ноды за окном теряются, P2-3).
2. Воркер на кандидата (пул `jobs`):
   - конвертация URI → per-node конфиг **через bash-конвертер**:
     `bash -c 'source ocvpn.sh; uri_to_xray "$1" "$2"'` (режима `--emit-node-config`
     нет; отдельная задача на режим — вне scope);
   - `xray run -c config.json` в своей process group (`Setpgid`), kill группы при
     выходе/отмене; `Wait()` обязателен (без зомби);
   - готовность SOCKS — dial-retry до `startup` (макс. 2 с), не `sleep`;
   - probe: HTTP через SOCKS5 с единым контекстом `timeout` (connect+read ≤ timeout);
   - классификация: `ok` (2xx/3xx), `blocked_country` (403/451 или страна в списке),
     `dead` (000/timeout), `convert_error`, `quarantined`;
   - `geo_lookup` — только для `ok`/`blocked_country`, таймаут ≤ timeout (не 8 с);
     результат в `report.json`; в validate-пути geo не влияет на приём, кроме карантина
     по стране (P1-3);
   - латентность (ms) в отчёт.
3. Порты: `port = base + atomic.AddInt32`, без modulo; при bind-ошибке — следующий порт
   (retry), предварительная проверка «свободен» запрещена (TOCTOU).
4. Останов: набрали `n` — cancel контекста остальных воркеров, убить их xray-группы,
   дождаться `Wait`, удалить tmp-каталоги. n валидных — только реальный успех пробы.
5. Атомарная запись `nodes.json` и `report.json` (tmp+rename), кэш — так же.
6. Тёплый старт (`--validate`): кэш свежий (< ttl), содержит ≥ n валидных outbound'ов
   с текущей `v` → сразу `nodes.json` (exit 0). Ревалидацию запускает bash фоном
   (`_bb_revalidate_bg`-аналог, §5), внутри Go ревалидации нет.

## 4. Дефекты, которые Go обязан закрыть тестами

1. **P0-1 тёплый старт** — кэш→outbound'ы, тест проверяет `protocol/tag/settings`.
2. **P0-2 карантин** — `blocked_country` из report → `quarantine_add` в bash; тест на
   rc-классификацию и вызов quarantine (stub).
3. **Stop-флаг** — ранняя остановка реально работает: после n успехов новые пробы не
   стартуют, уже запущенные убиты; тест: при 10 кандидатах и n=2 число probe-запросов ≤
   jobs+2.
4. **Порты** — уникальны для одновременно живущих проб; тест с принудительным skew
   (один воркер спит), 20 кандидатов, все bind успешны.
5. **Атомарность** — читатель не видит частичный JSON; тест: параллельное чтение
   `nodes.json` во время записи.
6. **451/000** — 451/403 не считается живой нодой; тест-стаб на 451 → `blocked_country`.
7. **geo на мёртвых** — geo не вызывается для `dead`; тест на счётчик запросов.
8. **maxattempts** — тест: 10 мёртвых + живая за окном → волна 2 находит живую.
9. **IPv6 в vmess** — `host:port` не режется по последнему двоеточию; тест.
10. **JSON-экранирование URI** — URI с `\` не ломает кэш; тест.
11. **Сироты** — после прогона нет `xray` с `probe_`, нет `$TMPDIR/probe_*`; тест.
12. **Права кэша** — файл 0600 (в нём полные URI); тест на `stat -c %a`.

## 5. Интеграция с bash

1. Новый env `OCVPN_PROBE_BIN`; **авто-детект** `/usr/local/bin/ocvpn-probe`, если
   переменная не задана; явное `OCVPN_PROBE_BIN=""` — выключить (Q3).
2. В `build_balanced_nodes` перед циклом:

```bash
if [[ -n "${OCVPN_PROBE_BIN:-}" && -x "$OCVPN_PROBE_BIN" ]]; then
    candidate_pool "$subs_file" > "$work/cands.txt"
    "$OCVPN_PROBE_BIN" --subs "$work/cands.txt" --out "$out" \
        --n "$n" --prefix "$prefix" --report "$work/report.json"
    rc=$?
    case "$rc" in
        0) bg_revalidate_if_needed; return 0 ;;
        3) warn "ocvpn-probe: частичный пул ($rc)"; bg_revalidate_if_needed; return 0 ;;
        *) warn "ocvpn-probe: rc=$rc — откат на bash-путь" ;;
    esac
fi
```

3. `cache_save_from_out` не нужен: кэш пишет Go. Bash-мёртвый код не добавляем.
4. После успешного Go-пути bash запускает фоновую ревалидацию тем же Go
   (`--validate --cache-ttl 0` или отдельный флаг) — иначе кэш не обновляется никогда
   (P17). Ревалидация не должна конкурировать за порты с основным ходом (после старта).
5. Карантин: bash по `report.json` вызывает `quarantine_add` для `blocked_country` с
   `GEO_QUARANTINE_HOURS` (как HEAD). Go ничего не пишет.

## 6. Гейт, сборка, релиз (Go-aware)

1. `scripts/ub-mode-gate.sh`: diff по `'*.sh' '*.go'`; при чисто-Go диффе не падать, а
   требовать Go-доказательства; Go-файлы в `.metrics/ub-mode.json`; в `tools.txt` блоки
   `## gofmt`, `## go vet`, `## go test`, `## go coverage`.
2. `scripts/run-ub-tools.sh`: `FILES` = `git diff --name-only BASE -- '*.sh' '*.go'`;
   `gofmt -l` (fail при выводе), `go vet ./...`, `go test -race -coverprofile`,
   `crapper/dryer/mutator` по Go (инструменты Go умеют — проверено).
3. `tests/coverage.sh`: добавить `go tool cover -func` → `.metrics/go-coverage.txt`;
   gate грепает порог **100% критических / ≥90% остальных**.
4. `tests/run.sh`: Go-батч только в Linux-ветке и только при `command -v go`; в гейте
   отсутствие go при наличии `cmd/` — FAIL (fail-closed).
5. `release.yml`: `setup-go` (go 1.23), matrix `GOARCH=amd64,arm64`,
   `CGO_ENABLED=0 go build -trimpath -ldflags='-s -w'`; deb per-arch
   (`Architecture: any` + `${DEB_HOST_ARCH}`), upload обоих + `SHA256SUMS` в workflow;
   macOS — отдельное решение Q4 (бинарь в tar/пакет или явно «macOS на bash»).
6. `go.mod` (go 1.23) + `go.sum`; `golang.org/x/net` запинить (latest требует go ≥1.26).
7. `.metrics/*` перегенерировать перед приёмкой — сейчас гейт красный независимо от Go.

## 7. Критерии приёмки (только команда → вывод)

1. `go build ./...`, `go test ./cmd/ocvpn-probe/... -race -count=1` → PASS.
2. **Покрытие:** критические пакеты (порты, процессы xray, контракт nodes.json, кэш,
   карантин/классификация, exit codes) — **100%**; остальные — **≥90%**; вывод
   `go tool cover -func` в evidence.
3. **Мутации:** точечные по критическим местам; каждый выживший мутант объяснён или
   тест исправлен (полный свип запрещён).
4. `crapper` CRAP < 10, `dryer` дублей ≥0.8 нет по изменённым пакетам.
5. **E2E на stub-стенде** (без живой сети): `tests/cov-probe-e2e.sh` + stub-xray +
   локальный HTTP-стаб; ассерты: `nodes.json` схема/теги/`len==n`, `report.json` причины,
   exit 0/1/2/3. `cov-pool.sh` обязан читать `OCVPN_PROBE_BIN` (сейчас не читает — F7).
6. **Скорость:** hard gate на stub — холодный ≤3 с; live (5 прогонов, медиана) ≤20 с —
   информационный evidence; тёплый старт из стабильного кэша ≤2 с.
7. **Эквивалентность:** frozen stub, `OCVPN_CACHE=0`, карантин снапшот/восстановление,
   сравнение `sort` множеств `host:port`, теги игнорируются; live-сравнение — только
   информационное.
8. **Поведение:** после прогона нет сирот `xray`/`probe_*`, порты 24000+ свободны;
   `bash -n ocvpn.sh`; `ub-mode-gate.sh` → rc=0 на перегенерированных `.metrics`.

## 8. Разбивка на мелкие задачи (исполнители — два Inkling, ревью — диспетчер)

Порядок: T0 блокирует всё, T1–T2 параллельны, далее по зависимостям.
Каждая задача: одна цель, RED→GREEN, evidence, гейт `trivial|full`, шаблон
`docs/review/subagent-task-template.md`.

- **T0 (critical, full): стабилизировать WIP или откатить.** P0-1 (кэш→outbound'ы),
  P0-2 (карантин), stop-флаг, атомарность, тесты-обманки cov-pool. Или чисто откатить
  WIP и начать Go с HEAD — решение владельца Q5.
- **T1 (full): модуль и CLI.** `go.mod`, парсинг флагов/env, exit codes, пустой вход,
  битые аргументы. Покрытие 100%.
- **T2 (full): конвертер-мост.** Вызов bash `uri_to_xray`, golden-фикстуры с текущей
  ревизии, ошибки конвертации → `convert_error`. 100%.
- **T3 (critical, full): менеджер xray.** Setpgid, kill группы, Wait, readiness
  dial-retry, cleanup. Мутации. 100%.
- **T4 (critical, full): probe-клиент.** Единый timeout, классификация 2xx/403/451/000,
  geo только для живых. 100%.
- **T5 (full): порты.** Atomic allocator, bind-retry, отсутствие TOCTOU. 100%.
- **T6 (full): отчёт и карантин.** report.json, чтение TSV, причины, exit 3. 100%.
- **T7 (critical, full): оркестратор.** jobs, ранняя остановка, n, волна 2 при 0.
  Мутации. 100%.
- **T8 (critical, full): nodes.json и кэш.** Схема, теги, атомарная запись, права 0600,
  warm-start с версией `v`, миграция пути. 100%.
- **T9 (full): e2e stub-стенд.** `tests/cov-probe-e2e.sh`, stub-xray, HTTP-стаб,
  4 exit-сценария; `cov-pool.sh` читает `OCVPN_PROBE_BIN`.
- **T10 (full): интеграция bash.** Авто-детект, rc=0/3/1/2, фоновая ревалидация,
  quarantine_add по report; тесты на все ветки.
- **T11 (full): гейт/релиз/CI.** ub-mode-gate, run-ub-tools, coverage, run.sh,
  release.yml per-arch, go.sum пины. Доказательство — прогон гейта.
- **T12 (full): приёмка.** stub-замеры, live-медиана, эквивалентность, сироты,
  `.metrics` перегенерация; итоговый отчёт.

## 9. Решения владельца (до T1)

- **Q1. Кэш:** стабильный путь `$OCVPN_STATE_DIR/balance_cache.ndjson`, формат NDJSON
  (рекомендация). Иначе «тёплый ≤2 с» вычеркнуть.
- **Q2. Релиз:** per-arch deb amd64+arm64 + SHA256SUMS в workflow (рекомендация).
- **Q3. Авто-детект бинаря** `/usr/local/bin/ocvpn-probe` + rc=3 как успех (рекомендация).
- **Q4. macOS:** бинарь в tar/пакет или явно «macOS остаётся на bash» (рекомендация:
  явно на bash в этой итерации).
- **Q5. WIP:** починить WIP перед Go (рекомендация) или откатить WIP и стартовать с HEAD.

## 10. Риски

- **WIP-регрессии** (P0-1/P0-2) — закрываются T0, иначе Go наследует их.
- **Конвертеры** — только bash-вызов, golden-фикстуры; перенос в Go вне scope.
- **Готовность xray** — dial-retry, не sleep.
- **Сироты** — Setpgid + kill(-pgid) + Wait; проверка в критериях.
- **Гонки карантина** — Go только читает; пишет bash.
- **Кэш** — версия `v`, атомарная запись, стабильный путь; иначе тихие битые outbound'ы.
- **CI/релиз** — без Go-гейта и per-arch deb бинарь не доедет; это часть DoD.
- **Недетерминизм эквивалентности** — только frozen stub как hard gate.

## 11. Статус

План rev2 — реализован на ветке `feat/ocvpn-probe` (T0–T12, включая T9a main wiring и
T9b report wiring). Гейт `ub-mode-gate.sh` → rc=0; e2e 14/14; coverage 98.6%
(критические 100%); холодный старт 1983 мс, тёплый 4–5 мс на stub-стенде; live —
NOT MEASURED (VPN выключен владельцем). Merge в `main` — только по команде владельца.

Остальные вопросы r3, не входящие в scope probe (дрейф IP, простой при неудачной
пересборке, подпись обновлений, остатки после kill -9, слепота вотчдога, CI, двойной
запуск, секреты) — вынесены во второй scope: `2026-12-11-ocvpn-techdebt.md` (техдолг,
лечим после probe).
