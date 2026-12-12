package convert

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// ErrConvert — ошибка конвертации URI (битый/неподдерживаемый URI,
// сбой/таймаут вызова bash-конвертера, отсутствие валидного outbound).
var ErrConvert = errors.New("convert_error")

// Outbound — результат конвертации: proxy-outbound (outbounds[0]) из xray-конфига.
type Outbound struct {
	Raw json.RawMessage
}

// Convert запускает `bash -c 'source <scriptPath>; uri_to_xray "$uri" "$work"'`
// в изолированном temp-каталоге и возвращает outbounds[0] из сгенерированного
// config.json. Никакой сети/xray не поднимается.
//
// Любой сбой конвертации (rc!=0, нет/битый config.json, нет outbounds[0],
// таймаут/отмена ctx) возвращается как ошибка, обёрнутая в ErrConvert;
// исходная причина сохраняется в цепочке (errors.Is/Unwrap).
var mkdirTempDir = os.MkdirTemp

func Convert(ctx context.Context, scriptPath string, uri string) (Outbound, error) {
	if strings.TrimSpace(scriptPath) == "" {
		return Outbound{}, fmt.Errorf("%w: пустой путь к ocvpn.sh", ErrConvert)
	}
	work, err := mkdirTempDir("", "ocvpn-convert-*")
	if err != nil {
		return Outbound{}, fmt.Errorf("%w: mktemp: %v", ErrConvert, err)
	}
	defer os.RemoveAll(work)
	outbound, _, err := convertInDir(ctx, work, scriptPath, uri)
	return outbound, err
}

// ConvertConfig возвращает полный конфиг JSON и outbound[0] из сгенерированного
// config.json. Нужен для получения порта SOCKS-инбаунда из inbounds[].port.
func ConvertConfig(ctx context.Context, scriptPath string, uri string) ([]byte, Outbound, error) {
	if strings.TrimSpace(scriptPath) == "" {
		return nil, Outbound{}, fmt.Errorf("%w: пустой путь к ocvpn.sh", ErrConvert)
	}
	work, err := mkdirTempDir("", "ocvpn-convert-*")
	if err != nil {
		return nil, Outbound{}, fmt.Errorf("%w: mktemp: %v", ErrConvert, err)
	}
	defer os.RemoveAll(work)
	outbound, configJSON, err := convertInDir(ctx, work, scriptPath, uri)
	return configJSON, outbound, err
}

func convertInDir(ctx context.Context, work, scriptPath, uri string) (outbound Outbound, configJSON []byte, err error) {
	// HOME/TMPDIR изолируем как в fixture-runner'е T2P: ocvpn.sh читает
	// ~/.ocvpn-subs-url на source и ставит EXIT trap на TMPDIR.
	home := filepath.Join(work, "home")
	tmp := filepath.Join(work, "tmp")
	cfgDir := filepath.Join(work, "cfg")
	for _, d := range []string{home, tmp, cfgDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return Outbound{}, nil, fmt.Errorf("%w: mkdir %s: %v", ErrConvert, d, err)
		}
	}

	const bashScript = `set -eu
export HOME="$1" TMPDIR="$2"
script="$3"; uri="$4"; outdir="$5"
trap - EXIT
# shellcheck disable=SC1090
. "$script"
trap - EXIT
set +e
uri_to_xray "$uri" "$outdir"
`
	cmd := exec.CommandContext(ctx, "bash", "-c", bashScript, "_", home, tmp, scriptPath, uri, cfgDir)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.CombinedOutput()
	if err != nil {
		// Таймаут/отмена контекста — тоже convert_error, но причина сохраняется.
		if ctx.Err() != nil {
			return Outbound{}, nil, fmt.Errorf("%w: %w: %s", ErrConvert, ctx.Err(), strings.TrimSpace(string(out)))
		}
		return Outbound{}, nil, fmt.Errorf("%w: %v: %s", ErrConvert, err, strings.TrimSpace(string(out)))
	}

	cfgPath := filepath.Join(cfgDir, "config.json")
	b, err := os.ReadFile(cfgPath)
	if err != nil {
		return Outbound{}, nil, fmt.Errorf("%w: config.json не создан: %v: %s", ErrConvert, err, strings.TrimSpace(string(out)))
	}
	outbound, err = extractProxyOutbound(b)
	if err != nil {
		return Outbound{}, nil, err
	}
	return outbound, b, nil
}

func extractProxyOutbound(cfg []byte) (Outbound, error) {
	var doc struct {
		Outbounds []json.RawMessage `json:"outbounds"`
	}
	if err := json.Unmarshal(cfg, &doc); err != nil {
		return Outbound{}, fmt.Errorf("%w: битый config.json: %v", ErrConvert, err)
	}
	if len(doc.Outbounds) == 0 {
		return Outbound{}, fmt.Errorf("%w: config.json без outbounds", ErrConvert)
	}
	// outbounds[0] — proxy (tag "proxy") по контракту uri_to_xray.
	raw := doc.Outbounds[0]
	// Убедимся, что это объект, а не null/мусор.
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return Outbound{}, fmt.Errorf("%w: outbound[0] не объект: %v", ErrConvert, err)
	}
	if len(obj) == 0 {
		return Outbound{}, fmt.Errorf("%w: outbound[0] пустой", ErrConvert)
	}
	return Outbound{Raw: raw}, nil
}
