// Package output пишет nodes.json — массив полных outbound'ов в порядке принятия
// с тегами prefix+N (1..N). Письмо атомарно (tmp + rename), права 0644
// (не секрет); пустой массив -> валидный JSON [].
package output

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/OTumanov/ocvpn/internal/convert"
)

// node — один узел nodes.json.
type node struct {
	Tag            string          `json:"tag"`
	Protocol       string          `json:"protocol"`
	Settings       json.RawMessage `json:"settings,omitempty"`
	StreamSettings json.RawMessage `json:"streamSettings,omitempty"`
}

// tmpFile — временный файл для атомарной записи.
type tmpFile interface {
	Chmod(os.FileMode) error
	Write([]byte) (int, error)
	Close() error
	Name() string
}

// newTmpFile создаёт временный файл. Переменная Package-level позволяет
// тестам подставить мот, возвращающий ошибку на нужной операции.
var newTmpFile = func(dir, pattern string) (tmpFile, error) {
	return os.CreateTemp(dir, pattern)
}

// osRename переименовывает файл. Переменная Package-level позволяет
// тестам подставить мот, возвращающий ошибку.
var osRename = os.Rename

// jsonMarshalIndent маршалит JSON. Переменная Package-level позволяет
// тестам подставить мот, возвращающий ошибку.
var jsonMarshalIndent = json.MarshalIndent

// Write записывает массив outbound'ов в path атомарно (tmp + rename) с правами
// 0644. Теги assign'утся как prefix+N (1..N) в порядке принятия.
// Пустой массив -> валидный JSON [].
func Write(path string, outs []convert.Outbound, prefix string) error {
	nodes := make([]node, 0, len(outs))
	for i, out := range outs {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(out.Raw, &obj); err != nil {
			return fmt.Errorf("output: parse outbound %d: %w", i, err)
		}
		var protocol string
		_ = json.Unmarshal(obj["protocol"], &protocol)
		n := node{
			Tag:      prefix + strconv.Itoa(i+1),
			Protocol: protocol,
		}
		if s, ok := obj["settings"]; ok {
			n.Settings = s
		}
		if ss, ok := obj["streamSettings"]; ok {
			n.StreamSettings = ss
		}
		nodes = append(nodes, n)
	}

	data, err := jsonMarshalIndent(nodes, "", "  ")
	if err != nil {
		return fmt.Errorf("output: marshal: %w", err)
	}
	data = append(data, '\n')

	dir := filepath.Dir(path)
	tmp, err := newTmpFile(dir, ".nodes-*.tmp")
	if err != nil {
		return fmt.Errorf("output: create tmp: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	// 0644 — не секрет.
	if err := tmp.Chmod(0o644); err != nil {
		cleanup()
		return fmt.Errorf("output: chmod tmp: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("output: write tmp: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("output: close tmp: %w", err)
	}
	if err := osRename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("output: rename: %w", err)
	}
	return nil
}
