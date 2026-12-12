// Package probe проверяет целевой хост через SOCKS5-прокси и классифицирует
// результат: ok (2xx/3xx), blocked_country (403/451), dead (000/timeout/прочее).
// SOCKS5 (no-auth) реализован самостоятельно, без внешних зависимостей.
package probe

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// Class — классификация результата пробы.
type Class string

const (
	ClassOK             Class = "ok"
	ClassBlockedCountry Class = "blocked_country"
	ClassDead           Class = "dead"
)

// Result — результат пробы одного целевого хоста.
type Result struct {
	Status  int   // HTTP код (000 = нет ответа)
	Class   Class // классификация
	Latency time.Duration
}

// socksVersion — версия протокола SOCKS5.
const socksVersion = 5

// maxBodyBytes — предел тела ответа (api.ipify.org / ipinfo.io отвечают < 4 КиБ).
const maxBodyBytes = 1 << 20

// openTunnel открывает TCP-соединение к SOCKS5-прокси, выполняет приветствие
// и CONNECT к host:port; для https оборачивает туннель в TLS.
// Deadline контекста (если есть) применяется к соединению сразу — он ограничивает
// handshake, запись и чтение. Возвращает готовую к работе rw и cleanup-функцию,
// закрывающую соединение и фоновое ожидание отмены контекста.
// Любая ошибка возвращается вызывающему (fail-open решает он).
func openTunnel(ctx context.Context, socksAddr, host, port string, https bool) (io.ReadWriter, func(), error) {
	// connect: общий контекст ограничивает установку TCP-соединения с прокси
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", socksAddr)
	if err != nil {
		return nil, nil, err
	}
	// При отмене контекста закрываем соединение, чтобы блокирующие чтения
	// вернулись с ошибкой.
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			conn.Close()
		case <-done:
			return
		}
	}()
	cleanup := func() {
		close(done)
		conn.Close()
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}

	// SOCKS5 приветствие + CONNECT к цели через прокси.
	if err := socks5Handshake(conn, host, port); err != nil {
		cleanup()
		return nil, nil, err
	}

	// HTTPS: оборачиваем туннель в TLS (иначе plain GET к :443 даёт ошибку).
	if !https {
		return conn, cleanup, nil
	}
	tlsConn := tls.Client(conn, &tls.Config{ServerName: host, InsecureSkipVerify: true})
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		cleanup()
		return nil, nil, err
	}
	return tlsConn, cleanup, nil
}

// socksGet выполняет HTTP GET через SOCKS5-туннель (no-auth) с общим
// контекстом на connect+read и возвращает статус и тело ответа.
// Любые сетевые/протокольные ошибки возвращаются вызывающему (fail-open
// решает он). Для https туннель оборачивается в TLS.
func socksGet(ctx context.Context, socksAddr string, u *url.URL) (int, []byte, error) {
	host := u.Hostname()
	port := u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	rw, cleanup, err := openTunnel(ctx, socksAddr, host, port, u.Scheme == "https")
	if err != nil {
		return 0, nil, err
	}
	defer cleanup()

	// HTTP GET через установленный SOCKS5-туннель. Ошибку записи
	// не проверяем: по TCP она всплывёт при последующем чтении ответа
	// (ECONNRESET/EOF), которое обрабатывается ниже.
	targetAddr := net.JoinHostPort(host, port)
	request := "GET " + u.RequestURI() + " HTTP/1.1\r\nHost: " + targetAddr +
		"\r\nConnection: close\r\n\r\n"
	_, _ = rw.Write([]byte(request))

	resp, err := http.ReadResponse(bufio.NewReader(rw), &http.Request{Method: http.MethodGet})
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return 0, nil, err
	}
	return resp.StatusCode, body, nil
}

// Probe выполняет HTTP GET через SOCKS5-прокси (no-auth) с общим контекстом
// на connect+read. Все сетевые неудачи и таймауты оформляются как Result с
// ClassDead; не-nil ошибка возвращается только при необратимом отказе до
// попытки (битый targetURL).
func Probe(ctx context.Context, socksAddr, targetURL string) (Result, error) {
	result := Result{Status: 000, Class: ClassDead}
	start := time.Now()

	u, err := url.Parse(targetURL)
	if err != nil {
		return result, err
	}
	status, _, err := socksGet(ctx, socksAddr, u)
	if err != nil {
		return result, nil // таймаут/сброс/молчание → dead
	}
	result.Status = status
	result.Class = classify(status)
	result.Latency = time.Since(start)
	return result, nil
}

func writeSocks5Greeting(w io.Writer) error {
	_, err := w.Write([]byte{socksVersion, 1, 0}) // VER=5, NMETHODS=1, no-auth
	return err
}

func readSocks5GreetingReply(r io.Reader) error {
	buf := make([]byte, 2)
	if _, err := io.ReadFull(r, buf); err != nil {
		return err
	}
	if buf[0] != socksVersion || buf[1] != 0 {
		return errors.New("socks5: greeting rejected")
	}
	return nil
}

func writeSocks5Connect(w io.Writer, host, port string) error {
	portNum, err := strconv.Atoi(port)
	if err != nil {
		return err
	}
	if portNum < 0 || portNum > 65535 {
		return errors.New("invalid port")
	}

	buf := []byte{socksVersion, 1, 0} // VER=5, CMD=CONNECT, RSV=0
	ip := net.ParseIP(host)
	if ip != nil && ip.To4() != nil {
		buf = append(buf, 1) // ATYP=IPv4
		buf = append(buf, ip.To4()...)
	} else if ip != nil && ip.To16() != nil {
		buf = append(buf, 4) // ATYP=IPv6
		buf = append(buf, ip.To16()...)
	} else {
		buf = append(buf, 3) // ATYP=domain
		buf = append(buf, byte(len(host)))
		buf = append(buf, host...)
	}
	buf = append(buf, byte(portNum>>8), byte(portNum&0xff))

	_, err = w.Write(buf)
	return err
}

func readSocks5ConnectReply(r io.Reader) error {
	header := make([]byte, 4)
	if _, err := io.ReadFull(r, header); err != nil {
		return err
	}
	if header[0] != socksVersion || header[1] != 0 {
		return errors.New("socks5: connect rejected")
	}
	switch header[3] { // ATYP
	case 0x01: // IPv4: 4 адрес + 2 порта
		_, err := io.CopyN(io.Discard, r, 6)
		return err
	case 0x04: // IPv6: 16 адрес + 2 порта
		_, err := io.CopyN(io.Discard, r, 18)
		return err
	case 0x03: // домен: 1 байт длина + адрес + 2 порта
		lenb := make([]byte, 1)
		if _, err := io.ReadFull(r, lenb); err != nil {
			return err
		}
		_, err := io.CopyN(io.Discard, r, int64(int(lenb[0])+2))
		return err
	default:
		return errors.New("socks5: unknown atyp")
	}
}

// socks5Handshake выполняет SOCKS5-рукопожатие (no-auth) и CONNECT к цели.
func socks5Handshake(conn net.Conn, host, port string) error {
	if err := writeSocks5Greeting(conn); err != nil {
		return err
	}
	if err := readSocks5GreetingReply(conn); err != nil {
		return err
	}
	if err := writeSocks5Connect(conn, host, port); err != nil {
		return err
	}
	return readSocks5ConnectReply(conn)
}

func classify(status int) Class {
	switch {
	case status >= 200 && status < 400:
		return ClassOK
	case status == 403 || status == 451:
		return ClassBlockedCountry
	default:
		return ClassDead
	}
}
