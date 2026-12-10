# Implementation Plan: `energy-and-profile-targeting`

## Task List

- [x] 1. Restore complete TypeScript source tree and unify `esbuild` extension pipeline
  - [x] 1.1 (P) Extract missing core TypeScript modules from `extension/base/modcdp/service_worker.js.map` into `extension/src/`
    - _Boundary: ExtensionBuildPipeline_
    - _Requirements: 6.1_
    - Recover the 11 missing TypeScript source files (`translate/translate.ts`, `transport/UpstreamTransport.ts`, `transport/WSUpstreamTransport.ts`, `transport/ChromeDebuggerUpstreamTransport.ts`, `transport/NativeMessagingDownstreamTransport.ts`, `transport/NATSDownstreamTransport.ts`, `launcher/BrowserLauncher.ts`, `launcher/NoneBrowserLauncher.ts`, `router/AutoSessionRouter.ts`, `injector/ExtensionInjector.ts`, `client/ModCDPClient.ts`) from `extension/base/modcdp/service_worker.js.map` (`sourcesContent`) into `extension/src/`.
    - Ensure `extension/tsconfig.json` and `extension/package.json` typecheck cleanly without missing module imports.
    - Observable done state: All 11 restored `.ts` files exist under `extension/src/` and `npx tsc --noEmit` (or `esbuild` bundle check) resolves all internal imports with zero missing-file errors.

  - [x] 1.2 Coalesce offscreen keepalive to 25s and add profile identity + jittered WS backoff in `extension/src/`
    - _Boundary: ExtensionTransportAndIdentity_
    - _Depends: 1.1_
    - _Requirements: 1.5, 2.1, 2.2, 4.1, 4.5_
    - Create `extension/src/identity/profile_identity.ts` to read/generate persistent `modcdp_instance_id` (UUIDv4) and `modcdp_profile_alias` in `chrome.storage.local`, read `email`/`gaia_id` via `chrome.identity.getProfileUserInfo({ accountStatus: "ANY" })`, and detect `browser_brand` (`"chrome"`, `"chrome-dev"`, `"edge"`) from `navigator.userAgentData` / `navigator.userAgent`.
    - Update `extension/src/transport/ReverseWSDownstreamTransport.ts` to send the enriched `modcdp.reverse.hello` payload (`instance_id`, `session_nonce`, `browser_tag`, `browser_brand`, `email`, `gaia_id`, `profile_alias`), remove the `5,000ms` WS ping timer, implement exponential reconnect backoff (`1,000ms` base → `30,000ms` cap with `±25%` jitter, resetting after `10,000ms` healthy connection), and push updated `modcdp.reverse.hello` when `modcdp_profile_alias` changes in `chrome.storage.onChanged`.
    - Update `extension/src/pages/offscreen_keepalive.ts` to use `25,000ms` keepalive interval, `1,000ms` disconnect retry delay, and `"ModCDPOffscreenKeepAlive"` port name.
    - Create `extension/src/pages/options.ts` and update `extension/base/options.html` to query `"modcdp.config.status"` (replacing broken `"modcdp.options.status"`) and provide an input + save button for `modcdp_profile_alias`.
    - Observable done state: `ReverseWSDownstreamTransport.ts` emits all `ProfileIdentity` fields on handshake with jittered backoff, `offscreen_keepalive.ts` uses `25_000` ms, and `options.ts` queries `"modcdp.config.status"`.

  - [x] 1.3 Implement native debugger-free `Mod.*` handlers and 30s idle `chrome.debugger.detach()` in `extension/src/`
    - _Boundary: ExtensionServerHandlers_
    - _Depends: 1.1, 1.2_
    - _Requirements: 2.3, 2.4, 2.5, 3.1, 3.2, 3.3, 3.4, 3.5_
    - In `extension/src/server/ModCDPServer.ts`, register native MV3 handlers that execute directly via `chrome.tabs`, `chrome.windows`, and `chrome.scripting` without invoking `chrome.debugger.attach`: `Mod.getActiveTab`, `Mod.findTabsByTitle`, `Mod.focusTab`, `Mod.captureActiveTabScreenshot`, `Mod.evalInTab` (supporting `world: "ISOLATED" | "MAIN"`, default `"ISOLATED"`), `Mod.domQuery` (zero-`eval` CSP-safe parameterized runner for `query_all`, `text`, `html`, `attribute`, `click`, `value`, `wait`), `Mod.openTab`, `Mod.navigateTab`, `Mod.reloadTab`, and `Mod.closeTab`.
    - In `extension/src/transport/ChromeDebuggerUpstreamTransport.ts`, add a `30,000ms` idle inactivity timer that calls `chrome.debugger.detach(debuggee)` for all entries in `this.attached_debuggees` and clears the set after 30s without `modcdp_eval` / upstream CDP traffic.
    - Update `extension/src/service_worker.ts` to wire `ModCDPServer` with `ChromeDebuggerUpstreamTransport`, `ReverseWSDownstreamTransport`, and offscreen keepalive initialization.
    - Observable done state: Calling any of the 10 `Mod.*` methods executes with zero `chrome.debugger.attach` calls, while `Mod.evaluate` triggers auto-detach after the idle timeout.

  - [x] 1.4 Rewrite `scripts/build-extensions.mjs` to compile `extension/src/` via `esbuild` and update `tests/extension-build.test.mjs`
    - _Boundary: ExtensionBuildPipeline_
    - _Depends: 1.2, 1.3_
    - _Requirements: 6.2, 6.3, 6.4_
    - Replace regex text-patching of `extension/base/modcdp/service_worker.js` in `scripts/build-extensions.mjs` with `esbuild.build` compiling `extension/src/service_worker.ts`, `extension/src/pages/offscreen_keepalive.ts`, and `extension/src/pages/options.ts` for `main` (`29292`) and `dev` (`29293`).
    - Update generated `manifest.json` permissions to include `"storage"`, `"identity"`, and `"identity.email"` while preserving the canonical `key` (`mdedooklbnfejodmnhmkdpkaedafkehf`).
    - Update `tests/extension-build.test.mjs` to assert `25000`ms keepalive, new manifest permissions, `"modcdp.config.status"` in `options.js`, and zero `nats.ws` references.
    - Observable done state: `npm run build:extensions` and `node --test tests/extension-build.test.mjs` exit 0.

- [x] 2. Implement macOS `Local State` correlation, NFD 3-tier profile matcher, and multi-slot Go broker
  - [x] 2.1 (P) Implement Unicode NFD diacritic-stripping and 3-tier profile resolver (`internal/broker/profile_resolver.go`)
    - _Boundary: BrokerProfileResolver_
    - _Requirements: 5.1, 5.2, 5.4_
    - Create `internal/broker/profile_resolver.go` defining `ProfileMetadata`, `NormalizeForMatch(s string) string` (stripping Unicode diacritics so `Dabbidō` → `dabbido`, lowercasing, and tokenizing), and `MatchSlots(query string, slots []*BrowserSlot, isDiscovery bool) ([]*BrowserSlot, error)`.
    - Implement the 3-tier matching precedence: Tier 1 (Exact match on normalized `slot_id`, `instance_id`, `profile_alias`, `email`, `profile_name`, `profile_dir`, `browser_brand`, or `port_tag`), Tier 2 (All-token substring match across composite normalized metadata), and Tier 3 (Bounded Damerau-Levenshtein edit distance fallback: `0` edits for `<4` chars, `<=1` for `4–6` chars, `<=2` for `>=7` chars).
    - Implement `ErrAmbiguousProfile` (`AMBIGUOUS_PROFILE`) and `ErrProfileNotFound` (`PROFILE_NOT_FOUND`) with structured candidate lists when `!isDiscovery && len(matches) > 1` or `len(matches) == 0`.
    - Create `internal/broker/profile_resolver_test.go` to test all matching tiers and ambiguity cases.
    - Observable done state: `go test ./internal/broker -run TestProfileResolver -v` passes for exact, diacritic substring (`"Dabbido AIR"` → `"Dabbidō (everything AIR)"`), typo fallback (`"Dabido AIR"`), and `AMBIGUOUS_PROFILE` cases.

  - [x] 2.2 Implement macOS Chromium `Local State` + `Local Extension Settings` UUID correlation (`internal/broker/local_state_darwin.go`)
    - _Boundary: BrokerLocalStateCorrelator_
    - _Depends: 2.1_
    - _Requirements: 4.2, 4.3, 4.4_
    - Create `internal/broker/local_state_darwin.go` to scan `Google/Chrome`, `Google/Chrome Dev`, and `Microsoft Edge` user-data directories, parse `Local State` (`profile.info_cache`), and search `<ProfileDir>/Local Extension Settings/mdedooklbnfejodmnhmkdpkaedafkehf/` (`*.log`, `*.ldb`) for `instance_id`.
    - Support configurable base directories in tests (`Config.BrowserDataDirs map[string]string`) so unit tests in `internal/broker/local_state_darwin_test.go` can verify correlation against synthetic `Local State` and LevelDB files without touching host Chrome files.
    - Include fallback correlation by `(browser_brand, email, gaia_id)` when LevelDB files have not flushed to disk yet, and re-attempt disk correlation on `list_profiles` / resolution calls.
    - Observable done state: `go test ./internal/broker -run TestLocalStateCorrelation -v` passes for signed-in profiles, shared-GAIA profiles (`Default`, `Profile 2`, `Profile 15`), and unsigned profiles (`Profile 14` `"PHD/Career Profile"`).

  - [x] 2.3 Upgrade `internal/broker/broker.go` and `cmd/modcdp-mcp/main.go` to multi-slot registry, 25s heartbeat, and discovery fan-out
    - _Boundary: BrokerCore_
    - _Depends: 2.1, 2.2_
    - _Requirements: 1.1, 1.2, 1.3, 1.4, 1.6, 2.2, 2.6, 4.6, 5.3_
    - Update `cmd/modcdp-mcp/main.go` `runBrokerOnly()` to parse `--socket-path=<path>`, `--main-port=<port>`, and `--dev-port=<port>`.
    - Refactor `internal/broker/broker.go` to store concurrent connections in `slotsByInstance map[string]*BrowserSlot` protected by `sync.RWMutex`, set `heartbeatInterval = 25 * time.Second` and `heartbeatEvictAge = 75 * time.Second`, persist `hello` metadata during `handleWSUpgrade`, and scope `1001 "superseded"` eviction and `failPendingForSlot` strictly to matching `instance_id`s.
    - Add IPC `action: "list_profiles"` (and backward-compatible `action: "status"`) returning all connected profile slots and their `ProfileMetadata`.
    - Update `handleSendRequest` to resolve target slots via `MatchSlots`, fan out discovery methods (`Mod.findTabsByTitle`, `Mod.getActiveTab`) across all matching ready slots in parallel while stamping each returned tab with `profile` metadata, and return `ResolvedSlotID` in `IpcResponse` for single-slot action methods.
    - Observable done state: `go test ./internal/broker/... -v` passes all existing and new multi-slot concurrency, fan-out, and ambiguity tests.

- [x] 3. Upgrade MCP tool definitions, fallback slot pinning, and end-to-end verification
  - [x] 3.1 Expand `internal/mcp/tools.go` and `internal/mcp/server.go` with 12 profile-aware tools and fallback slot pinning
    - _Boundary: MCPServerAndTools_
    - _Depends: 2.3_
    - _Requirements: 2.3, 3.1, 3.2, 3.3, 3.4, 3.5, 3.6, 4.6, 5.5_
    - Update `internal/mcp/tools.go` to expose all 12 tools (`list_profiles`, `get_active_tab`, `find_tabs_by_title`, `focus_tab`, `eval_in_tab`, `capture_active_tab_screenshot`, `open_tab`, `navigate_tab`, `reload_tab`, `close_tab`, `dom_query`, `modcdp_eval`), accepting flexible `profile` (and backward-compatible `browser`) strings without the 3-value enum restriction.
    - Route all static and extended tools in `BuildCommandForTool` to their native `Mod.*` methods (`Mod.getActiveTab`, `Mod.findTabsByTitle`, `Mod.focusTab`, `Mod.evalInTab`, `Mod.captureActiveTabScreenshot`, `Mod.openTab`, `Mod.navigateTab`, `Mod.reloadTab`, `Mod.closeTab`, `Mod.domQuery`), keeping `FallbackExpression` as a secondary safety net.
    - Update `internal/mcp/server.go` to handle `list_profiles` via broker IPC `action: "list_profiles"` and pin `FallbackExpression` retries to `resp.ResolvedSlotID`.
    - Create `internal/mcp/tools_test.go` covering all 12 tools, parameter validation, and fallback slot pinning.
    - Observable done state: `go test ./... -v` passes all broker and MCP unit tests.

  - [x] 3.2 Update Node.js E2E test suite (`tests/*.test.mjs`) and verify full build + test matrix
    - _Boundary: E2EVerification_
    - _Depends: 1.4, 2.3, 3.1_
    - _Requirements: 1.1, 2.6, 5.3, 5.4, 6.4_
    - Update `tests/broker.test.mjs`, `tests/mcp-lifecycle.test.mjs`, and `tests/e2e-verification.test.mjs` to test multi-profile simultaneous connections on `:29292`, `list_profiles`, diacritic-insensitive profile targeting (`"Dabbido AIR"`), discovery fan-out, `AMBIGUOUS_PROFILE` rejection on action tools, and the new native `Mod.*` handlers.
    - Build the Go binary (`go build -o modcdp-mcp ./cmd/modcdp-mcp`) and extensions (`npm run build:extensions`), then run `go test ./...` and `npm test`.
    - Observable done state: `go build ./cmd/modcdp-mcp`, `npm run build:extensions`, `go test ./...`, and `npm test` all exit 0 with zero failures.

- [x] 4. Deploy canonical binary/extensions in-place, clear runtime caches/logs, and synchronize skills
  - [x] 4.1 Deploy canonical binary/extensions in-place, truncate bloated broker log, and clear cached MCP schemas
    - _Boundary: FilesystemCleanupAndDeploy_
    - _Depends: 3.2_
    - _Requirements: 7.1, 7.2, 7.3, 7.4_
    - *(Note: Pre-implementation repo/worktree/binary cleanup of `/Users/thedawgctor/Desktop/tempfuk/modcdp-mcp`, `/Users/thedawgctor/Desktop/tempfuk/terminal-help`, stale binaries, CrashReporter plist, and consolidation of `scripts/modcdp_client.mjs` + `internal/mcp/*_test.go` into `/Users/thedawgctor/Desktop/dawgctor-personal-tools/modcdp-mcp` is already completed.)*
    - Install the freshly built Go binary from `/Users/thedawgctor/Desktop/dawgctor-personal-tools/modcdp-mcp` to `/Users/thedawgctor/.local/bin/modcdp-mcp` and deploy the built unpacked extension bundles in-place to `/Users/thedawgctor/.config/modcdp-mcp/extensions/main/` and `/Users/thedawgctor/.config/modcdp-mcp/extensions/dev/`.
    - Truncate `/tmp/modcdp-broker.log` (`22.7 MB` → `0 B`), clear stale schema cache `/Users/thedawgctor/.gemini/antigravity-cli/mcp/modcdp/`, and restart the `com.dawgctor.modcdp-broker` LaunchAgent.
    - Observable done state: Only `/Users/thedawgctor/.local/bin/modcdp-mcp` exists as an executable binary on disk, `/tmp/modcdp-broker.log` is `<1 MB`, and `com.dawgctor.modcdp-broker` is running the updated binary.

  - [x] 4.2 Update and synchronize `modcdp-browser/SKILL.md` across canonical repo and global skill directories
    - _Boundary: SkillSynchronization_
    - _Depends: 3.1, 4.1_
    - _Requirements: 7.5_
    - Update `/Users/thedawgctor/Desktop/dawgctor-personal-tools/modcdp-mcp/.agents/skills/modcdp-browser/SKILL.md` to document all 12 MCP tools (`list_profiles`, `get_active_tab`, `find_tabs_by_title`, `focus_tab`, `eval_in_tab`, `dom_query`, `open_tab`, `navigate_tab`, `reload_tab`, `close_tab`, `capture_active_tab_screenshot`, `modcdp_eval`), flexible `profile` targeting (diacritic-insensitive substring, email, alias, browser brand), and zero-debugger operation.
    - Copy the updated `SKILL.md` to `/Users/thedawgctor/.gemini/config/skills/modcdp-browser/SKILL.md` and `/Users/thedawgctor/.agents/skills/modcdp-browser/SKILL.md`, and verify all 6 Antigravity provider symlinks under `/Users/thedawgctor/.t3/userdata/providers/antigravity/*/config/skills/modcdp-browser/SKILL.md` resolve with identical SHA-256 checksums.
    - Observable done state: `shasum -a 256` is identical across all 3 `SKILL.md` files and all 6 provider symlinks.

## Implementation Notes
- Preserve `CanonicalExtensionID = "mdedooklbnfejodmnhmkdpkaedafkehf"` in both `internal/broker/broker.go` and `manifest.json` so existing unpacked extension installations keep their extension ID and permissions.
- When legacy extension clients connect without `instance_id` (e.g., older test fixtures in `tests/broker.test.mjs`), synthesize a deterministic fallback `instance_id = "legacy:" + browserType` so backward-compatible single-slot tests continue to work seamlessly.
- Task 3.1 Review (FYI for 3.2): `extension/src/server/native_mod_handlers.ts` returns `{ tabs: [...] }` for `Mod.findTabsByTitle`, while `internal/broker/broker.go` `extractTabsFromResult` currently unpacks `[]interface{}` or a single tab object; Task 3.2 should reconcile multi-profile `Mod.findTabsByTitle` `{ tabs: [...] }` unwrapping in `internal/broker/broker.go` so E2E fan-out works seamlessly with the compiled extension.
