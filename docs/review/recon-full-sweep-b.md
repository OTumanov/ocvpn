# R2: разведка кода под полный перебор и ранжирование (ocvpn-probe)

Дата: 2026-12-12. Ветка: `feat/ocvpn-probe` (HEAD `da88748`).
Спека: `docs/superpowers/specs/2026-12-12-ocvpn-probe-full-sweep.md`.
Задача: только чтение/разведка. Код не менялся, git-история не менялась.

## Вердикт

Реализуемо, объём **средне-большой: ~4–5 дней** одним потоком, но есть три вещи,
которые нельзя делать «в лоб»:

1. **Волна и окно убираются просто, ранняя остановка — нет.** Сейчас ранний
   `stopAll()` отменяет контекст, и уже запущенные пробы возвращаются **без
   записи Outcome** (`orchestrator.go:195-200, 273-275`). При полном переборе
   это потеря статистики для ранжирования. Убирать надо отмену, а не только
   ветку `if len(c.results) >= c.n`.
2. **Каждый xray живёт до конца прогона.** `probeOne` регистрирует `stop` в
   `c.stops`, но не останавливает свою инстанцию после пробы
   (`orchestrator.go:242-244, 290-298`). На окне 10–14 это терпимо; на 60
   кандидатах это 60 xray-процессов и ~180 портов одновременно. Нужен
   per-probe `stop()` (он идемпотентен: `xray/manager.go:94-105`).
3. **Кэш сейчас не годится для warm-ранжирования.** `ReadFresh` отдаёт только
   `[]convert.Outbound` без латентности/страны и при дубле host:port оставляет
   **первую** запись (`cache.go:219-246`), а `Write` только дописывает строки
   (`cache.go:131-171`). После первого полного перебора старые медленные записи
   навсегда затенят свежие. Нужен upsert по host:port + сортировка по latency.

Бюджет 30 с на 60 кандидатов при `jobs=8` — **на грани** (арифметика ниже):
медиана скорее 30–38 с в худшем случае. При `jobs=12` укладывается уверенно.

## Что проверено (read-only)

```
$ go build ./... && go test ./...
ok  github.com/OTumanov/ocvpn/cmd/ocvpn-probe
ok  github.com/OTumanov/ocvpn/internal/cache
ok  github.com/OTumanov/ocvpn/internal/config
ok  github.com/OTumanov/ocvpn/internal/convert
ok  github.com/OTumanov/ocvpn/internal/orchestrator
ok  github.com/OTumanov/ocvpn/internal/output
ok  github.com/OTumanov/ocvpn/internal/ports
ok  github.com/OTumanov/ocvpn/internal/probe
ok  github.com/OTumanov/ocvpn/internal/quarantine
ok  github.com/OTumanov/ocvpn/internal/report
ok  github.com/OTumanov/ocvpn/internal/xray
```

Сервис ocvpn не трогался, xray не запускался, сеть не использовалась.

## Точный список изменений

| ID | file:line | Что менять | Как проверить |
|---|---|---|---|
| R2-01 | `internal/orchestrator/orchestrator.go:79-87` | Удалить окно `limit = max(n*2,10)` и поле `params.limit` (оно уже мёртвое: `newController` его не читает, `:160-173`). | `grep -n "limit" internal/orchestrator/orchestrator.go` → пусто; новый тест «60 URIs → 60 probeCalls». |
| R2-02 | `orchestrator.go:91,102-115` | Один `runWave(cfg.URIs)` вместо волны 1 + волны 2. Удалить второй controller и `append(c.outcomes(), c2.outcomes()...)`; при 0 валидных вернуть `c.outcomes(), ErrNoValid`. | Тест `TestWave2FindsLiveNode` переписать: все 12 URIs опрошены за один проход, ErrNoValid при всех dead. |
| R2-03 | `orchestrator.go:256-275` | Убрать `shouldStop`/`stopAll()` по достижении n. Оставить `stopAll` только в `defer` и на отмену родителя. Если нужен тормоз — останавливать **запуск новых**, а не `cancel()` (см. R2-04). | `TestEarlyStop` и `TestEarlyStopPreventsProbes` переписать на «тормоз не отменяет уже идущие»; при отмене родителя все завершившиеся пробы должны иметь Outcome. |
| R2-04 | `orchestrator.go:175-190` | Если решено оставить аварийный тормоз `n*4`: в цикле `runWave` перед `sem <- struct{}{}` проверять счётчик OK и пропускать запуск, а не отменять контекст. `wg.Wait()` дожидается только запущенных. | Тест: 50 быстрых OK, N=2, тормоз=8 → `probeCalls` ≈ 8, но все 8 имеют Outcome и `Run` вернул 2. |
| R2-05 | `orchestrator.go:279-287` + `:121-136` | Отсортировать итоговые outcomes: сначала `ClassOK` по возрастанию `Latency`, затем остальные (стабильный tie-break по URI). `Run` уже берёт первые n OK (`:126-134`), поэтому после сортировки это топ-n. | Новый `TestRankingByLatency` на fakeDeps с разными задержками; `TestResultsOrderIsAcceptanceOrder` (`orchestrator_test.go:281`) переименовать/переписать. |
| R2-06 | `cmd/ocvpn-probe/main.go:168-178` | **Критично:** цикл пишет в nodes.json **все** OK-outcomes, без ограничения N. При полном переборе это 60 нод вместо 5. Брать только первые `cfg.N` из ранжированного списка. | Тест: 10 OK outcomes, N=3 → `len(writtenOuts)==3`, порядок по latency. |
| R2-07 | `orchestrator.go:51-64` | Расширить `Outcome` полями `ExitIP string`, `Country string`; расширить `Config` полем `Blocked []string` (из `cfg.Blocked`, `config.go:47,104`). | Компиляция; тест на заполнение полей. |
| R2-08 | `orchestrator.go:248-272` | После `Probe` и только при `ClassOK` и `len(Blocked)>0`: вызвать `deps.Geo(ctx, socksAddr)` до остановки xray. Если страна в блок-листе — `class=blocked_country`, `reason="geo-block: <CC>"`, в пул не добавлять; иначе сохранить `ExitIP/Country`. Ошибку гео — по решению владельца (рекомендация: fail-open, `country=""`, в лог). | Стаб `Geo` отдаёт RU → outcome `blocked_country`, `Run` не содержит URI; стаб отдаёт ошибку → нода остаётся с пустой страной. |
| R2-09 | `orchestrator.go:35-40` | В `Deps` добавить `Geo(ctx, socksAddr) (ip, country string, err error)`. `fakeDeps` (`orchestrator_test.go:20-106`) реализует картой по socksAddr. | `var _ Deps = (*fakeDeps)(nil)`; тесты R2-08. |
| R2-10 | `cmd/ocvpn-probe/main.go:282-292,55-59` | `mainDeps.Geo`: `depGeo = probe.Geo`, контекст `min(остаток, 2s)`; URL гео-сервиса задать константой/env. | `TestMainDepsGeoTimeout` (deadline есть и ≤2s), `TestMainDepsGeo` (стаб). |
| R2-11 | `internal/probe/probe.go:42-119` | Вынести общий сетевой путь в `ProbeFull(ctx, socksAddr, url, maxBody) (Result, []byte, error)`: после статусной строки (`:104-112`) дочитать тело `io.LimitReader` и вернуть. `Probe` = тонкая обёртка (`maxBody=0`), поведение и тесты не меняются. | Существующие тесты `probe_test.go` зелёные без правок; новый тест тела через `socks5Stub` + `httptest`. |
| R2-12 | `internal/probe/probe.go` (новое) | `Geo(ctx, socksAddr, geoURL)`: вызвать `ProbeFull` с `https://ipinfo.io/json`, лимит 64 КиБ, разобрать `{"ip","country"}`, `country` в upper, валидировать `^[A-Z]{2}$` и `net.ParseIP(ip)`. Битый JSON/пустой country → ошибка (решение о fail-open выше). | Стаб ipinfo через SOCKS5-стаб: RU/US/битый JSON/огромное тело/таймаут. |
| R2-13 | `cmd/ocvpn-probe/main.go:318-337` | `outcomesToReportEntries` прокинуть `o.ExitIP`, `o.Country` (поля уже есть: `report.go:43-52`; `report.go` менять не нужно). | `TestRunReportWrite` расширить: blocked_country с exit_ip/country попадает в отчёт. |
| R2-14 | `internal/cache/cache.go:31-38` | В `Entry` добавить `LatencyMS int json:"latency_ms,omitempty"`, `Country string json:"country,omitempty"`, `ExitIP string json:"exit_ip,omitempty"`. | Круговая запись/чтение в `cache_test.go`. |
| R2-15 | `cache.go:180-250` | `ReadFresh` возвращать `[]Entry` (или новый `Record{Outbound, LatencyMS, Country, ExitIP}`), сортировать по `LatencyMS` asc (0 — в конец), дедуп host:port оставлять запись с **максимальным TS**, а не первую. | Новые тесты: сортировка, дедуп «старая медленная → свежая быстрая», битая запись (`1.2.3.4`, пустой UUID) отбрасывается `filterUsableOutbounds`. |
| R2-16 | `cache.go:117-172` | `Write` сделать upsert: при чтении существующих строк выбросить строки с тем же host:port (и/или URI), затем писать новую. Иначе файл растёт, а warm-старт видит старьё. | `TestWriteUpsertsHostPort`: две записи одного host:port → после чтения одна, свежая. |
| R2-17 | `cmd/ocvpn-probe/main.go:116-135,77-80,186-206` | Warm-путь: взять `ReadFresh`, отфильтровать `filterUsableOutbounds`, отсортировать по latency, взять топ-n; report заполнять latency/country/exit_ip из кэша. Cold-путь: писать в кэш все OK с латентностью/страной (upsert). | `TestRunWarmStartRankedTopN`: кэш из 5 с разной latency, N=2 → в nodes.json 2 самых быстрых; `TestRunWarmStartCorruptEntry`. |
| R2-18 | `main.go:31` + `cache.go:26` | Один источник версии: экспортировать `cache.Version = "2"` и использовать в main. Смена схемы Entry требует бампа, иначе старые строки без latency попадут в ранжирование. | `grep -n 'cacheVersion'` → пусто в main; старые записи `v:"1"` игнорируются тестом. |
| R2-19 | `cmd/ocvpn-probe/main.go:102-113` | Добавить чистую функцию подготовки кандидатов: отбросить пустые/неподдерживаемые URI, дедуп по host:port (первый выигрывает), отбросить пары из карантина. Сейчас в Go-пути этого нет: `readSubsFromFile` (`:61-75`) только режет пустые строки, дедупа нет, карантин не читается. | `TestPrepareCandidates` (дубль, битый URI, карантин host:port и по exit IP). |
| R2-20 | `config.go:52,110` | `--quarantine` парсится, но нигде не используется (`grep QuarantinePath` — только config). Либо подключить в R2-19, либо удалить флаг. `quarantine.Load/IsBlocked` уже готовы (`quarantine.go:38,97`). | `TestRunUsesQuarantine`: кандидат из карантина не доходит до orchestrator. |
| R2-21 | `orchestrator.go:242-244, 300-316` | После `Start` сделать `defer stop()` в `probeOne` (двойной stop идемпотентен). После `Start` удалить временный каталог конфига: `writeTempConfig` создаёт его (`:306`) и удаляет только при ошибке записи (`:312`); на каждом кандидате каталог течёт. | Тест-счётчик: `stopCount == probeCalls`; тест на отсутствие `orchestrator-config-*` после прогона (можно через подменяемый `configTempBase`). |
| R2-22 | `orchestrator.go:146-158,160-173` | Удалить мёртвое: `done chan` (создаётся/закрывается, не читается: `:153,169,189`), `results []string` (после R2-03 не нужно), `params.n/limit` (n нужен только `RunDetailed`/`Run`). Это «сначала вычесть», иначе полный перебор тащит старую структуру. | `go vet`, тесты; `grep` мёртвых полей пусто. |
| R2-23 | `internal/ports/allocator.go:39-45` и `cmd/ocvpn-probe/main.go:294-298` | `Allocate` = `Next` без бинда; `Listen` (`:50-64`) не используется. При большем параллелизме риск коллизии портов растёт. Либо перевести `mainDeps.Allocate` на `Listen` (нужен `net.Listener` в Deps), либо явно оставить `Next` и задокументировать, что xray сам упадёт при занятом порте (`start_error`). | Стресс-тест: jobs=16, 60 кандидатов → нет `start_error` из-за EADDRINUSE (или ожидаемо есть, но не вешает прогон). |
| R2-24 | `ocvpn.sh:899` | Фоновая ревалидация вызывает probe без `--xray`, `--probe-url`, `--script` (в отличие от основного вызова `:931`). С полным перебором она станет дорогой и молчаливой (`>/dev/null 2>&1`). Передавать те же аргументы и логировать rc. | `grep -n 'cache-ttl 0' ocvpn.sh` → аргументы совпадают с `:931`; в лог пишется rc. |
| R2-25 | `ocvpn.sh:850-868` | Менять не нужно: python уже фильтрует `class == 'blocked_country'` и передаёт `host/port/exit_ip/reason` в `quarantine_add`. Проверить, что Go пишет `exit_ip` и `country` (R2-13) и `reason` без табов. | Ручной прогон `ocvpn_probe_quarantine_from_report` на фикстурном report.json → строка в карантине. |
| R2-26 | `ocvpn.sh:2791` | `OCVPN_SUBS_REFRESH` по умолчанию 1800 с, а спека говорит 3600. Решить владельцу: полный перебор каждые 30 минут может быть дорого. | `grep -n OCVPN_SUBS_REFRESH ocvpn.sh`; решение зафиксировать в спеке. |
| R2-27 | `ocvpn.sh:2203-2219` | Bash `geo_lookup` использует `--max-time 8`, спека просит ≤2 с для Go-пути. Go-путь меняем (R2-10); bash-путь не трогаем, но зафиксировать расхождение. | Проверка кода; для Go — тест deadline. |
| R2-28 | `internal/orchestrator/orchestrator_test.go:59-65` | `fakeDeps.stop` меняет обычный `bool` без мьютекса. После R2-21 `stop()` зовут и воркер, и `stopAll` — `-race` поймает гонку. Сделать `atomic.Bool`/мьютекс. | `go test -race ./internal/orchestrator`. |

## Гео: как добавлять (детали)

- **Где:** только в `probeOne` после успешной пробы (`orchestrator.go:248`), пока xray этой ноды ещё жив. Гео не нужно для `dead` и `blocked_country` по HTTP.
- **Как:** `ProbeFull` (R2-11) возвращает тело; `Geo` (R2-12) парсит `ipinfo.io/json`. Один сетевой путь на probe и гео — не дублировать SOCKS5/TLS-код (`probe.go:121-204`).
- **Таймаут:** `mainDeps.Geo` ставит `context.WithTimeout(ctx, 2*time.Second)`, если дедлайна нет (по образцу `mainDeps.Probe`, `main.go:282-292`).
- **Недоступное гео:** рекомендация **fail-open** — нода остаётся, `country=""`, `reason="ok"`, в лог warn; карантин не пишется. Причина: глобальный сбой ipinfo иначе опустошит пул, а гео — дополнительный фильтр, а не признак живости. Минус: RU/BY может просочиться; владелец решает (Q1).
- **Передача страны:** `Outcome.Country/ExitIP` → `outcomesToReportEntries` → `report.Entry` (`report.go:43-52`) → bash (`ocvpn.sh:850-868`) → `quarantine_add host port exit_ip reason hours` (`ocvpn.sh:2039-2053`). Для гео-блока `class=blocked_country`, `reason="geo-block: RU"`.
- **Экономия:** не звать гео, если `Blocked` пуст; кэшировать `exitIP → country` в рамках прогона (30 живых нод могут дать 1–2 уникальных IP).

## Ранжирование и кэш

- Ранжировать **только OK** по `Latency` (одна проба, `probe.Result.Latency` заполняется на `:117`). Tie-break по URI, иначе теги недетерминированы. Теги `prefix+1..n` уже назначаются по порядку слайса в `output.Write` (`output.go:49-69`) — достаточно передать топ-n в нужном порядке.
- `RunDetailed` отдаёт все outcomes (для report), `Run` — топ-n (уже обрезает, `:126-134`). `main` для nodes.json обязан обрезать сам (R2-06).
- Кэш: warm-старт отдаёт топ-n по `latency_ms`; записи с чужим `v` и битым outbound отбрасываются (уже есть `:233-235`, `filterUsableOutbounds` `main.go:397-420`). Upsert обязателен (R2-16), иначе «first wins» навсегда оставит старую latency.

## Тесты

**Придётся переписать (сломаются от удаления окна/волны/ранней остановки):**

- `internal/orchestrator/orchestrator_test.go`
  - `:112 TestEarlyStop` — ожидает `probeCalls <= jobs+2` и `stopCount >= 1` от ранней остановки.
  - `:144 TestProbeCallsBounded` — ожидает `probeCalls <= 10` на 10 URI.
  - `:168 TestWave2FindsLiveNode` — вторая волна.
  - `:281 TestResultsOrderIsAcceptanceOrder` — порядок «как приняли», а не по latency.
  - `:418 TestWave2Partial` — вторая волна + ErrPartial.
  - `:547 TestEarlyStopPreventsProbes` — отмена по n.
  - `:637 TestProbeOneOKWhenPoolFull` и `:649 TestProbeOneBlockedCountry` — трогают `c.results`, которое удаляется (R2-22).
  - `fakeDeps.stop` (`:59-65`) — под `-race` после R2-21 (R2-28).

- `cmd/ocvpn-probe/main_test.go`
  - `:224 TestRunWarmStart`, `:355 TestRunWarmStartNotEnough`, `:516 TestRunWarmStartOutputWriteError`, `:829 TestRunWarmStartWriteError`, `:841 TestRunWarmStartReportWrite`, `:422 TestRunRealCacheReadFresh` — сигнатура `cacheReadFresh`/`ReadFresh`.
  - `:897 TestRunReportWithSkipped` — «skipped» теперь только при отмене; тест оставить, но сделать явную отмену, а не early stop.

- `internal/cache/cache_test.go` — 37 упоминаний `ReadFresh` (в основном вызовы; например `:33, :68, :92, :123, :145, :190, :211, :233, :255, :269`): механическая правка под `[]Entry`/`Record`.

**Новые тесты (минимальный набор):**

1. `TestFullSweepProbesAll` — 60 URIs, все dead → `probeCalls == 60`, `ErrNoValid`, outcomes 60.
2. `TestRankingByLatency` + `TestRankingTieBreakStable` — OK с 300/100/200 мс → порядок 100/200/300, теги 1..n.
3. `TestGeoBlockedCountry` — `Geo` → `RU`, `Blocked=["RU","BY"]` → не в пуле, outcome `blocked_country`, report содержит `exit_ip`/`country`.
4. `TestGeoUnavailableFailOpen` (или fail-closed, по решению) — `Geo` error → поведение зафиксировано.
5. `TestGeoNotCalledWhenBlockListEmpty` — `Blocked=[]` → `Geo` не звался (счётчик).
6. `TestEmergencyBrakeKeepsInflightOutcomes` (если тормоз есть) — отмены идущих проб нет.
7. `TestMainCapsNodesToN` — 10 OK, N=3 → 3 outbound'а в nodes.json, самые быстрые.
8. `TestWarmStartRankedTopN` + `TestWarmStartCorruptEntry` — топ-n по latency, битая запись отброшена.
9. `TestCacheUpsertAndSort` + `TestCacheDedupKeepsNewest`.
10. `TestProbeFullBody` / `TestGeoParsesIPInfo` / `TestGeoTimeout` / `TestGeoBadJSON` / `TestGeoBodyLimit` на `socks5Stub` (`probe_test.go:19-35`) + `httptest`.
11. `TestPrepareCandidatesDedupAndQuarantine` — дубль host:port, карантин по host:port и по exit IP.

## Риски

- **Гонки:** `controller.mu` защищает `stops/outcomeRecords` (`:154-157, 242-244, 256-272`); после удаления `results` остаётся только `stops` и `outcomeRecords`. Ранжирование делать после `wg.Wait()`, не в воркерах. `fakeDeps` под `-race` починить (R2-28).
- **Утечки xray:** главный риск — R2-21 (per-probe stop). Без него полный перебор = до 60 живых xray. `Stop` убивает всю process group и делает `Wait` (`manager.go:94-139`), так что per-probe stop не оставит зомби. При отмене `stopAll` страхует.
- **Временные каталоги:** `writeTempConfig` не удаляет каталог (R2-21); xray сам удаляет только свой `xray-proc-*` (`manager.go:133`).
- **Порты/память:** на одну живую пробу 3 inbound-порта (`patchSocksPort`, `:321-352`: socks + http + redirect) → при jobs=8 до 24 портов, при 12 — 36; диапазон 24000..65535 огромен. Память: 8–12 xray × десятки МБ ≈ 150–400 МБ плюс конфиги. Терпимо, но jobs=16 проверять на реальной машине.
- **Отмена:** внешняя отмена (`ctx` родителя) сейчас теряет outcomes для идущих проб. Для report это не дыра (`main.go:211-228` добавит `skipped`), но ранжирование будет неполным. Если отмена ожидаема (вотчдог), писать outcome `dead/canceled` в `probeOne` при `ctx.Err()`.
- **Гео-нагрузка:** 60 запросов к ipinfo за прогон каждые 30 мин (R2-26) = много; кэш по exit IP и «не звать при пустом Blocked» обязательны. Лимиты ipinfo и антифрод — см. R1.
- **Антифрод подписки:** пробы идут к нодам, а не к серверу подписки; одна-две связи на ноду, конкурентность ограничена jobs. Риск умеренный, не «60 параллельных к подписке».
- **Точность ранжирования:** одна проба = шумная latency; возможен второй замер для топ-кандидатов, но это +время и вне минимального объёма.

## Арифметика бюджета (оценка)

На кандидата: convert (~0.05–0.2 с) + ожидание SOCKS ≤ `startup` 0.4 с + probe (живая 1–2 с, мёртвая ≤4 с) + гео только для OK (≤2 с, типично ~0.2 с) + stop.

| Сценарий | jobs=8 | jobs=12 |
|---|---|---|
| 60 кандидатов, все мёртвые (4.4 с/шт) | ~33 с | ~22 с |
| 60, 50% живых (среднее ~3.4 с) | ~26 с | ~17 с |
| 60, все живые + гео 0.2 с (~3.6 с) | ~27 с | ~18 с |
| 120, все мёртвые | ~66 с | ~44 с |

Вывод: для 60 при jobs=8 медиана укладывается не всегда; **jobs=12** (или timeout 3 с) даёт запас. Для 120 при jobs=8 бюджет 60 с нарушается. Это Q3.

## Объём и порядок задач (мелкие, каждая проверяема)

| Шаг | Задача | Оценка |
|---|---|---|
| S1 | R2-01/02/03/22: убрать окно, волну 2, раннюю отмену и мёртвые поля; переписать затронутые тесты | 0.5 дня |
| S2 | R2-04/05 + R2-06: тормоз (если нужен), ранжирование, обрезка nodes.json до n | 0.5 дня |
| S3 | R2-07/08/09/13: `Outcome.Country/ExitIP`, `Config.Blocked`, `Deps.Geo` (стаб), report | 0.5 дня |
| S4 | R2-11/12/10: `ProbeFull` + `probe.Geo` + `mainDeps.Geo` с таймаутом 2 с | 1 день |
| S5 | R2-14..18: схема кэша v2, `ReadFresh` entries, upsert, warm топ-n, один источник версии | 1 день |
| S6 | R2-19/20: дедуп host:port + карантин + фильтр битых URI | 0.5 дня |
| S7 | R2-21/28 + R2-23: per-probe stop, уборка каталога, порт-стратегия, race-тесты | 0.5 дня |
| S8 | R2-24/25/26/27: bash-ревалидация и проверка карантина; e2e; ub-mode-gate | 0.5–1 день |

Порядок: S1 → S2 → S3 → S4 → S5 → S6 → S7 → S8. S1/S2 дают работающий полный перебор без гео и кэша; S3/S4 добавляют гео; S5 — warm-ранжирование; S6/S7/S8 закрывают фильтры, ресурсы и bash.

## Три вопроса владельцу

1. **Гео при сбое: fail-open или fail-closed?** Рекомендация: fail-open (нода остаётся, `country=""`, warn, без карантина), потому что глобальный сбой ipinfo иначе опустошит пул; цена — возможный проскок RU/BY. Fail-closed надёжнее по стране, но рискован по доступности.
2. **Аварийный тормоз `n*4`:** убрать совсем, оставить планировочный (не запускать новые, не отменять идущие) или вернуть отмену? Рекомендация: планировочный тормоз, чтобы не терять outcomes и не терять статистику.
3. **Jobs: 8 или 12 (или адаптивно от числа кандидатов)?** По арифметике 60 кандидатов при jobs=8 дают ~33 с worst-case, при 12 — ~22 с. Рекомендация: 12 для ≥40 кандидатов, 8 иначе; либо поднять дефолт до 12 и проверить память/порты.

---

PLANBOARD: обнови ocvpn-probe-R2 -> ready, note: "recon-full-sweep-b готов: 28 точек изменений с file:line, список 8+ переписываемых и 11 новых тестов, риски (per-probe xray stop, кэш first-wins, гео fail-open), оценка 4-5 дней, 3 вопроса владельцу"
LOG: "прочитаны orchestrator/probe/cache/report/config/main + тесты и bash-хук; go build/test ./... PASS (код не менялся); найден критичный риск: xray каждой пробы не останавливается после probe, при полном переборе это 60 процессов"
SKILLS: ub-mode d6a1bc32ee3f 2026-12-12
SLOTS: слот освободился
