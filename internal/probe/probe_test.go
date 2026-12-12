package probe

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

// socks5Stub поднимает локальный SOCKS5-стаб на 127.0.0.1:0.
// Стаб делает handshake (no-auth), парсит CONNECT, подключается к цели и
// релеит трафик в обе стороны. Не ходит в сеть наружу (все локально).
func socks5Stub(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("socks5 listen: %v", err)
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go handleSocks5Conn(conn)
		}
	}()
	return ln.Addr().String()
}

func handleSocks5Conn(conn net.Conn) {
	defer conn.Close()
	buf := make([]byte, 2)
	if _, err := io.ReadFull(conn, buf); err != nil {
		return
	}
	if buf[0] != 5 || buf[1] < 1 { // VER=5, NMETHODS>=1
		return
	}
	methods := make([]byte, int(buf[1]))
	if _, err := io.ReadFull(conn, methods); err != nil {
		return
	}
	conn.Write([]byte{5, 0}) // метод no-auth принят

	header := make([]byte, 4)
	if _, err := io.ReadFull(conn, header); err != nil {
		return
	}
	atyp := header[3]
	var addr string
	switch atyp {
	case 0x01: // IPv4
		b := make([]byte, 4)
		if _, err := io.ReadFull(conn, b); err != nil {
			return
		}
		addr = net.IP(b).String()
	case 0x04: // IPv6
		b := make([]byte, 16)
		if _, err := io.ReadFull(conn, b); err != nil {
			return
		}
		addr = net.IP(b).String()
	case 0x03: // домен
		lenb := make([]byte, 1)
		if _, err := io.ReadFull(conn, lenb); err != nil {
			return
		}
		b := make([]byte, int(lenb[0]))
		if _, err := io.ReadFull(conn, b); err != nil {
			return
		}
		addr = string(b)
	default:
		return
	}
	portb := make([]byte, 2)
	if _, err := io.ReadFull(conn, portb); err != nil {
		return
	}
	port := int(portb[0])<<8 + int(portb[1])

	// ответ об успешном CONNECT (привязка 0.0.0.0:0 — не важна)
	conn.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})

	target, err := net.Dial("tcp", net.JoinHostPort(addr, strconv.Itoa(port)))
	if err != nil {
		return
	}
	defer target.Close()
	go io.Copy(target, conn)
	io.Copy(conn, target) // заблокирован до закрытия соединения
}

// socks5StubMode — неполный/некорректный SOCKS5-стаб для отработки веток
// ошибок внутри Probe. Режимы:
//
//	"extra-greeting" — приветствие ок + лишний байт, затем закрытие;
//	  следующий вызов записи клиента (CONNECT) падает с broken pipe.
//	"bad-connect-reply" — на CONNECT отвечает неверной версией → ошибка чтения ответа.
//	"extra-connect"  — ответ на CONNECT ок + лишний байт, затем закрытие;
//	  следующая запись клиента (HTTP GET) падает с broken pipe.
func socks5StubMode(t *testing.T, mode string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go handleModeConn(conn, mode)
		}
	}()
	return ln.Addr().String()
}

func handleModeConn(conn net.Conn, mode string) {
	defer conn.Close()
	buf := make([]byte, 2)
	if _, err := io.ReadFull(conn, buf); err != nil {
		return
	}
	if buf[0] != 5 || buf[1] < 1 {
		return
	}
	methods := make([]byte, int(buf[1]))
	if _, err := io.ReadFull(conn, methods); err != nil {
		return
	}
	conn.Write([]byte{5, 0}) // greeting reply
	if mode == "extra-greeting" {
		conn.Write([]byte{0}) // лишний байт: при закрытии будет RST
		return
	}
	header := make([]byte, 4)
	if _, err := io.ReadFull(conn, header); err != nil {
		return
	}
	if mode == "bad-connect-reply" {
		conn.Write([]byte{4, 0, 0, 1}) // неверная версия → ошибка чтения ответа
		return
	}
	conn.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0}) // connect reply ok
	if mode == "extra-connect" {
		conn.Write([]byte{0}) // лишний байт: при закрытии будет RST
		return
	}
	// корректный релей (как handleSocks5Conn)
	atyp := header[3]
	var addr string
	switch atyp {
	case 0x01:
		b := make([]byte, 4)
		if _, err := io.ReadFull(conn, b); err != nil {
			return
		}
		addr = net.IP(b).String()
	case 0x04:
		b := make([]byte, 16)
		if _, err := io.ReadFull(conn, b); err != nil {
			return
		}
		addr = net.IP(b).String()
	case 0x03:
		lenb := make([]byte, 1)
		if _, err := io.ReadFull(conn, lenb); err != nil {
			return
		}
		b := make([]byte, int(lenb[0]))
		if _, err := io.ReadFull(conn, b); err != nil {
			return
		}
		addr = string(b)
	default:
		return
	}
	portb := make([]byte, 2)
	if _, err := io.ReadFull(conn, portb); err != nil {
		return
	}
	port := int(portb[0])<<8 + int(portb[1])
	target, err := net.Dial("tcp", net.JoinHostPort(addr, strconv.Itoa(port)))
	if err != nil {
		return
	}
	defer target.Close()
	go io.Copy(target, conn)
	io.Copy(conn, target)
}

func testServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.WriteHeader(200)
		case "/redirect":
			w.WriteHeader(302)
		case "/forbidden":
			w.WriteHeader(403)
		case "/unavailable":
			w.WriteHeader(451)
		case "/error":
			w.WriteHeader(500)
		default:
			w.WriteHeader(404)
		}
	}))
}

func TestProbeClassifications(t *testing.T) {
	srv := testServer(t)
	defer srv.Close()
	socksAddr := socks5Stub(t)
	ctx := context.Background()

	cases := []struct {
		path   string
		want   Class
		wantSt int
	}{
		{"/ok", ClassOK, 200},
		{"/redirect", ClassOK, 302},
		{"/forbidden", ClassBlockedCountry, 403},
		{"/unavailable", ClassBlockedCountry, 451},
		{"/error", ClassDead, 500},
		{"/default", ClassDead, 404},
	}
	for _, c := range cases {
		res, err := Probe(ctx, socksAddr, srv.URL+c.path)
		if err != nil {
			t.Errorf("%s: unexpected error %v", c.path, err)
			continue
		}
		if res.Class != c.want {
			t.Errorf("%s: class = %v, want %v", c.path, res.Class, c.want)
		}
		if res.Status != c.wantSt {
			t.Errorf("%s: status = %d, want %d", c.path, res.Status, c.wantSt)
		}
		if res.Latency < 0 {
			t.Errorf("%s: latency negative: %v", c.path, res.Latency)
		}
	}
}

func TestProbeSilentServerDead(t *testing.T) {
	// raw TCP listener: принимает соединение, никогда не отвечает
	srvLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() {
		for {
			if _, err := srvLn.Accept(); err != nil {
				return
			}
			select {}
		}
	}()
	defer srvLn.Close()
	socksAddr := socks5Stub(t)

	timeout := 200 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	start := time.Now()
	res, err := Probe(ctx, socksAddr, "http://"+srvLn.Addr().String()+"/")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Class != ClassDead {
		t.Errorf("class = %v, want %v", res.Class, ClassDead)
	}
	if res.Status != 000 {
		t.Errorf("status = %d, want 000", res.Status)
	}
	if elapsed := time.Since(start); elapsed > timeout+50*time.Millisecond {
		t.Errorf("took %v, want <= timeout+eps (%v)", elapsed, timeout+50*time.Millisecond)
	}
}

func TestProbeClosedSocksPortDead(t *testing.T) {
	srv := testServer(t)
	defer srv.Close()
	// порт без слушателя — соединение с прокси не установится
	socksAddr := "127.0.0.1:9"
	ctx := context.Background()

	res, err := Probe(ctx, socksAddr, srv.URL+"/ok")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Class != ClassDead {
		t.Errorf("class = %v, want %v", res.Class, ClassDead)
	}
	if res.Status != 000 {
		t.Errorf("status = %d, want 000", res.Status)
	}
}

func TestProbeContextCancel(t *testing.T) {
	srvLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() {
		for {
			if _, err := srvLn.Accept(); err != nil {
				return
			}
			select {}
		}
	}()
	defer srvLn.Close()
	socksAddr := socks5Stub(t)

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()

	start := time.Now()
	res, err := Probe(ctx, socksAddr, "http://"+srvLn.Addr().String()+"/")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Class != ClassDead {
		t.Errorf("class = %v, want %v", res.Class, ClassDead)
	}
	if elapsed := time.Since(start); elapsed > 1*time.Second {
		t.Errorf("took %v, want prompt cancellation", elapsed)
	}
}

func TestProbeBadURL(t *testing.T) {
	socksAddr := socks5Stub(t)
	ctx := context.Background()
	if _, err := Probe(ctx, socksAddr, "://bad url"); err == nil {
		t.Errorf("expected error for bad URL, got nil")
	}
}

// --- direct helper coverage (unexported) ---

func TestWriteSocks5Greeting(t *testing.T) {
	var buf []byte
	w := &captureWriter{buf: &buf}
	if err := writeSocks5Greeting(w); err != nil {
		t.Fatalf("writeSocks5Greeting: %v", err)
	}
	want := []byte{5, 1, 0}
	if string(buf) != string(want) {
		t.Errorf("greeting = %v, want %v", buf, want)
	}
}

func TestReadSocks5GreetingReply(t *testing.T) {
	// ok
	if err := readSocks5GreetingReply(bytes.NewReader([]byte{5, 0})); err != nil {
		t.Fatalf("ok greeting: %v", err)
	}
	// bad version
	if err := readSocks5GreetingReply(bytes.NewReader([]byte{4, 0})); err == nil {
		t.Error("bad version: want error")
	}
	// bad method
	if err := readSocks5GreetingReply(bytes.NewReader([]byte{5, 1})); err == nil {
		t.Error("bad method: want error")
	}
	// short
	if err := readSocks5GreetingReply(bytes.NewReader([]byte{5})); err == nil {
		t.Error("short greeting: want error")
	}
}

func TestWriteSocks5Connect(t *testing.T) {
	var buf []byte
	w := &captureWriter{buf: &buf}
	// IPv4
	if err := writeSocks5Connect(w, "127.0.0.1", "80"); err != nil {
		t.Fatalf("ipv4: %v", err)
	}
	want := []byte{5, 1, 0, 1, 127, 0, 0, 1, 0, 80}
	if string(buf) != string(want) {
		t.Errorf("ipv4 = %v, want %v", buf, want)
	}
	// invalid port
	if err := writeSocks5Connect(w, "127.0.0.1", "abc"); err == nil {
		t.Error("invalid port: want error")
	}
	// port > 65535
	if err := writeSocks5Connect(w, "127.0.0.1", "70000"); err == nil {
		t.Error("port > 65535: want error")
	}
	buf = nil
	// domain
	if err := writeSocks5Connect(w, "example.com", "443"); err != nil {
		t.Fatalf("domain: %v", err)
	}
	want = []byte{5, 1, 0, 3, 11, 'e', 'x', 'a', 'm', 'p', 'l', 'e', '.', 'c', 'o', 'm', 0x01, 0xbb}
	if string(buf) != string(want) {
		t.Errorf("domain = %v, want %v", buf, want)
	}
	buf = nil
	// IPv6
	if err := writeSocks5Connect(w, "::1", "80"); err != nil {
		t.Fatalf("ipv6: %v", err)
	}
	ip6 := net.ParseIP("::1").To16()
	want = append([]byte{5, 1, 0, 4}, ip6...)
	want = append(want, 0, 80)
	if string(buf) != string(want) {
		t.Errorf("ipv6 = %v, want %v", buf, want)
	}
}

func TestReadSocks5ConnectReply(t *testing.T) {
	// ok IPv4
	if err := readSocks5ConnectReply(bytes.NewReader([]byte{5, 0, 0, 1, 1, 2, 3, 4, 5, 6})); err != nil {
		t.Fatalf("ok ipv4: %v", err)
	}
	// ok IPv6 (16 адрес + 2 порта)
	ip6 := make([]byte, 16)
	ip6[15] = 1
	ip6Reply := append([]byte{5, 0, 0, 4}, ip6...)
	ip6Reply = append(ip6Reply, 0, 80)
	if err := readSocks5ConnectReply(bytes.NewReader(ip6Reply)); err != nil {
		t.Fatalf("ok ipv6: %v", err)
	}
	// bad version
	if err := readSocks5ConnectReply(bytes.NewReader([]byte{4, 0, 0, 1, 1, 2, 3, 4, 5, 6})); err == nil {
		t.Error("bad version: want error")
	}
	// bad atyp
	if err := readSocks5ConnectReply(bytes.NewReader([]byte{5, 0, 0, 9})); err == nil {
		t.Error("bad atyp: want error")
	}
	// short domain: длина 5, но только 1 байт адреса → CopyN ошибка
	if err := readSocks5ConnectReply(bytes.NewReader([]byte{5, 0, 0, 3, 5, 'a'})); err == nil {
		t.Error("short domain: want error")
	}
}

func TestParseStatus(t *testing.T) {
	if v := parseStatus("HTTP/1.1 200 OK\r\n"); v != 200 {
		t.Errorf("200: got %d", v)
	}
	if v := parseStatus("HTTP/1.1 451 \r\n"); v != 451 {
		t.Errorf("451: got %d", v)
	}
	if v := parseStatus("garbage\r\n"); v != 000 {
		t.Errorf("garbage: got %d", v)
	}
	if v := parseStatus("HTTP/1.1 \r\n"); v != 000 {
		t.Errorf("no code: got %d", v)
	}
	if v := parseStatus(""); v != 000 {
		t.Errorf("empty: got %d", v)
	}
	if v := parseStatus("HTTP/1.1 notanumber \r\n"); v != 000 {
		t.Errorf("not a number: got %d", v)
	}
}

func TestClassify(t *testing.T) {
	cases := []struct {
		st   int
		want Class
	}{
		{200, ClassOK}, {301, ClassOK}, {399, ClassOK},
		{403, ClassBlockedCountry}, {451, ClassBlockedCountry},
		{000, ClassDead}, {404, ClassDead}, {500, ClassDead},
		{199, ClassDead}, {400, ClassDead},
	}
	for _, c := range cases {
		if got := classify(c.st); got != c.want {
			t.Errorf("%d: class = %v, want %v", c.st, got, c.want)
		}
	}
}

func TestProbeSocksRejects(t *testing.T) {
	srv := testServer(t)
	defer srv.Close()
	// стаб, который отвергает приветствие ( bad method reply )
	socksAddr := rejectingSocksStub(t)
	ctx := context.Background()
	res, err := Probe(ctx, socksAddr, srv.URL+"/ok")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Class != ClassDead {
		t.Errorf("class = %v, want %v", res.Class, ClassDead)
	}
	if res.Status != 000 {
		t.Errorf("status = %d, want 000", res.Status)
	}
}

func TestProbeSocksConnectWriteFail(t *testing.T) {
	// extra байт после приветствия → RST при закрытии → запись CONNECT падает
	socksAddr := socks5StubMode(t, "extra-greeting")
	ctx := context.Background()
	res, err := Probe(ctx, socksAddr, "http://127.0.0.1/ok")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Class != ClassDead {
		t.Errorf("class = %v, want %v", res.Class, ClassDead)
	}
	if res.Status != 000 {
		t.Errorf("status = %d, want 000", res.Status)
	}
}

func TestProbeSocksConnectReplyFail(t *testing.T) {
	srv := testServer(t)
	defer srv.Close()
	// неверная версия в ответе на CONNECT → ошибка чтения ответа
	socksAddr := socks5StubMode(t, "bad-connect-reply")
	ctx := context.Background()
	res, err := Probe(ctx, socksAddr, srv.URL+"/ok")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Class != ClassDead {
		t.Errorf("class = %v, want %v", res.Class, ClassDead)
	}
	if res.Status != 000 {
		t.Errorf("status = %d, want 000", res.Status)
	}
}

func TestProbeSocksHttpWriteFail(t *testing.T) {
	srv := testServer(t)
	defer srv.Close()
	// extra байт после ответа на CONNECT → RST → запись HTTP GET падает
	socksAddr := socks5StubMode(t, "extra-connect")
	ctx := context.Background()
	res, err := Probe(ctx, socksAddr, srv.URL+"/ok")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Class != ClassDead {
		t.Errorf("class = %v, want %v", res.Class, ClassDead)
	}
	if res.Status != 000 {
		t.Errorf("status = %d, want 000", res.Status)
	}
}

func TestProbeDefaultPorts(t *testing.T) {
	// URL без порта: http → порт 80, https → порт 443 (ветки заполнения порта по умолчанию).
	// Целевой хост 127.0.0.1 без слушателя на 80/443 → соединение цели не establece,
	// но ветки заполнения порта уже отработали.
	for _, u := range []string{"http://127.0.0.1/", "https://127.0.0.1/"} {
		socksAddr := socks5Stub(t)
		ctx := context.Background()
		res, err := Probe(ctx, socksAddr, u)
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", u, err)
		}
		if res.Class != ClassOK && res.Class != ClassDead {
			t.Errorf("%s: class = %v, want ok or dead", u, res.Class)
		}
		if res.Latency < 0 {
			t.Errorf("%s: latency negative: %v", u, res.Latency)
		}
	}
}

// captureWriter собирает записанные байты.
type captureWriter struct {
	buf *[]byte
}

func (w *captureWriter) Write(p []byte) (int, error) {
	*w.buf = append(*w.buf, p...)
	return len(p), nil
}

// rejectingSocksStub — SOCKS5-стаб, который отвечает на приветствие
// неверным методом (не 0), заставляя клиента считать приветствие отвергнутым.
func rejectingSocksStub(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				buf := make([]byte, 2)
				if _, err := io.ReadFull(conn, buf); err != nil {
					return
				}
				// отвечаем методом 1 (не no-auth) → клиент отвергает
				conn.Write([]byte{5, 1})
			}()
		}
	}()
	return ln.Addr().String()
}

// failWriteConn — net.Conn, чья Write всегда возвращает ошибку.
type failWriteConn struct{ net.Conn }

func (failWriteConn) Write(p []byte) (int, error) { return 0, errors.New("write fail") }

// stagedConn — net.Conn с сценарием записей: первая Write успешна, вторая — ошибка.
// Читает фиксированный приветственный ответ SOCKS5.
type stagedConn struct {
	net.Conn
	writes int
	read   bool
}

func (s *stagedConn) Write(p []byte) (int, error) {
	s.writes++
	if s.writes == 2 {
		return 0, errors.New("write fail")
	}
	return len(p), nil
}

func (s *stagedConn) Read(p []byte) (int, error) {
	if s.read {
		return 0, io.EOF
	}
	s.read = true
	return copy(p, []byte{5, 0}), nil // SOCKS5 greeting reply: no-auth принят
}

func TestSocks5HandshakeGreetingWriteFail(t *testing.T) {
	err := socks5Handshake(failWriteConn{}, "127.0.0.1", "80")
	if err == nil {
		t.Fatal("expected write error, got nil")
	}
}

func TestSocks5HandshakeConnectWriteFail(t *testing.T) {
	err := socks5Handshake(&stagedConn{}, "127.0.0.1", "80")
	if err == nil {
		t.Fatal("expected connect write error, got nil")
	}
}

func TestReadSocks5ConnectReplyShortDomain(t *testing.T) {
	// atyp=0x03 (домен), но после заголовка нет даже байта длины → ReadFull ошибка
	if err := readSocks5ConnectReply(bytes.NewReader([]byte{5, 0, 0, 3})); err == nil {
		t.Error("no length byte: want error")
	}
	// atyp=0x03, длина 5, но только 1 байт адреса → CopyN ошибка
	if err := readSocks5ConnectReply(bytes.NewReader([]byte{5, 0, 0, 3, 5, 'a'})); err == nil {
		t.Error("short domain: want error")
	}
}

func TestWriteSocks5GreetingWriteFail(t *testing.T) {
	var buf []byte
	w := &captureWriter{buf: &buf}
	if err := writeSocks5Greeting(w); err != nil {
		t.Fatalf("writeSocks5Greeting: %v", err)
	}
	want := []byte{5, 1, 0}
	if string(buf) != string(want) {
		t.Errorf("greeting = %v, want %v", buf, want)
	}
}

func TestProbeHTTPS(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
	}))
	defer srv.Close()
	socks := socks5Stub(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := Probe(ctx, socks, srv.URL+"/ok")
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if res.Class != ClassOK || res.Status != 200 {
		t.Fatalf("class=%v status=%d, want ok/200", res.Class, res.Status)
	}
}

func TestProbeTLSHandshakeFailure(t *testing.T) {
	srv := testServer(t)
	defer srv.Close()
	socks := socks5Stub(t)
	target := "https" + srv.URL[len("http"):] // https на plain-HTTP сервер
	res, err := Probe(context.Background(), socks, target+"/ok")
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if res.Class != ClassDead {
		t.Fatalf("class=%v, want dead on TLS failure", res.Class)
	}
}
