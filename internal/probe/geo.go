package probe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
)

// Эндпоинты гео-проверки. Переменные (не константы), чтобы тесты могли
// подменить их локальными стабами.
var (
	exitIPURL = "https://api.ipify.org"
	ipinfoURL = "https://ipinfo.io/json"
)

// ipinfoResponse — поля ответа ipinfo.io/json, которые нам нужны.
type ipinfoResponse struct {
	IP      string `json:"ip"`
	Country string `json:"country"`
}

// getBody выполняет GET через SOCKS5-туннель и возвращает тело ответа.
// Любые ошибки возвращаются вызывающему (fail-open решает он).
func getBody(ctx context.Context, socksAddr, rawURL string) ([]byte, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	status, body, err := socksGet(ctx, socksAddr, u)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("GET %s: status %d", u.Host, status)
	}
	return body, nil
}

// ProbeExitIP возвращает exit IP через SOCKS5-туннель (api.ipify.org, текст).
func ProbeExitIP(ctx context.Context, socksAddr string) (string, error) {
	body, err := getBody(ctx, socksAddr, exitIPURL)
	if err != nil {
		return "", err
	}
	ip := strings.TrimSpace(string(body))
	if net.ParseIP(ip) == nil {
		return "", fmt.Errorf("ipify: invalid ip %q", ip)
	}
	return ip, nil
}

// ProbeCountry возвращает (country-code, ip) через SOCKS5-туннель
// (ipinfo.io/json). Пустая страна — ошибка: вызывающий решает fail-open.
func ProbeCountry(ctx context.Context, socksAddr string) (cc, ip string, err error) {
	body, err := getBody(ctx, socksAddr, ipinfoURL)
	if err != nil {
		return "", "", err
	}
	var parsed ipinfoResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", "", fmt.Errorf("ipinfo: invalid json: %w", err)
	}
	if parsed.Country == "" {
		return "", "", errors.New("ipinfo: empty country")
	}
	return parsed.Country, parsed.IP, nil
}
