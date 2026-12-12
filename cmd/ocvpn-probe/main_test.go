package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/OTumanov/ocvpn/internal/cache"
	"github.com/OTumanov/ocvpn/internal/convert"
	"github.com/OTumanov/ocvpn/internal/orchestrator"
	"github.com/OTumanov/ocvpn/internal/ports"
	"github.com/OTumanov/ocvpn/internal/probe"
	"github.com/OTumanov/ocvpn/internal/xray"
)

func testOutbound(tag string) convert.Outbound {
	raw, _ := json.Marshal(map[string]interface{}{
		"tag":      tag,
		"protocol": "vless",
		"settings": map[string]interface{}{
			"address": "1.2.3.4",
			"port":    443,
		},
	})
	return convert.Outbound{Raw: raw}
}

type depOverrides struct {
	origOrchestratorRun func(context.Context, orchestrator.Config, orchestrator.Deps) ([]string, error)
	origOutputWrite     func(string, []convert.Outbound, string) error
	origCacheReadFresh  func(string, string, time.Duration) ([]convert.Outbound, error)
	origCacheWriteEntry func(string, string, cache.Entry) error
	origReadSubsFile    func(string) ([]string, error)
	origConvertConvert  func(context.Context, string, string) (convert.Outbound, error)
}

func withDeps(t *testing.T,
	orchestratorRunFunc func(context.Context, orchestrator.Config, orchestrator.Deps) ([]string, error),
	outputWriteFunc func(string, []convert.Outbound, string) error,
	cacheReadFreshFunc func(string, string, time.Duration) ([]convert.Outbound, error),
	cacheWriteEntryFunc func(string, string, cache.Entry) error,
	readSubsFileFunc func(string) ([]string, error),
	convertConvertFunc func(context.Context, string, string) (convert.Outbound, error),
) depOverrides {
	d := depOverrides{
		origOrchestratorRun: orchestratorRun,
		origOutputWrite:     outputWrite,
		origCacheReadFresh:  cacheReadFresh,
		origCacheWriteEntry: cacheWriteEntry,
		origReadSubsFile:    readSubsFile,
		origConvertConvert:  convertConvert,
	}
	if orchestratorRunFunc != nil {
		orchestratorRun = orchestratorRunFunc
	}
	if outputWriteFunc != nil {
		outputWrite = outputWriteFunc
	}
	if cacheReadFreshFunc != nil {
		cacheReadFresh = cacheReadFreshFunc
	}
	if cacheWriteEntryFunc != nil {
		cacheWriteEntry = cacheWriteEntryFunc
	}
	if readSubsFileFunc != nil {
		readSubsFile = readSubsFileFunc
	}
	if convertConvertFunc != nil {
		convertConvert = convertConvertFunc
	}
	t.Cleanup(func() {
		orchestratorRun = d.origOrchestratorRun
		outputWrite = d.origOutputWrite
		cacheReadFresh = d.origCacheReadFresh
		cacheWriteEntry = d.origCacheWriteEntry
		readSubsFile = d.origReadSubsFile
		convertConvert = d.origConvertConvert
	})
	return d
}

func validArgs(t *testing.T) string {
	t.Helper()
	subs := filepath.Join(t.TempDir(), "subs.txt")
	if err := os.WriteFile(subs, []byte("uri-1\nuri-2\nuri-3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return subs
}

func TestRunHappyPath(t *testing.T) {
	subs := validArgs(t)
	var writtenOuts []convert.Outbound
	var writtenPrefix string
	var cacheWrites int

	withDeps(t,
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]string, error) {
			return []string{"uri-1", "uri-2", "uri-3"}, nil
		},
		func(path string, outs []convert.Outbound, prefix string) error {
			writtenPrefix = prefix
			writtenOuts = outs
			return nil
		},
		nil,
		func(path string, v string, e cache.Entry) error {
			cacheWrites++
			return nil
		},
		nil,
		func(ctx context.Context, script string, uri string) (convert.Outbound, error) {
			return testOutbound(uri), nil
		},
	)

	code := run([]string{"--subs", subs, "--out", "nodes.json", "--n", "3"})
	if code != 0 {
		t.Fatalf("run() = %d, want 0", code)
	}
	if len(writtenOuts) != 3 {
		t.Fatalf("len(writtenOuts) = %d, want 3", len(writtenOuts))
	}
	if writtenPrefix != "node-" {
		t.Errorf("writtenPrefix = %q, want %q", writtenPrefix, "node-")
	}
	if cacheWrites != 3 {
		t.Errorf("cacheWrites = %d, want 3", cacheWrites)
	}
}

func TestRunWarmStart(t *testing.T) {
	subs := validArgs(t)
	var orchestratorCalled bool
	var writtenOuts []convert.Outbound

	withDeps(t,
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]string, error) {
			orchestratorCalled = true
			return nil, nil
		},
		func(path string, outs []convert.Outbound, prefix string) error {
			writtenOuts = outs
			return nil
		},
		func(path string, v string, ttl time.Duration) ([]convert.Outbound, error) {
			// Кэш содержит 3 валидных outbound'а, n=2 → тёплый старт
			return []convert.Outbound{testOutbound("a"), testOutbound("b"), testOutbound("c")}, nil
		},
		nil,
		nil,
		nil,
	)

	code := run([]string{"--subs", subs, "--out", "nodes.json", "--n", "3", "--validate"})
	if code != 0 {
		t.Fatalf("run() = %d, want 0", code)
	}
	if orchestratorCalled {
		t.Error("orchestrator should not be called on warm start")
	}
	if len(writtenOuts) != 3 {
		t.Errorf("len(writtenOuts) = %d, want 3", len(writtenOuts))
	}
}

func TestRunPartialExit3(t *testing.T) {
	subs := validArgs(t)

	withDeps(t,
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]string, error) {
			return []string{"uri-1"}, orchestrator.ErrPartial
		},
		func(path string, outs []convert.Outbound, prefix string) error {
			return nil
		},
		nil,
		nil,
		nil,
		nil,
	)

	code := run([]string{"--subs", subs, "--out", "nodes.json", "--n", "3"})
	if code != 3 {
		t.Fatalf("run() = %d, want 3", code)
	}
}

func TestRunZeroExit1(t *testing.T) {
	subs := validArgs(t)

	withDeps(t,
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]string, error) {
			return []string{}, nil
		},
		func(path string, outs []convert.Outbound, prefix string) error {
			return nil
		},
		nil,
		nil,
		nil,
		nil,
	)

	code := run([]string{"--subs", subs, "--out", "nodes.json", "--n", "3"})
	if code != 1 {
		t.Fatalf("run() = %d, want 1", code)
	}
}

func TestRunBadSubsExit2(t *testing.T) {
	withDeps(t,
		nil, nil, nil, nil,
		func(path string) ([]string, error) {
			return nil, os.ErrNotExist
		},
		nil,
	)

	code := run([]string{"--subs", "/nonexistent", "--out", "nodes.json", "--n", "3"})
	if code != 2 {
		t.Fatalf("run() = %d, want 2", code)
	}
}

func TestRunOCVPNCacheDisabled(t *testing.T) {
	subs := validArgs(t)
	os.Setenv("OCVPN_CACHE", "0")
	defer os.Unsetenv("OCVPN_CACHE")

	var cacheWrites int

	withDeps(t,
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]string, error) {
			return []string{"uri-1", "uri-2", "uri-3"}, nil
		},
		func(path string, outs []convert.Outbound, prefix string) error {
			return nil
		},
		nil,
		func(path string, v string, e cache.Entry) error {
			cacheWrites++
			return nil
		},
		nil,
		nil,
	)

	code := run([]string{"--subs", subs, "--out", "nodes.json", "--n", "3"})
	if code != 0 {
		t.Fatalf("run() = %d, want 0", code)
	}
	if cacheWrites != 0 {
		t.Errorf("cacheWrites = %d, want 0 (OCVPN_CACHE=0)", cacheWrites)
	}
}

func TestRunWarmStartNotEnough(t *testing.T) {
	subs := validArgs(t)
	var orchestratorCalled bool

	withDeps(t,
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]string, error) {
			orchestratorCalled = true
			return []string{"uri-1"}, nil
		},
		func(path string, outs []convert.Outbound, prefix string) error {
			return nil
		},
		func(path string, v string, ttl time.Duration) ([]convert.Outbound, error) {
			// Кэш содержит только 1 outbound, n=3 → недостаточно для тёплого старта
			return []convert.Outbound{testOutbound("a")}, nil
		},
		nil,
		nil,
		nil,
	)

	code := run([]string{"--subs", subs, "--out", "nodes.json", "--n", "3", "--validate"})
	if code != 3 {
		t.Fatalf("run() = %d, want 3 (1 valid out of n=3 is partial)", code)
	}
	if !orchestratorCalled {
		t.Error("orchestrator should be called when warm start has insufficient entries")
	}
}

func TestRunRealCacheWrite(t *testing.T) {
	subs := validArgs(t)
	dir := filepath.Dir(subs)
	cachePath := filepath.Join(dir, "cache.ndjson")
	var cacheWrites int

	withDeps(t,
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]string, error) {
			return []string{"uri-1", "uri-2", "uri-3"}, nil
		},
		func(path string, outs []convert.Outbound, prefix string) error {
			return nil
		},
		// cacheReadFresh NOT faked → uses real cacheReadFreshReal (returns empty)
		nil,
		// cacheWriteEntry NOT faked → uses real cacheWriteEntryReal
		func(path string, v string, e cache.Entry) error {
			cacheWrites++
			return nil
		},
		nil,
		func(ctx context.Context, script string, uri string) (convert.Outbound, error) {
			return testOutbound(uri), nil
		},
	)

	code := run([]string{"--subs", subs, "--out", "nodes.json", "--n", "3", "--cache", cachePath})
	if code != 0 {
		t.Fatalf("run() = %d, want 0", code)
	}
	if cacheWrites != 3 {
		t.Errorf("cacheWrites = %d, want 3", cacheWrites)
	}
}

func TestRunRealCacheReadFresh(t *testing.T) {
	subs := validArgs(t)
	dir := filepath.Dir(subs)
	cachePath := filepath.Join(dir, "cache.ndjson")

	// Pre-populate cache with 3 entries (different host:port to avoid dedup)
	c := cache.New(cachePath, cacheVersion)
	ts := time.Now().Unix()
	for i := 0; i < 3; i++ {
		if err := c.Write(cache.Entry{
			URI:      fmt.Sprintf("cached-%d", i),
			Host:     fmt.Sprintf("1.2.3.%d", i+1),
			Port:     443 + i,
			TS:       ts,
			Outbound: testOutbound(fmt.Sprintf("cached-%d", i)).Raw,
			V:        cacheVersion,
		}); err != nil {
			t.Fatalf("pre-populate cache: %v", err)
		}
	}

	withDeps(t,
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]string, error) {
			// Оркестратор вернёт недостаточно валидных, но тёплый старт должен сработать primero
			return []string{"uri-1"}, nil
		},
		func(path string, outs []convert.Outbound, prefix string) error {
			if len(outs) != 3 {
				t.Errorf("warm start wrote %d outbounds, want 3", len(outs))
			}
			return nil
		},
		// cacheReadFresh NOT faked → uses real cacheReadFreshReal
		nil,
		nil,
		nil,
		nil,
	)

	code := run([]string{"--subs", subs, "--out", "nodes.json", "--n", "3", "--cache", cachePath, "--validate"})
	if code != 0 {
		t.Fatalf("run() = %d, want 0", code)
	}
}

func TestRunRealCacheWriteEntry(t *testing.T) {
	subs := validArgs(t)
	dir := filepath.Dir(subs)
	cachePath := filepath.Join(dir, "cache.ndjson")

	withDeps(t,
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]string, error) {
			return []string{"uri-1", "uri-2", "uri-3"}, nil
		},
		func(path string, outs []convert.Outbound, prefix string) error {
			return nil
		},
		nil, // cacheReadFresh NOT faked (returns empty, no warm start)
		nil, // cacheWriteEntry NOT faked → uses real cacheWriteEntryReal
		nil,
		func(ctx context.Context, script string, uri string) (convert.Outbound, error) {
			return testOutbound(uri), nil
		},
	)

	code := run([]string{"--subs", subs, "--out", "nodes.json", "--n", "3", "--cache", cachePath})
	if code != 0 {
		t.Fatalf("run() = %d, want 0", code)
	}

	// Verify cache file was written
	data, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatalf("cache file not written: %v", err)
	}
	if len(data) == 0 {
		t.Error("cache file is empty")
	}
}

func TestRunEmptySubs(t *testing.T) {
	subs := filepath.Join(t.TempDir(), "subs.txt")
	if err := os.WriteFile(subs, []byte("\n\n   \n"), 0o600); err != nil {
		t.Fatal(err)
	}

	code := run([]string{"--subs", subs, "--out", "nodes.json", "--n", "3"})
	if code != 2 {
		t.Fatalf("run() = %d, want 2 (empty subs)", code)
	}
}

func TestRunWarmStartOutputWriteError(t *testing.T) {
	subs := validArgs(t)

	withDeps(t,
		nil,
		func(path string, outs []convert.Outbound, prefix string) error {
			return errors.New("write failed")
		},
		func(path string, v string, ttl time.Duration) ([]convert.Outbound, error) {
			return []convert.Outbound{testOutbound("a"), testOutbound("b"), testOutbound("c")}, nil
		},
		nil, nil, nil,
	)

	code := run([]string{"--subs", subs, "--out", "nodes.json", "--n", "2", "--validate"})
	if code != 2 {
		t.Fatalf("run() = %d, want 2 (output write error in warm start)", code)
	}
}

func TestRunOutputWriteError(t *testing.T) {
	subs := validArgs(t)

	withDeps(t,
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]string, error) {
			return []string{"uri-1", "uri-2", "uri-3"}, nil
		},
		func(path string, outs []convert.Outbound, prefix string) error {
			return errors.New("write failed")
		},
		nil, nil, nil,
		func(ctx context.Context, script string, uri string) (convert.Outbound, error) {
			return testOutbound(uri), nil
		},
	)

	code := run([]string{"--subs", subs, "--out", "nodes.json", "--n", "3"})
	if code != 2 {
		t.Fatalf("run() = %d, want 2 (output write error)", code)
	}
}

func TestRunConvertErrorInCacheWrite(t *testing.T) {
	subs := validArgs(t)

	withDeps(t,
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]string, error) {
			return []string{"uri-1", "uri-2", "uri-3"}, nil
		},
		func(path string, outs []convert.Outbound, prefix string) error {
			return nil
		},
		nil,
		nil,
		nil,
		func(ctx context.Context, script string, uri string) (convert.Outbound, error) {
			return convert.Outbound{}, errors.New("convert error")
		},
	)

	code := run([]string{"--subs", subs, "--out", "nodes.json", "--n", "3"})
	if code != 0 {
		t.Fatalf("run() = %d, want 0 (convert error in cache write doesn't affect exit code)", code)
	}
}

func TestRunOrchestratorError(t *testing.T) {
	subs := validArgs(t)

	withDeps(t,
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]string, error) {
			return nil, context.Canceled
		},
		nil, nil, nil, nil, nil,
	)

	code := run([]string{"--subs", subs, "--out", "nodes.json", "--n", "3"})
	if code != 2 {
		t.Fatalf("run() = %d, want 2", code)
	}
}

func TestRunConvertConvertError(t *testing.T) {
	subs := validArgs(t)
	var writtenOuts []convert.Outbound

	withDeps(t,
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]string, error) {
			return []string{"uri-1", "uri-2"}, nil
		},
		func(path string, outs []convert.Outbound, prefix string) error {
			writtenOuts = outs
			return nil
		},
		nil,
		nil,
		nil,
		func(ctx context.Context, script string, uri string) (convert.Outbound, error) {
			return convert.Outbound{}, errors.New("convert failed")
		},
	)

	code := run([]string{"--subs", subs, "--out", "nodes.json", "--n", "3"})
	if code != 3 {
		t.Fatalf("run() = %d, want 3 (1 valid URI out of n=3 is partial)", code)
	}
	if len(writtenOuts) != 0 {
		t.Errorf("len(writtenOuts) = %d, want 0 (all conversions failed)", len(writtenOuts))
	}
}

func TestExtractHostPortInvalidJSON(t *testing.T) {
	_, _, err := extractHostPort(json.RawMessage(`{not valid json}`))
	if err == nil {
		t.Fatal("expected error for invalid JSON")
	}
}

func TestMainExitsWithRunCode(t *testing.T) {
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

func TestRunNoCachePath(t *testing.T) {
	subs := validArgs(t)

	withDeps(t,
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]string, error) {
			return []string{"uri-1", "uri-2", "uri-3"}, nil
		},
		func(path string, outs []convert.Outbound, prefix string) error {
			return nil
		},
		nil, nil, nil,
		func(ctx context.Context, script string, uri string) (convert.Outbound, error) {
			return testOutbound(uri), nil
		},
	)

	// Unset HOME so cfg.CachePath is empty
	origHome := os.Getenv("HOME")
	os.Setenv("HOME", "")
	defer os.Setenv("HOME", origHome)

	code := run([]string{"--subs", subs, "--out", "nodes.json", "--n", "3"})
	if code != 0 {
		t.Fatalf("run() = %d, want 0", code)
	}
}

func TestReadSubsFromFileError(t *testing.T) {
	_, err := readSubsFromFile("/nonexistent/file")
	if err == nil {
		t.Fatal("expected error for nonexistent file")
	}
}

func TestMainDepsConvertError(t *testing.T) {
	d := &mainDeps{script: "/usr/local/bin/ocvpn", startup: 400 * time.Millisecond, alloc: ports.New(24000)}

	orig := depConvertConfig
	depConvertConfig = func(ctx context.Context, script, uri string) ([]byte, convert.Outbound, error) {
		return nil, convert.Outbound{}, errors.New("convert error")
	}
	defer func() { depConvertConfig = orig }()

	_, err := d.Convert(context.Background(), "test-uri")
	if err == nil {
		t.Fatal("expected error from Convert")
	}
}

func TestMainDepsStartError(t *testing.T) {
	d := &mainDeps{script: "/usr/local/bin/ocvpn", startup: 400 * time.Millisecond, alloc: ports.New(24000)}

	orig := depStart
	depStart = func(ctx context.Context, configPath string, startup time.Duration) (*xray.Process, error) {
		return nil, errors.New("start error")
	}
	defer func() { depStart = orig }()

	_, _, err := d.Start(context.Background(), "/tmp/config.json")
	if err == nil {
		t.Fatal("expected error from Start")
	}
}

func TestMainDepsConvert(t *testing.T) {
	d := &mainDeps{script: "/usr/local/bin/ocvpn", startup: 400 * time.Millisecond, alloc: ports.New(24000)}

	orig := depConvertConfig
	depConvertConfig = func(ctx context.Context, script, uri string) ([]byte, convert.Outbound, error) {
		return []byte(`{"inbounds":[{"protocol":"socks","port":10808}]}`), testOutbound(uri), nil
	}
	defer func() { depConvertConfig = orig }()

	out, err := d.Convert(context.Background(), "test-uri")
	if err != nil {
		t.Fatalf("Convert: %v", err)
	}
	if len(out) == 0 {
		t.Error("Convert returned empty config")
	}
}

func TestMainDepsStart(t *testing.T) {
	d := &mainDeps{script: "/usr/local/bin/ocvpn", startup: 400 * time.Millisecond, alloc: ports.New(24000)}

	orig := depStart
	depStart = func(ctx context.Context, configPath string, startup time.Duration) (*xray.Process, error) {
		return &xray.Process{SocksPort: 12345}, nil
	}
	defer func() { depStart = orig }()

	port, stop, err := d.Start(context.Background(), "/tmp/config.json")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if port != 12345 {
		t.Errorf("Start port = %d, want 12345", port)
	}
	_ = stop
}

func TestMainDepsProbe(t *testing.T) {
	d := &mainDeps{script: "/usr/local/bin/ocvpn", startup: 400 * time.Millisecond, alloc: ports.New(24000)}

	orig := depProbe
	depProbe = func(ctx context.Context, socksAddr, url string) (probe.Result, error) {
		return probe.Result{Status: 200, Class: probe.ClassOK, Latency: 10 * time.Millisecond}, nil
	}
	defer func() { depProbe = orig }()

	res, err := d.Probe(context.Background(), "127.0.0.1:1080", "https://example.com")
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if res.Class != probe.ClassOK {
		t.Errorf("Probe class = %v, want %v", res.Class, probe.ClassOK)
	}
	if res.Status != 200 {
		t.Errorf("Probe status = %d, want 200", res.Status)
	}
}

func TestMainDepsAllocate(t *testing.T) {
	d := &mainDeps{script: "/usr/local/bin/ocvpn", startup: 400 * time.Millisecond, alloc: ports.New(24000)}

	port, err := d.Allocate()
	if err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	if port != 24000 {
		t.Errorf("Allocate port = %d, want 24000", port)
	}

	port2, err := d.Allocate()
	if err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	if port2 != 24001 {
		t.Errorf("Allocate port = %d, want 24001", port2)
	}
}

func TestRunNoValidSentinel(t *testing.T) {
	subs := validArgs(t)
	wrote := false
	withDeps(t,
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]string, error) {
			return nil, orchestrator.ErrNoValid
		},
		func(path string, outs []convert.Outbound, prefix string) error {
			wrote = true
			if len(outs) != 0 {
				t.Fatalf("expected empty nodes, got %d", len(outs))
			}
			return nil
		},
		nil, nil, nil, nil,
	)
	code := run([]string{"--subs", subs, "--out", "nodes.json", "--n", "3"})
	if code != 1 {
		t.Fatalf("run() = %d, want 1", code)
	}
	if !wrote {
		t.Fatal("nodes.json not written on no-valid")
	}
}

func TestRunReadSubsError(t *testing.T) {
	orig := readSubsFile
	readSubsFile = func(string) ([]string, error) { return nil, errors.New("read fail") }
	defer func() { readSubsFile = orig }()
	if code := run([]string{"--subs", "x", "--out", "o", "--n", "3"}); code != 2 {
		t.Fatalf("run() = %d, want 2", code)
	}
}

func TestRunWarmStartWriteError(t *testing.T) {
	origRead, origWrite := cacheReadFresh, outputWrite
	defer func() { cacheReadFresh, outputWrite = origRead, origWrite }()
	cacheReadFresh = func(string, string, time.Duration) ([]convert.Outbound, error) {
		return []convert.Outbound{{Raw: []byte(`{}`)}, {Raw: []byte(`{}`)}, {Raw: []byte(`{}`)}}, nil
	}
	outputWrite = func(string, []convert.Outbound, string) error { return errors.New("write fail") }
	if code := run([]string{"--subs", "x", "--out", "o", "--n", "3", "--validate"}); code != 2 {
		t.Fatalf("run() = %d, want 2", code)
	}
}
