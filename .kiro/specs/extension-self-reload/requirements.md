# Requirements Document: `extension-self-reload`

## Project Description

- **Who has the problem**: The operator (`thedawgctor`) and coding agents developing and deploying `modcdp-mcp` extensions across multiple Chromium browsers (`Google Chrome`, `Google Chrome Dev`, and `Microsoft Edge`) and multiple active profiles on macOS.
- **Current situation**: After `npm run build:extensions` compiles updated bundles (`service_worker.js`, `offscreen_keepalive.js`, `options.js`, `manifest.json`) to `~/.config/modcdp-mcp/extensions/{main,dev}`, running Chromium profiles continue executing their old in-memory service workers until the user manually visits `chrome://extensions` / `edge://extensions` and clicks Reload in every profile (or restarts the browsers). External alternatives either require installing third-party helper extensions in every profile (`chrome.management.setEnabled()`, which does not reload `manifest.json` changes) or using CDP `reload_extension` (`INSTALLED_VIA_CDP` creation flags that cause Chrome to delete hand-loaded unpacked extensions on next restart).
- **What should change**:
  1. Add a native debugger-free `Mod.reloadSelf` command in the extension (`extension/src/server/native_mod_handlers.ts`) that replies to the broker over WebSocket first and then schedules `chrome.runtime.reload()` (re-reading updated JS and `manifest.json` without `chrome.debugger` or `INSTALLED_VIA_CDP` side effects).
  2. Add a broker IPC fan-out action `action: "reload_extensions"` in `internal/broker/broker.go` (plus optional `modcdp-mcp reload-extensions` CLI subcommand) that broadcasts `Mod.reloadSelf` across all matching connected ready profile slots and reports per-profile outcomes.
  3. Integrate automatic post-build reload notification into `scripts/build-extensions.mjs` (`npm run build:extensions`) so building extensions automatically reloads all connected Chrome, Chrome Dev, and Edge profiles when the broker is running, while degrading gracefully when no broker is active or `--no-reload` is passed.

---

## Scope & Boundary Context

- **In Scope**:
  - `extension/src/server/native_mod_handlers.ts`: Native `Mod.reloadSelf` handler using `chrome.runtime.reload()`.
  - `extension/src/transport/ChromeDebuggerUpstreamTransport.ts` / `extension/src/server/ModCDPServer.ts`: Pre-reload `detachAllDebuggees()` cleanup when `Mod.reloadSelf` runs.
  - `internal/broker/broker.go`: IPC `action: "reload_extensions"` handler fanning out `Mod.reloadSelf` across connected `StateReady` profile slots (with optional `browser`/`profile` filter and graceful per-slot error reporting for legacy `v0.1.0` workers).
  - `cmd/modcdp-mcp/main.go`: `reload-extensions` CLI subcommand (`--socket-path`, `--profile`, `--delay-ms`, `--timeout-ms`, `--json`) sending `action: "reload_extensions"` to the running broker socket.
  - `scripts/build-extensions.mjs` & `package.json`: Post-build Unix socket broadcast in `npm run build:extensions` (opt-out via `--no-reload` or `MODCDP_NO_RELOAD=1`), plus unit/E2E tests.
- **Out of Scope (Exclusions)**:
  - Modifying Chromium's `Secure Preferences` on disk or calling CDP `Extensions.reload` / `Extensions.loadUnpacked`.
  - Installing external helper extensions (such as `extreload` / `ext-reload`).
  - Adding new MCP tools to `internal/mcp/tools.go` (preserving the existing 12-tool MCP `tools/list` contract).

---

## Requirements

### Requirement 1: Native Debugger-Free `Mod.reloadSelf` Extension Handler

**Objective:** Allow any connected `modcdp-mcp` extension service worker to perform a clean, full in-place reload (`manifest.json` + scripts) via `chrome.runtime.reload()` without attaching `chrome.debugger`, without breaking the WebSocket acknowledgment, and without leaving attached debuggee sessions behind.

#### Acceptance Criteria

1.1. **WHEN** the extension receives `Mod.reloadSelf` with optional `delay_ms` (default `50`, clamped between `10` and `2000`), **THE** ModCDP Extension **SHALL** execute the command through `native_mod_handlers.ts` **WITHOUT** calling `chrome.debugger.attach`.

1.2. **WHEN** `Mod.reloadSelf` is invoked, **THE** ModCDP Extension **SHALL** detach any currently attached `chrome.debugger` debuggees (`detachAllDebuggees()`), return `{ reloading: true, delay_ms, extension_id, build_hash }` immediately so the WebSocket response flushes to the broker, and invoke `chrome.runtime.reload()` after `delay_ms` milliseconds.

1.3. **WHEN** `chrome.runtime.reload()` is unavailable in the runtime environment, **THE** ModCDP Extension **SHALL** return a clear error without scheduling an invalid timer or crashing the service worker.

---

### Requirement 2: Broker IPC Fan-Out (`action: "reload_extensions"`)

**Objective:** Enable the Go broker to broadcast `Mod.reloadSelf` in parallel to all connected Chromium profiles (Chrome, Chrome Dev, and Edge) or a targeted subset, reporting deterministic per-profile results without blocking indefinitely.

#### Acceptance Criteria

2.1. **WHEN** the broker receives an IPC request with `action: "reload_extensions"`, **THE** ModCDP Broker **SHALL** resolve target `StateReady` slots (all ready slots when `browser`/`profile` is empty, `"any"`, `"all"`, or `"*"`, or matching slots via `MatchSlots(..., isDiscovery=true)` when a profile query is provided) and dispatch `Mod.reloadSelf` to every target slot concurrently.

2.2. **WHEN** zero `StateReady` profile slots match or are connected for `action: "reload_extensions"` with no specific filter (or default `"any"`), **THE** ModCDP Broker **SHALL** return `{ "requested": 0, "reloaded": 0, "failed": 0, "results": [] }` without returning a fatal error.

2.3. **WHEN** one or more connected slots acknowledge `Mod.reloadSelf` while another slot rejects it (e.g., an un-reloaded `v0.1.0` worker returning `-32601` / unsupported method, or a timeout within `3,000ms`), **THE** ModCDP Broker **SHALL** isolate per-slot failures, report `{ slot_id, instance_id, browser_brand, profile_name, status, previous_build_hash, error? }` for each slot in `results`, and summarize `requested`, `reloaded`, and `failed` counts.

2.4. **WHEN** a profile reloads via `Mod.reloadSelf` and its new service worker reconnects to the broker, **THE** ModCDP Broker **SHALL** supersede only that `instance_id`'s closing WebSocket (`1001 "superseded"`) and register the updated `build_hash` and `ext_version` while leaving all other profiles undisturbed.

---

### Requirement 3: CLI Subcommand & Automatic `npm run build:extensions` Integration

**Objective:** Allow developers and agents to reload all connected browser profiles automatically as part of `npm run build:extensions` (or manually via CLI) with safe fallback when no broker is active.

#### Acceptance Criteria

3.1. **WHEN** `npm run build:extensions` (`scripts/build-extensions.mjs`) completes compiling both `main` and `dev` extension bundles without `--no-reload` and without `MODCDP_NO_RELOAD=1`, **THE** Build Script **SHALL** connect to `/tmp/modcdp-broker.sock` (or `MODCDP_BROKER_SOCK`), send `{"action":"reload_extensions","params":{"delay_ms":50}}`, and log a per-profile reload summary.

3.2. **IF** the broker Unix socket does not exist (`ENOENT`) or is not listening (`ECONNREFUSED`), **THEN** `scripts/build-extensions.mjs` **SHALL** log an informational notice and exit `0` so offline builds and CI pipelines succeed.

3.3. **WHEN** `modcdp-mcp reload-extensions` is invoked from the CLI (supporting `--socket-path`, `--profile`, `--delay-ms`, and `--json`), **THE** ModCDP CLI **SHALL** send `action: "reload_extensions"` to the broker socket, print human-readable or JSON results, and exit `0` when `failed == 0` (or non-zero when IPC fails or `failed > 0`).

3.4. **WHEN** `go test ./...` and `npm test` are executed, **THE** Test Suite **SHALL** verify `Mod.reloadSelf` response-before-reload timing, pre-reload debugger detach, broker `reload_extensions` parallel fan-out across Chrome/Chrome Dev/Edge mocks, legacy `-32601` slot isolation, `scripts/build-extensions.mjs --no-reload` / live socket reload, and `modcdp-mcp reload-extensions` CLI output.
