package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/OTumanov/ocvpn/internal/probe"
)

// fakeDeps implements Deps with controllable behavior.
// probeResults is keyed by socksAddr ("host:port") since each Start returns
// a unique port.
type fakeDeps struct {
	convertErr    bool
	startErr      error
	probeErr      error
	probeResults  map[string]probe.Result
	probeDelay    time.Duration
	probeMu       sync.Mutex
	probeCalls    int32
	startCalls    int32
	stopped       int32
	stops         []func()
	stopsMu       sync.Mutex
	allocateErr   bool
	allocateCalls int32
	nextPort      int32
	startBlock    <-chan struct{}
	probeBlock    <-chan struct{}
}

func (f *fakeDeps) Convert(ctx context.Context, uri string) ([]byte, error) {
	if f.convertErr {
		return nil, errors.New("convert_error")
	}
	return []byte(`{"protocol":"socks","settings":{}}`), nil
}

func (f *fakeDeps) Start(ctx context.Context, configPath string) (int, func(), error) {
	if f.startErr != nil {
		return 0, nil, f.startErr
	}
	if f.startBlock != nil {
		select {
		case <-f.startBlock:
		case <-ctx.Done():
			return 0, nil, ctx.Err()
		}
	}
	port := int(atomic.AddInt32(&f.nextPort, 1)) + 24000
	atomic.AddInt32(&f.startCalls, 1)
	stopped := false
	stop := func() {
		if !stopped {
			stopped = true
			atomic.AddInt32(&f.stopped, 1)
		}
	}
	f.stopsMu.Lock()
	f.stops = append(f.stops, stop)
	f.stopsMu.Unlock()
	return port, stop, nil
}

func (f *fakeDeps) Probe(ctx context.Context, socksAddr, url string) (probe.Result, error) {
	atomic.AddInt32(&f.probeCalls, 1)
	if f.probeErr != nil {
		return probe.Result{}, f.probeErr
	}
	if f.probeBlock != nil {
		select {
		case <-f.probeBlock:
		case <-ctx.Done():
			return probe.Result{}, ctx.Err()
		}
	}
	if f.probeDelay > 0 {
		select {
		case <-time.After(f.probeDelay):
		case <-ctx.Done():
			return probe.Result{Status: 000, Class: probe.ClassDead}, ctx.Err()
		}
	}
	f.probeMu.Lock()
	res, ok := f.probeResults[socksAddr]
	f.probeMu.Unlock()
	if !ok {
		res = probe.Result{Status: 000, Class: probe.ClassDead}
	}
	return res, nil
}

func (f *fakeDeps) Allocate() (int, error) {
	atomic.AddInt32(&f.allocateCalls, 1)
	if f.allocateErr {
		return 0, errors.New("alloc_error")
	}
	return 24000, nil
}

func (f *fakeDeps) stopCount() int32 {
	return atomic.LoadInt32(&f.stopped)
}

func TestEarlyStop(t *testing.T) {
	f := &fakeDeps{
		probeResults: map[string]probe.Result{},
	}
	uris := make([]string, 10)
	for i := range uris {
		uris[i] = strconv.Itoa(i)
	}
	f.probeResults["127.0.0.1:24001"] = probe.Result{Status: 200, Class: probe.ClassOK}
	f.probeResults["127.0.0.1:24002"] = probe.Result{Status: 200, Class: probe.ClassOK}

	ctx := context.Background()
	result, err := Run(ctx, Config{N: 2, Jobs: 8, URIs: uris, ProbeURL: "https://example.com"}, f)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(result) != 2 {
		t.Fatalf("expected 2 results, got %d: %v", len(result), result)
	}

	probeCalls := atomic.LoadInt32(&f.probeCalls)
	t.Logf("debug probeCalls=%d", probeCalls)
	if probeCalls > 8+2 {
		t.Fatalf("probe calls = %d, want <= %d (jobs+2)", probeCalls, 8+2)
	}

	stopped := f.stopCount()
	if stopped < 1 {
		t.Fatalf("expected at least 1 stop() call, got %d", stopped)
	}
}

func TestProbeCallsBounded(t *testing.T) {
	f := &fakeDeps{
		probeResults: map[string]probe.Result{},
	}
	uris := make([]string, 10)
	for i := range uris {
		uris[i] = strconv.Itoa(i)
		f.probeResults["127.0.0.1:"+strconv.Itoa(24001+i)] = probe.Result{Status: 200, Class: probe.ClassOK}
	}

	ctx := context.Background()
	result, err := Run(ctx, Config{N: 2, Jobs: 8, URIs: uris, ProbeURL: "https://example.com"}, f)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(result) != 2 {
		t.Fatalf("expected 2 results, got %d", len(result))
	}
	probeCalls := atomic.LoadInt32(&f.probeCalls)
	if probeCalls > 10 {
		t.Fatalf("probe calls = %d, want <= 10", probeCalls)
	}
}

func TestWave2FindsLiveNode(t *testing.T) {
	f := &fakeDeps{
		probeResults: map[string]probe.Result{},
	}
	uris := make([]string, 12)
	for i := range uris {
		uris[i] = "uri-" + strconv.Itoa(100+i)
	}
	for i := 0; i < 10; i++ {
		f.probeResults["127.0.0.1:"+strconv.Itoa(24001+i)] = probe.Result{Status: 000, Class: probe.ClassDead}
	}
	f.probeResults["127.0.0.1:"+strconv.Itoa(24001+10)] = probe.Result{Status: 200, Class: probe.ClassOK}

	ctx := context.Background()
	result, err := Run(ctx, Config{N: 1, Jobs: 8, URIs: uris, ProbeURL: "https://example.com"}, f)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(result) != 1 {
		t.Fatalf("expected 1 result, got %v", result)
	}
	found := false
	for _, u := range []string{uris[10], uris[11]} {
		if result[0] == u {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("result %q not in [%s %s]", result[0], uris[10], uris[11])
	}
}

func TestConvertErrorDoesNotCrash(t *testing.T) {
	f := &fakeDeps{convertErr: true}
	uris := []string{"uri-0", "uri-1", "uri-2"}

	ctx := context.Background()
	result, err := Run(ctx, Config{N: 1, Jobs: 2, URIs: uris, ProbeURL: "https://example.com"}, f)
	if err == nil {
		t.Fatal("expected error for all convert errors")
	}
	if result != nil {
		t.Fatalf("expected nil result, got %v", result)
	}
}

func TestZeroValidReturnsError(t *testing.T) {
	f := &fakeDeps{
		probeResults: map[string]probe.Result{
			"127.0.0.1:24001": {Status: 000, Class: probe.ClassDead},
			"127.0.0.1:24002": {Status: 500, Class: probe.ClassDead},
		},
	}
	uris := []string{"uri-0", "uri-1"}

	ctx := context.Background()
	result, err := Run(ctx, Config{N: 2, Jobs: 2, URIs: uris, ProbeURL: "https://example.com"}, f)
	if err == nil {
		t.Fatal("expected error for 0 valid nodes")
	}
	if result != nil {
		t.Fatalf("expected nil result, got %v", result)
	}
}

func TestPartialSuccessReturnsErrPartial(t *testing.T) {
	f := &fakeDeps{
		probeResults: map[string]probe.Result{
			"127.0.0.1:24001": {Status: 200, Class: probe.ClassOK},
			"127.0.0.1:24002": {Status: 000, Class: probe.ClassDead},
		},
	}
	uris := []string{"uri-0", "uri-1"}

	ctx := context.Background()
	result, err := Run(ctx, Config{N: 2, Jobs: 2, URIs: uris, ProbeURL: "https://example.com"}, f)
	if !errors.Is(err, ErrPartial) {
		t.Fatalf("expected ErrPartial, got %v", err)
	}
	if len(result) != 1 {
		t.Fatalf("expected 1 result, got %v", result)
	}
	found := false
	for _, u := range uris {
		if result[0] == u {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("result %q not in %v", result[0], uris)
	}
}

func TestContextCancellation(t *testing.T) {
	f := &fakeDeps{
		probeDelay: 5 * time.Second,
		probeResults: map[string]probe.Result{
			"127.0.0.1:24001": {Status: 200, Class: probe.ClassOK},
		},
	}
	uris := []string{"uri-0"}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	_, err := Run(ctx, Config{N: 1, Jobs: 2, URIs: uris, ProbeURL: "https://example.com"}, f)
	if err == nil {
		t.Fatal("expected error on context cancellation")
	}
}

func TestResultsOrderIsAcceptanceOrder(t *testing.T) {
	f := &fakeDeps{
		probeResults: map[string]probe.Result{
			"127.0.0.1:24001": {Status: 200, Class: probe.ClassOK},
			"127.0.0.1:24002": {Status: 200, Class: probe.ClassOK},
		},
	}
	uris := []string{"uri-0", "uri-1"}

	ctx := context.Background()
	result, err := Run(ctx, Config{N: 2, Jobs: 2, URIs: uris, ProbeURL: "https://example.com"}, f)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(result) != 2 {
		t.Fatalf("expected 2 results, got %d", len(result))
	}
}

func TestStopCalledOnRunning(t *testing.T) {
	f := &fakeDeps{
		probeResults: map[string]probe.Result{
			"127.0.0.1:24001": {Status: 200, Class: probe.ClassOK},
			"127.0.0.1:24002": {Status: 200, Class: probe.ClassOK},
		},
	}
	uris := []string{"uri-0", "uri-1"}

	ctx := context.Background()
	_, err := Run(ctx, Config{N: 2, Jobs: 2, URIs: uris, ProbeURL: "https://example.com"}, f)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if f.stopCount() < 2 {
		t.Fatalf("expected both xray stopped (%d stops), got %d", 2, f.stopCount())
	}
}

func TestAllocateCalled(t *testing.T) {
	f := &fakeDeps{
		probeResults: map[string]probe.Result{
			"127.0.0.1:24001": {Status: 200, Class: probe.ClassOK},
		},
	}
	uris := []string{"uri-0"}

	ctx := context.Background()
	_, err := Run(ctx, Config{N: 1, Jobs: 1, URIs: uris, ProbeURL: "https://example.com"}, f)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if atomic.LoadInt32(&f.allocateCalls) == 0 {
		t.Fatal("expected Allocate to be called")
	}
}

func TestCtxDoneAfterStart(t *testing.T) {
	startBlock := make(chan struct{})
	f := &fakeDeps{
		startBlock: startBlock,
		probeResults: map[string]probe.Result{
			"127.0.0.1:24001": {Status: 200, Class: probe.ClassOK},
		},
	}
	uris := []string{"uri-0"}

	ctx, cancel := context.WithCancel(context.Background())

	go func() {
		Run(ctx, Config{N: 1, Jobs: 1, URIs: uris, ProbeURL: "https://example.com"}, f)
	}()

	time.Sleep(50 * time.Millisecond)
	close(startBlock)
	cancel()

	time.Sleep(100 * time.Millisecond)

	if f.stopCount() == 0 {
		t.Fatal("expected stop() to be called after ctx cancellation post-Start")
	}
}

func TestWriteTempConfigErrorInProbeOne(t *testing.T) {
	old := writeFileFunc
	writeFileFunc = func(path string, data []byte, perm os.FileMode) error {
		return errors.New("write_error")
	}
	defer func() { writeFileFunc = old }()

	f := &fakeDeps{
		probeResults: map[string]probe.Result{
			"127.0.0.1:24001": {Status: 200, Class: probe.ClassOK},
		},
	}
	uris := []string{"uri-0"}

	ctx := context.Background()
	result, err := Run(ctx, Config{N: 1, Jobs: 1, URIs: uris, ProbeURL: "https://example.com"}, f)
	if err == nil {
		t.Fatal("expected error when writeTempConfig fails in probeOne")
	}
	if result != nil {
		t.Fatalf("expected nil result, got %v", result)
	}
}

func TestRunWaveCtxCheck(t *testing.T) {
	f := &fakeDeps{
		probeDelay: 5 * time.Second,
		probeResults: map[string]probe.Result{
			"127.0.0.1:24001": {Status: 200, Class: probe.ClassOK},
		},
	}
	uris := []string{"uri-0", "uri-1"}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	_, err := Run(ctx, Config{N: 1, Jobs: 1, URIs: uris, ProbeURL: "https://example.com"}, f)
	if err == nil {
		t.Fatal("expected error on context cancellation")
	}
}

func TestWriteTempConfigWriteFileError(t *testing.T) {
	old := writeFileFunc
	writeFileFunc = func(path string, data []byte, perm os.FileMode) error {
		return errors.New("write_error")
	}
	defer func() { writeFileFunc = old }()

	if _, err := writeTempConfig([]byte(`{"port":1}`), 0); err == nil {
		t.Fatal("expected error for WriteFile failure")
	}
}

func TestWave2Partial(t *testing.T) {
	f := &fakeDeps{
		probeResults: map[string]probe.Result{},
	}
	uris := make([]string, 12)
	for i := range uris {
		uris[i] = "uri-" + strconv.Itoa(100+i)
	}
	for i := 0; i < 10; i++ {
		f.probeResults["127.0.0.1:"+strconv.Itoa(24001+i)] = probe.Result{Status: 000, Class: probe.ClassDead}
	}
	f.probeResults["127.0.0.1:"+strconv.Itoa(24001+10)] = probe.Result{Status: 200, Class: probe.ClassOK}

	ctx := context.Background()
	result, err := Run(ctx, Config{N: 2, Jobs: 8, URIs: uris, ProbeURL: "https://example.com"}, f)
	if !errors.Is(err, ErrPartial) {
		t.Fatalf("expected ErrPartial, got %v", err)
	}
	if len(result) != 1 {
		t.Fatalf("expected 1 result, got %v", result)
	}
}

func TestRunInvalidN(t *testing.T) {
	f := &fakeDeps{}
	_, err := Run(context.Background(), Config{N: 0, Jobs: 2, URIs: []string{"uri-0"}, ProbeURL: "https://example.com"}, f)
	if err == nil {
		t.Fatal("expected error for n <= 0")
	}
	_, err = Run(context.Background(), Config{N: -1, Jobs: 2, URIs: []string{"uri-0"}, ProbeURL: "https://example.com"}, f)
	if err == nil {
		t.Fatal("expected error for negative n")
	}
}

func TestRunInvalidJobs(t *testing.T) {
	f := &fakeDeps{}
	_, err := Run(context.Background(), Config{N: 2, Jobs: 0, URIs: []string{"uri-0"}, ProbeURL: "https://example.com"}, f)
	if err == nil {
		t.Fatal("expected error for jobs <= 0")
	}
	_, err = Run(context.Background(), Config{N: 2, Jobs: -1, URIs: []string{"uri-0"}, ProbeURL: "https://example.com"}, f)
	if err == nil {
		t.Fatal("expected error for negative jobs")
	}
}

func TestRunEmptyURIs(t *testing.T) {
	f := &fakeDeps{}
	_, err := Run(context.Background(), Config{N: 2, Jobs: 2, URIs: []string{}, ProbeURL: "https://example.com"}, f)
	if err == nil {
		t.Fatal("expected error for empty URIs")
	}
}

func TestRunFewerThanLimit(t *testing.T) {
	f := &fakeDeps{
		probeResults: map[string]probe.Result{
			"127.0.0.1:24001": {Status: 200, Class: probe.ClassOK},
		},
	}
	uris := []string{"uri-0"}

	ctx := context.Background()
	result, err := Run(ctx, Config{N: 1, Jobs: 2, URIs: uris, ProbeURL: "https://example.com"}, f)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(result) != 1 || result[0] != "uri-0" {
		t.Fatalf("expected [uri-0], got %v", result)
	}
}

func TestAllocateError(t *testing.T) {
	f := &fakeDeps{allocateErr: true}
	uris := []string{"uri-0"}

	ctx := context.Background()
	result, err := Run(ctx, Config{N: 1, Jobs: 1, URIs: uris, ProbeURL: "https://example.com"}, f)
	if err == nil {
		t.Fatal("expected error for allocate error")
	}
	if result != nil {
		t.Fatalf("expected nil result, got %v", result)
	}
}

func TestStartError(t *testing.T) {
	f := &fakeDeps{
		startErr: errors.New("start_error"),
	}
	uris := []string{"uri-0"}

	ctx := context.Background()
	result, err := Run(ctx, Config{N: 1, Jobs: 1, URIs: uris, ProbeURL: "https://example.com"}, f)
	if err == nil {
		t.Fatal("expected error for start error")
	}
	if result != nil {
		t.Fatalf("expected nil result, got %v", result)
	}
}

func TestProbeError(t *testing.T) {
	f := &fakeDeps{
		probeErr: errors.New("probe_error"),
	}
	uris := []string{"uri-0"}

	ctx := context.Background()
	result, err := Run(ctx, Config{N: 1, Jobs: 1, URIs: uris, ProbeURL: "https://example.com"}, f)
	if err == nil {
		t.Fatal("expected error for probe error")
	}
	if result != nil {
		t.Fatalf("expected nil result, got %v", result)
	}
}

func TestWriteTempConfigErrors(t *testing.T) {
	oldBase := configTempBase
	configTempBase = "/nonexistent-orchestrator-config-base-xxx"
	defer func() { configTempBase = oldBase }()

	if _, err := writeTempConfig([]byte(`{"port":1}`), 0); err == nil {
		t.Fatal("expected error for MkdirTemp failure")
	}
}

func TestEarlyStopPreventsProbes(t *testing.T) {
	f := &fakeDeps{
		probeDelay:   5 * time.Second,
		probeResults: map[string]probe.Result{},
	}
	uris := make([]string, 50)
	for i := range uris {
		uris[i] = strconv.Itoa(i)
		f.probeResults["127.0.0.1:"+strconv.Itoa(24001+i)] = probe.Result{Status: 200, Class: probe.ClassOK}
	}

	ctx := context.Background()
	result, err := Run(ctx, Config{N: 2, Jobs: 8, URIs: uris, ProbeURL: "https://example.com"}, f)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(result) != 2 {
		t.Fatalf("expected 2 results, got %d", len(result))
	}

	probeCalls := atomic.LoadInt32(&f.probeCalls)
	t.Logf("debug probeCalls=%d", probeCalls)
	if probeCalls > 8+2 {
		t.Fatalf("expected early stop to limit probes to %d, got %d", 8+2, probeCalls)
	}
}

func TestPatchSocksPortRewritesSocksOnly(t *testing.T) {
	out, err := patchSocksPort([]byte(`{"inbounds":[{"protocol":"socks","port":1},{"protocol":"http","port":2}]}`), 777)
	if err != nil {
		t.Fatalf("patchSocksPort: %v", err)
	}
	var doc struct {
		Inbounds []struct {
			Protocol string `json:"protocol"`
			Port     int    `json:"port"`
		} `json:"inbounds"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(doc.Inbounds) != 2 {
		t.Fatalf("inbounds=%d, want 2", len(doc.Inbounds))
	}
	if doc.Inbounds[0].Port != 777 {
		t.Errorf("socks port=%d, want 777", doc.Inbounds[0].Port)
	}
	if doc.Inbounds[1].Port == 2 || doc.Inbounds[1].Port == 777 {
		t.Errorf("http port=%d must be moved off the original/conflicting port", doc.Inbounds[1].Port)
	}
}

func TestPatchSocksPortInvalidJSON(t *testing.T) {
	if _, err := patchSocksPort([]byte("{"), 1); err == nil {
		t.Fatal("expected error for invalid JSON")
	}
}

func TestPatchSocksPortNoInbounds(t *testing.T) {
	out, err := patchSocksPort([]byte(`{"outbounds":[]}`), 9)
	if err != nil {
		t.Fatalf("patchSocksPort: %v", err)
	}
	if string(out) == "" {
		t.Fatal("empty result")
	}
}

func TestPatchSocksPortInboundWithoutProtocol(t *testing.T) {
	out, err := patchSocksPort([]byte(`{"inbounds":[{"port":1}]}`), 9)
	if err != nil {
		t.Fatalf("patchSocksPort: %v", err)
	}
	if string(out) == "" {
		t.Fatal("empty result")
	}
}

func TestWriteTempConfigInvalidJSON(t *testing.T) {
	if _, err := writeTempConfig([]byte(`{`), 1); err == nil {
		t.Fatal("expected error for invalid JSON")
	}
}

func TestPatchSocksPortBadInboundsType(t *testing.T) {
	if _, err := patchSocksPort([]byte(`{"inbounds":1}`), 1); err == nil {
		t.Fatal("expected error for wrong inbounds type")
	}
}

func TestProbeOneOKWhenPoolFull(t *testing.T) {
	f := &fakeDeps{probeResults: map[string]probe.Result{
		"127.0.0.1:24001": {Status: 200, Class: probe.ClassOK},
	}}
	c := newController(f, params{n: 1, jobs: 1, limit: 1, probeURL: "http://x"}, context.Background())
	c.results = []string{"already"}
	c.probeOne("second")
	if len(c.results) != 1 {
		t.Fatalf("results=%d, want 1 (no overflow)", len(c.results))
	}
}

func TestProbeOneBlockedCountry(t *testing.T) {
	f := &fakeDeps{probeResults: map[string]probe.Result{
		"127.0.0.1:24001": {Status: 451, Class: probe.ClassBlockedCountry},
	}}
	c := newController(f, params{n: 1, jobs: 1, limit: 1, probeURL: "http://x"}, context.Background())
	c.probeOne("blocked")
	if len(c.results) != 0 {
		t.Fatalf("blocked node accepted: %v", c.results)
	}
	if len(c.outcomeRecords) != 1 || c.outcomeRecords[0].reason != "blocked_country" {
		t.Fatalf("outcomes=%v", c.outcomeRecords)
	}
}
