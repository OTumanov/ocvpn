// Package config разбирает флаги и env ocvpn-probe и валидирует их.
// Чистая функция: без сети и записи файлов; единственное обращение к ФС —
// проверка читаемости --subs. Приоритет: явный флаг > env > дефолт.
package config

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Дефолты контракта (план §2).
const (
	DefaultN        = 5
	DefaultPrefix   = "node-"
	DefaultJobs     = 8
	DefaultTimeout  = 4 * time.Second
	DefaultStartup  = 400 * time.Millisecond
	DefaultProbeURL = "https://api.opencode.ai"
	DefaultBlocked  = "RU,BY"
	DefaultCacheTTL = 1800 // секунды
	DefaultScript   = "/usr/local/bin/ocvpn"

	cacheFileName = "balance_cache.ndjson"
	stateDirRel   = ".local/share/ocvpn"
	minPoolSize   = 3
	maxPoolSize   = 7
)

// Config — разобранная и провалидированная конфигурация запуска.
type Config struct {
	SubsPath       string
	OutPath        string
	ReportPath     string
	N              int
	Prefix         string
	Jobs           int
	Timeout        time.Duration
	Startup        time.Duration
	ProbeURL       string
	Blocked        []string
	XrayPath       string
	TmpDir         string
	CachePath      string
	CacheTTL       int // секунды
	QuarantinePath string
	Validate       bool
	Script         string // путь к ocvpn.sh для конвертера
}

// Parse разбирает args (без имени программы) и переменные окружения getenv.
// Любая ошибка — rc=2 для вызывающего.
func Parse(args []string, getenv func(string) string) (Config, error) {
	var cfg Config
	fs := flag.NewFlagSet("ocvpn-probe", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	subs := fs.String("subs", "", "файл с кандидатами (URI по одному в строке), обязательный")
	out := fs.String("out", "", "куда писать nodes.json, обязательный")
	report := fs.String("report", "", "куда писать report.json (опционально)")
	n := fs.Int("n", -1, "размер пула, 3..7 (env OCVPN_BALANCE_POOL, дефолт 5)")
	prefix := fs.String("prefix", "", "префикс тегов нод (дефолт node-)")
	jobs := fs.Int("jobs", -1, "параллельных проб (env OCVPN_PROBE_JOBS, дефолт 8)")
	timeout := fs.Duration("timeout", 0, "общий таймаут пробы, напр. 4s (env OCVPN_PROBE_TIMEOUT)")
	startup := fs.Duration("startup", 0, "ожидание готовности SOCKS, напр. 400ms (env OCVPN_PROBE_SLEEP)")
	probeURL := fs.String("probe-url", "", "URL пробы (env OCVPN_BALANCE_PROBE_URL)")
	blocked := fs.String("blocked", "", "страны через запятую (env OCVPN_BLOCKED_COUNTRIES, дефолт RU,BY)")
	xray := fs.String("xray", "", "путь к xray (env XRAY_BIN)")
	tmpdir := fs.String("tmpdir", "", "каталог для временных файлов (env TMPDIR)")
	cache := fs.String("cache", "", "путь к NDJSON-кэшу (дефолт $OCVPN_STATE_DIR/balance_cache.ndjson)")
	cacheTTL := fs.Int("cache-ttl", -1, "TTL кэша в секундах (env OCVPN_CACHE_TTL, дефолт 1800)")
	quarantine := fs.String("quarantine", "", "TSV-карантин, только чтение")
	validate := fs.Bool("validate", false, "тёплый старт из кэша (env OCVPN_BALANCE_VALIDATE=1)")
	script := fs.String("script", "", "путь к ocvpn.sh для конвертера (env OCVPN_SCRIPT, дефолт /usr/local/bin/ocvpn)")

	if err := fs.Parse(args); err != nil {
		return Config{}, fmt.Errorf("флаги: %w", err)
	}
	if extra := fs.Args(); len(extra) > 0 {
		return Config{}, fmt.Errorf("лишние аргументы: %s", strings.Join(extra, " "))
	}

	visited := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { visited[f.Name] = true })
	env := func(name string) string { return strings.TrimSpace(getenv(name)) }

	if err := parseIntFields(visited, *n, *jobs, *cacheTTL, env, &cfg); err != nil {
		return Config{}, err
	}
	if err := parseDurationFields(visited, *timeout, *startup, env, &cfg); err != nil {
		return Config{}, err
	}

	cfg.Prefix = pickString(visited["prefix"], *prefix, "", DefaultPrefix)
	cfg.ProbeURL = pickString(visited["probe-url"], *probeURL, env("OCVPN_BALANCE_PROBE_URL"), DefaultProbeURL)
	cfg.XrayPath = pickString(visited["xray"], *xray, env("XRAY_BIN"), "")
	cfg.TmpDir = pickString(visited["tmpdir"], *tmpdir, env("TMPDIR"), "")
	cfg.Blocked = parseBlocked(pickString(visited["blocked"], *blocked, env("OCVPN_BLOCKED_COUNTRIES"), DefaultBlocked))

	cfg.CachePath = pickString(visited["cache"], *cache, "", defaultCachePath(env))
	cfg.SubsPath = *subs
	cfg.OutPath = *out
	cfg.ReportPath = *report
	cfg.QuarantinePath = *quarantine
	if visited["validate"] {
		cfg.Validate = *validate
	} else {
		cfg.Validate = truthy(env("OCVPN_BALANCE_VALIDATE"))
	}

	cfg.Script = pickString(visited["script"], *script, env("OCVPN_SCRIPT"), DefaultScript)

	if err := validateRequired(cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// parseIntFields валидирует целочисленные флаги/env: флаг > env > дефолт.
func parseIntFields(visited map[string]bool, flagN, flagJobs, flagCacheTTL int, env func(string) string, cfg *Config) error {
	var err error
	if cfg.N, err = resolveInt("--n", "OCVPN_BALANCE_POOL", visited["n"], flagN, env("OCVPN_BALANCE_POOL"), DefaultN, minPoolSize, maxPoolSize); err != nil {
		return err
	}
	if cfg.Jobs, err = resolveInt("--jobs", "OCVPN_PROBE_JOBS", visited["jobs"], flagJobs, env("OCVPN_PROBE_JOBS"), DefaultJobs, 1, int(^uint(0)>>1)); err != nil {
		return err
	}
	if cfg.CacheTTL, err = resolveInt("--cache-ttl", "OCVPN_CACHE_TTL", visited["cache-ttl"], flagCacheTTL, env("OCVPN_CACHE_TTL"), DefaultCacheTTL, 0, int(^uint(0)>>1)); err != nil {
		return err
	}
	return nil
}

// parseDurationFields валидирует длительности флагов/env: флаг > env > дефолт.
func parseDurationFields(visited map[string]bool, flagTimeout, flagStartup time.Duration, env func(string) string, cfg *Config) error {
	var err error
	if cfg.Timeout, err = resolveDuration("--timeout", "OCVPN_PROBE_TIMEOUT", visited["timeout"], flagTimeout, env("OCVPN_PROBE_TIMEOUT"), DefaultTimeout); err != nil {
		return err
	}
	if cfg.Timeout <= 0 {
		return fmt.Errorf("--timeout: значение %s, нужно > 0", cfg.Timeout)
	}
	if cfg.Startup, err = resolveDuration("--startup", "OCVPN_PROBE_SLEEP", visited["startup"], flagStartup, env("OCVPN_PROBE_SLEEP"), DefaultStartup); err != nil {
		return err
	}
	if cfg.Startup < 0 {
		return fmt.Errorf("--startup: значение %s, нужно >= 0", cfg.Startup)
	}
	return nil
}

// validateRequired проверяет обязательные --subs/--out и читаемость файла кандидатов.
func validateRequired(cfg Config) error {
	if cfg.SubsPath == "" {
		return errors.New("--subs обязателен")
	}
	if cfg.OutPath == "" {
		return errors.New("--out обязателен")
	}
	if err := checkReadable(cfg.SubsPath); err != nil {
		return fmt.Errorf("--subs %s: %w", cfg.SubsPath, err)
	}
	return nil
}

// resolveInt: флаг (если задан) > env (если непустой) > дефолт; значение
// проверяется на [min, max]; имя источника попадает в ошибку.
func resolveInt(flagName, envName string, flagSet bool, flagVal int, envVal string, def, minVal, maxVal int) (int, error) {
	src := flagName
	v := def
	switch {
	case flagSet:
		v = flagVal
	case envVal != "":
		src = envName
		parsed, err := strconv.Atoi(envVal)
		if err != nil {
			return 0, fmt.Errorf("%s: %q не число", src, envVal)
		}
		v = parsed
	}
	if v < minVal || v > maxVal {
		if maxVal == int(^uint(0)>>1) {
			return 0, fmt.Errorf("%s: значение %d, нужно >= %d", src, v, minVal)
		}
		return 0, fmt.Errorf("%s: значение %d вне диапазона %d..%d", src, v, minVal, maxVal)
	}
	return v, nil
}

// resolveDuration: флаг > env (time.ParseDuration) > дефолт.
func resolveDuration(flagName, envName string, flagSet bool, flagVal time.Duration, envVal string, def time.Duration) (time.Duration, error) {
	if flagSet {
		return flagVal, nil
	}
	if envVal == "" {
		return def, nil
	}
	d, err := time.ParseDuration(envVal)
	if err != nil {
		return 0, fmt.Errorf("%s: %q не длительность: %w", envName, envVal, err)
	}
	return d, nil
}

// pickString: флаг (если задан, в т.ч. пустой) > env (если непустой) > дефолт.
func pickString(flagSet bool, flagVal, envVal, def string) string {
	if flagSet {
		return flagVal
	}
	if envVal != "" {
		return envVal
	}
	return def
}

// parseBlocked разбирает список стран «RU,BY» в [RU BY]. Пустая строка → пустой список.
func parseBlocked(s string) []string {
	out := []string{}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

// defaultCachePath — $OCVPN_STATE_DIR/balance_cache.ndjson либо
// $HOME/.local/share/ocvpn/balance_cache.ndjson; "" если ни то ни другое не задано.
func defaultCachePath(env func(string) string) string {
	if dir := env("OCVPN_STATE_DIR"); dir != "" {
		return filepath.Join(dir, cacheFileName)
	}
	if home := env("HOME"); home != "" {
		return filepath.Join(home, filepath.FromSlash(stateDirRel), cacheFileName)
	}
	return ""
}

// truthy: 1/true/yes/on (без учёта регистра) считаются истиной.
func truthy(s string) bool {
	switch strings.ToLower(s) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// checkReadable: файл существует, это не каталог и есть право на чтение.
func checkReadable(path string) error {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	if fi.IsDir() {
		return fmt.Errorf("is a directory")
	}
	if fi.Mode().Perm()&0o400 == 0 {
		return fmt.Errorf("no read permission")
	}
	return nil
}
