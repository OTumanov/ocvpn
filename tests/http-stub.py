#!/usr/bin/env python3
"""http-stub — HTTP-сервер на 127.0.0.1:<port> для e2e ocvpn-probe.

Маршруты:
  /ok      -> 200
  /blocked -> 451
  /silent  -> принимает соединение и не отвечает
  /close   -> закрывает соединение
  прочее   -> 200 (совместимость с PROBE_URL без пути)
"""
import sys
import time
from http.server import HTTPServer, BaseHTTPRequestHandler


class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path == "/blocked":
            self.send_response(451)
            self.end_headers()
        elif self.path == "/silent":
            time.sleep(30)
        elif self.path == "/close":
            self.close_connection = True
            return
        else:
            self.send_response(200)
            self.end_headers()
            self.wfile.write(b"OK")

    def log_message(self, format, *args):
        pass


def main():
    port = int(sys.argv[1]) if len(sys.argv) > 1 else 18080
    server = HTTPServer(("127.0.0.1", port), Handler)
    print(f"http-stub: listening on 127.0.0.1:{port}", flush=True)
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        pass
    finally:
        server.server_close()


if __name__ == "__main__":
    main()
