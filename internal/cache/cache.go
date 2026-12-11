// Package cache реализует NDJSON-кэш валидных нод для тёплого старта.
//
// Формат строки: {"uri","host","port","ts","outbound","v"}.
// outbound — готовый полный outbound (тёплый старт не конвертирует);
// v — версия схемы; запись с чужой v игнорируется.
// URI = секреты, поэтому файл пишется с правами 0600.
package cache

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/OTumanov/ocvpn/internal/convert"
)

const (
	cacheVersion  = "1"
	cacheFileName = "balance_cache.ndjson"
)

// Entry — одна запись NDJSON-кэша.
type Entry struct {
	URI      string          `json:"uri"`
	Host     string          `json:"host"`
	Port     int             `json:"port"`
	TS       int64           `json:"ts"`
	Outbound json.RawMessage `json:"outbound"`
	V        string          `json:"v"`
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

// Write добавляет запись в кэш атомарно (tmp + rename) с правами 0600.
// При OCVPN_CACHE=0 запись пропускается.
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

	// Читаем существующие строки.
	var existing []byte
	if fi, err := osStat(c.path); err == nil {
		_ = fi
		existing, err = osReadFile(c.path)
		if err != nil {
			return fmt.Errorf("cache: read existing: %w", err)
		}
	}

	dir := filepath.Dir(c.path)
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
	if err := osRename(tmpName, c.path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("cache: rename: %w", err)
	}
	return nil
}

// ReadFresh возвращает outbound'ы из кэша: только записи с текущей версией v,
// возрастом не более ttl (по ts, не mtime). Битые строки пропускаются,
// дубли host:port схлопываются (первая запись выигрывает).
// При OCVPN_CACHE=0 возвращает nil, nil.
// Если основного файла нет, читает старый путь $TMPDIR/balance_cache.ndjson
// один раз (fallback, без записи туда).
func (c *Cache) ReadFresh(ttl time.Duration) ([]convert.Outbound, error) {
	if cacheDisabled() {
		return nil, nil
	}
	if c.path == "" {
		return nil, nil
	}

	path := c.path
	if fi, err := osStat(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			legacy := LegacyPath()
			if legacy != "" {
				if _, err := osStat(legacy); err == nil {
					path = legacy
				}
			}
		} else {
			return nil, err
		}
	} else {
		_ = fi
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

	now := time.Now()
	cutoff := now.Add(-ttl)
	seen := make(map[string]bool)
	var outs []convert.Outbound

	scanner := newScanner(f)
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
		if e.V != c.v {
			continue // чужой версия — игнорируем
		}
		ts := time.Unix(e.TS, 0)
		if ts.Before(cutoff) {
			continue // устарело
		}
		key := e.Host + ":" + strconv.Itoa(e.Port)
		if seen[key] {
			continue // дубль — пропускаем
		}
		seen[key] = true
		outs = append(outs, convert.Outbound{Raw: e.Outbound})
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("cache: read %s: %w", path, err)
	}
	return outs, nil
}
