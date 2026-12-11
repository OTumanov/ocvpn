// Package report пишет report.json — отчёт по каждому кандидату пробы,
// и вычисляет exit-код ocvpn-probe по числу валидных нод.
//
// URI в Entry содержит потенциальные секреты (пароли/ключи в ссылке
// подписки), поэтому файл пишется с правами 0600.
package report

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

var (
	marshalIndent = json.MarshalIndent
	createTemp    = os.CreateTemp
	chmodFile     = func(f *os.File, mode os.FileMode) error { return f.Chmod(mode) }
	writeFile     = func(f *os.File, b []byte) (int, error) { return f.Write(b) }
	closeFile     = func(f *os.File) error { return f.Close() }
	renameFile    = os.Rename
	removeFile    = os.Remove
)

// Class классифицирует результат пробы одного кандидата.
type Class string

const (
	// ClassOk — прокси через ноду ответил 2xx/3xx.
	ClassOk Class = "ok"
	// ClassBlockedCountry — 403/451 или страна в блок-листе.
	ClassBlockedCountry Class = "blocked_country"
	// ClassDead — 000/timeout, нода мертва.
	ClassDead Class = "dead"
	// ClassConvertError — не удалось собрать конфиг xray из URI.
	ClassConvertError Class = "convert_error"
	// ClassQuarantined — пара host:port в карантине, не проверялась.
	ClassQuarantined Class = "quarantined"
)

// Entry — одна строка report.json.
type Entry struct {
	URI       string `json:"uri"`
	Host      string `json:"host"`
	Port      int    `json:"port"`
	Class     Class  `json:"class"`
	ExitIP    string `json:"exit_ip"`
	Country   string `json:"country"`
	LatencyMS int    `json:"latency_ms"`
	Reason    string `json:"reason"`
}

// Write записывает entries в path атомарно (tmp + rename) с правами 0600.
// Порядок записей детерминирован: они сортируются по всем полям, поэтому
// на выход не влияет порядок элементов входного слайса.
func Write(path string, entries []Entry) error {
	out := make([]Entry, len(entries))
	copy(out, entries)
	sort.Slice(out, func(i, j int) bool {
		a, b := &out[i], &out[j]
		if a.URI != b.URI {
			return a.URI < b.URI
		}
		if a.Host != b.Host {
			return a.Host < b.Host
		}
		if a.Port != b.Port {
			return a.Port < b.Port
		}
		if a.Class != b.Class {
			return a.Class < b.Class
		}
		if a.ExitIP != b.ExitIP {
			return a.ExitIP < b.ExitIP
		}
		if a.Country != b.Country {
			return a.Country < b.Country
		}
		if a.LatencyMS != b.LatencyMS {
			return a.LatencyMS < b.LatencyMS
		}
		return a.Reason < b.Reason
	})

	data, err := marshalIndent(out, "", "  ")
	if err != nil {
		return fmt.Errorf("report: marshal: %w", err)
	}
	data = append(data, '\n')

	dir := filepath.Dir(path)
	tmp, err := createTemp(dir, ".report-*.tmp")
	if err != nil {
		return fmt.Errorf("report: create tmp: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		tmp.Close()
		removeFile(tmpName)
	}
	if err := chmodFile(tmp, 0o600); err != nil {
		cleanup()
		return fmt.Errorf("report: chmod tmp: %w", err)
	}
	if _, err := writeFile(tmp, data); err != nil {
		cleanup()
		return fmt.Errorf("report: write tmp: %w", err)
	}
	if err := closeFile(tmp); err != nil {
		removeFile(tmpName)
		return fmt.Errorf("report: close tmp: %w", err)
	}
	if err := renameFile(tmpName, path); err != nil {
		removeFile(tmpName)
		return fmt.Errorf("report: rename: %w", err)
	}
	return nil
}

// ExitCode возвращает код завершения ocvpn-probe:
//
//	0 — валидных >= n (полный успех);
//	3 — валидных 1..n-1 (частичный успех);
//	1 — валидных 0.
//
// Ошибки конфигурации (2) возвращаются вызывающей стороной,
// эта функция их не обрабатывает.
func ExitCode(valid, n int) int {
	switch {
	case valid >= n:
		return 0
	case valid == 0:
		return 1
	default: // 1..n-1
		return 3
	}
}
