# NVIDIA API Routing Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Route OpenCode's NVIDIA inference API hostname through ocvpn and build the updated Debian package without installing it or starting/stopping the daemon.

**Architecture:** Add the exact `integrate.api.nvidia.com` hostname to the source and bundled macOS domain arrays, keep both scripts byte-identical, and bump the reported/package version to `1.5.10`. Lock the host and version with an existing coverage assertion, run tests, then build and inspect the `.deb` artifact only.

**Tech Stack:** Bash, existing shell coverage harness, Debian `dpkg-deb` packaging script.

**Spec:** `docs/superpowers/specs/2026-12-07-nvidia-api-routing-design.md`

## Global Constraints

- Route only `integrate.api.nvidia.com`; do not add `*.nvidia.com`.
- Keep `ocvpn.sh` and `packaging/macos/OCVPN.app/Contents/Resources/ocvpn.sh` synchronized.
- Build `dist/ocvpn-1.5.10-all.deb`; do not install it.
- Do not start or stop the ocvpn daemon/service.
- Do not change OpenCode provider configuration, credentials, or the user host list.

## Review Focus

- Exact NVIDIA API hostname versus broad NVIDIA domain coverage — test the built-in array contains the exact API hostname and does not add the broad wildcard.
- Source/bundle drift — compare the bundled macOS script byte-for-byte with `ocvpn.sh`.
- Version mismatch in the built executable/package — assert CLI version `1.5.10` and inspect the Debian package metadata and bundled script.
- Accidental runtime/service mutation during validation — use only tests, syntax checks, and package build/inspection; do not invoke service lifecycle commands or install the package.

---

### Task 1: Add NVIDIA endpoint route and regression coverage

**Files:**
- Modify: `ocvpn.sh:41, 129-132`
- Modify: `packaging/macos/OCVPN.app/Contents/Resources/ocvpn.sh:41, 129-132`
- Modify: `tests/cov-source.sh`
- Modify: `Makefile:1`
- Modify: `README.md:6` and add a `v1.5.10` release note

**Interfaces:**
- Consumes: existing `OPENCODE_DOMAINS` array and `ocvpn --version` CLI.
- Produces: exact `integrate.api.nvidia.com` routing entry and version `1.5.10` in both scripts and default Makefile build.

- [x] **Step 1: Add failing regression assertions** that the built-in `OPENCODE_DOMAINS` contains `integrate.api.nvidia.com` exactly once, does not contain the broad `*.nvidia.com` wildcard, and `OCVPN_VERSION` is `1.5.10`.
- [x] **Step 2: Run `bash tests/cov-source.sh` against the base `ocvpn.sh`; confirm only the NVIDIA host and version assertions fail.**
- [x] **Step 3: Update the source and bundled scripts** with the exact endpoint, set both `OCVPN_VERSION` values to `1.5.10`, and keep the files byte-identical.
- [x] **Step 4: Set the Makefile's default `VERSION` to `1.5.10` and update the README release version/note** to identify `v1.5.10` and the NVIDIA API route.
- [x] **Step 5: Run focused tests and checks** with `bash tests/cov-source.sh`, `bash -n ocvpn.sh packaging/macos/OCVPN.app/Contents/Resources/ocvpn.sh`, `cmp -s ocvpn.sh packaging/macos/OCVPN.app/Contents/Resources/ocvpn.sh`, and `./ocvpn.sh --version`; verify tests pass, scripts match, syntax is valid, and CLI reports `ocvpn 1.5.10`.

### Task 2: Build and inspect the Debian artifact

**Files:**
- Create (ignored build artifact): `dist/ocvpn-1.5.10-all.deb`

**Interfaces:**
- Consumes: versioned source and test results from Task 1.
- Produces: installable package artifact only; no installation or service activation.

- [x] **Step 1: Re-run the focused regression** `bash tests/cov-source.sh`; the full test entrypoint is excluded by the execution ruling in the SDD ledger.
- [x] **Step 2: Build the package** with `bash packaging/debian/build.sh 1.5.10`; confirm the expected artifact exists.
- [x] **Step 3: Inspect package metadata and contents** with `dpkg-deb -f dist/ocvpn-1.5.10-all.deb Version` and `dpkg-deb -x` into a temporary directory; confirm version `1.5.10`, route present, and no service was started or package installed.
