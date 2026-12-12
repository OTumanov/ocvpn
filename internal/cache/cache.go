// Package cache реализует NDJSON-кэш валидных нод для тёплого старта.
//
// Формат строки: {"uri","host","port","ts","outbound","latency_ms","country","v"}.
// outbound — готовый полный outbound (тёплый старт не конвертирует);
// latency_ms — замеренная латентность (мс), country — код страны (может быть пустым);
// v — версия схемы; запись с чужой v игнорируется.
// Одна запись на host:port: Write делает upsert.
// URI = секреты, поэтому файл пишется с правами 0600.
package cache

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/OTumanov/ocvpn/internal/convert"
)

const (
	cacheVersion  = "2"
	cacheFileName = "balance_cache.ndjson"
)

// Entry — одна запись NDJSON-кэша.
type Entry struct {
	URI       string          `json:"uri"`
	Host      string          `json:"host"`
	Port      int             `json:"port"`
	TS        int64           `json:"ts"`
	Outbound  json.RawMessage `json:"outbound"`
	LatencyMS int             `json:"latency_ms"`
	Country   string          `json:"country"`
	V         string          `json:"v"`
}

// Cache — NDJSON кэш записей нод.
type Cache struct {
	path string
	v    string
}

// New создаёт кэш с заданным путём и версией.
func New(path, v string) *Cache {
	return &Cache{path: path, v: v}
}

// DefaultPath возвращает путь к кэшу по умолчанию:
// ${OCVPN_STATE_DIR:-$HOME/.local/share/ocvpn}/balance_cache.ndjson.
// Если не задано ни OCVPN_STATE_DIR, ни HOME — возвращает "".
func DefaultPath() string {
	if dir := os.Getenv("OCVPN_STATE_DIR"); dir != "" {
		return filepath.Join(dir, cacheFileName)
	}
	if home := os.Getenv("HOME"); home != "" {
		return filepath.Join(home, ".local", "share", "ocvpn", cacheFileName)
	}
	return ""
}

// LegacyPath возвращает старый путь $TMPDIR/balance_cache.ndjson.
func LegacyPath() string {
	if tmp := os.Getenv("TMPDIR"); tmp != "" {
		return filepath.Join(tmp, cacheFileName)
	}
	return filepath.Join(os.TempDir(), cacheFileName)
}

// cacheDisabled возвращает true, если OCVPN_CACHE=0.
func cacheDisabled() bool {
	return os.Getenv("OCVPN_CACHE") == "0"
}

// tmpFile — временный файл для атомарной записи кэша.
type tmpFile interface {
	Chmod(os.FileMode) error
	Write([]byte) (int, error)
	Close() error
	Name() string
}

var (
	// newTmpFile создаёт временный файл. Переменная Package-level позволяет
	// тестам подставить мот, возвращающий ошибку на нужной операции.
	newTmpFile = func(dir, pattern string) (tmpFile, error) {
		return os.CreateTemp(dir, pattern)
	}
	// osRename переименовывает файл. Переменная Package-level позволяет
	// тестам подставить мот, возвращающий ошибку.
	osRename = os.Rename
	// osStat возвращает информацию о файле. Переменная Package-level позволяет
	// тестам подставить мот, возвращающий ошибку.
	osStat = os.Stat
	// osReadFile читает файл. Переменная Package-level позволяет
	// тестам подставить мот, возвращающий ошибку.
	osReadFile = os.ReadFile
	// osOpen открывает файл для чтения. Переменная Package-level позволяет
	// тестам подставить мот, возвращающий ошибку.
	osOpen = func(name string) (io.Reader, error) {
		return os.Open(name)
	}
	// jsonMarshal маршалит JSON. Переменная Package-level позволяет
	// тестам подставить мот, возвращающий ошибку.
	jsonMarshal = json.Marshal
	// newScanner создаёт сканер для чтения кэша. Переменная Package-level
	// позволяет тестам подставить мот, возвращающий сканер с ошибкой.
	newScanner = func(r io.Reader) *bufio.Scanner {
		return bufio.NewScanner(r)
	}
)

// readKeptExisting читает существующий кэш и возвращает его содержимое без
// строк с заданным host:port (upsert: старая запись вытесняется).
// Строки, не парсящиеся как Entry, и строки с другим host:port сохраняются.
// Отсутствие файла — не ошибка (возвращает nil).
func readKeptExisting(path, key string) ([]byte, error) {
	if _, err := osStat(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("cache: stat existing: %w", err)
	}
	data, err := osReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("cache: read existing: %w", err)
	}
	var kept []byte
	scanner := newScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		raw := scanner.Bytes()
		var e Entry
		if err := json.Unmarshal(raw, &e); err == nil {
			if e.Host+":"+strconv.Itoa(e.Port) == key {
				continue // upsert: старая запись вытесняется
			}
		}
		kept = append(kept, raw...)
		kept = append(kept, '\n')
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("cache: scan existing: %w", err)
	}
	return kept, nil
}

// writeFileAtomic записывает existing и line в path атомарно (tmp + rename) с правами 0600.
func writeFileAtomic(path string, existing, line []byte) error {
	dir := filepath.Dir(path)
	tmp, err := newTmpFile(dir, ".cache-*.tmp")
	if err != nil {
		return fmt.Errorf("cache: create tmp: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("cache: chmod tmp: %w", err)
	}
	if _, err := tmp.Write(existing); err != nil {
		cleanup()
		return fmt.Errorf("cache: write existing: %w", err)
	}
	if _, err := tmp.Write(line); err != nil {
		cleanup()
		return fmt.Errorf("cache: write entry: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("cache: close tmp: %w", err)
	}
	if err := osRename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("cache: rename: %w", err)
	}
	return nil
}

// Write выполняет upsert записи по host:port: существующая запись с тем же
// host:port заменяется новой. Запись атомарна (tmp + rename), права 0600.
// Строки, которые не парсятся как Entry, и записи с другим host:port
// сохраняются без изменений. При OCVPN_CACHE=0 запись пропускается.
func (c *Cache) Write(entry Entry) error {
	if cacheDisabled() {
		return nil
	}
	if c.path == "" {
		return fmt.Errorf("cache: path not set")
	}

	line, err := jsonMarshal(entry)
	if err != nil {
		return fmt.Errorf("cache: marshal entry: %w", err)
	}
	line = append(line, '\n')

	existing, err := readKeptExisting(c.path, entry.Host+":"+strconv.Itoa(entry.Port))
	if err != nil {
		return err
	}
	return writeFileAtomic(c.path, existing, line)
}

// resolveReadPath выбирает файл для чтения: основной, а если его нет —
// legacy-путь $TMPDIR/balance_cache.ndjson. Не-NotExist ошибка stat — наружу.
func resolveReadPath(path string) (string, error) {
	if _, err := osStat(path); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		if legacy := LegacyPath(); legacy != "" {
			if _, err := osStat(legacy); err == nil {
				return legacy, nil
			}
		}
	}
	return path, nil
}

// readFreshEntries читает записи кэша: только свежее текущей версии,
// битые строки пропускаются, дубли host:port схлопываются (побеждает
// наиболее свежая запись по ts).
func readFreshEntries(r io.Reader, version string, cutoff time.Time) ([]Entry, error) {
	hostPort := make(map[string]int) // host:port -> индекс в entries
	var entries []Entry
	scanner := newScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		var e Entry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			continue // битая строка — пропускаем
		}
		if e.V != version {
			continue // чужая версия — игнорируем
		}
		if time.Unix(e.TS, 0).Before(cutoff) {
			continue // устарело
		}
		key := e.Host + ":" + strconv.Itoa(e.Port)
		if idx, ok := hostPort[key]; ok {
			if e.TS > entries[idx].TS {
				entries[idx] = e // дубль: побеждает свежая запись
			}
			continue
		}
		hostPort[key] = len(entries)
		entries = append(entries, e)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return entries, nil
}

// topN ограничивает срез n первыми элементами; n <= 0 возвращает всё.
func topN(entries []Entry, n int) []Entry {
	if n > 0 && len(entries) > n {
		return entries[:n]
	}
	return entries
}

// lessEntry сортирует по latency_ms, при равенстве — по uri, затем по port.
func lessEntry(a, b Entry) bool {
	if a.LatencyMS == b.LatencyMS {
		if a.URI == b.URI {
			return a.Port < b.Port
		}
		return a.URI < b.URI
	}
	return a.LatencyMS < b.LatencyMS
}

// ReadFresh возвращает outbound'ы из кэша: только записи с текущей версией v,
// возрастом не более ttl (по ts, не mtime). Битые строки пропускаются,
// дубли host:port схлопываются (побеждает свежая запись по ts), результат
// отсортирован по latency_ms по возрастанию (при равенстве — по uri, затем
// по port). n > 0 ограничивает ответ топ-n; n <= 0 возвращает все свежие.
// При OCVPN_CACHE=0 возвращает nil, nil.
// Если основного файла нет, читает старый путь $TMPDIR/balance_cache.ndjson
// один раз (fallback, без записи туда).
func (c *Cache) ReadFresh(ttl time.Duration, n int) ([]convert.Outbound, error) {
	if cacheDisabled() || c.path == "" {
		return nil, nil
	}

	path, err := resolveReadPath(c.path)
	if err != nil {
		return nil, err
	}

	f, err := osOpen(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer func() {
		if c, ok := f.(io.Closer); ok {
			c.Close()
		}
	}()

	entries, err := readFreshEntries(f, c.v, time.Now().Add(-ttl))
	if err != nil {
		return nil, fmt.Errorf("cache: read %s: %w", path, err)
	}

	sort.SliceStable(entries, func(i, j int) bool { return lessEntry(entries[i], entries[j]) })
	entries = topN(entries, n)

	outs := make([]convert.Outbound, 0, len(entries))
	for _, e := range entries {
		outs = append(outs, convert.Outbound{Raw: e.Outbound})
	}
	return outs, nil
}
