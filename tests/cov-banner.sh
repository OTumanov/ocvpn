#!/usr/bin/env bash
# Покрытие баннера подписки: subs_source_list и print_subs_banner.
. "$(dirname "$0")/lib.sh"

HOME_D="$WORK/banner-home"
mkdir -p "$HOME_D"
unset OCVPN_SUBS_URL OCVPN_SUBS_FILE
: > "$OCVPN_SYS_SUBS_FILE"

# --- OCVPN_SUBS_URL: ровно один адрес ---
out="$( OCVPN_SUBS_URL='https://one.example/sub' subs_source_list )"
check "subs_source_list: env URL" "https://one.example/sub" "$out"

# --- OCVPN_SUBS_FILE: путь к файлу ---
printf 'vless://u@h:443?type=tcp#X\n' > "$WORK/keys.txt"
out="$( OCVPN_SUBS_FILE="$WORK/keys.txt" subs_source_list )"
check "subs_source_list: файл ключей" "$WORK/keys.txt" "$out"

# --- пользовательский файл: несколько URL построчно ---
printf 'https://a.example/sub\n# comment\n\nhttps://b.example/sub\n' > "$HOME_D/.ocvpn-subs-url"
out="$( HOME="$HOME_D" subs_source_list )"
check "subs_source_list: два URL из home" \
    "https://a.example/sub
https://b.example/sub" "$out"

# --- файл только из комментариев -> публичный fallback ---
printf '# only comment\n' > "$HOME_D/.ocvpn-subs-url"
out="$( HOME="$HOME_D" subs_source_list )"
check "subs_source_list: комментарии -> fallback" \
    "$(printf '%s\n%s' "$SUBS_FALLBACK_URL" "$SUBS_EXTRA_URL")" "$out"

# --- системный файл, когда пользовательского нет ---
rm -f "$HOME_D/.ocvpn-subs-url"
printf 'https://sys.example/sub\n' > "$OCVPN_SYS_SUBS_FILE"
out="$( HOME="$HOME_D" subs_source_list )"
check "subs_source_list: системный файл" "https://sys.example/sub" "$out"

# --- баннер печатает адрес и метку ---
out="$( HOME="$HOME_D" print_subs_banner | sed "s/$(printf '\033')\\[[0-9;]*m//g" )"
check "banner: адрес в первой строке (токен скрыт)" "[+] Подписка: https://sys.example/<...>" "$out"

out="$( OCVPN_SUBS_FILE="$WORK/keys.txt" print_subs_banner )"
check_true "banner: файл ключей" grep -q 'Подписка: файл ключей' <<<"$out"

# --- -sub: короткий алиас --subs (URL и файл) ---
out="$( ( unset OCVPN_SUBS_FILE; parse_subs_flag -sub https://short.example/sub; printf '%s' "$OCVPN_SUBS_URL" ) )"
check "-sub: URL" "https://short.example/sub" "$out"
out="$( parse_subs_flag -sub "$WORK/keys.txt"; printf '%s' "$OCVPN_SUBS_FILE" )"
check "-sub: файл" "$WORK/keys.txt" "$out"
( parse_subs_flag -sub ) >/dev/null 2>&1
check "-sub без значения -> rc2" "2" "$?"

finish
