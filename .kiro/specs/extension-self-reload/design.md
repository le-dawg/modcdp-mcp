# Technical Design Document: `extension-self-reload`

## 1. Boundary Commitments

### 1.1 Owned by This Spec
- **`extension/src/server/native_mod_handlers.ts` & `extension/src/server/ModCDPServer.ts`**:
  - Register `"Mod.reloadSelf"` in `NATIVE_MOD_METHODS` (`native_mod_handlers.ts`) so it executes natively without calling `chrome.debugger.attach`.
  - Allow `ModCDPServer.ts` to pass a `beforeReload?: () => Promise<void>` (or invoke `detachAllDebuggees()` on `this.client.upstream` before calling `handleReloadSelf` / inside `ModCDPServer.handleCommand`) so any active `chrome.debugger` sessions detach cleanly prior to reload.
  - Implement `handleReloadSelf(params)` in `native_mod_handlers.ts` so it flushes `{ reloading: true, delay_ms, extension_id, build_hash }` over WebSocket *before* `setTimeout(() => chrome.runtime.reload(), delayMs)` runs.
- **`internal/broker/broker.go` & `internal/broker/broker_test.go`**:
  - Handle `action: "reload_extensions"` in `handleIpcRequest` via a new `handleReloadExtensions(req IpcRequest) []byte` method.
  - Support optional `req.Browser` targeting (`""`, `"any"`, `"all"`, `"*"` -> all `StateReady` slots; otherwise `MatchSlots(req.Browser, b.allSlots(), true)`), parallel fan-out via `sendToSingleSlot` with a bounded `3,000ms` default timeout, isolated per-slot error capture (including `-32601` legacy `v0.1.0` detection), and summary counts (`requested`, `reloaded`, `failed`, `results`).
- **`cmd/modcdp-mcp/main.go`**:
  - Add `"reload-extensions"` subcommand in `main()` (`runReloadExtensions(os.Args[2:])`) supporting `--socket-path`, `--profile`, `--delay-ms`, and `--json`.
- **`scripts/build-extensions.mjs` & `package.json`**:
  - After building both `main` and `dev` extension targets to `~/.config/modcdp-mcp/extensions/{main,dev}`, automatically connect to `MODCDP_BROKER_SOCK || "/tmp/modcdp-broker.sock"` over `node:net`, send `{"action":"reload_extensions","params":{"delay_ms":50}}`, and print per-profile reload status unless `--no-reload` or `MODCDP_NO_RELOAD=1` is set.
  - Add `--reload-only` flag in `scripts/build-extensions.mjs` (or `"reload:extensions": "node scripts/build-extensions.mjs --reload-only"` in `package.json`) so agents/users can also trigger a reload without rebuilding.
- **Tests (`internal/broker/broker_test.go`, `tests/extension-native-handlers-and-detach.test.mjs`, `tests/extension-build.test.mjs`, `tests/broker.test.mjs`)**:
  - Verify `Mod.reloadSelf` response ordering, pre-reload debugger detach, broker parallel fan-out + legacy `-32601` isolation, `modcdp-mcp reload-extensions` CLI exit codes, and `build-extensions.mjs` live reload + offline fallback + `--no-reload` opt-out.

### 1.2 Explicitly Not Owned
- Installing third-party helper extensions (`extreload` / `ext-reload`).
- CDP `Extensions.reload` / `Extensions.loadUnpacked` (`INSTALLED_VIA_CDP` creation flags).
- Adding new MCP tools to `internal/mcp/tools.go` (keeps the existing 12-tool MCP `tools/list` contract unchanged).
- Modifying Chromium `Secure Preferences` on disk.

### 1.3 Revalidation Triggers
- Changes to `Mod.reloadSelf` request/response schema.
- Changes to `action: "reload_extensions"` Unix IPC envelope in `internal/broker/broker.go`.

---

## 2. System Flow

```mermaid
sequenceDiagram
    participant Build as "scripts/build-extensions.mjs<br/>(or modcdp-mcp reload-extensions)"
    participant Broker as "internal/broker/broker.go<br/>(/tmp/modcdp-broker.sock)"
    participant SW1 as "Chrome Default (v0.2.0+)<br/>service_worker.js"
    participant SW2 as "Edge Profile 1 (v0.2.0+)<br/>service_worker.js"

    Build->>Build: esbuild compiles main (29292) & dev (29293) to ~/.config/modcdp-mcp/extensions/
    Build->>Broker: Unix IPC: {"action":"reload_extensions","params":{"delay_ms":50}}
    par Parallel Fan-Out across StateReady slots
        Broker->>SW1: WS: {"id":1,"method":"Mod.reloadSelf","params":{"delay_ms":50}}
        Broker->>SW2: WS: {"id":2,"method":"Mod.reloadSelf","params":{"delay_ms":50}}
    end
    SW1-->>SW1: detachAllDebuggees() + setTimeout(chrome.runtime.reload, 50)
    SW2-->>SW2: detachAllDebuggees() + setTimeout(chrome.runtime.reload, 50)
    SW1-->>Broker: WS: {"id":1,"result":{"reloading":true,"delay_ms":50,"build_hash":"..."}}
    SW2-->>Broker: WS: {"id":2,"result":{"reloading":true,"delay_ms":50,"build_hash":"..."}}
    Broker-->>Build: {"requested":2,"reloaded":2,"failed":0,"results":[...]}
    Note over SW1,SW2: After ~50ms, Chrome/Edge re-read disk manifest + JS,<br/>fire onInstalled("update") -> reconnect with new build_hash & newer session_nonce
```

---

## 3. Component & Interface Design

### 3.1 Native `Mod.reloadSelf` Handler (`extension/src/server/native_mod_handlers.ts`, `ModCDPServer.ts`)

*(Satisfies Requirements 1.1, 1.2, 1.3)*

- Add `"Mod.reloadSelf"` to `NATIVE_MOD_METHODS` in `extension/src/server/native_mod_handlers.ts`.
- Define `declare const MODCDP_BUILD_HASH: string | undefined;` (already injected by `esbuild` in `scripts/build-extensions.mjs` and read safely via `typeof MODCDP_BUILD_HASH === "string" ? MODCDP_BUILD_HASH : "dev"`).
- **Pre-Reload Debugger Cleanup**:
  - In `ModCDPServer.ts` `handleCommand` (`extension/src/server/ModCDPServer.ts:295,307`), when `method === "Mod.reloadSelf"`, invoke `(this.client?.upstream as { detachAllDebuggees?: () => Promise<number> } | undefined)?.detachAllDebuggees?.()` before `executeNativeModMethod` so any attached debuggee targets detach cleanly prior to worker reload.
- **Handler Implementation (`handleReloadSelf`)**:
  ```typescript
  async function handleReloadSelf(params: Record<string, unknown>): Promise<ProtocolResult> {
    const runtimeApi = globalThis.chrome?.runtime;
    if (typeof runtimeApi?.reload !== "function") {
      throw new Error("chrome.runtime.reload is unavailable");
    }
    const rawDelay = typeof params.delay_ms === "number" && Number.isFinite(params.delay_ms) ? params.delay_ms : 50;
    const delayMs = Math.min(2000, Math.max(10, Math.round(rawDelay)));
    const buildHash = typeof MODCDP_BUILD_HASH === "string" ? MODCDP_BUILD_HASH : "dev";

    setTimeout(() => {
      runtimeApi.reload();
    }, delayMs);

    return {
      reloading: true,
      delay_ms: delayMs,
      extension_id: runtimeApi.id ?? "",
      build_hash: buildHash,
    };
  }
  ```
- Returning *before* `setTimeout` fires ensures `DownstreamTransportSet.sendResponse()` flushes the WebSocket response before Chromium terminates the service worker.

---

### 3.2 Broker Fan-Out Broadcast (`internal/broker/broker.go`)

*(Satisfies Requirements 2.1, 2.2, 2.3, 2.4)*

- **IPC Dispatch (`handleIpcRequest`)**:
  - Add `case "reload_extensions": return b.handleReloadExtensions(req)`.
- **Target Slot Selection**:
  - Calls `b.refreshPendingCorrelations()`.
  - Builds ready slot list from `b.allSlots()` filtered to `s.State() == StateReady`.
  - If `strings.TrimSpace(req.Browser)` is `""`, `"any"`, `"all"`, or `"*"`, selects all ready slots sorted deterministically by `SlotID`.
  - Otherwise resolves via `MatchSlots(req.Browser, b.allSlots(), true)`. If `ErrBrowserUnavailable` or `ErrProfileNotFound` when no filter was passed, returns zero-count `{ "requested": 0, "reloaded": 0, "failed": 0, "results": [] }`; if an explicit profile filter matched zero slots, returns `ErrProfileNotFound` error JSON.
- **Parallel Execution & Per-Slot Result Isolation**:
  - Default per-slot timeout: `3,000ms` (overridable via `req.TimeoutMs`).
  - Launches one goroutine per target slot calling `b.sendToSingleSlot(slot, sendReq)` with `Method: "Mod.reloadSelf"` and `Params: { "delay_ms": delayMs }`.
  - Each `ReloadSlotOutcome`:
    ```go
    type ReloadSlotOutcome struct {
    	SlotID            string `json:"slot_id"`
    	InstanceID        string `json:"instance_id"`
    	BrowserBrand      string `json:"browser_brand"`
    	ProfileName       string `json:"profile_name,omitempty"`
    	PreviousBuildHash string `json:"previous_build_hash,omitempty"`
    	Status            string `json:"status"` // "reloading" | "unsupported" | "error"
    	Error             string `json:"error,omitempty"`
    }
    ```
  - If `parsed["error"] != nil`: classifies `-32601` / `"Unsupported"` / `"No service-worker command registered"` as `status: "unsupported"` (hinting legacy `v0.1.0` worker requires manual reload), otherwise `status: "error"`, incrementing `failed`.
  - Aggregate response:
    ```json
    {
      "requested": 2,
      "reloaded": 2,
      "failed": 0,
      "results": [...]
    }
    ```

---

### 3.3 CLI Subcommand & Post-Build Hook (`cmd/modcdp-mcp/main.go`, `scripts/build-extensions.mjs`, `package.json`)

*(Satisfies Requirements 3.1, 3.2, 3.3)*

- **`cmd/modcdp-mcp/main.go`**:
  - Add `case "reload-extensions": runReloadExtensions(os.Args[2:])` in `main()`.
  - Parse flags: `--socket-path` (default `broker.BrokerSockPath`), `--profile` (default `"any"`), `--delay-ms` (default `50`), `--timeout-ms` (default `3000`), `--json` (default `false`).
  - Uses `mcp.SendToBroker(*socketPath, req, 0)` (no auto-spawn, since reloading extensions only applies to an already-running broker!).
  - Prints JSON (if `--json`) or concise per-profile status lines, exiting `0` when `failed == 0` and `1` on IPC error or `failed > 0`.
- **`scripts/build-extensions.mjs` & `package.json`**:
  - Parse CLI args `--no-reload` and `--reload-only`, plus `process.env.MODCDP_NO_RELOAD === "1"` and `process.env.MODCDP_BROKER_SOCK || "/tmp/modcdp-broker.sock"`.
  - Unless `--reload-only`, runs the existing `esbuild` compilation + post-build assertions for `main` and `dev`.
  - Unless `--no-reload` or `MODCDP_NO_RELOAD === "1"`, calls `reloadConnectedExtensions(sockPath)`:
    - Attempts `net.createConnection(sockPath)`, writes `{"action":"reload_extensions","params":{"delay_ms":50}}\n` with a `4000ms` socket timeout.
    - On `ENOENT` / `ECONNREFUSED`: prints `ℹ Broker socket not running; skipping live extension reload.` and exits `0`.
    - On broker response: prints each profile's `slot_id`, `browser_brand`, `profile_name`, and `status` (`reloading` / `unsupported` / `error`).
  - Update `tests/extension-build.test.mjs` to pass `MODCDP_NO_RELOAD: "1"` when testing offline build output, plus add tests for live socket reload broadcast and `ENOENT` graceful exit.

---

## 4. File Structure Plan

| File Path | Action | Single Responsibility |
| :--- | :--- | :--- |
| `extension/src/server/native_mod_handlers.ts` | Modify | Register `"Mod.reloadSelf"` and `handleReloadSelf` scheduling `chrome.runtime.reload()` after flushing WS response. |
| `extension/src/server/ModCDPServer.ts` | Modify | Detach any active `chrome.debugger` targets via `detachAllDebuggees()` before executing `Mod.reloadSelf`. |
| `internal/broker/broker.go` | Modify | Add `action: "reload_extensions"` and `handleReloadExtensions()` parallel fan-out with per-slot status/unsupported isolation. |
| `cmd/modcdp-mcp/main.go` | Modify | Add `reload-extensions` CLI subcommand (`--socket-path`, `--profile`, `--delay-ms`, `--json`). |
| `scripts/build-extensions.mjs` | Modify | Add post-build Unix IPC `reload_extensions` broadcast (`--no-reload` / `--reload-only` / `MODCDP_NO_RELOAD=1` + `ENOENT` fallback). |
| `package.json` | Modify | Add `"reload:extensions": "node scripts/build-extensions.mjs --reload-only"` script. |
| `internal/broker/broker_test.go` | Modify | Test `reload_extensions` fan-out, empty slots, profile filter, and `-32601` legacy worker isolation. |
| `tests/extension-native-handlers-and-detach.test.mjs` | Modify | Test `Mod.reloadSelf` response-before-reload timing, `delay_ms` clamping, unavailability error, and pre-reload `detachAllDebuggees()`. |
| `tests/extension-build.test.mjs` & `tests/broker.test.mjs` | Modify | Test `build-extensions.mjs` `--reload-only` / live socket broadcast / `ENOENT` graceful exit, and `modcdp-mcp reload-extensions` CLI. |
