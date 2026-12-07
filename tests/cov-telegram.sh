#!/usr/bin/env bash
# TDD: парсер закреплённого сообщения Telegram (rich_message -> список подписок).
. "$(dirname "$0")/lib.sh"

mk() { mktemp -d "$WORK/cfg.XXXXXX"; }

# Закреплённое как в реальном канале: ссылки встречаются дважды (text + link),
# идут блоками, порядок важен, повторы дедупятся.
d="$(mk)"
cat > "$d/chat.json" <<'JSON'
{"ok":true,"result":{"pinned_message":{"rich_message":{"blocks":[
 {"type":"paragraph","elements":[{"type":"text","text":"📚 Подписки VPN"}]},
 {"type":"paragraph","elements":[{"type":"text","text":"🔥 1. "},{"type":"code","text":"https://sub.one/aaa"}]},
 {"type":"paragraph","elements":[{"type":"text","text":"🔥 2. https://sub.two/bbb"}]},
 {"type":"paragraph","elements":[{"type":"text","text":"🔥 1 dup "},{"type":"link","href":"https://sub.one/aaa","text":"https://sub.one/aaa"}]},
 {"type":"paragraph","elements":[{"type":"link","text":"vless://uuid@host.example:443?x=1"}]}
]}}}}
JSON
check "parse pinned: уникальные в порядке" \
  "https://sub.one/aaa
https://sub.two/bbb
vless://uuid@host.example:443?x=1" \
  "$(parse_pinned_subs "$d/chat.json")"

# Без закреплённого сообщения — пусто, без падения.
d="$(mk)"; printf '%s\n' '{"ok":true,"result":{"pinned_message":{}}}' > "$d/chat.json"
check "parse pinned: пусто" "" "$(parse_pinned_subs "$d/chat.json")"

# Нет rich_message — тоже пусто.
d="$(mk)"; printf '%s\n' '{"ok":true,"result":{}}' > "$d/chat.json"
check "parse pinned: нет rich_message" "" "$(parse_pinned_subs "$d/chat.json")"

# error-ветки
d="$(mk)"
parse_pinned_subs "$d/nope.json" >/dev/null 2>&1; rc=$?
check "parse pinned: нет файла -> rc1" "1" "$rc"

printf 'not json' > "$d/bad.json"
parse_pinned_subs "$d/bad.json" >/dev/null 2>&1; rc=$?
check "parse pinned: битый json -> rc1" "1" "$rc"

# tg_update_dynamic_subs: changed -> 0, unchanged -> 2
dt="$(mktemp -d "$WORK/tg.XXXXXX")"
OCVPN_STATE_DIR="$dt/state"; mkdir -p "$OCVPN_STATE_DIR"
TMPDIR="$dt/tmp"; mkdir -p "$TMPDIR"
tg_fetch_pinned() { printf '%s' '{"ok":true,"result":{"pinned_message":{"rich_message":{"blocks":[{"text":"https://sub.one/aaa"},{"text":"https://sub.two/bbb"}]}}}}' > "$TMPDIR/tg_chat.json"; return 0; }
tg_update_dynamic_subs; rc=$?
check "tg: changed -> 0" "0" "$rc"
check "tg: dynamic_subs строк" "2" "$(grep -c . "$OCVPN_STATE_DIR/dynamic_subs")"
tg_update_dynamic_subs; rc=$?
check "tg: unchanged -> 2" "2" "$rc"

finish
