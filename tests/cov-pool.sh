#!/usr/bin/env bash
# TDD: build_balanced_nodes — сбор пула 3..7 из подписок, карантин, дедуп host:port.
. "$(dirname "$0")/lib.sh"

mk() { mktemp -d "$WORK/cfg.XXXXXX"; }

seed() { # file
    cat > "$1" <<'EOF'
vless://11111111-1111-1111-1111-111111111111@h1.example:443?security=tls&sni=h1.example&type=tcp#one
vless://22222222-2222-2222-2222-222222222222@h2.example:443?security=tls&sni=h2.example&type=tcp#two
vless://33333333-3333-3333-3333-333333333333@h3.example:443?security=tls&sni=h3.example&type=tcp#three
vless://44444444-4444-4444-4444-444444444444@h4.example:443?security=tls&sni=h4.example&type=tcp#four
vless://55555555-5555-5555-5555-555555555555@h5.example:443?security=tls&sni=h5.example&type=tcp#five
EOF
}

# карантин: h2 исключается
quarantine_blocked() { [[ "$1" == "h2.example" ]]; }
d="$(mk)"; seed "$d/subs.txt"
build_balanced_nodes "$d/subs.txt" "$d/nodes.json" 4 >/dev/null 2>&1
check "pool: размер 4" "4" "$(jget "$d/nodes.json" "len(d)")"
check "pool: теги node-1..4" "node-1,node-2,node-3,node-4" "$(jget "$d/nodes.json" "','.join(o['tag'] for o in d)")"
check "pool: карантин h2 исключён" "0" "$(jget "$d/nodes.json" "sum(1 for o in d if o.get('settings',{}).get('address')=='h2.example')")"

quarantine_blocked() { return 1; }

# меньше кандидатов, чем N — берём сколько есть
d2="$(mk)"; head -n 2 "$d/subs.txt" > "$d2/subs.txt"
build_balanced_nodes "$d2/subs.txt" "$d2/nodes.json" 7 >/dev/null 2>&1
check "pool: меньше кандидатов -> все" "2" "$(jget "$d2/nodes.json" "len(d)")"

# дедуп host:port: дубликат h1 не должен дать 2 ноды
d3="$(mk)"; seed "$d3/subs.txt"; { cat "$d3/subs.txt"; head -n 1 "$d3/subs.txt"; } > "$d3/dup.txt"
build_balanced_nodes "$d3/dup.txt" "$d3/nodes.json" 7 >/dev/null 2>&1
check "pool: дедуп host:port" "5" "$(jget "$d3/nodes.json" "len(d)")"

# пусто -> rc 1
d4="$(mk)"; : > "$d4/subs.txt"
build_balanced_nodes "$d4/subs.txt" "$d4/nodes.json" 5 >/dev/null 2>&1; rc=$?
check "pool: пусто -> rc1" "1" "$rc"

# дефолтный n (без 3-го аргумента) = 5
d5="$(mk)"; seed "$d5/subs.txt"
build_balanced_nodes "$d5/subs.txt" "$d5/nodes.json" >/dev/null 2>&1
check "pool: дефолт без n -> 5" "5" "$(jget "$d5/nodes.json" "len(d)")"

# мусорный n -> дефолт 5
d6="$(mk)"; seed "$d6/subs.txt"
build_balanced_nodes "$d6/subs.txt" "$d6/nodes.json" abc >/dev/null 2>&1
check "pool: мусорный n -> дефолт 5" "5" "$(jget "$d6/nodes.json" "len(d)")"

# нет файла подписок -> rc1
build_balanced_nodes "$d6/missing.txt" "$d6/nodes.json" >/dev/null 2>&1; rc=$?
check "pool: нет файла -> rc1" "1" "$rc"

# битый ключ пропускается (url_host_port fail)
d7="$(mk)"; seed "$d7/subs.txt"; { cat "$d7/subs.txt"; echo 'vless://bad'; } > "$d7/s.txt"
build_balanced_nodes "$d7/s.txt" "$d7/nodes.json" 5 >/dev/null 2>&1
check "pool: битый ключ пропущен" "5" "$(jget "$d7/nodes.json" "len(d)")"

# node_probe_ok: мёртвый xray -> 1
XRAY_BIN=/bin/false node_probe_ok "vless://11111111-1111-1111-1111-111111111111@h9.example:443?security=tls&sni=h9.example&type=tcp#x" 1 >/dev/null 2>&1
check "pool: node_probe мёртвая -> 1" "1" "$?"

# node_probe_ok: живой (фейковый xray спит, curl отдаёт 204) -> 0
cat > "$WORK/fake-xray" <<'EOF'
#!/usr/bin/env bash
sleep 30
EOF
chmod +x "$WORK/fake-xray"
curl() { printf '204'; }
XRAY_BIN="$WORK/fake-xray" node_probe_ok "vless://11111111-1111-1111-1111-111111111111@h9.example:443?security=tls&sni=h9.example&type=tcp#x" 2 >/dev/null 2>&1
check "pool: node_probe живая -> 0" "0" "$?"

# node_probe_ok: xray жив, но probe 000 -> 1
curl() { printf '000'; }
XRAY_BIN="$WORK/fake-xray" node_probe_ok "vless://11111111-1111-1111-1111-111111111111@h9.example:443?security=tls&sni=h9.example&type=tcp#x" 3 >/dev/null 2>&1
check "pool: node_probe 000 -> 1" "1" "$?"

# валидация: в пул попадают только прошедшие node_probe_ok
d8="$(mk)"; seed "$d8/subs.txt"
shuffle() { cat; }
node_probe_ok() { [[ "$1" == *h1* || "$1" == *h3* || "$1" == *h5* ]]; }
OCVPN_BALANCE_VALIDATE=1 build_balanced_nodes "$d8/subs.txt" "$d8/nodes.json" 5 >/dev/null 2>&1
check "pool: валидация оставляет живые" "3" "$(jget "$d8/nodes.json" "len(d)")"
check "pool: валидация теги" "node-1,node-2,node-3" "$(jget "$d8/nodes.json" "','.join(o['tag'] for o in d)")"

# merge_dynamic_subs: добавляет ключи из dynamic_subs с дедупом
dm="$(mktemp -d "$WORK/merge.XXXXXX")"
OCVPN_STATE_DIR="$dm/state"; mkdir -p "$OCVPN_STATE_DIR"
TMPDIR="$dm/tmp"; mkdir -p "$TMPDIR"
SUBS_FILE="$dm/subs.txt"
printf '%s\n' 'https://sub.one/aaa' 'https://sub.two/bbb' > "$OCVPN_STATE_DIR/dynamic_subs"
printf '%s\n' 'vless://11111111-1111-1111-1111-111111111111@h1.example:443?security=tls&sni=h1&type=tcp#a' > "$SUBS_FILE"
fetch_subs_url() {
    case "$1" in
        *sub.one*) printf '%s\n' 'vless://11111111-1111-1111-1111-111111111111@h1.example:443?security=tls&sni=h1&type=tcp#a' 'vless://22222222-2222-2222-2222-222222222222@h2.example:443?security=tls&sni=h2&type=tcp#b' ;;
        *sub.two*) printf '%s\n' 'vless://33333333-3333-3333-3333-333333333333@h3.example:443?security=tls&sni=h3&type=tcp#c' ;;
    esac
    return 0
}
merge_dynamic_subs
check "merge: дедуп+добавление" "3" "$(sort -u "$SUBS_FILE" | grep -cE "$SUPPORTED_RE")"

finish
