#!/usr/bin/env bash
# TDD: сетевые/служебные юниты — fetch_subs_url, self_update_check.
. "$(dirname "$0")/lib.sh"

d="$(mktemp -d "$WORK/net.XXXXXX")"
TMPDIR="$d"; mkdir -p "$TMPDIR"
SOCKS_PORT=24080; HTTP_PORT=24081
CURL_BODY=""
curl() {
    local out="" proxy=0
    while [[ $# -gt 0 ]]; do
        [[ "$1" == "-o" ]] && out="$2"
        [[ "$1" == "--proxy" ]] && proxy=1
        shift
    done
    if [[ "${CURL_FAIL_DIRECT:-0}" == "1" && $proxy -eq 0 ]]; then return 1; fi
    [[ -n "$out" ]] && printf '%s' "$CURL_BODY" > "$out"
    return 0
}

CURL_BODY='vless://uuid@h1.example:443?security=tls&sni=h1&type=tcp#a'
out="$(fetch_subs_url 'https://sub.one/x')"
check "fetch_subs_url: plain" "1" "$(printf '%s\n' "$out" | grep -cE "$SUPPORTED_RE")"

CURL_BODY="$(printf '%s' 'vless://uuid@h2.example:443?security=tls&sni=h2&type=tcp#b' | base64 -w0)"
out="$(fetch_subs_url 'https://sub.two/y')"
check "fetch_subs_url: base64" "1" "$(printf '%s\n' "$out" | grep -cE "$SUPPORTED_RE")"

gh_latest_version_cached() { echo "1.6.0"; }
self_update_check; check "self_update: up-to-date -> 1" "1" "$?"

gh_latest_version_cached() { echo "9.9.9"; }
do_update() { return 0; }
self_update_check; check "self_update: newer -> 0" "0" "$?"

OCVPN_NO_UPDATE_CHECK=1 self_update_check; check "self_update: disabled -> 1" "1" "$?"

# fetch_subs_url: proxy-фолбэк
CURL_FAIL_DIRECT=1
CURL_BODY='vless://uuid@h3.example:443?security=tls&sni=h3&type=tcp#c'
out="$(fetch_subs_url 'https://sub.three/z')"
check "fetch_subs_url: proxy fallback" "1" "$(printf '%s\n' "$out" | grep -cE "$SUPPORTED_RE")"
CURL_FAIL_DIRECT=0

# tg_fetch_pinned: direct и proxy
OCVPN_TELEGRAM_BOT_TOKEN=tok; OCVPN_TELEGRAM_CHANNEL=chan
CURL_BODY='{"ok":true}'
tg_fetch_pinned; check "tg_fetch: direct -> 0" "0" "$?"
CURL_FAIL_DIRECT=1
tg_fetch_pinned; check "tg_fetch: proxy -> 0" "0" "$?"
CURL_FAIL_DIRECT=0

finish
