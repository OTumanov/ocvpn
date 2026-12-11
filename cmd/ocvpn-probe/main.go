// ocvpn-probe — отбор живых нод для balanced-пула opencode VPN.
// T1/T9a: разбор CLI, тёплый старт из кэша, прогон через оркестратор,
// запись nodes.json и кэша.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/OTumanov/ocvpn/internal/cache"
	"github.com/OTumanov/ocvpn/internal/config"
	"github.com/OTumanov/ocvpn/internal/convert"
	"github.com/OTumanov/ocvpn/internal/orchestrator"
	"github.com/OTumanov/ocvpn/internal/output"
	"github.com/OTumanov/ocvpn/internal/ports"
	"github.com/OTumanov/ocvpn/internal/probe"
	"github.com/OTumanov/ocvpn/internal/xray"
)

var exit = os.Exit

const cacheVersion = "1"

// Инжектируемые зависимости (package-vars для тестов).
var (
	configParse     = config.Parse
	readSubsFile    = readSubsFromFile
	cacheReadFresh  = cacheReadFreshReal
	cacheWriteEntry = cacheWriteEntryReal
	outputWrite     = output.Write
	orchestratorRun = orchestrator.Run
	convertConvert  = convert.Convert
	osGetenv        = os.Getenv
	nowFunc         = time.Now

	depConvert = func(ctx context.Context, script, uri string) (convert.Outbound, error) {
		return convert.Convert(ctx, script, uri)
	}
	depStart = func(ctx context.Context, configPath string, startup time.Duration) (*xray.Process, error) {
		return xray.Start(ctx, configPath, startup)
	}
	depProbe = func(ctx context.Context, socksAddr, url string) (probe.Result, error) {
		return probe.Probe(ctx, socksAddr, url)
	}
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

func cacheReadFreshReal(path string, v string, ttl time.Duration) ([]convert.Outbound, error) {
	c := cache.New(path, v)
	return c.ReadFresh(ttl)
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
	if len(uris) == 0 {
		fmt.Fprintf(os.Stderr, "ocvpn-probe: нет кандидатов в %s\n", cfg.SubsPath)
		return 2
	}

	// Тёплый старт: кэш свежий и содержит ≥ n валидных outbound'ов.
	if cfg.Validate && cfg.CachePath != "" {
		outs, err := cacheReadFresh(cfg.CachePath, cacheVersion, time.Duration(cfg.CacheTTL)*time.Second)
		if err == nil && len(outs) >= cfg.N {
			if err := outputWrite(cfg.OutPath, outs, cfg.Prefix); err != nil {
				fmt.Fprintf(os.Stderr, "ocvpn-probe: write nodes.json: %v\n", err)
				return 2
			}
			return 0
		}
	}

	// Основной прогон через оркестратор.
	ctx := context.Background()
	alloc := ports.New(24000)
	d := &mainDeps{script: cfg.Script, startup: cfg.Startup, alloc: alloc}

	valid, err := orchestratorRun(ctx, orchestrator.Config{
		N:        cfg.N,
		Jobs:     cfg.Jobs,
		ProbeURL: cfg.ProbeURL,
		URIs:     uris,
	}, d)
	if err != nil && !errors.Is(err, orchestrator.ErrPartial) {
		fmt.Fprintf(os.Stderr, "ocvpn-probe: %v\n", err)
		return 2
	}

	// Конвертируем принятые URI ещё раз и записываем nodes.json.
	outs := make([]convert.Outbound, 0, len(valid))
	for _, uri := range valid {
		out, err := convertConvert(ctx, cfg.Script, uri)
		if err != nil {
			continue // битый URI — пропускаем
		}
		outs = append(outs, out)
	}

	if err := outputWrite(cfg.OutPath, outs, cfg.Prefix); err != nil {
		fmt.Fprintf(os.Stderr, "ocvpn-probe: write nodes.json: %v\n", err)
		return 2
	}

	// Запись в кэш (если не отключена).
	if osGetenv("OCVPN_CACHE") != "0" && cfg.CachePath != "" {
		ts := nowFunc().Unix()
		for _, uri := range valid {
			out, err := convertConvert(ctx, cfg.Script, uri)
			if err != nil {
				continue
			}
			host, port, _ := extractHostPort(out.Raw)
			_ = cacheWriteEntry(cfg.CachePath, cacheVersion, cache.Entry{
				URI:      uri,
				Host:     host,
				Port:     port,
				TS:       ts,
				Outbound: out.Raw,
				V:        cacheVersion,
			})
		}
	}

	// Exit-код.
	if len(valid) >= cfg.N {
		return 0
	}
	if len(valid) == 0 {
		return 1
	}
	return 3
}

// mainDeps реализует orchestrator.Deps с реальными зависимостями.
type mainDeps struct {
	script  string
	startup time.Duration
	alloc   *ports.Allocator
}

func (d *mainDeps) Convert(ctx context.Context, uri string) ([]byte, error) {
	out, err := depConvert(ctx, d.script, uri)
	if err != nil {
		return nil, err
	}
	return out.Raw, nil
}

func (d *mainDeps) Start(ctx context.Context, configPath string) (int, func(), error) {
	p, err := depStart(ctx, configPath, d.startup)
	if err != nil {
		return 0, nil, err
	}
	return p.SocksPort, func() { _ = p.Stop() }, nil
}

func (d *mainDeps) Probe(ctx context.Context, socksAddr, url string) (probe.Result, error) {
	return depProbe(ctx, socksAddr, url)
}

func (d *mainDeps) Allocate() (int, error) {
	return d.alloc.Next()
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
