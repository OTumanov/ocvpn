#!/usr/bin/env bash
# Добивка покрытия: ветки, которые не трогались другими cov-* (домашний каталог,
# передача владельца state-каталога, чтение env-файла).
. "$(dirname "$0")/lib.sh"

# _default_home: Linux и Darwin
check "_default_home Linux" "/root" "$( _default_home )"
check "_default_home Darwin" "/var/root" "$( uname() { echo Darwin; }; _default_home )"

# _chown_to_user: под root с существующим путём и Linux-веткой stat
mkdir -p "$WORK/chown"
printf 'x\n' > "$WORK/chown/file"
out="$( (
    chown() { printf 'chown %s\n' "$*"; }
    OCVPN_USER_HOME="$WORK/home"
    _chown_to_user "$WORK/chown"
    printf 'RC=%s\n' "$?"
) )"
check_true "_chown_to_user: chown -R вызван" grep -q '^chown -R ' <<<"$out"
check_true "_chown_to_user: rc=0" grep -q '^RC=0$' <<<"$out"

# _ocvpn_env_get: значение и отсутствующий файл
printf 'A=1\nB=two words\n' > "$WORK/env"
check "_ocvpn_env_get: значение" "two words" "$(_ocvpn_env_get B "$WORK/env")"
check "_ocvpn_env_get: нет файла rc=1" "1" "$(_ocvpn_env_get A "$WORK/nope"; echo $?)"

finish
