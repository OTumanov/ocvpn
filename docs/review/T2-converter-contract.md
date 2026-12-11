# T2 Converter Contract: `uri_to_xray` (URI → xray outbound)

**Task:** ocvpn-probe-T2P (golden fixtures + contract for T2)
**Date:** 2026-12-11
**Source of truth:** `ocvpn.sh` @ HEAD = `d805f1d` "release: ocvpn 1.7.3" in `/home/it-2/ocvpn`.
Extracted with `git -C /home/it-2/ocvpn show HEAD:ocvpn.sh > /tmp/opencode/ocvpn-head.sh`
(sha256 `2b2eeba0be79fda342bf50dc5277ba27f05b84ee4ddab5e8ff6a72aa1e16a643`, 3669 lines).
The working tree `/home/it-2/ocvpn/ocvpn.sh` is WIP (sha `ec64dd8…`, differs from HEAD) and was **not** used.
Line numbers below refer to `/tmp/opencode/ocvpn-head.sh` (== HEAD blob).

## 1. Interface

```bash
uri_to_xray <uri> <tmp_dir>     # ocvpn-head.sh:1472
url_host_port <uri>             # ocvpn-head.sh:1506
```

`uri_to_xray` takes **two** arguments. `$2` is an existing writable temp directory; the
function writes exactly one file:

```
<tmp_dir>/config.json
```

The written file is a **complete** xray config (inbounds + outbounds + routing), not a bare
outbound — see §3. The proxy outbound is `outbounds[0]`, `tag: "proxy"`; `outbounds[1]` is
`{ "tag": "direct", "protocol": "freedom" }`.

Environment read by the converters (all optional, defaults shown):
`OCVPN_VERSION` (1.7.3), `SOCKS_PORT` (10808), `HTTP_PORT` (10809), `REDIRECT_PORT` (12345),
`OCVPN_OS` (from `uname -s`; Linux ⇒ `transparent` inbound = dokodemo-door on `127.0.0.1:$REDIRECT_PORT`
with `followRedirect: true`; macOS ⇒ port 443 with SNI sniffing, no followRedirect).
`is_supported_key` (`:1727`) and `SUPPORTED_RE` (`:131`) accept schemes:
`vless|vmess|trojan|ss|http|https|socks|socks5|socks5h`.

## 2. Supported protocols and dispatch

`uri_to_xray` dispatches on the literal prefix (`ocvpn-head.sh:1472-1486`):

| Scheme                | Converter (line)     | Outbound `protocol` |
|-----------------------|----------------------|---------------------|
| `vless://`            | `vless_to_xray` (1022)  | `vless`          |
| `vmess://`            | `vmess_to_xray` (1154)  | `vmess`          |
| `trojan://`           | `trojan_to_xray` (1238) | `trojan`         |
| `ss://`               | `ss_to_xray` (1326)     | `shadowsocks`    |
| `http://`/`https://`  | `http_to_xray` (1377)   | `http`           |
| `socks://`/`socks5://`/`socks5h://` | `socks_to_xray` (1431) | `socks` |

Any other scheme: `warn "Неподдерживаемый протокол: <scheme>://"` on stderr, `return 1`,
**no file written**.

## 3. Output file: `config.json` layout

Written by `emit_xray_config` (`:727`), one literal heredoc, LF endings, blank lines inside
nested JSON (valid JSON, but byte formatting is not stable for a byte-wise Go port — compare
semantically):

```
log.loglevel: "warning"
inbounds:
  - { tag: "socks",       port: $SOCKS_PORT, listen: "127.0.0.1", protocol: "socks",
      settings: { auth: "noauth", udp: true } }
  - { tag: "http",        port: $HTTP_PORT,  listen: "127.0.0.1", protocol: "http" }
  - { tag: "transparent", port: <443|$REDIRECT_PORT>, listen: "127.0.0.1",
      protocol: "dokodemo-door",
      settings: { network: "tcp" [, followRedirect: true] },     # followRedirect on Linux only
      sniffing: { enabled: true, destOverride: ["http","tls"] } }
outbounds:
  - <proxy outbound, tag "proxy">          # converter-specific, see §4
  - { tag: "direct", protocol: "freedom" }
routing: { domainStrategy: "AsIs", rules: [ transparent→proxy, private-IP-ranges→direct ] }
```

## 4. Proxy outbound schema (tag `proxy`)

Common: `streamSettings` is always present. `tag` is always `"proxy"`. Two settings shapes exist:

**Flat settings** (vless, vmess — no `servers[]` wrapper):

```jsonc
// vless
{ "address": "<host>", "port": <int>, "id": "<uuid>",
  "encryption": "none", ["flow": "<flow>",] "level": 0 }
// vmess
{ "address": "<host>", "port": <int>, "id": "<uuid>",
  "alterId": <int>, "security": "<scy|auto>", "level": 0 }
```

**`servers[]` settings** (trojan, shadowsocks, socks, http):

```jsonc
// trojan
{ "servers": [ { "address","port":<int>,"password" } ] }
// shadowsocks
{ "servers": [ { "address","port":<int>,"method","password" } ] }
// socks / http
{ "servers": [ { "address","port":<int> [, "users":[{"user","pass"}]] } ] }
```

`users[]` is emitted only when the URI carries userinfo (`user:pass@`). For socks/http the
`users` array sits inside the single `servers[0]` object.

`streamSettings` variants:

```jsonc
// security=tls (vless/vmess/trojan)
{ "network": "tcp"|"ws"|"grpc"|"xhttp", "security": "tls",
  "tlsSettings": { "serverName": "<sni>", "allowInsecure": false
                   [, "alpn": ["h2","http/1.1"] ] },   // alpn only if URI carried alpn=
  <wsSettings|xhttpSettings|grpcSettings>? }
// vless security=reality
{ "network": ..., "security": "reality",
  "realitySettings": { "serverName": sni, "fingerprint": fp|"chrome",
                       "publicKey": pbk, "shortId": sid }, ... }
// security absent (vless without security, trojan security!=tls)
{ "network": "tcp"|... , <wsSettings|xhttpSettings|grpcSettings>? }   // NO "security" key
// shadowsocks / socks / http (plain): { "network": "tcp" }  (fixed)
// https (proxy protocol): { "network":"tcp", "security":"tls",
//                          "tlsSettings": { "serverName": host, "allowInsecure": false } }
```

Transport helper blocks (`ws_stream_settings:688`, `grpc_stream_settings:700`,
`xhttp_stream_settings:710`), appended only when `network` matches:

- `net=ws`: `"wsSettings": { "path": <path|"/">, "headers": {"Host": <host_param|sni>} }`
- `net=grpc`: `"grpcSettings": { "serviceName": <serviceName|service> }`
- `net=xhttp` (vless only): `"xhttpSettings": { "path", "host", ["mode"] }` — key is
  `xhttpSettings` (Xray ≥26), host is a **string**, `mode` only when present.

SNI defaulting: vless/trojan/vmess default `sni` to `host_param`, else to the connection
host. ws `Host` header = `host=` param, else the (defaulted) sni. vmess: if `net==h2` it is
silently mapped to `tcp`; **vmess `tls: "reality"` is mapped to plain `security: "tls"`**
(reality is not emitted for vmess). vmess `net==grpc` takes `serviceName` from `path`, else
from `serviceName`. vmess `port`/`aid` are emitted as raw JSON integers (`alterId: 0`), port
as bare number everywhere.

vless `flow` is passed through verbatim (no TLS/reality gating). `type=raw` is normalised to
`tcp` (vless, trojan). Query params recognised (vless): `security, flow, sni, fp, pbk, sid,
alpn, type, path, host, serviceName, mode`. URL-decoding applied to `path`, `sni`, `host`,
`serviceName`, `alpn` and to vless/trojan userinfo.

## 5. `host:port` extraction (`url_host_port`, `:1506`)

Prints `"<host> <port>"` on stdout, exit 0; on any parse failure prints **nothing**, exit 1.

| Scheme class | Algorithm |
|---|---|
| vless/trojan/http(s)/socks(5|5h) | strip scheme; take rest after **last** `@` if any; cut at first `/`,`?`,`#`; must contain `:`; split at **last** `:` → host / port |
| ss | body after `ss://`, strip `#fragment` then `?query`; if it contains `@`: hostport = after last `@`, strip from first `/`; else whole body is base64 (auto-padded) → decode → hostport = after last `@` |
| vmess | base64-decode (auto-pad) → JSON → print `"<add> <port>"` verbatim (no port-format validation) |

**IPv6 (measured, see commands.log):**
- `[2001:db8::1]:443` for vless → prints `[2001:db8::1] 443`, rc=0 — brackets are **kept** in
  the host part. Feeding that host to a TCP dialer (e.g. `ping_host`) fails, so bracketed-IPv6
  nodes are effectively dead-on-arrival in the balancer path.
- `vmess` with `add=::1` → prints `::1 443`, rc=0 (no bracket handling needed — port travels
  in a separate JSON field).
- Unbracketed/no-port IPv6 (`@::1?security=none`) → prints `: 1`, **rc=0** — silently wrong
  split at the last colon; callers cannot detect this from the exit code.
- vless/trojan/etc. converters themselves reject `[::1]:443`-style authorities
  (`sed` uses `[^:]*` for host → "битый URL", rc=1) — so IPv6 never reaches the fixture
  outputs through those paths anyway.

`url_host_port` does **not** validate that port is numeric or ≤65535, and does not resolve DNS.

## 6. Error model / what `convert_error` means

`uri_to_xray` returns **0** only after a converter accepted the URI; on any rejection it logs
`[!] <reason>` to stderr (via `warn()`, yellow) and returns **1** **without writing
config.json**. A missing `<tmp_dir>/config.json` after a failed call is therefore the signal;
a stale file from an earlier call in the same dir would survive — callers must use a fresh
`mktemp -d`.

Concrete failure messages (all rc=1):

| Input condition | stderr line |
|---|---|
| scheme not in supported set | `Неподдерживаемый протокол: <scheme>://` |
| vless/trojan missing uuid/host/port | `vless: битый URL` / `trojan: битый URL` |
| vmess bad base64/JSON | `vmess: не удалось распарсить` |
| vmess decodes to non-object/empty | `vmess: пустой конфиг` |
| vmess missing add/port/id | `vmess: нет host/port/id` |
| ss body not decodable (no `@` form) | `ss: не удалось декодировать` |
| ss decoded but missing parts | `ss: битый URL` |
| http(s)/socks without `:port` | `http: нет порта` / `socks: нет порта` |

Verified negatives (fixtures §7): `vless://no-at-sign-no-port` → rc=1 `vless: битый URL`;
`vless` URI with host but no port (`@noport.example.com?...`) → same rc=1 (port regex `[0-9]+`
unmatched ⇒ empty port ⇒ rejected).

`url_host_port` failures print nothing and return 1 (no message).

A successful `uri_to_xray` says **nothing** about reachability — probing is a separate step
(`node_probe_ok`, out of scope).

## 7. Fixture results (all synthetic, no real credentials)

All generated with `HOME`/`TMPDIR` pointed at fresh `mktemp -d`, subshell, no network, no xray.
Full log: `evidence/ocvpn-probe-T2P/commands.log`; outputs in `evidence/ocvpn-probe-T2P/nodes/<name>/`
(`config.json` when rc=0, `result.txt` = rc + captured stdout/stderr, `url_host_port.txt`).

| name | input (truncated) | rc | config.json | url_host_port |
|---|---|---|---|---|
| vless-tls | `vless://1111…@vless-tls.example.com:443?security=tls&sni=…&type=tcp#T2P-vless-tls` | 0 | ✓ vless+tls | `vless-tls.example.com 443` rc=0 |
| vless-ws  | `vless://6666…@vless-ws.example.com:8443?security=tls&type=ws&path=%2Fwspath&host=cdn.example.com…` | 0 | ✓ ws + wsSettings | `vless-ws.example.com 8443` rc=0 |
| vmess     | `vmess://eyJ2…` (base64 JSON, ws+tls) | 0 | ✓ vmess | `vmess-node.example.com 443` rc=0 |
| trojan    | `trojan://t2p-fake-trojan-pass@trojan.example.com:443?security=tls…` | 0 | ✓ trojan | `trojan.example.com 443` rc=0 |
| ss        | `ss://base64(2022…)…@ss.example.com:8388#T2P-ss` (SIP002) | 0 | ✓ shadowsocks | `ss.example.com 8388` rc=0 |
| socks     | `socks5://t2puser:t2ppass@socks.example.com:1080#T2P-socks` | 0 | ✓ socks+users | `socks.example.com 1080` rc=0 |
| no-port   | `vless://…@noport.example.com?security=none&type=tcp` | 1 | — | rc=1, empty |
| broken    | `vless://no-at-sign-no-port` | 1 | — | rc=1, empty |

All six rc=0 `config.json` parse as JSON (verified with `json.load`). Fixture URIs use
`*.example.com` hosts and invented UUIDs/passwords; nothing here is a live credential.

## 8. Non-obvious facts (the ones a Go port will trip on)

1. **You get a whole xray config, not an outbound.** Every fixture `config.json` carries fixed
   inbounds (socks :10808, http :10809, dokodemo-door :12345/`443`) and a fixed routing table
   (RFC1918/loopback/multicast → `direct`; `AsIs`). T2/T3 must either consume and rewrap this,
   or reimplement only the outbound half and keep the rest byte-compatible.
2. **Two different settings shapes**: vless/vmess are flat (`address`/`port`/`id` at settings
   top level); trojan/ss/socks/http nest under `servers: [ … ]`. The Go port must not unify
   them blindly — the xray JSON schema differs per protocol.
3. **Missing `security` key means plaintext.** vless without `security=` (or trojan with
   `security!=tls`) emits `streamSettings` with **no** `security` field at all; Go must treat
   absent == none, not default to tls.
4. **vmess `tls=reality` silently downgrades to `security:"tls"`**, and `net=h2` silently
   becomes `tcp`. No error, no warning. Conversely vless `type=raw` → `tcp`. A faithful Go
   port must replicate these silent rewrites or fixtures will diverge.
5. **Failure = rc 1 + no file**, and there is **no "half-written" state** from validation
   failures — but there is no cleanup of a stale `config.json` either. And `url_host_port`
   signal differs: rc 0 with garbage output (`: 1`) for pathological IPv6 — exit code is not a
   sufficient validity check for the port part.
6. `url_host_port` and the per-protocol converters parse the authority **differently**:
   `url_host_port` keeps `[brackets]` for IPv6 and splits at the last `:`, while the vless
   converter regex `[^:]*` rejects IPv6 outright. Bracketed-IPv6 nodes pass `url_host_port`
   (rc=0) but die inside `vless_to_xray` ⇒ they can never be probed/activated.
7. ss has **two accepted wire forms**: SIP002 `base64(method:pass)@host:port` (our fixture) and
   legacy whole-body base64 `base64(method:pass@host:port)` (no `@` outside the base64).
   Method/password are decoded with plain `base64.b64decode` + UTF-8 replace — no
   URL-safe-alphabet handling, no padding in the wild is tolerated via manual padding fix.
8. Formatting is not contract. Heredocs leave blank lines and ragged indentation inside the
   JSON (visible in fixtures); compare fixtures **semantically** (parsed JSON), never byte-wise.
9. `port` is emitted as a bare JSON number everywhere, but `url_host_port` returns it as text
   and performs no numeric validation.
10. Sourcing `ocvpn.sh` executes top-level code (env reads of `~/.ocvpn-subs-url` /
    `/etc/ocvpn/subs-url`, `trap cleanup EXIT`) but never `main`; harmless with `HOME`/`TMPDIR`
    pointed at fresh `mktemp -d`, but the T2 harness should keep doing the same.

## 9. Suggested T2 gate

Table-driven golden tests over the 8 fixtures: parse both expected fixture and Go output as
JSON, deep-equal `outbounds[0]` (and routing/inbounds if kept), plus `url_host_port` cases
including bracketed-IPv6 and the `": 1"` quirk, plus rc codes (0/1) and **absence** of
config.json on the two negatives. Regenerate fixtures only via
`docs/review/evidence/ocvpn-probe-T2P/run-fixtures.sh` against a pinned HEAD blob.
