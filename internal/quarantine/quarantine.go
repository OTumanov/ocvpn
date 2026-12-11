// Package quarantine читает TSV-карантин ocvpn (host port exit_ip exp reason).
// Go только читает: запись в файл карантина остаётся за bash (quarantine_add).
//
// Формат строки: host\tport\texit_ip\texp\treason (5 полей), где exp — unix
// секунды истечения (как в quarantine_add: now + hours*3600).
package quarantine

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"time"
)

// Entry — одна строка карантина.
type Entry struct {
	Host   string
	Port   int
	ExitIP string
	Exp    time.Time // момент истечения; в файле — unix секунды
	Reason string
}

// List — загруженный карантин: записи, у которых exp ещё не наступил.
type List []Entry

// LoadWarnings содержит предупреждения последнего Load:
// битые строки, пропущенные без падения.
var LoadWarnings []string

// Load читает карантин из path. Пустые строки и комментарии (#) пропускаются,
// битые строки пропускаются с накоплением предупреждений, записи с exp в
// прошлом игнорируются. Отсутствующий файл — не ошибка (пустой карантин).
func Load(path string) ([]Entry, error) {
	LoadWarnings = nil
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()

	var entries []Entry
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	now := time.Now()
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimRight(scanner.Text(), "\r")
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) != 5 {
			LoadWarnings = append(LoadWarnings, fmt.Sprintf("quarantine: %s line %d: expected 5 TSV fields, got %d", path, lineNo, len(fields)))
			continue
		}
		port, err := strconv.Atoi(fields[1])
		if err != nil {
			LoadWarnings = append(LoadWarnings, fmt.Sprintf("quarantine: %s line %d: bad port %q: %v", path, lineNo, fields[1], err))
			continue
		}
		expSec, err := strconv.ParseInt(fields[3], 10, 64)
		if err != nil {
			LoadWarnings = append(LoadWarnings, fmt.Sprintf("quarantine: %s line %d: bad exp %q: %v", path, lineNo, fields[3], err))
			continue
		}
		exp := time.Unix(expSec, 0)
		if !exp.After(now) {
			continue // exp в прошлом — запись не попадает в карантин
		}
		entries = append(entries, Entry{
			Host:   fields[0],
			Port:   port,
			ExitIP: fields[2],
			Exp:    exp,
			Reason: fields[4],
		})
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("quarantine: read %s: %w", path, err)
	}
	return entries, nil
}

// IsBlocked возвращает true, если пара host:port есть в карантине, или,
// при непустом exitIP, если есть запись с таким выходным IP.
// exp уже отфильтрован Loadом; пустой exit_ip никогда не матчится
// (в validate-пути exit_ip недоступен).
func (q List) IsBlocked(host string, port int, exitIP string) bool {
	for _, e := range q {
		if e.Host == host && e.Port == port {
			return true
		}
		if exitIP != "" && e.ExitIP == exitIP {
			return true
		}
	}
	return false
}
