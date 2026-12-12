#!/usr/bin/env bash
set -euo pipefail

# iptables обычно лежит в /usr/sbin или /sbin, которых может не быть в PATH
# (в частности под sudo/systemd с урезанным PATH). Добавляем, не затирая остальное.
export PATH="/usr/sbin:/sbin:$PATH"
# Дом по умолчанию, когда HOME не задан (systemd/launchd): macOS-рут — /var/root
# (/root там не существует, ФС только для чтения), Linux-рут — /root.
_default_home() {
    if [[ "$(uname -s 2>/dev/null || echo Linux)" == "Darwin" ]]; then
        printf '%s' /var/root
    else
        printf '%s' /root
    fi
}
if [[ -z "${HOME:-}" ]]; then
    export HOME="$(_default_home)"
fi

# Значение --user-home из аргументов (или пусто). Вынесено ради тестов.
_parse_user_home() {
    local a next=0
    for a in "$@"; do
        if (( next )); then printf '%s' "$a"; return 0; fi
        [[ "$a" == "--user-home" ]] && next=1
    done
    return 1
}

# Дом ВЫЗВАВШЕГО пользователя. Под sudo HOME = root, но лог opencode, auth.json,
# свои хосты, подписка и состояние — пользовательские. maybe_elevate передаёт
# --user-home, чтобы root-держатель работал с ними, а не с /var/root.
OCVPN_USER_HOME="${OCVPN_USER_HOME:-}"
if [[ -z "$OCVPN_USER_HOME" ]]; then
    OCVPN_USER_HOME="$(_parse_user_home "$@" || true)"
fi
# Экспортируем только если задан явно (--user-home): иначе подшеллы с другим
# HOME должны использовать свой HOME, а не закешированный на старте.
if [[ -n "$OCVPN_USER_HOME" ]]; then export OCVPN_USER_HOME; fi

OCVPN_VERSION="1.7.3"
# Linux (iptables REDIRECT) или macOS (/etc/hosts → 127.0.0.1:443). Определяем один раз.
OCVPN_OS="$(uname -s 2>/dev/null || echo Linux)"
is_macos() { [[ "$OCVPN_OS" == "Darwin" ]]; }

# --- Приватность логов/секретов ---
_ensure_private_log() {
    local logf="${1:-${OCVPN_LOG:-}}"
    [[ -z "$logf" ]] && return 0
    mkdir -p "$(dirname "$logf")" 2>/dev/null || true
    if [[ -e "$logf" ]]; then
        chmod 600 "$logf" 2>/dev/null || true
    else
        ( umask 077; : >>"$logf" ) 2>/dev/null || true
        chmod 600 "$logf" 2>/dev/null || true
    fi
}

_mask_url() {
    local s="${1:-}" scheme rest host
    if [[ "$s" =~ ^[A-Za-z][A-Za-z0-9+.-]*:// ]]; then
        scheme="${s%%://*}"
        rest="${s#*://}"
        host="${rest%%/*}"
        host="${host%%\?*}"
        host="${host%%\#*}"
        if [[ "$host" == *@* ]]; then host="${host##*@}"; fi
        printf '%s://%s/<...>' "$scheme" "$host"
    else
        printf '%s' "$s"
    fi
}

# setsid есть не везде (в macOS его нет) — отрываем по-портативному.
# Неинтерактивный шелл при выходе не шлёт SIGHUP фоновым детям (они
# переусыновляются launchd), поэтому nohup не нужен — под osascript он
# только сыпет «can't detach from console».
_spawn() {
    local logf="$1"; shift
    _ensure_private_log "$logf"
    mkdir -p "$(dirname "$logf")"
    if command -v setsid >/dev/null 2>&1; then
        setsid "$@" </dev/null >>"$logf" 2>&1 &
    else
        "$@" </dev/null >>"$logf" 2>&1 &
    fi
}

# shuf — GNU coreutils, в macOS его нет. sort -R есть и в BSD, и в GNU.
shuffle() {
    if sort -R </dev/null >/dev/null 2>&1; then
        sort -R
    else
        awk -v seed="$$$(date +%s)" 'BEGIN{srand(seed)} {print rand()"\t"$0}' \
            | sort -n | cut -f2-
    fi
}

# === Config ===
# Приоритет подписки: $OCVPN_SUBS_URL (env) > ~/.ocvpn-subs-url (файл пользователя)
#   > /etc/ocvpn/subs-url (системный — виден root/daemon/GUI через osascript) > fallback
SUBS_FALLBACK_URL="https://xo.e0f.cx/sub/cE9h4oad4JvM0Pjk"
# Второй публичный источник по умолчанию (страновые vless-конфиги).
SUBS_EXTRA_URL="https://raw.githubusercontent.com/splatedk-web/vless-splate-configs-country/refs/heads/main/subscriptions/vless.txt"
SYS_SUBS_FILE="${OCVPN_SYS_SUBS_FILE:-/etc/ocvpn/subs-url}"
SUBS_URL="${OCVPN_SUBS_URL:-}"
if [[ -z "$SUBS_URL" && -s "${OCVPN_USER_HOME:-$HOME}/.ocvpn-subs-url" && -r "${OCVPN_USER_HOME:-$HOME}/.ocvpn-subs-url" ]]; then
    SUBS_URL="$(head -n1 "${OCVPN_USER_HOME:-$HOME}/.ocvpn-subs-url" 2>/dev/null | tr -d '[:space:]')"
fi
if [[ -z "$SUBS_URL" && -s "$SYS_SUBS_FILE" && -r "$SYS_SUBS_FILE" ]]; then
    SUBS_URL="$(head -n1 "$SYS_SUBS_FILE" 2>/dev/null | tr -d '[:space:]')"
fi
# Флаг нужен, чтобы не пугать предупреждением, когда пользователь явно указал
# ту же ссылку, что и встроенный fallback.
SUBS_FROM_FALLBACK=0
if [[ -z "$SUBS_URL" ]]; then
    SUBS_FROM_FALLBACK=1
fi
SUBS_URL="${SUBS_URL:-$SUBS_FALLBACK_URL}"
# Первый запуск после установки/обновления: не доверяем старому списку подписок
# (он мог остаться с мёртвыми узлами) и начинаем с подписки по умолчанию
# SUBS_FALLBACK_URL. После успешного подъёма туннеля запоминаем версию, и дальше
# действует обычный приоритет пользовательских источников.
OCVPN_LAST_VERSION_FILE="${OCVPN_STATE_DIR:-${OCVPN_USER_HOME:-$HOME}/.local/share/ocvpn}/last_version"
FIRST_RUN_AFTER_UPDATE=0
if [[ "$(cat "$OCVPN_LAST_VERSION_FILE" 2>/dev/null || true)" != "$OCVPN_VERSION" ]]; then
    FIRST_RUN_AFTER_UPDATE=1
fi
# Схемы, которые умеет наш конвертер в xray-outbound.
# hysteria2 не поддерживаем: это протокол sing-box, в Xray-core его нет.
SUPPORTED_RE='^(vless|vmess|trojan|ss|http|https|socks|socks5|socks5h)://'
SOCKS_PORT=10808
HTTP_PORT=10809
REDIRECT_PORT=12345
TEST_URL="https://www.google.com/generate_204"
TIMEOUT=5
BATCH_SIZE=10
MAX_TRIES=5
PING_TIMEOUT=3
# Проверка живости туннеля (иначе мёртвый узел выглядит как "подключено, но не работает").
HEALTH_INTERVAL="${OCVPN_HEALTH_INTERVAL:-30}"
HEALTH_TIMEOUT="${OCVPN_HEALTH_TIMEOUT:-10}"
HEALTH_FAILS="${OCVPN_HEALTH_FAILS:-2}"
# Поддомены для wildcard-записей "*.домен": предел на домен и срок жизни кэша.
OCVPN_CT_MAX="${OCVPN_CT_MAX:-120}"
OCVPN_CT_TTL="${OCVPN_CT_TTL:-86400}"
XRAY_BIN=""
TMPDIR_BASE="/tmp/opencode-vpn"
IPTABLES_CHAIN="OPENCODE_VPN"
# macOS: константы pf оставлены только для снятия правил версий <=1.5.6.
PF_ANCHOR="com.otumanov.ocvpn"
PF_ANCHOR_FILE="/etc/pf.anchors/$PF_ANCHOR"
PF_CONF="/etc/pf.conf"
PF_MARK="# ocvpn anchor"
OCVPN_LOG="${OCVPN_LOG:-/var/log/ocvpn.log}"
# Эндпоинты opencode, которые будут ходить через VPN.
# ВАЖНО: api.deepseek.com и ollama.com/api.ollama.com НЕ в списке — они ходят
# напрямую (DIRECT), их через VPN не заворачиваем.
# Пользовательские домены для обхода через VPN (добавляются `ocvpn --add-host`).
USER_HOSTS_FILE="${OCVPN_USER_HOSTS_FILE:-${XDG_CONFIG_HOME:-${OCVPN_USER_HOME:-$HOME}/.config}/ocvpn/hosts}"
OPENCODE_DOMAINS=(
    # --- Инфраструктура OpenCode (v1.18.30) ---
    "*.opencode.ai"        # сайт + ВСЕ субдомены (api/models/app/console/dev/docs…) из CT
    "opencode.ai"          # console auth/device, /console/api/*, Zen (/zen/v1), Go (/zen/go/v1)
    "api.opencode.ai"      # GitHub App интеграция
    "models.opencode.ai"   # каталог моделей (models.json)
    "app.opencode.ai"      # upstream веб-UI сервера
    "opncd.ai"             # share-сервис
    # --- Прочие хосты (сайт + субдомены) ---
    "*.platform.experientiallabs.ai"  # platform.experientiallabs.ai + субдомены
    "*.build.nvidia.com"              # build.nvidia.com + субдомены
    "integrate.api.nvidia.com"        # NVIDIA hosted inference API
    # --- Провайдеры моделей, которым нужен VPN ---
    "openrouter.ai"        # OpenRouter
    "www.openrouter.ai"    # OpenRouter (тот же API)
    "zenmux.ai"            # ZenMux
    "auth.openai.com"      # OpenAI OAuth
    # --- OpenAI / ChatGPT ---
    "api.openai.com"       # OpenAI API
    "chatgpt.com"          # ChatGPT
    "chat.openai.com"      # ChatGPT (старый домен)
    "platform.openai.com"  # OpenAI platform/dashboard
    # --- Google Gemini ---
    "generativelanguage.googleapis.com"  # Gemini API
    "gemini.google.com"    # Gemini
    "aistudio.google.com"  # Google AI Studio
    "ai.google.dev"        # Gemini docs
    # --- xAI / Grok ---
    "api.x.ai"             # xAI (Grok) API
    "grok.com"             # Grok
    "x.ai"                 # xAI
)
# Домены из пользовательского файла — в общий список (по строке, # — комментарий).
if [[ -f "$USER_HOSTS_FILE" ]]; then
    while IFS= read -r _uh || [[ -n "$_uh" ]]; do
        _uh="${_uh%%#*}"; _uh="${_uh//[[:space:]]/}"
        [[ -z "$_uh" ]] && continue
        OPENCODE_DOMAINS+=("$_uh")
    done < "$USER_HOSTS_FILE"
    unset _uh
fi

# === Colors ===
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
NC='\033[0m'

log()  { echo -e "${GREEN}[+]${NC} $*"; }
warn() { echo -e "${YELLOW}[!]${NC} $*" >&2; }
err()  { echo -e "${RED}[-]${NC} $*" >&2; }

cleanup() {
    # Процесс, который ничего не поднимал (read-only режимы, вотчер,
    # --rotate, родитель --daemon), НЕ трогает чужие маршруты и xray.
    if [[ -z "${TMPDIR:-}" && -z "${XRAY_PID:-}" && -z "${OCVPN_OWNER:-}" ]]; then
        return 0
    fi
    if [[ -n "${XRAY_PID:-}" ]] && kill -0 "$XRAY_PID" 2>/dev/null; then
        kill "$XRAY_PID" 2>/dev/null || true
        wait "$XRAY_PID" 2>/dev/null || true
    fi
    # Снимаем маршруты только если реально их поставили (иначе при падении до
    # setup_routes снесли бы чужой рабочий туннель).
    if [[ "${KEEP_ROUTES:-0}" != "1" && "${ROUTES_APPLIED:-0}" == "1" ]]; then
        cleanup_routes
    fi
    rm -rf "${TMPDIR:-}" 2>/dev/null || true
}
trap cleanup EXIT
# no_cleanup: режимы без владения маршрутами — снять EXIT-trap сразу.
# Без этого --help/--version/--status/--watch/--rotate сносили бы живые
# маршруты чужого запущенного ocvpn при своём завершении.
no_cleanup() { trap - EXIT; }

# PID текущего процесса и всей цепочки предков ($$, PPID, …). Их нельзя
# убивать: под `exec sudo` родитель — `sudo /usr/local/bin/ocvpn`, он тоже
# матчится маской `ocvpn$`, и без этого скрипт рубит сам себя.
_self_and_ancestors() {
    local p="$$" n=0
    while [[ -n "$p" && "$p" != 0 && "$p" != 1 && $n -lt 64 ]]; do
        printf '%s\n' "$p"
        p="$(ps -o ppid= -p "$p" 2>/dev/null | tr -d '[:space:]')"
        n=$((n + 1))
    done
}

# Наш ли это процесс: мы сами, предок или потомок (форк-подшелл)? Такие
# убивать нельзя — под `exec sudo` предок `sudo /usr/local/bin/ocvpn` матчится
# маской `ocvpn$`, а форк-подшеллы наследуют argv и тоже попадают под pgrep.
# KEEP_PIDS (self + предки) заполняет вызывающий до цикла.
_is_own_proc() {
    local pid="$1" p="$1" n=0
    [[ "$pid" == "$$" ]] && return 0
    [[ "${KEEP_PIDS:-}" == *$'\n'"$pid"$'\n'* ]] && return 0
    while [[ -n "$p" && "$p" != 0 && "$p" != 1 && $n -lt 64 ]]; do
        p="$(ps -o ppid= -p "$p" 2>/dev/null | tr -d '[:space:]')"
        [[ "$p" == "$$" ]] && return 0
        n=$((n + 1))
    done
    return 1
}

_kill_matching() {
    local pat="$1" pid
    KEEP_PIDS=$'\n'"$(_self_and_ancestors)"$'\n'
    while IFS= read -r pid; do
        [[ -z "$pid" ]] && continue
        _is_own_proc "$pid" && continue
        kill "$pid" 2>/dev/null || true
    done < <(pgrep -f "$pat" 2>/dev/null || true)
}

_kill_matching9() {
    local pat="$1" pid
    KEEP_PIDS=$'\n'"$(_self_and_ancestors)"$'\n'
    while IFS= read -r pid; do
        [[ -z "$pid" ]] && continue
        _is_own_proc "$pid" && continue
        kill -9 "$pid" 2>/dev/null || true
    done < <(pgrep -f "$pat" 2>/dev/null || true)
}

# Значение поля из active.env без source: state-файл не должен исполняться
# (под root это потенциальный vector и просто хрупко при спецсимволах).
_active_get() {
    [[ -f "$ACTIVE_FILE" ]] || return 0
    sed -n "s/^$1=//p" "$ACTIVE_FILE" 2>/dev/null | head -n1
}

# Полная остановка: держатели, xray, вотчдоги + файлы состояния.
# Нужна для --cleanup и чтобы не плодить дубли при повторном запуске.
stop_all() {
    local hpid xpid self self_re
    if [[ -f "$ACTIVE_FILE" ]]; then
        hpid="$(grep -E '^HOLDER_PID=' "$ACTIVE_FILE" 2>/dev/null | cut -d= -f2)"
        xpid="$(grep -E '^XRAY_PID=' "$ACTIVE_FILE" 2>/dev/null | cut -d= -f2)"
        [[ -n "$hpid" ]] && kill "$hpid" 2>/dev/null || true
        [[ -n "$xpid" ]] && kill "$xpid" 2>/dev/null || true
    fi
    if [[ -f "$WATCH_PIDFILE" ]]; then
        kill "$(cat "$WATCH_PIDFILE" 2>/dev/null)" 2>/dev/null || true
    fi
    _kill_matching 'xray run -c /tmp/opencode-vpn'
    _kill_matching 'ocvpn --watch'
    # Точные шаблоны по реальному пути скрипта (_self_path): процесс —
    # `bash /path/ocvpn` или сам `/path/ocvpn`, с аргументами. Анкоры не дают
    # задеть `vim/less/ssh /path/ocvpn` и прочие чужие командные строки.
    self="$(_self_path)"
    self_re="$(printf '%s' "$self" | sed 's/[][\\.^$*+?(){}|]/\\&/g')"
    _kill_matching "^bash ${self_re}( |$)"
    _kill_matching "^${self_re}( |$)"
    sleep 1
    _kill_matching 'xray run -c /tmp/opencode-vpn'
    _kill_matching "^bash ${self_re}( |$)"
    _kill_matching "^${self_re}( |$)"
    # вотчдог может висеть в `tail -F` и не обрабатывать TERM — добиваем.
    _kill_matching9 'ocvpn --watch'
    rm -f "$ACTIVE_FILE" "$WATCH_PIDFILE" "$LAST_ROTATE_FILE" \
        "$REASON_FILE" "$ROTATE_HOUR_FILE" 2>/dev/null || true
}

# === Resolve IPv4 одного домена (Linux: getent, macOS: dscacheutil/dig/python) ===
resolve_ipv4() {
    local d="$1"
    if is_macos; then
        # 1) системный резолвер macOS
        dscacheutil -q host -a name "$d" 2>/dev/null \
            | awk '/^ip_address:/{print $2}' \
            | grep -E '^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$' | sort -u
        # 2) запасной вариант — dig, если dscacheutil ничего не дал
        if ! dscacheutil -q host -a name "$d" 2>/dev/null | grep -q ip_address; then
            dig +short A "$d" 2>/dev/null \
                | grep -E '^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$' | sort -u
        fi
    else
        getent ahostsv4 "$d" 2>/dev/null | awk '{print $1}' | sort -u
    fi
}

# === Поддомены из CT-логов для записей вида "*.example.com" ===
# Прямых DNS-запросов "*.example.com" не бывает, поэтому список поддоменов
# берём из Certificate Transparency. Результат кэшируем на OCVPN_CT_TTL секунд:
# иначе каждый старт ждал бы сеть. Источники: hackertarget (CSV name,ip) и
# crt.sh (JSON). Оба недоступны — тихо возвращаем пусто (остаётся apex).
_ct_cache_dir() {
    printf '%s' "${XDG_CACHE_HOME:-${OCVPN_USER_HOME:-$HOME}/.cache}/ocvpn/ct"
}

_file_mtime() {
    if is_macos; then stat -f '%m' "$1" 2>/dev/null || echo 0
    else stat -c '%Y' "$1" 2>/dev/null || echo 0; fi
}

_ct_fetch_hackertarget() { # base -> hostnames
    curl -fsSL --connect-timeout 8 --max-time 20 \
        "https://api.hackertarget.com/hostsearch/?q=$1" 2>/dev/null \
        | awk -F, -v base="$1" 'NF >= 2 { n = tolower($1)
            if (n ~ ("\\." base "$")) print n }'
}

_ct_fetch_crtsh() { # base -> hostnames
    local json
    json="$(curl -fsSL --connect-timeout 8 --max-time 25 \
        "https://crt.sh/?q=%25.$1&output=json" 2>/dev/null)" || return 0
    [[ -n "$json" ]] || return 0
    printf '%s' "$json" | python3 -c '
import json, sys
base = sys.argv[1].lower()
try:
    data = json.load(sys.stdin)
except Exception:
    raise SystemExit
for r in data:
    for n in str(r.get("name_value", "")).split("\n"):
        n = n.strip().lower().lstrip("*.")
        if n.endswith("." + base) and " " not in n:
            print(n)
' "$1" 2>/dev/null
}

ct_subdomains() { # base -> поддомены (без apex), с файловым кэшем
    local base="$1" dir file now mt age names
    dir="$(_ct_cache_dir)"
    file="$dir/$(printf '%s' "$base" | tr -c 'A-Za-z0-9._-' '_').txt"
    if [[ -f "$file" ]]; then
        now="$(date +%s)"; mt="$(_file_mtime "$file")"; age=$(( now - mt ))
        if [[ "$mt" != "0" ]] && (( age >= 0 && age < OCVPN_CT_TTL )); then
            cat "$file"; return 0
        fi
    fi
    names="$(
        { _ct_fetch_hackertarget "$base"; _ct_fetch_crtsh "$base"; } 2>/dev/null \
            | awk 'NF && !seen[$0]++' | head -n "$OCVPN_CT_MAX"
    )"
    # Сеть/API не ответили — не кэшируем провал, чтобы в следующий раз попробовать снова.
    [[ -z "$names" ]] && return 0
    mkdir -p "$dir" 2>/dev/null || true
    printf '%s\n' "$names" > "$file" 2>/dev/null || true
    _chown_to_user "$dir"
    printf '%s\n' "$names"
}

# Одна запись списка -> имена хостов. "*.example.com" = apex + поддомены из CT.
expand_domain_entry() {
    local d="$1" n
    if [[ "$d" == '*.'* ]]; then
        d="${d#\*.}"
        printf '%s\n' "$d"
        while IFS= read -r n; do
            [[ -n "$n" && "$n" != "$d" ]] && printf '%s\n' "$n"
        done < <(ct_subdomains "$d")
    else
        printf '%s\n' "$d"
    fi
}

# Итоговый список доменов с раскрытыми wildcard-записями (без дублей).
expanded_domains() {
    local d
    for d in "${OPENCODE_DOMAINS[@]}"; do
        expand_domain_entry "$d"
    done | awk 'NF && !seen[$0]++'
}

# === Resolve opencode endpoint IPs ===
resolve_domains() {
    local ips=() d
    while IFS= read -r d; do
        while IFS= read -r ip; do
            ips+=("$ip")
        done < <(resolve_ipv4 "$d")
    done < <(expanded_domains)
    # dedup (bash 3.2: "${arr[@]}" на пустом массиве под set -u падает)
    if [[ ${#ips[@]} -gt 0 ]]; then printf '%s\n' "${ips[@]}" | sort -u; fi
}

# === Flush REDIRECT rules, Linux (safe: только цепь OPENCODE_VPN) ===
cleanup_routes_linux() {
    if iptables -t nat -L "$IPTABLES_CHAIN" >/dev/null 2>&1; then
        iptables -t nat -F "$IPTABLES_CHAIN" 2>/dev/null || true
    fi
    # Удаляем ссылку из OUTPUT (если есть)
    if iptables -t nat -S OUTPUT | grep -F -- "-j $IPTABLES_CHAIN" >/dev/null; then
        iptables -t nat -D OUTPUT -p tcp -j "$IPTABLES_CHAIN" 2>/dev/null || true
    fi
    if iptables -t nat -L "$IPTABLES_CHAIN" >/dev/null 2>&1; then
        iptables -t nat -X "$IPTABLES_CHAIN" 2>/dev/null || true
    fi
    hosts_cleanup
}

# === Форсировать IPv4-резолв эндпоинтов через /etc/hosts (маркер opencode-vpn) ===
HOSTS_MARK="# opencode-vpn"
HOSTS_FILE="${OCVPN_HOSTS_FILE:-/etc/hosts}"
hosts_setup() { # режим: resolve (по умолчанию) | loopback
    local mode="${1:-resolve}" tmp
    mkdir -p "$TMPDIR_BASE" 2>/dev/null || true
    tmp=$(mktemp "${TMPDIR_BASE}/hosts.XXXXXX")
    # убрать старый блок
    sed "/^[^#]*$HOSTS_MARK\$/d" "$HOSTS_FILE" > "$tmp" 2>/dev/null || cp "$HOSTS_FILE" "$tmp"
    # собрать IPv4-адреса доменов
    local ip d
    # дедуп по строке через awk (ассоц. массивов нет в bash 3.2 из macOS)
    {
        while IFS= read -r d; do
            [[ -z "$d" ]] && continue
            if [[ "$mode" == "loopback" ]]; then
                # Мак: домен → локальный xray на 127.0.0.1:443 (без pf и без DNS).
                printf '%-15s %s %s\n' "127.0.0.1" "$d" "$HOSTS_MARK"
                continue
            fi
            while IFS= read -r ip; do
                [[ -z "$ip" ]] && continue
                printf '%-15s %s %s\n' "$ip" "$d" "$HOSTS_MARK"
            done < <(resolve_ipv4 "$d")
        done < <(expanded_domains)
    } | awk '!seen[$0]++' >> "$tmp"
    # записать только если есть добавленные строки с маркером
    if grep -q -- "$HOSTS_MARK" "$tmp"; then
        cp "$tmp" "$HOSTS_FILE"
        if [[ "$mode" == "loopback" ]]; then
            log "Домены opencode → 127.0.0.1:443 в $HOSTS_FILE (VPN)"
        else
            log "Добавлены IPv4-записи opencode в /etc/hosts (для принудительной IPv4-маршрутизации)"
        fi
    elif grep -q -- "$HOSTS_MARK" "$HOSTS_FILE" 2>/dev/null; then
        # ни один домен не отрезолвился — убираем устаревшие наши записи
        cp "$tmp" "$HOSTS_FILE"
    fi
    rm -f "$tmp"
}

hosts_cleanup() {
    # Нет наших записей — /etc/hosts не трогаем вообще (ни mtime, ни содержимого).
    grep -q -- "$HOSTS_MARK" "$HOSTS_FILE" 2>/dev/null || return 0
    local tmp
    mkdir -p "$TMPDIR_BASE" 2>/dev/null || true
    tmp=$(mktemp "${TMPDIR_BASE}/hosts.XXXXXX")
    sed "/$HOSTS_MARK\$/d" "$HOSTS_FILE" > "$tmp"
    cp "$tmp" "$HOSTS_FILE"
    rm -f "$tmp"
}

# === Apply REDIRECT, Linux: только IP эндпоинтов opencode, только dport 443, исходящий ===
setup_routes_linux() {
    # Всегда чистим перед созданием
    cleanup_routes_linux

    # Форсируем IPv4-резолв эндпоинтов (чтобы соединения гарантированно шли по IPv4)
    hosts_setup

    iptables -t nat -N "$IPTABLES_CHAIN" 2>/dev/null || true

    # 1) Не трогаем исходящий трафик xray (сам прокси) — иначе петля
    #    owner --pid-owner поддерживается не везде (iptables-nft/контейнеры) — тогда пропускаем:
    #    петля исключается и так, т.к. REDIRECT ловит только opencode-IP:443, а xray ходит на IP VPN-сервера.
    local xray_pid="${XRAY_PID:-}"
    if [[ -n "$xray_pid" ]] && [[ -r "/proc/$xray_pid" ]]; then
        if iptables -t nat -A "$IPTABLES_CHAIN" -m owner --pid-owner "$xray_pid" -j RETURN 2>/dev/null; then
            log "  исключён трафик самого xray (pid $xray_pid)"
        else
            warn "  owner --pid-owner не поддержан ядром (iptables-nft?), правило исключения xray пропущено"
        fi
    fi

    # 2) Не трогаем private/локальные подсети (nginx, контейнеры, докер, ssh admin)
    iptables -t nat -A "$IPTABLES_CHAIN" -d 0.0.0.0/8 -j RETURN
    iptables -t nat -A "$IPTABLES_CHAIN" -d 10.0.0.0/8 -j RETURN
    iptables -t nat -A "$IPTABLES_CHAIN" -d 100.64.0.0/10 -j RETURN
    iptables -t nat -A "$IPTABLES_CHAIN" -d 127.0.0.0/8 -j RETURN
    iptables -t nat -A "$IPTABLES_CHAIN" -d 169.254.0.0/16 -j RETURN
    iptables -t nat -A "$IPTABLES_CHAIN" -d 172.16.0.0/12 -j RETURN
    iptables -t nat -A "$IPTABLES_CHAIN" -d 192.168.0.0/16 -j RETURN
    iptables -t nat -A "$IPTABLES_CHAIN" -d 224.0.0.0/4 -j RETURN
    iptables -t nat -A "$IPTABLES_CHAIN" -d 240.0.0.0/4 -j RETURN

    # 3) Только OPENCODE IP на порт 443 → REDIRECT на прозрачный xray-порт
    local ip
    local n=0
    while IFS= read -r ip; do
        [[ -z "$ip" ]] && continue
        iptables -t nat -A "$IPTABLES_CHAIN" -d "$ip" -p tcp --dport 443 -j REDIRECT --to-ports "$REDIRECT_PORT"
        log "  маршрут: $ip:443 → VPN"
        n=$((n+1))
    done < <(resolve_domains)

    if [[ $n -eq 0 ]]; then
        err "Не найден ни один IP эндпоинтов opencode. Отказываюсь от маршрутизации."
        cleanup_routes_linux
        return 1
    fi

    # 4) Подключаем цепь к OUTPUT (только новые исходящие TCP)
    iptables -t nat -A OUTPUT -p tcp -j "$IPTABLES_CHAIN"
    log "Маршрутизация активна: $n IP/доменов opencode → через VPN"
}

# === macOS: без pf. /etc/hosts → 127.0.0.1, xray слушает 127.0.0.1:443 ===
# Раньше здесь был pf rdr + route-to на lo0. На macOS 26 такая связка живёт
# ~40 секунд после загрузки правил, потом rdr перестаёт матчиться и пакет
# умирает в lo0 (проверено: счётчик rdr не растёт, счётчик route-to растёт).
# Поэтому маршрут задаём таблицей хостов, а адрес назначения xray берёт из SNI.

# Снять ссылки на наш anchor из /etc/pf.conf (наследие версий <=1.5.6).
pf_remove_refs() {
    [[ -f "$PF_CONF" ]] || return 0
    local tmp; tmp="$(mktemp /tmp/ocvpn-pf.XXXXXX)"
    sed "/$PF_MARK\$/d" "$PF_CONF" > "$tmp"
    cp "$tmp" "$PF_CONF"
    rm -f "$tmp"
}

setup_routes_darwin() {
    hosts_setup loopback

    local n
    n=$(expanded_domains | grep -c . || true)
    if [[ "$n" -eq 0 ]]; then
        err "Нет ни одного домена для маршрутизации. Отказываюсь от маршрутизации."
        hosts_cleanup
        return 1
    fi

    # Наследие версий <=1.5.6: снять pf-правила, иначе старый rdr будет
    # перехватывать трафик на 12345 и мешать новой схеме.
    if grep -q -- "$PF_MARK" "$PF_CONF" 2>/dev/null; then
        pf_remove_refs
        rm -f "$PF_ANCHOR_FILE"
        pfctl -f "$PF_CONF" 2>/dev/null || true
        log "  сняты старые pf-правила (схема до 1.5.7)"
    fi
    log "Маршрутизация активна: $n доменов → 127.0.0.1:443 (VPN)"
}

cleanup_routes_darwin() {
    pf_remove_refs
    rm -f "$PF_ANCHOR_FILE"
    # Перезагружаем очищенный pf.conf, чтобы снять rdr (pf оставляем включённым —
    # его мог включить не только ocvpn; выключение — вручную: pfctl -d)
    if [[ -f "$PF_CONF" ]]; then
        pfctl -f "$PF_CONF" 2>/dev/null || true
    fi
    hosts_cleanup
}

# === Диспетчеры по ОС ===
setup_routes() {
    if is_macos; then setup_routes_darwin; else setup_routes_linux; fi
}

cleanup_routes() {
    if is_macos; then cleanup_routes_darwin; else cleanup_routes_linux; fi
}

# === Find / auto-install xray ===
find_xray() {
    for bin in xray /usr/local/bin/xray /usr/bin/xray "$HOME/bin/xray" "$HOME/.local/opt/xray/xray" "$HOME/xray/xray"; do
        if command -v "$bin" &>/dev/null || [[ -x "$bin" ]]; then
            XRAY_BIN="$bin"
            return
        fi
    done

    warn "xray не найден. Устанавливаю автоматически..."
    local arch url asset_os
    arch=$(uname -m)
    if is_macos; then
        asset_os="macos"
        case "$arch" in
            x86_64)        arch="64" ;;
            arm64|aarch64) arch="arm64-v8a" ;;
            *)
                err "Неподдерживаемая архитектура: $arch"
                exit 1
                ;;
        esac
    else
        asset_os="linux"
        case "$arch" in
            x86_64)  arch="64" ;;
            aarch64|arm64)  arch="arm64-v8a" ;;
            *)
                err "Неподдерживаемая архитектура: $arch"
                exit 1
                ;;
        esac
    fi

    local ver zipdir
    # Get latest release tag
    ver=$(curl -fsSL --connect-timeout 10 \
        "https://api.github.com/repos/XTLS/Xray-core/releases/latest" \
        | python3 -c "import sys,json; print(json.load(sys.stdin)['tag_name'])" 2>/dev/null) \
        || { err "Не удалось определить версию Xray"; exit 1; }
    ver="${ver#v}"

    url="https://github.com/XTLS/Xray-core/releases/download/v${ver}/Xray-${asset_os}-${arch}.zip"
    local instdir="$HOME/.local/opt/xray"
    mkdir -p "$instdir" "$HOME/bin"

    if ! command -v unzip &>/dev/null; then
        err "Нужен unzip: apt install unzip / yum install unzip"
        exit 1
    fi

    local zf="$TMPDIR/xray.zip"
    log "Скачиваю Xray v$ver (${arch})..."
    curl -fL --connect-timeout 15 "$url" -o "$zf" || { err "Не удалось скачать Xray: $url"; exit 1; }
    unzip -o -q "$zf" -d "$instdir"
    chmod +x "$instdir/xray"
    mkdir -p "$instdir/geoip" 2>/dev/null || true

    # Symlink into PATH
    ln -sf "$instdir/xray" "$HOME/bin/xray"
    if [[ -z "$(command -v xray)" ]]; then
        export PATH="$HOME/bin:$PATH"
    fi

    XRAY_BIN="$HOME/bin/xray"
    log "Xray установлен: $XRAY_BIN"
}

# === Parse vless URL -> xray JSON config ===

# Генерация фрагмента настроек ws/grpc/xhttp для streamSettings.
# Возвращает ", <newline>  \"<type>Settings\": {...}" либо пусто. Вызывается в $( ) внутри heredoc.
ws_stream_settings() {
    [[ "$1" == "ws" ]] || return 0
    local path="$2" sni="$3"
    printf ',
    "wsSettings": {
        "path": "%s",
        "headers": {
            "Host": "%s"
        }
    }' "$path" "$sni"
}

grpc_stream_settings() {
    [[ "$1" == "grpc" ]] || return 0
    local service_name="$2"
    printf ',
    "grpcSettings": {
        "serviceName": "%s"
    }' "$service_name"
}

# Xray 26: транспорта xhttp использует ключ xhttpSettings (НЕ httpSettings), host — строка (НЕ массив).
xhttp_stream_settings() {
    [[ "$1" == "xhttp" ]] || return 0
    local path="$2" sni="$3" mode="$4"
    local mode_json=""
    if [[ -n "$mode" ]]; then
        mode_json=$(printf ',
        "mode": "%s"' "$mode")
    fi
    printf ',
    "xhttpSettings": {
        "path": "%s",
        "host": "%s"%s
    }' "$path" "$sni" "$mode_json"
}

# Общий каркас конфига xray: inbounds (socks/http/transparent) + routing.
# $1 — готовый JSON outbound'а "proxy" (свой для каждого протокола), $2 — каталог.
emit_xray_config() {
    local proxy_json="$1" tmp="$2" tport tlisten tsettings
    # Откуда берётся адрес назначения прозрачного входа.
    # macOS: /etc/hosts указывает домены на 127.0.0.1, поэтому слушаем локальный
    #   443, а реальный адрес берём из SNI (sniffing). settings без address/port —
    #   иначе xray игнорирует destOverride и долбится в указанный адрес.
    # Linux: iptables REDIRECT на 12345, адрес восстанавливаем followRedirect.
    if is_macos; then
        tport=443; tlisten="127.0.0.1"
        tsettings='{
                "network": "tcp"
            }'
    else
        tport="$REDIRECT_PORT"; tlisten="127.0.0.1"
        tsettings='{
                "network": "tcp",
                "followRedirect": true
            }'
    fi
    cat > "$tmp/config.json" <<XRAY_EOF
{
    "log": { "loglevel": "warning" },
    "inbounds": [
        {
            "tag": "socks",
            "port": $SOCKS_PORT,
            "listen": "127.0.0.1",
            "protocol": "socks",
            "settings": { "auth": "noauth", "udp": true }
        },
        {
            "tag": "http",
            "port": $HTTP_PORT,
            "listen": "127.0.0.1",
            "protocol": "http"
        },
        {
            "tag": "transparent",
            "port": $tport,
            "listen": "$tlisten",
            "protocol": "dokodemo-door",
            "settings": $tsettings,
            "sniffing": {
                "enabled": true,
                "destOverride": ["http", "tls"]
            }
        }
    ],
    "outbounds": [
        $proxy_json,
        { "tag": "direct", "protocol": "freedom" }
    ],
    "routing": {
        "domainStrategy": "AsIs",
        "rules": [
            { "type": "field", "inboundTag": ["transparent"], "outboundTag": "proxy" },
            { "type": "field", "outboundTag": "direct", "ip": ["0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12", "192.168.0.0/16", "224.0.0.0/4", "240.0.0.0/4", "::1/128", "fc00::/7", "fe80::/10"] }
        ]
    }
}
XRAY_EOF
}

balance_strategy() {
    local s="${OCVPN_BALANCE_STRATEGY:-leastPing}"
    case "$s" in
        roundRobin|leastPing|leastLoad) printf '%s' "$s" ;;
        *) printf 'leastPing' ;;
    esac
}

balance_pool_size() {
    local n="${OCVPN_BALANCE_POOL:-5}"
    if [[ "$n" =~ ^[0-9]+$ ]]; then
        n=$((10#$n))
    else
        n=5
    fi
    if (( n < 3 )); then n=3; fi
    if (( n > 7 )); then n=7; fi
    printf '%s' "$n"
}

# 0 = нода живая и из разрешённой страны, 1 = мёртвая, 2 = страна в
# BLOCKED_COUNTRIES (RU/BY): в пул не берём, иначе балансер ловит
# «not available in your country». IP/страна — в NODE_GEO_IP/NODE_GEO_COUNTRY.
node_probe_ok() {
    local url="$1" i="${2:-1}"
    local sp=$((24000 + i % 900))
    local hp=$((25000 + i % 900))
    local rp=$((26000 + i % 900))
    local d="$TMPDIR/probe_$i"
    NODE_GEO_IP=""; NODE_GEO_COUNTRY=""
    rm -rf "$d"; mkdir -p "$d" || return 1
    SOCKS_PORT="$sp" HTTP_PORT="$hp" REDIRECT_PORT="$rp" uri_to_xray "$url" "$d" >/dev/null 2>&1 || return 1
    SOCKS_PORT="$sp" HTTP_PORT="$hp" REDIRECT_PORT="$rp" "$XRAY_BIN" run -c "$d/config.json" >/dev/null 2>&1 &
    local pid=$!
    sleep 1
    if ! kill -0 "$pid" 2>/dev/null; then
        kill "$pid" 2>/dev/null || true
        return 1
    fi
    local code geo_ip geo_cc
    code=$(curl -s -o /dev/null -w '%{http_code}' --max-time 8 --proxy "socks5h://127.0.0.1:$sp" "${OCVPN_BALANCE_PROBE_URL:-https://api.opencode.ai}" 2>/dev/null || true)
    IFS=$'\t' read -r geo_ip geo_cc <<< "$(geo_lookup "socks5h://127.0.0.1:$sp")" || true
    kill "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
    NODE_GEO_IP="$geo_ip"; NODE_GEO_COUNTRY="$geo_cc"
    country_blocked "$geo_cc" && return 2
    [[ -n "$code" && "$code" != "000" ]] && return 0
    return 1
}

_OCVPN_PROBE_REVALIDATE_BIN=""
_OCVPN_PROBE_REVALIDATE_SUBS=""
_OCVPN_PROBE_REVALIDATE_OUT=""
_OCVPN_PROBE_REVALIDATE_N=""
_OCVPN_PROBE_REVALIDATE_PREFIX=""
_OCVPN_PROBE_REVALIDATE_REPORT=""

ocvpn_probe_quarantine_from_report() {
    local report="$1"
    [[ -r "$report" ]] || return 0
    local host port exit_ip reason
    while IFS=$'\t' read -r host port exit_ip reason; do
        [[ -n "$host" && -n "$port" ]] || continue
        quarantine_add "$host" "$port" "$exit_ip" "${reason:-geo-block}" "$GEO_QUARANTINE_HOURS"
    done < <(python3 - "$report" <<'PQ'
import json, sys
try:
    rows = json.load(open(sys.argv[1], encoding='utf-8'))
except Exception:
    sys.exit(0)
if not isinstance(rows, list):
    sys.exit(0)
for r in rows:
    if not isinstance(r, dict):
        continue
    if r.get('class') != 'blocked_country':
        continue
    host = str(r.get('host', ''))
    port = str(r.get('port', ''))
    exit_ip = str(r.get('exit_ip', ''))
    reason = str(r.get('reason', '')).replace('\t', ' ').replace('\n', ' ')
    if not host or not port:
        continue
    print('\t'.join([host, port, exit_ip, reason]))
PQ
    )
}

ocvpn_probe_schedule_revalidate() {
    _OCVPN_PROBE_REVALIDATE_BIN="$1"
    _OCVPN_PROBE_REVALIDATE_SUBS="$2"
    _OCVPN_PROBE_REVALIDATE_OUT="$3"
    _OCVPN_PROBE_REVALIDATE_N="$4"
    _OCVPN_PROBE_REVALIDATE_PREFIX="$5"
    _OCVPN_PROBE_REVALIDATE_REPORT="$6"
}

ocvpn_probe_bg_revalidate() {
    [[ -n "${_OCVPN_PROBE_REVALIDATE_BIN:-}" ]] || return 0
    [[ -x "$_OCVPN_PROBE_REVALIDATE_BIN" ]] || { _OCVPN_PROBE_REVALIDATE_BIN=""; return 0; }
    local bin="$_OCVPN_PROBE_REVALIDATE_BIN" subs="$_OCVPN_PROBE_REVALIDATE_SUBS"
    local out="$_OCVPN_PROBE_REVALIDATE_OUT" n="$_OCVPN_PROBE_REVALIDATE_N"
    local prefix="$_OCVPN_PROBE_REVALIDATE_PREFIX" report="$_OCVPN_PROBE_REVALIDATE_REPORT"
    _OCVPN_PROBE_REVALIDATE_BIN=""
    _OCVPN_PROBE_REVALIDATE_SUBS=""
    _OCVPN_PROBE_REVALIDATE_OUT=""
    _OCVPN_PROBE_REVALIDATE_N=""
    _OCVPN_PROBE_REVALIDATE_PREFIX=""
    _OCVPN_PROBE_REVALIDATE_REPORT=""
    ( "$bin" --validate --cache-ttl 0 --subs "$subs" --out "$out" --n "$n" --prefix "$prefix" --report "$report" >/dev/null 2>&1 ) &
}

build_balanced_nodes() {
    local subs_file="$1" out="$2" n="${3:-}"
    [[ -r "$subs_file" ]] || { err "balanced: нет файла подписок $subs_file"; return 1; }
    [[ -n "$n" ]] || n="$(balance_pool_size)"
    [[ "$n" =~ ^[0-9]+$ ]] || n="$(balance_pool_size)"
    local work="$TMPDIR/balance_nodes"
    rm -rf "$work"; mkdir -p "$work" || return 1
    local seen="$work/seen"; : > "$seen"
    local nd="$work/nodes.ndjson"; : > "$nd"
    local validate="${OCVPN_BALANCE_VALIDATE:-0}"
    local got=0 url hp host port d attempts=0 maxattempts prefix="${4:-node-}" prc=0
    maxattempts=$((n * 5))
    local pool="$work/pool.txt"
    if [[ "$validate" == "1" ]]; then
        candidate_pool "$subs_file" | shuffle > "$pool"
    else
        candidate_pool "$subs_file" > "$pool"
    fi

    local _probe_bin=""
    if [[ "${OCVPN_PROBE_BIN+x}" == "x" ]]; then
        _probe_bin="${OCVPN_PROBE_BIN}"
    elif [[ -x /usr/local/bin/ocvpn-probe ]]; then
        _probe_bin="/usr/local/bin/ocvpn-probe"
    fi
    if [[ -n "$_probe_bin" && -x "$_probe_bin" ]]; then
        local _probe_cands="$work/cands.txt"
        candidate_pool "$subs_file" > "$_probe_cands" || true
        local _probe_rc=0
        OCVPN_PROBE_DEBUG="${OCVPN_DEBUG:-}" "$_probe_bin" --subs "$_probe_cands" --out "$out" --n "$n" --prefix "$prefix" --probe-url "${OCVPN_PROBE_PROBE_URL:-https://www.google.com/generate_204}" --xray "${XRAY_BIN:-xray}" --report "$work/report.json" --jobs "${OCVPN_PROBE_JOBS:-12}" --timeout "${OCVPN_PROBE_TIMEOUT:-4s}" --quarantine "${OCVPN_STATE_DIR:-$HOME/.local/share/ocvpn}/quarantine.tsv" --blocked "${OCVPN_BLOCKED_COUNTRIES:-RU,BY}" 2>>"$OCVPN_LOG" || _probe_rc=$?
        case "$_probe_rc" in
            0)
                ocvpn_probe_quarantine_from_report "$work/report.json"
                case "$prefix" in gnode-*) ;; *) ocvpn_probe_schedule_revalidate "$_probe_bin" "$_probe_cands" "$out" "$n" "$prefix" "$work/report.revalidate.json" ;; esac
                return 0
                ;;
            3)
                warn "ocvpn-probe: частичный пул (rc=3)"
                ocvpn_probe_quarantine_from_report "$work/report.json"
                case "$prefix" in gnode-*) ;; *) ocvpn_probe_schedule_revalidate "$_probe_bin" "$_probe_cands" "$out" "$n" "$prefix" "$work/report.revalidate.json" ;; esac
                return 0
                ;;
            *)
                warn "ocvpn-probe: rc=$_probe_rc — откат на bash-путь"
                ;;
        esac
    fi

    while IFS= read -r url; do
        [[ -z "$url" ]] && continue
        if (( got >= n )); then break; fi
        hp="$(url_host_port "$url" 2>/dev/null)" || continue
        host="${hp% *}"; port="${hp##* }"
        [[ -n "$host" && -n "$port" ]] || continue
        if grep -qxF "$host $port" "$seen" 2>/dev/null; then continue; fi
        printf '%s %s\n' "$host" "$port" >> "$seen"
        if quarantine_blocked "$host" "$port" "" 2>/dev/null; then continue; fi
        if [[ "$validate" == "1" ]]; then
            attempts=$((attempts + 1))
            if (( attempts > maxattempts )); then break; fi
            prc=0
            node_probe_ok "$url" "$((got + 1))" || prc=$?
            if (( prc == 2 )); then
                warn "  ${host}:${port}: страна ${NODE_GEO_COUNTRY:-?} заблокирована — карантин ${GEO_QUARANTINE_HOURS} ч"
                quarantine_add "$host" "$port" "${NODE_GEO_IP:-}" \
                    "geo-block: страна ${NODE_GEO_COUNTRY:-?}" "$GEO_QUARANTINE_HOURS"
                continue
            fi
            (( prc == 0 )) || continue
        fi
        d="$work/node_$((got + 1))"; mkdir -p "$d"
        uri_to_xray "$url" "$d" >/dev/null 2>&1 || continue
        python3 - "$d/config.json" "$((got + 1))" "$prefix" >> "$nd" <<'POOLOB' || continue
import json
import sys

ob = json.load(open(sys.argv[1], encoding="utf-8"))["outbounds"][0]
ob["tag"] = sys.argv[3] + sys.argv[2]
print(json.dumps(ob))
POOLOB
        got=$((got + 1))
    done < "$pool"
    if (( got == 0 )); then
        err "balanced: нет валидных нод в подписке"
        return 1
    fi
    python3 - "$nd" "$out" <<'POOLARR'
import json
import sys

rows = [json.loads(line) for line in open(sys.argv[1], encoding="utf-8") if line.strip()]
json.dump(rows, open(sys.argv[2], "w", encoding="utf-8"), ensure_ascii=False)
POOLARR
    log "balanced: собрано нод: $got"
    return 0
}

emit_balanced_config() {
    local nodes_file="$1" tmp="$2" gnodes_file="${3:-}"
    [[ -r "$nodes_file" ]] || { err "balanced: нет файла нод $nodes_file"; return 1; }
    local strategy probe interval google_probe
    strategy="$(balance_strategy)"
    probe="${OCVPN_BALANCE_PROBE_URL:-https://api.opencode.ai}"
    interval="${OCVPN_BALANCE_PROBE_INTERVAL:-30s}"
    google_probe="${OCVPN_GOOGLE_PROBE_URL:-https://www.google.com/generate_204}"
    mkdir -p "$tmp" || return 1
    python3 - "$nodes_file" "$tmp/config.json" "$strategy" "$probe" "$interval" "$SOCKS_PORT" "$HTTP_PORT" "$REDIRECT_PORT" "${OCVPN_API_PORT:-10085}" "$gnodes_file" "$google_probe" <<'BALPY'
import json
import os
import sys

nodes_file, out, strategy, probe, interval, socks, http, red, api, gnodes_file, google_probe = sys.argv[1:12]
try:
    nodes = json.load(open(nodes_file, encoding="utf-8"))
except Exception:
    sys.exit("emit_balanced_config: bad nodes json")
if not isinstance(nodes, list) or not nodes:
    sys.exit("emit_balanced_config: no nodes")
gnodes = []
if gnodes_file and os.path.exists(gnodes_file):
    try:
        gnodes = json.load(open(gnodes_file, encoding="utf-8"))
    except Exception:
        gnodes = []
    if not isinstance(gnodes, list):
        gnodes = []

private = ["0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8",
           "169.254.0.0/16", "172.16.0.0/12", "192.168.0.0/16",
           "224.0.0.0/4", "240.0.0.0/4", "::1/128", "fc00::/7", "fe80::/10"]
cfg = {
    "log": {"loglevel": "warning"},
    "api": {"tag": "api", "services": ["HandlerService", "RoutingService"]},
    "inbounds": [
        {"tag": "socks", "port": int(socks), "listen": "127.0.0.1", "protocol": "socks",
         "settings": {"auth": "noauth", "udp": True}},
        {"tag": "http", "port": int(http), "listen": "127.0.0.1", "protocol": "http"},
        {"tag": "transparent", "port": int(red), "listen": "127.0.0.1",
         "protocol": "dokodemo-door",
         "settings": {"network": "tcp", "followRedirect": True},
         "sniffing": {"enabled": True, "destOverride": ["http", "tls"]}},
        {"tag": "api", "port": int(api), "listen": "127.0.0.1",
         "protocol": "dokodemo-door", "settings": {"address": "127.0.0.1"}},
    ],
    "outbounds": nodes + gnodes + [{"tag": "direct", "protocol": "freedom"}],
    "burstObservatory": {
        "subjectSelector": ["node-"],
        "pingConfig": {"destination": probe, "interval": interval, "timeout": "5s",
                       "httpMethod": "HEAD"},
    },
    "routing": {
        "domainStrategy": "AsIs",
        "balancers": [
            {"tag": "balanced", "selector": ["node-"],
             "strategy": {"type": strategy}},
        ],
        "rules": [
            {"type": "field", "inboundTag": ["api"], "outboundTag": "api"},
            {"type": "field", "outboundTag": "direct", "ip": private},
            {"type": "field", "network": "tcp,udp", "balancerTag": "balanced"},
        ],
    },
}
if gnodes:
    cfg["observatory"] = {"subjectSelector": ["gnode-"], "probeUrl": google_probe,
                          "probeInterval": interval, "enableConcurrency": True}
    cfg["routing"]["balancers"].append({"tag": "google", "selector": ["gnode-"],
                                        "strategy": {"type": strategy}})
    cfg["routing"]["rules"].insert(-1, {"type": "field", "domainSuffix": ["google.com"],
                                        "network": "tcp,udp", "balancerTag": "google"})
json.dump(cfg, open(out, "w", encoding="utf-8"), ensure_ascii=False, indent=2)
BALPY
}

parse_pinned_subs() {
    local file="$1"
    [[ -r "$file" ]] || { err "telegram: нет файла $file"; return 1; }
    python3 - "$file" <<'TGPY'
import json
import re
import sys

try:
    doc = json.load(open(sys.argv[1], encoding="utf-8"))
except Exception:
    sys.exit("parse_pinned_subs: bad json")

pm = ((doc.get("result") or {}).get("pinned_message")) or doc.get("pinned_message") or {}
rich = pm.get("rich_message") or {}
pat = re.compile(r'(?:vless|vmess|trojan|ss|socks5h|socks5|socks|https?)://[^\s<>"\']+')
out = []


def walk(node):
    if isinstance(node, dict):
        for value in node.values():
            walk(value)
    elif isinstance(node, list):
        for item in node:
            walk(item)
    elif isinstance(node, str):
        for url in pat.findall(node):
            url = url.rstrip(".,;)]}\'\"")
            if url and url not in out:
                out.append(url)


walk(rich)
sys.stdout.write("\n".join(out))
TGPY
}

vless_to_xray() {
    local url="$1"
    local tmp="$2"

    # Decode the URL - extract parts
    local uuid host port params
    # vless://UUID@HOST:PORT?params#name
    uuid=$(echo "$url" | sed -n 's|^vless://\([^@]*\)@.*|\1|p')
    host=$(echo "$url" | sed -n 's|^vless://[^@]*@\([^:]*\):.*|\1|p')
    port=$(echo "$url" | sed -n 's|^vless://[^@]*@[^:]*:\([0-9]*\).*|\1|p')
    params=$(echo "$url" | sed -n 's|^vless://[^?]*?\([^#]*\).*|\1|p')
    local name
    name=$(echo "$url" | sed -n 's|^.*#\([^"]*\)$|\1|p' | python3 -c "import sys,urllib.parse; print(urllib.parse.unquote(sys.stdin.read().strip()))" 2>/dev/null || echo "node-$RANDOM")

    # Parse params
    local security="none" flow="" sni="" fp="" pbk="" sid="" alpn="" type="tcp" path="" host_param=""
    local serviceName="" mode=""
    IFS='&' read -ra PARAM_ARR <<< "$params"
    for p in ${PARAM_ARR[@]+"${PARAM_ARR[@]}"}; do
        local key="${p%%=*}"
        local val="${p#*=}"
        case "$key" in
            security) security="$val" ;;
            flow)     flow="$val" ;;
            sni)      sni="$val" ;;
            fp)       fp="$val" ;;
            pbk)      pbk="$val" ;;
            sid)      sid="$val" ;;
            alpn)     alpn="$val" ;;
            type)     type="$val" ;;
            path)     path="$val" ;;
            host)     host_param="$val" ;;
            serviceName) serviceName="$val" ;;
            mode)     mode="$val" ;;
        esac
    done

    # URL-decode relevant params
    for v in path sni host_param serviceName; do
        local decoded
        decoded=$(printf '%s' "${!v}" | python3 -c "import sys,urllib.parse; print(urllib.parse.unquote(sys.stdin.read()))" 2>/dev/null || echo "${!v}")
        eval "$v=\$decoded"
    done

    [[ -n "$host" && -n "$port" && -n "$uuid" ]] || { warn "vless: битый URL"; return 1; }

    # Map xray network types (raw = reality over tcp)
    [[ "$type" == "raw" ]] && type="tcp"

    # Determine SNI: use sni param, fallback to host_param, fallback to host
    [[ -z "$sni" ]] && sni="${host_param:-$host}"
    # Host для ws/xhttp-заголовка: явный host=, иначе sni.
    local ws_host="${host_param:-$sni}"

    # Build TLS/reality settings
    local tls_settings=""
    local stream_settings=""

    if [[ "$security" == "reality" ]]; then
        stream_settings=$(cat <<REALITY_EOF
{
    "network": "$type",
    "security": "reality",
    "realitySettings": {
        "serverName": "$sni",
        "fingerprint": "${fp:-chrome}",
        "publicKey": "$pbk",
        "shortId": "$sid"
    }$(ws_stream_settings "$type" "$path" "$ws_host")
    $(xhttp_stream_settings "$type" "$path" "$ws_host" "$mode")
    $(grpc_stream_settings "$type" "$serviceName")
}
REALITY_EOF
)
    elif [[ "$security" == "tls" ]]; then
        local alpn_json=""
        if [[ -n "$alpn" ]]; then
            alpn_json=$(echo "$alpn" | python3 -c "import sys,urllib.parse
raw=urllib.parse.unquote(sys.stdin.read()).replace('h2%2Chttp%2F1.1','h2,http/1.1')
vals=[a.strip() for a in raw.split(',') if a.strip()]
print('\"alpn\": ['+','.join('\"'+a+'\"' for a in vals)+']')" 2>/dev/null || echo "")
        fi
        stream_settings=$(cat <<TLS_EOF
{
    "network": "$type",
    "security": "tls",
    "tlsSettings": {
        "serverName": "$sni",
        "allowInsecure": false$(if [[ -n "$alpn_json" ]]; then echo ",
        $alpn_json"; fi)
    }$(ws_stream_settings "$type" "$path" "$ws_host")
    $(xhttp_stream_settings "$type" "$path" "$ws_host" "$mode")
    $(grpc_stream_settings "$type" "$serviceName")
}
TLS_EOF
)
    else
        stream_settings=$(cat <<NONE_EOF
{
    "network": "$type"$(ws_stream_settings "$type" "$path" "$ws_host")
    $(xhttp_stream_settings "$type" "$path" "$ws_host" "$mode")
    $(grpc_stream_settings "$type" "$serviceName")
}
NONE_EOF
)
    fi

    # Build flow string
    local flow_str=""
    [[ -n "$flow" ]] && flow_str="\"flow\": \"$flow\","

    local proxy_json
    proxy_json=$(cat <<PROXY_EOF
{
            "tag": "proxy",
            "protocol": "vless",
            "settings": {
                "address": "$host",
                "port": $port,
                "id": "$uuid",
                "encryption": "none",
                $flow_str
                "level": 0
            },
            "streamSettings": $stream_settings
        }
PROXY_EOF
)
    emit_xray_config "$proxy_json" "$tmp"
}

# === vmess:// (base64 JSON) -> xray ===
vmess_to_xray() {
    local url="$1" tmp="$2"
    local b64="${url#vmess://}"
    b64="${b64%%#*}"
    local kv
    kv=$(printf '%s' "$b64" | python3 -c '
import sys, base64, json, shlex
raw = sys.stdin.read().strip()
raw += "=" * (-len(raw) % 4)
try:
    d = json.loads(base64.b64decode(raw).decode("utf-8", "replace"))
except Exception:
    sys.exit(1)
def g(k, default=""):
    v = d.get(k, default)
    return "" if v is None else str(v)
out = {
    "host": g("add"), "port": g("port"), "uuid": g("id"),
    "aid": g("aid", "0"), "scy": g("scy", "auto"),
    "net": g("net", "tcp"), "tls": g("tls", ""), "sni": g("sni"),
    "wshost": g("host"), "path": g("path", "/"), "type": g("type", "none"),
    "service": g("path") if g("net") == "grpc" else g("serviceName"),
    "alpn": g("alpn"),
}
for k, v in out.items():
    print(f"{k}={shlex.quote(v)}")
' 2>/dev/null) || { warn "vmess: не удалось распарсить"; return 1; }
    [[ -n "$kv" ]] || { warn "vmess: пустой конфиг"; return 1; }
    eval "$kv"
    [[ -n "$host" && -n "$port" && -n "$uuid" ]] || { warn "vmess: нет host/port/id"; return 1; }

    local type="${net:-tcp}"
    [[ "$type" == "h2" ]] && type="tcp"
    local security="none"
    [[ "$tls" == "tls" || "$tls" == "reality" ]] && security="tls"
    [[ -z "$sni" ]] && sni="${wshost:-$host}"

    local stream_settings
    if [[ "$security" == "tls" ]]; then
        stream_settings=$(cat <<VMESS_TLS
{
    "network": "$type",
    "security": "tls",
    "tlsSettings": {
        "serverName": "$sni",
        "allowInsecure": false
    }$(ws_stream_settings "$type" "$path" "${wshost:-$sni}")
    $(xhttp_stream_settings "$type" "$path" "${wshost:-$sni}" "")
    $(grpc_stream_settings "$type" "$service")
}
VMESS_TLS
)
    else
        stream_settings=$(cat <<VMESS_NONE
{
    "network": "$type"$(ws_stream_settings "$type" "$path" "${wshost:-$sni}")
    $(xhttp_stream_settings "$type" "$path" "${wshost:-$sni}" "")
    $(grpc_stream_settings "$type" "$service")
}
VMESS_NONE
)
    fi

    local proxy_json
    proxy_json=$(cat <<PROXY_EOF
{
            "tag": "proxy",
            "protocol": "vmess",
            "settings": {
                "address": "$host",
                "port": $port,
                "id": "$uuid",
                "alterId": ${aid:-0},
                "security": "${scy:-auto}",
                "level": 0
            },
            "streamSettings": $stream_settings
        }
PROXY_EOF
)
    emit_xray_config "$proxy_json" "$tmp"
}

# === trojan:// -> xray ===
trojan_to_xray() {
    local url="$1" tmp="$2"
    local pass host port params
    pass=$(printf '%s' "$url" | sed -n 's|^trojan://\([^@]*\)@.*|\1|p')
    host=$(printf '%s' "$url" | sed -n 's|^trojan://[^@]*@\([^:]*\):.*|\1|p')
    port=$(printf '%s' "$url" | sed -n 's|^trojan://[^@]*@[^:]*:\([0-9]*\).*|\1|p')
    params=$(printf '%s' "$url" | sed -n 's|^trojan://[^?]*?\([^#]*\).*|\1|p')
    pass=$(printf '%s' "$pass" | python3 -c "import sys,urllib.parse; print(urllib.parse.unquote(sys.stdin.read().strip()))" 2>/dev/null || printf '%s' "$pass")
    [[ -n "$host" && -n "$port" && -n "$pass" ]] || { warn "trojan: битый URL"; return 1; }

    local security="tls" sni="" fp="" alpn="" type="tcp" path="" host_param="" serviceName=""
    local p key val
    IFS='&' read -ra PARAM_ARR <<< "$params"
    for p in ${PARAM_ARR[@]+"${PARAM_ARR[@]}"}; do
        key="${p%%=*}"; val="${p#*=}"
        case "$key" in
            security) security="$val" ;;
            sni) sni="$val" ;;
            fp) fp="$val" ;;
            alpn) alpn="$val" ;;
            type) type="$val" ;;
            path) path="$val" ;;
            host) host_param="$val" ;;
            serviceName) serviceName="$val" ;;
        esac
    done
    for v in path sni host_param serviceName; do
        local decoded
        decoded=$(printf '%s' "${!v}" | python3 -c "import sys,urllib.parse; print(urllib.parse.unquote(sys.stdin.read()))" 2>/dev/null || printf '%s' "${!v}")
        eval "$v=\$decoded"
    done
    [[ "$type" == "raw" ]] && type="tcp"
    [[ -z "$sni" ]] && sni="${host_param:-$host}"
    local ws_host="${host_param:-$sni}"

    local alpn_json=""
    if [[ -n "$alpn" ]]; then
        alpn_json=$(printf '%s' "$alpn" | python3 -c "import sys,urllib.parse
raw=urllib.parse.unquote(sys.stdin.read().strip())
vals=[a.strip() for a in raw.split(',') if a.strip()]
print('\"alpn\": ['+','.join('\"'+a+'\"' for a in vals)+']')" 2>/dev/null || echo "")
    fi

    local stream_settings
    if [[ "$security" == "tls" ]]; then
        stream_settings=$(cat <<TROJAN_TLS
{
    "network": "$type",
    "security": "tls",
    "tlsSettings": {
        "serverName": "$sni",
        "allowInsecure": false$(if [[ -n "$alpn_json" ]]; then echo ",
        $alpn_json"; fi)
    }$(ws_stream_settings "$type" "$path" "$ws_host")
    $(xhttp_stream_settings "$type" "$path" "$ws_host" "")
    $(grpc_stream_settings "$type" "$serviceName")
}
TROJAN_TLS
)
    else
        stream_settings=$(cat <<TROJAN_NONE
{
    "network": "$type"$(ws_stream_settings "$type" "$path" "$ws_host")
    $(xhttp_stream_settings "$type" "$path" "$ws_host" "")
    $(grpc_stream_settings "$type" "$serviceName")
}
TROJAN_NONE
)
    fi

    local proxy_json
    proxy_json=$(cat <<PROXY_EOF
{
            "tag": "proxy",
            "protocol": "trojan",
            "settings": {
                "servers": [
                    { "address": "$host", "port": $port, "password": "$pass" }
                ]
            },
            "streamSettings": $stream_settings
        }
PROXY_EOF
)
    emit_xray_config "$proxy_json" "$tmp"
}

# === ss:// (Shadowsocks, SIP002 и legacy) -> xray ===
ss_to_xray() {
    local url="$1" tmp="$2"
    local body="${url#ss://}"
    body="${body%%#*}"
    case "$body" in *\?*) body="${body%%\?*}" ;; esac

    local method="" password="" host="" port="" userinfo=""
    if [[ "$body" == *"@"* ]]; then
        userinfo="${body%@*}"
        host="${body##*@}"; host="${host%%/*}"
        # userinfo: base64(method:pass) либо method:pass (url-encoded)
        local dec
        dec=$(printf '%s' "$userinfo" | python3 -c "import sys,base64
s=sys.stdin.read().strip(); s+='='*(-len(s)%4)
try: print(base64.b64decode(s).decode('utf-8','replace'))
except Exception: sys.exit(1)" 2>/dev/null)
        if [[ -n "$dec" && "$dec" == *:* ]]; then
            userinfo="$dec"
        else
            userinfo=$(printf '%s' "$userinfo" | python3 -c "import sys,urllib.parse; print(urllib.parse.unquote(sys.stdin.read().strip()))")
        fi
    else
        local dec
        dec=$(printf '%s' "$body" | python3 -c "import sys,base64
s=sys.stdin.read().strip(); s+='='*(-len(s)%4)
print(base64.b64decode(s).decode('utf-8','replace'))" 2>/dev/null) || { warn "ss: не удалось декодировать"; return 1; }
        userinfo="${dec%@*}"; host="${dec##*@}"
    fi
    method="${userinfo%%:*}"; password="${userinfo#*:}"
    port="${host##*:}"; host="${host%:*}"
    [[ -n "$host" && -n "$port" && -n "$method" && -n "$password" ]] \
        || { warn "ss: битый URL"; return 1; }

    local proxy_json
    proxy_json=$(cat <<PROXY_EOF
{
            "tag": "proxy",
            "protocol": "shadowsocks",
            "settings": {
                "servers": [
                    { "address": "$host", "port": $port, "method": "$method", "password": "$password" }
                ]
            },
            "streamSettings": { "network": "tcp" }
        }
PROXY_EOF
)
    emit_xray_config "$proxy_json" "$tmp"
}

# === http:// / https:// (HTTP(S)-прокси) -> xray ===
http_to_xray() {
    local url="$1" tmp="$2"
    local scheme="${url%%://*}"
    local rest="${url#*://}"; rest="${rest%%#*}"
    local userinfo="" hostport
    if [[ "$rest" == *"@"* ]]; then
        userinfo="${rest%@*}"; hostport="${rest##*@}"
    else
        hostport="$rest"
    fi
    hostport="${hostport%%[/?]*}"
    [[ "$hostport" == *:* ]] || { warn "http: нет порта"; return 1; }
    local host="${hostport%:*}" port="${hostport##*:}"
    local user="" pass=""
    if [[ -n "$userinfo" ]]; then
        user=$(printf '%s' "${userinfo%%:*}" | python3 -c "import sys,urllib.parse; print(urllib.parse.unquote(sys.stdin.read().strip()))" 2>/dev/null || printf '%s' "${userinfo%%:*}")
        if [[ "$userinfo" == *:* ]]; then
            pass=$(printf '%s' "${userinfo#*:}" | python3 -c "import sys,urllib.parse; print(urllib.parse.unquote(sys.stdin.read().strip()))" 2>/dev/null || printf '%s' "${userinfo#*:}")
        fi
    fi
    local users_json=""
    if [[ -n "$user" ]]; then
        users_json=",
                    \"users\": [ { \"user\": \"$user\", \"pass\": \"$pass\" } ]"
    fi
    local stream_settings='{ "network": "tcp" }'
    [[ "$scheme" == "https" ]] && stream_settings=$(cat <<HTTP_TLS
{
    "network": "tcp",
    "security": "tls",
    "tlsSettings": { "serverName": "$host", "allowInsecure": false }
}
HTTP_TLS
)

    local proxy_json
    proxy_json=$(cat <<PROXY_EOF
{
            "tag": "proxy",
            "protocol": "http",
            "settings": {
                "servers": [
                    { "address": "$host", "port": $port$users_json }
                ]
            },
            "streamSettings": $stream_settings
        }
PROXY_EOF
)
    emit_xray_config "$proxy_json" "$tmp"
}

# === socks:// socks5:// socks5h:// (SOCKS5-прокси) -> xray ===
# SOCKS4 в Xray-outbound нет — такие ключи пропускаем (is_supported_key вернёт 1).
socks_to_xray() {
    local url="$1" tmp="$2"
    local rest="${url#*://}"; rest="${rest%%#*}"
    local userinfo="" hostport
    if [[ "$rest" == *"@"* ]]; then
        userinfo="${rest%@*}"; hostport="${rest##*@}"
    else
        hostport="$rest"
    fi
    hostport="${hostport%%[/?]*}"
    [[ "$hostport" == *:* ]] || { warn "socks: нет порта"; return 1; }
    local host="${hostport%:*}" port="${hostport##*:}"
    local user="" pass=""
    if [[ -n "$userinfo" ]]; then
        user=$(printf '%s' "${userinfo%%:*}" | python3 -c "import sys,urllib.parse; print(urllib.parse.unquote(sys.stdin.read().strip()))" 2>/dev/null || printf '%s' "${userinfo%%:*}")
        [[ "$userinfo" == *:* ]] && pass=$(printf '%s' "${userinfo#*:}" | python3 -c "import sys,urllib.parse; print(urllib.parse.unquote(sys.stdin.read().strip()))" 2>/dev/null || printf '%s' "${userinfo#*:}")
    fi
    local users_json=""
    if [[ -n "$user" ]]; then
        users_json=",
                    \"users\": [ { \"user\": \"$user\", \"pass\": \"$pass\" } ]"
    fi

    local proxy_json
    proxy_json=$(cat <<PROXY_EOF
{
            "tag": "proxy",
            "protocol": "socks",
            "settings": {
                "servers": [
                    { "address": "$host", "port": $port$users_json }
                ]
            },
            "streamSettings": { "network": "tcp" }
        }
PROXY_EOF
)
    emit_xray_config "$proxy_json" "$tmp"
}

# === Диспетчер по схеме URL ===
uri_to_xray() {
    case "$1" in
        vless://*)   vless_to_xray "$@" ;;
        vmess://*)   vmess_to_xray "$@" ;;
        trojan://*)  trojan_to_xray "$@" ;;
        ss://*)      ss_to_xray "$@" ;;
        http://*|https://*) http_to_xray "$@" ;;
        socks://*|socks5://*|socks5h://*) socks_to_xray "$@" ;;
        *) warn "Неподдерживаемый протокол: ${1%%://*}://"; return 1 ;;
    esac
}

# === TCP-пинг до VLESS-сервера (быстрая проверка живости) ===
# Вывод: latency_ms host port
ping_host() {
    local host="$1" port="$2"
    # timeout/gtimeout в macOS нет, а date +%s%N поддерживается не везде —
    # TCP-пробу и замер делаем через python3 (он и так обязателен для скрипта).
    python3 - "$host" "$port" "$PING_TIMEOUT" <<'PY' 2>/dev/null || echo "99999 $host $port"
import socket, sys, time
host, port, secs = sys.argv[1], int(sys.argv[2]), float(sys.argv[3])
s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
s.settimeout(secs)
t0 = time.time()
try:
    s.connect((host, port))
except Exception:
    sys.exit(1)
s.close()
print(int((time.time() - t0) * 1000), host, port)
PY
}

# === Универсальный разбор host:port для vless/vmess/trojan/ss ===
url_host_port() {
    local url="$1"
    local scheme="${url%%://*}" body hostport dec hp
    case "$scheme" in
        vless|trojan|http|https|socks|socks5|socks5h)
            hostport="${url#*://}"; hostport="${hostport##*@}"; hostport="${hostport%%[/?#]*}"
            ;;
        ss)
            body="${url#ss://}"; body="${body%%#*}"; body="${body%%\?*}"
            if [[ "$body" == *"@"* ]]; then
                hostport="${body##*@}"; hostport="${hostport%%/*}"
            else
                dec=$(printf '%s' "$body" | python3 -c "import sys,base64
s=sys.stdin.read().strip(); s+='='*(-len(s)%4)
print(base64.b64decode(s).decode('utf-8','replace'))" 2>/dev/null) || return 1
                hostport="${dec##*@}"
            fi
            ;;
        vmess)
            body="${url#vmess://}"; body="${body%%#*}"
            hp=$(printf '%s' "$body" | python3 -c "import sys,base64,json
s=sys.stdin.read().strip(); s+='='*(-len(s)%4)
d=json.loads(base64.b64decode(s).decode('utf-8','replace'))
print(str(d.get('add',''))+' '+str(d.get('port','')))" 2>/dev/null) || return 1
            printf '%s' "$hp"
            return 0
            ;;
        *) return 1 ;;
    esac
    [[ "$hostport" == *:* ]] || return 1
    printf '%s %s' "${hostport%:*}" "${hostport##*:}"
}

# Пул непробованных поддерживаемых ключей (исключая строки из tried_file).
candidate_pool() {
    local subs_file="$1" tried_file="${2:-}" u
    while IFS= read -r u; do
        [[ -z "$u" ]] && continue
        is_supported_key "$u" || continue
        if [[ -n "$tried_file" && -s "$tried_file" ]] \
            && grep -qxF -- "$u" "$tried_file" 2>/dev/null; then
            continue
        fi
        printf '%s\n' "$u"
    done < <(grep -E "$SUPPORTED_RE" "$subs_file" | ru_filter)
}

# === Отбор N случайных НЕпробованных ключей по короткому TCP-пингу ===
# $2 — файл уже забракованных ключей (исключаются в текущем цикле).
# Вывод: "<latency>\t<url>" (устойчиво к пробелам в URL/названии).
select_candidates() {
    local subs_file="$1" tried_file="${2:-}"
    local poolfile="$TMPDIR/pool.txt"
    local pool=()
    while IFS= read -r u; do
        pool+=("$u")
    done < <(candidate_pool "$subs_file" "$tried_file" | shuffle | head -n "${BATCH_SIZE}")
    printf '%s\n' "${pool[@]:-}" > "$poolfile" 2>/dev/null || true

    # Параллельный пинг всех N
    log "Пингую ${BATCH_SIZE} случайных серверов..." >&2
    local results="$TMPDIR/ping_results.txt"
    : > "$results"
    local url host port hp
    while IFS= read -r url; do
        [[ -z "$url" ]] && continue
        hp="$(url_host_port "$url")" || continue
        host="${hp% *}"; port="${hp##* }"
        [[ -n "$host" && -n "$port" ]] || continue
        ping_host "$host" "$port" | awk -v u="$url" '{print $1"\t"u}' >> "$results" &
    done < "$poolfile"
    wait

    # Сортируем по latency, отбрасываем недоступные
    sort -n "$results" | awk -F'\t' '$1 < 99999' | head -n "${MAX_TRIES}"
}

# GitHub blob -> raw: иначе curl качает HTML-страницу, а не текст ключей.
normalize_subs_url() {
    local u="$1"
    if [[ "$u" =~ ^https?://github\.com/([^/]+)/([^/]+)/blob/(.+)$ ]]; then
        printf 'https://raw.githubusercontent.com/%s/%s/%s' \
            "${BASH_REMATCH[1]}" "${BASH_REMATCH[2]}" "${BASH_REMATCH[3]}"
    elif [[ "$u" =~ ^https?://github\.com/([^/]+)/([^/]+)/raw/(.+)$ ]]; then
        printf 'https://raw.githubusercontent.com/%s/%s/%s' \
            "${BASH_REMATCH[1]}" "${BASH_REMATCH[2]}" "${BASH_REMATCH[3]}"
    else
        printf '%s' "$u"
    fi
}

# Один источник -> ключи в stdout. Источник: готовый ключ, локальный файл
# (может содержать и ключи, и URL-ы подписок) или http(s)-URL подписки.
_fetch_one_source() {
    local src="$1"
    [[ -z "$src" || "$src" == \#* ]] && return 0
    # готовый прокси-ключ (http/https тут НЕ ключ — см. ниже, это источник-подписка)
    if [[ "$src" =~ ^(vless|vmess|trojan|ss|socks|socks5|socks5h):// ]]; then
        printf '%s\n' "$src"
        return 0
    fi
    # http(s)://host:port — это HTTP-прокси-ключ, а не ссылка на подписку
    if [[ "$src" =~ ^https?://[^/]+:[0-9]+ ]]; then
        printf '%s\n' "$src"
        return 0
    fi
    # локальный файл: рекурсивно разбираем строки (обрезаем \r и пробелы —
    # подписки из Windows/панелей бывают с CRLF и отступами)
    if [[ -f "$src" ]]; then
        local line
        while IFS= read -r line || [[ -n "$line" ]]; do
            line="${line%$'\r'}"
            line="${line#"${line%%[![:space:]]*}"}"
            line="${line%"${line##*[![:space:]]}"}"
            [[ -z "$line" ]] && continue
            _fetch_one_source "$line"
        done < "$src"
        return 0
    fi
    # URL подписки
    if [[ "$src" =~ ^https?:// ]]; then
        local url raw
        url="$(normalize_subs_url "$src")"
        [[ "$url" != "$src" ]] && log "  GitHub blob → raw: $(_mask_url "$url")"
        raw="$(mktemp "$TMPDIR/src.XXXXXX")"
        if ! curl -fsSL --connect-timeout 10 "$url" -o "$raw" 2>/dev/null; then
            err "  не удалось скачать источник: $(_mask_url "$src")"
            rm -f "$raw"
            return 1
        fi
        if grep -qE "$SUPPORTED_RE" "$raw"; then
            cat "$raw"
        elif base64 -d < "$raw" 2>/dev/null | grep -E "$SUPPORTED_RE" >/dev/null; then
            base64 -d < "$raw"
        else
            # возможно, это текстовый файл со списком ссылок на подписки
            local l
            while IFS= read -r l || [[ -n "$l" ]]; do
                l="${l%$'\r'}"
                l="${l#"${l%%[![:space:]]*}"}"
                l="${l%"${l##*[![:space:]]}"}"
                [[ -z "$l" || "$l" == \#* ]] && continue
                [[ "$l" =~ ^https?:// ]] && _fetch_one_source "$l"
            done < "$raw"
        fi
        rm -f "$raw"
        return 0
    fi
    warn "  пропускаю непонятный источник: $(_mask_url "$src")"
    return 1
}

# Источники ключей в порядке приоритета — по одному в строке.
# Та же логика, что и в download_subscription: баннер при старте не врёт.
subs_source_list() {
    if [[ -n "${OCVPN_SUBS_FILE:-}" ]]; then
        printf '%s\n' "$OCVPN_SUBS_FILE"
        return 0
    fi
    if [[ -n "${OCVPN_SUBS_URL:-}" ]]; then
        printf '%s\n' "$OCVPN_SUBS_URL"
        return 0
    fi
    local f line see=0 printed_default=0
    if (( FIRST_RUN_AFTER_UPDATE )); then
        printf '%s\n%s\n' "$SUBS_FALLBACK_URL" "$SUBS_EXTRA_URL"
        printed_default=1
    fi
    for f in "${OCVPN_USER_HOME:-$HOME}/.ocvpn-subs-url" "$SYS_SUBS_FILE"; do
        [[ -s "$f" && -r "$f" ]] || continue
        while IFS= read -r line || [[ -n "$line" ]]; do
            [[ -z "$line" || "$line" == \#* ]] && continue
            if (( printed_default )) && [[ "$line" == "$SUBS_FALLBACK_URL" || "$line" == "$SUBS_EXTRA_URL" ]]; then continue; fi
            printf '%s\n' "$line"
            see=1
        done < "$f"
        break
    done
    (( see || printed_default )) || printf '%s\n%s\n' "$SUBS_FALLBACK_URL" "$SUBS_EXTRA_URL"
}

# === Сбор ключей из всех источников (env > ~/.ocvpn-subs-url > /etc/ocvpn/subs-url).
# Файл может содержать НЕСКОЛЬКО ссылок (по строке) — берём все разом. ===
download_subscription() {
    local out="$1" src
    : > "$out"

    if [[ -n "${OCVPN_SUBS_FILE:-}" && ! -f "$OCVPN_SUBS_FILE" ]]; then
        err "Файл ключей не найден: $OCVPN_SUBS_FILE"
        return 1
    fi
    while IFS= read -r src; do
        if [[ -n "$src" ]]; then
            _fetch_one_source "$src" >> "$out"
        fi
    done < <(subs_source_list)

    # оставляем только поддерживаемые схемы и убираем дубли
    if [[ -s "$out" ]]; then
        sed -e 's/\r$//' -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//' "$out" \
            | grep -E "$SUPPORTED_RE" | sort -u > "$out.uniq" || true
        mv "$out.uniq" "$out"
    fi
    [[ -s "$out" ]] || { err "В источниках нет поддерживаемых ключей"; return 1; }
    log "Ключей собрано: $(grep -c . "$out")."
}

# Источник подписки в начале foreground-запуска. Для --daemon не зовём:
# там весь вывод и так уходит в лог.
print_subs_banner() {
    local src
    if [[ -n "${OCVPN_SUBS_FILE:-}" ]]; then
        log "Подписка: файл ключей $OCVPN_SUBS_FILE"
        return 0
    fi
    while IFS= read -r src; do
        log "Подписка: $(_mask_url "$src")"
    done < <(subs_source_list)
}

# Поддерживаем ли ключ (vless/vmess/trojan/ss; типы транспорта, что умеет xray)
is_supported_key() {
    local url="$1" t scheme
    scheme="${url%%://*}"
    case "$scheme" in
        vmess|ss|http|https|socks|socks5|socks5h) return 0 ;;
        vless|trojan) ;;
        *) return 1 ;;
    esac
    # тип берём строго из параметра type=, а не из подстроки во всём URL
    t=$(printf '%s' "$url" | sed -n 's/.*[?&]type=\([^&#]*\).*/\1/p')
    [[ -z "$t" ]] && t="tcp"
    case "$t" in
        tcp|raw|ws|grpc|xhttp) ;;
        *) return 1 ;;
    esac
    # xhttp c sing-box extra (packet-up/upstream) пока не поддерживаем в xray
    case "$url" in
        *"extra="*) return 1 ;;
    esac
    return 0
}

# РФ-ноды не подходят (гео/блокировки). Метку (fragment) percent-декодируем и
# ловим: флаг 🇷🇺, латиницу (RU/RUS/RUSSIA/RF) и кириллицу (РУ/РУС/РФ/РОССИЯ),
# плюс города — по границам слов, чтобы не цеплять Belarus/Peru/Brunei.
# Отключается OCVPN_SKIP_RU=0.
ru_filter() {
    if [[ "${OCVPN_SKIP_RU:-1}" == 0 ]]; then
        cat
        return 0
    fi
    # Нет python — не теряем ключи, пропускаем без РФ-фильтра.
    command -v python3 >/dev/null 2>&1 || { cat; return 0; }
    local _rf_in
    _rf_in="$(cat)"
    printf '%s\n' "$_rf_in" | python3 -X utf8 -c "
import sys, re, urllib.parse
FLAG = '\U0001F1F7\U0001F1FA'
# Короткие/неоднозначные токены — строго по границам слова (чтобы не задеть
# Peru/Brunei/Prussia/Румынию/Беларусь).
SHORT = re.compile(r'(?<![a-zа-яё])(russia|russian|rus|ru|rf|msk|spb|рус|ру|рф|мск|спб)(?![a-zа-яё])', re.I)
# Отличимые основы — подстрокой (ловит падежи/окончания: Россия, Москва, Казань…).
STEMS = (
 'rusfed','moscow','moskva','piter','petersburg','sankt','novosibir',
 'yekaterinburg','ekaterinburg','krasnodar','chelyabinsk','voronezh','volgograd',
 'krasnoyarsk','saratov','tyumen','izhevsk','barnaul','irkutsk','khabarovsk',
 'vladivostok','yaroslavl','orenburg','kemerovo','ryazan','astrakhan','lipetsk',
 'cheboksary','kaliningrad','stavropol','bryansk','ivanovo','belgorod','surgut',
 'arkhangelsk','murmansk','saransk','yakutsk','samara','rostov','kazan','tomsk',
 'smolensk','kaluga','vladimir','kirov','sochi','perm',
 'русск','росси','москв','новосиб','екатеринбург','краснодар','челябинск',
 'воронеж','волгоград','красноярск','саратов','тюмен','ижевск','барнаул',
 'иркутск','хабаровск','владивосток','ярослав','оренбург','кемеров','рязан',
 'астрахан','липецк','чебоксар','калининград','ставропол','брянск','иванов',
 'белгород','сургут','архангельск','мурманск','саранск','якутск','петербург',
 'питер','санкт','самар','ростов','казан','томск','вологд','смоленск','калуг',
 'владимир','киров','сочи','перм','омск','уфа','тула','твер','курск','пенз',
)
for line in sys.stdin:
    line = line.rstrip('\n')
    if not line:
        continue
    frag = urllib.parse.unquote(line.split('#', 1)[1]).lower() if '#' in line else ''
    if FLAG in frag or SHORT.search(frag) or any(s in frag for s in STEMS):
        continue
    sys.stdout.write(line + '\n')
" || printf '%s\n' "$_rf_in"
}

# === Автопереключение при лимитах и геоблоке opencode/zen/go ===
# Триггерит IP-лимиты opencode.ai/zen/go (free-tier лимитируется по IP —
# смена выходного IP сбрасывает лимит) и геоблок «not available in your
# country»: это свойство страны exit-ноды, ротация на ноду из разрешённой
# страны лечит. Аккаунтные лимиты (ollama, баланс, биллинг) и сетевые ошибки —
# НЕ триггерят: смена IP там не поможет.
# Карантин: в исходниках opencode фиксированного N нет — сервер присылает
# динамический reset (x-ratelimit-reset / retry-after), клиент показывает
# «Usage limit reached. It will reset in N minutes/hours/days». Если такой
# хинт есть в строке лога — карантин выставляется по нему (+запас), иначе
# QUARANTINE_HOURS по умолчанию.
OCVPN_STATE_DIR="${OCVPN_STATE_DIR:-${OCVPN_USER_HOME:-$HOME}/.local/share/ocvpn}"
QUARANTINE_FILE="$OCVPN_STATE_DIR/quarantine.tsv"
ROTATIONS_LOG="$OCVPN_STATE_DIR/rotations.tsv"
ACTIVE_FILE="$OCVPN_STATE_DIR/active.env"
WATCH_PIDFILE="$OCVPN_STATE_DIR/watch.pid"
LAST_ROTATE_FILE="$OCVPN_STATE_DIR/last_rotate"
REASON_FILE="$OCVPN_STATE_DIR/rotate.reason"
ROTATE_HOUR_FILE="$OCVPN_STATE_DIR/rotate_hour"
QUARANTINE_HOURS="${OCVPN_QUARANTINE_HOURS:-6}"
GEO_QUARANTINE_HOURS="${OCVPN_GEO_QUARANTINE_HOURS:-12}"
# Страны exit-нод, из которых opencode отвечает «not available in your country».
# Такие ноды не берём в пул и не поднимаем одиночным ключом.
BLOCKED_COUNTRIES="${OCVPN_BLOCKED_COUNTRIES:-RU,BY}"
ROTATE_COOLDOWN="${OCVPN_ROTATE_COOLDOWN:-600}"
ROTATE_MAX_PER_HOUR="${OCVPN_ROTATE_MAX_PER_HOUR:-6}"
OPENCODE_LOG="${OCVPN_OPENCODE_LOG:-${OCVPN_USER_HOME:-$HOME}/.local/share/opencode/log/opencode.log}"

# Под sudo состояние пишется в ДОМ пользователя, но владельцем файлов становится
# root — после этого обычный (не-root) запуск и GUI получают «Permission denied»
# на quarantine.tsv. Отдаём каталог владельцу домашнего каталога.
_chown_to_user() { # путь
    [[ "$(id -u 2>/dev/null || echo 1)" == "0" && -n "${OCVPN_USER_HOME:-}" ]] || return 0
    [[ -e "$1" ]] || return 0
    local uid gid
    if is_macos; then
        uid="$(stat -f '%u' "$OCVPN_USER_HOME" 2>/dev/null)"
        gid="$(stat -f '%g' "$OCVPN_USER_HOME" 2>/dev/null)"
    else
        uid="$(stat -c '%u' "$OCVPN_USER_HOME" 2>/dev/null)"
        gid="$(stat -c '%g' "$OCVPN_USER_HOME" 2>/dev/null)"
    fi
    [[ -n "$uid" && -n "$gid" ]] || return 0
    chown -R "$uid:$gid" "$1" 2>/dev/null || true
}

_fix_state_owner() {
    [[ "${_STATE_OWNER_FIXED:-0}" == "1" ]] && return 0
    _STATE_OWNER_FIXED=1
    _chown_to_user "$OCVPN_STATE_DIR"
}
ACTIVE_HOST=""; ACTIVE_PORT=""; ACTIVE_LABEL=""; ACTIVE_EXIT_IP=""

ROTATE_PATTERNS=(
    "Rate limit exceeded"
    "Too many requests"
    "status 429"
    "429 Too Many"
    "HTTP 429"
    "usage limit.*reset in"
    "account_rate_limit"
    "Invalid credential"
    "Access denied by security policy"
)
EXCLUDE_PATTERNS=(
    "ollama"
    "Insufficient balance"
    "/billing"
    "Forbidden"
    "Model is disabled"
    "Cannot connect"
    "Task cancelled"
)
# Геоблок: opencode не отдаёт модель из страны exit-ноды. Лечится ротацией,
# поэтому ротируем, но только когда это реальная ошибка, а не текст, который
# пользователь вставил в чат.
GEO_BLOCK_PATTERNS=(
    "HTTP 451"
    "status 451"
    "not available in your country"
    "not available in your region"
    "not supported in your country"
    "not supported in your region"
    "unavailable in your area"
    "geo.?block"
    "geo restricted"
    "forbidden.*country"
    "blocked.*region"
)
is_geo_error_line() {
    local line="$1" p
    printf '%s' "$line" | grep -qiE 'level=ERROR|AI[._]Error|AI_APICallError|error\.error=' || return 1
    for p in "${GEO_BLOCK_PATTERNS[@]}"; do
        if printf '%s' "$line" | grep -qiE -- "$p"; then
            return 0
        fi
    done
    return 1
}

# 0 = строка лога — IP-лимит или геоблок opencode/zen/go, надо ротировать
is_rotatable_limit() {
    local line="$1" p
    for p in "${EXCLUDE_PATTERNS[@]}"; do
        if printf '%s' "$line" | grep -qiF -- "$p"; then
            return 1
        fi
    done
    is_geo_error_line "$line" && return 0
    for p in "${ROTATE_PATTERNS[@]}"; do
        if printf '%s' "$line" | grep -qiE -- "$p"; then
            return 0
        fi
    done
    return 1
}

# Карантин в часах по хинту «reset in N minute/hour/day», иначе дефолт
parse_reset_hours() {
    local line="$1" n unit h
    # Геоблок считается самим сервером бессрочным для этой страны — держим ноду
    # в карантине GEO_QUARANTINE_HOURS, а не стандартные 6 часов.
    if is_geo_error_line "$line"; then
        echo "$GEO_QUARANTINE_HOURS"
        return 0
    fi
    if [[ "$line" =~ [Rr]eset\ in\ ([0-9]+)\ (minute|hour|day) ]]; then
        n="${BASH_REMATCH[1]}"; unit="${BASH_REMATCH[2]}"
        case "$unit" in
            minute) h=$(( (n + 59) / 60 )); [[ $h -lt 1 ]] && h=1 ;;
            hour)   h="$n" ;;
            day)    h=$(( n * 24 )) ;;
        esac
        [[ $h -gt 168 ]] && h=168
        echo "$h"
    else
        echo "$QUARANTINE_HOURS"
    fi
}

quarantine_prune() {
    mkdir -p "$OCVPN_STATE_DIR"
    _fix_state_owner
    touch "$QUARANTINE_FILE"
    local now tmp
    now=$(date +%s)
    tmp="$(mktemp "${OCVPN_STATE_DIR}/q.XXXXXX")"
    awk -F'\t' -v now="$now" '$4 > now' "$QUARANTINE_FILE" > "$tmp"
    mv "$tmp" "$QUARANTINE_FILE"
}

# quarantine_add host port exit_ip reason hours
quarantine_add() {
    local host="$1" port="$2" ip="$3" reason="$4" hours="${5:-$QUARANTINE_HOURS}"
    local clean
    clean="$(printf '%s' "$reason" | tr '\t\n' '  ' | cut -c1-160)"
    quarantine_prune
    local exp
    exp=$(($(date +%s) + hours * 3600))
    printf '%s\t%s\t%s\t%s\t%s\n' "$host" "$port" "$ip" "$exp" "$clean" >> "$QUARANTINE_FILE"
    log "Карантин: ${host}:${port} / ${ip} на ${hours} ч"
}

# quarantine_blocked host port exit_ip → 0 если сервер или exit IP в карантине
quarantine_blocked() {
    local host="$1" port="$2" ip="$3"
    quarantine_prune
    [[ -s "$QUARANTINE_FILE" ]] || return 1
    awk -F'\t' -v h="$host" -v p="$port" -v ip="$ip" \
        '($1 == h && $2 == p) || (ip != "" && $3 == ip) {found=1} END{exit !found}' \
        "$QUARANTINE_FILE"
}

quarantine_count() {
    quarantine_prune
    local n
    n="$(awk 'NF{c++} END{print c+0}' "$QUARANTINE_FILE" 2>/dev/null || echo 0)"
    printf '%s' "${n:-0}"
}

# === Проверка доступности моделей через opencode API (geo-block детект) ===
# После HTTP 204 (VPN жив) делаем минимальный запрос к opencode API
# с конкретными free-моделями, которые реально блокируются по GeoIP.
# Если хотя бы одна free-модель доступна — регион ОК.
# Если ВСЕ free-модели вернули geo-block — exit IP нерабочий.
# Возвращает 0 = доступно (хотя бы одна free OK), 1 = все заблокированы.
FREE_MODELS=(
    "deepseek-v4.1-flash-free"
    "mimo-v2.6-flash-free"
    "nemotron-3.5-lightning-free"
)
# OpenCode v2: инференс живёт на opencode.ai/inference/openai/v1 (api.opencode.ai — 404).
OPENCODE_API_URL="https://opencode.ai/inference/openai/v1/chat/completions"
OPENCODE_MODELS_URL="https://opencode.ai/inference/openai/v1/models"
# GEO_BLOCK_PATTERNS объявлены выше — рядом с is_geo_error_line.
check_model_available() {
    # Выключатель приватности: при 0 не читаем auth.json/opencode.db и не шлём ping.
    if [[ "${OCVPN_MODEL_PROBE:-1}" == "0" ]]; then
        return 0
    fi
    local api_key=""
    local auth_file="${OCVPN_USER_HOME:-$HOME}/.local/share/opencode/auth.json"
    if [[ -f "$auth_file" ]]; then
        api_key=$(python3 -c "
import json
try:
    d = json.load(open('$auth_file'))
except Exception:
    d = {}
for name in sorted(d):
    if name.startswith('opencode') and isinstance(d[name], dict) and d[name].get('key'):
        print(d[name]['key'])
        break
" 2>/dev/null) || true
    fi
    # OpenCode v2 держит ключи не в auth.json, а в SQLite (opencode.db):
    # без фолбэка проверка моделей молча пропускалась.
    if [[ -z "$api_key" ]]; then
        local db_file="${OCVPN_USER_HOME:-$HOME}/.local/share/opencode/opencode.db"
        if [[ -f "$db_file" ]]; then
            api_key=$(python3 -c "
import sqlite3, json
try:
    con = sqlite3.connect('file:' + '$db_file' + '?mode=ro', uri=True)
    for (v,) in con.execute(\"select value from credential where integration_id like 'opencode%' and active=1 order by time_created\"):
        try:
            d = json.loads(v)
        except Exception:
            continue
        if isinstance(d, dict) and d.get('key'):
            print(d['key'])
            break
except Exception:
    pass
" 2>/dev/null) || true
        fi
    fi
    if [[ -z "$api_key" ]]; then
        warn "  нет ключа opencode (ни auth.json, ни opencode.db) — пропускаю проверку моделей"
        return 0
    fi
    local ok_count=0 blocked_count=0
    # Список free-моделей тянем с /models (он меняется); статический — фолбэк.
    local models=("${FREE_MODELS[@]}")
    local dyn
    dyn=$(curl -s --proxy "socks5h://127.0.0.1:$SOCKS_PORT" \
            --connect-timeout 5 --max-time 8 \
            -H "Authorization: Bearer $api_key" "$OPENCODE_MODELS_URL" 2>/dev/null \
        | python3 -c "
import sys, json
try:
    d = json.load(sys.stdin)
    ids = [m['id'] for m in d.get('data', []) if str(m.get('id', '')).endswith('-free')]
    print('\n'.join(ids[:5]))
except Exception:
    pass
" 2>/dev/null) || true
    if [[ -n "$dyn" ]]; then
        mapfile -t models <<< "$dyn"
    fi
    local total=${#models[@]}
    local model
    for model in "${models[@]}"; do
        [[ -z "$model" ]] && continue
        local payload
        payload=$(printf '{"model":"%s","messages":[{"role":"user","content":"ping"}],"max_tokens":1}' "$model")
        local http_code body
        body=$(curl -s -w '\n%{http_code}' \
            --proxy "socks5h://127.0.0.1:$SOCKS_PORT" \
            --connect-timeout 8 --max-time 12 \
            -X POST "$OPENCODE_API_URL" \
            -H "Content-Type: application/json" \
            -H "Authorization: Bearer $api_key" \
            -d "$payload" 2>/dev/null) || true
        http_code=$(printf '%s' "$body" | tail -n1)
        body=$(printf '%s' "$body" | sed '$d')
        local short_model="$model"
        # 200/201 = OK, 429 = rate limit (не geo, считаем OK)
        if [[ "$http_code" == "200" || "$http_code" == "201" || "$http_code" == "429" ]]; then
            ok_count=$((ok_count+1))
            continue
        fi
        # Проверяем body на geo-паттерны
        local lower_body is_geo=0
        lower_body=$(printf '%s' "$body" | tr '[:upper:]' '[:lower:]')
        local pat
        for pat in "${GEO_BLOCK_PATTERNS[@]}"; do
            if printf '%s' "$lower_body" | grep -qiE -- "$pat" 2>/dev/null; then
                is_geo=1; break
            fi
        done
        # HTTP 403/451 без явного geo-паттерна — тоже geo-block
        if [[ "$is_geo" -eq 0 && ("$http_code" == "403" || "$http_code" == "451") ]]; then
            is_geo=1
        fi
        if [[ "$is_geo" -eq 1 ]]; then
            blocked_count=$((blocked_count+1))
            warn "  $short_model: GEO-BLOCK (HTTP $http_code)"
        elif [[ "$http_code" == "401" ]] || printf '%s' "$lower_body" | grep -qiE "invalid credential|authentication_error" 2>/dev/null; then
            blocked_count=$((blocked_count+1))
            warn "  $short_model: AUTH/BAD-NODE (HTTP $http_code)"
        else
            # 500/502/timeout — проблемы сервера, не geo
            ok_count=$((ok_count+1))
        fi
    done
    log "  Модели: $ok_count/$total доступны, $blocked_count/$total заблокированы"
    if [[ "$ok_count" -eq 0 ]]; then
        return 1
    fi
    return 0
}

# IP и ISO-страна exit-ноды через SOCKS прокси: "IP<TAB>CC".
# Пусто — страну определить не удалось (fail-open, решает проверка моделей).
geo_lookup() { # proxy
    local proxy="$1" out
    out=$(curl -s --max-time 8 --proxy "$proxy" https://ipinfo.io/json 2>/dev/null || true)
    [[ -n "$out" ]] || return 0
    printf '%s' "$out" | python3 -c '
import sys, json
try:
    d = json.load(sys.stdin)
except Exception:
    sys.exit(0)
if not isinstance(d, dict):
    sys.exit(0)
print("%s\t%s" % (d.get("ip", ""), str(d.get("country", "")).upper()))
' 2>/dev/null || true
    return 0
}

# Страна из BLOCKED_COUNTRIES (по умолчанию RU,BY): opencode отдаёт из неё
# «This model is not available in your country».
country_blocked() { # CC
    local cc list
    cc="$(printf '%s' "${1:-}" | tr '[:lower:]' '[:upper:]')"
    [[ "$cc" =~ ^[A-Z]{2}$ ]] || return 1
    list="$(printf '%s' "${BLOCKED_COUNTRIES:-}" | tr -d '[:space:]' | tr '[:lower:]' '[:upper:]')"
    case ",$list," in
        *",$cc,"*) return 0 ;;
    esac
    return 1
}

# Текущий выходной IP через поднятый SOCKS (пусто — прокси недоступен)
current_exit_ip() {
    local ip=""
    ip=$(curl -fsSL --max-time 8 --proxy "socks5h://127.0.0.1:$SOCKS_PORT" \
        https://api.ipify.org 2>/dev/null) \
    || ip=$(curl -fsSL --max-time 8 --proxy "socks5h://127.0.0.1:$SOCKS_PORT" \
        https://ipinfo.io/ip 2>/dev/null) || true
    ip="$(printf '%s' "${ip:-}" | tr -d '[:space:]')"
    if [[ "$ip" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
        printf '%s' "$ip"
    fi
    return 0
}

SUBS_FILE=""

fetch_subscription() {
    log "Скачиваю список серверов..."
    SUBS_FILE="$TMPDIR/subs.txt"
    download_subscription "$SUBS_FILE" || return 1
    local total
    total=$(grep -cE "$SUPPORTED_RE" "$SUBS_FILE")
    if [[ "$total" -eq 0 ]]; then
        err "Нет поддерживаемых серверов (vless/vmess/trojan/ss) в подписке"
        return 1
    fi
    log "Найдено $total серверов."
}

# Пробует один ключ: поднимает xray, проверяет HTTP 204/exit IP/geo/карантин.
# Успех → 0 и заполнены ACTIVE_*; иначе 1 (xray гасится). exclude_ip — нужен другой IP.
try_key() { # url host port exclude_ip label idx total
    local url="$1" host="$2" cport="$3" exclude_ip="$4" label="$5" idx="$6" total="$7"
    warn "[$idx/$total] Пробую: $label ($host:$cport)"

    local workdir="$TMPDIR/node_${idx}_$$"
    mkdir -p "$workdir"
    uri_to_xray "$url" "$workdir" || { warn "  не собрать конфиг, пропускаю"; return 1; }

    "$XRAY_BIN" run -c "$workdir/config.json" &>/dev/null &
    XRAY_PID=$!
    sleep 1
    if ! kill -0 "$XRAY_PID" 2>/dev/null; then
        warn "  xray не запустился, пропускаю"
        return 1
    fi

    local code
    code=$(curl -s -o /dev/null -w '%{http_code}' \
        --proxy "socks5h://127.0.0.1:$SOCKS_PORT" \
        --connect-timeout "$TIMEOUT" --max-time "$TIMEOUT" \
        "$TEST_URL" 2>/dev/null || true)
    if [[ "$code" != "204" ]]; then
        warn "  Не работает (HTTP $code)"
        kill "$XRAY_PID" 2>/dev/null || true
        wait "$XRAY_PID" 2>/dev/null || true
        return 1
    fi

    local exit_ip
    exit_ip="$(current_exit_ip)"
    if [[ -n "$exclude_ip" && "$exit_ip" == "$exclude_ip" ]]; then
        warn "  тот же exit IP ($exit_ip) — нужен ДРУГОЙ, пропускаю"
        kill "$XRAY_PID" 2>/dev/null || true
        wait "$XRAY_PID" 2>/dev/null || true
        return 1
    fi
    if [[ -n "$exit_ip" ]] && quarantine_blocked "" "" "$exit_ip"; then
        warn "  exit IP $exit_ip в карантине, пропускаю"
        kill "$XRAY_PID" 2>/dev/null || true
        wait "$XRAY_PID" 2>/dev/null || true
        return 1
    fi
    # Страна exit-ноды: из RU/BY opencode отдаёт «not available in your
    # country». Проверка free-моделей это не ловит (из RU они дают 429).
    local geo_ip geo_cc
    IFS=$'\t' read -r geo_ip geo_cc <<< "$(geo_lookup "socks5h://127.0.0.1:$SOCKS_PORT")" || true
    [[ -z "$exit_ip" ]] && exit_ip="$geo_ip"
    if country_blocked "$geo_cc"; then
        warn "  exit IP ${exit_ip:-?}: страна $geo_cc в списке заблокированных — карантин ${GEO_QUARANTINE_HOURS} ч"
        quarantine_add "$host" "$cport" "${exit_ip:-$geo_ip}" "geo-block: страна $geo_cc" "$GEO_QUARANTINE_HOURS"
        kill "$XRAY_PID" 2>/dev/null || true
        wait "$XRAY_PID" 2>/dev/null || true
        return 1
    fi
    if ! check_model_available; then
        warn "  exit IP $exit_ip: модели заблокированы по региону — карантин 12 ч"
        quarantine_add "$host" "$cport" "$exit_ip" "geo-block: модели не доступны из региона" 12
        kill "$XRAY_PID" 2>/dev/null || true
        wait "$XRAY_PID" 2>/dev/null || true
        return 1
    fi

    ACTIVE_LABEL="$label"
    ACTIVE_HOST="$host"
    ACTIVE_PORT="$cport"
    ACTIVE_EXIT_IP="$exit_ip"
    log "  РАБОТАЕТ! (HTTP $code, exit IP ${exit_ip:-?})"
    return 0
}

# pick_working_key [exclude_ip]: идёт по пулу БАТЧАМИ, исключая уже забракованные
# в текущем цикле, и повторяет, пока не подключится. Когда пул исчерпан —
# перекачивает подписку и продолжает (до max_cycles циклов).
pick_working_key() {
    local exclude_ip="${1:-}"
    local tried_file="$TMPDIR/tried.txt"
    : > "$tried_file"
    local cycle=0 max_cycles=5

    while :; do
        local candidates=()
        while IFS= read -r __c; do candidates+=("$__c"); done \
            < <(select_candidates "$SUBS_FILE" "$tried_file")

        # пинг никого не дал — берём любые непробованные из пула
        if [[ ${#candidates[@]} -eq 0 ]]; then
            local u
            while IFS= read -r u; do
                candidates+=("99999"$'\t'"$u")
            done < <(candidate_pool "$SUBS_FILE" "$tried_file" | shuffle | head -n "${BATCH_SIZE}")
        fi

        if [[ ${#candidates[@]} -eq 0 ]]; then
            cycle=$((cycle + 1))
            if [[ $cycle -gt $max_cycles ]]; then
                err "Перебрал весь пул ($cycle циклов) — рабочего ключа нет."
                return 1
            fi
            err "Пул исчерпан — обновляю подписку и продолжаю (цикл $cycle/$max_cycles)…"
            fetch_subscription || return 1
            : > "$tried_file"
            continue
        fi

        log "Кандидаты (по пингу):"
        local cand idx=0 total=${#candidates[@]}
        for cand in "${candidates[@]}"; do
            idx=$((idx + 1))
            local url host cport hp label
            url="${cand#*$'\t'}"
            printf '%s\n' "$url" >> "$tried_file"
            hp="$(url_host_port "$url")" || { warn "  не разобрать URL, пропускаю"; continue; }
            host="${hp% *}"; cport="${hp##* }"
            [[ -n "$url" && -n "$host" && -n "$cport" ]] \
                || { warn "  нет host:port у кандидата, пропускаю"; continue; }
            if quarantine_blocked "$host" "$cport" ""; then
                warn "  ${host}:${cport} в карантине, пропускаю"
                continue
            fi
            label=$(echo "$url" | sed -n 's|^.*#\([^"]*\)$|\1|p' | python3 -c "import sys,urllib.parse; print(urllib.parse.unquote(sys.stdin.read().strip())[:50])" 2>/dev/null || echo "node-$idx-${host}")
            if try_key "$url" "$host" "$cport" "$exclude_ip" "$label" "$idx" "$total"; then
                return 0
            fi
        done
        # батч не дал результата — берём следующий батч из оставшихся
    done
}

# Фиксирует активный ключ: маршруты + active.env для --rotate/--status/GUI
# Сбросить уже открытые соединения opencode к эндпоинтам, чтобы новый exit IP
# применился немедленно (keep-alive пулы держат старые сокеты). Нужен root;
# без root — подсказка перезапустить opencode (терминал не нужен).
# После активации маршрутов клиент (opencode) может успеть открыть прямые
# соединения в окне перестройки iptables. Добиваем такие хвосты несколько раз.
reset_opencode_conns_later() {
    local d
    for d in ${OCVPN_RESET_LOOP:-5 20 45}; do
        [[ "$d" =~ ^[0-9]+$ ]] || continue
        ( sleep "$d"; reset_opencode_conns ) >/dev/null 2>&1 &
    done
}

reset_opencode_conns() {
    if [[ "$(id -u 2>/dev/null || echo 1)" != "0" ]]; then
        warn "Нет root: чтобы новый IP применился, перезапустите opencode (закрыть и открыть)."
        return 0
    fi
    # macOS: домены указывают на 127.0.0.1, старые keep-alive сокеты держит сам
    # opencode. Рвать все состояния 127.0.0.1 (pfctl -K) — значит бить чужие
    # локальные сервисы, поэтому просто подсказываем.
    if is_macos; then
        log "  новый IP применится к новым соединениям; уже открытые в opencode — после его перезапуска"
        return 0
    fi
    local ips ip n=0
    if [[ -n "${OCVPN_RESET_IPS:-}" ]]; then
        ips="$OCVPN_RESET_IPS"
    else
        ips="$(resolve_domains 2>/dev/null | sort -u || true)"
    fi
    [[ -n "$ips" ]] || return 0
    while IFS= read -r ip; do
        [[ -z "$ip" ]] && continue
        ss -K dst "$ip" dport = :443 >/dev/null 2>&1 || true
        n=$((n + 1))
    done <<< "$ips"
    [[ $n -gt 0 ]] && log "  сброшены активные соединения opencode ($n) — новый IP применится сразу"
    return 0
}

# Запоминаем версию после успешного подъёма туннеля. Нужно для «первого запуска
# после обновления»: пока версия не совпала, стартуем с подписки по умолчанию.
mark_version_ok() {
    mkdir -p "$(dirname "$OCVPN_LAST_VERSION_FILE")" 2>/dev/null || true
    printf '%s\n' "$OCVPN_VERSION" > "$OCVPN_LAST_VERSION_FILE" 2>/dev/null || true
}

activate_current() {
    log "  Настраиваю маршрутизацию только для эндпоинтов opencode..."
    if ! setup_routes; then
        err "  не удалось применить маршрутизацию (см. выше)"
        return 1
    fi
    ROUTES_APPLIED=1
    log ""
    log "Готово. Только трафик к эндпоинтам opencode идёт через VPN (рабочий ключ: $ACTIVE_LABEL, $ACTIVE_HOST:$ACTIVE_PORT, exit IP ${ACTIVE_EXIT_IP:-?})."
    log "Сайты на nginx и весь остальной хост — не тронуты."
    log "Запускай opencode сам. Для смены ключа/очистки: $0 --cleanup"
    mkdir -p "$OCVPN_STATE_DIR"
    local tmp
    tmp="$(mktemp "${OCVPN_STATE_DIR}/active.XXXXXX")"
    {
        echo "HOLDER_PID=$$"
        echo "XRAY_PID=$XRAY_PID"
        echo "ACTIVE_HOST=$ACTIVE_HOST"
        echo "ACTIVE_PORT=$ACTIVE_PORT"
        printf 'ACTIVE_LABEL=%s\n' "$(printf '%s' "$ACTIVE_LABEL" | tr '\t\n' '  ')"
        echo "ACTIVE_EXIT_IP=$ACTIVE_EXIT_IP"
        echo "STARTED=$(date +%s)"
    } > "$tmp"
    mv "$tmp" "$ACTIVE_FILE"
    mark_version_ok
    reset_opencode_conns
    reset_opencode_conns_later
}

# Ротация внутри держателя (по USR1 от --rotate/вотчдога).
# Старый ключ гасится ТОЛЬКО после проверки нового — обрыва нет.
ROTATING=0
rotate_now() {
    [[ "$ROTATING" == "1" ]] && { warn "Ротация уже идёт, пропускаю"; return 0; }
    if [[ "${OCVPN_BALANCED_ACTIVE:-0}" == "1" ]]; then
        ROTATING=1
        # Запоминаем текущие ноды. Карантин ставим ТОЛЬКО после успешного
        # rebuild: иначе неудачная ротация (<3 валидных нод) оставит старый
        # пул работать, но его ноды уже будут забанены — следующий rebuild
        # отфильтрует их и пул опустеет.
        local old_nodes_file="$TMPDIR/old_nodes.$$"
        : > "$old_nodes_file"
        if [[ -r "$TMPDIR/balanced/nodes.json" ]]; then
            python3 - "$TMPDIR/balanced/nodes.json" > "$old_nodes_file" <<'PY'
import json, sys
try:
    nodes = json.load(open(sys.argv[1], encoding="utf-8"))
except Exception:
    sys.exit(0)
if not isinstance(nodes, list):
    sys.exit(0)
for ob in nodes:
    if not isinstance(ob, dict):
        continue
    s = ob.get("settings") or {}
    addr = s.get("address") or ob.get("address")
    port = s.get("port") or ob.get("port")
    if addr and port:
        print(f"{addr} {port}")
PY
        fi
        log "ротация (balanced): пересобираю пул"
        if rebuild_balanced_pool; then
            while IFS=' ' read -r _addr _port; do
                [[ -n "$_addr" && -n "$_port" ]] || continue
                # Не плодим дубликаты, если нода уже в карантине.
                quarantine_blocked "$_addr" "$_port" "" 2>/dev/null && continue
                quarantine_add "$_addr" "$_port" "${ACTIVE_EXIT_IP:-balanced}" "manual rotate" 1
            done < "$old_nodes_file"
        else
            warn "balanced: ротация не удалась, старый пул оставлен без карантина"
        fi
        rm -f "$old_nodes_file"
        ROTATING=0
        return 0
    fi
    [[ -z "${ACTIVE_HOST:-}" ]] && return 0  # ещё не подключены — нечего ротировать
    ROTATING=1
    local reason hours old_pid old_ip old_host old_port
    reason="$(tr '\t\n' '  ' < "$REASON_FILE" 2>/dev/null | cut -c1-200)"
    [[ -z "$reason" ]] && reason="limit (watchdog)"
    hours="$(parse_reset_hours "$reason")"
    old_pid="$XRAY_PID"; old_ip="$ACTIVE_EXIT_IP"
    old_host="$ACTIVE_HOST"; old_port="$ACTIVE_PORT"
    quarantine_add "$old_host" "$old_port" "$old_ip" "$reason" "$hours"
    printf '%s\t%s\t%s\t%s\n' "$(date +%s)" "$old_ip" "quarantined:${hours}h" "$reason" >> "$ROTATIONS_LOG"
    if ! fetch_subscription; then
        err "Ротация: не скачалась подписка — старый ключ продолжает работать"
        ROTATING=0
        return 1
    fi
    if pick_working_key "$old_ip"; then
        kill "$old_pid" 2>/dev/null || true
        wait "$old_pid" 2>/dev/null || true
        if activate_current; then
            printf '%s\t%s\t%s\t%s\n' "$(date +%s)" "$old_ip" "$ACTIVE_EXIT_IP" "$ACTIVE_LABEL" >> "$ROTATIONS_LOG"
            echo "$(date +%s)" > "$LAST_ROTATE_FILE"
            log "РОТАЦИЯ: ${old_ip} → ${ACTIVE_EXIT_IP} (${ACTIVE_LABEL})"
        else
            err "Ротация: маршруты не применены — проверь соединение"
        fi
    else
        err "Ротация не удалась (нет ключей с другим IP) — старый ключ продолжает работать"
    fi
    ROTATING=0
}
trap rotate_now USR1

# Туннель реально работает? (через socks в xray, а не "процесс жив")
tunnel_healthy() {
    local code
    code=$(curl -s -o /dev/null -w '%{http_code}' \
        --proxy "socks5h://127.0.0.1:$SOCKS_PORT" \
        --connect-timeout "$HEALTH_TIMEOUT" --max-time "$HEALTH_TIMEOUT" \
        "$TEST_URL" 2>/dev/null || true)
    [[ "$code" == "204" ]]
}

# macOS: 127.0.0.1:443 займёт xray — проверить, что порт свободен.
_macos_check_port443() {
    is_macos || return 0
    local pids pid cmd
    pids="$(lsof -nP -iTCP:443 -sTCP:LISTEN -t 2>/dev/null | sort -u || true)"
    [[ -z "$pids" ]] && return 0
    for pid in $pids; do
        cmd="$(ps -o command= -p "$pid" 2>/dev/null || true)"
        [[ "$cmd" == *xray* ]] && continue
        err "Порт 127.0.0.1:443 занят: pid $pid ($cmd)"
        err "xray должен слушать 127.0.0.1:443 — освободи порт и запусти снова."
        return 1
    done
    return 0
}

# Держатель: ждём xray; смерть xray = выход (перезапустит systemd/launchd).
# Плюс раз в HEALTH_INTERVAL проверяет, что туннель реально отвечает; после
# HEALTH_FAILS провалов подряд ротирует ключ (мёртвый узел, а не лимит).
# Ротация по USR1 подменяет XRAY_PID на лету — wait продолжается.
supervise() {
    local fails=0 tick=0 now last
    while true; do
        # тик 1с: реапим xray как только он умер (иначе PID остаётся зомби и
        # kill -0 вечно врёт), а сигнал USR1 прерывает wait и запускает ротацию.
        sleep 1 &
        wait $! 2>/dev/null || true
        if ! kill -0 "$XRAY_PID" 2>/dev/null; then
            wait "$XRAY_PID" 2>/dev/null || true
            kill -0 "$XRAY_PID" 2>/dev/null && continue
            err "xray (pid $XRAY_PID) завершился. Выход — перезапустит systemd/launchd."
            exit 1
        fi
        tick=$((tick + 1))
        (( tick < HEALTH_INTERVAL )) && continue
        tick=0
        if tunnel_healthy; then
            fails=0
            continue
        fi
        fails=$((fails + 1))
        warn "  туннель не отвечает ($fails/$HEALTH_FAILS)"
        (( fails < HEALTH_FAILS )) && continue
        fails=0
        now=$(date +%s); last=$(cat "$LAST_ROTATE_FILE" 2>/dev/null || echo 0)
        if (( now - last < ROTATE_COOLDOWN )); then
            warn "  ротация в cooldown (${ROTATE_COOLDOWN}c) — жду"
            continue
        fi
        printf 'tunnel dead: %s провалов подряд\n' "$HEALTH_FAILS" > "$REASON_FILE"
        log "  туннель мёртв — меняю ключ"
        rotate_now || true
    done
}

_ocvpn_env_get() {
    local key="$1" file="$2"
    [[ -r "$file" ]] || return 1
    sed -n "s/^${key}=//p" "$file" | head -1
}

tg_fetch_pinned() {
    local token="${OCVPN_TELEGRAM_BOT_TOKEN:-}" chat="${OCVPN_TELEGRAM_CHANNEL:-}" v
    v="$(_ocvpn_env_get OCVPN_TELEGRAM_CHANNEL /etc/ocvpn/telegram.env 2>/dev/null || true)"
    [[ -n "$v" ]] && chat="$v"
    v="$(_ocvpn_env_get OCVPN_TELEGRAM_BOT_TOKEN /etc/ocvpn/telegram.env 2>/dev/null || true)"
    [[ -n "$v" ]] && token="$v"
    [[ -z "$token" && -r /etc/ocvpn/telegram-bot-token ]] && token="$(cat /etc/ocvpn/telegram-bot-token)"
    [[ -n "$token" && -n "$chat" ]] || return 1
    local out="$TMPDIR/tg_chat.json" p
    if curl -s --max-time 20 --get "https://api.telegram.org/bot${token}/getChat" --data-urlencode "chat_id=$chat" -o "$out" 2>/dev/null && grep -q '"ok":true' "$out"; then
        return 0
    fi
    for p in "socks5h://127.0.0.1:$SOCKS_PORT" "http://127.0.0.1:$HTTP_PORT"; do
        if curl -s --max-time 20 --proxy "$p" --get "https://api.telegram.org/bot${token}/getChat" --data-urlencode "chat_id=$chat" -o "$out" 2>/dev/null && grep -q '"ok":true' "$out"; then
            return 0
        fi
    done
    return 1
}

tg_update_dynamic_subs() {
    tg_fetch_pinned || return 1
    local urls="" nh hf="$OCVPN_STATE_DIR/tg_pinned.hash"
    urls="$(parse_pinned_subs "$TMPDIR/tg_chat.json" 2>/dev/null)" || return 1
    [[ -n "$urls" ]] || return 1
    nh="$(printf '%s' "$urls" | md5sum | awk '{print $1}')"
    if [[ -f "$hf" && "$(cat "$hf" 2>/dev/null)" == "$nh" ]]; then
        return 2
    fi
    mkdir -p "$OCVPN_STATE_DIR"
    ( umask 077; printf '%s\n' "$urls" > "$OCVPN_STATE_DIR/dynamic_subs" )
    chmod 600 "$OCVPN_STATE_DIR/dynamic_subs" 2>/dev/null || true
    ( umask 077; printf '%s' "$nh" > "$hf" )
    chmod 600 "$hf" 2>/dev/null || true
    return 0
}

fetch_subs_url() {
    local url="$1" b
    b="$(mktemp "$TMPDIR/suburl.XXXXXX")" || return 1
    if ! curl -fsSL --connect-timeout 8 --max-time 25 "$url" -o "$b" 2>/dev/null; then
        curl -fsSL --connect-timeout 8 --max-time 25 --proxy "socks5h://127.0.0.1:$SOCKS_PORT" "$url" -o "$b" 2>/dev/null \
        || curl -fsSL --connect-timeout 8 --max-time 25 --proxy "http://127.0.0.1:$HTTP_PORT" "$url" -o "$b" 2>/dev/null \
        || { rm -f "$b"; return 1; }
    fi
    if grep -qE "$SUPPORTED_RE" "$b"; then cat "$b"
    elif base64 -d < "$b" 2>/dev/null | grep -qE "$SUPPORTED_RE"; then base64 -d < "$b"
    fi
    rm -f "$b"
    return 0
}

merge_dynamic_subs() {
    local f="$OCVPN_STATE_DIR/dynamic_subs" u
    [[ -s "$f" ]] || return 0
    while IFS= read -r u; do
        [[ -z "$u" ]] && continue
        fetch_subs_url "$u" >> "$SUBS_FILE" 2>/dev/null || true
    done < "$f"
    if [[ -s "$SUBS_FILE" ]]; then
        sed -e 's/\r$//' "$SUBS_FILE" | grep -E "$SUPPORTED_RE" | sort -u > "$SUBS_FILE.u" || true
        [[ -s "$SUBS_FILE.u" ]] && mv "$SUBS_FILE.u" "$SUBS_FILE"
    fi
    return 0
}

self_update_check() {
    [[ -n "${OCVPN_NO_UPDATE_CHECK:-}" ]] && return 1
    local latest
    latest="$(gh_latest_version_cached "${OCVPN_REPO:-OTumanov/ocvpn}")"
    [[ -n "$latest" ]] || return 1
    _ver_gt "$latest" "$OCVPN_VERSION" || return 1
    do_update
}

xray_api() {
    local cmd="$1"; shift
    "$XRAY_BIN" api "$cmd" --server="127.0.0.1:${OCVPN_API_PORT:-10085}" "$@" >/dev/null 2>&1
}

api_available() {
    xray_api lso
}

api_add_nodes() {
    local nodes="$1" tmpf
    tmpf="$(mktemp "$TMPDIR/api_add.XXXXXX")" || return 1
    python3 - "$nodes" "$tmpf" <<'APIADD'
import json
import sys

nodes = json.load(open(sys.argv[1], encoding="utf-8"))
json.dump({"outbounds": nodes}, open(sys.argv[2], "w", encoding="utf-8"), ensure_ascii=False)
APIADD
    xray_api ado "$tmpf"
    local rc=$?
    rm -f "$tmpf"
    return "$rc"
}

api_remove_tags() {
    [[ $# -gt 0 ]] || return 0
    xray_api rmo "$@"
}

api_swap_pool() {
    local new_nodes="$1" outdir="$2" t
    local -a old=()
    if [[ -r "$outdir/nodes.json" ]]; then
        while IFS= read -r t; do [[ -n "$t" ]] && old+=("$t"); done \
            < <(python3 -c "import json;print('\n'.join(o.get('tag','') for o in json.load(open('$outdir/nodes.json'))))" 2>/dev/null)
    fi
    api_add_nodes "$new_nodes" || return 1
    sleep "${OCVPN_API_SWAP_WAIT:-5}"
    if [[ ${#old[@]} -gt 0 ]]; then
        api_remove_tags "${old[@]}" || true
    fi
    mv "$new_nodes" "$outdir/nodes.json"
    return 0
}

rebuild_balanced_pool() {
    log "balanced: пересобираю пул…"
    fetch_subscription || return 1
    merge_dynamic_subs
    local n outdir gen cnt gnodes
    n="$(balance_pool_size)"
    outdir="$TMPDIR/balanced"; mkdir -p "$outdir" || return 1
    if [[ "${OCVPN_ZERO_GAP:-0}" != "0" ]] && [[ "$(balance_strategy)" == "roundRobin" ]] && api_available; then
        gen="node-$(date +%s)-"
        OCVPN_BALANCE_VALIDATE=1 build_balanced_nodes "$SUBS_FILE" "$outdir/nodes.new.json" "$n" "$gen" || true
        cnt="$(python3 -c "import json;print(len(json.load(open('$outdir/nodes.new.json'))))" 2>/dev/null || echo 0)"
        if [[ "$cnt" =~ ^[0-9]+$ ]] && (( cnt >= 3 )) && api_swap_pool "$outdir/nodes.new.json" "$outdir"; then
            ACTIVE_LABEL="balanced-$n"; ACTIVE_HOST="balancer"; ACTIVE_PORT="$REDIRECT_PORT"; ACTIVE_EXIT_IP=""
            log "balanced: пул заменён через API (zero-gap)"
            reset_opencode_conns
            reset_opencode_conns_later
            mark_version_ok
            ocvpn_probe_bg_revalidate
            return 0
        fi
        warn "balanced: API-swap не удался/мало нод — рестарт xray"
    fi
    OCVPN_BALANCE_VALIDATE=1 build_balanced_nodes "$SUBS_FILE" "$outdir/nodes.json" "$n" || return 1
    cnt="$(python3 -c "import json;print(len(json.load(open('$outdir/nodes.json'))))" 2>/dev/null || echo 0)"
    if [[ "$cnt" =~ ^[0-9]+$ ]] && (( cnt < 3 )); then
        err "balanced: валидных нод < 3 — оставляю текущий пул"
        return 1
    fi
    gnodes="$outdir/gnodes.json"; rm -f "$gnodes"
    OCVPN_BALANCE_PROBE_URL="https://www.google.com/generate_204" OCVPN_BALANCE_VALIDATE=1 \
        build_balanced_nodes "$SUBS_FILE" "$gnodes" "${OCVPN_GOOGLE_POOL:-3}" "gnode-" >/dev/null 2>&1 || true
    emit_balanced_config "$outdir/nodes.json" "$outdir" "$gnodes" || return 1
    if [[ -n "${XRAY_PID:-}" ]] && kill -0 "$XRAY_PID" 2>/dev/null; then
        kill "$XRAY_PID" 2>/dev/null || true
        wait "$XRAY_PID" 2>/dev/null || true
    fi
    "$XRAY_BIN" run -c "$outdir/config.json" &>/dev/null &
    XRAY_PID=$!
    sleep 2
    kill -0 "$XRAY_PID" 2>/dev/null || return 1
    ACTIVE_LABEL="balanced-$n"; ACTIVE_HOST="balancer"; ACTIVE_PORT="$REDIRECT_PORT"; ACTIVE_EXIT_IP=""
    reset_opencode_conns
    reset_opencode_conns_later
    mark_version_ok
    ocvpn_probe_bg_revalidate
    return 0
}

balanced_tick() {
    local now="$1" ltg="${LAST_TG:-0}" lsub="${LAST_SUBS:-0}" lup="${LAST_UPD:-0}"
    local tg="${OCVPN_TELEGRAM_POLL:-600}" subsr="${OCVPN_SUBS_REFRESH:-1800}"
    local upd="${OCVPN_SELF_UPDATE:-86400}" trc rc=0
    if (( now - ltg >= tg )); then
        ltg="$now"
        tg_update_dynamic_subs; trc=$?
        if [[ $trc -eq 0 ]] || { [[ $trc -eq 2 ]] && [[ "${BAL_INIT_MERGED:-0}" == "0" ]]; }; then
            log "telegram: обновление подписок — пересборка"
            rebuild_balanced_pool || warn "balanced: пересборка не удалась, старый пул работает"
            lsub="$now"
            BAL_INIT_MERGED=1
        fi
    fi
    if (( now - lsub >= subsr )); then
        lsub="$now"
        rebuild_balanced_pool || warn "balanced: плановая пересборка не удалась"
    fi
    if (( now - lup >= upd )); then
        lup="$now"
        if self_update_check; then rc=2; fi
    fi
    LAST_TG="$ltg"; LAST_SUBS="$lsub"; LAST_UPD="$lup"
    return "$rc"
}

maybe_reexec_on_update() {
    [[ "${1:-0}" -eq 2 ]] || return 0
    log "self-update: перезапуск обновлённой версии"
    exec "$(_self_path)" --balanced
}

supervise_balanced() {
    local tick="${OCVPN_TICK:-5}" now rc
    LAST_TG=0; BAL_INIT_MERGED=0; LAST_SUBS="$(date +%s)"; LAST_UPD="$LAST_SUBS"
    while true; do
        if ! kill -0 "$XRAY_PID" 2>/dev/null; then
            err "xray (pid $XRAY_PID) завершился. Выход — перезапустит systemd."
            return 1
        fi
        now="$(date +%s)"
        balanced_tick "$now"; rc=$?
        maybe_reexec_on_update "$rc"
        sleep "$tick"
    done
}

start_watch_if_enabled() {
    [[ "${OCVPN_ENABLE_WATCH:-0}" == "1" ]] || return 0
    if [[ -f "$WATCH_PIDFILE" ]] && kill -0 "$(cat "$WATCH_PIDFILE" 2>/dev/null)" 2>/dev/null; then
        return 0
    fi
    _spawn "$OCVPN_LOG" "$0" --watch --user-home "${OCVPN_USER_HOME:-$HOME}"
    log "вотчдог запущен"
    return 0
}

run_balanced() {
    local n outdir nodes code ok=0 i gnodes
    n="$(balance_pool_size)"
    outdir="$TMPDIR/balanced"
    rm -rf "$outdir"; mkdir -p "$outdir" || return 1
    log "balanced: собираю пул до $n нод (валидация по probe)…"
    OCVPN_BALANCE_VALIDATE=1 build_balanced_nodes "$SUBS_FILE" "$outdir/nodes.json" "$n" || return 1
    nodes="$(python3 -c "import json;print(len(json.load(open('$outdir/nodes.json'))))" 2>/dev/null || echo '?')"
    log "balanced: нод в конфиге: $nodes"
    if [[ "$nodes" =~ ^[0-9]+$ ]] && (( nodes < 3 )); then
        err "balanced: валидных нод < 3 — откат на одиночный ключ"
        return 1
    fi
    gnodes="$outdir/gnodes.json"; rm -f "$gnodes"
    OCVPN_BALANCE_PROBE_URL="https://www.google.com/generate_204" OCVPN_BALANCE_VALIDATE=1 \
        build_balanced_nodes "$SUBS_FILE" "$gnodes" "${OCVPN_GOOGLE_POOL:-3}" "gnode-" >/dev/null 2>&1 || true
    emit_balanced_config "$outdir/nodes.json" "$outdir" "$gnodes" || return 1
    "$XRAY_BIN" run -c "$outdir/config.json" &>/dev/null &
    XRAY_PID=$!
    sleep 2
    if ! kill -0 "$XRAY_PID" 2>/dev/null; then
        err "balanced: xray не стартовал"
        return 1
    fi
    for ((i = 1; i <= 15; i++)); do
        code=$(curl -s -o /dev/null -w '%{http_code}' --max-time 8 --proxy "socks5h://127.0.0.1:$SOCKS_PORT" "${OCVPN_BALANCE_PROBE_URL:-https://api.opencode.ai}" 2>/dev/null || true)
        if [[ -n "$code" && "$code" != "000" ]]; then ok=1; break; fi
        sleep 2
    done
    if (( ok == 0 )); then
        err "balanced: probe недоступен (000) — откат на одиночный ключ"
        kill "$XRAY_PID" 2>/dev/null || true
        wait "$XRAY_PID" 2>/dev/null || true
        return 1
    fi
    log "balanced: probe HTTP $code — активирую балансер ($n нод)"
    ACTIVE_LABEL="balanced-$n"
    ACTIVE_HOST="balancer"
    ACTIVE_PORT="$REDIRECT_PORT"
    ACTIVE_EXIT_IP=""
    activate_current || return 1
    export OCVPN_BALANCED_ACTIVE=1
    ocvpn_probe_bg_revalidate
    start_watch_if_enabled
    supervise_balanced
}

# --restart: прибить держателя (если есть) и поднять свежий ключ В ФОНЕ.
# В терминал — пара строк, весь подбор — в $OCVPN_LOG.
do_restart() {
    no_cleanup
    local old_ip="" old_started="" holder=""
    if [[ -f "$ACTIVE_FILE" ]]; then
        old_ip="$(_active_get ACTIVE_EXIT_IP)"; old_started="$(_active_get STARTED)"
        holder="$(_active_get HOLDER_PID)"
        if [[ -n "$holder" ]] && kill -0 "$holder" 2>/dev/null; then
            log "Глушу держателя (pid $holder, exit IP ${old_ip:-?})…"
            kill "$holder" 2>/dev/null || true
            local i
            for i in $(seq 1 15); do
                kill -0 "$holder" 2>/dev/null || break
                sleep 1
            done
            if kill -0 "$holder" 2>/dev/null; then
                kill -9 "$holder" 2>/dev/null || true
                sleep 1
            fi
            log "Держатель остановлен (маршруты сняты его trap'ом)."
        fi
    fi
    # Ждём освобождения SOCKS-порта — признак, что старый xray точно умер
    local i
    for i in $(seq 1 15); do
        (exec 3<>/dev/tcp/127.0.0.1/$SOCKS_PORT) 2>/dev/null || break
        { exec 3>&-; } 2>/dev/null || true
        sleep 1
    done
    mkdir -p "$(dirname "$OCVPN_LOG")"
    log "Подбираю новый ключ в фоне (лог $OCVPN_LOG)…"
    _spawn "$OCVPN_LOG" "$0" --user-home "${OCVPN_USER_HOME:-$HOME}"
    local bgpid=$!
    # Ждём свежий active.env (подбор: подписка+пинг+тесты, обычно < 90 сек)
    local j
    for j in $(seq 1 90); do
        sleep 2
        kill -0 "$bgpid" 2>/dev/null || break
        if [[ -f "$ACTIVE_FILE" ]]; then
            local ns nip
            ns="$(grep -E '^STARTED=' "$ACTIVE_FILE" 2>/dev/null | cut -d= -f2)"
            nip="$(grep -E '^ACTIVE_EXIT_IP=' "$ACTIVE_FILE" 2>/dev/null | cut -d= -f2)"
            if [[ -n "$ns" && "$ns" != "$old_started" && -n "$nip" ]]; then
                if [[ -n "$old_ip" && "$nip" == "$old_ip" ]]; then
                    log "Выпал тот же IP ($nip) — добираю другой…"
                    bash "$0" --rotate "restart: тот же IP" --user-home "${OCVPN_USER_HOME:-$HOME}" >/dev/null 2>&1 || true
                    sleep 5
                    nip="$(grep -E '^ACTIVE_EXIT_IP=' "$ACTIVE_FILE" 2>/dev/null | cut -d= -f2)"
                fi
                log "Готово в фоне: exit IP ${nip:-?} (было ${old_ip:-none}). Детали: $OCVPN_LOG"
                return 0
            fi
        fi
    done
    if kill -0 "$bgpid" 2>/dev/null; then
        log "Подбор ещё идёт в фоне (pid $bgpid) — смотри: tail -f $OCVPN_LOG"
        return 0
    fi
    err "Фоновый подбор упал — смотри хвост: tail -n 30 $OCVPN_LOG"
    return 1
}

# --rotate [reason]: отдельный процесс — просит держателя переключиться
do_rotate() {
    no_cleanup
    local reason="${1:-ручная ротация}"
    [[ -f "$ACTIVE_FILE" ]] || { err "Нет активного подключения ($ACTIVE_FILE). Запустите ocvpn сначала."; exit 1; }
    local holder before
    holder="$(_active_get HOLDER_PID)"
    if [[ -z "$holder" ]] || ! kill -0 "$holder" 2>/dev/null; then
        err "Держатель (pid ${holder:-?}) не запущен. Ротировать нечего."
        exit 1
    fi
    before="$(_active_get STARTED)"; before="${before:-0}"
    printf '%s' "$reason" > "$REASON_FILE"
    kill -USR1 "$holder" 2>/dev/null || { err "Не удалось отправить сигнал держателю (pid $holder)"; exit 1; }
    log "Сигнал ротации отправлен (pid $holder), жду новый IP…"
    local i ns nip
    for i in $(seq 1 60); do
        sleep 2
        ns="$(_active_get STARTED)"; nip="$(_active_get ACTIVE_EXIT_IP)"
        if [[ "${ns:-0}" != "$before" && -n "$nip" ]]; then
            log "РОТАЦИЯ выполнена: exit IP $nip ($(_active_get ACTIVE_LABEL))"
            return 0
        fi
    done
    err "Ротация не подтвердилась за 120 сек — смотри лог $OCVPN_LOG"
    exit 1
}

# --watch: следит за логом opencode, ловит IP-лимиты, дёргает --rotate
do_watch() {
    no_cleanup
    if [[ -f "$WATCH_PIDFILE" ]] && kill -0 "$(cat "$WATCH_PIDFILE" 2>/dev/null)" 2>/dev/null; then
        err "Вотчдог уже запущен (pid $(cat "$WATCH_PIDFILE")). Дубль не стартую."
        exit 1
    fi
    [[ -f "$OPENCODE_LOG" ]] || { err "Лог opencode не найден: $OPENCODE_LOG"; exit 1; }
    mkdir -p "$OCVPN_STATE_DIR"
    echo $$ > "$WATCH_PIDFILE"
    trap 'rm -f "$WATCH_PIDFILE"' EXIT
    log "Вотчдог запущен (pid $$): слежу за IP-лимитами и геоблоком opencode/zen/go в $OPENCODE_LOG"
    tail -n0 -F "$OPENCODE_LOG" 2>/dev/null | while IFS= read -r line; do
        is_rotatable_limit "$line" || continue
        local now last hour ch cc
        now=$(date +%s); last=$(cat "$LAST_ROTATE_FILE" 2>/dev/null || echo 0)
        if (( now - last < ROTATE_COOLDOWN )); then
            warn "Вотчдог: лимит в cooldown (${ROTATE_COOLDOWN}c), пропускаю"
            continue
        fi
        hour=$(date +%Y%m%d%H)
        if [[ -f "$ROTATE_HOUR_FILE" ]]; then
            read -r ch cc < "$ROTATE_HOUR_FILE"
        else
            ch=""; cc=0
        fi
        if [[ "$ch" == "$hour" ]] && (( cc >= ROTATE_MAX_PER_HOUR )); then
            warn "Вотчдог: превышен лимит ротаций (${ROTATE_MAX_PER_HOUR}/час), пропускаю"
            continue
        fi
        if is_geo_error_line "$line"; then
            log "Вотчдог: пойман геоблок exit-ноды: $(printf '%s' "$line" | cut -c1-150)"
        else
            log "Вотчдог: пойман IP-лимит: $(printf '%s' "$line" | cut -c1-150)"
        fi
        if bash "$0" --rotate "$line"; then
            echo "$(date +%s)" > "$LAST_ROTATE_FILE"
            if [[ "$ch" == "$hour" ]]; then
                echo "$hour $((cc+1))" > "$ROTATE_HOUR_FILE"
            else
                echo "$hour 1" > "$ROTATE_HOUR_FILE"
            fi
        fi
    done
}

# Разбор -sub/--subs <http(s)-url|путь-к-файлу>: файл — готовый txt с vless://
# ключами, URL — подписка для скачивания. Действует разово (не сохраняется).
parse_subs_flag() {
    local next=0 a
    for a in "$@"; do
        if (( next )); then
            next=0
            if [[ -f "$a" ]]; then
                export OCVPN_SUBS_FILE="$a"
            elif [[ "$a" =~ ^https?:// ]]; then
                export OCVPN_SUBS_URL="$a" OCVPN_SUBS_FROM_FLAG=1
            else
                err "-sub/--subs: не файл и не http(s)-URL: $(_mask_url "$a")"
                exit 2
            fi
        elif [[ "$a" == "--subs" || "$a" == "-sub" ]]; then
            next=1
        fi
    done
    if (( next )); then
        err "-sub/--subs: нет значения (нужен URL или путь к файлу)"
        exit 2
    fi
}

# === Пользовательские хосты: список/добавить/удалить ===
hosts_list() {
    local h
    printf '%s\n' "${OPENCODE_DOMAINS[@]}" | awk 'NF && !seen[$0]++'
}

# Применить маршрутизацию на лету (без смены ключа), если VPN активен.
apply_hosts_live() {
    [[ -f "$ACTIVE_FILE" ]] || { log "VPN не активен — применится при следующем запуске ocvpn."; return 0; }
    local xpid
    xpid="$(grep -E '^XRAY_PID=' "$ACTIVE_FILE" 2>/dev/null | cut -d= -f2)"
    if [[ -z "$xpid" ]] || ! kill -0 "$xpid" 2>/dev/null; then
        log "Активного xray нет — применится при следующем запуске ocvpn."; return 0
    fi
    XRAY_PID="$xpid"
    if setup_routes; then
        log "Маршрутизация обновлена (с учётом изменения списка хостов)."
    else
        warn "Не удалось обновить маршруты на лету."
    fi
}

add_host() {
    local d="${1:-}" base
    d="${d//[[:space:]]/}"
    base="$d"; [[ "$base" == '*.'* ]] && base="${base#\*.}"
    if [[ -z "$base" || ! "$base" =~ ^([A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?\.)+[A-Za-z]{2,}$ ]]; then
        err "Укажи корректный домен: ocvpn --add-host example.com (или *.example.com — сайт + все поддомены)"
        return 2
    fi
    mkdir -p "$(dirname "$USER_HOSTS_FILE")"
    if grep -qxF "$d" "$USER_HOSTS_FILE" 2>/dev/null; then
        log "Хост уже в списке: $d"
    else
        printf '%s\n' "$d" >> "$USER_HOSTS_FILE"
        log "Добавлен хост для обхода через VPN: $d  (файл: $USER_HOSTS_FILE)"
    fi
    local present=0 h
    for h in "${OPENCODE_DOMAINS[@]}"; do [[ "$h" == "$d" ]] && present=1; done
    [[ $present -eq 0 ]] && OPENCODE_DOMAINS+=("$d")
    apply_hosts_live
}

rm_host() {
    local d="${1:-}"
    d="${d//[[:space:]]/}"
    [[ -z "$d" ]] && { err "Укажи домен: ocvpn --rm-host example.com"; return 2; }
    if [[ ! -f "$USER_HOSTS_FILE" ]] || ! grep -qxF "$d" "$USER_HOSTS_FILE" 2>/dev/null; then
        warn "Домена нет в списке: $d"
        return 1
    fi
    local tmp; tmp="$(mktemp)"
    grep -vxF "$d" "$USER_HOSTS_FILE" > "$tmp" 2>/dev/null || true
    mv "$tmp" "$USER_HOSTS_FILE"
    log "Удалён хост: $d"
    local out=() h
    for h in "${OPENCODE_DOMAINS[@]}"; do [[ "$h" == "$d" ]] || out+=("$h"); done
    OPENCODE_DOMAINS=("${out[@]}")
    apply_hosts_live
}

# Найти opencode: override, бинарь в PATH, либо конфиг. Печатает путь.
opencode_present() {
    if [[ -n "${OCVPN_OPENCODE_BIN:-}" && -x "${OCVPN_OPENCODE_BIN}" ]]; then
        printf '%s' "$OCVPN_OPENCODE_BIN"; return 0
    fi
    local b
    b="$(command -v opencode 2>/dev/null || true)"
    [[ -n "$b" ]] && { printf '%s' "$b"; return 0; }
    if [[ -d "$HOME/.config/opencode" || -d "$HOME/.local/share/opencode" ]]; then
        printf '%s' "(конфиг найден, бинарь не в PATH)"; return 0
    fi
    return 1
}

# ensure_opencode [auto|ask|yes|no]: найти opencode; если нет — предложить
# установку официальным инсталлятором. auto: ask при tty, иначе no.
ensure_opencode() {
    no_cleanup
    local mode="${1:-auto}" where
    if where="$(opencode_present)"; then
        log "opencode найден: $where"
        return 0
    fi
    if [[ "$mode" == auto ]]; then
        if [[ -t 0 && -t 1 ]]; then mode=ask; else mode=no; fi
    fi
    if [[ "$mode" == ask ]]; then
        local ans
        read -r -p "opencode не найден. Установить сейчас? [Y/n]: " ans || ans=y
        case "${ans:-y}" in y|Y|yes|Yes|"") mode=yes ;; *) mode=no ;; esac
    fi
    if [[ "$mode" == yes ]]; then
        local cmd="${OCVPN_OPENCODE_INSTALL_CMD:-curl -fsSL https://opencode.ai/install | bash}"
        log "Ставлю opencode…"
        if bash -c "$cmd"; then
            if where="$(opencode_present)"; then log "opencode установлен: $where"; return 0; fi
            warn "opencode установлен, но не виден в PATH — перезапустите терминал."
            return 0
        fi
        warn "Не удалось установить opencode: https://opencode.ai/docs/"
        return 1
    fi
    warn "opencode не найден. Установите: curl -fsSL https://opencode.ai/install | bash (https://opencode.ai/docs/)"
    return 0
}

# Установить команду /ocvpn в конфиг opencode. Идемпотентно. Целевой
# пользователь: $SUDO_USER (при sudo-установке) либо $HOME.
install_opencode_command() {
    no_cleanup
    local tgt_home cfg
    if [[ -n "${OCVPN_OPENCODE_CMD_DIR:-}" ]]; then
        cfg="$OCVPN_OPENCODE_CMD_DIR"
    else
        if [[ -n "${SUDO_USER:-}" && "$SUDO_USER" != "root" ]]; then
            if is_macos; then
                tgt_home="$(dscl . -read "/Users/$SUDO_USER" NFSHomeDirectory 2>/dev/null | awk '{print $2}')"
            else
                tgt_home="$(getent passwd "$SUDO_USER" 2>/dev/null | cut -d: -f6)"
            fi
            [[ -n "${tgt_home:-}" ]] || tgt_home="/home/$SUDO_USER"
        else
            tgt_home="$HOME"
        fi
        [[ -n "${tgt_home:-}" ]] || tgt_home="/root"
        cfg="${XDG_CONFIG_HOME:-$tgt_home/.config}/opencode/commands"
    fi
    mkdir -p "$cfg" || { err "Не удалось создать $cfg"; return 1; }
    cat > "$cfg/ocvpn.md" <<'OCVPN_CMD_MD'
---
description: Управление ocvpn — статус VPN, подписка, смена IP, свои хосты, старт/стоп
---
Ты — менеджер службы ocvpn (прозрачный VPN между opencode и эндпоинтами opencode/провайдеров).

Сначала ВСЕГДА покажи состояние:
1. `ocvpn --status` (и `systemctl is-active ocvpn.service`, если Linux).
2. Кратко: сервис запущен? exit IP? какой источник подписки?

Затем предложи меню:
1. Сменить IP — `ocvpn --new-ip`. При root/passwordless-sudo соединения сбрасываются автоматически (новый IP применяется сразу). Если прав нет — сообщи: «Перезапустите opencode (закрыть и открыть заново)» — терминал не нужен.
2. Подписка — спроси URL и выполни `ocvpn -sub <URL>` (или `--subs`). При root продублируй: `printf '%s\n' '<URL>' > /etc/ocvpn/subs-url && chmod 600 /etc/ocvpn/subs-url`.
3. Свой хост через VPN — спроси домен(ы) и выполни `ocvpn --add-host <домен>`; убрать — `ocvpn --rm-host <домен>`; показать список — `ocvpn --hosts`.
4. Старт/стоп сервиса — Linux: `systemctl start|stop ocvpn`; macOS: `launchctl kickstart -k system/ai.opencode.ocvpn` / `launchctl bootout system/ai.opencode.ocvpn`.
5. Очистка — `ocvpn --cleanup`.
6. Обновление — `ocvpn --update` (последняя версия из GitHub).

Правила:
- Никогда не запускай интерактивный `sudo` (зависнет). Сначала `id -u`; если не root — `sudo -n true`.
  Есть права → команды напрямую или через `sudo -n`. Нет → только `ocvpn --status`/`-sub`/`--hosts` и инструкция «перезапустите opencode».
- Подкоманды: `/ocvpn ip|new-ip`, `/ocvpn subs <URL>`, `/ocvpn add-host <домен>`, `/ocvpn rm-host <домен>`, `/ocvpn hosts`, `/ocvpn start|stop`, `/ocvpn cleanup`, `/ocvpn status`, `/ocvpn update`.
- Ничего сверх перечисленного не делай.
OCVPN_CMD_MD
    log "Команда /ocvpn установлена: $cfg/ocvpn.md"
    return 0
}

# === Обновление из GitHub ===
# $1 > $2 для версий x.y.z (bash 3.2-совместимо, без sort -V).
_ver_gt() {
    local a="$1" b="$2" IFS='.'
    local -a A=($a) B=($b)
    local i x y
    for i in 0 1 2 3 4; do
        x="${A[$i]:-0}"; y="${B[$i]:-0}"
        [[ "$x" =~ ^[0-9]+$ ]] || x=0
        [[ "$y" =~ ^[0-9]+$ ]] || y=0
        (( 10#$x > 10#$y )) && return 0
        (( 10#$x < 10#$y )) && return 1
    done
    return 1
}

# Последняя доступная версия в репозитории и ref для неё.
# Печатает "version<TAB>ref" (ref — тег вида vX.Y.Z либо main).
gh_resolve() {
    local repo="$1" rel tag main_tmp="" main_ver="" best="" ref="" v
    rel="$(curl -fsSL --connect-timeout 8 --max-time 15 "https://api.github.com/repos/$repo/releases/latest" 2>/dev/null | python3 -c 'import sys,json; print(json.load(sys.stdin).get("tag_name","") or "")' 2>/dev/null || true)"
    tag="$(curl -fsSL --connect-timeout 8 --max-time 15 "https://api.github.com/repos/$repo/tags" 2>/dev/null | python3 -c 'import sys,json; d=json.load(sys.stdin); print(d[0]["name"] if d else "")' 2>/dev/null || true)"
    # main может быть впереди тегов (maintainer коммитит без релиза)
    main_tmp="$(mktemp /tmp/ocvpn-main.XXXXXX)"
    if curl -fsSL --connect-timeout 8 --max-time 30 \
        "https://raw.githubusercontent.com/$repo/main/ocvpn.sh" -o "$main_tmp" 2>/dev/null; then
        main_ver="$(grep -m1 -o 'OCVPN_VERSION="[0-9.]*"' "$main_tmp" 2>/dev/null | cut -d'"' -f2)"
    fi
    rm -f "$main_tmp"
    for v in "${rel#v}" "${tag#v}" "${main_ver:-}"; do
        [[ -z "$v" ]] && continue
        if [[ -z "$best" ]] || _ver_gt "$v" "$best"; then best="$v"; fi
    done
    [[ -n "$best" ]] || return 1
    if [[ -n "$main_ver" && "$best" == "$main_ver" ]]; then
        ref="main"
    elif [[ -n "$tag" && "${tag#v}" == "$best" ]]; then
        ref="$tag"
    elif [[ -n "$rel" && "${rel#v}" == "$best" ]]; then
        ref="$rel"
    else
        ref="v$best"
    fi
    printf '%s\t%s\n' "$best" "$ref"
}

gh_latest_version() { gh_resolve "$1" 2>/dev/null | cut -f1; }

# С кешем (по умолчанию 1 ч), чтобы не дёргать GH при каждом старте.
gh_latest_version_cached() {
    local repo="$1" cache ttl now last ver
    cache="${OCVPN_STATE_DIR:-${OCVPN_USER_HOME:-$HOME}/.local/share/ocvpn}/update_check"
    ttl="${OCVPN_UPDATE_TTL:-3600}"
    now="$(date +%s 2>/dev/null || echo 0)"
    if [[ "$ttl" != "0" && -f "$cache" ]]; then
        last="$(cut -f1 "$cache" 2>/dev/null)"
        ver="$(cut -f2 "$cache" 2>/dev/null)"
        if [[ -n "$last" && -n "$ver" ]] && (( now - last < ttl )); then
            printf '%s' "$ver"; return 0
        fi
    fi
    ver="$(gh_latest_version "$repo" || true)"
    if [[ -n "$ver" ]]; then
        mkdir -p "$(dirname "$cache")" 2>/dev/null || true
        printf '%s\t%s\n' "$now" "$ver" > "$cache" 2>/dev/null || true
    fi
    printf '%s' "$ver"
}

# Скачать и установить последнюю версию ocvpn.sh из GitHub.
do_update() {
    local repo="${OCVPN_REPO:-OTumanov/ocvpn}"
    local bin="${OCVPN_BIN:-/usr/local/bin/ocvpn}"
    local app="${OCVPN_APP_SCRIPT:-/Applications/OCVPN.app/Contents/Resources/ocvpn.sh}"
    local curver="$OCVPN_VERSION" resolved ver ref tmp="" newver=""
    log "Проверяю обновления: $repo…"
    resolved="$(gh_resolve "$repo")" || true
    if [[ -z "$resolved" ]]; then
        err "Не удалось определить последнюю версию в $repo (нет сети?)"
        return 1
    fi
    ver="${resolved%%$'\t'*}"
    ref="${resolved#*$'\t'}"
    if [[ "$ver" == "$curver" ]]; then
        log "Уже последняя версия: $curver."
        return 0
    fi
    tmp="$(mktemp /tmp/ocvpn-upd.XXXXXX)"
    if ! curl -fsSL --connect-timeout 10 --max-time 60 \
        "https://raw.githubusercontent.com/$repo/$ref/ocvpn.sh" -o "$tmp" 2>/dev/null; then
        err "Не удалось скачать $repo@$ref"
        rm -f "$tmp"; return 1
    fi
    # базовая валидация: это bash-скрипт ocvpn
    if ! grep -q 'OCVPN_VERSION=' "$tmp" 2>/dev/null || ! bash -n "$tmp" 2>/dev/null; then
        err "Скачанный файл не похож на ocvpn.sh — прерываю."
        rm -f "$tmp"; return 1
    fi
    newver="$(grep -m1 -o 'OCVPN_VERSION="[0-9.]*"' "$tmp" | cut -d'"' -f2)"
    newver="${newver:-$ver}"
    log "Обновляю $curver → $newver ($ref)…"
    if ! install -m 0755 "$tmp" "$bin" 2>/dev/null; then
        err "Не удалось установить $bin (нужен root?)"
        rm -f "$tmp"; return 1
    fi
    if [[ -f "$app" ]]; then
        install -m 0644 "$tmp" "$app" 2>/dev/null && log "Обновлён бандл GUI: $app"
    fi
    rm -f "$tmp"
    log "Установлено: $( "$bin" --version 2>/dev/null || echo "ocvpn $newver" )"
    warn "Перезапусти VPN: ocvpn --restart"
    return 0
}

# При старте: если в GH есть новее — сообщить и (в TTY) предложить обновиться.
check_update_offer() {
    [[ -n "${OCVPN_NO_UPDATE_CHECK:-}" ]] && return 0
    local latest tty_ok=0 ans=""
    latest="$(gh_latest_version_cached "${OCVPN_REPO:-OTumanov/ocvpn}")"
    [[ -n "$latest" ]] || return 0
    _ver_gt "$latest" "$OCVPN_VERSION" || return 0
    warn "Доступна новая версия ocvpn: $latest (у тебя $OCVPN_VERSION)."
    if [[ -n "${OCVPN_ASSUME_TTY:-}" ]] || { [[ -t 0 ]] && [[ -t 1 ]]; }; then
        tty_ok=1
    fi
    if [[ $tty_ok -eq 1 ]]; then
        printf '%s' "Обновить сейчас? [y/N] "
        read -r ans || true
        if [[ "$ans" == [yYдД]* || "$ans" == yes || "$ans" == YES || "$ans" == да || "$ans" == ДА ]]; then
            if do_update; then
                log "Запускаю обновлённую версию…"
                exec "${OCVPN_BIN:-/usr/local/bin/ocvpn}" "$@"
            fi
        else
            log "Обновление отложено. Отключить проверку: OCVPN_NO_UPDATE_CHECK=1"
        fi
    else
        log "Обновиться: ocvpn --update"
    fi
    return 0
}

# === Main ===
print_help() {
    cat <<HELP_EOF
ocvpn $OCVPN_VERSION — прозрачная маршрутизация эндпоинтов opencode через VPN.

Поддерживаемые протоколы подписки: vless, vmess, trojan, shadowsocks (ss),
http/https (прокси), socks/socks5. hysteria2 не поддерживается (это sing-box,
в Xray-core его нет).

Использование:
  ocvpn                  запустить в foreground (терминал занят, Ctrl-C = стоп + cleanup)
  ocvpn --daemon         запустить в фоне (лог: $OCVPN_LOG), терминал свободен
  ocvpn --daemon --watch фон + вотчдог (сам ловит лимиты/геоблок и ротирует IP)
  ocvpn --watch          вотчдог в foreground (ловит лимиты/геоблок в логе opencode)
  ocvpn --new-ip         сменить IP сейчас (то же, что --rotate): другой exit IP
  ocvpn --restart        перезапустить в фоне: новый ключ + (обычно) новый IP
  ocvpn --rotate [why]   то же, что --new-ip (алиас)

  ocvpn --install-opencode-command
                         установить команду /ocvpn в конфиг opencode
  ocvpn --ensure-opencode [auto|yes|no]
                         найти opencode; если нет — предложить установку

  -sub URL|ФАЙЛ, --subs URL|ФАЙЛ
                        разовый источник ключей для запуска/рестарта.
                        Файл может содержать несколько ссылок на подписки
                        и/или готовые ключи (по строке) — берутся все разом.

  Источники ключей: OCVPN_SUBS_URL (env) > ~/.ocvpn-subs-url (файл, можно
  НЕСКОЛЬКО ссылок по строкам) > /etc/ocvpn/subs-url > публичный fallback.
  GitHub-ссылки вида .../blob/... автоматически превращаются в raw.

  При подключении автоматически проверяется доступность моделей opencode
  из текущего региона (geo-block). Если модели недоступны — exit IP
  попадает в карантин на 12 ч, подключение отменяется, пробуется следующий.
  Ноды из стран $BLOCKED_COUNTRIES в пул не берутся (OCVPN_BLOCKED_COUNTRIES).

  ocvpn --add-host ДОМЕН  добавить свой хост для обхода через VPN (сразу, если активен).
                          *.ДОМЕН — сам сайт и все его поддомены (список из CT-логов)
  ocvpn --rm-host ДОМЕН   убрать домен из пользовательского списка (файл: $USER_HOSTS_FILE)
  ocvpn --hosts           показать итоговый список доменов (встроенные + свои)
  ocvpn --cleanup        снять маршрутизацию, убрать IPv4-записи из /etc/hosts
  ocvpn --status         показать состояние (xray, порты, маршруты, exit IP, карантин)
  ocvpn --update         скачать и установить последнюю версию из GitHub (Linux/macOS)
  ocvpn --version        версия
  ocvpn --help           эта справка

Только трафик к эндпоинтам opencode и провайдеров на порту 443 идёт через VPN.
Вотчдог триггерит IP-лимиты и геоблок opencode/zen/go (страна exit-ноды);
ollama/баланс/биллинг игнорятся.
HELP_EOF
}

do_status() {
    local rc=0
    echo "ocvpn $OCVPN_VERSION ($OCVPN_OS)"
    if pgrep -f "xray run" >/dev/null 2>&1; then
        echo "xray: запущен ($(pgrep -f "xray run" | grep -c .) проц.)"
    else
        echo "xray: НЕ запущен"
        rc=1
    fi
    local p tport="$REDIRECT_PORT"
    is_macos && tport=443
    for p in "$SOCKS_PORT" "$HTTP_PORT" "$tport"; do
        if (command -v ss &>/dev/null && ss -tln 2>/dev/null | grep -F ":$p " >/dev/null) \
            || (exec 3<>/dev/tcp/127.0.0.1/$p) 2>/dev/null; then
            { exec 3>&-; } 2>/dev/null || true
            echo "порт $p: слушается"
        else
            echo "порт $p: закрыт"
            rc=1
        fi
    done
    if is_macos; then
        if grep -q -- "$HOSTS_MARK" "$HOSTS_FILE" 2>/dev/null \
            && grep -q "127\.0\.0\.1 .*$HOSTS_MARK" "$HOSTS_FILE" 2>/dev/null; then
            echo "маршруты (hosts → 127.0.0.1): есть"
        else
            echo "маршруты (hosts → 127.0.0.1): нет"
            rc=1
        fi
    else
        if iptables -t nat -S OUTPUT 2>/dev/null | grep -F -- "-j $IPTABLES_CHAIN" >/dev/null; then
            echo "маршруты (iptables $IPTABLES_CHAIN): есть"
        else
            echo "маршруты (iptables $IPTABLES_CHAIN): нет"
            rc=1
        fi
    fi
    if grep -q -- "$HOSTS_MARK" "$HOSTS_FILE" 2>/dev/null; then
        echo "$HOSTS_FILE: записей ocvpn — $(grep -c -- "$HOSTS_MARK" "$HOSTS_FILE")"
    else
        echo "$HOSTS_FILE: записей ocvpn нет"
        rc=1
    fi
    # Активный ключ / exit IP / карантин / вотчдог (всё read-only)
    if [[ -f "$ACTIVE_FILE" ]]; then
        local kl kh kp
        kl="$(_active_get ACTIVE_LABEL)"; kl="${kl:-?}"
        kh="$(_active_get ACTIVE_HOST)"; kh="${kh:-?}"
        kp="$(_active_get ACTIVE_PORT)"; kp="${kp:-?}"
        echo "ключ: $kl ($kh:$kp)"
    else
        echo "ключ: нет активного (active.env)"
    fi
    local eip
    eip="$(exit_ip_fast)"
    if [[ -n "$eip" ]]; then
        echo "exit IP: $eip"
    else
        echo "exit IP: недоступен"
        rc=1
    fi
    echo "карантин: $(quarantine_count) записей"
    echo "страны-исключения: ${BLOCKED_COUNTRIES:-нет}"
    # Пул балансера: в отдельном --status TMPDIR свой, поэтому ищем живой
    # nodes.json запущенного демона (самый свежий под TMPDIR_BASE).
    local pool_file="${TMPDIR:-}/balanced/nodes.json"
    [[ -r "$pool_file" ]] || pool_file="$(ls -1t "${TMPDIR_BASE:-/tmp/opencode-vpn}"/*/balanced/nodes.json 2>/dev/null | head -1)"
    if [[ -r "$pool_file" ]]; then
        echo "пул: $(python3 -c "import json;print(len(json.load(open('$pool_file'))))" 2>/dev/null || echo 0) нод"
    else
        echo "пул: 0 нод"
    fi
    # остатки probe-процессов xray (только probe_*, не основной xray демона)
    local probe_n=0
    probe_n="$( { pgrep -u "$(id -u)" -f "xray run -c ${TMPDIR_BASE:-/tmp/opencode-vpn}/.*/probe_" 2>/dev/null || true; } | grep -c . )" || true
    echo "probe-xray: $probe_n"
    local watch_n=0
    watch_n="$( { pgrep -u "$(id -u)" -f 'ocvpn --watch' 2>/dev/null || true; } | grep -c . )" || true
    echo "вотчдоги: $watch_n"
    if [[ -f "$WATCH_PIDFILE" ]] && kill -0 "$(cat "$WATCH_PIDFILE" 2>/dev/null)" 2>/dev/null; then
        echo "вотчдог: запущен (pid $(cat "$WATCH_PIDFILE"))"
    else
        echo "вотчдог: выключен"
    fi
    return $rc
}

# Быстрый опрос exit IP для --status (один URL, короткий таймаут)
exit_ip_fast() {
    local ip
    ip=$(curl -fsSL --max-time 3 --proxy "socks5h://127.0.0.1:$SOCKS_PORT" \
        https://api.ipify.org 2>/dev/null || true)
    ip="$(printf '%s' "${ip:-}" | tr -d '[:space:]')"
    if [[ "$ip" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
        printf '%s' "$ip"
    fi
    return 0
}

# === Автоподъём прав ===
# Командам, которые правят маршруты (pf/iptables), нужен root. Если запускают
# из интерактивного терминала не от root — прозрачно перезапускаемся через sudo
# (один запрос пароля). Не-TTY (тесты/CI/агент) и OCVPN_NO_ELEVATE не трогаем.
_has_watch() { local a; for a in "$@"; do [[ "$a" == "--watch" ]] && return 0; done; return 1; }
_args_without_watch() { local a; for a in "$@"; do [[ "$a" == "--watch" ]] || printf '%s\n' "$a"; done; return 0; }

# Запуск в фоне. --watch => поднять и держателя, и отдельный вотчдог (раньше в
# фон уходил только вотчдог без VPN). Вынесено ради тестов.
daemon_start() {
    no_cleanup
    mkdir -p "$(dirname "$OCVPN_LOG")"
    _ensure_private_log "$OCVPN_LOG"
    local -a pass=() a
    while IFS= read -r a; do [[ -n "$a" ]] && pass+=("$a"); done \
        < <(_args_without_watch "$@")
    # shellcheck disable=SC2094
    _spawn "$OCVPN_LOG" "$0" ${pass[@]+"${pass[@]}"}
    log "ocvpn $OCVPN_VERSION запущен в фоне (лог $OCVPN_LOG)"
    if _has_watch "$@"; then
        _spawn "$OCVPN_LOG" "$0" --watch --user-home "${OCVPN_USER_HOME:-$HOME}"
        log "вотчдог запущен (pid $!)"
    fi
    return 0
}

_needs_root() {
    case "${1:-}" in
        ""|--rotate|--new-ip|--restart|--watch|--daemon|-d|--cleanup|--add-host|--rm-host|--remove-host|--update|--self-update) return 0 ;;
        # Модификаторы обычного запуска (не подкоманды): с них тоже нужен root.
        -sub|--subs|--user-home) return 0 ;;
        *) return 1 ;;
    esac
}

# Доп. аргументы для `sudo` (по строке): дом пользователя + источник подписки,
# если их нет среди аргументов. Вынесено отдельно ради тестов.
_elevate_args() {
    local -a extra=() a
    local have_subs=0 have_home=0
    for a in "$@"; do
        [[ "$a" == "--subs" || "$a" == "-sub" ]] && have_subs=1
        [[ "$a" == "--user-home" ]] && have_home=1
    done
    [[ $have_home -eq 0 ]] && extra+=(--user-home "${OCVPN_USER_HOME:-$HOME}")
    if [[ $have_subs -eq 0 && -n "${OCVPN_SUBS_FILE:-}" ]]; then
        extra+=(--subs "$OCVPN_SUBS_FILE")
    fi
    # SUBS_URL с токеном НЕ кладём в argv: он уходит в дочерний процесс через
    # OCVPN_SUBS_URL + sudo --preserve-env (иначе токен виден в ps aux).
    [[ ${#extra[@]} -gt 0 ]] && printf '%s\n' "${extra[@]}"
    return 0
}

# Нужен ли подъём прав? Вынесено ради тестов (OCVPN_ASSUME_TTY эмулирует TTY).
_elevate_active() {
    [[ "$(id -u 2>/dev/null || echo 1)" == "0" ]] && return 1
    [[ -n "${OCVPN_NO_ELEVATE:-}" ]] && return 1
    if [[ -z "${OCVPN_ASSUME_TTY:-}" ]]; then
        [[ -t 0 && -t 1 ]] || return 1
    fi
    command -v sudo >/dev/null 2>&1 || return 1
    return 0
}

_self_path() {
    local self="$0"
    [[ -f "$self" ]] || self="$(command -v ocvpn 2>/dev/null || printf '%s' "$0")"
    printf '%s' "$self"
}

# Перезапуск себя под sudo. OCVPN_ELEVATE_DRYRUN=1 — только печать (тесты).
_elevate_exec() {
    local self="$1"; shift
    printf '%s\n' "[i] Для маршрутизации нужен root — перезапускаю через sudo…" >&2
    local -a sudo_args=()
    [[ -n "${OCVPN_SUBS_URL:-}" ]] && sudo_args+=(--preserve-env=OCVPN_SUBS_URL)
    if [[ -n "${OCVPN_ELEVATE_DRYRUN:-}" ]]; then
        printf 'SUDO'
        [[ ${#sudo_args[@]} -gt 0 ]] && printf ' %s' "${sudo_args[@]}"
        printf ' %s' "$self"; printf ' %s' "$@"; printf '\n'
        return 0
    fi
    if [[ ${#sudo_args[@]} -gt 0 ]]; then
        exec sudo "${sudo_args[@]}" "$self" "$@"
    else
        exec sudo "$self" "$@"
    fi
}

maybe_elevate() {
    _elevate_active || return 0
    local self; self="$(_self_path)"
    # Секрет не в argv: дочерний процесс получает подписку из окружения.
    if [[ -n "${SUBS_URL:-}" && "$SUBS_URL" != "$SUBS_FALLBACK_URL" ]]; then
        export OCVPN_SUBS_URL="$SUBS_URL"
    fi
    local -a extra=() a
    while IFS= read -r a; do [[ -n "$a" ]] && extra+=("$a"); done \
        < <(_elevate_args "$@")
    # bash 3.2 (macOS) ругается на "${arr[@]}" при пустом массиве под set -u.
    if [[ ${#extra[@]} -gt 0 ]]; then
        _elevate_exec "$self" "${extra[@]}" "$@"
    else
        _elevate_exec "$self" "$@"
    fi
}

main() {
    local _a
    for _a in "$@"; do
        case "$_a" in
            --balanced) OCVPN_BALANCE=1 ;;
            --single) OCVPN_BALANCE=0 ;;
        esac
    done
    # --subs <url|файл> в любом месте командной строки: разовый источник ключей
    # для этого запуска/рестарта (фоновым потомкам достаётся через export).
    parse_subs_flag "$@"
    if _needs_root "$@"; then
        maybe_elevate "$@"
    fi
    if [[ -n "${OCVPN_SUBS_URL:-}" ]]; then
        SUBS_URL="$OCVPN_SUBS_URL"
    fi
    case "${1:-}" in
        --help|-h)
            no_cleanup
            print_help
            exit 0
            ;;
        --version|-V)
            no_cleanup
            echo "ocvpn $OCVPN_VERSION"
            exit 0
            ;;
        --install-opencode-command)
            install_opencode_command
            exit $?
            ;;
        --ensure-opencode)
            ensure_opencode "${2:-auto}"
            exit $?
            ;;
        --status)
            no_cleanup
            do_status
            exit $?
            ;;
        --add-host)
            no_cleanup
            add_host "${2:-}"
            exit $?
            ;;
        --rm-host|--remove-host)
            no_cleanup
            rm_host "${2:-}"
            exit $?
            ;;
        --hosts|--list-hosts)
            no_cleanup
            hosts_list
            exit 0
            ;;
        --rotate|--new-ip)
            do_rotate "${2:-ручная ротация}"
            exit $?
            ;;
        --restart)
            do_restart
            exit $?
            ;;
        --watch)
            do_watch
            exit $?
            ;;
        --daemon|-d)
            # Фон: отрыв от терминала (setsid, если есть, иначе голый & — см. _spawn).
            shift
            daemon_start "$@"
            exit 0
            ;;
        --cleanup)
            no_cleanup  # чистим явно ниже, EXIT-trap не нужен
            mkdir -p "$TMPDIR_BASE"
            stop_all
            cleanup_routes
            log "OCVPN остановлен: xray/вотчдог убиты, маршруты сняты."
            exit 0
            ;;
        --update|--self-update)
            no_cleanup
            do_update
            exit $?
            ;;
    esac

    # Самый первый вывод подключения — откуда берём ключи.
    print_subs_banner

    # Проверка новой версии при запуске (с кешем; в TTY предложит обновиться).
    check_update_offer "$@"

    # Check dependencies (набор зависит от ОС)
    if is_macos; then
        for cmd in curl python3 unzip pfctl dig; do
            command -v "$cmd" &>/dev/null || { err "Нужен $cmd"; exit 1; }
        done
    else
        for cmd in curl python3 unzip iptables; do
            command -v "$cmd" &>/dev/null || { err "Нужен $cmd (apt install iptables)"; exit 1; }
        done
    fi

    if [[ "$SUBS_FROM_FALLBACK" == 1 && "${OCVPN_SUBS_FROM_FLAG:-0}" != 1 \
          && -z "${OCVPN_SUBS_FILE:-}" ]]; then
        warn "Подписка не задана — используется публичный fallback-источник (чужой). Своя: ~/.ocvpn-subs-url или системная /etc/ocvpn/subs-url"
    fi
    if [[ "${OCVPN_SUBS_FROM_FLAG:-}" == 1 ]]; then
        log "Подписка из -sub/--subs (разово; постоянно: ~/.ocvpn-subs-url или /etc/ocvpn/subs-url)"
    fi

    OCVPN_OWNER=1  # этот процесс владеет xray+маршрутами — EXIT-trap активен
    mkdir -p "$TMPDIR_BASE"
    TMPDIR=$(mktemp -d "$TMPDIR_BASE/XXXXXX")

    find_xray

    # Сначала валидируем подписку, и только потом гасим прошлый туннель: иначе
    # при пустой/битой подписке пользователь остаётся без VPN вообще.
    fetch_subscription || exit 1

    # Singleton: гасим прошлые держатели/xray/вотчдоги, чтобы не плодить дубли.
    stop_all
    _macos_check_port443 || exit 1

    if [[ "${OCVPN_BALANCE:-1}" != "0" ]]; then
        if run_balanced; then
            exit 0
        fi
        warn "balanced: откат на одиночный ключ"
    fi

    if ! pick_working_key ""; then
        err "Все кандидаты не сработали. Запусти ещё раз — будут другие случайные."
        exit 1
    fi
    activate_current || exit 1
    # Держим xray: USR1-ротация уже armed (trap rotate_now), дальше supervise.
    # На выходе cleanup снимет маршруты, т.к. xray уже будет мёртв
    # и REDIRECT-правила стали бы чёрной дырой.
    start_watch_if_enabled
    supervise
}

# Запуск main только при исполнении файла, не при source (нужно для тестов/покрытия).
if [[ "${BASH_SOURCE[0]}" == "$0" ]]; then
    main "$@"
fi
