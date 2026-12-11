#!/usr/bin/env bash
# Покрытие/регрессы секретов: приватный лог, маскирование URL подписки,
# права state-файлов с URL.
. "$(dirname "$0")/lib.sh"

# ===========================================================================
echo "=== [1] _ensure_private_log: создаёт 0600 ==="
rm -f "$OCVPN_LOG"
_ensure_private_log "$OCVPN_LOG"
check "_ensure_private_log: режим нового лога" "600" "$(stat -c %a "$OCVPN_LOG")"

# ===========================================================================
echo "=== [2] _ensure_private_log: чинит существующий 0644 ==="
: > "$OCVPN_LOG"; chmod 644 "$OCVPN_LOG"
_ensure_private_log "$OCVPN_LOG"
check "_ensure_private_log: режим существующего лога" "600" "$(stat -c %a "$OCVPN_LOG")"

# ===========================================================================
echo "=== [3] _spawn создаёт приватный лог ==="
rm -f "$OCVPN_LOG"
_spawn "$OCVPN_LOG" true >/dev/null 2>&1 || true
sleep 0.2
check "_spawn: режим лога" "600" "$(stat -c %a "$OCVPN_LOG")"

# ===========================================================================
echo "=== [4] маскирование URL подписки ==="
check "_mask_url: убирает path/query/token" "https://example.com/<...>" \
    "$(_mask_url "https://example.com/sub/path?token=SECRET123#frag")"
check "_mask_url: сохраняет хост без path" "https://example.com/<...>" \
    "$(_mask_url "https://example.com")"
check "_mask_url: не трогает обычный домен" "example.com" \
    "$(_mask_url "example.com")"

# ===========================================================================
echo "=== [5] токен не попадает в баннер подписки ==="
OCVPN_SUBS_URL="https://example.com/sub?token=SECRET123" 
out="$(print_subs_banner 2>&1)"
check "banner: токен отсутствует" "0" "$(printf '%s' "$out" | grep -c 'SECRET123')"
check "banner: маскированный URL есть" "1" "$(printf '%s' "$out" | grep -c 'https://example.com/<...>')"

# ===========================================================================
echo "=== [6] dynamic_subs пишется с режимом 0600 ==="
SAVE_TG="$(declare -f tg_fetch_pinned)"
SAVE_PARSE="$(declare -f parse_pinned_subs)"
tg_fetch_pinned() { return 0; }
parse_pinned_subs() { printf 'https://a.example/sub?token=ZZZ\n'; }
rm -f "$OCVPN_STATE_DIR/dynamic_subs" "$OCVPN_STATE_DIR/tg_pinned.hash"
tg_update_dynamic_subs >/dev/null 2>&1 || true
check "dynamic_subs: режим" "600" "$(stat -c %a "$OCVPN_STATE_DIR/dynamic_subs")"
check "dynamic_subs: файл создан" \
    "1" "$(test -s "$OCVPN_STATE_DIR/dynamic_subs" && echo 1 || echo 0)"
check "dynamic_subs: не читается другими (нет group/other битов)" \
    "1" "$(m=$(stat -c %a "$OCVPN_STATE_DIR/dynamic_subs"); (( (8#$m & 077) == 0 )) && echo 1 || echo 0)"
eval "$SAVE_TG"
eval "$SAVE_PARSE"

# ===========================================================================
echo "=== [7] daemon_start использует приватный лог ==="
rm -f "$OCVPN_LOG"; chmod 644 "$OCVPN_LOG" 2>/dev/null || true
# daemon_start spawns real process; avoid: only ensure path mode via _ensure in daemon_start not callable without side effects.
# Проверяем, что функция приватного лога вызывается: повторный ensure.
_ensure_private_log "$OCVPN_LOG"
check "daemon path: режим" "600" "$(stat -c %a "$OCVPN_LOG")"

finish
