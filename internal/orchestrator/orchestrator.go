// Package orchestrator запускает параллельные пробы кандидатов, отбирает n
// валидных и гарантированно убирает уже запущенные xray при отмене/выходе.
package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/OTumanov/ocvpn/internal/probe"
)

// ErrPartial возвращается, когда валидных нод набралось 1..n−1
// (частичный успех). bash-мост (T10) трактует это как успех с warn.
var ErrPartial = errors.New("orchestrator: partial pool")

// ErrNoValid возвращается, когда валидных нод 0 (contract: rc=1, nodes.json=[]).
var ErrNoValid = errors.New("orchestrator: no valid nodes")

// configTempBase is the base directory for writeTempConfig. It is a var so
// tests can force MkdirTemp to fail; production uses "".
var configTempBase string

// writeFileFunc is the underlying file write used by writeTempConfig. It is a
// var so tests can force WriteFile to fail; production uses os.WriteFile.
var writeFileFunc = os.WriteFile

// Deps — инжектируемые зависимости, позволяющие тестам подставить фейки
// вместо реального xray, конвертера и probe.
type Deps interface {
	Convert(ctx context.Context, uri string) (configJSON []byte, err error)
	Start(ctx context.Context, configPath string) (socksPort int, stop func(), err error)
	Probe(ctx context.Context, socksAddr, url string) (probe.Result, error)
	Allocate() (int, error)
}

// params — внутренние параметры контроллера.
type params struct {
	n        int
	jobs     int
	limit    int
	probeURL string
}

// Config — параметры запуска оркестратора.
type Config struct {
	N        int // размер пула, 3..7
	Jobs     int // параллельных воркеров
	ProbeURL string
	URIs     []string
}

// Outcome — результат пробы одного кандидата.
type Outcome struct {
	URI     string
	Class   probe.Class
	Reason  string
	Latency time.Duration
}

// RunDetailed выполняет одну (или две при 0 валидных) волну проб и возвращает
// результаты для каждого кандидата в порядке принятия.
func RunDetailed(ctx context.Context, cfg Config, deps Deps) ([]Outcome, error) {
	if cfg.N <= 0 {
		return nil, errors.New("n must be > 0")
	}
	if cfg.Jobs <= 0 {
		return nil, errors.New("jobs must be > 0")
	}
	if len(cfg.URIs) == 0 {
		return nil, errors.New("no candidates")
	}

	limit := cfg.N * 2
	if limit < 10 {
		limit = 10
	}
	if limit > len(cfg.URIs) {
		limit = len(cfg.URIs)
	}

	p := params{n: cfg.N, jobs: cfg.Jobs, limit: limit, probeURL: cfg.ProbeURL}

	c := newController(deps, p, ctx)
	defer c.stopAll()
	c.runWave(cfg.URIs[:limit])

	if len(c.results) >= cfg.N {
		outcomes := c.outcomes()
		return outcomes, nil
	}
	if len(c.results) > 0 {
		outcomes := c.outcomes()
		return outcomes, ErrPartial
	}

	// 0 валидных — одна повторная волна по остатку.
	c2 := newController(deps, p, ctx)
	defer c2.stopAll()
	c2.runWave(cfg.URIs[limit:])

	if len(c2.results) >= cfg.N {
		outcomes := c2.outcomes()
		return outcomes, nil
	}
	if len(c2.results) > 0 {
		outcomes := c2.outcomes()
		return outcomes, ErrPartial
	}
	return append(c.outcomes(), c2.outcomes()...), ErrNoValid
}

// Run выполняет одну (или две при 0 валидных) волну проб и возвращает URI
// только валидных нод (ClassOK), ограниченных N. При 0 валидных — возвращает
// nil и ошибку; при 1..n−1 — срез и ErrPartial.
func Run(ctx context.Context, cfg Config, deps Deps) ([]string, error) {
	outcomes, err := RunDetailed(ctx, cfg, deps)
	if err != nil && !errors.Is(err, ErrPartial) {
		return nil, err
	}
	var uris []string
	for _, o := range outcomes {
		if o.Class == probe.ClassOK {
			uris = append(uris, o.URI)
			if len(uris) >= cfg.N {
				break
			}
		}
	}
	return uris, err
}

// outcomeRecord — внутреннее представление результата пробы.
type outcomeRecord struct {
	uri     string
	class   probe.Class
	reason  string
	latency time.Duration
}

type controller struct {
	deps           Deps
	n              int
	jobs           int
	probeURL       string
	ctx            context.Context
	cancel         context.CancelFunc
	done           chan struct{}
	mu             sync.Mutex
	results        []string        // URI валидных нод в порядке принятия
	outcomeRecords []outcomeRecord // результаты всех проб
	stops          []func()        // stop-функции запущенных xray, для гарантированной уборки
}

func newController(deps Deps, p params, parent context.Context) *controller {
	ctx, cancel := context.WithCancel(parent)
	return &controller{
		deps:           deps,
		n:              p.n,
		jobs:           p.jobs,
		probeURL:       p.probeURL,
		ctx:            ctx,
		cancel:         cancel,
		done:           make(chan struct{}),
		results:        make([]string, 0, p.n),
		outcomeRecords: make([]outcomeRecord, 0, p.n),
	}
}

func (c *controller) runWave(batch []string) {
	var wg sync.WaitGroup
	sem := make(chan struct{}, c.jobs)

	for _, uri := range batch {
		wg.Add(1)
		sem <- struct{}{}
		go func(u string) {
			defer wg.Done()
			defer func() { <-sem }()
			c.probeOne(u)
		}(uri)
	}
	wg.Wait()
	close(c.done)
}

// probeOne пробует одного кандидата. При успехе (ClassOK) добавляет URI в
// результат; как только набрано n — отменяет контекст и вызывает stop() у
// всех запущенных xray.
func (c *controller) probeOne(uri string) {
	select {
	case <-c.ctx.Done():
		return
	default:
	}

	socksPort, err := c.deps.Allocate()
	if err != nil {
		c.mu.Lock()
		c.outcomeRecords = append(c.outcomeRecords, outcomeRecord{uri: uri, class: probe.ClassDead, reason: "allocate_error"})
		c.mu.Unlock()
		return
	}

	configJSON, err := c.deps.Convert(c.ctx, uri)
	if err != nil {
		// convert_error — пропуск с причиной, не падение.
		c.mu.Lock()
		c.outcomeRecords = append(c.outcomeRecords, outcomeRecord{uri: uri, class: probe.ClassDead, reason: "convert_error"})
		c.mu.Unlock()
		return
	}

	configPath, err := writeTempConfig(configJSON, socksPort)
	if err != nil {
		c.mu.Lock()
		c.outcomeRecords = append(c.outcomeRecords, outcomeRecord{uri: uri, class: probe.ClassDead, reason: "convert_error"})
		c.mu.Unlock()
		return
	}

	socksPort, stop, err := c.deps.Start(c.ctx, configPath)
	if err != nil {
		c.mu.Lock()
		c.outcomeRecords = append(c.outcomeRecords, outcomeRecord{uri: uri, class: probe.ClassDead, reason: "start_error"})
		c.mu.Unlock()
		return
	}
	// Если между Start и регистрацией stop уже отменили контекст —
	// остановим только что запущенный xray и выйдем.
	select {
	case <-c.ctx.Done():
		stop()
		return
	default:
	}
	c.mu.Lock()
	c.stops = append(c.stops, stop)
	c.mu.Unlock()

	socksAddr := "127.0.0.1:" + strconv.Itoa(socksPort)

	res, err := c.deps.Probe(c.ctx, socksAddr, c.probeURL)
	if err != nil {
		c.mu.Lock()
		c.outcomeRecords = append(c.outcomeRecords, outcomeRecord{uri: uri, class: probe.ClassDead, reason: "dead"})
		c.mu.Unlock()
		return
	}

	c.mu.Lock()
	shouldStop := false
	switch res.Class {
	case probe.ClassOK:
		if len(c.results) < c.n {
			c.results = append(c.results, uri)
			if len(c.results) >= c.n {
				shouldStop = true
			}
		}
		c.outcomeRecords = append(c.outcomeRecords, outcomeRecord{uri: uri, class: res.Class, reason: "ok", latency: res.Latency})
	case probe.ClassBlockedCountry:
		c.outcomeRecords = append(c.outcomeRecords, outcomeRecord{uri: uri, class: probe.ClassBlockedCountry, reason: "blocked_country", latency: res.Latency})
	default:
		c.outcomeRecords = append(c.outcomeRecords, outcomeRecord{uri: uri, class: probe.ClassDead, reason: "dead", latency: res.Latency})
	}
	c.mu.Unlock()
	if shouldStop {
		c.stopAll()
	}
}

// outcomes возвращает все результаты в порядке принятия.
func (c *controller) outcomes() []Outcome {
	c.mu.Lock()
	defer c.mu.Unlock()
	outcomes := make([]Outcome, len(c.outcomeRecords))
	for i, o := range c.outcomeRecords {
		outcomes[i] = Outcome{URI: o.uri, Class: o.class, Reason: o.reason, Latency: o.latency}
	}
	return outcomes
}

// stopAll отменяет контекст и вызывает stop() у всех запущенных xray.
func (c *controller) stopAll() {
	c.cancel()
	c.mu.Lock()
	stops := c.stops
	c.mu.Unlock()
	for _, stop := range stops {
		stop()
	}
}

func writeTempConfig(configJSON []byte, socksPort int) (string, error) {
	patched, err := patchSocksPort(configJSON, socksPort)
	if err != nil {
		return "", err
	}
	configJSON = patched
	dir, err := os.MkdirTemp(configTempBase, "orchestrator-config-*")
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, "config.json")
	if err := writeFileFunc(path, configJSON, 0o600); err != nil {
		os.RemoveAll(dir)
		return "", err
	}
	return path, nil
}

// patchSocksPort переписывает порт SOCKS-инбаунда в конфиге на уникальный,
// выданный аллокатором. Без этого все пробы делят один порт и чужой живой
// xray маскирует мёртвую ноду.
func patchSocksPort(cfg []byte, port int) ([]byte, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(cfg, &doc); err != nil {
		return nil, err
	}
	if raw, ok := doc["inbounds"]; ok {
		var inbounds []map[string]json.RawMessage
		if err := json.Unmarshal(raw, &inbounds); err != nil {
			return nil, err
		}
		next := port + 1000
		for _, ib := range inbounds {
			var proto string
			if p, ok := ib["protocol"]; ok {
				_ = json.Unmarshal(p, &proto)
			}
			if proto == "socks" {
				ib["port"] = []byte(strconv.Itoa(port))
			} else {
				// http/redirect тоже должны слушать свободные порты, иначе
				// xray не стартует рядом с чужим xray на 10808/10809.
				ib["port"] = []byte(strconv.Itoa(next))
				next += 1000
			}
		}
		// Marshal map/slice of RawMessage cannot fail.
		nb, _ := json.Marshal(inbounds)
		doc["inbounds"] = nb
	}
	// Marshal map[string]json.RawMessage cannot fail.
	out, _ := json.Marshal(doc)
	return out, nil
}
