# Implementation Plan: `extension-self-reload`

## Task List

- [x] 1. Implement native `Mod.reloadSelf` extension command and pre-reload debugger detach
  - [x] 1.1 Add `Mod.reloadSelf` handler to `extension/src/server/native_mod_handlers.ts` and pre-reload `detachAllDebuggees()` in `ModCDPServer.ts`
    - _Boundary: ExtensionSelfReload_
    - _Requirements: 1.1, 1.2, 1.3_
    - Register `"Mod.reloadSelf"` in `NATIVE_MOD_METHODS` in `extension/src/server/native_mod_handlers.ts` and declare `MODCDP_BUILD_HASH`.
    - Implement `handleReloadSelf(params)` to validate `chrome.runtime.reload`, clamp `delay_ms` (`10`–`2000`, default `50`), schedule `setTimeout(() => chrome.runtime.reload(), delayMs)`, and immediately return `{ reloading: true, delay_ms, extension_id, build_hash }` before the timer fires.
    - In `extension/src/server/ModCDPServer.ts` `handleCommand`, invoke `detachAllDebuggees()` on `this.client?.upstream` before running `Mod.reloadSelf`.
    - Add unit tests in `tests/extension-native-handlers-and-detach.test.mjs` covering response-before-reload timing, `delay_ms` clamping, missing `chrome.runtime.reload` error, zero `chrome.debugger.attach` calls, and pre-reload `detachAllDebuggees()`.
    - Observable done state: `node --test tests/extension-native-handlers-and-detach.test.mjs` and `(cd extension && npx tsc --noEmit)` exit 0.

- [x] 2. Implement broker `reload_extensions` fan-out and `modcdp-mcp reload-extensions` CLI
  - [x] 2.1 Add `action: "reload_extensions"` parallel fan-out in `internal/broker/broker.go`
    - _Boundary: BrokerReloadBroadcast_
    - _Depends: 1.1_
    - _Requirements: 2.1, 2.2, 2.3, 2.4_
    - Add `case "reload_extensions":` in `handleIpcRequest` and implement `handleReloadExtensions(req IpcRequest)` dispatching `Mod.reloadSelf` concurrently across all matching `StateReady` slots (`b.allSlots()` for empty/`"any"`/`"all"`/`"*"`, or `MatchSlots(..., true)` for specific queries).
    - Return `{ requested: 0, reloaded: 0, failed: 0, results: [] }` when zero slots match with no explicit filter, and isolate per-slot `-32601` / unsupported responses (`status: "unsupported"`) and `3,000ms` timeouts without failing healthy slots.
    - Add Go unit/integration tests in `internal/broker/broker_test.go` covering zero-slot response, multi-profile parallel fan-out, filtered profile reload, legacy `-32601` isolation, and post-reload reconnect superseding with updated `build_hash`.
    - Observable done state: `go test -race -count=1 ./internal/broker/... -v` exits 0.

  - [x] 2.2 Add `modcdp-mcp reload-extensions` CLI subcommand in `cmd/modcdp-mcp/main.go`
    - _Boundary: CLIReloadCommand_
    - _Depends: 2.1_
    - _Requirements: 3.3, 3.4_
    - Add `case "reload-extensions":` in `cmd/modcdp-mcp/main.go` calling `runReloadExtensions(os.Args[2:])` with `--socket-path`, `--profile`, `--delay-ms`, `--timeout-ms`, and `--json` flags, using `mcp.SendToBroker(*socketPath, req, 0)` (no auto-spawn).
    - Print JSON when `--json` is passed or a concise per-profile status table otherwise, exiting `0` when `failed == 0` and non-zero on IPC errors or `failed > 0`.
    - Add CLI E2E coverage in `tests/broker.test.mjs` verifying `modcdp-mcp reload-extensions --socket-path=... --json` against an isolated multi-profile broker.
    - Observable done state: `go test -race -count=1 ./...`, `go vet ./...`, and `node --test tests/broker.test.mjs` exit 0.

- [ ] 3. Integrate automatic post-build reload into `scripts/build-extensions.mjs` and verify end-to-end
  - [ ] 3.1 Wire `scripts/build-extensions.mjs` (`--no-reload`, `--reload-only`, `MODCDP_NO_RELOAD=1`) and `package.json`
    - _Boundary: BuildScriptReloadHook_
    - _Depends: 1.1, 2.1, 2.2_
    - _Requirements: 3.1, 3.2, 3.4_
    - Update `scripts/build-extensions.mjs` to trigger `{"action":"reload_extensions","params":{"delay_ms":50}}` over `MODCDP_BROKER_SOCK || "/tmp/modcdp-broker.sock"` after compiling both `main` and `dev` extension bundles (unless `--no-reload` or `MODCDP_NO_RELOAD=1` is set), exiting `0` gracefully on `ENOENT`/`ECONNREFUSED`.
    - Support `--reload-only` in `scripts/build-extensions.mjs` and add `"reload:extensions": "node scripts/build-extensions.mjs --reload-only"` to `package.json`.
    - Update `tests/extension-build.test.mjs` to test offline `--no-reload`, missing socket `ENOENT` graceful exit `0`, and live `--reload-only` against a mock Unix socket broker, then run full `go test -race -count=1 ./...` and `npm test`.
    - Observable done state: `npm run build:extensions -- --no-reload`, `go test -race -count=1 ./...`, and `npm test` all exit 0.
