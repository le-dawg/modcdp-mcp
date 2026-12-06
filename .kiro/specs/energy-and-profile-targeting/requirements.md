# Requirements Document: `energy-and-profile-targeting`

## Project Description

- **Who has the problem**: The operator (`thedawgctor`) running `modcdp-mcp` on Apple Silicon (`Apple M4 Max` / `dawgctor's den` and `Mac mini`) alongside agentic LLM harnesses (T3 Code, Antigravity CLI, Claude Code, Codex) across multiple Chromium browsers (`Google Chrome` with 17 profiles, `Google Chrome Dev`, and `Microsoft Edge`).
- **Current situation**:
  1. **Severe Apple Silicon energy drain**: `launchctl print gui/501/com.dawgctor.modcdp-broker` marks the daemon `immediate reason = inefficient` with **4.6M+ context switches (~35–40 CSW/s idle)** and **280,306+ lines** in `/tmp/modcdp-broker.log` because the Go broker only holds two singleton slots (`main` on `:29292` and `dev` on `:29293`) and evicts any existing connection (`1001 "superseded"`) whenever a second browser or profile connects, while evicted extensions retry every `2,000ms` without backoff. Simultaneously, the extension fires a `1,000ms` offscreen keepalive timer, a `5,000ms` WebSocket ping timer, and a `10,000ms` broker ping timer, and attaches `chrome.debugger` (`Target.setAutoAttach`) on the very first static tool call (occurring at the start of 80% of sessions, $p = 1.98 \times 10^{-38}$) without ever calling `chrome.debugger.detach()`.
  2. **Inability to target specific browser profiles without `osascript` (and `osascript` itself is profile-blind)**: Neither Chromium's macOS AppleScript dictionary (`scripting.sdef`) nor Native Messaging PPID inspection exposes which profile owns a window or tab, and all MCP tools restrict `browser` to `["main", "dev", "any"]`.
  3. **Split extension build pipeline**: `scripts/build-extensions.mjs` regex-patches a pre-bundled 1.77 MB `extension/base/modcdp/service_worker.js` (`v0.1.0`) while `extension/src/` (`v0.2.0`) is missing 12 core TypeScript modules that exist only inside `extension/base/modcdp/service_worker.js.map` (`sourcesContent`), and `options.js` queries `"modcdp.options.status"` instead of `"modcdp.config.status"`.
- **What should change**:
  1. Replace singleton slot eviction with concurrent multi-profile slot management, coalesce keepalive/heartbeat timers to `~25s`, add jittered exponential WebSocket reconnect backoff, execute all static and common tab/DOM tools via native MV3 Chrome APIs without attaching `chrome.debugger`, and automatically detach `chrome.debugger` after idle timeout when `modcdp_eval` uses it.
  2. Automatically discover and correlate each connected profile's true display name, `gaia_name`, signed-in email, and browser brand via persistent `chrome.storage.local` `instance_id` UUID correlation against macOS `Local State` + `Local Extension Settings` across Google Chrome, Google Chrome Dev, and Microsoft Edge, plus optional custom aliases in `options.html`.
  3. Support diacritic-insensitive, multi-token substring, and bounded typo-tolerant profile resolution, fanning out discovery tools across profiles and enforcing strict `AMBIGUOUS_PROFILE` errors on action tools when multiple profiles match.
  4. Unify the extension build pipeline so `esbuild` compiles directly from `extension/src/` (restoring the 12 core modules from `service_worker.js.map`).

---

## Scope & Boundary Context

- **In Scope**:
  - Multi-slot concurrent WebSocket broker (`internal/broker/broker.go`) supporting arbitrary simultaneous connections from Google Chrome, Google Chrome Dev, and Microsoft Edge profiles on `:29292` and `:29293`.
  - Coalesced keepalive (`25s`), jittered exponential reconnect backoff (`1s` base → `30s` cap, `±25%` jitter), and bounded log output.
  - Native MV3 service-worker command handlers (`Mod.*`) for the 5 existing static tools (`get_active_tab`, `find_tabs_by_title`, `focus_tab`, `eval_in_tab`, `capture_active_tab_screenshot`) and 5 new debugger-free tools (`open_tab`, `navigate_tab`, `close_tab`, `reload_tab`, `dom_query`), plus `list_profiles` (`list_browsers` alias).
  - Idle `chrome.debugger.detach()` timer (`30s` default) after any `modcdp_eval` debugger attachment.
  - Automatic macOS `Local State` + `Local Extension Settings/<ext_id>` correlation for `instance_id` UUIDs, combined with `chrome.identity.getProfileUserInfo({ accountStatus: "ANY" })`, `navigator.userAgentData`, and editable `options.html` profile alias.
  - Unicode NFD diacritic-stripping + 3-tier profile matching (exact → all-token substring → bounded Levenshtein typo fallback) with discovery fan-out and action-tool `AMBIGUOUS_PROFILE` enforcement.
  - Unified TypeScript + `esbuild` compilation from `extension/src/`, `options.js` status message fix, and `--socket-path` CLI flag parsing in `cmd/modcdp-mcp/main.go`.
  - Filesystem hygiene, duplicate repository/worktree/binary cleanup across `dawgctor's den`, log truncation (`/tmp/modcdp-broker.log`), cached MCP schema cleanup, and `modcdp-browser` skill synchronization.
- **Out of Scope (Exclusions)**:
  - Modifying Chromium's HMAC-protected `Secure Preferences` on disk to sideload unpacked extensions without user interaction.
  - AppleScript (`osascript`) window/tab automation fallback.
  - Non-Chromium browsers (Safari, Firefox) or remote NATS relay servers.

---

## Requirements

### Requirement 1: Multi-Slot Concurrent Broker & Reconnect Storm Elimination

**Objective:** Allow all open Chromium browsers and profiles to maintain simultaneous, non-evicting WebSocket connections to the ModCDP broker so idle reconnect storms and context-switch spikes are eliminated.

#### Acceptance Criteria

1.1. **WHEN** an extension instance connects to the ModCDP broker on port `29292` or `29293` and sends `modcdp.reverse.hello` with a unique `instance_id`, **THE** ModCDP Broker **SHALL** register the connection in a concurrent slot registry keyed by `instance_id` without closing or evicting active WebSocket connections belonging to other `instance_id`s.

1.2. **WHEN** an extension instance reconnects with an `instance_id` that already has an active slot and presents a newer `session_nonce`, **THE** ModCDP Broker **SHALL** supersede and close (`1001 "superseded"`) only the prior WebSocket connection for that same `instance_id`.

1.3. **WHEN** an extension instance connects with an `instance_id` that already has an active slot and presents a `session_nonce` less than or equal to the active slot's `session_nonce`, **THE** ModCDP Broker **SHALL** reject the incoming connection with WebSocket close code `1008` (`"stale_nonce"`) without disturbing the active slot.

1.4. **WHEN** a specific profile slot disconnects, **THE** ModCDP Broker **SHALL** fail pending in-flight requests scoped only to that specific `slot_id` and connection, leaving in-flight requests on all other connected profile slots unaffected.

1.5. **WHEN** the ModCDP extension's WebSocket connection closes or fails to connect, **THE** ModCDP Extension **SHALL** schedule reconnection using exponential backoff starting at `1,000ms` (doubling up to a maximum of `30,000ms`) with `±25%` random jitter, resetting the backoff delay to `1,000ms` only after a connection remains open in the `READY` state for at least `10,000ms`.

1.6. **WHEN** `modcdp-mcp broker` is invoked with `--socket-path=<path>` (including auto-spawn from `internal/mcp/server.go`), **THE** ModCDP CLI **SHALL** parse and bind the Unix domain socket at `<path>` instead of ignoring the flag.

---

### Requirement 2: Coalesced Keepalive & Idle `chrome.debugger` Detachment

**Objective:** Minimize background CPU wakeups on Apple Silicon and eliminate persistent `"started debugging this browser"` infobars and renderer overhead when `chrome.debugger` is not actively executing CDP commands.

#### Acceptance Criteria

2.1. **WHILE** the ModCDP extension is running in a Chromium browser profile, **THE** ModCDP Offscreen Keepalive Document **SHALL** send keepalive heartbeats to the service worker at a coalesced interval of `25,000ms` (replacing the `1,000ms` timer) and reconnect after port disconnect with a `1,000ms` delay.

2.2. **WHILE** a WebSocket connection between the ModCDP Extension and ModCDP Broker is in the `READY` state, **THE** ModCDP Broker **SHALL** send RFC 6455 Ping frames at a `25,000ms` interval with a `75,000ms` stale-eviction threshold, and **THE** ModCDP Extension **SHALL NOT** run a separate `5,000ms` application-level `"ping"` timer.

2.3. **WHEN** an agent invokes any static or native MCP tool (`list_profiles`, `get_active_tab`, `find_tabs_by_title`, `focus_tab`, `eval_in_tab`, `capture_active_tab_screenshot`, `open_tab`, `navigate_tab`, `close_tab`, `reload_tab`, or `dom_query`), **THE** ModCDP Extension **SHALL** execute the command directly using native Chrome Extension APIs (`chrome.tabs`, `chrome.windows`, `chrome.scripting`) **WITHOUT** calling `chrome.debugger.attach` or `Target.setAutoAttach`.

2.4. **WHEN** an agent invokes `modcdp_eval` and the evaluated expression or upstream router attaches `chrome.debugger` to one or more debuggee targets, **THE** ModCDP Extension **SHALL** start or reset a `30,000ms` idle inactivity timer that automatically invokes `chrome.debugger.detach` for all attached debuggees once no `modcdp_eval` or upstream CDP command has run for `30,000ms`.

2.5. **WHEN** an agent invokes `modcdp_eval` with an expression that uses only `chrome.*` extension APIs in the service worker scope, **THE** ModCDP Extension **SHALL** preserve full backward compatibility with existing `modcdp_eval` scripts while ensuring any debugger session opened during evaluation is cleaned up after idle timeout.

2.6. **WHILE** multiple browser profiles are connected and idle for 60 seconds on Apple Silicon, **THE** ModCDP Broker process **SHALL** average fewer than `2` context switches per second per connected profile and zero `"superseded"` eviction log loops.

---

### Requirement 3: Extended Native Debugger-Free MCP Tool Suite

**Objective:** Provide first-class, CSP-safe, debugger-free MCP tools for the top empirical `modcdp_eval` usage patterns (`chrome.scripting.executeScript` at 56.97% and `chrome.tabs.*` lifecycle operations at 18.40% of historical `modcdp_eval` calls).

#### Acceptance Criteria

3.1. **WHEN** an agent invokes `eval_in_tab` with `tab_id` and `code` (and optional `world: "ISOLATED" | "MAIN"`, default `"ISOLATED"`), **THE** ModCDP Extension **SHALL** execute the expression in the target tab without triggering `chrome.debugger.attach` and **SHALL** fall back to CSP-safe execution when page-level `eval()` is blocked by Content Security Policy.

3.2. **WHEN** an agent invokes `dom_query` with `tab_id`, `selector`, and optional `action` (`"query_all" | "text" | "html" | "attribute" | "click" | "value" | "wait"`, plus optional `attribute`, `value`, `limit`, `timeout_ms`), **THE** ModCDP Extension **SHALL** execute a parameterized, CSP-safe `chrome.scripting.executeScript` function (with zero string `eval`) and return structured element metadata (tag, text, attributes, bounding rect, visibility).

3.3. **WHEN** an agent invokes `open_tab` with `url` (and optional `active: boolean`, `window_id: number`, `profile: string`), **THE** ModCDP Extension **SHALL** create the tab via `chrome.tabs.create` in the resolved profile and return `{ tab_id, window_id, url, title, active, profile }`.

3.4. **WHEN** an agent invokes `navigate_tab` with `tab_id` and `url` (and optional `wait_until: "loading" | "complete"`, `timeout_ms: number`, `profile: string`), **THE** ModCDP Extension **SHALL** navigate the tab via `chrome.tabs.update` and, if `wait_until="complete"`, resolve once the tab finishes loading, returning updated tab metadata.

3.5. **WHEN** an agent invokes `reload_tab` (with `tab_id`, optional `bypass_cache: boolean`, `profile: string`) or `close_tab` (with `tab_id` or `tab_ids: number[]`, `profile: string`), **THE** ModCDP Extension **SHALL** reload (`chrome.tabs.reload`) or close (`chrome.tabs.remove`) the specified tab(s) via native Chrome APIs without attaching `chrome.debugger`.

3.6. **WHEN** `tools/list` is requested from `modcdp-mcp`, **THE** ModCDP MCP Server **SHALL** expose `list_profiles`, `get_active_tab`, `find_tabs_by_title`, `focus_tab`, `eval_in_tab`, `capture_active_tab_screenshot`, `open_tab`, `navigate_tab`, `reload_tab`, `close_tab`, `dom_query`, and `modcdp_eval`, all accepting a flexible string `profile` (and backward-compatible `browser`) target parameter without the legacy 3-value `["main", "dev", "any"]` enum lock.

---

### Requirement 4: Automatic Profile Identity Discovery & `Local State` Correlation

**Objective:** Automatically discover each connected browser profile's human-readable profile name, GAIA name, signed-in email, browser brand, and profile directory without manual configuration across 17+ profiles or falling back to `osascript`.

#### Acceptance Criteria

4.1. **WHEN** the ModCDP Extension starts in a browser profile, **THE** ModCDP Extension **SHALL** load or generate a persistent V4 UUID (`instance_id`) in `chrome.storage.local` under key `"modcdp_instance_id"`, read optional user-configured `profile_alias` under key `"modcdp_profile_alias"`, query `chrome.identity.getProfileUserInfo({ accountStatus: "ANY" })` for `email` and `id` (`gaia_id`), inspect `navigator.userAgentData` / `navigator.userAgent` for `browser_brand` (`"chrome"`, `"chrome-dev"`, `"edge"`), and transmit all fields in the initial `modcdp.reverse.hello` handshake.

4.2. **WHEN** the ModCDP Broker receives `modcdp.reverse.hello` containing `instance_id`, **THE** ModCDP Broker **SHALL** store the handshake metadata in `slot.info` immediately during `handleWSUpgrade` and scan macOS Chromium user-data directories (`~/Library/Application Support/Google/Chrome`, `~/Library/Application Support/Google/Chrome Dev`, `~/Library/Application Support/Microsoft Edge`) to locate `<ProfileDir>/Local Extension Settings/mdedooklbnfejodmnhmkdpkaedafkehf/` containing `instance_id`.

4.3. **WHEN** the ModCDP Broker correlates `instance_id` to a `<BrowserUserDataDir>/<ProfileDir>`, **THE** ModCDP Broker **SHALL** read `<BrowserUserDataDir>/Local State` (`profile.info_cache[<ProfileDir>]`) and enrich the slot metadata with the exact `profile_dir` (e.g., `"Default"`, `"Profile 19"`), `profile_name` (e.g., `"Dabbido (everything AIR)"`, `"0x (dawgctor2.0)"`, `"PHD/Career Profile"`), `gaia_name` (e.g., `"Dabbidō f"`), `user_name` (email), and `gaia_id`.

4.4. **IF** LevelDB lock files or delayed flush prevent immediate on-disk `instance_id` correlation during handshake, **THEN** **THE** ModCDP Broker **SHALL** retry disk correlation asynchronously on the first `list_profiles` or profile-targeted lookup and fall back to matching `(browser_brand, email, gaia_id)` against `Local State` when unique.

4.5. **WHEN** a user opens the extension options page (`options.html`), **THE** ModCDP Extension **SHALL** query `"modcdp.config.status"` (fixing the broken `"modcdp.options.status"` message type) and provide an editable input field to view or save a custom `profile_alias` in `chrome.storage.local`, immediately notifying the broker of any alias update.

4.6. **WHEN** an agent invokes `list_profiles`, **THE** ModCDP MCP Server **SHALL** return a deterministic list of all connected profile slots including `slot_id`, `instance_id`, `browser_brand`, `port_tag` (`"main"` / `"dev"`), `profile_dir`, `profile_name`, `gaia_name`, `email`, `profile_alias`, `state`, and `last_activity`.

---

### Requirement 5: Diacritic-Insensitive, Substring & Typo-Tolerant Profile Matching & Ambiguity Safety

**Objective:** Allow the user and LLM agents to target profiles naturally by profile name substring, email, or alias—ignoring diacritics and minor typos (e.g., `"Dabbido AIR"` → `"Dabbidō (everything AIR)"`)—while preventing accidental cross-account actions when a query is ambiguous.

#### Acceptance Criteria

5.1. **WHEN** resolving a `profile` or `browser` target query, **THE** ModCDP Broker **SHALL** normalize both the query string and each connected slot's searchable fields (`slot_id`, `profile_alias`, `email`, `profile_name`, `gaia_name`, `profile_dir`, `browser_brand`, `port_tag`) by applying Unicode NFD decomposition, stripping all combining diacritical marks (`\p{Mn}`, converting `ō` → `o`, `ä` → `a`, etc.), lowercasing, and splitting on whitespace and punctuation into tokens.

5.2. **WHEN** matching a normalized query against connected profile slots, **THE** ModCDP Broker **SHALL** evaluate candidates using a strict 3-tier precedence order—returning only the highest non-empty tier:
  - **Tier 1 (Exact Match):** Exact match on normalized `slot_id`, `instance_id`, `profile_alias`, `email`, `profile_name`, `profile_dir`, or legacy port tag (`"main"`, `"dev"` when only one slot on that port exists).
  - **Tier 2 (All-Token Substring Match):** Every query token is a substring of the candidate slot's concatenated normalized identity fields (so `"Dabbido AIR"` tokens `["dabbido", "air"]` match `"Dabbidō (everything AIR)"`).
  - **Tier 3 (Bounded Typo Fallback):** Evaluated only if Tiers 1 and 2 yield zero matches; every query token matches a candidate token or substring within bounded Damerau-Levenshtein edit distance (`0` edits for `<4` chars, `<=1` edit for `4–6` chars, `<=2` edits for `>=7` chars).

5.3. **WHEN** an agent invokes a discovery tool (`find_tabs_by_title` or `get_active_tab`) with `profile="any"` (or omitted) or a query that matches multiple connected profiles, **THE** ModCDP Broker **SHALL** fan out the command across all matching ready slots in parallel and stamp every returned tab object with its owning profile metadata (`slot_id`, `profile_name`, `email`, `browser_brand`).

5.4. **WHEN** an agent invokes an action or tab-ID-scoped tool (`eval_in_tab`, `dom_query`, `focus_tab`, `capture_active_tab_screenshot`, `open_tab`, `navigate_tab`, `reload_tab`, `close_tab`, or `modcdp_eval`) and the target query (including `"any"` or `"main"`) matches more than one connected profile slot, **THE** ModCDP Broker **SHALL** reject the request before dispatch with typed error `AMBIGUOUS_PROFILE` listing all matching candidate profiles (`slot_id`, `profile_name`, `email`, `browser_brand`).

5.5. **WHEN** `internal/mcp/server.go` executes a `FallbackExpression` retry after a primary command failure, **THE** ModCDP MCP Server **SHALL** pin the fallback request to the exact resolved `slot_id` from the primary request so the fallback never executes in a different profile.

---

### Requirement 6: Unified TypeScript + `esbuild` Extension Build Pipeline & Verification Suite

**Objective:** Eliminate fragile regex text-patching of pre-compiled JS bundles by restoring the complete TypeScript source tree in `extension/src/` and validating all multi-profile and energy-efficiency invariants with automated tests.

#### Acceptance Criteria

6.1. **WHEN** preparing the extension source tree, **THE** ModCDP Repository **SHALL** include the 12 missing TypeScript modules recovered from `extension/base/modcdp/service_worker.js.map` (`sourcesContent`) inside `extension/src/` so that `extension/src/` is a complete, self-contained TypeScript codebase with zero dependency on `extension/base/modcdp/service_worker.js`.

6.2. **WHEN** `npm run build:extensions` (`scripts/build-extensions.mjs`) is executed, **THE** Build Script **SHALL** compile `extension/src/service_worker.ts`, `extension/src/pages/offscreen_keepalive.ts`, and `extension/src/pages/options.ts` via `esbuild` for both `main` (`29292`) and `dev` (`29293`) targets, inject build-time defines (`MODCDP_BRIDGE_PORT`, `MODCDP_BROWSER_TAG`, `MODCDP_BUILD_HASH`), include `"storage"`, `"identity"`, and `"identity.email"` in `manifest.json` permissions, and emit ready-to-load unpacked extensions to `~/.config/modcdp-mcp/extensions/{main,dev}`.

6.3. **WHEN** `npm run build:extensions` completes, **THE** generated bundles **SHALL** contain zero references to NATS (`nats.ws`), zero `1000ms` keepalive timers, and zero `"modcdp.options.status"` mismatches.

6.4. **WHEN** `go test ./...` and `npm test` are executed, **THE** Test Suite **SHALL** verify multi-profile concurrent WebSocket registration without mutual eviction, per-slot `session_nonce` superseding, diacritic-folded 3-tier profile resolution (`"Dabbido AIR"` → `"Dabbidō (everything AIR)"`), `AMBIGUOUS_PROFILE` rejection on action tools, discovery fan-out with profile tagging, native debugger-free command routing, and idle `chrome.debugger.detach()` behavior.

---

### Requirement 7: Filesystem Consolidation, Stale Worktree/Binary Cleanup & Skill Synchronization

**Objective:** Eliminate duplicate ModCDP repository worktrees, stale compiled binaries, bloated `/tmp/modcdp-broker.log` files, and outdated MCP skill/schema caches on `dawgctor's den` while preserving the single canonical repository and all active browser profile bindings.

#### Acceptance Criteria

7.1. **WHEN** consolidating development repositories on `dawgctor's den`, **THE** Implementation Workflow **SHALL** use `/Users/thedawgctor/Desktop/dawgctor-personal-tools/modcdp-mcp` as the single canonical repository, remove the redundant linked git worktree at `/Users/thedawgctor/Desktop/tempfuk/modcdp-mcp` (via `git -C /Users/thedawgctor/Desktop/tempfuk/terminal-help worktree remove /Users/thedawgctor/Desktop/tempfuk/modcdp-mcp`), and remove the obsolete `github.com/modcdp/modcdp-harness` binary at `/Users/thedawgctor/Desktop/tempfuk/terminal-help/bin/modcdp-mcp` **WITHOUT** modifying or deleting any unrelated files or backup directories (`Chrome Backup-Light/`, `Chromebackup-heavy/`, etc.) inside `/Users/thedawgctor/Desktop/tempfuk/terminal-help`.

7.2. **WHEN** cleaning up the canonical repository `/Users/thedawgctor/Desktop/dawgctor-personal-tools/modcdp-mcp` and building the release binary, **THE** Build & Install Workflow **SHALL** remove the stale `70a9f30d2210+dirty` binaries (`./modcdp-mcp` and `./bin/modcdp-mcp`), remove untracked `.agents/teamwork/victory_auditor_1/` and empty `.claude/worktrees/`, and install the freshly compiled binary to `/Users/thedawgctor/.local/bin/modcdp-mcp` (and `./bin/modcdp-mcp`) so all binary locations share one identical SHA-256 hash.

7.3. **WHEN** deploying the updated extensions to `/Users/thedawgctor/.config/modcdp-mcp/extensions/main` and `/Users/thedawgctor/.config/modcdp-mcp/extensions/dev`, **THE** Build Script **SHALL** preserve those exact target paths and `CanonicalExtensionID` (`mdedooklbnfejodmnhmkdpkaedafkehf`) so the 5 existing unpacked browser profile bindings (Google Chrome `Default`, `Profile 13`, `Profile 19`; Google Chrome Dev `Default`; Microsoft Edge `Profile 1`) pick up the new bundles in-place without requiring re-registration in `chrome://extensions`.

7.4. **WHEN** restarting `com.dawgctor.modcdp-broker` via `launchctl` during deployment, **THE** Deployment Workflow **SHALL** truncate the `22.7 MB` `/tmp/modcdp-broker.log` file, remove the stale CrashReporter plist (`/Users/thedawgctor/Library/Application Support/CrashReporter/modcdp-mcp_DA3D75EB-C9C7-5495-AB31-F3BC29E62E2F.plist`), and clear the stale single-tool schema cache at `/Users/thedawgctor/.gemini/antigravity-cli/mcp/modcdp/` so Antigravity CLI re-indexes all 12 tools.

7.5. **WHEN** the 12 profile-aware MCP tools are finalized, **THE** Implementation Workflow **SHALL** update `.agents/skills/modcdp-browser/SKILL.md` in `/Users/thedawgctor/Desktop/dawgctor-personal-tools/modcdp-mcp` and synchronize it to `/Users/thedawgctor/.gemini/config/skills/modcdp-browser/SKILL.md` (which feeds all 6 `~/.t3/userdata/providers/antigravity/*/config/skills/modcdp-browser/SKILL.md` symlinks) and `/Users/thedawgctor/.agents/skills/modcdp-browser/SKILL.md`.

