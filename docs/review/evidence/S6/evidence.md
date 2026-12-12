# S6 evidence: закрытие выживших мутантов

Дата: 2026-12-12. Рабочая директория: /home/it-2/ocvpn-probe (не git-коммитилось).
Сервис/iptables/xray не трогались.

## 1) internal/quarantine — мутант `102 == -> !=`

Изменение: добавлен кейс `непустой exitIP без совпадения` в `TestIsBlocked`
(`internal/quarantine/quarantine_test.go`): host/port не совпадают, exitIP
непустой и не равен ни одной записи -> ожидание `false`.

RED (мутант применён к копии в /tmp, оригинал не менялся):
- мутант: `if exitIP != "" && e.ExitIP != exitIP {` (== -> !=)
- команда: `go test ./internal/quarantine/ -run TestIsBlocked -v` (в /tmp копии)
- результат: FAIL `IsBlocked("nope.com",9999,"9.9.9.9")=true, want false`

GREEN (оригинал):
- команда: `go test ./internal/quarantine/ -run TestIsBlocked -v`
- результат: PASS (6/6 подкейсов, включая `непустой exit_ip_без_совпадения`)

## 2) cmd/ocvpn-probe — мутант `Port<=0 -> <0`

Изменение: добавлен тест `TestFilterUsableOutboundsDropsPortZero`
(`cmd/ocvpn-probe/main_test.go`) — outbound с `port=0` должен быть отброшен.

RED (мутант в копии /tmp, оригинал не менялся):
- мутант: `doc.Settings.Port < 0` (<= -> <)
- команда: `go test ./cmd/ocvpn-probe/ -run TestFilterUsableOutboundsDropsPortZero -v`
- результат: FAIL `port=0 must be dropped, kept 1`

GREEN (оригинал):
- команда: `go test ./cmd/ocvpn-probe/ -run TestFilterUsableOutboundsDropsPortZero -v`
- результат: PASS

## 3) internal/xray — мёртвое поле `waited`

До: `grep -n waited internal/xray/manager.go` -> 4 совпадения (1 объявление +
3 присваивания), чтений 0. Мутант `172 true->false` (survived) — эквивалентный,
т.к. поле write-only.

Изменение: удалено поле `waited` из struct Process и 3 его присваивания (Stop,
Wait, stop). Поведение не меняется.

После:
- `grep -rn "waited" internal/xray/` -> пусто
- `go test ./internal/xray/ -count=1` -> ok (1.714s)

## 4) ocvpn.sh hosts_setup — дедуп дублей доменов/IP

Изменение: в `tests/cov-subs-routes.sh` (секция [5]) добавлены 2 проверки:
- `hosts_setup дедуп дубль-IP`: resolve_ipv4 возвращает тот же IP дважды -> в hosts 1 строка.
- `hosts_setup дедуп дубль-домен`: expanded_domains возвращает домен дважды -> в hosts 1 строка.
Прод-код `ocvpn.sh` не менялся.

RED (мутант в копии /tmp/ocvpn-mut-s6c/ocvpn.sh, OCVPN_SCRIPT указывает на копию):
- мутант: `awk '!seen[$0]++'` -> `awk '1'` в hosts_setup
- команда: `OCVPN_SCRIPT=/tmp/opencode/ocvpn-mut-s6c/ocvpn.sh bash tests/cov-subs-routes.sh`
- результат: FAIL=2 (`hosts_setup дедуп дубль-IP` want=1 got=2, `hosts_setup дедуп дубль-домен` want=1 got=2), PASS=125

GREEN (оригинал):
- команда: `OCVPN_SCRIPT=$PWD/ocvpn.sh bash tests/cov-subs-routes.sh`
- результат: Итог: PASS=127 FAIL=0
