#!/bin/bash
# fake-xray — stub xray для тестов internal/xray.
# Читает listen-порт из JSON-конфига (поле "port"), слушает
# 127.0.0.1:<port> и остаётся живым как лидер группы процессов,
# чтобы kill(-pgid) убил всю группу (в т.ч. форкнутого ребёнка).
# Переменные окружения:
#   FAKE_XRAY_DELAY    задержка перед прослушиванием (сек., дробная)
#   FAKE_XRAY_IGNORE_TERM=1  лидер не выходит по SIGTERM (для теста SIGKILL)
#   FAKE_XRAY_EXIT     выход через указанное время (сек.) — для теста Wait()
set -u

# Лидер группы: при FAKE_XRAY_IGNORE_TERM игнорируем SIGTERM, чтобы Stop()
# не успел дождаться выхода и эскалировал до SIGKILL (проверка таймаута).
# По умолчанию bash завершается по SIGTERM — проверяется «чистый» путь остановки.
if [ "${FAKE_XRAY_IGNORE_TERM:-}" = "1" ]; then
    trap '' TERM INT
fi

config=""
prev=""
for arg in "$@"; do
    case "$prev" in
        -c) config="$arg"; prev="" ;;
        -*) prev="$arg" ;;
        *)  prev="$arg" ;;
    esac
done

if [ -z "$config" ]; then
    echo "fake-xray: no -c config" >&2
    exit 2
fi

delay="${FAKE_XRAY_DELAY:-0}"
if [ "$delay" != "0" ]; then
    sleep "$delay"
fi

port=$(python3 - "$config" <<'EOF'
import json, sys
try:
    cfg = json.load(open(sys.argv[1]))
    for ib in cfg.get("inbounds", []):
        if ib.get("protocol") == "socks":
            print(ib["port"])
            break
    else:
        print(0)
except Exception:
    print(0)
EOF
)

if [ "$port" = "0" ] || [ -z "$port" ]; then
    echo "fake-xray: no port in config $config" >&2
    exit 2
fi

# Ребёнок-сервис (внук относительно теста, ребёнок fake-xray): слушает порт.
python3 - "$port" <<'PYEOF' &
import socket, sys
port = int(sys.argv[1])
s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
s.bind(("127.0.0.1", port))
s.listen(8)
while True:
    try:
        conn, _ = s.accept()
        conn.close()
    except OSError:
        break
PYEOF

# Лидер группы: остаёмся живыми до сигнала убивания.
# При FAKE_XRAY_EXIT выходим через указанное время (сек.) — для теста Wait()
# без предварительного Stop().
if [ -n "${FAKE_XRAY_EXIT:-}" ]; then
    sleep "$FAKE_XRAY_EXIT"
    exit 0
fi
while true; do sleep 3600; done
