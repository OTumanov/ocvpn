# S4 — кэш v2 (latency/country, upsert, топ-N warm)

Дата: 2026-12-12. Исполнитель: subagent. Ветка: feat/ocvpn-probe.
Скоуп: `internal/cache/*`, `cmd/ocvpn-probe/main.go` (+ tests), `docs/review/evidence/S4/`.
`internal/probe`, orchestrator, `ocvpn.sh`, `tests/cov-probe-integration.sh`, `.metrics/*` НЕ трогались
(в рабочем дереве присутствуют незакоммиченные изменения sibling-сессий S3a/S5 — не мои, не трогал).

## Что изменилось

1. `cacheVersion` "1"→"2" (и в `internal/cache/cache.go`, и в `cmd/ocvpn-probe/main.go`).
   Записи с `v != 2` игнорируются ReadFresh (было и в v1).
2. `Entry` + `LatencyMS int` (`json:"latency_ms"`), `Country string` (`json:"country"`).
   `Country` пока не заполняется (в `orchestrator.Outcomes` нет кода страны; поле добавлено в схему v2).
3. `Write` — upsert по host:port: существующие строки с тем же host:port выбрасываются,
   остальные (в т.ч. битые и чужие версии) сохраняются побайтово; запись атомарна (tmp+rename), 0600.
   Ошибка stat (кроме NotExist) теперь приводит к ошибке, а не к молчаливой потере содержимого.
4. `ReadFresh(ttl, n int)`:
   - фильтр по версии, TTL по ts;
   - дедуп host:port с вытеснением свежей записью по ts (старая не затеняет новую, в любом порядке файла);
   - сортировка LatencyMS asc, tie-break: URI, затем Port;
   - `n > 0` → топ-n; `n <= 0` → все свежие;
   - непарсируемые строки пропускаются.
5. Warm path (`cmd/ocvpn-probe`): `cacheReadFresh(..., 0)` → все свежие, отсортированные по latency;
   `filterUsableOutbounds` применяется как раньше; берутся ровно первые `cfg.N` → nodes.json
   содержит N лучших по latency годных нод. Report path не менялся (`cacheEntriesToReportEntries`,
   LatencyMS в отчёте = 0, как и раньше — report не сломан).
6. Запись в кэш после прогона: `LatencyMS: int(o.Latency.Milliseconds())`.

## RED → GREEN

- RED (до реализации, против HEAD-версии cache.go):
  `go test ./internal/cache/ -count=1` → `too many arguments in call to c.ReadFresh have (time.Duration, number) want (time.Duration)`
  (тесты написаны до кода; поведение RED дополнительно подтверждено мутантами M1–M4 ниже — каждый убивается тестами).
- GREEN: `go test ./internal/cache/ ./cmd/ocvpn-probe/ -count=1` → ok / ok (см. конец файла).

## Новые тесты (все падают на старом коде / мутантах)

internal/cache: TestCacheVersionIs2, TestCacheDefaultVersionIgnoresV1,
TestCacheUpsertReplacesSameHostPort, TestReadFreshNewerDuplicateNotShadowedByOlder
(старая не затеняет новую, порядок файла оба варианта),
TestReadFreshSortsByLatencyAndTopN, TestReadFreshSortTieBreakPort,
TestReadFreshTopNGreaterThanLen, TestWriteUpsertPreservesBrokenAndForeignLines,
TestWriteStatError, TestWriteScanExistingError.
`TestCacheLegacyFallback` и `TestReadFreshEmptyLine` переведены на v2-фикстуры
(иначе проверяли бы игнорируемую версию).
cmd: `TestRunWarmStartSelectsTopNByLatency` — реальный кэш, 5 годных + broken-самая-быстрая;
nodes.json получает ровно [lat-50, lat-100, lat-200]; битая запись исключена; оркестратор не вызван.

## Покрытие

- internal/cache: **100.0%** (cover-cache.out)
- cmd/ocvpn-probe: **93.1%** (cover-cmd.out)
- gate: cache 100% ✓, cmd ≥90% ✓

## Pointwise mutations (все убиты)

| # | Мутация | Тест, который убил |
|---|---------|--------------------|
| M1 | upsert отключён (старая запись не вытесняется) | TestCacheUpsertReplacesSameHostPort (файл содержит 2 строки h:443 / superseded осталась) |
| M2 | sort.SliceStable убран | TestReadFreshSortsByLatencyAndTopN, TestReadFreshSortTieBreakPort |
| M3 | top-N усечение убрано (`n>0` → false) | TestReadFreshSortsByLatencyAndTopN (len 5 ≠ 3) |
| M4 | warm пишет все usable вместо top-N (`selected := outs`) | TestRunWarmStartSelectsTopNByLatency |

Плюс после рефакторинга M1–M3 перемутированы и снова убиты (см. commands.txt).

## CRAP (crapper, --use-existing-coverage, полный ./... coverage → target/coverage/go/coverage.out)

Мои функции: ReadFresh 9.0, readFreshEntries 9.0, readKeptExisting 8.0, writeFileAtomic 7.0,
Write 5.0, lessEntry 3.0, resolveReadPath 5.0, topN 1.0 — все < 10.
`run` (cmd): 34.4 — pre-existing (ветвистый орчестратор старта), вне скоупа S4; правок поведения не требует.
readFreshEntries/readKeptExisting выделены из ReadFresh/Write ровно для этого (behavior-preserving,
все тесты зелёные до и после).

## dryer

`dryer internal/cache cmd/ocvpn-probe` → "No duplicate candidates found." (dry.txt)

## Известные ограничения / заметки

- `Country` в Entry заполняется пустой строкой: в `orchestrator.Outcome` нет кода страны
  (гео-проверка — отдельный этап S3/S5, внутренности probe не трогал по условию задачи).
- Warm-путь вызывает ReadFresh(n=0) + явный `[:cfg.N]` после фильтра битых записей —
  иначе топ-N по latency мог бы содержать битые записи и дать < N на выходе.
  Топ-N самом ReadFresh покрыт unit-тестами и параметр `n` — частью его контракта.
- `.metrics/crap.edn`, `.metrics/dry.edn`, `target/coverage/go/coverage.out` были обновлены локально
  инструментами и затем восстановлены/пересозданы в рабочем виде; git-diff по .metrics чист.
- Параллельная сессия (S3a/S5) меняет `ocvpn.sh`, `tests/cov-probe-integration.sh`,
  `internal/probe/*` — не мои файлы, не трогал.
- PLANBOARD/LOG/SKILLS/SLOTS в репозитории и домашней директории не найдены (искал: корень,
  find по /home/it-2 maxdepth 4, подкаталоги проекта). Эквивалент лога — этот файл (раздел ниже).

## Выполненные команды (сводка)

```
go test ./internal/cache/ ./cmd/ocvpn-probe/ -count=1          # ok / ok
go test ./... -count=1                                          # ok (весь модуль, вкл. probe)
go test ./internal/cache/ -coverprofile=docs/review/evidence/S4/cover-cache.out   # 100.0%
go test ./cmd/ocvpn-probe/ -coverprofile=docs/review/evidence/S4/cover-cmd.out    # 93.1%
go vet ./internal/cache ./cmd/ocvpn-probe                        # чисто
gofmt -l internal/cache cmd/ocvpn-probe                           # пусто
crapper --use-existing-coverage internal/cache cmd/ocvpn-probe    # см. crap.txt
dryer internal/cache cmd/ocvpn-probe                             # см. dry.txt
```
