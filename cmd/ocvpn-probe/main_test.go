package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// clearEnv гасит все OCVPN_* / XRAY_BIN / TMPDIR переменные, чтобы тесты
// не зависели от окружения запуска.
func clearEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"OCVPN_BALANCE_POOL", "OCVPN_PROBE_JOBS", "OCVPN_PROBE_TIMEOUT",
		"OCVPN_PROBE_SLEEP", "OCVPN_BALANCE_PROBE_URL", "OCVPN_BLOCKED_COUNTRIES",
		"XRAY_BIN", "TMPDIR", "OCVPN_STATE_DIR", "OCVPN_CACHE_TTL",
		"OCVPN_BALANCE_VALIDATE",
	} {
		t.Setenv(k, "")
	}
	t.Setenv("HOME", t.TempDir())
}

func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = w
	defer func() { os.Stderr = old }()
	fn()
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if _, err := io.Copy(&buf, r); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func TestRunValidArgsPrintsNotImplemented(t *testing.T) {
	clearEnv(t)
	subs := filepath.Join(t.TempDir(), "subs.txt")
	if err := os.WriteFile(subs, []byte("vless://x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var code int
	out := captureStderr(t, func() {
		code = run([]string{"--subs", subs, "--out", "nodes.json"})
	})
	if code != 0 {
		t.Errorf("run() = %d, want 0 (stderr: %s)", code, out)
	}
	if !strings.Contains(out, "not implemented") {
		t.Errorf("stderr = %q, want it to contain %q", out, "not implemented")
	}
}

func TestRunBadArgsReturn2(t *testing.T) {
	clearEnv(t)
	var code int
	out := captureStderr(t, func() {
		code = run([]string{"--n", "8"})
	})
	if code != 2 {
		t.Errorf("run() = %d, want 2", code)
	}
	if strings.Contains(out, "not implemented") {
		t.Errorf("stderr = %q, must not contain %q on error", out, "not implemented")
	}
}

func TestRunMissingSubsReturn2(t *testing.T) {
	clearEnv(t)
	var code int
	out := captureStderr(t, func() {
		code = run([]string{"--subs", "/nonexistent/ocvpn-probe-test-xyz", "--out", "nodes.json"})
	})
	if code != 2 {
		t.Errorf("run() = %d, want 2", code)
	}
	if strings.Contains(out, "not implemented") {
		t.Errorf("stderr = %q, must not contain %q on error", out, "not implemented")
	}
}

func TestMainExitsWithRunCode(t *testing.T) {
	clearEnv(t)
	oldExit, oldArgs := exit, os.Args
	defer func() { exit, os.Args = oldExit, oldArgs }()
	got := -1
	exit = func(code int) { got = code }
	os.Args = []string{"ocvpn-probe", "--n", "8"}
	main()
	if got != 2 {
		t.Errorf("main() exit code = %d, want 2", got)
	}
}
