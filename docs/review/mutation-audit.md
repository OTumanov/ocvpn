# mutation-audit: точечные мутации критического кода (ocvpn-probe)

Дата: 2026-12-12. Субагент: mutation-audit. Scope: **только чтение кода + запуск
тестов/мутатора**. iptables, сервисы и xray на хосте не трогались; репозиторий
не изменялся (мутанты применялись исключительно к копии в `/tmp/opencode/ocvpn-mut`,
каждый мутант откатывался после прогона).

## Метод

1. Копия дерева: `tar --exclude=.git --exclude=target --exclude=dist` →
   `/tmp/opencode/ocvpn-mut` (без `.git`, чтобы ничего не писать в git-состояние).
2. Базовые прогоны **до** мутаций:
   - `go test ./...` → `rc=0` (11 пакетов ok);
   - `OCVPN_SCRIPT=$PWD/ocvpn.sh bash tests/cov-edge.sh` → `Итог: PASS=57 FAIL=0`;
   - `OCVPN_SCRIPT=$PWD/ocvpn.sh bash tests/cov-subs-routes.sh` → `Итог: PASS=125 FAIL=0`;
   - `OCVPN_SCRIPT=$PWD/ocvpn.sh bash tests/cov-probe-integration.sh` → `Итог: PASS=50 FAIL=0`.
3. Go-мутанты: `mutator --test-command 'go test ./...' --lines <N> <file>` —
   `--lines` ограничивает выборку одной строкой, каждый оператор применяется
   отдельно на overlay-копии (`target/mutation-workers`), проект не меняется.
   Полный свип не запускался. Коды выхода: `0` — все убиты, `3` — есть survivor.
4. Bash-мутанты: правка копии `ocvpn.sh` вручную (один мутант за раз) → прогон
   целевого `tests/cov-*.sh` → `cp /tmp/opencode/ocvpn.sh.orig ocvpn.sh` (откат).
5. После всей серии: `diff -rq` копии с репозиторием (исключая `.git/target/dist/.metrics`)
   — мутантов не осталось; `git status` в репозитории не изменился.

Итого: **27 мутантов, 21 killed, 6 survived** (kill rate 77.8%). По одному за раз.

## Таблица результатов

| Файл | Мутант (строка, оператор) | Тест | Killed/Survived | Вывод |
|---|---|---|---|---|
| internal/ports/allocator.go | `41 > -> >=` (граница исчерпания диапазона) | `go test ./...` | **killed** | граница `p > maxPort` проверяется |
| internal/ports/allocator.go | `53 != -> ==` (EADDRINUSE → фатально вместо ретрая) | `go test ./...` | **killed** | ретрай занятого порта покрыт |
| internal/orchestrator/orchestrator.go | `93 >= -> >` (ранняя остановка: `len(results) >= N`) | `go test ./...` | **killed** | ранняя остановка на N покрыта |
| internal/orchestrator/orchestrator.go | `97 > -> >=` (ветка ErrPartial → волна 2 не запускается) | `go test ./...` | **killed** | частичный результат ловится |
| internal/orchestrator/orchestrator.go | `97 0 -> 1` (то же условие) | `go test ./...` | **killed** | — |
| internal/orchestrator/orchestrator.go | `331 + -> -` (порт-патч: `next := port+1000` → `-1000`) | `go test ./...` | **killed** | разводка socks/http/redirect портов проверяется |
| internal/quarantine/quarantine.go | `76 delete !` (TTL: просроченные записи не отфильтровываются) | `go test ./...` | **killed** | exp-фильтр покрыт |
| internal/quarantine/quarantine.go | `102 != -> ==` (матч по exitIP инвертирован) | `go test ./...` | **killed** | позитивный матч покрыт |
| internal/quarantine/quarantine.go | `102 && -> ||` (пустой exitIP матчится по IP) | `go test ./...` | **killed** | «пустой exit_ip не матчится» покрыт |
| internal/quarantine/quarantine.go | `102 == -> !=` (непустой exitIP матчит всё, кроме совпадения) | `go test ./...` | **SURVIVED** | нет отрицательного кейса: непустой exitIP без совпадения → `false` (см. «Пробелы», П1) |
| internal/probe/probe.go | `91 true -> false` (InsecureSkipVerify в TLS-хендшейке) | `go test ./...` | **killed** | TLS-проба проверяется |
| internal/probe/probe.go | `211 1 -> 0` (parseStatus берёт `parts[0]` → всегда 000) | `go test ./...` | **killed** | разбор статуса/000 покрыт |
| internal/probe/probe.go | `222 == -> !=` (403 не → blocked_country) | `go test ./...` | **killed** | классификация 403 покрыта |
| internal/probe/probe.go | `222 \|\| -> &&` (451 не → blocked_country) | `go test ./...` | **killed** | классификация 451 покрыта |
| internal/probe/probe.go | `222 == -> !=` (второй операнд ветки) | `go test ./...` | **killed** | — |
| internal/cache/cache.go | `233 != -> ==` (чужая версия кэша не отбрасывается) | `go test ./...` | **killed** | версионность покрыта |
| internal/cache/cache.go | `236 0 -> 1` (`time.Unix(e.TS, 0→1)`, наносекунды) | `go test ./...` | **SURVIVED** | эквивалентный мутант (1 нс); TTL-ветка покрыта `TestCacheReadFreshTTL` — не пробел покрытия |
| internal/cache/cache.go | `244 true -> false` (дедуп `seen[key]` не ставится) | `go test ./...` | **killed** | дедуп кэша покрыт |
| cmd/ocvpn-probe/main.go | `408 != -> ==` (битый JSON не отбрасывается в filterUsableOutbounds) | `go test ./...` | **killed** | битые записи фильтруются |
| cmd/ocvpn-probe/main.go | `411 Port <= 0 -> < 0` (порт 0 проходит фильтр) — ручной точечный | `go test ./cmd/ocvpn-probe/` → `rc=0` | **SURVIVED** | нет кейса `port=0`/пустого адреса (см. П2); `UNCOVERED` также `main.go:38` (debugf ×2), `main.go:381` (×2) |
| internal/xray/manager.go | `68 true -> false` (Setpgid убран) | `go test ./...` | **killed** | группа процессов проверяется (`TestOrphansKilled`) |
| internal/xray/manager.go | `172 true -> false` (`p.waited = true` в Wait) | `go test ./...` | **SURVIVED** | поле `waited` write-only: 3 присваивания, 0 чтений → мёртвый код, мутант эквивалентен |
| internal/xray/manager.go | `261 == -> !=` (waitReady: успех ↔ ошибка диала) | `go test ./...` | **killed** | readiness-цикл проверяется |
| ocvpn.sh | `ocvpn_probe_quarantine_from_report`: `r.get('class') != 'blocked_country'` → `==` | `bash tests/cov-probe-integration.sh` | **killed** (PASS=43 FAIL=7, rc=1) | фильтр класса/карантин из report.json покрыт |
| ocvpn.sh | `hosts_setup`: `awk '!seen[$0]++'` → `awk '1'` (дедуп выкл.) | cov-subs-routes + cov-edge + cov-ct (PASS=125/57/16, rc=0) | **SURVIVED** | нет теста с повторяющимися доменами/IP в одном вызове (см. П3) |
| ocvpn.sh | `cleanup_routes_linux`: удалён вызов `hosts_cleanup` | `bash tests/cov-edge.sh` | **killed** (FAIL: `cleanup без цепи hosts_cleanup` want=1 got=0) | вызов hosts_cleanup при cleanup проверяется |
| ocvpn.sh | `setup_routes_linux`: удалена предчистка `cleanup_routes_linux` | cov-subs-routes + cov-edge (PASS=125/57) и полный `bash tests/coverage.sh` (`PASS=1343 FAIL=0`) | **SURVIVED** | мок iptables не считает повторные `-A`/отсутствие `-F` → идемпотентность настройки не проверяется (см. П4) |

## Survivors: почему выжили

1. **`quarantine.go:102 == -> !=` — нет теста.** В `TestIsBlocked` все кейсы с
   непустым `exitIP` (`"9.9.9.9"`, `"1.1.1.1"`), где ожидается `true`, проходят и
   при мутанте; отрицательного кейса «непустой exitIP, совпадений нет → false» нет.
   **Доказано пробным тестом в копии** (`gap_test.go`, не в репозитории):
   - с мутантом: `--- FAIL: TestIsBlockedNegativeExitIP ... =true, want false`, `rc=1` (RED);
   - после отката: `ok github.com/OTumanov/ocvpn/internal/quarantine`, `rc=0` (GREEN).
   Ветка достижима, код не мёртвый → кандидат в новый тест (П1).
2. **`cache.go:236 0 -> 1` — эквивалентный мутант.** `time.Unix(e.TS, 0)` →
   `time.Unix(e.TS, 1)` сдвигает метку на 1 наносекунду; `ts.Before(cutoff)`
   от этого не меняется ни в одном тесте. Поведение TTL покрыто
   (`TestCacheReadFreshTTL`: «old entry filtered by TTL»). Покрытие пакета 100%.
   Вывод: не пробел тестов, а ограничение оператора мутатора (наносекундный
   аргумент времени) — тест «на границе TTL с точностью до наносекунды» не имеет
   смысла.
3. **`xray/manager.go:172` — мёртвый код.** `p.waited = true` встречается в
   `Stop` (115), `Wait` (172), `stop` (200), но поле `waited` нигде не читается
   (`grep -rn 'waited'` по дереву: только объявление и 3 записи + старый evidence-файл).
   Мутант наблюдаемо эквивалентен. Вывод: удалить поле/присваивания либо
   заставить `Stop` учитывать его при повторном `Wait` (кандидат в чистку, не в тест).
4. **`ocvpn.sh hosts_setup` дедуп — нет теста.** Все существующие прогоны дают
   один результат с мутантом: идемпотентность (`stub.example` ровно 1) обеспечивается
   предварительным удалением старого блока, а не awk-дедупом. Дубликаты возможны
   только если `expanded_domains` вернул один домен дважды/один IP повторно —
   такого кейса нет ни в `cov-subs-routes`, ни в `cov-ct`, ни в `cov-edge`.
5. **`ocvpn.sh setup_routes_linux` предчистка — нет теста.** Тесты мокают
   `iptables` в функцию-логгер (`printf 'ipt %s\n'`), `-F`/`-A` не считаются и не
   сверяются с состоянием цепи; повторный setup без предчистки оставил бы дубли
   правил, но ни одна проверка этого не ловит. Ковередж `ocvpn.sh` 95.4% при этом
   не страдает (удалённая строка просто исчезает из числа исполняемых).
6. **`cmd/ocvpn-probe/main.go:411` фильтр порта — нет теста.**
   `TestFilterUsableOutboundsDropsFixtures` покрывает только пустой `id`
   (vless) и битый JSON; кейсов `port=0`, `port>65535`, пустой `address` нет,
   поэтому `<= 0` → `< 0` не убивается.

## Пробелы (поведения без тестов — кандидаты в новые тесты)

1. **Карантин:** `List.IsBlocked(host, port, exitIP)` с непустым несовпадающим
   `exitIP` → `false` (защита от того, чтобы карантинить всё подряд).
2. **Фильтр конфига:** `filterUsableOutbounds` — `port=0` (отсутствующий порт),
   `port=65536`, пустой `address`; сейчас фильтруется только пустой UUID и битый JSON.
3. **/etc/hosts:** дедуп записей в `hosts_setup` при повторяющихся доменах/IP
   в одном вызове (`awk '!seen[$0]++'`).
4. **Маршруты:** идемпотентность `setup_routes_linux` — предчистка цепи
   `OPENCODE_VPN` перед повторным созданием (мок iptables должен считать `-F`
   при втором вызове / отсутствие дублей `-A`).
5. **Покрытие `cmd/ocvpn-probe`:** 4 непокрытых сайта — `main.go:38` (`debugf`,
   ×2) и `main.go:381` (`parseURIHostPort`, ×2); пакет 92.1% при гейте 90%.
6. **Мёртвый код:** `xray.Process.waited` (write-only) — кандидат на удаление,
   а не на тест.
7. **Окружение:** `tests/cov-probe-e2e.sh` в копии без `.git` падает на
   `git show HEAD:ocvpn.sh` (`FAIL: не извлекли ocvpn.sh`) — одинаково и без
   мутанта, к мутациям отношения не имеет; в полном прогоне это единственный `rc=1`.

## 3–5 приоритетных тестов, которые надо добавить

1. **`TestIsBlockedNegativeExitIP`** (`internal/quarantine`) — непустой `exitIP`,
   совпадений нет → `false`. Уже написан и проверен в копии: RED на мутанте
   `102 == -> !=`, GREEN на оригинале. Убивает единственного Go-survivor в
   карантине.
2. **`TestFilterUsableOutboundsPortBounds`** (`cmd/ocvpn-probe`) — outbounds с
   `port=0`, `port=65536`, пустым `address` отбрасываются; валидный `port=443`
   остаётся. Убивает мутант `411 <= -> <`.
3. **`hosts_setup: дедуп`** (bash, `tests/cov-subs-routes.sh`) — `OPENCODE_DOMAINS`
   с повторяющимся доменом и `resolve_ipv4` с повторяющимся IP → в `$HOSTS_FILE`
   ровно одна строка на пару. Убивает bash-мутант дедупа.
4. **`setup_routes_linux: предчистка`** (bash, `tests/cov-subs-routes.sh`) —
   iptables-мок пишет вызовы; после второго `setup_routes_linux` ожидается
   `-F OPENCODE_VPN` (flush до `-N`/`-A`). Убивает bash-мутант предчистки.
5. **`parseURIHostPort`/`debugf`** (`cmd/ocvpn-probe`) — закрыть 4 uncovered
   сайта и поднять пакет с 92.1% до 100% (критический входной парсер пути xray).

## Покрытие (гейт)

Команда `bash tests/coverage.sh` на чистой копии (после отката всех мутантов):

```
Тесты суммарно: PASS=1343 FAIL=0
COVERAGE ocvpn.sh: 1740/1823 = 95.4%
GO_PKG cmd/ocvpn-probe: 163/177 = 92.1% (threshold 90%) OK
GO_PKG internal/cache: 98/98 = 100.0% (threshold 100%) OK
GO_PKG internal/orchestrator: 151/151 = 100.0% (threshold 100%) OK
GO_PKG internal/ports: 15/15 = 100.0% (threshold 100%) OK
GO_PKG internal/probe: 106/106 = 100.0% (threshold 100%) OK
GO_PKG internal/quarantine: 42/42 = 100.0% (threshold 90%) OK
GO_PKG internal/xray: 139/139 = 100.0% (threshold 100%) OK
COVERAGE go: 980/995 = 98.5%
cov-probe-e2e.sh → rc=1, Итог: PASS=16 FAIL=0   (env: в копии нет .git)
```

Итог гейта: общий Go 98.5% ≥ 90%; критические пакеты (cache/orchestrator/ports/
probe/xray/quarantine) 100%; bash 95.4% ≥ 95%. Единственный ненулевой rc —
`cov-probe-e2e.sh` по environmental-причине (воспроизведён и на чистой копии до
любых мутаций).

## Доказательность (ключевые команды)

- База Go: `go test ./...` → `rc=0`, 11 пакетов `ok`.
- Точечный прогон (пример): `mutator --test-command 'go test ./...' --lines 93 internal/orchestrator/orchestrator.go`
  → `KILLED internal/orchestrator/orchestrator.go:93 >= -> >`, `rc=0`.
- Survivor (пример): `mutator --test-command 'go test ./...' --lines 102 internal/quarantine/quarantine.go`
  → `KILLED ... 102 != -> ==`, `KILLED ... 102 && -> ||`,
  `SURVIVED internal/quarantine/quarantine.go:102 == -> !=`, `rc=3`.
- Bash-kill (пример): мутант фильтра класса → `bash tests/cov-probe-integration.sh`
  → `FAIL: quarantine: host h1.example` … `Итог: PASS=43 FAIL=7`, `rc=1`.
- Пробел подтверждён: `go test ./internal/quarantine/ -run TestIsBlockedNegativeExitIP`
  → RED (`=true, want false`, rc=1) с мутантом / GREEN (`ok`, rc=0) без него.
- Откат: `diff -rq <repo> /tmp/opencode/ocvpn-mut` — расхождений по коду нет
  (лишний только `gap_test.go` в копии); `git status` репозитория не менялся.

## PLANBOARD/LOG/SKILLS/SLOTS

- **SLOTS:** 1 (один субагент, read-only аудит мутаций; код/сервис/iptables не менялись).
- **SKILLS:** `ub-mode` (прочитан и применён: минимальный объём, один мутант за
  раз, evidence командами, без «while I'm here»; статус `status.json` не трогался).
- **PLANBOARD:**
  - [x] Прочитать ub-mode и разметить критические файлы.
  - [x] Подготовить изолированную копию в `/tmp/opencode/ocvpn-mut` и снять базовые прогоны.
  - [x] Прогнать 19 Go-мутантов точечно (orchestrator/ports/quarantine/probe/cache/main/xray).
  - [x] Прогнать 4 bash-мутанта на копии `ocvpn.sh` (setup/cleanup/hosts/quarantine-from-report).
  - [x] Разобрать 6 survivors (включая доказательство пробным тестом для quarantine).
  - [x] Снять покрытие и записать отчёт `docs/review/mutation-audit.md`.
- **LOG:**
  - Копия: `tar` без `.git/target/dist`; база `go test ./... rc=0`, cov-edge 57/0,
    cov-subs-routes 125/0, cov-probe-integration 50/0.
  - `mutator --scan` по 6 Go-файлам → выбраны строки по критичному поведению
    (ранняя остановка/волна 2/порт-патч, TTL/матч карантина, 403/451/000/TLS,
    версия/дедуп кэша, фильтр outbounds, Setpgid/Wait/readiness); полный свип
    не запускался, всегда `--lines` или ручная правка одной строки.
  - Killed 21, survived 6: quarantine `102 == -> !=` (нет негативного exitIP-кейса,
    доказано RED/GREEN пробным тестом в копии), cache `236 0 -> 1` (эквивалентный
    наносекундный мутант), xray `172 waited` (write-only поле, мёртвый код),
    main `411 <= -> <` (нет port=0), `hosts_setup` дедуп и `setup_routes_linux`
    предчистка (bash-тесты не наблюдают дубликаты/-F).
  - Bash-мутанты откатывались `cp` из orig; Go-мутанты откатывал сам mutator
    (overlay). Итоговый `diff -rq` подтвердил чистоту копии.
  - Хост не трогал: ни одной команды с iptables/pfctl/systemctl/pkill; только
    `go test`, `bash tests/*.sh`, `mutator`, `git status/diff` (read-only).
