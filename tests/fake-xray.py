#!/usr/bin/env python3
"""fake-xray — SOCKS5-прокси-заглушка для E2E-тестов ocvpn-probe.
Принимает либо порт (число), либо путь к JSON-конфигу xray (из которого
извлекается порт SOCKS-инбаунда). Слушает на 127.0.0.1:<port>, релеит
трафик на HTTP-стаб.
"""
import json
import socket
import sys
import threading

def load_port():
    arg = sys.argv[1] if len(sys.argv) > 1 else "10808"
    try:
        return int(arg)
    except ValueError:
        # Аргумент — путь к JSON-конфигу, извлекаем порт SOCKS-инбаунда
        try:
            with open(arg) as f:
                cfg = json.load(f)
            for ib in cfg.get("inbounds", []):
                if ib.get("protocol") == "socks":
                    return int(ib["port"])
        except Exception:
            pass
        return 10808

SOCKS_PORT = load_port()

# Мёртвые кандидаты: порт из outbound[0] в этом наборе => fake-xray «не стартует».
DEAD_PORTS = {19998, 19999}
try:
    _cfg = json.load(open(sys.argv[1])) if len(sys.argv) > 1 and not sys.argv[1].isdigit() else {}
    _ports = set()
    for _ob in _cfg.get("outbounds", []):
        _s = _ob.get("settings", {})
        if isinstance(_s.get("port"), int):
            _ports.add(_s["port"])
        for _k in ("vnext", "servers"):
            for _e in _s.get(_k, []) or []:
                if isinstance(_e.get("port"), int):
                    _ports.add(_e["port"])
    if _ports & DEAD_PORTS:
        sys.exit(1)
except SystemExit:
    raise
except Exception:
    pass


def handle_client(client_sock):
    try:
        data = client_sock.recv(256)
        if len(data) < 3 or data[0] != 0x05:
            client_sock.close(); return
        nmethods = data[1]
        if len(data) < 2 + nmethods:
            client_sock.close(); return
        client_sock.sendall(b"\x05\x00")  # no-auth

        data = client_sock.recv(256)
        if len(data) < 7 or data[0] != 0x05 or data[1] != 0x01:
            client_sock.close(); return
        atyp = data[3]
        if atyp == 0x01:
            addr = socket.inet_ntoa(data[4:8]); port = int.from_bytes(data[8:10], 'big')
        elif atyp == 0x03:
            dl = data[4]; addr = data[5:5+dl].decode(); port = int.from_bytes(data[5+dl:5+dl+2], 'big')
        elif atyp == 0x04:
            addr = socket.inet_ntop(socket.AF_INET6, data[4:20]); port = int.from_bytes(data[20:22], 'big')
        else:
            client_sock.close(); return

        client_sock.sendall(b"\x05\x00\x00\x01\x00\x00\x00\x00\x00\x00")

        try:
            remote = socket.create_connection((addr, port), timeout=5)
        except Exception:
            client_sock.close(); return

        def pipe(src, dst):
            try:
                while True:
                    chunk = src.recv(65536)
                    if not chunk: break
                    dst.sendall(chunk)
            except Exception: pass
            finally:
                try: src.close()
                except: pass
                try: dst.close()
                except: pass

        t1 = threading.Thread(target=pipe, args=(client_sock, remote), daemon=True)
        t2 = threading.Thread(target=pipe, args=(remote, client_sock), daemon=True)
        t1.start(); t2.start(); t1.join(); t2.join()
    except Exception:
        try: client_sock.close()
        except: pass


def main():
    srv = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    try:
        srv.bind(("127.0.0.1", SOCKS_PORT))
    except OSError:
        # Another fake-xray is already listening on this port
        sys.exit(0)
    srv.listen(16)
    print(f"fake-xray: listening on 127.0.0.1:{SOCKS_PORT}", flush=True)
    try:
        while True:
            conn, _ = srv.accept()
            threading.Thread(target=handle_client, args=(conn,), daemon=True).start()
    except KeyboardInterrupt:
        pass
    finally:
        srv.close()


if __name__ == "__main__":
    main()