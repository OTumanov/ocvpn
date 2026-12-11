package report

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestWriteAtomic0600Deterministic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "report.json")

	entries := []Entry{
		{URI: "vless://b@host2:443", Host: "host2", Port: 443, Class: ClassDead, ExitIP: "1.1.1.1", Country: "RU", LatencyMS: 10, Reason: "timeout"},
		{URI: "vless://a@host1:443", Host: "host1", Port: 443, Class: ClassOk, ExitIP: "2.2.2.2", Country: "US", LatencyMS: 5, Reason: "ok"},
	}
	if err := Write(path, entries); err != nil {
		t.Fatalf("Write: %v", err)
	}

	// следов tmp-файла не осталось: renamed на итоговое имя
	names, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	for _, e := range names {
		if e.Name() == "report.json" {
			continue
		}
		t.Fatalf("leftover tmp file: %s", e.Name())
	}

	// права 0600 (в URI могут быть секреты)
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode=%o, want 0600", fi.Mode().Perm())
	}

	var got []Entry
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	// детерминированный порядок: хоть вход был b, a — выход упорядочен
	want := []Entry{
		{URI: "vless://a@host1:443", Host: "host1", Port: 443, Class: ClassOk, ExitIP: "2.2.2.2", Country: "US", LatencyMS: 5, Reason: "ok"},
		{URI: "vless://b@host2:443", Host: "host2", Port: 443, Class: ClassDead, ExitIP: "1.1.1.1", Country: "RU", LatencyMS: 10, Reason: "timeout"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("mismatch\nwant: %+v\n got: %+v", want, got)
	}

	// повторная запись того же набора даёт идентичные байты
	b2, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read2: %v", err)
	}
	if err := Write(path, entries); err != nil {
		t.Fatalf("Write2: %v", err)
	}
	b3, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read3: %v", err)
	}
	if string(b2) != string(b3) {
		t.Fatal("non-deterministic output on rewrite")
	}
}

func TestWriteEmpty(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "report.json")
	if err := Write(path, nil); err != nil {
		t.Fatalf("Write empty: %v", err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(b) != "[]\n" {
		t.Fatalf("want []\\\\n, got %q", string(b))
	}
}

func TestWriteBadDir(t *testing.T) {
	path := filepath.Join("/no/such/dir/deep/report.json")
	if err := Write(path, nil); err == nil {
		t.Fatal("expected error for missing dir")
	}
}

func TestWriteRenameFail(t *testing.T) {
	dir := t.TempDir()
	// path указывает на существующий каталог — rename файла поверх каталога падает.
	path := filepath.Join(dir, "report.json")
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := Write(path, []Entry{{URI: "u", Host: "h", Port: 1, Class: ClassOk}}); err == nil {
		t.Fatal("expected rename error when target is a directory")
	}
}

func TestWriteSortOrderAllFields(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "report.json")
	// Записи различаются по одному полю на каждом уровне сравнения,
	// чтобы покрыть все ветки детерминированного компаратора.
	entries := []Entry{
		{URI: "u2", Host: "h", Port: 1, Class: ClassOk, ExitIP: "1.1.1.1", Country: "US", LatencyMS: 1, Reason: "a"},
		{URI: "u1", Host: "z", Port: 9, Class: ClassDead, ExitIP: "9.9.9.9", Country: "ZZ", LatencyMS: 9, Reason: "z"},
		{URI: "u1", Host: "a", Port: 9, Class: ClassDead, ExitIP: "9.9.9.9", Country: "ZZ", LatencyMS: 9, Reason: "z"},
		{URI: "u1", Host: "a", Port: 1, Class: ClassDead, ExitIP: "9.9.9.9", Country: "ZZ", LatencyMS: 9, Reason: "z"},
		{URI: "u1", Host: "a", Port: 1, Class: ClassBlockedCountry, ExitIP: "9.9.9.9", Country: "ZZ", LatencyMS: 9, Reason: "z"},
		{URI: "u1", Host: "a", Port: 1, Class: ClassBlockedCountry, ExitIP: "0.0.0.0", Country: "ZZ", LatencyMS: 9, Reason: "z"},
		{URI: "u1", Host: "a", Port: 1, Class: ClassBlockedCountry, ExitIP: "0.0.0.0", Country: "AA", LatencyMS: 9, Reason: "z"},
		{URI: "u1", Host: "a", Port: 1, Class: ClassBlockedCountry, ExitIP: "0.0.0.0", Country: "AA", LatencyMS: 1, Reason: "z"},
		{URI: "u1", Host: "a", Port: 1, Class: ClassBlockedCountry, ExitIP: "0.0.0.0", Country: "AA", LatencyMS: 1, Reason: "a"},
	}
	if err := Write(path, entries); err != nil {
		t.Fatalf("Write: %v", err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var got []Entry
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(got) != len(entries) {
		t.Fatalf("len=%d want %d", len(got), len(entries))
	}
	// Первый элемент должен быть минимальным по всем полям (u1, a, 1, blocked, 0.0.0.0, AA, 1, a).
	first := got[0]
	if first.URI != "u1" || first.Host != "a" || first.Port != 1 || first.Class != ClassBlockedCountry || first.ExitIP != "0.0.0.0" || first.Country != "AA" || first.LatencyMS != 1 || first.Reason != "a" {
		t.Fatalf("wrong first: %+v", first)
	}
	// Последний — u2.
	last := got[len(got)-1]
	if last.URI != "u2" {
		t.Fatalf("wrong last: %+v", last)
	}
	// Порядок полностью детерминирован.
	for i := 1; i < len(got); i++ {
		p, c := got[i-1], got[i]
		if p.URI > c.URI {
			t.Fatalf("not sorted at %d by URI: %+v > %+v", i, p, c)
		}
		if p.URI == c.URI && p.Host > c.Host {
			t.Fatalf("not sorted at %d by Host", i)
		}
	}
}

func TestWriteMarshalError(t *testing.T) {
	orig := marshalIndent
	marshalIndent = func(v any, prefix, indent string) ([]byte, error) {
		return nil, fmt.Errorf("boom")
	}
	t.Cleanup(func() { marshalIndent = orig })

	dir := t.TempDir()
	if err := Write(filepath.Join(dir, "r.json"), []Entry{{URI: "u"}}); err == nil {
		t.Fatal("expected marshal error")
	}
}

func TestWriteCreateTempError(t *testing.T) {
	orig := createTemp
	createTemp = func(dir, pattern string) (*os.File, error) {
		return nil, fmt.Errorf("nope")
	}
	t.Cleanup(func() { createTemp = orig })

	if err := Write(filepath.Join(t.TempDir(), "r.json"), nil); err == nil {
		t.Fatal("expected createTemp error")
	}
}

func TestWriteChmodError(t *testing.T) {
	orig := chmodFile
	chmodFile = func(f *os.File, mode os.FileMode) error { return fmt.Errorf("chmod fail") }
	t.Cleanup(func() { chmodFile = orig })
	if err := Write(filepath.Join(t.TempDir(), "r.json"), nil); err == nil {
		t.Fatal("expected chmod error")
	}
}

func TestWriteWriteError(t *testing.T) {
	orig := writeFile
	writeFile = func(f *os.File, b []byte) (int, error) { return 0, fmt.Errorf("write fail") }
	t.Cleanup(func() { writeFile = orig })
	if err := Write(filepath.Join(t.TempDir(), "r.json"), nil); err == nil {
		t.Fatal("expected write error")
	}
}

func TestWriteCloseError(t *testing.T) {
	orig := closeFile
	closeFile = func(f *os.File) error {
		_ = f.Close() // реально закрываем, чтобы не утек fd
		return fmt.Errorf("close fail")
	}
	t.Cleanup(func() { closeFile = orig })
	if err := Write(filepath.Join(t.TempDir(), "r.json"), nil); err == nil {
		t.Fatal("expected close error")
	}
}

func TestWriteRenameErrorInjected(t *testing.T) {
	orig := renameFile
	renameFile = func(oldpath, newpath string) error { return fmt.Errorf("rename fail") }
	t.Cleanup(func() { renameFile = orig })
	if err := Write(filepath.Join(t.TempDir(), "r.json"), nil); err == nil {
		t.Fatal("expected rename error")
	}
}

func TestExitCode(t *testing.T) {
	tests := []struct {
		name  string
		valid int
		n     int
		want  int
	}{
		{"ноль валидных -> 1", 0, 5, 1},
		{"один валидный из пяти -> 3", 1, 5, 3},
		{"n-1 валидных -> 3", 4, 5, 3},
		{"ровно n валидных -> 0", 5, 5, 0},
		{"больше n валидных -> 0", 7, 5, 0},
		{"n=1, ноль -> 1", 0, 1, 1},
		{"n=1, один -> 0", 1, 1, 0},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			if got := ExitCode(tc.valid, tc.n); got != tc.want {
				t.Fatalf("ExitCode(%d,%d)=%d, want %d", tc.valid, tc.n, got, tc.want)
			}
		})
	}
}
