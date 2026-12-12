package quarantine

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fixture(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "quarantine.tsv")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	return p
}

func future(t *testing.T) int64 {
	t.Helper()
	return time.Now().Add(time.Hour).Unix()
}

func TestLoadValid(t *testing.T) {
	p := fixture(t, fmt.Sprintf("example.com\t443\t1.2.3.4\t%d\tgeo-block: RU\n", future(t)))
	entries, err := Load(p)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("want 1 entry, got %d: %+v", len(entries), entries)
	}
	e := entries[0]
	if e.Host != "example.com" || e.Port != 443 || e.ExitIP != "1.2.3.4" || e.Reason != "geo-block: RU" {
		t.Fatalf("bad fields: %+v", e)
	}
	if !e.Exp.After(time.Now()) {
		t.Fatalf("exp must be in the future: %v", e.Exp)
	}
}

func TestLoadSkipsCommentsAndBlanks(t *testing.T) {
	p := fixture(t, "# это комментарий\n\n  \nhost2.com\t80\t\t5\tпричина без ip и с пустым exp?\n")
	// "5" в поле exp — число, но в прошлом (5 сек с эпоки) — запись игнорируется.
	entries, err := Load(p)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("want 0 entries (blank/comment/past-exp skipped), got %d: %+v", len(entries), entries)
	}
	if len(LoadWarnings) != 0 {
		t.Fatalf("want no warnings for skippable lines, got: %v", LoadWarnings)
	}
}

func TestLoadBrokenLines(t *testing.T) {
	far := future(t)
	p := fixture(t, strings.Join([]string{
		"good.com\t443\t1.1.1.1\t" + fmt.Sprint(far) + "\tok",
		"only\tthree\tfields",
		"six\tfields\t1.1.1.1\t" + fmt.Sprint(far) + "\ttoo\tmany",
		"badport\tnotaport\t1.1.1.1\t" + fmt.Sprint(far) + "\tr",
		"baddxp\t443\t1.1.1.1\tnotanumber\tr",
	}, "\n")+"\n")
	entries, err := Load(p)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("want 1 valid entry, got %d: %+v", len(entries), entries)
	}
	if entries[0].Host != "good.com" {
		t.Fatalf("bad entry: %+v", entries[0])
	}
	if len(LoadWarnings) < 4 {
		t.Fatalf("want warnings for 4 broken lines, got %d: %v", len(LoadWarnings), LoadWarnings)
	}
	for _, w := range LoadWarnings {
		if !strings.Contains(w, "line") {
			t.Fatalf("warning missing line info: %q", w)
		}
	}
}

func TestLoadPastExpIgnored(t *testing.T) {
	far := future(t)
	p := fixture(t, strings.Join([]string{
		"old.com\t443\t1.1.1.1\t1\treally old",
		"fresh.com\t8443\t2.2.2.2\t" + fmt.Sprint(far) + "\tok",
	}, "\n")+"\n")
	entries, err := Load(p)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(entries) != 1 || entries[0].Host != "fresh.com" {
		t.Fatalf("past-exp entry must be ignored, got %d: %+v", len(entries), entries)
	}
}

func TestLoadCRLF(t *testing.T) {
	far := future(t)
	p := fixture(t, "crlf.com\t443\t3.3.3.3\t"+fmt.Sprint(far)+"\tcr\r\n")
	entries, err := Load(p)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(entries) != 1 || entries[0].Host != "crlf.com" || entries[0].Reason != "cr" {
		t.Fatalf("CRLF line not parsed: %+v", entries)
	}
}

func TestLoadMissingFile(t *testing.T) {
	entries, err := Load(filepath.Join(t.TempDir(), "does-not-exist.tsv"))
	if err != nil {
		t.Fatalf("missing file must not be an error: %v", err)
	}
	if entries != nil {
		t.Fatalf("want nil entries for missing file, got %d", len(entries))
	}
}

func TestLoadSymlinkLoop(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "loop.tsv")
	if err := os.Symlink(p, p); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	entries, err := Load(p)
	if err == nil {
		t.Fatal("expected error for symlink loop")
	}
	if entries != nil {
		t.Fatalf("want nil entries on open error, got %d", len(entries))
	}
}

func TestLoadPermissionDenied(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "q.tsv")
	if err := os.WriteFile(p, []byte("h\t1\tip\t9999999999\tr\n"), 0o000); err != nil {
		t.Fatalf("write: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(p, 0o644) })
	entries, err := Load(p)
	if err == nil {
		// Если тест запущен под root, чтение может быть разрешено — тогда пропускаем.
		if os.Geteuid() == 0 {
			t.Skip("running as root, permission test not meaningful")
		}
		t.Fatal("expected permission error")
	}
	if entries != nil {
		t.Fatalf("want nil entries on permission error, got %d", len(entries))
	}
}

func TestLoadIsDirectory(t *testing.T) {
	entries, err := Load(t.TempDir())
	if err == nil {
		t.Fatal("expected error when path is a directory")
	}
	if entries != nil {
		t.Fatalf("want nil entries on read error, got %d", len(entries))
	}
}

func TestLoadScannerErrorLongLine(t *testing.T) {
	// Строка длиннее MaxScanTokenSize (1MB) — scanner.Err() != nil.
	dir := t.TempDir()
	p := filepath.Join(dir, "q.tsv")
	long := strings.Repeat("a", 1024*1024+10) + "\n"
	if err := os.WriteFile(p, []byte(long), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	entries, err := Load(p)
	if err == nil {
		t.Fatal("expected scanner error for overlong line")
	}
	if entries != nil {
		t.Fatalf("want nil entries on scanner error, got %d", len(entries))
	}
}

func TestLoadZeroExp(t *testing.T) {
	// exp=0 — в прошлом (эпоха), запись игнорируется без warning.
	p := fixture(t, "h.com\t443\t1.1.1.1\t0\told\n")
	entries, err := Load(p)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("want 0 (exp=0 is past), got %+v", entries)
	}
}

func TestLoadBadPortNegative(t *testing.T) {
	// Отрицательный порт парсится Atoi, но IsBlocked сравнивает по значению.
	// Главное — строка не ломает загрузку: это валидное число, запись берётся
	// если exp в будущем (поведение как у Atoi).
	far := future(t)
	p := fixture(t, fmt.Sprintf("h.com\t-1\t1.1.1.1\t%d\treason\n", far))
	entries, err := Load(p)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(entries) != 1 || entries[0].Port != -1 {
		t.Fatalf("unexpected: %+v err=%v", entries, err)
	}
}

func TestIsBlocked(t *testing.T) {
	entries := []Entry{
		{Host: "h.com", Port: 443, ExitIP: "1.1.1.1", Exp: time.Now().Add(time.Hour)},
		{Host: "other.com", Port: 80, ExitIP: "", Exp: time.Now().Add(time.Hour)},
	}
	q := List(entries)

	tests := []struct {
		name   string
		host   string
		port   int
		exitIP string
		want   bool
	}{
		{"host:port совпадает", "h.com", 443, "", true},
		{"host:port совпадает, другой exit_ip", "h.com", 443, "9.9.9.9", true},
		{"exit_ip совпадает, другой хост:port", "nope.com", 444, "1.1.1.1", true},
		{"пустой exit_ip не матчит по ip", "h.com", 444, "", false},
		{"непустой exit_ip без совпадения", "nope.com", 9999, "9.9.9.9", false},
		{"ничего не совпадает", "nope.com", 9999, "", false},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			if got := q.IsBlocked(tc.host, tc.port, tc.exitIP); got != tc.want {
				t.Fatalf("IsBlocked(%q,%d,%q)=%v, want %v", tc.host, tc.port, tc.exitIP, got, tc.want)
			}
		})
	}
	if got := List(nil).IsBlocked("x", 1, ""); got {
		t.Fatalf("empty list: IsBlocked = %v, want false", got)
	}
	if got := q.IsBlocked("other.com", 80, ""); !got {
		t.Fatalf("other.com:80 by host:port = %v, want true", got)
	}
}
