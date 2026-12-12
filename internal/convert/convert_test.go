package convert

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	// internal/convert/convert_test.go -> repo root
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func headScript(t *testing.T) string {
	t.Helper()
	p := filepath.Join(repoRoot(t), "ocvpn.sh")
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("ocvpn.sh not found at %s: %v", p, err)
	}
	return p
}

type inputCase struct {
	Name string
	URI  string
}

func loadInputs(t *testing.T) []inputCase {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "inputs.txt"))
	if err != nil {
		t.Fatalf("read inputs: %v", err)
	}
	var out []inputCase
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, uri, ok := strings.Cut(line, "\t")
		if !ok {
			t.Fatalf("bad input line: %q", line)
		}
		out = append(out, inputCase{Name: name, URI: uri})
	}
	return out
}

func loadGoldenOutbound(t *testing.T, name string) json.RawMessage {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "golden", name+".config.json"))
	if err != nil {
		t.Fatalf("read golden %s: %v", name, err)
	}
	var cfg struct {
		Outbounds []json.RawMessage `json:"outbounds"`
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		t.Fatalf("parse golden %s: %v", name, err)
	}
	if len(cfg.Outbounds) == 0 {
		t.Fatalf("golden %s: no outbounds", name)
	}
	return normalizeJSON(t, cfg.Outbounds[0])
}

func normalizeJSON(t *testing.T, raw json.RawMessage) json.RawMessage {
	t.Helper()
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("unmarshal for normalize: %v\n%s", err, string(raw))
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal for normalize: %v", err)
	}
	return b
}

func TestConvertGolden(t *testing.T) {
	script := headScript(t)
	wantCases := map[string]bool{
		"vless-tls": true,
		"vless-ws":  true,
		"vmess":     true,
		"trojan":    true,
		"ss":        true,
		"socks":     true,
	}
	for _, tc := range loadInputs(t) {
		tc := tc
		if !wantCases[tc.Name] {
			continue
		}
		t.Run(tc.Name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			got, err := Convert(ctx, script, tc.URI)
			if err != nil {
				t.Fatalf("Convert(%s) unexpected error: %v", tc.Name, err)
			}
			want := loadGoldenOutbound(t, tc.Name)
			gotNorm := normalizeJSON(t, got.Raw)
			if string(gotNorm) != string(want) {
				t.Fatalf("outbound mismatch for %s\nwant: %s\n got: %s", tc.Name, want, gotNorm)
			}
		})
	}
}

func TestConvertBrokenURI(t *testing.T) {
	script := headScript(t)
	for _, tc := range loadInputs(t) {
		tc := tc
		if tc.Name != "broken" && tc.Name != "no-port" {
			continue
		}
		t.Run(tc.Name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_, err := Convert(ctx, script, tc.URI)
			if err == nil {
				t.Fatalf("Convert(%s): expected error, got nil", tc.Name)
			}
			if !errors.Is(err, ErrConvert) {
				t.Fatalf("Convert(%s): expected ErrConvert, got %v", tc.Name, err)
			}
		})
	}
}

func TestConvertTimeoutKillsHungBash(t *testing.T) {
	// Фейковый ocvpn.sh: uri_to_xray спит бесконечно. Таймаут должен оборвать.
	dir := t.TempDir()
	script := filepath.Join(dir, "fake.sh")
	err := os.WriteFile(script, []byte("#!/bin/bash\nuri_to_xray() { sleep 60; }\n"), 0o644)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = Convert(ctx, script, "vless://fake@host:443")
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected timeout error, got nil")
	}
	if !errors.Is(err, ErrConvert) {
		t.Fatalf("expected ErrConvert, got %v", err)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded in chain, got %v", err)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("timeout did not stop hung bash promptly: elapsed=%s", elapsed)
	}
}

func TestConvertEmptyScriptPath(t *testing.T) {
	_, err := Convert(context.Background(), "", "vless://x@y:443")
	if err == nil {
		t.Fatal("expected error")
	}
	if !errors.Is(err, ErrConvert) {
		t.Fatalf("expected ErrConvert, got %v", err)
	}
}

func TestConvertMissingScript(t *testing.T) {
	_, err := Convert(context.Background(), "/no/such/ocvpn.sh", "vless://x@y:443")
	if err == nil {
		t.Fatal("expected error")
	}
	if !errors.Is(err, ErrConvert) {
		t.Fatalf("expected ErrConvert, got %v", err)
	}
}

func TestConvertScriptExitsZeroButNoConfig(t *testing.T) {
	// rc=0, но config.json не создан — должен быть convert_error.
	dir := t.TempDir()
	script := filepath.Join(dir, "fake.sh")
	err := os.WriteFile(script, []byte("#!/bin/bash\nuri_to_xray() { return 0; }\n"), 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Convert(context.Background(), script, "vless://x@y:443")
	if err == nil {
		t.Fatal("expected error")
	}
	if !errors.Is(err, ErrConvert) {
		t.Fatalf("expected ErrConvert, got %v", err)
	}
	if !strings.Contains(err.Error(), "config.json не создан") {
		t.Fatalf("expected missing config.json reason, got %v", err)
	}
}

func TestConvertBadJSON(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "fake.sh")
	// Пишет невалидный JSON и выходит 0.
	body := "#!/bin/bash\nuri_to_xray() { echo '{bad' > \"$2/config.json\"; return 0; }\n"
	if err := os.WriteFile(script, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Convert(context.Background(), script, "vless://x@y:443")
	if err == nil {
		t.Fatal("expected error")
	}
	if !errors.Is(err, ErrConvert) {
		t.Fatalf("expected ErrConvert, got %v", err)
	}
	if !strings.Contains(err.Error(), "битый config.json") {
		t.Fatalf("expected bad json reason, got %v", err)
	}
}

func TestConvertNoOutbounds(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "fake.sh")
	body := "#!/bin/bash\nuri_to_xray() { echo '{\"outbounds\":[]}' > \"$2/config.json\"; return 0; }\n"
	if err := os.WriteFile(script, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Convert(context.Background(), script, "vless://x@y:443")
	if err == nil {
		t.Fatal("expected error")
	}
	if !errors.Is(err, ErrConvert) {
		t.Fatalf("expected ErrConvert, got %v", err)
	}
}

func TestConvertOutboundNotObject(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "fake.sh")
	body := "#!/bin/bash\nuri_to_xray() { echo '{\"outbounds\":[42]}' > \"$2/config.json\"; return 0; }\n"
	if err := os.WriteFile(script, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Convert(context.Background(), script, "vless://x@y:443")
	if err == nil {
		t.Fatal("expected error")
	}
	if !errors.Is(err, ErrConvert) {
		t.Fatalf("expected ErrConvert, got %v", err)
	}
}

func TestConvertOutboundEmptyObject(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "fake.sh")
	body := "#!/bin/bash\nuri_to_xray() { echo '{\"outbounds\":[{}]}' > \"$2/config.json\"; return 0; }\n"
	if err := os.WriteFile(script, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Convert(context.Background(), script, "vless://x@y:443")
	if err == nil {
		t.Fatal("expected error")
	}
	if !errors.Is(err, ErrConvert) {
		t.Fatalf("expected ErrConvert, got %v", err)
	}
}

func TestConvertCanceledContext(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "fake.sh")
	if err := os.WriteFile(script, []byte("#!/bin/bash\nuri_to_xray() { sleep 60; }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // отменяем сразу
	_, err := Convert(ctx, script, "vless://fake@host:443")
	if err == nil {
		t.Fatal("expected error")
	}
	if !errors.Is(err, ErrConvert) {
		t.Fatalf("expected ErrConvert, got %v", err)
	}
}

func TestConvertMkdirTempError(t *testing.T) {
	orig := mkdirTempDir
	mkdirTempDir = func(dir, pattern string) (string, error) {
		return "", errors.New("boom")
	}
	t.Cleanup(func() { mkdirTempDir = orig })

	_, err := Convert(context.Background(), "/bin/echo", "vless://x@y:443")
	if err == nil {
		t.Fatal("expected error")
	}
	if !errors.Is(err, ErrConvert) {
		t.Fatalf("expected ErrConvert, got %v", err)
	}
}

func TestConvertInDirMkdirError(t *testing.T) {
	// work/home — обычный файл, поэтому MkdirAll(home) упадёт.
	work := t.TempDir()
	if err := os.WriteFile(filepath.Join(work, "home"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, err := convertInDir(context.Background(), work, "/bin/echo", "vless://x@y:443")
	if err == nil {
		t.Fatal("expected error")
	}
	if !errors.Is(err, ErrConvert) {
		t.Fatalf("expected ErrConvert, got %v", err)
	}
	if !strings.Contains(err.Error(), "mkdir") {
		t.Fatalf("expected mkdir reason, got %v", err)
	}
}

func TestExtractProxyOutboundErrors(t *testing.T) {
	tests := []struct {
		name string
		in   string
	}{
		{"bad-json", "{"},
		{"no-outbounds", `{"outbounds":[]}`},
		{"not-object", `{"outbounds":[1]}`},
		{"empty-object", `{"outbounds":[{}]}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := extractProxyOutbound([]byte(tc.in))
			if err == nil {
				t.Fatal("expected error")
			}
			if !errors.Is(err, ErrConvert) {
				t.Fatalf("expected ErrConvert, got %v", err)
			}
		})
	}
}

func TestConvertConfigReturnsFullConfig(t *testing.T) {
	script := headScript(t)
	inputs := loadInputs(t)
	if len(inputs) == 0 {
		t.Fatal("no inputs")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cfg, out, err := ConvertConfig(ctx, script, inputs[0].URI)
	if err != nil {
		t.Fatalf("ConvertConfig: %v", err)
	}
	if len(out.Raw) == 0 {
		t.Fatal("empty outbound")
	}
	var doc struct {
		Inbounds []struct {
			Protocol string `json:"protocol"`
		} `json:"inbounds"`
	}
	if err := json.Unmarshal(cfg, &doc); err != nil {
		t.Fatalf("config is not JSON: %v", err)
	}
	found := false
	for _, ib := range doc.Inbounds {
		if ib.Protocol == "socks" {
			found = true
		}
	}
	if !found {
		t.Fatal("full config has no socks inbound")
	}
}

func TestConvertConfigEmptyScript(t *testing.T) {
	if _, _, err := ConvertConfig(context.Background(), "", "vless://x@y:443"); !errors.Is(err, ErrConvert) {
		t.Fatalf("want ErrConvert, got %v", err)
	}
}
