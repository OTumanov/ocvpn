package probe

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// stubGeoURL подменяет geo-эндпоинт на тестовый на время теста.
func stubGeoURL(t *testing.T, target *string, url string) {
	t.Helper()
	old := *target
	*target = url
	t.Cleanup(func() { *target = old })
}

// silentTCPServer принимает соединения и никогда не отвечает —
// имитация «тихого» хоста для отработки таймаутов.
func silentTCPServer(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c // молчим навсегда
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return ln.Addr().String()
}

func geoServer(t *testing.T, tls_ bool, body string) *httptest.Server {
	t.Helper()
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(body))
	})
	if tls_ {
		return httptest.NewTLSServer(h)
	}
	return httptest.NewServer(h)
}

func TestProbeExitIPOK(t *testing.T) {
	for _, useTLS := range []bool{false, true} {
		name := "plain"
		if useTLS {
			name = "tls"
		}
		t.Run(name, func(t *testing.T) {
			srv := geoServer(t, useTLS, "203.0.113.7\n")
			defer srv.Close()
			stubGeoURL(t, &exitIPURL, srv.URL)
			ip, err := ProbeExitIP(context.Background(), socks5Stub(t))
			if err != nil {
				t.Fatalf("ProbeExitIP: %v", err)
			}
			if ip != "203.0.113.7" {
				t.Errorf("ip = %q, want %q", ip, "203.0.113.7")
			}
		})
	}
}

func TestProbeExitIPTimeout(t *testing.T) {
	stubGeoURL(t, &exitIPURL, "https://"+silentTCPServer(t)+"/")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := ProbeExitIP(ctx, socks5Stub(t))
	if err == nil {
		t.Fatal("want timeout error, got nil")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("took %v, want <= timeout + eps", elapsed)
	}
}

func TestProbeExitIP500(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("203.0.113.9"))
	}))
	defer srv.Close()
	stubGeoURL(t, &exitIPURL, srv.URL)
	_, err := ProbeExitIP(context.Background(), socks5Stub(t))
	if err == nil {
		t.Fatal("want error on HTTP 500, got nil")
	}
	if !strings.Contains(err.Error(), "500") {
		t.Fatalf("error %q does not identify HTTP 500", err)
	}
}

func TestProbeExitIPBadBody(t *testing.T) {
	srv := geoServer(t, false, "not-an-ip")
	defer srv.Close()
	stubGeoURL(t, &exitIPURL, srv.URL)
	if _, err := ProbeExitIP(context.Background(), socks5Stub(t)); err == nil {
		t.Fatal("want error on invalid ip body, got nil")
	}
}

func TestProbeExitIPBadURL(t *testing.T) {
	stubGeoURL(t, &exitIPURL, "://bad")
	if _, err := ProbeExitIP(context.Background(), socks5Stub(t)); err == nil {
		t.Fatal("want error on bad URL, got nil")
	}
}

func TestProbeExitIPTruncatedBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "10")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("abc")) // promised 10 bytes, server closes after 3 → unexpected EOF
	}))
	defer srv.Close()
	stubGeoURL(t, &exitIPURL, srv.URL)
	if _, err := ProbeExitIP(context.Background(), socks5Stub(t)); err == nil {
		t.Fatal("want error on truncated body, got nil")
	}
}

func TestProbeExitIPGarbageResponse(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				_, _ = c.Write([]byte("GARBAGE\r\n\r\n"))
				_ = c.Close()
			}()
		}
	}()
	defer func() { _ = ln.Close() }()
	stubGeoURL(t, &exitIPURL, "http://"+ln.Addr().String()+"/")
	if _, err := ProbeExitIP(context.Background(), socks5Stub(t)); err == nil {
		t.Fatal("want error on garbage response, got nil")
	}
}

func TestProbeCountryOK(t *testing.T) {
	for _, useTLS := range []bool{false, true} {
		name := "plain"
		if useTLS {
			name = "tls"
		}
		t.Run(name, func(t *testing.T) {
			srv := geoServer(t, useTLS, `{"ip":"203.0.113.7","country":"DE"}`)
			defer srv.Close()
			stubGeoURL(t, &ipinfoURL, srv.URL)
			cc, ip, err := ProbeCountry(context.Background(), socks5Stub(t))
			if err != nil {
				t.Fatalf("ProbeCountry: %v", err)
			}
			if cc != "DE" {
				t.Errorf("cc = %q, want %q", cc, "DE")
			}
			if ip != "203.0.113.7" {
				t.Errorf("ip = %q, want %q", ip, "203.0.113.7")
			}
		})
	}
}

func TestProbeCountryTimeout(t *testing.T) {
	stubGeoURL(t, &ipinfoURL, "https://"+silentTCPServer(t)+"/")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, _, err := ProbeCountry(ctx, socks5Stub(t))
	if err == nil {
		t.Fatal("want timeout error, got nil")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("took %v, want <= timeout + eps", elapsed)
	}
}

func TestProbeCountry500(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"ip":"203.0.113.9","country":"US"}`))
	}))
	defer srv.Close()
	stubGeoURL(t, &ipinfoURL, srv.URL)
	_, _, err := ProbeCountry(context.Background(), socks5Stub(t))
	if err == nil {
		t.Fatal("want error on HTTP 500, got nil")
	}
	if !strings.Contains(err.Error(), "500") {
		t.Fatalf("error %q does not identify HTTP 500", err)
	}
}

func TestProbeCountryBadJSON(t *testing.T) {
	srv := geoServer(t, false, `{"ip":`)
	defer srv.Close()
	stubGeoURL(t, &ipinfoURL, srv.URL)
	_, _, err := ProbeCountry(context.Background(), socks5Stub(t))
	if err == nil {
		t.Fatal("want error on bad json, got nil")
	}
	if !strings.Contains(err.Error(), "invalid json") {
		t.Fatalf("error %q does not identify bad json", err)
	}
}

func TestProbeCountryEmptyCountry(t *testing.T) {
	body, _ := json.Marshal(map[string]string{"ip": "203.0.113.7", "country": ""})
	srv := geoServer(t, false, string(body))
	defer srv.Close()
	stubGeoURL(t, &ipinfoURL, srv.URL)
	if _, _, err := ProbeCountry(context.Background(), socks5Stub(t)); err == nil {
		t.Fatal("want error on empty country, got nil")
	}
}

func TestProbeCountryBadURL(t *testing.T) {
	stubGeoURL(t, &ipinfoURL, "://bad")
	if _, _, err := ProbeCountry(context.Background(), socks5Stub(t)); err == nil {
		t.Fatal("want error on bad URL, got nil")
	}
}
