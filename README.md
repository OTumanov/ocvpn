# ocvpn

Прозрачная маршрутизация эндпоинтов [opencode](https://opencode.ai) и провайдеров
моделей через VLESS-VPN. Весь остальной трафик хоста не затрагивается.

**Текущая версия: v1.7.3 — сбалансированный демон.**

## Что нового в v1.7.3

- **Автосброс старых соединений после активации/ротации.** После применения
  маршрутов ocvpn несколько раз (5/20/45 с) добивает соединения opencode,
  которые успели открыться напрямую в окне перестройки iptables.
  Настройка: `OCVPN_RESET_LOOP="5 20 45"`.
- **Вотчдог реагирует на HTTP 451 и `Access denied by security policy`** —
  гео/политический блок больше не висит молча, нода уходит в карантин.

## Что нового в v1.7.2

- **`--status` показывает реальный пул** запущенного демона (самый свежий
  `nodes.json`), а основной xray больше не считается «probe-xray».

## Что нового в v1.7.2

- **Второй публичный источник по умолчанию:** добавлен
  `vless-splate-configs-country` к существующему fallback-источнику;
  оба используются, если своя подписка не задана.

## Что нового в v1.7.2

- **Секреты в логах.** Лог `0600`, ссылки подписок маскируются (`схема://хост/…`);
  токен подписки больше не попадает в `ps aux` при `sudo` (передаётся через
  `OCVPN_SUBS_URL` + `--preserve-env`).
- **`OCVPN_MODEL_PROBE=0`.** Отключает чтение `auth.json`/`opencode.db` и ping
  free-моделей opencode.
- **Сеть.** Прозрачный inbound слушает `127.0.0.1:12345` (REDIRECT работает),
  `stop_all` убивает только свой процесс, а не `vim/ssh ocvpn`.
- **Ротация.** Карантин старых нод ставится только после успешной пересборки пула;
  при неудаче старый пул остаётся рабочим.
- **Статус.** `--status` показывает `пул: N нод`, `probe-xray`, `вотчдоги`
  (только процессы текущего пользователя).
- **Релиз.** `UMask=0077`, logrotate в `.deb`, тесты покрытия ≥95%.

## Что нового в v1.6.0

- **Сбалансированный демон (по умолчанию).** Одним процессом xray держится пул из
  **3–7** валидированных нод; `burstObservatory` + `balancers` (`leastPing`) дают
  мгновенный failover: мёртвая нода исключается без рестарта. Пул собирается с
  проверкой каждой ноды по целевой probe (`api.opencode.ai`). Если валидных нод
  меньше 3 — безопасный откат на одиночный ключ.
- **Подписки из Telegram (только чтение).** Бот читает **закреплённое сообщение**
  канала (`getChat` → `pinned_message.rich_message`), парсит ссылки на подписки,
  дедуплицирует и сливает с постоянной подпиской. Опрос раз в 10 мин по хэшу.
- **Самообновление и рефреш в цикле.** Демон сам пересобирает пул (refresh
  подписок), сам обновляет подписки из Telegram и сам обновляет себя из GitHub.
- **Вотчдог лимитов стартует вместе с сервисом** (`OCVPN_ENABLE_WATCH=1` в юните):
  IP-лимит или геоблок → пересборка пула на новые ноды.
- **Страновой фильтр пула.** При сборке у каждой ноды проверяется exit-страна
  (`ipinfo.io`): ноды из `OCVPN_BLOCKED_COUNTRIES` (по умолчанию `RU,BY`) в пул
  не берутся — opencode отдаёт из них «This model is not available in your
  country». Проверка только по имени ноды (`ru_filter`) такие ключи пропускает:
  у московской ноды в тесте не было метки страны.
- **Zero-gap (опционально).** Динамическая замена нод через Xray HandlerService
  (`ado`/`rmo`) без рестарта xray — включается только для `roundRobin`.
- Быстрый старт: холодный запуск не блокируется на Telegram/merge; они
  подтягиваются первым тиком уже после активации.

## Зачем

Free-тариф opencode/zen/go лимитируется **по IP**: смена выходного IP сбрасывает
лимит. ocvpn заворачивает через VPN **только** трафик к эндпоинтам opencode и
провайдеров, держит пул рабочих нод и умеет ротировать IP при лимитах.

## Как работает (v1.6.0)

**Режимы:**

- **Balanced (по умолчанию, `OCVPN_BALANCE=1`).** Скачивает подписку, отбирает
  валидные ноды (пинг + проверка `api.opencode.ai` + карантин), поднимает их в одном
  xray-конфиге с `burstObservatory` и `balancers` (`leastPing`). Отдельные
  подписки из Telegram подмешиваются после старта. При падении ноды трафик сразу
  уходит через живые; при плановом refresh/лимите — короткий рестарт xray
  (пока старый пул ещё работает).
- **Single (legacy, `OCVPN_BALANCE=0` или `--single`).** Классический ocvpn: один
  рабочий ключ, ротация по лимиту.

**Google-pool.** Отдельный пул для `google.com` (`OCVPN_GOOGLE_POOL`, по умолчанию 3):
ноды проверяются по `https://www.google.com/generate_204`, а трафик к `*.google.com`
маршрутизируется через отдельный балансер `google` (`balancerTag`), остальной трафик —
через основной `balanced`. Правило `domainSuffix: ["google.com"]` добавляется в routing
только при наличии google-нод.

**Цикл демона:**

| Задача | Интервал | Что делает |
|---|---|---|
| health нод | ~30s | `burstObservatory` внутри xray (без рестарта) |
| Telegram pinned | 600s | `getChat` → хэш; изменилось → обновить `dynamic_subs` и пул |
| refresh подписок | 1800s | перекачать постоянную + динамические, пересобрать пул |
| self-update | 86400s | проверить новую версию GitHub и обновиться |
| вотчдог лимитов | постоянно | ловит IP-лимит в логе opencode → пересборка пула |

**Egress для Telegram и подписок:** сначала **direct**, при ошибке — через текущий
SOCKS/ноды, с ретраями. Бутстрап: пока нод нет, работает direct + постоянная
подписка.

**Только** трафик к эндпоинтам из списка на порту 443 идёт через VPN, всё
остальное — напрямую.

## Эндпоинты

Домены форсируются в `/etc/hosts` (IPv4, без AAAA) и попадают в цепочку iptables
NAT `REDIRECT` → xray → VPN. По умолчанию туннелируются:

**Инфраструктура opencode:** `opencode.ai` (auth/console, Zen `/zen/v1`, Go
`/zen/go/v1`), `api.opencode.ai`, `models.opencode.ai`, `app.opencode.ai`, `opncd.ai`.

**Провайдеры моделей:**

| Провайдер | Домены |
|---|---|
| OpenRouter | `openrouter.ai`, `www.openrouter.ai` |
| OpenAI / ChatGPT | `api.openai.com`, `chatgpt.com`, `chat.openai.com`, `platform.openai.com`, `auth.openai.com` |
| Google Gemini | `generativelanguage.googleapis.com`, `gemini.google.com`, `aistudio.google.com`, `ai.google.dev` |
| xAI / Grok | `api.x.ai`, `grok.com`, `x.ai` |
| NVIDIA Inference | `integrate.api.nvidia.com` |
| ZenMux | `zenmux.ai` |

> **Не** туннелируются (ходят напрямую, `DIRECT`): `api.deepseek.com`, `ollama.com`,
> `api.ollama.com`.

### Свой хост

```bash
ocvpn --add-host example.com   # завести домен через VPN
ocvpn --hosts                  # показать итоговый список доменов
ocvpn --rm-host example.com    # убрать домен
```

Список хранится в `~/.config/ocvpn/hosts` и применяется сразу, если VPN активен.
`*.ДОМЕН` — сайт и все поддомены (из CT-логов).

## Установка

### Из GitHub Release (рекомендуется)

```bash
# вариант 1: gh CLI
gh release download v1.7.2 -R OTumanov/ocvpn --pattern 'ocvpn-*.deb'
sudo dpkg -i ocvpn-1.7.2-all.deb

# вариант 2: прямой URL
curl -L -o ocvpn-1.7.2-all.deb \
  https://github.com/OTumanov/ocvpn/releases/download/v1.7.2/ocvpn-1.7.2-all.deb
sudo dpkg -i ocvpn-1.7.2-all.deb

sudo systemctl enable --now ocvpn     # запустить демон
```

Релиз: <https://github.com/OTumanov/ocvpn/releases/tag/v1.7.2> (ассеты
`ocvpn-1.7.2-all.deb` и `SHA256SUMS`). Копия деба также лежит в репозитории:
`release/ocvpn-1.7.2-all.deb`.

`postinst` включает сервис, ставит команду `/ocvpn` в opencode и предлагает
установить opencode, если его нет.

### Из исходников

```bash
git clone git@github.com:OTumanov/ocvpn.git
cd ocvpn
sudo cp ocvpn.sh /usr/local/bin/ocvpn && sudo chmod 755 /usr/local/bin/ocvpn
sudo ocvpn --install-opencode-command
sudo systemctl enable --now ocvpn
```

### macOS (legacy)

```bash
bash packaging/macos/install.sh    # CLI + OCVPN.app + LaunchDaemon
```

### Через агента

Отдай агенту фразу — он прочитает [`AGENTS.md`](AGENTS.md) и всё поставит:

```
Установи ocvpn для этого хоста по инструкции:
https://github.com/OTumanov/ocvpn/blob/main/AGENTS.md
```

## Быстрый старт и проверка

```bash
sudo systemctl enable --now ocvpn
ocvpn --status                         # ключ, порты, маршруты, вотчдог
ocvpn --version                        # ocvpn 1.7.2
```

Проверить, что трафик реально идёт через VPN:

```bash
# exit IP через SOCKS (должен отличаться от прямого)
curl -s https://api.ipify.org
curl -s --proxy socks5h://127.0.0.1:10808 https://api.ipify.org

# целевой эндпоинт отвечает через балансер
curl -s -o /dev/null -w '%{http_code}\n' \
  --proxy socks5h://127.0.0.1:10808 https://api.opencode.ai

# сколько нод в пуле
cfg=$(ls -t /tmp/opencode-vpn/*/balanced/config.json | head -1)
python3 -c "import json;print([o['tag'] for o in json.load(open('$cfg'))['outbounds']])"
```

Лог демона: `/var/log/ocvpn.log` (systemd), состояние: `~/.local/share/ocvpn/`.

## Сбалансированный демон

Включается по умолчанию (`OCVPN_BALANCE=1`), выключение — `OCVPN_BALANCE=0` или
флаг `--single`.

| Переменная | По умолчанию | Назначение |
|---|---|---|
| `OCVPN_BALANCE_POOL` | `5` | размер пула, зажимается в **3..7** |
| `OCVPN_BALANCE_STRATEGY` | `leastPing` | `leastPing` / `roundRobin` / `leastLoad` |
| `OCVPN_BALANCE_PROBE_URL` | `https://api.opencode.ai` | probe для health/валидации |
| `OCVPN_BALANCE_PROBE_INTERVAL` | `30s` | интервал observatory |
| `OCVPN_API_PORT` | `10085` | локальный порт Xray HandlerService |
| `OCVPN_ZERO_GAP` | `0` | `1` + `roundRobin` → замена нод через API без рестарта |

Поведение:

- пул собирается из **валидированных** нод; карантинные исключаются;
- **<3** валидных нод → откат на одиночный ключ (не остаёмся без VPN);
- при refresh/лимите старый пул работает, пока строится новый; затем короткий
  рестарт xray;
- Telegram-подписки сливаются первым тиком после активации и при изменениях.

## Подписки из Telegram (только чтение)

Демон читает **закреплённое сообщение** канала и берёт оттуда ссылки на подписки
(до 7, «свежие сверху»), дедуплицирует и сливает с постоянной подпиской.

Конфиг (не в git, права 0600):

```bash
# токен бота (тот же бот используется другим сервисом — только чтение!)
sudo sh -c 'printf "%s\n" "<BOT_TOKEN>" > /etc/ocvpn/telegram-bot-token && chmod 600 /etc/ocvpn/telegram-bot-token'

# id канала/супергруппы
sudo sh -c 'printf "%s\n" "OCVPN_TELEGRAM_CHANNEL=<CHANNEL_ID>" > /etc/ocvpn/telegram.env && chmod 600 /etc/ocvpn/telegram.env'
```

> **Важно (read-only).** Бот может быть занят другим сервисом-публикатором. ocvpn
> вызывает **только** `getChat` (читает `pinned_message`). Он **не** вызывает
> `getUpdates`, не отправляет и не редактирует сообщения, не ставит вебхук.

Опрос — раз в 10 мин (`OCVPN_TELEGRAM_POLL`), при изменении хэша pinned пул
пересобирается. Если Telegram недоступен напрямую — запрос идёт через SOCKS/ноды.

## Zero-gap (опционально)

Настоящая замена нод **без рестарта xray** через Xray HandlerService
(blue-green: добавить новые outbound'ы, дождаться, удалить старые):

```bash
OCVPN_BALANCE_STRATEGY=roundRobin OCVPN_ZERO_GAP=1 ocvpn
# или в /etc/default/ocvpn / Environment= юнита
```

Ограничение (проверено): `burstObservatory`/`leastPing` не берёт динамически
добавленные outbound'ы под health-контроль, поэтому zero-gap поддерживается
**только для `roundRobin`**. По умолчанию (`leastPing`) — короткий рестарт xray,
который зато сохраняет непрерывный health-контроль и мгновенный failover.

## Команды

| Команда | Описание |
|---------|----------|
| `ocvpn` | Балансер в foreground (Ctrl-C = стоп + cleanup) |
| `ocvpn --daemon [--watch]` | В фоне (обычно не нужно: сервис уже демон) |
| `ocvpn --balanced` / `--single` | Явно выбрать режим |
| `ocvpn --watch` | Вотчдог лимитов (сервис включает сам) |
| `ocvpn --new-ip` / `--rotate [why]` | Сменить IP сейчас (в balanced — пересборка пула) |
| `ocvpn --restart` | Перезапустить с новым пулом |
| `ocvpn --status` | Состояние: xray, порты, маршруты, ключ, exit IP, карантин, вотчдог |
| `ocvpn --update` | Поставить последнюю версию из GitHub |
| `ocvpn --cleanup` | Снять маршруты и записи `/etc/hosts` |
| `ocvpn --add-host` / `--rm-host` / `--hosts` | Свои домены через VPN |
| `ocvpn --install-opencode-command` | Команда `/ocvpn` в opencode |
| `ocvpn --ensure-opencode` | Найти/предложить установку opencode |

`-sub URL|ФАЙЛ` (алиас `--subs`) — разовый источник подписок в любом месте
командной строки.

## Обновление

Демон проверяет новую версию раз в сутки (`OCVPN_SELF_UPDATE`) и обновляется сам
(скачать → `bash -n` → атомарно заменить → перезапуск). Вручную:

```bash
ocvpn --update
```

`--update` смотрит **release**, **теги** и **main** (`OCVPN_REPO`, по умолчанию
`OTumanov/ocvpn`), берёт максимальную версию. Отключить авто-проверку:
`OCVPN_NO_UPDATE_CHECK=1`.

## Конфигурация

### Переменные окружения

| Переменная | Назначение |
|---|---|
| `OCVPN_BALANCE` | `1` — balanced (по умолчанию), `0` — одиночный ключ |
| `OCVPN_BALANCE_POOL` | размер пула, 3..7 (по умолчанию 5) |
| `OCVPN_BALANCE_STRATEGY` | `leastPing` (дефолт) / `roundRobin` / `leastLoad` |
| `OCVPN_BALANCE_PROBE_URL` | probe для health (дефолт `https://api.opencode.ai`) |
| `OCVPN_BALANCE_PROBE_INTERVAL` | интервал observatory (дефолт `30s`) |
| `OCVPN_ZERO_GAP` | `1` + `roundRobin` → динамическая замена без рестарта |
| `OCVPN_API_PORT` | порт Xray API (дефолт `10085`) |
| `OCVPN_API_SWAP_WAIT` | пауза перед удалением старых нод (дефолт `5`) |
| `OCVPN_TELEGRAM_BOT_TOKEN` | токен read-only бота (или файл `/etc/ocvpn/telegram-bot-token`) |
| `OCVPN_TELEGRAM_CHANNEL` | id канала/супергруппы (или `/etc/ocvpn/telegram.env`) |
| `OCVPN_TELEGRAM_POLL` | период проверки pinned (дефолт `600`) |
| `OCVPN_SUBS_REFRESH` | период refresh подписок (дефолт `1800`) |
| `OCVPN_SELF_UPDATE` | период self-update (дефолт `86400`) |
| `OCVPN_TICK` | тик цикла (дефолт `5`) |
| `OCVPN_ENABLE_WATCH` | автоспавн вотчдога из демона (`1` в сервисе) |
| `OCVPN_SUBS_URL` / `OCVPN_SUBS_FILE` | источник подписок (высший приоритет) |
| `OCVPN_SYS_SUBS_FILE` | системный файл подписки (дефолт `/etc/ocvpn/subs-url`) |
| `OCVPN_USER_HOSTS_FILE` | свои домены (дефолт `~/.config/ocvpn/hosts`) |
| `OCVPN_STATE_DIR` | состояние (дефолт `~/.local/share/ocvpn`) |
| `OCVPN_SKIP_RU` | `0` — не пропускать РФ-ноды по имени |
| `OCVPN_BLOCKED_COUNTRIES` | страны exit-нод, которые не берём в пул (дефолт `RU,BY`) |
| `OCVPN_GEO_QUARANTINE_HOURS` | карантин ноды за геоблок (дефолт `12`) |
| `OCVPN_GOOGLE_POOL` | размер пула google.com для отдельного балансера (дефолт `3`); ноды проверяются по `https://www.google.com/generate_204`, трафик к `*.google.com` идёт через балансер `google` |
| `OCVPN_GOOGLE_PROBE_URL` | URL проверки google-пула (дефолт `https://www.google.com/generate_204`) |
| `OCVPN_MODEL_PROBE` | `1` — проверять доступность free-моделей opencode (ping); `0` — отключить: не читать `auth.json`/`opencode.db` и не делать curl |
| `OCVPN_RESET_LOOP` | задержки повторного сброса соединений opencode после активации (дефолт `5 20 45`, секунды; `0` — отключить) |
| `OCVPN_NO_ELEVATE` | `1` — не перезапускаться через `sudo` |
| `OCVPN_REPO` | GitHub-репо для `--update` |
| `OCVPN_NO_UPDATE_CHECK` / `OCVPN_UPDATE_TTL` | авто-проверка обновлений |
| `OCVPN_COV_MIN` | порог покрытия тестами (дефолт 95) |

### Подписка

Приоритет: `-sub/--subs` > `OCVPN_SUBS_URL` > `~/.ocvpn-subs-url` >
`/etc/ocvpn/subs-url` > встроенный публичный fallback.

```bash
printf '%s\n' 'https://provider.example/sub/TOKEN' > ~/.ocvpn-subs-url && chmod 600 ~/.ocvpn-subs-url
sudo sh -c 'printf "%s\n" "<URL>" > /etc/ocvpn/subs-url && chmod 600 /etc/ocvpn/subs-url'
```

## Порты

| Порт | Назначение |
|------|------------|
| `10808` | SOCKS5 прокси (localhost) |
| `10809` | HTTP прокси (localhost) |
| `10085` | Xray API (HandlerService/RoutingService, localhost) |
| `12345` | Прозрачный прокси (Linux, iptables REDIRECT) |
| `443` | Прозрачный прокси (macOS, `127.0.0.1` + SNI) |

SOCKS5/HTTP/API слушают только `127.0.0.1`.

## Вотчдог лимитов и ротация

Вотчдог читает лог opencode (`~/.local/share/opencode/log/opencode.log`) и при
IP-лимитах (`Rate limit exceeded`, `usage limit reached`, `429` от zen) и при
геоблоке (`This model is not available in your country` из строки уровня ERROR)
запускает ротацию. В balanced-режиме ротация = пересборка пула на новые ноды
без стран из `OCVPN_BLOCKED_COUNTRIES`. Exit-нода геоблока уходит в карантин на
12 ч (`OCVPN_GEO_QUARANTINE_HOURS`). Защита от флэппинга: cooldown 600с
(`OCVPN_ROTATE_COOLDOWN`), максимум 6/час (`OCVPN_ROTATE_MAX_PER_HOUR`).
Текст геоблока, вставленный пользователем в чат (строка `level=INFO`), ротацию
не запускает.

## Тесты

```bash
bash ocvpn-tests.sh      # функциональные (мок iptables/xray/hosts)
bash tests/coverage.sh   # покрытие + гейт OCVPN_COV_MIN (по умолчанию 95)
OCVPN_COV_LIST=1 bash tests/coverage.sh   # список непокрытых строк
```

Кластеры: `cov-converters`, `cov-keys`, `cov-subs-routes`, `cov-status`, `cov-cli`,
`cov-command`, `cov-edge`, `cov-source`, `cov-hardening`, `cov-update`, `cov-regress`,
`cov-final`, а также новые для 1.6.0: `cov-pool`, `cov-balancer`, `cov-api`,
`cov-daemon`, `cov-net`, `cov-telegram`.

`tests/lib.sh` изолирует тесты: `iptables`/`pfctl`/`ss`/`ip`/`pkill` заглушены,
`HOME`/`/etc/hosts`/state — во временных файлах; прогон не влияет на рабочий VPN.
Для покрытия нужен **bash ≥ 4.1** (`BASH_XTRACEFD`).

## Сборка пакетов

```bash
bash packaging/debian/build.sh 1.7.2   # dist/ocvpn-1.7.2-all.deb
bash packaging/macos/build-pkg.sh      # .pkg (только на Mac)
```

## Ограничения и заметки

- **Короткий рестарт xray** при плановом refresh/лимите (balanced, `leastPing`):
  старый пул работает, пока строится новый. Zero-gap — только `roundRobin` + API.
- **Динамические ноды и observatory:** `leastPing` не мониторит outbound'ы,
  добавленные через HandlerService; поэтому dynamic-swap несовместим с `leastPing`.
- **Telegram-бот только для чтения:** никогда не вызывай `getUpdates`/send
  тем же токеном, если им пользуется другой сервис.
- **Существующие соединения:** `iptables nat OUTPUT` ловит только новые; при смене
  IP ocvpn сбрасывает открытые сокеты (`ss -K`, нужен root).
- **Ключи смертны:** если рабочих нод не нашлось (<3) — откат на одиночный ключ.
- **Нет IPv6:** принудительный IPv4 через `/etc/hosts`.
- **Коллатеральный трафик:** домен могут делить с другими сервисами (CDN).

## Что не трогает

- Nginx/проксируемые сайты (80/443 входящие), SSH (22)
- Приватные подсети (`10/8`, `192.168/16`, `172.16/12`), Docker-сети
- Трафик к провайдерам из «DIRECT» (deepseek, ollama)

## Зависимости

- `curl`, `python3`, `unzip`; Linux: `iptables` (+ `iproute2`/`ss`)
- Root — для iptables, установки xray и сброса соединений `ss -K`
- Linux (iptables REDIRECT) или macOS (`/etc/hosts` → `127.0.0.1:443`)

## Лицензия

MIT
