# S1 evidence — оркестратор: полный перебор, тормоз n*4, per-probe stop

Дата: 2026-12-12. Исполнитель: subagent S1. Область: `internal/orchestrator/orchestrator.go`, `internal/orchestrator/orchestrator_test.go`.
ocvpn-сервис не трогали, xray не запускался, сеть не использовалась (только fakeDeps).

## Что изменено

- Убрано окно `limit=max(n*2,10)` и «волна 2»: один проход по всем кандидатам (`RunDetailed`).
- Тормоз `n*4` валидных: после записи ClassOK при `okCount >= n*4` вызывается `stopAll()` (cancel контекста); цикл `runWave` перестаёт запускать новых; незапущенные кандидаты outcomes не получают (main помечает их `skipped`, уже умел); уже записанные outcomes сохраняются.
- Outcome прерванной тормозом/отменой пробы НЕ записывается: `ctx.Err() != nil` после `Probe` → return (skipped). Иначе отменённая проба маскировалась бы под `dead`.
- Per-probe stop: `defer stop()` сразу после `Start`; xray живёт не дольше своей пробы. Поле `stops` и `stopAll()` как перебор стопов удалены; `stopAll` теперь только `cancel()`. `done`, `results`, `params.limit` удалены.
- `record()` — единая точка записи outcome + инкремент okCount (один мьютекс).
- `Run` берёт первые N ClassOK из outcomes (как раньше, порядок — порядок завершения; ранжирование — задача S2).

Тесты: `TestFullSweepProbesAllCandidates` (60 dead → 60 probe calls, 60 outcomes, ErrNoValid), `TestFullSweepFindsLateNode` (jobs=1, детерминированный порт-маппинг), `TestFullSweepStopsXrayImmediately` (40 кандидатов: `stopped == startCalls`, `maxLiveStops <= jobs`), `TestBrakeStopsAfterFourNValid`, `TestProbeOneBrakeCancelsContext` (детерминированный: после 4-го OK ctx отменён, 5-я проба не опрашивается), `TestInterruptedProbesLeaveNoOutcome`, `TestProbeOneSkipsWhenContextCancelled`, `TestPartialSuccessFullSweep`. Удалены `TestEarlyStop`, `TestProbeCallsBounded`, `TestWave2FindsLiveNode`, `TestWave2Partial`, `TestEarlyStopPreventsProbes`, `TestProbeOneOKWhenPoolFull`. fakeDeps считает одновременно живые stop-функции (`maxLiveStops`).

## Команды и exit codes

RED (первая сборка после правок — тесты не компилировались):
```
go test ./internal/orchestrator ./cmd/... -race -count=1
# orchestrator_test.go:729: c.results undefined → FAIL (build)
```
Скорректировано (остаточные ссылки на удалённые поля), плюс детерминизм порта в TestFullSweepFindsLateNode (jobs=1):
```
--- FAIL: TestFullSweepFindsLateNode (под jobs=8 привязка URI↔port недетерминированна)
```
После правок — GREEN:

```
go test ./internal/orchestrator ./cmd/... -race -count=1   → exit 0
  ok  github.com/OTumanov/ocvpn/internal/orchestrator  1.304s
  ok  github.com/OTumanov/ocvpn/cmd/ocvpn-probe        1.116s
```

Полный сюит:
```
go test ./...                                                → exit 0 (все пакеты ok)
go vet ./internal/orchestrator ./cmd/ocvpn-probe             → exit 0
gofmt -l internal/orchestrator/                              → (пусто, exit 0)
go test ./internal/orchestrator -race -count=10 -run 'Brake|FullSweep|Interrupted|SkipsWhen|StopsXray'
                                                             → exit 0 (флейков нет)
```

Покрытие (гейт S1: internal/orchestrator = 100%):
```
go test ./internal/orchestrator -coverprofile=/tmp/opencode/s1-cover.out -count=1   → exit 0
go tool cover -func=/tmp/opencode/s1-cover.out
  RunDetailed 100.0%  Run 100.0%  newController 100.0%  runWave 100.0%
  record 100.0%  probeOne 100.0%  outcomes 100.0%  stopAll 100.0%
  writeTempConfig 100.0%  patchSocksPort 100.0%
  total: (statements) 100.0%
```

## Мутации (точечные, по одной)

M1 (тормоз): `>= c.n*4` → `> c.n*4` (sed, `orchestrator.go:239`)
```
go test ./internal/orchestrator -race -count=1 -run 'Brake|BrakeStops'   → exit 1
--- FAIL: TestProbeOneBrakeCancelsContext
    orchestrator_test.go:209: ctx not cancelled after 4th valid (n*4 brake)
```
→ убита. Файл восстановлен из бэкапа, `cmp` OK.

M2 (per-probe stop): `defer stop()` → no-op (`orchestrator.go:222`)
```
go test ./internal/orchestrator -race -count=1 -run 'StopsXrayImmediately|BrakeStops'   → exit 1
--- FAIL: TestFullSweepStopsXrayImmediately
    orchestrator_test.go:236: stop() calls = 0, want 40 (каждый xray остановлен)
```
→ убита. Файл восстановлен из бэкапа, `cmp` OK; финальный прогон после восстановления `exit 0`.

## Честные оговорки

- СТРОГАЯ последовательность RED→GREEN не соблюдена: реализация и тесты писались вместе; первым честным RED были build-fail и падение TestFullSweepFindsLateNode (недетерминизм jobs>1), оба записаны выше. Роль RED для критичных веток выполняют мутанты M1/M2 (оба убиты).
- `bash scripts/skill-stamp.sh ub-mode` в этом репозитории ОТСУТСТВУЕТ: `bash: scripts/skill-stamp.sh: No such file or directory`, exit=127. Скрипт найден только в чужих sandbox-копиях (/tmp/opencode/*/repo/scripts/skill-stamp.sh) и в контейнерных слоях — не запускал и не копировал. Эквивалент его же алгоритма (base=/root/.config/opencode/skills, sha256|cut -c1-12, stat -c %y|cut):
  `ub-mode d6a1bc32ee3f 2026-12-10 13:51:05`
- Репо-гейт `scripts/ub-mode-gate.sh` (bash-трек: tests/run.sh, coverage.sh, .metrics) НЕ запускался: он перезаписывает .metrics и завязан на baseline чужого трека; по S1 принят гейт из задачи (go test + race + 100% покрытие + 2 мутанта). Это осознанное сужение, не «зелёный» по всему репо.
- `cmd/ocvpn-probe/main_test.go`, `internal/quarantine/quarantine_test.go`, `internal/xray/manager.go`, `tests/cov-subs-routes.sh` изменены не мной (параллельный S6; `git status` до и после — см. отчёт). `target/` и `docs/review/evidence/S6/` — чужие.
- Ранжирование по латентности, обрезка nodes.json до N, гео, кэш — НЕ делались (S2–S5).
