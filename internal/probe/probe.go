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
	"net/url"
	"strconv"
	"strings"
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
	host := u.Hostname()
	port := u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	targetAddr := net.JoinHostPort(host, port)

	// connect: общий контекст ограничивает установку TCP-соединения с прокси
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", socksAddr)
	if err != nil {
		return result, nil // недоступен прокси → dead
	}
	defer conn.Close()

	// При отмене контекста закрываем соединение, чтобы блокирующие чтения
	// вернулись с ошибкой и мы отнесли пробу к dead.
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			conn.Close()
		case <-done:
			return
		}
	}()
	defer close(done)

	// SOCKS5 приветствие + CONNECT к цели через прокси.
	if err := socks5Handshake(conn, host, port); err != nil {
		return result, nil
	}

	// HTTPS: оборачиваем туннель в TLS (иначе plain GET к :443 даёт dead).
	var rw io.ReadWriter = conn
	if u.Scheme == "https" {
		if deadline, ok := ctx.Deadline(); ok {
			_ = conn.SetDeadline(deadline)
		}
		tlsConn := tls.Client(conn, &tls.Config{ServerName: host, InsecureSkipVerify: true})
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			return result, nil
		}
		rw = tlsConn
	}

	// HTTP GET через установленный SOCKS5-туннель. Любая транспортная
	// ошибка записи всплывёт при последующем чтении статуса.
	request := "GET " + u.RequestURI() + " HTTP/1.1\r\nHost: " + targetAddr +
		"\r\nConnection: close\r\n\r\n"
	_, _ = rw.Write([]byte(request))

	// чтение статусной строки ограничено оставшимся временем контекста
	if deadline, ok := ctx.Deadline(); ok {
		conn.SetReadDeadline(deadline)
	}
	br := bufio.NewReader(rw)
	line, err := br.ReadString('\n')
	if err != nil {
		return result, nil // таймаут/сброс/молчание → dead
	}

	status := parseStatus(line)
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

func parseStatus(line string) int {
	parts := strings.Fields(line)
	if len(parts) < 2 {
		return 000
	}
	n, err := strconv.Atoi(parts[1])
	if err != nil {
		return 000
	}
	return n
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
