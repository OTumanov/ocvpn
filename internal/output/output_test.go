package output

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/OTumanov/ocvpn/internal/convert"
)

func mustOutbound(t *testing.T, obj map[string]json.RawMessage) convert.Outbound {
	t.Helper()
	raw, err := json.Marshal(obj)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return convert.Outbound{Raw: raw}
}

func objWith(protocol string, settings map[string]json.RawMessage) map[string]json.RawMessage {
	o := map[string]json.RawMessage{"protocol": json.RawMessage(`"` + protocol + `"`)}
	for k, v := range settings {
		o[k] = v
	}
	return o
}

func TestWriteNodes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nodes.json")

	outs := []convert.Outbound{
		mustOutbound(t, objWith("vless", map[string]json.RawMessage{
			"settings": json.RawMessage(`{"network":"tcp"}`),
		})),
		mustOutbound(t, objWith("vmess", map[string]json.RawMessage{
			"settings":       json.RawMessage(`{"network":"ws"}`),
			"streamSettings": json.RawMessage(`{"network":"ws"}`),
		})),
	}

	if err := Write(path, outs, "node-"); err != nil {
		t.Fatalf("Write: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}

	var nodes []struct {
		Tag            string          `json:"tag"`
		Protocol       string          `json:"protocol"`
		Settings       json.RawMessage `json:"settings,omitempty"`
		StreamSettings json.RawMessage `json:"streamSettings,omitempty"`
	}
	if err := json.Unmarshal(data, &nodes); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(nodes) != 2 {
		t.Fatalf("len = %d, want 2", len(nodes))
	}
	if nodes[0].Tag != "node-1" || nodes[0].Protocol != "vless" {
		t.Errorf("node[0] = tag=%q proto=%q, want tag=node-1 proto=vless", nodes[0].Tag, nodes[0].Protocol)
	}
	if nodes[1].Tag != "node-2" || nodes[1].Protocol != "vmess" {
		t.Errorf("node[1] = tag=%q proto=%q, want tag=node-2 proto=vmess", nodes[1].Tag, nodes[1].Protocol)
	}
	if string(nodes[1].StreamSettings) != `{"network":"ws"}` {
		var ss map[string]json.RawMessage
		if err := json.Unmarshal(nodes[1].StreamSettings, &ss); err != nil {
			t.Fatalf("unmarshal streamSettings: %v", err)
		}
		if string(ss["network"]) != `"ws"` {
			t.Errorf("node[1].streamSettings.network = %s, want \"ws\"", ss["network"])
		}
	}
}

func TestWriteEmpty(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nodes.json")

	if err := Write(path, nil, "node-"); err != nil {
		t.Fatalf("Write empty: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(data) != "[]\n" {
		t.Errorf("data = %q, want %q", string(data), "[]\n")
	}
}

func TestWritePermissions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nodes.json")

	if err := Write(path, nil, "node-"); err != nil {
		t.Fatalf("Write: %v", err)
	}

	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if fi.Mode().Perm() != 0o644 {
		t.Errorf("perm = %o, want 0644", fi.Mode().Perm())
	}
}

func TestWriteAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nodes.json")

	// Пишем валидный файл сначала.
	if err := Write(path, nil, "node-"); err != nil {
		t.Fatalf("initial Write: %v", err)
	}

	done := make(chan bool)
	go func() {
		for i := 0; i < 100; i++ {
			data, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			var nodes []json.RawMessage
			if err := json.Unmarshal(data, &nodes); err != nil {
				t.Errorf("parallel reader saw partial JSON: %v", err)
				done <- true
				return
			}
		}
		done <- false
	}()

	// Перезаписываем много раз подряд.
	outs := []convert.Outbound{mustOutbound(t, objWith("vless", nil))}
	for i := 0; i < 50; i++ {
		if err := Write(path, outs, "node-"); err != nil {
			t.Fatalf("rewrite %d: %v", i, err)
		}
	}
	<-done
}

// failingTmpFile — мот tmpFile, который падает на заданной операции.
type failingTmpFile struct {
	failOn  string // "chmod", "write", "close"
	failErr error
	written bool
	closed  bool
}

func (f *failingTmpFile) Chmod(os.FileMode) error {
	if f.failOn == "chmod" {
		return f.failErr
	}
	return nil
}
func (f *failingTmpFile) Write(p []byte) (int, error) {
	if f.failOn == "write" {
		return 0, f.failErr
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

func TestWriteParseError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nodes.json")

	// outbound с битым JSON.
	outs := []convert.Outbound{{Raw: []byte(`{not json}`)}}
	if err := Write(path, outs, "node-"); err == nil {
		t.Fatal("expected error for bad outbound JSON")
	}
}

func TestWriteCreateTmpError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nodes.json")

	orig := newTmpFile
	newTmpFile = func(dir, pattern string) (tmpFile, error) {
		return nil, os.ErrNotExist
	}
	defer func() { newTmpFile = orig }()

	outs := []convert.Outbound{mustOutbound(t, objWith("vless", nil))}
	if err := Write(path, outs, "node-"); err == nil {
		t.Fatal("expected error for create tmp failure")
	}
}

func TestWriteChmodError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nodes.json")

	orig := newTmpFile
	newTmpFile = func(dir, pattern string) (tmpFile, error) {
		return &failingTmpFile{failOn: "chmod", failErr: os.ErrPermission}, nil
	}
	defer func() { newTmpFile = orig }()

	outs := []convert.Outbound{mustOutbound(t, objWith("vless", nil))}
	if err := Write(path, outs, "node-"); err == nil {
		t.Fatal("expected error for chmod failure")
	}
}

func TestWriteWriteError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nodes.json")

	orig := newTmpFile
	newTmpFile = func(dir, pattern string) (tmpFile, error) {
		return &failingTmpFile{failOn: "write", failErr: os.ErrInvalid}, nil
	}
	defer func() { newTmpFile = orig }()

	outs := []convert.Outbound{mustOutbound(t, objWith("vless", nil))}
	if err := Write(path, outs, "node-"); err == nil {
		t.Fatal("expected error for write failure")
	}
}

func TestWriteCloseError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nodes.json")

	orig := newTmpFile
	newTmpFile = func(dir, pattern string) (tmpFile, error) {
		return &failingTmpFile{failOn: "close", failErr: os.ErrInvalid}, nil
	}
	defer func() { newTmpFile = orig }()

	outs := []convert.Outbound{mustOutbound(t, objWith("vless", nil))}
	if err := Write(path, outs, "node-"); err == nil {
		t.Fatal("expected error for close failure")
	}
}

func TestWriteRenameError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nodes.json")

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

	outs := []convert.Outbound{mustOutbound(t, objWith("vless", nil))}
	if err := Write(path, outs, "node-"); err == nil {
		t.Fatal("expected error for rename failure")
	}
}

func TestWriteMarshalError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nodes.json")

	orig := jsonMarshalIndent
	jsonMarshalIndent = func(v interface{}, prefix, indent string) ([]byte, error) {
		return nil, os.ErrInvalid
	}
	defer func() { jsonMarshalIndent = orig }()

	outs := []convert.Outbound{mustOutbound(t, objWith("vless", nil))}
	if err := Write(path, outs, "node-"); err == nil {
		t.Fatal("expected error for marshal failure")
	}
}
