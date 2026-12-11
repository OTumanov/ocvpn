#!/bin/bash
# ocvpn-probe-T2P fixture runner.
# Sources the HEAD version of ocvpn.sh (never the working tree copy) and calls
# only the pure converter functions uri_to_xray / url_host_port.
# No network, no xray binary, no iptables, no systemctl.
set -u

HEAD_SH="${1:-/tmp/opencode/ocvpn-head.sh}"
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
INPUTS="$HERE/inputs.txt"
NODES="$HERE/nodes"

[[ -f "$HEAD_SH" ]] || { echo "missing $HEAD_SH" >&2; exit 2; }

while IFS=$'\t' read -r name uri; do
    [[ -z "$name" || "$name" == \#* ]] && continue
    mkdir -p "$NODES/$name"
    (
        export HOME="$(mktemp -d)"
        export TMPDIR="$(mktemp -d)"
        trap - EXIT   # neutralize the sourced script's EXIT trap (it would rm -rf $TMPDIR — harmless, but keep it tidy)
        # shellcheck disable=SC1090
        source "$HEAD_SH"
        trap - EXIT
        set +e
        wt="$(mktemp -d "$TMPDIR/xraycfg.XXXXXX")"
        out="$(uri_to_xray "$uri" "$wt" 2>&1)"
        rc=$?
        {
            echo "uri_to_xray rc=$rc"
            echo "stdout+stderr:"
            printf '%s\n' "$out"
        } > "$NODES/$name/result.txt"
        if [[ -f "$wt/config.json" ]]; then
            cp "$wt/config.json" "$NODES/$name/config.json"
        fi
        hp="$(url_host_port "$uri" 2>&1)"
        hprc=$?
        {
            echo "url_host_port rc=$hprc"
            echo "output: $hp"
        } > "$NODES/$name/url_host_port.txt"
        rm -rf "$wt"
    )
    echo "done: $name"
done < "$INPUTS"
