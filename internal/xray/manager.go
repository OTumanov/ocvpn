// Package xray manages a single xray instance launched in its own process
// group so that Stop() can kill the whole group (including grandchildren)
// and reap it with cmd.Wait(), leaving no orphans or zombies.
package xray

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"
)

// stopGrace is how long Stop() waits after SIGTERM before escalating to
// SIGKILL. It is a var so tests can shorten it; production never changes it.
var stopGrace = 5 * time.Second

// tmpBase is the base directory for Start()'s temp config dir.
// It is a var so tests can force MkdirTemp to fail; production uses "".
var tmpBase string

// Process is a running xray instance in its own process group.
type Process struct {
	cmd    *exec.Cmd
	pgid   int
	tmpDir string

	SocksPort int // порт SOCKS5, из которого читался конфиг

	mu      sync.Mutex
	stopped bool
	waited  bool
	waitErr error
}

// Start launches `xray -c configPath` in its own process group
// (SysProcAttr{Setpgid: true}) and then dial-retrys 127.0.0.1:<socksPort>
// (read from the config file) until startup elapses.
// On success it returns a *Process; on failure it kills the group,
// removes the temp dir and returns an error.
// Bin — путь к бинарю xray (переопределяется из --xray/env XRAY_BIN).
var Bin = "xray"

func Start(ctx context.Context, configPath string, startup time.Duration) (*Process, error) {
	if startup <= 0 {
		return nil, errors.New("startup: must be > 0")
	}

	port, err := socksPortFromConfig(configPath)
	if err != nil {
		return nil, err
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))

	tmpDir, err := os.MkdirTemp(tmpBase, "xray-proc-*")
	if err != nil {
		return nil, fmt.Errorf("tmpdir: %w", err)
	}

	cmd := exec.CommandContext(ctx, Bin, "-c", configPath)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	xlog := filepath.Join(tmpDir, "xray.log")
	if f, ferr := os.Create(xlog); ferr == nil {
		cmd.Stdout = f
		cmd.Stderr = f
		defer f.Close()
	}

	if err := cmd.Start(); err != nil {
		os.RemoveAll(tmpDir)
		return nil, fmt.Errorf("start xray: %w", err)
	}

	p := &Process{cmd: cmd, pgid: cmd.Process.Pid, tmpDir: tmpDir, SocksPort: port}

	if err := waitReady(ctx, addr, startup); err != nil {
		p.stop(ctx.Err())
		return nil, fmt.Errorf("start xray: %w (log %s): %s", err, xlog, readTail(xlog, 800))
	}
	return p, nil
}

// Stop kills the whole process group (SIGTERM, then SIGKILL after a grace
// timeout), reaps the process with cmd.Wait() and removes the temp dir.
// Idempotent: repeated calls return the same result and do nothing else.
func (p *Process) Stop() error {
	p.mu.Lock()
	if p.stopped {
		err := normalizeWaitErr(p.waitErr)
		p.mu.Unlock()
		return err
	}
	p.stopped = true
	pgid := p.pgid
	cmd := p.cmd
	tmpDir := p.tmpDir
	p.mu.Unlock()

	if pgid > 0 {
		_ = syscall.Kill(-pgid, syscall.SIGTERM)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.mu.Lock()
		p.waitErr = cmd.Wait()
		p.waited = true
		p.mu.Unlock()
	}()
	select {
	case <-done:
	case <-time.After(stopGrace):
		if pgid > 0 {
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
		}
		<-done
	}

	p.mu.Lock()
	err := normalizeWaitErr(p.waitErr)
	p.waitErr = err
	p.mu.Unlock()

	if tmpDir != "" {
		os.RemoveAll(tmpDir)
		p.mu.Lock()
		p.tmpDir = ""
		p.mu.Unlock()
	}
	return err
}

// normalizeWaitErr maps a self-inflicted group termination (SIGTERM/SIGKILL)
// to nil, since stopping is intentional. Any other error surfaces as-is.
func normalizeWaitErr(err error) error {
	if err == nil {
		return nil
	}
	if ee, ok := err.(*exec.ExitError); ok {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			if sig := ws.Signal(); sig == syscall.SIGTERM || sig == syscall.SIGKILL {
				return nil
			}
		}
	}
	return err
}

// Wait returns the stored wait error. Idempotent. If Stop was not called,
// it waits for the process directly.
func (p *Process) Wait() error {
	p.mu.Lock()
	if p.stopped {
		err := p.waitErr
		p.mu.Unlock()
		return err
	}
	cmd := p.cmd
	p.mu.Unlock()

	if cmd != nil {
		p.mu.Lock()
		p.waitErr = cmd.Wait()
		p.waited = true
		p.stopped = true
		p.mu.Unlock()
	}
	p.mu.Lock()
	err := p.waitErr
	p.mu.Unlock()
	return err
}

// stop kills the group and reaps; used on Start failure. ctxErr is surfaced.
func (p *Process) stop(ctxErr error) error {
	if p.cmd == nil || p.cmd.Process == nil {
		if p.tmpDir != "" {
			os.RemoveAll(p.tmpDir)
			p.tmpDir = ""
		}
		return ctxErr
	}
	pgid := p.cmd.Process.Pid
	if pgid > 0 {
		_ = syscall.Kill(-pgid, syscall.SIGTERM)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.mu.Lock()
		p.waitErr = p.cmd.Wait()
		p.waited = true
		p.mu.Unlock()
	}()
	select {
	case <-done:
	case <-time.After(stopGrace):
		if pgid > 0 {
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
		}
		<-done
	}
	p.mu.Lock()
	err := p.waitErr
	p.stopped = true
	p.mu.Unlock()

	if p.tmpDir != "" {
		os.RemoveAll(p.tmpDir)
		p.tmpDir = ""
	}
	if ctxErr != nil {
		return ctxErr
	}
	return err
}

// socksPortFromConfig reads the SOCKS listen port from a JSON config file.
// It looks for inbounds[].port where protocol == "socks".
func socksPortFromConfig(path string) (int, error) {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return 0, fmt.Errorf("read config %s: %w", path, err)
	}
	var raw struct {
		Inbounds []struct {
			Protocol string `json:"protocol"`
			Port     int    `json:"port"`
		} `json:"inbounds"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return 0, fmt.Errorf("parse config %s: %w", path, err)
	}
	for _, ib := range raw.Inbounds {
		if ib.Protocol == "socks" && ib.Port > 0 && ib.Port <= 65535 {
			return ib.Port, nil
		}
	}
	return 0, fmt.Errorf("config %s: no SOCKS inbound port found", path)
}

// waitReady dial-retrys addr until it accepts or startup elapses / ctx is
// cancelled. Per-attempt dial timeout is short so the overall bound is
// dominated by startup, not by a single hanging connect.
func waitReady(ctx context.Context, addr string, startup time.Duration) error {
	deadline := time.Now().Add(startup)
	var lastErr error
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		conn, err := net.DialTimeout("tcp", addr, 25*time.Millisecond)
		if err == nil {
			conn.Close()
			return nil
		}
		lastErr = err
		if time.Now().After(deadline) {
			return fmt.Errorf("readiness: xray did not accept %s within %v (last: %v)", addr, startup, lastErr)
		}
		time.Sleep(15 * time.Millisecond)
	}
}

// readTail возвращает последние n байт файла (для сообщения об ошибке xray).
func readTail(path string, n int) string {
	b, err := os.ReadFile(path)
	if err != nil || len(b) == 0 {
		return ""
	}
	if len(b) > n {
		b = b[len(b)-n:]
	}
	return string(b)
}
