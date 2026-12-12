package cache

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/OTumanov/ocvpn/internal/convert"
)

func entry(uri, host string, port int, ts int64, out json.RawMessage, v string) Entry {
	return Entry{URI: uri, Host: host, Port: port, TS: ts, Outbound: out, V: v}
}

func fullOutbound() json.RawMessage {
	return json.RawMessage(`{"tag":"node-1","protocol":"vless","settings":{"network":"tcp"}}`)
}

func TestCacheWriteReadFresh(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "balance_cache.ndjson")
	c := New(path, cacheVersion)

	out := fullOutbound()
	e := entry("vless://user@host:443", "host", 443, time.Now().Unix(), out, cacheVersion)
	if err := c.Write(e); err != nil {
		t.Fatalf("Write: %v", err)
	}

	outs, err := c.ReadFresh(time.Hour, 0)
	if err != nil {
		t.Fatalf("ReadFresh: %v", err)
	}
	if len(outs) != 1 {
		t.Fatalf("len = %d, want 1", len(outs))
	}
	// Тёплый старт отдаёт полный outbound с protocol/tag/settings.
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(outs[0].Raw, &obj); err != nil {
		t.Fatalf("unmarshal outbound: %v", err)
	}
	if obj["protocol"] == nil || string(obj["protocol"]) != `"vless"` {
		t.Errorf("protocol = %s, want \"vless\"", obj["protocol"])
	}
	if obj["settings"] == nil {
		t.Error("settings missing — warm start returned raw {uri,host,port,ts}")
	}
}

func TestCacheReadFreshTTL(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "balance_cache.ndjson")
	c := New(path, cacheVersion)

	now := time.Now()
	old := entry("u1", "h1", 1000, now.Add(-2*time.Hour).Unix(), fullOutbound(), cacheVersion)
	recent := entry("u2", "h2", 2000, now.Unix(), fullOutbound(), cacheVersion)
	if err := c.Write(old); err != nil {
		t.Fatalf("Write old: %v", err)
	}
	if err := c.Write(recent); err != nil {
		t.Fatalf("Write recent: %v", err)
	}

	outs, err := c.ReadFresh(time.Hour, 0)
	if err != nil {
		t.Fatalf("ReadFresh: %v", err)
	}
	if len(outs) != 1 {
		t.Fatalf("len = %d, want 1 (old entry filtered by TTL)", len(outs))
	}
}

func TestCacheReadFreshVersion(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "balance_cache.ndjson")
	c := New(path, "2") // текущая версия 2

	outV1 := json.RawMessage(`{"tag":"node-1","protocol":"vless"}`)
	oldV := entry("u1", "h1", 1000, time.Now().Unix(), fullOutbound(), "1") // чужой версия
	newV := entry("u2", "h2", 2000, time.Now().Unix(), outV1, "2")          // текущая версия
	if err := c.Write(oldV); err != nil {
		t.Fatalf("Write old v: %v", err)
	}
	if err := c.Write(newV); err != nil {
		t.Fatalf("Write new v: %v", err)
	}

	outs, err := c.ReadFresh(time.Hour, 0)
	if err != nil {
		t.Fatalf("ReadFresh: %v", err)
	}
	if len(outs) != 1 {
		t.Fatalf("len = %d, want 1 (chujnaja v invalidiruetsja)", len(outs))
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(outs[0].Raw, &obj); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if string(obj["tag"]) != `"node-1"` {
		t.Errorf("tag = %s, want \"node-1\"", obj["tag"])
	}
}

func TestCacheReadFreshBadLines(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "balance_cache.ndjson")

	// Пишем битые строки вручную.
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	f.WriteString("{not valid json}\n")
	f.WriteString("{\"uri\":\"u\",\"host\":\"h\",\"port\":1000,\"ts\":" + strconv.FormatInt(time.Now().Unix(), 10) + ",\"outbound\":{},\"v\":\"1\"}\n")
	f.WriteString("{\"uri\":\"u2\",\"host\":\"h2\",\"port\":2000,\"ts\":notanumber,\"outbound\":{},\"v\":\"1\"}\n")
	f.Close()

	c := New(path, "1")
	outs, err := c.ReadFresh(time.Hour, 0)
	if err != nil {
		t.Fatalf("ReadFresh: %v", err)
	}
	if len(outs) != 1 {
		t.Fatalf("len = %d, want 1 (bad lines skipped)", len(outs))
	}
}

func TestCacheReadFreshDuplicates(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "balance_cache.ndjson")
	c := New(path, cacheVersion)

	now := time.Now().Unix()
	if err := c.Write(entry("u1", "host", 443, now, fullOutbound(), cacheVersion)); err != nil {
		t.Fatalf("Write 1: %v", err)
	}
	if err := c.Write(entry("u2", "host", 443, now, fullOutbound(), cacheVersion)); err != nil {
		t.Fatalf("Write 2: %v", err)
	}

	outs, err := c.ReadFresh(time.Hour, 0)
	if err != nil {
		t.Fatalf("ReadFresh: %v", err)
	}
	if len(outs) != 1 {
		t.Fatalf("len = %d, want 1 (дубли host:port схлопнуты)", len(outs))
	}
}

func TestCachePermissions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "balance_cache.ndjson")
	c := New(path, cacheVersion)

	if err := c.Write(entry("u", "h", 443, time.Now().Unix(), fullOutbound(), cacheVersion)); err != nil {
		t.Fatalf("Write: %v", err)
	}

	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("perm = %o, want 0600", fi.Mode().Perm())
	}
}

func TestCacheDisabled(t *testing.T) {
	old := os.Getenv("OCVPN_CACHE")
	t.Setenv("OCVPN_CACHE", "0")
	defer func() { os.Setenv("OCVPN_CACHE", old) }()

	dir := t.TempDir()
	path := filepath.Join(dir, "balance_cache.ndjson")
	c := New(path, cacheVersion)

	// Запись должна пропускаться.
	if err := c.Write(entry("u", "h", 443, time.Now().Unix(), fullOutbound(), cacheVersion)); err != nil {
		t.Fatalf("Write (disabled): %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("file should not be created when OCVPN_CACHE=0")
	}

	// Чтение должно возвращать nil.
	outs, err := c.ReadFresh(time.Hour, 0)
	if err != nil {
		t.Fatalf("ReadFresh (disabled): %v", err)
	}
	if outs != nil {
		t.Errorf("outs = %v, want nil when OCVPN_CACHE=0", outs)
	}
}

func TestCacheLegacyFallback(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "balance_cache.ndjson")
	c := New(path, cacheVersion)

	// Пишем в старый путь $TMPDIR/balance_cache.ndjson.
	legacy := LegacyPath()
	if err := os.WriteFile(legacy, []byte(`{"uri":"u","host":"h","port":443,"ts":`+strconv.FormatInt(time.Now().Unix(), 10)+`,"outbound":`+string(fullOutbound())+`,"v":"2"}`+"\n"), 0o600); err != nil {
		t.Fatalf("write legacy: %v", err)
	}
	defer os.Remove(legacy)

	outs, err := c.ReadFresh(time.Hour, 0)
	if err != nil {
		t.Fatalf("ReadFresh: %v", err)
	}
	if len(outs) != 1 {
		t.Fatalf("len = %d, want 1 (legacy fallback)", len(outs))
	}
}

func TestCacheAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "balance_cache.ndjson")
	c := New(path, cacheVersion)

	// Пишем валидный файл сначала.
	if err := c.Write(entry("u1", "h1", 1000, time.Now().Unix(), fullOutbound(), cacheVersion)); err != nil {
		t.Fatalf("initial Write: %v", err)
	}

	done := make(chan bool)
	go func() {
		for i := 0; i < 100; i++ {
			_, err := c.ReadFresh(time.Hour, 0)
			if err != nil {
				continue
			}
		}
		done <- false
	}()

	// Перезаписываем подряд.
	for i := 0; i < 50; i++ {
		if err := c.Write(entry("u2", "h2", 2000, time.Now().Unix(), fullOutbound(), cacheVersion)); err != nil {
			t.Fatalf("rewrite %d: %v", i, err)
		}
	}
	<-done
}

func TestCacheReadFreshEmpty(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "balance_cache.ndjson")
	c := New(path, cacheVersion)

	outs, err := c.ReadFresh(time.Hour, 0)
	if err != nil {
		t.Fatalf("ReadFresh empty: %v", err)
	}
	if len(outs) != 0 {
		t.Fatalf("len = %d, want 0", len(outs))
	}
}

func TestCacheNonExistentFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "balance_cache.ndjson")
	c := New(path, cacheVersion)

	outs, err := c.ReadFresh(time.Hour, 0)
	if err != nil {
		t.Fatalf("ReadFresh nonexistent: %v", err)
	}
	if len(outs) != 0 {
		t.Fatalf("len = %d, want 0", len(outs))
	}
}

func entryFull(uri, host string, port int, ts int64, latency int, country string, out json.RawMessage, v string) Entry {
	return Entry{URI: uri, Host: host, Port: port, TS: ts, Outbound: out, LatencyMS: latency, Country: country, V: v}
}

func rawTag(tag string) json.RawMessage {
	return json.RawMessage(`{"tag":"` + tag + `","protocol":"vless","settings":{"address":"h","port":443,"id":"id"}}`)
}

func outboundTags(t *testing.T, outs []convert.Outbound) []string {
	t.Helper()
	tags := make([]string, 0, len(outs))
	for _, o := range outs {
		var obj struct {
			Tag string `json:"tag"`
		}
		if err := json.Unmarshal(o.Raw, &obj); err != nil {
			t.Fatalf("unmarshal outbound: %v", err)
		}
		tags = append(tags, obj.Tag)
	}
	return tags
}

func TestCacheVersionIs2(t *testing.T) {
	if cacheVersion != "2" {
		t.Fatalf("cacheVersion = %q, want %q", cacheVersion, "2")
	}
}

func TestCacheDefaultVersionIgnoresV1(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "balance_cache.ndjson")
	c := New(path, cacheVersion)
	if err := c.Write(entryFull("u1", "h1", 1000, time.Now().Unix(), 10, "DE", rawTag("v1-node"), "1")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	outs, err := c.ReadFresh(time.Hour, 0)
	if err != nil {
		t.Fatalf("ReadFresh: %v", err)
	}
	if len(outs) != 0 {
		t.Fatalf("len = %d, want 0 (v1 entries ignored by v2 cache)", len(outs))
	}
}

func TestCacheUpsertReplacesSameHostPort(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "balance_cache.ndjson")
	c := New(path, cacheVersion)
	now := time.Now().Unix()

	if err := c.Write(entryFull("old", "h", 443, now, 500, "", rawTag("tag-old"), cacheVersion)); err != nil {
		t.Fatalf("Write old: %v", err)
	}
	if err := c.Write(entryFull("new", "h", 443, now+1, 100, "", rawTag("tag-new"), cacheVersion)); err != nil {
		t.Fatalf("Write new: %v", err)
	}

	outs, err := c.ReadFresh(time.Hour, 0)
	if err != nil {
		t.Fatalf("ReadFresh: %v", err)
	}
	if len(outs) != 1 {
		t.Fatalf("len = %d, want 1 (upsert by host:port)", len(outs))
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if n := strings.Count(string(data), `"host":"h"`); n != 1 {
		t.Errorf("file contains %d lines for h:443, want 1", n)
	}
	if strings.Contains(string(data), "tag-old") {
		t.Error("file still contains superseded entry (upsert did not replace)")
	}
}

func TestReadFreshNewerDuplicateNotShadowedByOlder(t *testing.T) {
	now := time.Now().Unix()
	older := entryFull("old", "h", 443, now-100, 1, "", rawTag("tag-old"), cacheVersion)
	newer := entryFull("new", "h", 443, now, 999, "", rawTag("tag-new"), cacheVersion)
	for _, name := range []string{"old-first", "new-first"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "balance_cache.ndjson")
			var order []Entry
			if name == "old-first" {
				order = []Entry{older, newer}
			} else {
				order = []Entry{newer, older}
			}
			var buf []byte
			for _, e := range order {
				line, err := json.Marshal(e)
				if err != nil {
					t.Fatalf("marshal: %v", err)
				}
				buf = append(append(buf, line...), '\n')
			}
			if err := os.WriteFile(path, buf, 0o600); err != nil {
				t.Fatalf("write fixture: %v", err)
			}
			c := New(path, cacheVersion)
			outs, err := c.ReadFresh(time.Hour, 0)
			if err != nil {
				t.Fatalf("ReadFresh: %v", err)
			}
			if len(outs) != 1 {
				t.Fatalf("len = %d, want 1", len(outs))
			}
			var obj struct {
				Tag string `json:"tag"`
			}
			if err := json.Unmarshal(outs[0].Raw, &obj); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if obj.Tag != "tag-new" {
				t.Errorf("tag = %q, want tag-new (fresh entry must win over stale low-latency one)", obj.Tag)
			}
		})
	}
}

func TestReadFreshSortsByLatencyAndTopN(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "balance_cache.ndjson")
	c := New(path, cacheVersion)
	now := time.Now().Unix()
	specs := []struct {
		host string
		port int
		lat  int
		tag  string
	}{
		{"h1", 1001, 300, "lat-300"},
		{"h2", 1002, 100, "lat-100"},
		{"h3", 1003, 200, "lat-200"},
		{"h4", 1004, 50, "lat-50"},
		{"h5", 1005, 400, "lat-400"},
	}
	for _, s := range specs {
		if err := c.Write(entryFull("u-"+s.tag, s.host, s.port, now, s.lat, "", rawTag(s.tag), cacheVersion)); err != nil {
			t.Fatalf("Write %s: %v", s.tag, err)
		}
	}

	top, err := c.ReadFresh(time.Hour, 3)
	if err != nil {
		t.Fatalf("ReadFresh(3): %v", err)
	}
	got := outboundTags(t, top)
	want := []string{"lat-50", "lat-100", "lat-200"}
	if len(got) != len(want) {
		t.Fatalf("top-3 len = %d (%v), want 3", len(got), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("top-3 order = %v, want %v", got, want)
		}
	}

	all, err := c.ReadFresh(time.Hour, 0)
	if err != nil {
		t.Fatalf("ReadFresh(0): %v", err)
	}
	gotAll := outboundTags(t, all)
	wantAll := []string{"lat-50", "lat-100", "lat-200", "lat-300", "lat-400"}
	if len(gotAll) != len(wantAll) {
		t.Fatalf("all len = %d (%v), want 5", len(gotAll), gotAll)
	}
	for i := range wantAll {
		if gotAll[i] != wantAll[i] {
			t.Fatalf("order = %v, want %v", gotAll, wantAll)
		}
	}
}

func TestWriteUpsertPreservesBrokenAndForeignLines(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "balance_cache.ndjson")

	foreign := `{"uri":"u-other","host":"other","port":9999,"ts":` + strconv.FormatInt(time.Now().Unix(), 10) + `,"outbound":` + string(rawTag("tag-other")) + `,"v":"2"}`
	content := "{broken json\n" + foreign + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}

	c := New(path, cacheVersion)
	if err := c.Write(entryFull("u-new", "h", 443, time.Now().Unix(), 100, "", rawTag("tag-new"), cacheVersion)); err != nil {
		t.Fatalf("Write: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	s := string(data)
	if !strings.Contains(s, "{broken json") {
		t.Error("broken line was dropped by upsert; want preserved")
	}
	if !strings.Contains(s, "tag-other") {
		t.Error("foreign entry lost during upsert")
	}
	if !strings.Contains(s, "tag-new") {
		t.Error("new entry missing after upsert")
	}
}

func TestWriteStatError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "balance_cache.ndjson")
	c := New(path, cacheVersion)

	orig := osStat
	osStat = func(name string) (os.FileInfo, error) {
		return nil, os.ErrPermission
	}
	defer func() { osStat = orig }()

	if err := c.Write(entryFull("u", "h", 443, time.Now().Unix(), 100, "", rawTag("t"), cacheVersion)); err == nil {
		t.Fatal("expected error for stat failure")
	}
}

func TestWriteScanExistingError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "balance_cache.ndjson")
	c := New(path, cacheVersion)

	if err := c.Write(entryFull("u1", "h1", 1000, time.Now().Unix(), 100, "", rawTag("t"), cacheVersion)); err != nil {
		t.Fatalf("initial Write: %v", err)
	}

	origScanner := newScanner
	newScanner = func(r io.Reader) *bufio.Scanner {
		return bufio.NewScanner(&errorReader{})
	}
	defer func() { newScanner = origScanner }()

	if err := c.Write(entryFull("u2", "h2", 2000, time.Now().Unix(), 100, "", rawTag("t2"), cacheVersion)); err == nil {
		t.Fatal("expected error for scan existing failure")
	}
}

func TestReadFreshSortTieBreakPort(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "balance_cache.ndjson")
	c := New(path, cacheVersion)
	now := time.Now().Unix()
	// Одинаковые latency и URI — порядок по port asc.
	for _, p := range []int{9443, 1443} {
		if err := c.Write(entryFull("same-uri", "h", p, now, 100, "", rawTag(fmt.Sprintf("port-%d", p)), cacheVersion)); err != nil {
			t.Fatalf("Write %d: %v", p, err)
		}
	}
	outs, err := c.ReadFresh(time.Hour, 0)
	if err != nil {
		t.Fatalf("ReadFresh: %v", err)
	}
	if len(outs) != 2 {
		t.Fatalf("len = %d, want 2", len(outs))
	}
	var first, second struct {
		Tag string `json:"tag"`
	}
	if err := json.Unmarshal(outs[0].Raw, &first); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(outs[1].Raw, &second); err != nil {
		t.Fatal(err)
	}
	if first.Tag != "port-1443" || second.Tag != "port-9443" {
		t.Errorf("order = [%s %s], want [port-1443 port-9443]", first.Tag, second.Tag)
	}
}

func TestReadFreshTopNGreaterThanLen(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "balance_cache.ndjson")
	c := New(path, cacheVersion)
	if err := c.Write(entryFull("u1", "h1", 1000, time.Now().Unix(), 100, "", rawTag("only"), cacheVersion)); err != nil {
		t.Fatalf("Write: %v", err)
	}
	outs, err := c.ReadFresh(time.Hour, 10)
	if err != nil {
		t.Fatalf("ReadFresh: %v", err)
	}
	if len(outs) != 1 {
		t.Fatalf("len = %d, want 1 (n > len)", len(outs))
	}
}

// failingTmpFile — мот tmpFile для кэша, который падает на заданной операции.
type failingTmpFile struct {
	failOn         string // "chmod", "write", "close"
	failErr        error
	writeCalls     int
	failWriteAfter int // после какого вызова Write падать (1 = первый, 2 = второй)
	written        bool
	closed         bool
}

func (f *failingTmpFile) Chmod(os.FileMode) error {
	if f.failOn == "chmod" {
		return f.failErr
	}
	return nil
}
func (f *failingTmpFile) Write(p []byte) (int, error) {
	if f.failOn == "write" {
		f.writeCalls++
		if f.writeCalls >= f.failWriteAfter {
			return 0, f.failErr
		}
	}
	f.written = true
	return len(p), nil
}
func (f *failingTmpFile) Close() error {
	if f.failOn == "close" {
		return f.failErr
	}
	f.closed = true
	return nil
}
func (f *failingTmpFile) Name() string { return "failing-tmp" }

func TestDefaultPath(t *testing.T) {
	orig := os.Getenv("OCVPN_STATE_DIR")
	t.Setenv("OCVPN_STATE_DIR", "/tmp/test-state")
	defer func() { os.Setenv("OCVPN_STATE_DIR", orig) }()

	path := DefaultPath()
	if path != "/tmp/test-state/balance_cache.ndjson" {
		t.Errorf("DefaultPath = %q, want /tmp/test-state/balance_cache.ndjson", path)
	}
}

func TestDefaultPathNoStateDir(t *testing.T) {
	origState := os.Getenv("OCVPN_STATE_DIR")
	origHome := os.Getenv("HOME")
	os.Setenv("OCVPN_STATE_DIR", "")
	os.Setenv("HOME", "")
	defer func() {
		os.Setenv("OCVPN_STATE_DIR", origState)
		os.Setenv("HOME", origHome)
	}()

	path := DefaultPath()
	if path != "" {
		t.Errorf("DefaultPath = %q, want empty when no OCVPN_STATE_DIR and no HOME", path)
	}
}

func TestLegacyPathNoTmpdir(t *testing.T) {
	orig := os.Getenv("TMPDIR")
	os.Setenv("TMPDIR", "")
	defer func() { os.Setenv("TMPDIR", orig) }()

	path := LegacyPath()
	if path == "" {
		t.Error("LegacyPath should not be empty when TMPDIR is unset")
	}
}

func TestWriteEmptyPath(t *testing.T) {
	c := New("", cacheVersion)
	if err := c.Write(entry("u", "h", 443, time.Now().Unix(), fullOutbound(), cacheVersion)); err == nil {
		t.Fatal("expected error for empty path")
	}
}

func TestWriteCreateTmpError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "balance_cache.ndjson")
	c := New(path, cacheVersion)

	orig := newTmpFile
	newTmpFile = func(dir, pattern string) (tmpFile, error) {
		return nil, os.ErrNotExist
	}
	defer func() { newTmpFile = orig }()

	if err := c.Write(entry("u", "h", 443, time.Now().Unix(), fullOutbound(), cacheVersion)); err == nil {
		t.Fatal("expected error for create tmp failure")
	}
}

func TestWriteChmodError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "balance_cache.ndjson")
	c := New(path, cacheVersion)

	orig := newTmpFile
	newTmpFile = func(dir, pattern string) (tmpFile, error) {
		return &failingTmpFile{failOn: "chmod", failErr: os.ErrPermission}, nil
	}
	defer func() { newTmpFile = orig }()

	if err := c.Write(entry("u", "h", 443, time.Now().Unix(), fullOutbound(), cacheVersion)); err == nil {
		t.Fatal("expected error for chmod failure")
	}
}

func TestWriteWriteExistingError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "balance_cache.ndjson")
	c := New(path, cacheVersion)

	if err := c.Write(entry("u1", "h1", 1000, time.Now().Unix(), fullOutbound(), cacheVersion)); err != nil {
		t.Fatalf("initial Write: %v", err)
	}

	orig := newTmpFile
	newTmpFile = func(dir, pattern string) (tmpFile, error) {
		return &failingTmpFile{failOn: "write", failErr: os.ErrInvalid}, nil
	}
	defer func() { newTmpFile = orig }()

	if err := c.Write(entry("u2", "h2", 2000, time.Now().Unix(), fullOutbound(), cacheVersion)); err == nil {
		t.Fatal("expected error for write existing failure")
	}
}

func TestWriteWriteLineError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "balance_cache.ndjson")
	c := New(path, cacheVersion)

	orig := newTmpFile
	newTmpFileCall := 0
	newTmpFile = func(dir, pattern string) (tmpFile, error) {
		newTmpFileCall++
		if newTmpFileCall == 2 {
			return &failingTmpFile{
				failOn:         "write",
				failErr:        os.ErrInvalid,
				failWriteAfter: 2,
			}, nil
		}
		return os.CreateTemp(dir, pattern)
	}
	defer func() { newTmpFile = orig }()

	if err := c.Write(entry("u1", "h1", 1000, time.Now().Unix(), fullOutbound(), cacheVersion)); err != nil {
		t.Fatalf("initial Write: %v", err)
	}
	if err := c.Write(entry("u2", "h2", 2000, time.Now().Unix(), fullOutbound(), cacheVersion)); err == nil {
		t.Fatal("expected error for write line failure")
	}
}

func TestWriteCloseError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "balance_cache.ndjson")
	c := New(path, cacheVersion)

	orig := newTmpFile
	newTmpFile = func(dir, pattern string) (tmpFile, error) {
		return &failingTmpFile{failOn: "close", failErr: os.ErrInvalid}, nil
	}
	defer func() { newTmpFile = orig }()

	if err := c.Write(entry("u", "h", 443, time.Now().Unix(), fullOutbound(), cacheVersion)); err == nil {
		t.Fatal("expected error for close failure")
	}
}

func TestWriteRenameError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "balance_cache.ndjson")
	c := New(path, cacheVersion)

	origNewTmpFile := newTmpFile
	newTmpFile = func(dir, pattern string) (tmpFile, error) {
		return os.CreateTemp(dir, pattern)
	}
	origOsRename := osRename
	osRename = func(old, new string) error {
		return os.ErrInvalid
	}
	defer func() {
		newTmpFile = origNewTmpFile
		osRename = origOsRename
	}()

	if err := c.Write(entry("u", "h", 443, time.Now().Unix(), fullOutbound(), cacheVersion)); err == nil {
		t.Fatal("expected error for rename failure")
	}
}

func TestReadFreshStatError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "balance_cache.ndjson")
	c := New(path, cacheVersion)

	origOsStat := osStat
	osStat = func(name string) (os.FileInfo, error) {
		return nil, os.ErrInvalid
	}
	defer func() { osStat = origOsStat }()

	if _, err := c.ReadFresh(time.Hour, 0); err == nil {
		t.Fatal("expected error for stat failure")
	}
}

func TestReadFreshEmptyPath(t *testing.T) {
	c := New("", cacheVersion)
	outs, err := c.ReadFresh(time.Hour, 0)
	if err != nil {
		t.Fatalf("ReadFresh empty path: %v", err)
	}
	if outs != nil {
		t.Errorf("outs = %v, want nil for empty path", outs)
	}
}

func TestDefaultPathHome(t *testing.T) {
	origState := os.Getenv("OCVPN_STATE_DIR")
	origHome := os.Getenv("HOME")
	os.Setenv("OCVPN_STATE_DIR", "")
	os.Setenv("HOME", "/tmp/test-home")
	defer func() {
		os.Setenv("OCVPN_STATE_DIR", origState)
		os.Setenv("HOME", origHome)
	}()

	path := DefaultPath()
	if path != "/tmp/test-home/.local/share/ocvpn/balance_cache.ndjson" {
		t.Errorf("DefaultPath = %q, want /tmp/test-home/.local/share/ocvpn/balance_cache.ndjson", path)
	}
}

func TestLegacyPathTmpdir(t *testing.T) {
	orig := os.Getenv("TMPDIR")
	os.Setenv("TMPDIR", "/tmp/custom-tmp")
	defer func() { os.Setenv("TMPDIR", orig) }()

	path := LegacyPath()
	if path != "/tmp/custom-tmp/balance_cache.ndjson" {
		t.Errorf("LegacyPath = %q, want /tmp/custom-tmp/balance_cache.ndjson", path)
	}
}

func TestWriteMarshalError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "balance_cache.ndjson")
	c := New(path, cacheVersion)

	orig := jsonMarshal
	jsonMarshal = func(v interface{}) ([]byte, error) {
		return nil, os.ErrInvalid
	}
	defer func() { jsonMarshal = orig }()

	if err := c.Write(entry("u", "h", 443, time.Now().Unix(), fullOutbound(), cacheVersion)); err == nil {
		t.Fatal("expected error for marshal failure")
	}
}

func TestWriteReadExistingError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "balance_cache.ndjson")
	c := New(path, cacheVersion)

	if err := c.Write(entry("u1", "h1", 1000, time.Now().Unix(), fullOutbound(), cacheVersion)); err != nil {
		t.Fatalf("initial Write: %v", err)
	}

	orig := osReadFile
	osReadFile = func(name string) ([]byte, error) {
		return nil, os.ErrInvalid
	}
	defer func() { osReadFile = orig }()

	if err := c.Write(entry("u2", "h2", 2000, time.Now().Unix(), fullOutbound(), cacheVersion)); err == nil {
		t.Fatal("expected error for read existing failure")
	}
}

func TestReadFreshOpenError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "balance_cache.ndjson")
	c := New(path, cacheVersion)

	orig := osOpen
	osOpen = func(name string) (io.Reader, error) {
		return nil, os.ErrInvalid
	}
	defer func() { osOpen = orig }()

	if _, err := c.ReadFresh(time.Hour, 0); err == nil {
		t.Fatal("expected error for open failure")
	}
}

func TestReadFreshScannerError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "balance_cache.ndjson")
	c := New(path, cacheVersion)

	// Сначала создаём файл, чтобы osOpen прошёл успешно.
	if err := c.Write(entry("u", "h", 443, time.Now().Unix(), fullOutbound(), cacheVersion)); err != nil {
		t.Fatalf("initial Write: %v", err)
	}

	origScanner := newScanner
	newScanner = func(r io.Reader) *bufio.Scanner {
		return bufio.NewScanner(&errorReader{})
	}
	defer func() { newScanner = origScanner }()

	if _, err := c.ReadFresh(time.Hour, 0); err == nil {
		t.Fatal("expected error for scanner failure")
	}
}

// errorReader — читатель, который всегда возвращает ошибку.
type errorReader struct{}

func (errorReader) Read([]byte) (int, error) {
	return 0, os.ErrInvalid
}

func TestReadFreshEmptyLine(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "balance_cache.ndjson")

	// Пишем файл с пустой строкой посередине.
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	f.WriteString("{not valid json}\n")
	f.WriteString("\n")
	f.WriteString("{\"uri\":\"u\",\"host\":\"h\",\"port\":1000,\"ts\":" + strconv.FormatInt(time.Now().Unix(), 10) + `,"outbound":{},"v":"2"}` + "\n")
	f.Close()

	c := New(path, cacheVersion)
	outs, err := c.ReadFresh(time.Hour, 0)
	if err != nil {
		t.Fatalf("ReadFresh: %v", err)
	}
	if len(outs) != 1 {
		t.Fatalf("len = %d, want 1 (empty line skipped)", len(outs))
	}
}
