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
	"github.com/OTumanov/ocvpn/internal/report"
	"github.com/OTumanov/ocvpn/internal/xray"
)

func testOutbound(tag string) convert.Outbound {
	raw, _ := json.Marshal(map[string]interface{}{
		"tag":      tag,
		"protocol": "vless",
		"settings": map[string]interface{}{
			"address": "198.51.100.10",
			"port":    443,
			"id":      "11111111-2222-3333-4444-555555555555",
		},
	})
	return convert.Outbound{Raw: raw}
}

type depOverrides struct {
	origOrchestratorRun func(context.Context, orchestrator.Config, orchestrator.Deps) ([]orchestrator.Outcome, error)
	origOutputWrite     func(string, []convert.Outbound, string) error
	origCacheReadFresh  func(string, string, time.Duration, int) ([]convert.Outbound, error)
	origCacheWriteEntry func(string, string, cache.Entry) error
	origReadSubsFile    func(string) ([]string, error)
	origConvertConvert  func(context.Context, string, string) (convert.Outbound, error)
	origReportWrite     func(string, []report.Entry) error
}

func withDeps(t *testing.T,
	orchestratorRunFunc func(context.Context, orchestrator.Config, orchestrator.Deps) ([]orchestrator.Outcome, error),
	outputWriteFunc func(string, []convert.Outbound, string) error,
	cacheReadFreshFunc func(string, string, time.Duration, int) ([]convert.Outbound, error),
	cacheWriteEntryFunc func(string, string, cache.Entry) error,
	readSubsFileFunc func(string) ([]string, error),
	convertConvertFunc func(context.Context, string, string) (convert.Outbound, error),
	reportWriteFunc func(string, []report.Entry) error,
) depOverrides {
	d := depOverrides{
		origOrchestratorRun: orchestratorRun,
		origOutputWrite:     outputWrite,
		origCacheReadFresh:  cacheReadFresh,
		origCacheWriteEntry: cacheWriteEntry,
		origReadSubsFile:    readSubsFile,
		origConvertConvert:  convertConvert,
		origReportWrite:     reportWrite,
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
	if reportWriteFunc != nil {
		reportWrite = reportWriteFunc
	}
	t.Cleanup(func() {
		orchestratorRun = d.origOrchestratorRun
		outputWrite = d.origOutputWrite
		cacheReadFresh = d.origCacheReadFresh
		cacheWriteEntry = d.origCacheWriteEntry
		readSubsFile = d.origReadSubsFile
		convertConvert = d.origConvertConvert
		reportWrite = d.origReportWrite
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
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]orchestrator.Outcome, error) {
			return []orchestrator.Outcome{{URI: "uri-1", Class: probe.ClassOK}, {URI: "uri-2", Class: probe.ClassOK}, {URI: "uri-3", Class: probe.ClassOK}}, nil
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
		nil,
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

func TestRunReportWrite(t *testing.T) {
	subs := validArgs(t)
	var reportEntries []report.Entry

	withDeps(t,
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]orchestrator.Outcome, error) {
			return []orchestrator.Outcome{
				{URI: "uri-1", Class: probe.ClassOK, Reason: "ok"},
				{URI: "uri-2", Class: probe.ClassDead, Reason: "dead"},
				{URI: "uri-3", Class: probe.ClassBlockedCountry, Reason: "blocked_country"},
			}, nil
		},
		func(path string, outs []convert.Outbound, prefix string) error {
			return nil
		},
		nil,
		nil,
		nil,
		func(ctx context.Context, script string, uri string) (convert.Outbound, error) {
			return testOutbound(uri), nil
		},
		func(path string, entries []report.Entry) error {
			reportEntries = entries
			return nil
		},
	)

	code := run([]string{"--subs", subs, "--out", "nodes.json", "--n", "3", "--report", "report.json"})
	if code != 3 {
		t.Fatalf("run() = %d, want 3", code)
	}
	if len(reportEntries) != 3 {
		t.Fatalf("len(reportEntries) = %d, want 3", len(reportEntries))
	}
	if reportEntries[0].URI != "uri-1" || reportEntries[0].Reason != "ok" {
		t.Errorf("report[0] = %+v, want URI=uri-1 reason=ok", reportEntries[0])
	}
	if reportEntries[1].URI != "uri-2" || reportEntries[1].Reason != "dead" {
		t.Errorf("report[1] = %+v, want URI=uri-2 reason=dead", reportEntries[1])
	}
	if reportEntries[2].URI != "uri-3" || reportEntries[2].Reason != "blocked_country" {
		t.Errorf("report[2] = %+v, want URI=uri-3 reason=blocked_country", reportEntries[2])
	}
}

func TestRunNoReportWrite(t *testing.T) {
	subs := validArgs(t)
	var reportCalled bool

	withDeps(t,
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]orchestrator.Outcome, error) {
			return []orchestrator.Outcome{{URI: "uri-1", Class: probe.ClassOK}, {URI: "uri-2", Class: probe.ClassOK}, {URI: "uri-3", Class: probe.ClassOK}}, nil
		},
		func(path string, outs []convert.Outbound, prefix string) error {
			return nil
		},
		nil,
		nil,
		nil,
		func(ctx context.Context, script string, uri string) (convert.Outbound, error) {
			return testOutbound(uri), nil
		},
		func(path string, entries []report.Entry) error {
			reportCalled = true
			return nil
		},
	)

	code := run([]string{"--subs", subs, "--out", "nodes.json", "--n", "3"})
	if code != 0 {
		t.Fatalf("run() = %d, want 0", code)
	}
	if reportCalled {
		t.Error("report.Write should not be called when --report is empty")
	}
}

func TestRunWarmStart(t *testing.T) {
	subs := validArgs(t)
	var orchestratorCalled bool
	var writtenOuts []convert.Outbound

	withDeps(t,
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]orchestrator.Outcome, error) {
			orchestratorCalled = true
			return nil, nil
		},
		func(path string, outs []convert.Outbound, prefix string) error {
			writtenOuts = outs
			return nil
		},
		func(path string, v string, ttl time.Duration, n int) ([]convert.Outbound, error) {
			// Кэш содержит 3 валидных outbound'а, n=2 → тёплый старт
			return []convert.Outbound{testOutbound("a"), testOutbound("b"), testOutbound("c")}, nil
		},
		nil,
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
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]orchestrator.Outcome, error) {
			return []orchestrator.Outcome{{URI: "uri-1"}}, orchestrator.ErrPartial
		},
		func(path string, outs []convert.Outbound, prefix string) error {
			return nil
		},
		nil,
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
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]orchestrator.Outcome, error) {
			return []orchestrator.Outcome{}, nil
		},
		func(path string, outs []convert.Outbound, prefix string) error {
			return nil
		},
		nil,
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
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]orchestrator.Outcome, error) {
			return []orchestrator.Outcome{{URI: "uri-1", Class: probe.ClassOK}, {URI: "uri-2", Class: probe.ClassOK}, {URI: "uri-3", Class: probe.ClassOK}}, nil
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
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]orchestrator.Outcome, error) {
			orchestratorCalled = true
			return []orchestrator.Outcome{{URI: "uri-1", Class: probe.ClassOK}}, nil
		},
		func(path string, outs []convert.Outbound, prefix string) error {
			return nil
		},
		func(path string, v string, ttl time.Duration, n int) ([]convert.Outbound, error) {
			// Кэш содержит только 1 outbound, n=3 → недостаточно для тёплого старта
			return []convert.Outbound{testOutbound("a")}, nil
		},
		nil,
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
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]orchestrator.Outcome, error) {
			return []orchestrator.Outcome{{URI: "uri-1", Class: probe.ClassOK}, {URI: "uri-2", Class: probe.ClassOK}, {URI: "uri-3", Class: probe.ClassOK}}, nil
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
		nil,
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
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]orchestrator.Outcome, error) {
			// Оркестратор вернёт недостаточно валидных, но тёплый старт должен сработать primero
			return []orchestrator.Outcome{{URI: "uri-1"}}, nil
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
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]orchestrator.Outcome, error) {
			return []orchestrator.Outcome{{URI: "uri-1", Class: probe.ClassOK}, {URI: "uri-2", Class: probe.ClassOK}, {URI: "uri-3", Class: probe.ClassOK}}, nil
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
		nil,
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
		func(path string, v string, ttl time.Duration, n int) ([]convert.Outbound, error) {
			return []convert.Outbound{testOutbound("a"), testOutbound("b"), testOutbound("c")}, nil
		},
		nil, nil, nil,
		nil,
	)

	code := run([]string{"--subs", subs, "--out", "nodes.json", "--n", "2", "--validate"})
	if code != 2 {
		t.Fatalf("run() = %d, want 2 (output write error in warm start)", code)
	}
}

func TestRunOutputWriteError(t *testing.T) {
	subs := validArgs(t)

	withDeps(t,
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]orchestrator.Outcome, error) {
			return []orchestrator.Outcome{{URI: "uri-1", Class: probe.ClassOK}, {URI: "uri-2", Class: probe.ClassOK}, {URI: "uri-3", Class: probe.ClassOK}}, nil
		},
		func(path string, outs []convert.Outbound, prefix string) error {
			return errors.New("write failed")
		},
		nil, nil, nil,
		func(ctx context.Context, script string, uri string) (convert.Outbound, error) {
			return testOutbound(uri), nil
		},
		nil,
	)

	code := run([]string{"--subs", subs, "--out", "nodes.json", "--n", "3"})
	if code != 2 {
		t.Fatalf("run() = %d, want 2 (output write error)", code)
	}
}

func TestRunConvertErrorInCacheWrite(t *testing.T) {
	subs := validArgs(t)

	withDeps(t,
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]orchestrator.Outcome, error) {
			return []orchestrator.Outcome{{URI: "uri-1", Class: probe.ClassOK}, {URI: "uri-2", Class: probe.ClassOK}, {URI: "uri-3", Class: probe.ClassOK}}, nil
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
		nil,
	)

	code := run([]string{"--subs", subs, "--out", "nodes.json", "--n", "3"})
	if code != 0 {
		t.Fatalf("run() = %d, want 0 (convert error in cache write doesn't affect exit code)", code)
	}
}

func TestRunOrchestratorError(t *testing.T) {
	subs := validArgs(t)

	withDeps(t,
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]orchestrator.Outcome, error) {
			return nil, context.Canceled
		},
		nil, nil, nil, nil, nil,
		nil,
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
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]orchestrator.Outcome, error) {
			return []orchestrator.Outcome{{URI: "uri-1", Class: probe.ClassOK}, {URI: "uri-2", Class: probe.ClassOK}}, nil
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
		nil,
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
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]orchestrator.Outcome, error) {
			return []orchestrator.Outcome{{URI: "uri-1", Class: probe.ClassOK}, {URI: "uri-2", Class: probe.ClassOK}, {URI: "uri-3", Class: probe.ClassOK}}, nil
		},
		func(path string, outs []convert.Outbound, prefix string) error {
			return nil
		},
		nil, nil, nil,
		func(ctx context.Context, script string, uri string) (convert.Outbound, error) {
			return testOutbound(uri), nil
		},
		nil,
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
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]orchestrator.Outcome, error) {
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
		nil,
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
	cacheReadFresh = func(string, string, time.Duration, int) ([]convert.Outbound, error) {
		return []convert.Outbound{{Raw: []byte(`{}`)}, {Raw: []byte(`{}`)}, {Raw: []byte(`{}`)}}, nil
	}
	outputWrite = func(string, []convert.Outbound, string) error { return errors.New("write fail") }
	if code := run([]string{"--subs", "x", "--out", "o", "--n", "3", "--validate"}); code != 2 {
		t.Fatalf("run() = %d, want 2", code)
	}
}

func TestRunWarmStartReportWrite(t *testing.T) {
	subs := validArgs(t)
	var reportEntries []report.Entry

	withDeps(t,
		nil, // orchestratorRun NOT called (warm start)
		func(path string, outs []convert.Outbound, prefix string) error {
			return nil
		},
		func(path string, v string, ttl time.Duration, n int) ([]convert.Outbound, error) {
			return []convert.Outbound{testOutbound("a"), testOutbound("b"), testOutbound("c")}, nil
		},
		nil, nil, nil,
		func(path string, entries []report.Entry) error {
			reportEntries = entries
			return nil
		},
	)

	code := run([]string{"--subs", subs, "--out", "nodes.json", "--n", "3", "--validate", "--report", "report.json"})
	if code != 0 {
		t.Fatalf("run() = %d, want 0", code)
	}
	if len(reportEntries) != 3 {
		t.Fatalf("len(reportEntries) = %d, want 3", len(reportEntries))
	}
	for i, e := range reportEntries {
		if e.Reason != "ok" {
			t.Errorf("report[%d].reason = %q, want %q", i, e.Reason, "ok")
		}
	}
}

func TestRunWarmStartSelectsTopNByLatency(t *testing.T) {
	subs := validArgs(t)
	dir := filepath.Dir(subs)
	cachePath := filepath.Join(dir, "cache.ndjson")

	// Pre-populate the real cache: 5 usable entries with mixed latencies and
	// one broken entry with the best latency (port=0 → отфильтровывается).
	c := cache.New(cachePath, cacheVersion)
	ts := time.Now().Unix()
	mk := func(tag, addr string, port, lat int) cache.Entry {
		raw := fmt.Sprintf(`{"tag":%q,"protocol":"vless","settings":{"id":"id-%s","address":%q,"port":%d}}`, tag, tag, addr, port)
		return cache.Entry{
			URI:       "uri-" + tag,
			Host:      addr,
			Port:      port,
			TS:        ts,
			Outbound:  json.RawMessage(raw),
			LatencyMS: lat,
			V:         cacheVersion,
		}
	}
	for _, e := range []cache.Entry{
		mk("lat-300", "h1", 1001, 300),
		mk("lat-100", "h2", 1002, 100),
		mk("broken-fastest", "", 0, 10),
		mk("lat-50", "h4", 1004, 50),
		mk("lat-400", "h5", 1005, 400),
		mk("lat-200", "h3", 1003, 200),
	} {
		if err := c.Write(e); err != nil {
			t.Fatalf("pre-populate cache: %v", err)
		}
	}

	var written []convert.Outbound
	withDeps(t,
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]orchestrator.Outcome, error) {
			t.Error("orchestrator should not be called on warm start")
			return nil, nil
		},
		func(path string, outs []convert.Outbound, prefix string) error {
			written = outs
			return nil
		},
		nil, // cacheReadFresh NOT faked → реальный кэш
		nil,
		nil,
		nil,
		nil,
	)

	code := run([]string{"--subs", subs, "--out", filepath.Join(dir, "nodes.json"), "--n", "3", "--cache", cachePath, "--validate"})
	if code != 0 {
		t.Fatalf("run() = %d, want 0", code)
	}
	tags := make([]string, 0, len(written))
	for _, o := range written {
		var obj struct {
			Tag string `json:"tag"`
		}
		if err := json.Unmarshal(o.Raw, &obj); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		tags = append(tags, obj.Tag)
	}
	want := []string{"lat-50", "lat-100", "lat-200"}
	if len(tags) != len(want) {
		t.Fatalf("nodes.json outbounds = %v, want %v", tags, want)
	}
	for i := range want {
		if tags[i] != want[i] {
			t.Fatalf("nodes.json order = %v, want %v (top-N по latency, битая запись исключена)", tags, want)
		}
	}
}

func TestParseURIHostPortInvalid(t *testing.T) {
	// No scheme
	if _, _, err := parseURIHostPort("not-a-uri"); err == nil {
		t.Error("expected error for URI without scheme")
	}
	// No port
	if _, _, err := parseURIHostPort("http://example.com"); err == nil {
		t.Error("expected error for URI without port")
	}
	// Invalid port
	if _, _, err := parseURIHostPort("http://example.com:notaport"); err == nil {
		t.Error("expected error for URI with invalid port")
	}
	// IPv6
	h, p, err := parseURIHostPort("http://[::1]:443/path")
	if err != nil {
		t.Fatalf("unexpected error for IPv6 URI: %v", err)
	}
	if h != "::1" || p != 443 {
		t.Errorf("IPv6 parse: host=%q port=%d, want [::1] 443", h, p)
	}
}

func TestRunReportWithSkipped(t *testing.T) {
	subs := validArgs(t)
	var reportEntries []report.Entry

	// Orchestrator returns only 1 valid outcome out of 3 URIs (partial)
	withDeps(t,
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]orchestrator.Outcome, error) {
			return []orchestrator.Outcome{
				{URI: "uri-1", Class: probe.ClassOK, Reason: "ok"},
			}, orchestrator.ErrPartial
		},
		func(path string, outs []convert.Outbound, prefix string) error {
			return nil
		},
		nil, nil, nil,
		func(ctx context.Context, script string, uri string) (convert.Outbound, error) {
			return testOutbound(uri), nil
		},
		func(path string, entries []report.Entry) error {
			reportEntries = entries
			return nil
		},
	)

	code := run([]string{"--subs", subs, "--out", "nodes.json", "--n", "3", "--report", "report.json"})
	if code != 3 {
		t.Fatalf("run() = %d, want 3", code)
	}
	// Should have 3 entries: 1 ok + 2 skipped
	if len(reportEntries) != 3 {
		t.Fatalf("len(reportEntries) = %d, want 3", len(reportEntries))
	}
	reasons := make(map[string]bool)
	for _, e := range reportEntries {
		reasons[e.Reason] = true
	}
	if !reasons["ok"] {
		t.Error("expected 'ok' reason in report")
	}
	if !reasons["skipped"] {
		t.Error("expected 'skipped' reason in report")
	}
}

func TestOutcomesToReportEntriesParseError(t *testing.T) {
	// URIs without scheme cause parseURIHostPort to fail
	entries := outcomesToReportEntries([]orchestrator.Outcome{
		{URI: "not-a-uri", Class: probe.ClassOK, Reason: "ok"},
		{URI: "uri-2", Class: probe.ClassDead, Reason: "dead"},
	})
	if len(entries) != 2 {
		t.Fatalf("len(entries) = %d, want 2", len(entries))
	}
	if entries[0].Host != "" || entries[0].Port != 0 {
		t.Errorf("entries[0] host=%q port=%d, want empty 0", entries[0].Host, entries[0].Port)
	}
	if entries[1].Class != report.Class(probe.ClassDead) {
		t.Errorf("entries[1].class = %v, want dead", entries[1].Class)
	}
}

func TestRunReportWriteError(t *testing.T) {
	subs := validArgs(t)
	origReportWrite := reportWrite
	defer func() { reportWrite = origReportWrite }()
	reportWrite = func(string, []report.Entry) error { return errors.New("report write fail") }

	withDeps(t,
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]orchestrator.Outcome, error) {
			return []orchestrator.Outcome{{URI: "uri-1", Class: probe.ClassOK}}, nil
		},
		func(path string, outs []convert.Outbound, prefix string) error {
			return nil
		},
		nil, nil, nil,
		func(ctx context.Context, script string, uri string) (convert.Outbound, error) {
			return testOutbound(uri), nil
		},
		nil, // reportWrite already overridden above
	)

	code := run([]string{"--subs", subs, "--out", "nodes.json", "--n", "3", "--report", "report.json"})
	if code != 2 {
		t.Fatalf("run() = %d, want 2 (report write error)", code)
	}
}

func TestMainDepsProbeTimeout(t *testing.T) {
	orig := depProbe
	defer func() { depProbe = orig }()
	depProbe = func(ctx context.Context, socksAddr, url string) (probe.Result, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("probe ctx has no deadline")
		}
		return probe.Result{Class: probe.ClassDead}, nil
	}
	d := &mainDeps{timeout: 3 * time.Second}
	if _, err := d.Probe(context.Background(), "127.0.0.1:1", "http://x"); err != nil {
		t.Fatal(err)
	}
}

func TestMainDepsConvertTimeout(t *testing.T) {
	orig := depConvertConfig
	defer func() { depConvertConfig = orig }()
	depConvertConfig = func(ctx context.Context, script, uri string) ([]byte, convert.Outbound, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("convert ctx has no deadline")
		}
		return []byte("{}"), convert.Outbound{}, nil
	}
	d := &mainDeps{script: "/bin/echo"}
	if _, err := d.Convert(context.Background(), "vless://x@y:1"); err != nil {
		t.Fatal(err)
	}
}

func TestRunSetsXrayBin(t *testing.T) {
	origBin := xray.Bin
	defer func() { xray.Bin = origBin }()
	subs := validArgs(t)
	withDeps(t,
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]orchestrator.Outcome, error) {
			return nil, orchestrator.ErrNoValid
		},
		func(string, []convert.Outbound, string) error { return nil },
		nil, nil, nil, nil, nil,
	)
	code := run([]string{"--subs", subs, "--out", "nodes.json", "--n", "3", "--xray", "/tmp/custom-xray"})
	if code != 1 {
		t.Fatalf("run=%d, want 1", code)
	}
	if xray.Bin != "/tmp/custom-xray" {
		t.Fatalf("xray.Bin=%q, want /tmp/custom-xray", xray.Bin)
	}
}

// outboundTags извлекает поле tag из каждого outbound (тест-фикстура testOutbound
// кладёт URI в tag).
func outboundTags(t *testing.T, outs []convert.Outbound) []string {
	t.Helper()
	tags := make([]string, 0, len(outs))
	for _, o := range outs {
		var m map[string]interface{}
		if err := json.Unmarshal(o.Raw, &m); err != nil {
			t.Fatalf("unmarshal outbound: %v", err)
		}
		tag, _ := m["tag"].(string)
		tags = append(tags, tag)
	}
	return tags
}

func fiveOutcomesShuffled() []orchestrator.Outcome {
	return []orchestrator.Outcome{
		{URI: "uri-d", Class: probe.ClassOK, Latency: 400 * time.Millisecond},
		{URI: "uri-a", Class: probe.ClassOK, Latency: 100 * time.Millisecond},
		{URI: "uri-e", Class: probe.ClassOK, Latency: 500 * time.Millisecond},
		{URI: "uri-b", Class: probe.ClassOK, Latency: 200 * time.Millisecond},
		{URI: "uri-c", Class: probe.ClassOK, Latency: 300 * time.Millisecond},
	}
}

func TestRunLatencyRankingOrder(t *testing.T) {
	subs := validArgs(t)
	var writtenOuts []convert.Outbound

	withDeps(t,
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]orchestrator.Outcome, error) {
			return []orchestrator.Outcome{
				{URI: "uri-slow", Class: probe.ClassOK, Latency: 300 * time.Millisecond},
				{URI: "uri-fast", Class: probe.ClassOK, Latency: 50 * time.Millisecond},
				{URI: "uri-mid", Class: probe.ClassOK, Latency: 150 * time.Millisecond},
			}, nil
		},
		func(path string, outs []convert.Outbound, prefix string) error {
			writtenOuts = outs
			return nil
		},
		nil, nil, nil,
		func(ctx context.Context, script string, uri string) (convert.Outbound, error) {
			return testOutbound(uri), nil
		},
		nil,
	)

	code := run([]string{"--subs", subs, "--out", "nodes.json", "--n", "3"})
	if code != 0 {
		t.Fatalf("run() = %d, want 0", code)
	}
	got := outboundTags(t, writtenOuts)
	want := []string{"uri-fast", "uri-mid", "uri-slow"}
	if len(got) != len(want) {
		t.Fatalf("written = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("written = %v, want order %v (latency asc)", got, want)
		}
	}
}

func TestRunTrimsToN(t *testing.T) {
	subs := validArgs(t)
	var writtenOuts []convert.Outbound
	var cacheURIs []string

	withDeps(t,
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]orchestrator.Outcome, error) {
			return fiveOutcomesShuffled(), nil
		},
		func(path string, outs []convert.Outbound, prefix string) error {
			writtenOuts = outs
			return nil
		},
		nil,
		func(path string, v string, e cache.Entry) error {
			cacheURIs = append(cacheURIs, e.URI)
			return nil
		},
		nil,
		func(ctx context.Context, script string, uri string) (convert.Outbound, error) {
			return testOutbound(uri), nil
		},
		nil,
	)

	code := run([]string{"--subs", subs, "--out", "nodes.json", "--n", "3"})
	if code != 0 {
		t.Fatalf("run() = %d, want 0", code)
	}
	got := outboundTags(t, writtenOuts)
	want := []string{"uri-a", "uri-b", "uri-c"}
	if len(got) != len(want) {
		t.Fatalf("len(written) = %d, want exactly %d (наименьшие latency)", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("written = %v, want %v", got, want)
		}
	}
	if len(cacheURIs) != 3 {
		t.Fatalf("cache writes = %d, want 3 (только выбранные)", len(cacheURIs))
	}
	for i := range want {
		if cacheURIs[i] != want[i] {
			t.Fatalf("cache = %v, want %v (только выбранные, в порядке ранга)", cacheURIs, want)
		}
	}
}

func TestRunFewerThanN(t *testing.T) {
	subs := validArgs(t)
	var writtenOuts []convert.Outbound

	withDeps(t,
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]orchestrator.Outcome, error) {
			return []orchestrator.Outcome{
				{URI: "uri-slow", Class: probe.ClassOK, Latency: 300 * time.Millisecond},
				{URI: "uri-fast", Class: probe.ClassOK, Latency: 50 * time.Millisecond},
			}, nil
		},
		func(path string, outs []convert.Outbound, prefix string) error {
			writtenOuts = outs
			return nil
		},
		nil, nil, nil,
		func(ctx context.Context, script string, uri string) (convert.Outbound, error) {
			return testOutbound(uri), nil
		},
		nil,
	)

	code := run([]string{"--subs", subs, "--out", "nodes.json", "--n", "3"})
	if code != 3 {
		t.Fatalf("run() = %d, want 3 (2 из n=3 — частичный успех)", code)
	}
	got := outboundTags(t, writtenOuts)
	want := []string{"uri-fast", "uri-slow"}
	if len(got) != len(want) {
		t.Fatalf("len(written) = %d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("written = %v, want %v", got, want)
		}
	}
}

func TestRunTieBreakByURI(t *testing.T) {
	subs := validArgs(t)
	var writtenOuts []convert.Outbound

	withDeps(t,
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]orchestrator.Outcome, error) {
			return []orchestrator.Outcome{
				{URI: "uri-e", Class: probe.ClassOK, Latency: 100 * time.Millisecond},
				{URI: "uri-c", Class: probe.ClassOK, Latency: 100 * time.Millisecond},
				{URI: "uri-a", Class: probe.ClassOK, Latency: 100 * time.Millisecond},
				{URI: "uri-d", Class: probe.ClassOK, Latency: 100 * time.Millisecond},
				{URI: "uri-b", Class: probe.ClassOK, Latency: 100 * time.Millisecond},
			}, nil
		},
		func(path string, outs []convert.Outbound, prefix string) error {
			writtenOuts = outs
			return nil
		},
		nil, nil, nil,
		func(ctx context.Context, script string, uri string) (convert.Outbound, error) {
			return testOutbound(uri), nil
		},
		nil,
	)

	code := run([]string{"--subs", subs, "--out", "nodes.json", "--n", "3"})
	if code != 0 {
		t.Fatalf("run() = %d, want 0 (5 валидных ≥ n=3)", code)
	}
	got := outboundTags(t, writtenOuts)
	want := []string{"uri-a", "uri-b", "uri-c"}
	if len(got) != len(want) {
		t.Fatalf("len(written) = %d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("written = %v, want %v (tie-break по URI)", got, want)
		}
	}
}

func TestRunNodesJSONTagsInRankOrder(t *testing.T) {
	subs := validArgs(t)
	outPath := filepath.Join(t.TempDir(), "nodes.json")

	withDeps(t,
		func(ctx context.Context, cfg orchestrator.Config, deps orchestrator.Deps) ([]orchestrator.Outcome, error) {
			return fiveOutcomesShuffled(), nil
		},
		nil, // outputWrite НЕ мокируем — пишем реальный nodes.json
		nil, nil, nil,
		func(ctx context.Context, script string, uri string) (convert.Outbound, error) {
			raw, err := json.Marshal(map[string]interface{}{
				"protocol": "vless",
				"settings": map[string]interface{}{
					"address": uri,
					"port":    443,
					"id":      "11111111-2222-3333-4444-555555555555",
				},
			})
			if err != nil {
				return convert.Outbound{}, err
			}
			return convert.Outbound{Raw: raw}, nil
		},
		nil,
	)

	code := run([]string{"--subs", subs, "--out", outPath, "--n", "3"})
	if code != 0 {
		t.Fatalf("run() = %d, want 0", code)
	}
	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read nodes.json: %v", err)
	}
	var nodes []struct {
		Tag      string `json:"tag"`
		Settings struct {
			Address string `json:"address"`
		} `json:"settings"`
	}
	if err := json.Unmarshal(data, &nodes); err != nil {
		t.Fatalf("unmarshal nodes.json: %v", err)
	}
	if len(nodes) != 3 {
		t.Fatalf("len(nodes) = %d, want ровно 3", len(nodes))
	}
	wantTags := []string{"node-1", "node-2", "node-3"}
	wantAddr := []string{"uri-a", "uri-b", "uri-c"} // Latency asc: 100, 200, 300
	for i := range wantTags {
		if nodes[i].Tag != wantTags[i] {
			t.Errorf("nodes[%d].tag = %q, want %q", i, nodes[i].Tag, wantTags[i])
		}
		if nodes[i].Settings.Address != wantAddr[i] {
			t.Errorf("nodes[%d].address = %q, want %q", i, nodes[i].Settings.Address, wantAddr[i])
		}
	}
}

func TestRunWarmStartTrimsToN(t *testing.T) {
	subs := validArgs(t)
	var writtenOuts []convert.Outbound
	cacheOuts := make([]convert.Outbound, 0, 5)
	for _, uri := range []string{"c1", "c2", "c3", "c4", "c5"} {
		cacheOuts = append(cacheOuts, testOutbound(uri))
	}

	withDeps(t,
		nil,
		func(path string, outs []convert.Outbound, prefix string) error {
			writtenOuts = outs
			return nil
		},
		func(path string, v string, ttl time.Duration, n int) ([]convert.Outbound, error) {
			return cacheOuts, nil
		},
		nil, nil, nil,
		nil,
	)

	code := run([]string{"--subs", subs, "--out", "nodes.json", "--n", "3", "--validate"})
	if code != 0 {
		t.Fatalf("run() = %d, want 0", code)
	}
	if len(writtenOuts) != 3 {
		t.Fatalf("len(written) = %d, want ровно 3 при 5 в кэше", len(writtenOuts))
	}
}

func TestFilterUsableOutboundsDropsFixtures(t *testing.T) {
	good := testOutbound("good")
	bad := convert.Outbound{Raw: []byte(`{"protocol":"vless","settings":{"address":"1.2.3.4","port":443}}`)}
	broken := convert.Outbound{Raw: []byte(`{`)}
	got := filterUsableOutbounds([]convert.Outbound{good, bad, broken})
	if len(got) != 1 {
		t.Fatalf("kept %d, want 1", len(got))
	}
}

func TestFilterUsableOutboundsDropsPortZero(t *testing.T) {
	portZero := convert.Outbound{Raw: []byte(`{"protocol":"vless","settings":{"address":"1.2.3.4","port":0,"id":"11111111-2222-3333-4444-555555555555"}}`)}
	got := filterUsableOutbounds([]convert.Outbound{portZero})
	if len(got) != 0 {
		t.Fatalf("port=0 must be dropped, kept %d", len(got))
	}
}
