# AGENTS.md — как агенту установить и обслуживать ocvpn (v1.7.3)

Этот репозиторий — **ocvpn**: прозрачный VPN, который заворачивает через туннель
ТОЛЬКО трафик к эндпоинтам opencode и провайдеров моделей (opencode.ai,
openrouter.ai, chatgpt/openai, gemini, grok, nvidia, …). Остальной хост не
трогается.

Начиная с **1.6.0** по умолчанию работает **сбалансированный демон**: пул 3–7
валидированных нод, `leastPing`, сам обновляет подписки (включая закреплённое
сообщение Telegram), сам обновляется и держит вотчдог лимитов.

Репозиторий: `https://github.com/OTumanov/ocvpn`.

## 0. Проверь окружение (никакого интерактивного sudo!)

```sh
uname -s                 # Linux | Darwin
id -u                    # 0 = root
command -v systemctl
command -v opencode
command -v curl python3
```

Права: если `id -u` = 0 — работай напрямую; иначе `sudo -n true` (passwordless).
Если прав нет — только read-only команды + инструкции пользователю. Интерактивный
`sudo` не вызывай (зависнет).

## 1. Установка

### Linux (Debian/Ubuntu, systemd) — из GitHub Release (рекомендуется)

```sh
gh release download v1.7.3 -R OTumanov/ocvpn --pattern 'ocvpn-*.deb'
sudo dpkg -i ocvpn-1.7.3-all.deb
sudo systemctl enable --now ocvpn
```

Или прямой URL:

```sh
curl -L -o ocvpn-1.7.3-all.deb \
  https://github.com/OTumanov/ocvpn/releases/download/v1.7.3/ocvpn-1.7.3-all.deb
sudo dpkg -i ocvpn-1.7.3-all.deb
sudo systemctl enable --now ocvpn
```

`postinst` включает сервис, ставит команду `/ocvpn` и предлагает поставить
opencode. Юнит уже содержит `Environment=OCVPN_ENABLE_WATCH=1` и
`Restart=on-failure`.

### Из исходников

```sh
sudo cp ocvpn.sh /usr/local/bin/ocvpn && sudo chmod 755 /usr/local/bin/ocvpn
sudo ocvpn --install-opencode-command
sudo systemctl enable --now ocvpn
```

### macOS (legacy)

```sh
sudo bash packaging/macos/install.sh
```

## 2. Подписка (постоянная)

Без своей подписки берётся встроенный публичный fallback (чужой). Своя:

```sh
# системная (для сервиса под root)
sudo sh -c 'printf "%s\n" "<URL-подписки>" > /etc/ocvpn/subs-url && chmod 600 /etc/ocvpn/subs-url'
# либо пользовательская
printf '%s\n' "<URL-подписки>" > ~/.ocvpn-subs-url && chmod 600 ~/.ocvpn-subs-url
```

## 3. Подписки из Telegram — ТОЛЬКО ЧТЕНИЕ

Демон читает **закреплённое сообщение** канала (`getChat` → `pinned_message`),
парсит ссылки на подписки и сливает с постоянной. Бот может использоваться
**другим сервисом-публикатором**, поэтому:

- **разрешено:** только `getChat` (read-only);
- **запрещено:** `getUpdates`, `sendMessage`, `editMessage`, `setWebhook` — это
  ломает публикующий сервис/съедает offset.

```sh
sudo sh -c 'printf "%s\n" "<BOT_TOKEN>" > /etc/ocvpn/telegram-bot-token && chmod 600 /etc/ocvpn/telegram-bot-token'
sudo sh -c 'printf "%s\n" "OCVPN_TELEGRAM_CHANNEL=<CHANNEL_ID>" > /etc/ocvpn/telegram.env && chmod 600 /etc/ocvpn/telegram.env'
```

Токен/канал — **никогда** в git. Опрос — раз в 10 мин (`OCVPN_TELEGRAM_POLL`),
по изменению хэша pinned. Если Telegram недоступен напрямую — идёт через
SOCKS/ноды.

## 4. Запуск и проверка

```sh
sudo systemctl enable --now ocvpn
ocvpn --version                 # ocvpn 1.7.3
ocvpn --status                  # ключ balanced-N, порты, маршруты, вотчдог
ocvpn --hosts                   # домены через VPN
```

Критерий успеха (проверять фактически):

```sh
# целевой эндпоинт отвечает через балансер
curl -s -o /dev/null -w '%{http_code}\n' --proxy socks5h://127.0.0.1:10808 https://api.opencode.ai   # 200
# exit IP отличается от прямого
curl -s --proxy socks5h://127.0.0.1:10808 https://api.ipify.org
# в конфиге >=3 нод
cfg=$(ls -t /tmp/opencode-vpn/*/balanced/config.json | head -1)
python3 -c "import json;print(len(json.load(open('$cfg'))['outbounds'])-1)"
```

Лог: `/var/log/ocvpn.log`. Состояние: `~/.local/share/ocvpn/`.

## 5. Команды

```sh
ocvpn                      # balanced foreground (Ctrl-C = стоп)
ocvpn --single             # legacy: один ключ
ocvpn --status             # состояние
ocvpn --new-ip / --rotate  # сменить IP (balanced: пересборка пула)
ocvpn --restart            # перезапуск
ocvpn --update             # обновить из GitHub
ocvpn --add-host D / --rm-host D / --hosts
ocvpn --cleanup            # снять маршруты/hosts
```

## 6. Важно для агента

- **Не вызывай интерактивный `sudo`** — только `sudo -n` после проверки прав.
- **`stop_all` убивает по маскам `ocvpn --watch` и `ocvpn$`.** Не запускай
  перезапуск из shell, чья командная строка содержит литерал `ocvpn --watch` или
  заканчивается на `ocvpn`, иначе `stop_all` убьёт твой же процесс. Рестарт —
  `systemctl restart ocvpn.service` (оканчивается на `.service`) или из отдельного
  скрипта с нейтральной командной строкой. Не используй `pkill -f` с паттернами,
  совпадающими с твоей командой.
- **Balanced по умолчанию.** Если валидных нод <3 — безопасный откат на одиночный
  ключ; не считай это ошибкой.
- **Геоблок — это страна exit-ноды, а не аккаунт.** «This model is not available
  in your country» от opencode/zen/go лечится сменой ноды. Поэтому: вотчдог
  ротирует по этой ошибке (только строки `level=ERROR`/`AI.Error`), а сборка
  пула проверяет exit-страну каждой ноды и не берёт `RU,BY`
  (`OCVPN_BLOCKED_COUNTRIES`). Фильтра по имени ноды (`ru_filter`) недостаточно:
  ключ `45.10.217.110` без метки страны прошёл его и попал в пул — 08.12.2026
  это давало ошибку в сессиях на `opencode-go`.
- **Zero-gap** (`OCVPN_ZERO_GAP=1`) работает только со стратегией `roundRobin`
  (observatory не мониторит динамически добавленные outbound'ы). По умолчанию —
  короткий рестарт xray.
- **Секреты** (`telegram-bot-token`, `telegram.env`, `subs-url`) — только в
  `/etc/ocvpn/`, 0600, не в git.
- **Тесты** не трогают рабочий VPN (`tests/lib.sh` всё мокает).

## 7. Диагностика

- `api.opencode.ai` = `000` → посмотри `/var/log/ocvpn.log`; проверь число нод;
  при `<3` демон уйдёт в одиночный ключ. Перезапусти:
  `sudo systemctl restart ocvpn.service`.
- Нет `active.env`/ключ «нет активного» → демон ещё стартует (сборка пула) или упал;
  смотри лог и `systemctl status ocvpn`.
- «откат на одиночный ключ» → сеть/подписки недоступны; проверь
  `/etc/ocvpn/subs-url` и прокси.
- Telegram не читается → проверь токен/канал и что бот — участник канала.

## 8. Тесты и сборка

```sh
bash ocvpn-tests.sh          # функциональные (моки)
bash tests/coverage.sh       # покрытие + гейт 95%
bash packaging/debian/build.sh 1.7.3
```

Для покрытия нужен bash ≥ 4.1.
