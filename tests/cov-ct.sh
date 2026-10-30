#!/usr/bin/env bash
# Покрытийные тесты ocvpn: wildcard-домены "*.домен" и поддомены из CT-логов.
#   expand_domain_entry, expanded_domains, ct_subdomains, resolve_domains,
#   hosts_setup, add_host (валидация "*.домен").
#
# Безопасность: сеть не трогаем — curl подменён, /etc/hosts подменён lib.sh
# на $WORK/hosts, dscacheutil/getent подменены заглушкой resolve_ipv4.
. "$(dirname "$0")/lib.sh"

# --- CT-источник: отдаём hackertarget-подобный CSV, crt.sh (JSON) пуст ---
_ct_stub_out='api.example.com,10.0.0.1
app.example.com,10.0.0.2
APP.example.com,10.0.0.2
deep.sub.example.com,10.0.0.3
'
_ct_stub_on() {
    curl() {
        case "$*" in
            *hackertarget*) printf '%s' "$_ct_stub_out" ;;
            *) return 1 ;;
        esac
    }
}
_ct_stub_off() { curl() { return 1; }; }

# ===========================================================================
echo "=== [1] expand_domain_entry: обычный домен не раскрывается ==="
_ct_stub_on
check "обычный домен" "plain.org" "$(expand_domain_entry 'plain.org')"

echo "=== [2] expand_domain_entry: *.домен = apex + поддомены из CT ==="
got="$(expand_domain_entry '*.example.com' | sort | tr '\n' ',')"
check "apex + поддомены из CT" "api.example.com,app.example.com,deep.sub.example.com,example.com," "$got"

echo "=== [3] expanded_domains: дубли (apex/явный поддомен) схлопываются ==="
OPENCODE_DOMAINS=("*.example.com" "example.com" "api.example.com")
got="$(expanded_domains | sort | tr '\n' ',')"
check "dedup списка" "api.example.com,app.example.com,deep.sub.example.com,example.com," "$got"

echo "=== [4] ct_subdomains: кэш переживает недоступность сети ==="
_ct_stub_off
got="$(ct_subdomains 'example.com' | sort | tr '\n' ',')"
check "второй вызов из кэша без сети" "api.example.com,app.example.com,deep.sub.example.com," "$got"

echo "=== [5] ct_subdomains: битый ответ источника не кэшируется ==="
curl() { printf 'error check your search parameter\n'; }
check "мусор от API игнорируется" "" "$(ct_subdomains 'nope.example')"

echo "=== [6] resolve_domains: IP поддоменов из CT попадают в таблицу, без дублей ==="
resolve_ipv4() {
    case "$1" in
        example.com) echo 1.1.1.1 ;;
        api.example.com) echo 10.0.0.1 ;;
        app.example.com) echo 10.0.0.2 ;;
        deep.sub.example.com) echo 10.0.0.3 ;;
        plain.org) echo 7.7.7.7 ;;
    esac
}
OPENCODE_DOMAINS=("*.example.com" "plain.org" "api.example.com")
got="$(resolve_domains | sort -n | tr '\n' ',')"
check "IP apex+CT+явные" "1.1.1.1,7.7.7.7,10.0.0.1,10.0.0.2,10.0.0.3," "$got"

echo "=== [7] hosts_setup: пины /etc/hosts тоже получают поддомены из CT ==="
hosts_setup >/dev/null 2>&1
check "в /etc/hosts есть apex" 1 "$(grep -c '^1\.1\.1\.1 .*example\.com # opencode-vpn' "$HOSTS_FILE")"
check "в /etc/hosts есть поддомен из CT" 1 "$(grep -c '^10\.0\.0\.3 .*deep\.sub\.example\.com # opencode-vpn' "$HOSTS_FILE")"
check "в /etc/hosts есть обычный домен" 1 "$(grep -c '^7\.7\.7\.7 .*plain\.org # opencode-vpn' "$HOSTS_FILE")"

echo "=== [8] add_host: wildcard-запись валидна и сохраняется как есть ==="
: > "$USER_HOSTS_FILE"
apply_hosts_live() { :; }
add_host '*.nvidia.com' >/dev/null 2>&1
check "wildcard добавлен" 0 $?
check "wildcard в файле хостов" "*.nvidia.com" "$(cat "$USER_HOSTS_FILE")"
check "wildcard в OPENCODE_DOMAINS" 1 "$(printf '%s\n' "${OPENCODE_DOMAINS[@]}" | grep -cx '\*.nvidia.com')"

echo "=== [9] add_host: мусор по-прежнему отвергается ==="
: > "$USER_HOSTS_FILE"
add_host 'bad_domain' >/dev/null 2>&1
check "bad_domain rc" 2 $?
add_host '*.' >/dev/null 2>&1
check "голый '*.' rc" 2 $?
check "файл хостов не изменён" "" "$(cat "$USER_HOSTS_FILE")"

echo "=== [10] wildcard из пользовательского файла хостов тоже раскрывается ==="
printf '*.example.com\n' > "$WORK/user-hosts"
OPENCODE_DOMAINS=()
while IFS= read -r _uh || [[ -n "$_uh" ]]; do
    _uh="${_uh%%#*}"; _uh="${_uh//[[:space:]]/}"
    [[ -z "$_uh" ]] && continue
    OPENCODE_DOMAINS+=("$_uh")
done < "$WORK/user-hosts"
got="$(expanded_domains | sort | tr '\n' ',')"
check "раскрытие из user-файла" "api.example.com,app.example.com,deep.sub.example.com,example.com," "$got"

finish
