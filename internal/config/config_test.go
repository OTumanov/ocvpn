package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// envOf строит getenv из карты: отсутствующий ключ = переменная не задана.
func envOf(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

// writeSubs создаёт читаемый файл-кандидат и возвращает его путь.
func writeSubs(t *testing.T) string {
	t.Helper()
	f := filepath.Join(t.TempDir(), "subs.txt")
	if err := os.WriteFile(f, []byte("vless://example\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return f
}

func validArgs(subs string) []string {
	return []string{"--subs", subs, "--out", "nodes.json"}
}

func TestParseValid(t *testing.T) {
	subs := writeSubs(t)
	home := map[string]string{"HOME": "/home/tester"}

	tests := []struct {
		name string
		args []string
		env  map[string]string
		want Config
	}{
		{
			name: "defaults",
			args: validArgs(subs),
			env:  home,
			want: Config{
				SubsPath: subs, OutPath: "nodes.json",
				N: 5, Prefix: "node-", Jobs: 8,
				Timeout: 4 * time.Second, Startup: 400 * time.Millisecond,
				ProbeURL:  "https://api.opencode.ai",
				Blocked:   []string{"RU", "BY"},
				CachePath: "/home/tester/.local/share/ocvpn/balance_cache.ndjson",
				CacheTTL:  1800,
				Script:    DefaultScript,
			},
		},
		{
			name: "all flags",
			args: []string{
				"--subs", subs, "--out", "n.json", "--report", "r.json",
				"--n", "7", "--prefix", "x-", "--jobs", "2",
				"--timeout", "9s", "--startup", "150ms",
				"--probe-url", "https://example.com", "--blocked", "CN, IR",
				"--xray", "/opt/xray", "--tmpdir", "/vt", "--cache", "/c.ndjson",
				"--cache-ttl", "60", "--quarantine", "q.tsv", "--validate",
			},
			env: home,
			want: Config{
				SubsPath: subs, OutPath: "n.json", ReportPath: "r.json",
				N: 7, Prefix: "x-", Jobs: 2,
				Timeout: 9 * time.Second, Startup: 150 * time.Millisecond,
				ProbeURL: "https://example.com",
				Blocked:  []string{"CN", "IR"},
				XrayPath: "/opt/xray", TmpDir: "/vt", CachePath: "/c.ndjson",
				CacheTTL: 60, QuarantinePath: "q.tsv", Validate: true,
				Script: DefaultScript,
			},
		},
		{
			name: "env provides, flags absent",
			args: validArgs(subs),
			env: map[string]string{
				"HOME": "/home/tester", "OCVPN_BALANCE_POOL": "7",
				"OCVPN_PROBE_JOBS": "3", "OCVPN_PROBE_TIMEOUT": "9s",
				"OCVPN_PROBE_SLEEP": "150ms", "OCVPN_BALANCE_PROBE_URL": "https://env.example",
				"OCVPN_BLOCKED_COUNTRIES": "CN,IR", "XRAY_BIN": "/env/xray",
				"TMPDIR": "/env/tmp", "OCVPN_STATE_DIR": "/state",
				"OCVPN_CACHE_TTL": "60", "OCVPN_BALANCE_VALIDATE": "1",
			},
			want: Config{
				SubsPath: subs, OutPath: "nodes.json",
				N: 7, Prefix: "node-", Jobs: 3,
				Timeout: 9 * time.Second, Startup: 150 * time.Millisecond,
				ProbeURL: "https://env.example",
				Blocked:  []string{"CN", "IR"},
				XrayPath: "/env/xray", TmpDir: "/env/tmp",
				CachePath: "/state/balance_cache.ndjson", CacheTTL: 60,
				Validate: true,
				Script:   DefaultScript,
			},
		},
		{
			name: "flag beats env",
			args: []string{
				"--subs", subs, "--out", "nodes.json",
				"--n", "4", "--jobs", "6", "--timeout", "2s", "--startup", "10ms",
				"--probe-url", "https://flag.example", "--blocked", "DE",
				"--xray", "/flag/xray", "--tmpdir", "/flag/tmp",
				"--cache", "/flag/cache.ndjson", "--cache-ttl", "5",
				"--validate=false",
			},
			env: map[string]string{
				"HOME": "/home/tester", "OCVPN_BALANCE_POOL": "7",
				"OCVPN_PROBE_JOBS": "3", "OCVPN_PROBE_TIMEOUT": "9s",
				"OCVPN_PROBE_SLEEP": "150ms", "OCVPN_BALANCE_PROBE_URL": "https://env.example",
				"OCVPN_BLOCKED_COUNTRIES": "CN", "XRAY_BIN": "/env/xray",
				"TMPDIR": "/env/tmp", "OCVPN_STATE_DIR": "/env/state",
				"OCVPN_CACHE_TTL": "60", "OCVPN_BALANCE_VALIDATE": "1",
			},
			want: Config{
				SubsPath: subs, OutPath: "nodes.json",
				N: 4, Prefix: "node-", Jobs: 6,
				Timeout: 2 * time.Second, Startup: 10 * time.Millisecond,
				ProbeURL: "https://flag.example",
				Blocked:  []string{"DE"},
				XrayPath: "/flag/xray", TmpDir: "/flag/tmp",
				CachePath: "/flag/cache.ndjson", CacheTTL: 5,
				Validate: false,
				Script:   DefaultScript,
			},
		},
		{
			name: "n lower bound",
			args: append(validArgs(subs), "--n", "3"),
			env:  home,
			want: Config{SubsPath: subs, OutPath: "nodes.json", N: 3, Prefix: "node-",
				Jobs: 8, Timeout: 4 * time.Second, Startup: 400 * time.Millisecond,
				ProbeURL: "https://api.opencode.ai", Blocked: []string{"RU", "BY"},
				CachePath: "/home/tester/.local/share/ocvpn/balance_cache.ndjson", CacheTTL: 1800,
				Script: DefaultScript},
		},
		{
			name: "n upper bound",
			args: append(validArgs(subs), "--n", "7"),
			env:  home,
			want: Config{SubsPath: subs, OutPath: "nodes.json", N: 7, Prefix: "node-",
				Jobs: 8, Timeout: 4 * time.Second, Startup: 400 * time.Millisecond,
				ProbeURL: "https://api.opencode.ai", Blocked: []string{"RU", "BY"},
				CachePath: "/home/tester/.local/share/ocvpn/balance_cache.ndjson", CacheTTL: 1800,
				Script: DefaultScript},
		},
		{
			name: "empty blocked flag means none",
			args: append(validArgs(subs), "--blocked", ""),
			env:  home,
			want: Config{SubsPath: subs, OutPath: "nodes.json", N: 5, Prefix: "node-",
				Jobs: 8, Timeout: 4 * time.Second, Startup: 400 * time.Millisecond,
				ProbeURL: "https://api.opencode.ai", Blocked: []string{},
				CachePath: "/home/tester/.local/share/ocvpn/balance_cache.ndjson", CacheTTL: 1800,
				Script: DefaultScript},
		},
		{
			name: "cache-ttl zero is allowed",
			args: append(validArgs(subs), "--cache-ttl", "0"),
			env:  home,
			want: Config{SubsPath: subs, OutPath: "nodes.json", N: 5, Prefix: "node-",
				Jobs: 8, Timeout: 4 * time.Second, Startup: 400 * time.Millisecond,
				ProbeURL: "https://api.opencode.ai", Blocked: []string{"RU", "BY"},
				CachePath: "/home/tester/.local/share/ocvpn/balance_cache.ndjson", CacheTTL: 0,
				Script: DefaultScript},
		},
		{
			name: "no HOME and no OCVPN_STATE_DIR leaves cache empty",
			args: validArgs(subs),
			env:  map[string]string{},
			want: Config{SubsPath: subs, OutPath: "nodes.json", N: 5, Prefix: "node-",
				Jobs: 8, Timeout: 4 * time.Second, Startup: 400 * time.Millisecond,
				ProbeURL: "https://api.opencode.ai", Blocked: []string{"RU", "BY"},
				CachePath: "", CacheTTL: 1800,
				Script: DefaultScript},
		},
		{
			name: "validate truthy variants",
			args: validArgs(subs),
			env:  map[string]string{"HOME": "/h", "OCVPN_BALANCE_VALIDATE": "true"},
			want: Config{SubsPath: subs, OutPath: "nodes.json", N: 5, Prefix: "node-",
				Jobs: 8, Timeout: 4 * time.Second, Startup: 400 * time.Millisecond,
				ProbeURL: "https://api.opencode.ai", Blocked: []string{"RU", "BY"},
				CachePath: "/h/.local/share/ocvpn/balance_cache.ndjson", CacheTTL: 1800,
				Validate: true,
				Script:   DefaultScript},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := Parse(tt.args, envOf(tt.env))
			if err != nil {
				t.Fatalf("Parse() error = %v, want nil", err)
			}
			if !reflect.DeepEqual(cfg, tt.want) {
				t.Errorf("Parse() =\n%+v\nwant\n%+v", cfg, tt.want)
			}
		})
	}
}

func TestParseErrors(t *testing.T) {
	subs := writeSubs(t)
	dir := t.TempDir()
	noRead := filepath.Join(t.TempDir(), "noread.txt")
	if err := os.WriteFile(noRead, []byte("x"), 0o000); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		args    []string
		env     map[string]string
		wantErr string
	}{
		{name: "unknown flag", args: append(validArgs(subs), "--nope"), wantErr: "nope"},
		{name: "n too high", args: append(validArgs(subs), "--n", "8"), wantErr: "--n"},
		{name: "n too low", args: append(validArgs(subs), "--n", "2"), wantErr: "--n"},
		{name: "n not a number", args: append(validArgs(subs), "--n", "abc"), wantErr: "n"},
		{name: "n from env too high", args: validArgs(subs), env: map[string]string{"OCVPN_BALANCE_POOL": "9"}, wantErr: "OCVPN_BALANCE_POOL"},
		{name: "n from env not a number", args: validArgs(subs), env: map[string]string{"OCVPN_BALANCE_POOL": "abc"}, wantErr: "OCVPN_BALANCE_POOL"},
		{name: "missing --subs", args: []string{"--out", "nodes.json"}, wantErr: "--subs"},
		{name: "missing --out", args: []string{"--subs", subs}, wantErr: "--out"},
		{name: "subs does not exist", args: []string{"--subs", "/nonexistent/ocvpn-probe-test-xyz", "--out", "o.json"}, wantErr: "--subs"},
		{name: "subs is a directory", args: []string{"--subs", dir, "--out", "o.json"}, wantErr: "--subs"},
		{name: "subs not readable", args: []string{"--subs", noRead, "--out", "o.json"}, wantErr: "--subs"},
		{name: "timeout garbage", args: append(validArgs(subs), "--timeout", "bogus"), wantErr: "timeout"},
		{name: "timeout zero", args: append(validArgs(subs), "--timeout", "0"), wantErr: "--timeout"},
		{name: "timeout env garbage", args: validArgs(subs), env: map[string]string{"OCVPN_PROBE_TIMEOUT": "bogus"}, wantErr: "OCVPN_PROBE_TIMEOUT"},
		{name: "startup garbage", args: append(validArgs(subs), "--startup", "bogus"), wantErr: "startup"},
		{name: "startup env garbage", args: validArgs(subs), env: map[string]string{"OCVPN_PROBE_SLEEP": "bogus"}, wantErr: "OCVPN_PROBE_SLEEP"},
		{name: "startup negative", args: append(validArgs(subs), "--startup", "-1s"), wantErr: "startup"},
		{name: "startup env negative", args: validArgs(subs), env: map[string]string{"OCVPN_PROBE_SLEEP": "-1s"}, wantErr: "startup"},
		{name: "jobs zero", args: append(validArgs(subs), "--jobs", "0"), wantErr: "jobs"},
		{name: "jobs not a number", args: append(validArgs(subs), "--jobs", "x"), wantErr: "jobs"},
		{name: "jobs env not a number", args: validArgs(subs), env: map[string]string{"OCVPN_PROBE_JOBS": "x"}, wantErr: "OCVPN_PROBE_JOBS"},
		{name: "jobs env zero", args: validArgs(subs), env: map[string]string{"OCVPN_PROBE_JOBS": "0"}, wantErr: "OCVPN_PROBE_JOBS"},
		{name: "cache-ttl negative", args: append(validArgs(subs), "--cache-ttl=-1"), wantErr: "cache-ttl"},
		{name: "cache-ttl not a number", args: append(validArgs(subs), "--cache-ttl", "x"), wantErr: "cache-ttl"},
		{name: "cache-ttl env not a number", args: validArgs(subs), env: map[string]string{"OCVPN_CACHE_TTL": "x"}, wantErr: "OCVPN_CACHE_TTL"},
		{name: "cache-ttl env negative", args: validArgs(subs), env: map[string]string{"OCVPN_CACHE_TTL": "-5"}, wantErr: "OCVPN_CACHE_TTL"},
		{name: "extra positional args", args: append(validArgs(subs), "extra"), wantErr: "extra"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := Parse(tt.args, envOf(tt.env))
			if err == nil {
				t.Fatalf("Parse() error = nil, want error containing %q (cfg=%+v)", tt.wantErr, cfg)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("Parse() error = %q, want substring %q", err.Error(), tt.wantErr)
			}
		})
	}
}

func TestCheckReadable(t *testing.T) {
	if err := checkReadable(writeSubs(t)); err != nil {
		t.Errorf("readable file: %v", err)
	}
	if err := checkReadable("/nonexistent/ocvpn-probe-test-xyz"); err == nil {
		t.Error("nonexistent file: want error, got nil")
	}
	if err := checkReadable(t.TempDir()); err == nil || !strings.Contains(err.Error(), "directory") {
		t.Errorf("directory: want error containing %q, got %v", "directory", err)
	}
}
