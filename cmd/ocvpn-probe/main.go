// ocvpn-probe — отбор живых нод для balanced-пула opencode VPN.
// T1/T9a/T9b: разбор CLI, тёплый старт из кэша, прогон через оркестратор,
// запись nodes.json и кэша, запись report.json.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/OTumanov/ocvpn/internal/cache"
	"github.com/OTumanov/ocvpn/internal/config"
	"github.com/OTumanov/ocvpn/internal/convert"
	"github.com/OTumanov/ocvpn/internal/orchestrator"
	"github.com/OTumanov/ocvpn/internal/output"
	"github.com/OTumanov/ocvpn/internal/ports"
	"github.com/OTumanov/ocvpn/internal/probe"
	"github.com/OTumanov/ocvpn/internal/report"
	"github.com/OTumanov/ocvpn/internal/xray"
)

var exit = os.Exit

const cacheVersion = "2"

// probeDebug включает подробный лог (OCVPN_PROBE_DEBUG=1 или --debug).
var probeDebug = os.Getenv("OCVPN_PROBE_DEBUG") != ""

func debugf(format string, args ...any) {
	if probeDebug {
		fmt.Fprintf(os.Stderr, "probe %s: "+format+"\n", append([]any{time.Now().Format("15:04:05.000")}, args...)...)
	}
}

// Инжектируемые зависимости (package-vars для тестов).
var (
	configParse     = config.Parse
	readSubsFile    = readSubsFromFile
	cacheReadFresh  = cacheReadFreshReal
	cacheWriteEntry = cacheWriteEntryReal
	outputWrite     = output.Write
	reportWrite     = report.Write
	orchestratorRun = orchestrator.RunDetailed
	convertConvert  = convert.Convert
	osGetenv        = os.Getenv
	nowFunc         = time.Now

	depConvert       = convert.Convert
	depConvertConfig = convert.ConvertConfig
	depStart         = xray.Start
	depProbe         = probe.Probe
)

func readSubsFromFile(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var uris []string
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line != "" {
			uris = append(uris, line)
		}
	}
	return uris, nil
}

func cacheReadFreshReal(path string, v string, ttl time.Duration, n int) ([]convert.Outbound, error) {
	c := cache.New(path, v)
	return c.ReadFresh(ttl, n)
}

func cacheWriteEntryReal(path string, v string, e cache.Entry) error {
	c := cache.New(path, v)
	return c.Write(e)
}

func main() {
	exit(run(os.Args[1:]))
}

// run выполняет прогон нод: читает кандидатов, при --validate пробует тёплый
// старт из кэша, иначе запускает оркестратор, пишет nodes.json и кэш.
// Возвращает exit-код: 0 (≥n валидных), 1 (0 валидных), 2 (ошибка конфигурации
// или входа), 3 (частичный успех, 1..n−1).
func run(args []string) int {
	cfg, err := configParse(args, osGetenv)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ocvpn-probe: %v\n", err)
		return 2
	}

	// Чтение кандидатов.
	uris, err := readSubsFile(cfg.SubsPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ocvpn-probe: --subs %s: %v\n", cfg.SubsPath, err)
		return 2
	}
	debugf("subs=%s candidates=%d n=%d jobs=%d timeout=%s startup=%s script=%s xray=%s",
		cfg.SubsPath, len(uris), cfg.N, cfg.Jobs, cfg.Timeout, cfg.Startup, cfg.Script, cfg.XrayPath)
	if len(uris) == 0 {
		fmt.Fprintf(os.Stderr, "ocvpn-probe: нет кандидатов в %s\n", cfg.SubsPath)
		return 2
	}

	// Тёплый старт: кэш свежий и содержит ≥ n валидных outbound'ов.
	// ReadFresh возвращает записи, отсортированные по latency_ms; берём топ-N после фильтра битой.
	if cfg.Validate && cfg.CachePath != "" {
		outs, err := cacheReadFresh(cfg.CachePath, cacheVersion, time.Duration(cfg.CacheTTL)*time.Second, 0)
		if err == nil {
			outs = filterUsableOutbounds(outs)
		}
		debugf("warm cache=%s entries=%d err=%v", cfg.CachePath, len(outs), err)
		if err == nil && len(outs) >= cfg.N {
			selected := outs[:cfg.N]
			if err := outputWrite(cfg.OutPath, selected, cfg.Prefix); err != nil {
				fmt.Fprintf(os.Stderr, "ocvpn-probe: write nodes.json: %v\n", err)
				return 2
			}
			if cfg.ReportPath != "" {
				if err := reportWrite(cfg.ReportPath, cacheEntriesToReportEntries(outs)); err != nil {
					fmt.Fprintf(os.Stderr, "ocvpn-probe: write report.json: %v\n", err)
					return 2
				}
			}
			return 0
		}
	}

	// Основной прогон через оркестратор.
	if cfg.XrayPath != "" {
		xray.Bin = cfg.XrayPath
	}
	ctx := context.Background()
	alloc := ports.New(24000)
	d := &mainDeps{script: cfg.Script, startup: cfg.Startup, timeout: cfg.Timeout, alloc: alloc}

	outcomes, err := orchestratorRun(ctx, orchestrator.Config{
		N:        cfg.N,
		Jobs:     cfg.Jobs,
		ProbeURL: cfg.ProbeURL,
		URIs:     uris,
	}, d)
	// Обработка ошибок оркестратора.
	isPartial := false
	isNoValid := false
	if err != nil {
		if errors.Is(err, orchestrator.ErrPartial) {
			isPartial = true
		} else if errors.Is(err, orchestrator.ErrNoValid) {
			isNoValid = true
		} else {
			fmt.Fprintf(os.Stderr, "ocvpn-probe: %v\n", err)
			return 2 // прочая ошибка
		}
	}

	// Ранжирование: только ClassOK, Latency asc (tie-break по URI), не более cfg.N.
	selected := selectTopOK(outcomes, cfg.N)

	// Конвертируем только выбранные и записываем nodes.json (ровно len(outs) ≤ N).
	var outs []convert.Outbound
	validCount := 0
	for _, o := range outcomes {
		if o.Class == probe.ClassOK {
			validCount++
		}
	}
	for _, o := range selected {
		out, err := convertConvert(ctx, cfg.Script, o.URI)
		if err != nil {
			continue // битый URI — пропускаем
		}
		outs = append(outs, out)
	}

	if err := outputWrite(cfg.OutPath, outs, cfg.Prefix); err != nil {
		fmt.Fprintf(os.Stderr, "ocvpn-probe: write nodes.json: %v\n", err)
		return 2
	}

	// Запись в кэш (если не отключена): только выбранные ноды.
	if osGetenv("OCVPN_CACHE") != "0" && cfg.CachePath != "" {
		ts := nowFunc().Unix()
		for _, o := range selected {
			out, err := convertConvert(ctx, cfg.Script, o.URI)
			if err != nil {
				continue
			}
			host, port, _ := extractHostPort(out.Raw)
			_ = cacheWriteEntry(cfg.CachePath, cacheVersion, cache.Entry{
				URI:       o.URI,
				Host:      host,
				Port:      port,
				TS:        ts,
				Outbound:  out.Raw,
				LatencyMS: int(o.Latency.Milliseconds()),
				V:         cacheVersion,
			})
		}
	}

	// Запись report.json (если запрошен).
	if cfg.ReportPath != "" {
		entries := outcomesToReportEntries(outcomes)
		// Добавляем пропущенные кандидаты (не опробованы из-за ранней остановки)
		probed := make(map[string]bool, len(outcomes))
		for _, o := range outcomes {
			probed[o.URI] = true
		}
		for _, uri := range uris {
			if !probed[uri] {
				h, p, _ := parseURIHostPort(uri)
				entries = append(entries, report.Entry{
					URI:       uri,
					Host:      h,
					Port:      p,
					Class:     report.Class(probe.ClassDead),
					LatencyMS: 0,
					Reason:    "skipped",
				})
			}
		}
		if err := reportWrite(cfg.ReportPath, entries); err != nil {
			fmt.Fprintf(os.Stderr, "ocvpn-probe: write report.json: %v\n", err)
			return 2
		}
	}

	// Exit-код.
	if isPartial {
		return 3
	}
	if isNoValid || validCount == 0 {
		return 1
	}
	if validCount >= cfg.N {
		return 0
	}
	return 3
}

// mainDeps реализует orchestrator.Deps с реальными зависимостями.
type mainDeps struct {
	script  string
	startup time.Duration
	timeout time.Duration
	alloc   *ports.Allocator
}

func (d *mainDeps) Convert(ctx context.Context, uri string) ([]byte, error) {
	t0 := time.Now()
	defer func() { debugf("convert %s %s", uri[:min(len(uri), 60)], time.Since(t0)) }()
	// Зависший конвертер (bash) не должен вешать весь прогон.
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
	}
	configJSON, _, err := depConvertConfig(ctx, d.script, uri)
	if err != nil {
		return nil, err
	}
	return configJSON, nil
}

func (d *mainDeps) Start(ctx context.Context, configPath string) (int, func(), error) {
	t0 := time.Now()
	defer func() { debugf("start xray %s", time.Since(t0)) }()
	p, err := depStart(ctx, configPath, d.startup)
	if err != nil {
		return 0, nil, err
	}
	return p.SocksPort, func() { _ = p.Stop() }, nil
}

func (d *mainDeps) Probe(ctx context.Context, socksAddr, url string) (probe.Result, error) {
	t0 := time.Now()
	defer func() { debugf("probe %s %s", socksAddr, time.Since(t0)) }()
	// Один probe не должен висеть дольше --timeout (connect+read).
	if _, ok := ctx.Deadline(); !ok && d.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, d.timeout)
		defer cancel()
	}
	return depProbe(ctx, socksAddr, url)
}

func (d *mainDeps) Allocate() (int, error) {
	p, err := d.alloc.Next()
	debugf("alloc port=%d err=%v", p, err)
	return p, err
}

// selectTopOK возвращает ClassOK outcomes, отсортированные по Latency asc
// (при равной Latency — по URI), не более n. Порядок ранга = порядок в nodes.json
// (теги prefix+1..N присваивает output.Write по порядку среза).
func selectTopOK(outcomes []orchestrator.Outcome, n int) []orchestrator.Outcome {
	ok := make([]orchestrator.Outcome, 0, len(outcomes))
	for _, o := range outcomes {
		if o.Class == probe.ClassOK {
			ok = append(ok, o)
		}
	}
	sort.Slice(ok, func(i, j int) bool {
		if ok[i].Latency == ok[j].Latency {
			return ok[i].URI < ok[j].URI
		}
		return ok[i].Latency < ok[j].Latency
	})
	if len(ok) > n {
		ok = ok[:n]
	}
	return ok
}

// extractHostPort извлекает address и port из JSON outbound'а.
func extractHostPort(raw json.RawMessage) (string, int, error) {
	var obj struct {
		Settings struct {
			Address string `json:"address"`
			Port    int    `json:"port"`
		} `json:"settings"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return "", 0, err
	}
	return obj.Settings.Address, obj.Settings.Port, nil
}

// ensure mainDeps implements orchestrator.Deps.
var _ orchestrator.Deps = (*mainDeps)(nil)

// outcomesToReportEntries преобразует результаты пробы в записи отчёта.
func outcomesToReportEntries(outcomes []orchestrator.Outcome) []report.Entry {
	entries := make([]report.Entry, len(outcomes))
	for i, o := range outcomes {
		e := report.Entry{
			URI:       o.URI,
			Host:      "",
			Port:      0,
			Class:     report.Class(o.Class),
			LatencyMS: int(o.Latency.Milliseconds()),
			Reason:    o.Reason,
		}
		// Извлекаем host:port из URI, если возможно.
		if h, p, err := parseURIHostPort(o.URI); err == nil {
			e.Host = h
			e.Port = p
		}
		entries[i] = e
	}
	return entries
}

// cacheEntriesToReportEntries преобразует кэшированные outbound'ы в записи отчёта
// (используется при тёплом старте).
func cacheEntriesToReportEntries(outs []convert.Outbound) []report.Entry {
	entries := make([]report.Entry, len(outs))
	for i, out := range outs {
		host, port, _ := extractHostPort(out.Raw)
		entries[i] = report.Entry{
			URI:       "",
			Host:      host,
			Port:      port,
			Class:     report.Class(probe.ClassOK),
			LatencyMS: 0,
			Reason:    "ok",
		}
	}
	return entries
}

// parseURIHostPort извлекает хост и порт из URI.
// Поддерживает vmess, vless, trojan, ss, http, https, socks, socks5.
func parseURIHostPort(uri string) (string, int, error) {
	// Простая парсинг: схема://[user@]host:port?params#tag
	idx := strings.Index(uri, "://")
	if idx < 0 {
		return "", 0, fmt.Errorf("неверный URI: %s", uri)
	}
	rest := uri[idx+3:]

	// Убираем путь (/path)
	if idx := strings.Index(rest, "/"); idx >= 0 {
		rest = rest[:idx]
	}
	// Убираем фрагмент (#...)
	if idx := strings.Index(rest, "#"); idx >= 0 {
		rest = rest[:idx]
	}
	// Убираем параметры (?...)
	if idx := strings.Index(rest, "?"); idx >= 0 {
		rest = rest[:idx]
	}
	// Убираем credentials (user:password@)
	if idx := strings.LastIndex(rest, "@"); idx >= 0 {
		rest = rest[idx+1:]
	}
	// Теперь host:port или [ipv6]:port
	host, portStr, err := net.SplitHostPort(rest)
	if err != nil {
		return "", 0, err
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return "", 0, err
	}
	return host, port, nil
}

// filterUsableOutbounds отбрасывает записи кэша, из которых нельзя собрать
// рабочий конфиг (тестовые фикстуры, пустой UUID, нет адреса/порта).
func filterUsableOutbounds(in []convert.Outbound) []convert.Outbound {
	out := make([]convert.Outbound, 0, len(in))
	for _, o := range in {
		var doc struct {
			Protocol string `json:"protocol"`
			Settings struct {
				ID      string `json:"id"`
				Address string `json:"address"`
				Port    int    `json:"port"`
			} `json:"settings"`
		}
		if err := json.Unmarshal(o.Raw, &doc); err != nil {
			continue
		}
		if doc.Settings.Address == "" || doc.Settings.Port <= 0 || doc.Settings.Port > 65535 {
			continue
		}
		if (doc.Protocol == "vless" || doc.Protocol == "vmess") && doc.Settings.ID == "" {
			continue
		}
		out = append(out, o)
	}
	return out
}
