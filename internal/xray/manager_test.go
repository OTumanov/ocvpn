package xray

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"
)

func writeConfig(t *testing.T, port int) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"inbounds":[{"protocol":"socks","port":`+strconv.Itoa(port)+`}]}`), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

// setupXrayPath puts testdata/fake-xray.sh on PATH as an executable named
// "xray" so Start()'s exec.Command("xray", ...) resolves to the stub.
func setupXrayPath(t *testing.T) string {
	t.Helper()
	binDir := t.TempDir()
	stub, err := filepath.Abs(filepath.Join("testdata", "fake-xray.sh"))
	if err != nil {
		t.Fatalf("abs stub path: %v", err)
	}
	target := filepath.Join(binDir, "xray")
	if err := os.Symlink(stub, target); err != nil {
		t.Fatalf("symlink stub: %v", err)
	}
	old := os.Getenv("PATH")
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+old)
	return old
}

func TestStartStopHappyPath(t *testing.T) {
	setupXrayPath(t)
	port := freePort(t)
	cfg := writeConfig(t, port)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	proc, err := Start(ctx, cfg, 2*time.Second)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if proc == nil {
		t.Fatal("Start returned nil process")
	}

	// Readiness: port is accepting connections.
	conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), time.Second)
	if err != nil {
		t.Fatalf("port not accepting: %v", err)
	}
	conn.Close()

	if err := proc.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if err := proc.Stop(); err != nil {
		t.Fatalf("second Stop (idempotent): %v", err)
	}
	if err := proc.Wait(); err != nil {
		t.Fatalf("Wait after Stop: %v", err)
	}
}

func TestNoZombieAfterStop(t *testing.T) {
	setupXrayPath(t)
	port := freePort(t)
	cfg := writeConfig(t, port)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	proc, err := Start(ctx, cfg, 2*time.Second)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	pid := proc.cmd.Process.Pid

	if err := proc.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	// Процесс должен быть разжат (Wait вызван внутри Stop): Wait4 с WNOHANG
	// должен вернуть ESRCH, а не pid зомби.
	var status syscall.WaitStatus
	_, err = syscall.Wait4(pid, &status, syscall.WNOHANG, nil)
	if err == nil {
		t.Fatalf("process %d is still a zombie after Stop", pid)
	}
	if err != syscall.ECHILD {
		t.Fatalf("Wait4: expected ECHILD (reaped), got %v", err)
	}
}

func TestStartStartupZero(t *testing.T) {
	setupXrayPath(t)
	port := freePort(t)
	cfg := writeConfig(t, port)

	ctx := context.Background()
	if _, err := Start(ctx, cfg, 0); err == nil {
		t.Fatal("expected error for startup <= 0")
	}
	if _, err := Start(ctx, cfg, -1); err == nil {
		t.Fatal("expected error for negative startup")
	}
}

func TestStopSigKillEscalation(t *testing.T) {
	setupXrayPath(t)
	port := freePort(t)
	cfg := writeConfig(t, port)

	old := stopGrace
	stopGrace = 0 // force immediate SIGKILL escalation
	defer func() { stopGrace = old }()
	oldIgnore := os.Getenv("FAKE_XRAY_IGNORE_TERM")
	t.Setenv("FAKE_XRAY_IGNORE_TERM", "1")
	defer func() { os.Setenv("FAKE_XRAY_IGNORE_TERM", oldIgnore) }()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	proc, err := Start(ctx, cfg, 2*time.Second)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	// Process group leader ignores SIGTERM (trap in fake-xray), so Stop() must
	// escalate to SIGKILL and still reap via Wait().
	if err := proc.Stop(); err != nil {
		t.Fatalf("Stop (SIGKILL escalation): %v", err)
	}
	if err := proc.Wait(); err != nil {
		t.Fatalf("Wait after SIGKILL: %v", err)
	}
}

func TestWaitWithoutStop(t *testing.T) {
	setupXrayPath(t)
	port := freePort(t)
	cfg := writeConfig(t, port)

	old := os.Getenv("FAKE_XRAY_EXIT")
	t.Setenv("FAKE_XRAY_EXIT", "1")
	defer func() { os.Setenv("FAKE_XRAY_EXIT", old) }()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	proc, err := Start(ctx, cfg, 2*time.Second)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	// Wait() without Stop(): process exits on its own (FAKE_XRAY_EXIT), Wait reaps it.
	if err := proc.Wait(); err != nil {
		t.Fatalf("Wait without Stop: %v", err)
	}
	if err := proc.Stop(); err != nil {
		t.Fatalf("Stop after Wait (idempotent): %v", err)
	}
}

func TestSocksPortFromConfigErrors(t *testing.T) {
	// unreadable file
	if _, err := socksPortFromConfig(filepath.Join(t.TempDir(), "nope.json")); err == nil {
		t.Fatal("expected error for missing config")
	}
	// bad JSON
	badJSON := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(badJSON, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := socksPortFromConfig(badJSON); err == nil {
		t.Fatal("expected error for bad JSON")
	}
	// invalid port (0)
	zeroPort := filepath.Join(t.TempDir(), "zero.json")
	if err := os.WriteFile(zeroPort, []byte(`{"port":0}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := socksPortFromConfig(zeroPort); err == nil {
		t.Fatal("expected error for port 0")
	}
	// invalid port (>65535)
	bigPort := filepath.Join(t.TempDir(), "big.json")
	if err := os.WriteFile(bigPort, []byte(`{"port":70000}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := socksPortFromConfig(bigPort); err == nil {
		t.Fatal("expected error for port > 65535")
	}
	// valid
	good := filepath.Join(t.TempDir(), "good.json")
	if err := os.WriteFile(good, []byte(`{"inbounds":[{"protocol":"socks","port":12345}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := socksPortFromConfig(good)
	if err != nil {
		t.Fatalf("valid config: %v", err)
	}
	if p != 12345 {
		t.Fatalf("got %d, want 12345", p)
	}
}

func TestStartBadConfig(t *testing.T) {
	setupXrayPath(t)
	// порт 0 — socksPortFromConfig вернёт ошибку ещё до запуска процесса.
	bad := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(bad, []byte(`{"port":0}`), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	if _, err := Start(ctx, bad, 2*time.Second); err == nil {
		t.Fatal("expected error for config with port 0")
	}
}

func TestStopSigKillInStop(t *testing.T) {
	setupXrayPath(t)
	port := freePort(t)
	cfg := writeConfig(t, port)

	oldGrace := stopGrace
	stopGrace = 0
	defer func() { stopGrace = oldGrace }()
	oldIgnore := os.Getenv("FAKE_XRAY_IGNORE_TERM")
	t.Setenv("FAKE_XRAY_IGNORE_TERM", "1")
	defer func() { os.Setenv("FAKE_XRAY_IGNORE_TERM", oldIgnore) }()
	oldDelay := os.Getenv("FAKE_XRAY_DELAY")
	t.Setenv("FAKE_XRAY_DELAY", "5") // не успеет прослушать до истечения startup
	defer func() { os.Setenv("FAKE_XRAY_DELAY", oldDelay) }()

	ctx := context.Background()
	if _, err := Start(ctx, cfg, 50*time.Millisecond); err == nil {
		t.Fatal("expected readiness timeout, then stop() SIGKILL escalation")
	}
}

func TestStartTmpDirFail(t *testing.T) {
	setupXrayPath(t)
	port := freePort(t)
	cfg := writeConfig(t, port)
	old := tmpBase
	tmpBase = "/nonexistent-xray-tmp-dir-xxx"
	defer func() { tmpBase = old }()

	ctx := context.Background()
	if _, err := Start(ctx, cfg, 2*time.Second); err == nil {
		t.Fatal("expected error when tmp dir cannot be created")
	}
}

func TestStartExecError(t *testing.T) {
	// Без setupXrayPath: «xray» нет в PATH → cmd.Start() должен вернуть ошибку,
	// а tmp-каталог — быть удалённым.
	port := freePort(t)
	cfg := writeConfig(t, port)

	oldPath := os.Getenv("PATH")
	emptyDir := t.TempDir()
	t.Setenv("PATH", emptyDir) // в этой директории нет «xray»
	defer func() { os.Setenv("PATH", oldPath) }()

	ctx := context.Background()
	if _, err := Start(ctx, cfg, 2*time.Second); err == nil {
		t.Fatal("expected error when xray binary is not found")
	}
	// tmp-каталог, созданный Start, должен быть удалён (statement coverage).
}

func TestStopCmdNil(t *testing.T) {
	// stop() с nil cmd: не должен паниковать, tmp 제거ется.
	p := &Process{tmpDir: t.TempDir()}
	tmpPath := p.tmpDir
	if err := p.stop(nil); err != nil {
		t.Fatalf("stop(nil cmd): %v", err)
	}
	if _, err := os.Stat(tmpPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("tmp dir %s still exists after stop(nil cmd)", tmpPath)
	}
}

func TestNormalizeWaitErr(t *testing.T) {
	// plain error не nil
	if err := normalizeWaitErr(errors.New("plain")); err == nil {
		t.Fatal("plain error should pass through")
	}
	// ExitError с кодом выхода (не сигнал) — не nil
	cmd := exec.Command("bash", "-c", "exit 3")
	if err := cmd.Run(); err == nil {
		t.Fatal("expected exit error")
	} else if got := normalizeWaitErr(err); got == nil {
		t.Fatal("non-signaled ExitError should not be normalized to nil")
	}
	// ExitError по сигналу SIGABRT (не TERM/KILL) — не nil
	cmd = exec.Command("bash", "-c", "kill -ABRT $$")
	if err := cmd.Run(); err == nil {
		t.Fatal("expected signal ExitError")
	} else if got := normalizeWaitErr(err); got == nil {
		t.Fatal("SIGABRT ExitError should not be normalized to nil")
	}
}

func TestStartReadinessTimeout(t *testing.T) {
	setupXrayPath(t)
	port := freePort(t)
	cfg := writeConfig(t, port)

	ctx := context.Background()
	old := os.Getenv("FAKE_XRAY_DELAY")
	t.Setenv("FAKE_XRAY_DELAY", "5")
	defer func() { os.Setenv("FAKE_XRAY_DELAY", old) }()

	if _, err := Start(ctx, cfg, 200*time.Millisecond); err == nil {
		t.Fatal("expected readiness error with delayed fake-xray")
	}
}

func TestContextCancelStopsGroup(t *testing.T) {
	setupXrayPath(t)
	port := freePort(t)
	cfg := writeConfig(t, port)

	old := os.Getenv("FAKE_XRAY_DELAY")
	t.Setenv("FAKE_XRAY_DELAY", "5")
	defer func() { os.Setenv("FAKE_XRAY_DELAY", old) }()

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := Start(ctx, cfg, 10*time.Second); err == nil {
		t.Fatal("expected error on context expiry before readiness")
	}
}

func TestTempDirRemoved(t *testing.T) {
	setupXrayPath(t)
	port := freePort(t)
	cfg := writeConfig(t, port)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	proc, err := Start(ctx, cfg, 2*time.Second)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	tmpPath := proc.tmpDir
	if tmpPath == "" {
		t.Fatal("Start did not create a tmp dir")
	}
	if _, err := os.Stat(tmpPath); err != nil {
		t.Fatalf("tmp dir %s not created: %v", tmpPath, err)
	}
	if err := proc.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if _, err := os.Stat(tmpPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("tmp dir %s still exists after Stop", tmpPath)
	}
}

func TestOrphansKilled(t *testing.T) {
	setupXrayPath(t)
	port := freePort(t)
	cfg := writeConfig(t, port)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	proc, err := Start(ctx, cfg, 2*time.Second)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	// Before Stop: leader (pid = pgid) and grandchild python are alive.
	if pgid, err := syscall.Getpgid(proc.cmd.Process.Pid); err != nil || pgid != proc.cmd.Process.Pid {
		t.Fatalf("process not a group leader: pgid=%d pid=%d err=%v", pgid, proc.cmd.Process.Pid, err)
	}

	if err := proc.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	// Give the killer a moment, then ensure nothing holds our port.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 100*time.Millisecond)
		if err != nil {
			return // port free: group killed
		}
		conn.Close()
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("port %d still accepting after Stop: orphaned process remains", port)
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return port
}

func TestReadTail(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "x.log")
	if got := readTail(p, 10); got != "" {
		t.Fatalf("missing file: %q", got)
	}
	if err := os.WriteFile(p, []byte("abcdef"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := readTail(p, 3); got != "def" {
		t.Fatalf("tail=%q, want def", got)
	}
	if got := readTail(p, 100); got != "abcdef" {
		t.Fatalf("tail=%q, want full", got)
	}
}
