# Route NVIDIA API through ocvpn

## Intent

Route OpenCode's connected NVIDIA provider API through ocvpn so NVIDIA-hosted model requests use the VPN.

## Approaches

- Add only the exact API hostname — selected; routes the provider API without capturing unrelated NVIDIA traffic.
- Add `*.nvidia.com` — rejected; routes unrelated NVIDIA services too.
- Add the hostname only to this machine's user host list — rejected; changes runtime state but leaves future ocvpn builds unchanged.

## Scope and constraints

- NVIDIA's documented inference endpoint is `https://integrate.api.nvidia.com/v1/chat/completions`; the OpenCode auth list shows the NVIDIA provider connected.
- Add `integrate.api.nvidia.com` to the built-in routing list in `ocvpn.sh` and the bundled macOS copy, keeping both copies in sync.
- Add a regression assertion, bump the version to `1.5.10`, run the relevant tests, and build the Debian package.
- Build only: do not install the package, start/stop the daemon, edit OpenCode provider credentials/configuration, or change the current user's host list.

## Success criteria

- Tests confirm the exact API hostname is in the built-in route list.
- Source and bundled script both report `1.5.10` and contain the same route.
- `dist/ocvpn-1.5.10-all.deb` is built and inspected; no service is started or package installed.
