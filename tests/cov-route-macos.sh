#!/usr/bin/env bash
# Покрытийные тесты ocvpn: маршрутизация macOS без pf.
#   hosts_setup loopback, setup_routes_darwin (hosts, миграция с pf),
#   tunnel_healthy, _macos_check_port443.
. "$(dirname "$0")/lib.sh"

OCVPN_OS="Darwin"

# ===========================================================================
echo "=== [1] hosts_setup loopback: каждый домен → 127.0.0.1 ==="
expanded_domains() { printf 'a.example\nb.example\n'; }
: > "$HOSTS_FILE"
hosts_setup loopback >/dev/null 2>&1
check "записей столько же, сколько доменов" "2" "$(grep -c "$HOSTS_MARK" "$HOSTS_FILE")"
check "a.example → 127.0.0.1" 1 "$(grep -c '^127\.0\.0\.1 *a\.example # opencode-vpn$' "$HOSTS_FILE")"
check "b.example → 127.0.0.1" 1 "$(grep -c '^127\.0\.0\.1 *b\.example # opencode-vpn$' "$HOSTS_FILE")"
check "никаких чужих IP" "0" "$(grep -v '^127\.0\.0\.1' "$HOSTS_FILE" | grep -c "$HOSTS_MARK" || true)"

echo "=== [2] hosts_setup loopback не трогает чужие строки ==="
printf '10.0.0.1 my.db.local\n' > "$HOSTS_FILE"
hosts_setup loopback >/dev/null 2>&1
check "чужая строка на месте" 1 "$(grep -c 'my\.db\.local' "$HOSTS_FILE")"

echo "=== [3] resolve-режим не сломан (Linux) ==="
resolve_ipv4() { case "$1" in a.example) echo 5.5.5.5;; esac; }
: > "$HOSTS_FILE"
hosts_setup >/dev/null 2>&1
check "resolve: 5.5.5.5 для a.example" 1 "$(grep -c '^5\.5\.5\.5 *a\.example' "$HOSTS_FILE")"

echo "=== [4] tunnel_healthy ==="
check "204 → здоров" "0" "$( ( curl() { printf '204'; }; tunnel_healthy ); echo $? )"
check "000 → мёртв" "1" "$( ( curl() { return 1; }; tunnel_healthy ); echo $? )"
check "200 → мёртв (ждём именно 204)" "1" "$( ( curl() { printf '200'; }; tunnel_healthy ); echo $? )"

echo "=== [5] setup_routes_darwin: только hosts, pf не трогаем ==="
PF_CALLS="$WORK/pfcalls"; : > "$PF_CALLS"
pfctl() { printf 'pfctl %s\n' "$*" >> "$PF_CALLS"; return 0; }
SAVE_HOSTS_CLEANUP="$(declare -f hosts_cleanup)"
hosts_cleanup() { printf 'hosts_cleanup\n' >> "$PF_CALLS"; }
expanded_domains() { printf 'x.example\ny.example\n'; }
: > "$HOSTS_FILE"; : > "$PF_CONF"
( setup_routes_darwin >/dev/null 2>&1 ); rc=$?
check "rc" "0" "$rc"
check "два пина на 127.0.0.1" "2" "$(grep -c '^127\.0\.0\.1 .*opencode-vpn$' "$HOSTS_FILE")"
check "pfctl не вызывался" "0" "$(grep -c '^pfctl' "$PF_CALLS")"

echo "=== [6] setup_routes_darwin: миграция со старых pf-правил ==="
printf 'rdr-anchor "com.otumanov.ocvpn" # ocvpn anchor\n' > "$PF_CONF"
: > "$PF_CALLS"
( setup_routes_darwin >/dev/null 2>&1 ) >/dev/null
check "старые refs сняты" "0" "$(grep -c -- "$PF_MARK" "$PF_CONF" || true)"
check_true "pf перезагружен" grep -q -- "-f $PF_CONF" "$PF_CALLS"

echo "=== [7] setup_routes_darwin: нет доменов → rc 1 ==="
( expanded_domains() { :; }; setup_routes_darwin >/dev/null 2>&1 ); rc=$?
check "rc 1" "1" "$rc"

echo "=== [8] _macos_check_port443 ==="
lsof() { printf '4242\n'; }
ps() { printf '/usr/sbin/httpd -D FOREGROUND\n'; }
check "чужой слушатель → 1" "1" "$( (_macos_check_port443); echo $? )"
ps() { printf '/Users/x/bin/xray run -c /tmp/opencode-vpn/a/config.json\n'; }
check "наш xray → 0" "0" "$( (_macos_check_port443); echo $? )"
lsof() { return 1; }
check "порт свободен → 0" "0" "$( (_macos_check_port443); echo $? )"

echo "=== [9] cleanup_routes_darwin снимает hosts и pf-refs ==="
eval "$SAVE_HOSTS_CLEANUP"
: > "$HOSTS_FILE"; printf '127.0.0.1 x.example # opencode-vpn\n' >> "$HOSTS_FILE"
printf 'anchor "com.otumanov.ocvpn" # ocvpn anchor\n' > "$PF_CONF"
: > "$PF_CALLS"
( cleanup_routes_darwin >/dev/null 2>&1 ); rc=$?
check "rc" "0" "$rc"
check "hosts очищены" "0" "$(grep -c "$HOSTS_MARK" "$HOSTS_FILE" || true)"
check "pf refs сняты" "0" "$(grep -c -- "$PF_MARK" "$PF_CONF" || true)"

echo "=== [10] supervise: health-check ротирует мёртвый туннель ==="
out="$( (
  /bin/sleep 20 </dev/null >/dev/null 2>&1 & XRAY_PID=$!
  HEALTH_INTERVAL=1; HEALTH_FAILS=1; ROTATE_COOLDOWN=0
  tunnel_healthy() { return 1; }
  rotate_now() { echo ROTATED; exit 0; }
  supervise
) 2>&1 )"; rc=$?
check "supervise: ротация rc" "0" "$rc"
check_true "supervise: сообщение о мёртвом туннеле" grep -q "туннель не отвечает" <<<"$out"
check_true "supervise: ротация вызвана" grep -q ROTATED <<<"$out"
check_true "supervise: причина записана" grep -q "tunnel dead" "$REASON_FILE"

echo "=== [11] supervise: cooldown блокирует частую ротацию ==="
echo "$(date +%s)" > "$LAST_ROTATE_FILE"
out="$( (
  /bin/sleep 20 </dev/null >/dev/null 2>&1 & XRAY_PID=$!
  HEALTH_INTERVAL=1; HEALTH_FAILS=1; ROTATE_COOLDOWN=600
  tunnel_healthy() { return 1; }
  rotate_now() { echo ROTATED; exit 0; }
  supervise
) 2>&1 )"
check_true "supervise: cooldown" grep -q "ротация в cooldown" <<<"$out"
check "supervise: без ротации" "0" "$(grep -c ROTATED <<<"$out" || true)"
rm -f "$LAST_ROTATE_FILE"

echo "=== [12] supervise: живой туннель не ротирует ==="
out="$( (
  /bin/sleep 20 </dev/null >/dev/null 2>&1 & XRAY_PID=$!
  HEALTH_INTERVAL=1; HEALTH_FAILS=1
  tunnel_healthy() { return 0; }
  rotate_now() { echo ROTATED; exit 0; }
  ( sleep 4; kill "$XRAY_PID" ) </dev/null >/dev/null 2>&1 &
  supervise
) 2>&1 )"; rc=$?
check "supervise: без ротации при живом туннеле" "0" "$(grep -c ROTATED <<<"$out" || true)"
check "supervise: смерть xray → выход rc" "1" "$rc"
check_true "supervise: сообщение о смерти xray" grep -q "завершился" <<<"$out"

echo "=== [13] _active_get: UTF-8-метка под ru_RU (регресс: cut падал) ==="
printf 'ACTIVE_LABEL=%s\nACTIVE_HOST=h.example\n' "🇮🇹 IT | 1.2.3.4 | SS" > "$ACTIVE_FILE"
check "метка с эмодзи читается целиком" "🇮🇹 IT | 1.2.3.4 | SS" "$(_active_get ACTIVE_LABEL)"
check "хост читается" "h.example" "$(_active_get ACTIVE_HOST)"
check "нет значения -> пусто" "" "$(_active_get NOPE)"
rm -f "$ACTIVE_FILE"

echo "=== [14] activate_current пишет метку без %q ==="
( ACTIVE_LABEL='🇮🇹 IT | x'; ACTIVE_HOST=h.example; ACTIVE_PORT=443; ACTIVE_EXIT_IP=1.2.3.4
  XRAY_PID=1; ROUTES_APPLIED=0; setup_routes() { :; }; reset_opencode_conns() { :; }
  _spawn() { :; }; activate_current >/dev/null 2>&1 )
check "в active.env нет %q-эскейпа" "0" "$(grep -c "ACTIVE_LABEL=\$'" "$ACTIVE_FILE" || true)"
check "метка в active.env как есть" 1 "$(grep -c 'ACTIVE_LABEL=🇮🇹 IT | x' "$ACTIVE_FILE")"
rm -f "$ACTIVE_FILE"

finish
