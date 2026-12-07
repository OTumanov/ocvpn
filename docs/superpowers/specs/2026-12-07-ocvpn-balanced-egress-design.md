# ocvpn: balanced egress (hot failover + balancing)

Status: draft for approval
Date: 2026-12-07
Author: Oleg I. Tumanov (with opencode)

## Intent / why

ocvpn сейчас выбирает **один** рабочий ключ и держит одно соединение. При падении
ноды он заново перебирает пул — это простой и иногда долгий путь, а во время
перебора трафик простаивает. Нужен режим, где несколько проверенных нод уже
находятся в одном процессе xray, фоном проверяются, и трафик мгновенно уходит
через живые; плюс балансировка по стратегии (round-robin) для распределения
нагрузки/выходных IP.

Этот контур будет egress-слоем для системы мониторинга новостей (коллекторы в
Docker ходят в X/Reddit/Google через прокси), поэтому он должен быть демоном,
стабильным и с доказательными тестами.

## Goals

- **Демон, который всегда работает**: systemd `Restart=always`, внутренний цикл
  обновления и готовность к падениям нод/подписок/сети.
- **Источники подписок:** одна постоянная (env/файл) + динамический список новых
  подписок из Telegram-канала; дедуп, валидация, слияние в пул.
- Режим `--balanced`: N проверенных нод в одном xray-конфиге.
- Фоновый health-check (`burstObservatory`) — без «перебора вслепую».
- Мгновенный failover: мёртвая нода исключается балансером без рестарта xray.
- Стратегии: `leastPing` (дефолт; балансер включён всегда, opencode и коллекторы), `roundRobin`, `leastLoad` (переключаемо).
- Сохранить всё существующее: RU-фильтр, пинг, `generate_204`, geo-check,
  карантин, прозрачную маршрутизацию (iptables/pf), watchdog/ротацию, `--daemon`.
- Пакетная сборка (`.deb` + macOS tarball) и релиз.

## Non-goals

- Реальный трейдинг/ордера — не здесь.
- Динамическое добавление/удаление outbound'ов через Xray API — этап B, не v1.
- Переписывание ocvpn на Go — не v1.

## Anti-goals

- Разрыв соединений при смене набора нод в штатном failover.
- Регресс покрытия ниже 95% и падение существующих тестов.
- Секреты/ключи в git.

## Constraints

- ocvpn — bash; Mac + Linux; xray >= 26.10 (есть `observatory`,
  `burstObservatory`, `balancers`).
- Тесты: `ocvpn-tests.sh` + `tests/cov-*.sh` под гейтом 95%.
- Лицензия MIT; релиз в `OTumanov/ocvpn`.

## Approaches considered

1. **Кастомный hot-standby в bash** (держать второе соединение, подменять при
   падении). Хрупко: гонки, ручной health-check, дублирование того, что умеет
   xray. Отклонено.
2. **Xray-native: N outbounds + `burstObservatory` + `balancers`** (выбрано).
   Фоновая проба каждой ноды, стратегия, авто-исключение мёртвых, failover без
   рестарта. Минимальные изменения: новый эмиттер конфига + режим.
3. **Отдельный Go-egress**. Чисто, но переписывать подписку/парсеры/карантин/
   роутинг. Отклонено для v1.

Выбран вариант 2.

## Design

### Env / flags

- `--balanced` — включить режим (или `OCVPN_BALANCE=1`).
- `OCVPN_BALANCE_POOL` — размер пула N, **3..7** (дефолт 5; вне диапазона
  зажимается).
- `OCVPN_BALANCE_STRATEGY` — `leastPing` (дефолт) | `roundRobin` | `leastLoad`;
  неизвестное значение → `leastPing`. Балансер включён всегда; выключение — `OCVPN_BALANCE=0` (аварийный откат на одиночный ключ).
- `OCVPN_BALANCE_PROBE_URL` — URL health-check. Дефолт — **реальная цель**
  (`https://api.opencode.ai`; для трейдер-egress ставится Telegram/X/Google).
  Сверху — app-level ретраи (direct → прокси → другая нода), т.к. ноды флапают
  по направлениям.
- `OCVPN_BALANCE_PROBE_INTERVAL` — интервал (дефолт `30s`).

### Новые функции

- `emit_balanced_config <nodes_json_file> <tmpdir>` — чистая функция: берёт JSON
  массив outbound-объектов (`tag: node-1..N`) и пишет `config.json` с:
  - inbounds (socks/http/transparent) — как в `emit_xray_config`;
  - `outbounds` = N нод + `direct`;
  - `burstObservatory` (`subjectSelector: ["node-"]`, `pingConfig.destination`);
  - `routing.balancers`: `{tag: "balanced", selector: ["node-"], strategy}`;
  - `routing.rules`: приватные IP → `direct` (первым), затем
    `{type: field, network: tcp,udp, balancerTag: "balanced"}`.
- `build_balanced_nodes <subs_file> <tmpdir>` — отбирает до N валидных нод
  (ping + `generate_204` + geo-check + карантин), для каждой через
  `uri_to_xray` пишет временный конфиг, извлекает `outbounds[0]`, перенумеровывает
  тег в `node-K`, складывает в `nodes.json`. Ошибки ноды — пропуск.
- `run_balanced` — собирает пул, эмитит конфиг, стартует xray, вызывает
  `activate_current`, `supervise`.

### Поток

```
fetch_subscription
  -> candidate_pool (RU-фильтр)
  -> ping + validate (generate_204, geo, quarantine) до N
  -> build_balanced_nodes -> nodes.json
  -> emit_balanced_config -> config.json
  -> xray run (daemon) -> setup_routes -> supervise
```

Failover обеспечивает xray: `burstObservatory` метит ноды, `balancer` их
исключает. Рестарт xray нужен только для смены самого набора нод (обновление
подписки/карантин), не для падения одной ноды.

### Daemon lifecycle (always-on, self-update, subs pull)

Демон крутит тик `OCVPN_TICK` (дефолт 5s) и независимые задачи по интервалам:

| Задача | Интервал | Что делает |
|---|---|---|
| supervise xray | постоянно | упал xray → перезапуск/пересборка конфига |
| health нод | ~30s | `burstObservatory` внутри xray (без рестарта) |
| Telegram pinned | `OCVPN_TELEGRAM_POLL` (600s) | `getChat` → хэш pinned; изменился → обновить `dynamic_subs` и пересобрать пул |
| re-pull подписок | `OCVPN_SUBS_REFRESH` (1800s) + по изменению pinned | скачать постоянную + динамические подписки, слить, пересобрать пул |
| replenish пула | при выбывании ноды + `OCVPN_POOL_REFRESH` | добрать запасные ноды (готовые), не дожидаясь полного рестарта |
| self-update | `OCVPN_SELF_UPDATE` (86400s) | проверить новую версию → скачать → `bash -n` → атомарно заменить → re-exec, туннель переживает |

**Egress для Telegram и подписок:** Telegram и некоторые подписки не всегда
доступны напрямую. Каждый запрос (getChat, скачивание подписок) идёт по цепочке:
сначала **direct**, при ошибке — через **текущий SOCKS балансера**
(127.0.0.1:10808/10809) и запасные ноды, с ретраями. Бутстрап: пока ни одной ноды
нет, работает direct + постоянная подписка.

Пересборка пула = новый `nodes.json` + `emit_balanced_config` + рестарт xray
(короткий разрыв, поэтому редко). Падение одной ноды рестарт НЕ требует —
балансер/observatory уводят трафик. Self-update идёт только после проверки
новой версии и валидации; при ошибке остаётся текущая.

**Запас нод (zero-gap):** в конфиг кладём до максимума (**7**) нод, балансер
держит только здоровые; выбывшая мгновенно заменяется уже загруженной запасной
(observatory/leastPing). Фоновый replenish дозаливает свежие ноды заранее. Выбрано
**A+B**: v1 — предзагрузка запаса (смерти закрываются без рестарта); затем
Xray HandlerService (AddOutbound/RemoveOutbound) для добавления/удаления нод
на лету — полный zero-gap без рестарта при пополнении.

**Ограничение B (проверено live):** `burstObservatory`/`leastPing` **не берёт**
outbound'ы, добавленные через HandlerService, под health-контроль — после
API-swap balancer выбирать нечего (`bi`: пустой Selects, трафик 000). Поэтому
zero-gap через API включается **только** при `roundRobin` + `OCVPN_ZERO_GAP=1`;
иначе (дефолт, `leastPing`) — пересборка с коротким рестартом xray.

**Rate limit (выбрано C):** при лимите пересобираем весь пул (re-pull подписок,
новые 3–7 нод) с cooldown и временным исключением недавно использованных, чтобы
не крутиться по тем же IP.

### Daemon и динамические подписки

- Демон: `ocvpn --daemon --balanced` под systemd (`Restart=always`,
  `RestartSec`), внутри — держатель xray + цикл обновления пула.
- Постоянная подписка: существующие `~/.ocvpn-subs-url` / `/etc/ocvpn/subs-url`.
- Динамические подписки из Telegram: отдельный файл состояния
  `$OCVPN_STATE_DIR/dynamic_subs` — список URL, накопленный из канала.
  Периодически (и по новому сообщению) обновляется, дедуп по URL, затем
  сливается с постоянной подпиской перед сборкой пула.
- **Только чтение.** Бот уже используется другим сервисом для публикации, поэтому
  мы НЕ шлём сообщения, НЕ правим вебхук и НЕ вызываем `getUpdates` (он бы
  конфликтовал с публикующим сервисом и съедал offset). Единственный вызов —
  `getChat`, из него читаем `pinned_message.text`. Это read-only и не влияет на
  доставку апдейтов.
- Переменные: `OCVPN_SUBS_REFRESH` (дефолт 300s),
  `OCVPN_TELEGRAM_BOT_TOKEN` (файл `/etc/ocvpn/telegram-bot-token`, 0600),
  `OCVPN_TELEGRAM_CHANNEL` (id/@username). Секреты — только `/etc/ocvpn/`, не в git.
- Формат источника (проверено на живом канале `Coonfig`, id `-100…` (в /etc/ocvpn/telegram.env)):
  закреплённое сообщение — `rich_message` с блоками; до 7 `https://`-ссылок на
  подписки (bit.ly / raw.githubusercontent.com / owpn-key.duckdns.org).
  Парсер рекурсивно собирает из `rich_message` все `https://`/`vless://`/…,
  дедуп по URL, пишет в `dynamic_subs`. Порядок сохраняем («свежие сверху»).
- `getChat` с ботом требует числовой id супергруппы; храним в
  `/etc/ocvpn/telegram.env` (`OCVPN_TELEGRAM_CHANNEL=-100…`), 0600.

### Доступ из Docker

Выбрано **A**: коллекторы в `network_mode: host` ходят на `127.0.0.1:10808`
(socks) / `127.0.0.1:10809` (http). Меньше точек отказа (loopback всегда есть,
нет зависимости от docker-bridge IP, нет лишнего хопа). Безотказность —
systemd `Restart=always` + запас нод в балансере. Изоляция (B) — позже при
необходимости.

## Testing strategy (TDD + evidence)

- **Unit (RED→GREEN):** `emit_balanced_config` — валидный JSON, число/теги
  outbounds, наличие `burstObservatory`, стратегия/селектор, balancer-правило,
  сохранение private→direct, дефолт/override/невалидная стратегия.
- **Regression:** `emit_xray_config` без балансера остаётся прежним; весь
  `tests/run.sh` зелёный; покрытие >= 95%.
- **Evidence (E2E, гейт `OCVPN_E2E=1`):** конфиг с 1 мёртвой + живыми нодами из
  `OCVPN_E2E_NODES`; доказать артефактами, что:
  1. `curl --proxy socks5h://… generate_204` → 204 (failover вокруг мёртвой);
  2. серия запросов даёт >= 2 разных exit IP (round-robin);
  3. время первого успешного ответа после старта < порога.
  Пропускается в обычном прогоне (нет сети/ключей).

## Packaging / release

- `packaging/debian/build.sh` → `.deb`; macOS tarball.
- Тег версии `v1.6.0` (или patch), push в `OTumanov/ocvpn`; артефакты — в
  GitHub Release. Публикация только по явной команде.

## Open items

- Провайдер: лимит одновременных сессий на подписку → влияет на N.
- Этап B: динамика через Xray HandlerService (карантин/ротация без рестарта).
- Публикация релиза: локальный `gh` не залогинен; вариант — GitHub Actions на
  тег (собирает и прикрепляет артефакты) либо логин пользователя.
