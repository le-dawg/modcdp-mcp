# Technical Design Document: `energy-and-profile-targeting`

## 1. Boundary Commitments

### 1.1 Owned by This Spec
- **`cmd/modcdp-mcp/main.go`**: Parse `--socket-path=<path>`, `--main-port=<port>`, and `--dev-port=<port>` flags in `runBrokerOnly()` so `internal/mcp/server.go`'s auto-spawned broker (`--socket-path=...`) binds the requested socket path.
- **`internal/broker/` (`broker.go`, `profile_resolver.go`, `local_state_darwin.go`, `broker_test.go`)**:
  - Replace the two fixed `main` and `dev` `BrowserSlot` fields with a thread-safe `slots map[string]*BrowserSlot` keyed by canonical `slot_id` (and indexed by `instance_id`).
  - Persist `modcdp.reverse.hello` identity metadata into `slot.info` during `handleWSUpgrade`, scoping `1001 "superseded"` eviction and `failPendingForSlot` strictly to matching `instance_id`s.
  - Correlate `instance_id` against macOS Chromium `Local Extension Settings` and `Local State` across `Google Chrome`, `Google Chrome Dev`, and `Microsoft Edge` to resolve `profile_dir`, `profile_name`, `gaia_name`, `email`, and `gaia_id`.
  - Implement Unicode NFD diacritic-stripping and 3-tier profile query matching (Tier 1: Exact, Tier 2: All-token substring, Tier 3: Bounded Damerau-Levenshtein edit distance).
  - Support parallel fan-out across matching slots for discovery commands (`Mod.findTabsByTitle`, `Mod.getActiveTab`) and strict `AMBIGUOUS_PROFILE` rejection on single-target action commands when $>1$ slot matches.
  - Increase broker RFC 6455 Ping interval to `25s` and eviction age to `75s`.
- **`internal/mcp/` (`tools.go`, `server.go`, `tools_test.go`)**:
  - Remove the hardcoded `enum: ["main", "dev", "any"]` constraint on `browser`, adding a first-class `profile` string parameter (aliasing `browser` for backward compatibility).
  - Add native MCP tools: `list_profiles`, `open_tab`, `navigate_tab`, `reload_tab`, `close_tab`, and `dom_query`.
  - Route the 5 existing static tools (`get_active_tab`, `find_tabs_by_title`, `focus_tab`, `eval_in_tab`, `capture_active_tab_screenshot`) and 5 new tools to dedicated `Mod.*` service-worker methods instead of `Mod.evaluate`.
  - Pin `FallbackExpression` retries in `server.go` to the `resolved_slot_id` returned by the broker so fallbacks never cross profiles.
- **`extension/src/` & `scripts/build-extensions.mjs`**:
  - Restore the 12 missing TypeScript files from `extension/base/modcdp/service_worker.js.map` (`sourcesContent`) into `extension/src/` and compile `service_worker.js`, `offscreen/offscreen_keepalive.js`, and `options.js` directly via `esbuild`.
  - Implement persistent `instance_id` (`chrome.storage.local`), `profile_alias`, `chrome.identity.getProfileUserInfo({ accountStatus: "ANY" })`, and `browser_brand` detection (`navigator.userAgentData`) in `ReverseWSDownstreamTransport.ts` handshake, plus jittered exponential reconnect backoff (`1s` → `30s`, `±25%` jitter) and removal of the redundant `5s` WS ping timer.
  - Set `offscreen_keepalive.ts` heartbeat interval to `25,000ms`.
  - Register native debugger-free `Mod.*` handlers in `ModCDPServer.ts` for all 10 static/extended tools so `chrome.debugger.attach` is never invoked for them.
  - Add a `30,000ms` idle auto-detach timer in `ChromeDebuggerUpstreamTransport.ts` / `ModCDPServer.ts` so any `chrome.debugger` attachment triggered by `modcdp_eval` automatically detaches after 30s of inactivity.
  - Fix `options.ts` (`"modcdp.config.status"`) and add an editable `profile_alias` form in `options.html`.
- **MacBook (`dawgctor's den`) Filesystem Consolidation, Deployment & Skill Sync**:
  - Maintain `/Users/thedawgctor/Desktop/dawgctor-personal-tools/modcdp-mcp` as the single canonical repository (preserving gitignored `extension/base/modcdp/service_worker.js.map` and `.kiro/specs/`).
  - Deploy the compiled Go binary exclusively to `/Users/thedawgctor/.local/bin/modcdp-mcp` and unpacked extension bundles in-place to `/Users/thedawgctor/.config/modcdp-mcp/extensions/main/` and `/Users/thedawgctor/.config/modcdp-mcp/extensions/dev/`.
  - Remove the redundant git worktree `/Users/thedawgctor/Desktop/tempfuk/modcdp-mcp`, remove the 3 stale `modcdp-mcp` binaries (`modcdp-mcp/modcdp-mcp`, `modcdp-mcp/bin/modcdp-mcp`, and `terminal-help/bin/modcdp-mcp`), remove stale swarm residue (`modcdp-mcp/.agents/teamwork/`, `modcdp-mcp/.claude/worktrees/`), truncate the bloated `22.7 MB` `/tmp/modcdp-broker.log`, and clear the stale Antigravity MCP schema cache `/Users/thedawgctor/.gemini/antigravity-cli/mcp/modcdp/`.
  - Synchronize `modcdp-browser/SKILL.md` across all 3 canonical/global locations (`modcdp-mcp/.agents/skills/modcdp-browser/SKILL.md`, `~/.gemini/config/skills/modcdp-browser/SKILL.md`, and `~/.agents/skills/modcdp-browser/SKILL.md`).

### 1.2 Explicitly Not Owned
- Modifying Chromium's HMAC-protected `Secure Preferences` to force-install unpacked extensions without user interaction.
- `osascript` / AppleScript window targeting.
- NATS relay or Native Messaging host transport (stripped from runtime build).

### 1.3 Revalidation Triggers
- Changes to the `modcdp.reverse.hello` JSON wire schema or Unix socket IPC request/response envelope (`/tmp/modcdp-broker.sock`).
- Changes to the canonical extension public key in `manifest.json` (`CanonicalExtensionID = "mdedooklbnfejodmnhmkdpkaedafkehf"`).

---

## 2. System Architecture

```mermaid
flowchart LR
    subgraph Harnesses["LLM Agent Harnesses"]
        MCPClient["T3 Code / Antigravity / Claude / Codex"]
    end

    subgraph GoBinary["modcdp-mcp (Go darwin/arm64)"]
        MCPServer["internal/mcp/server.go\n(Stdio JSON-RPC)"]
        Broker["internal/broker/broker.go\n(:29292, :29293, /tmp/modcdp-broker.sock)"]
        Resolver["profile_resolver.go +\nlocal_state_darwin.go\n(NFD + 3-Tier Match + Local State)"]
    end

    subgraph Browsers["Chromium Profiles (Concurrent WS Slots)"]
        P1["Chrome: Dabbidō (everything AIR)\ninstance_id: uuid-1"]
        P2["Chrome: 0x (dawgctor2.0)\ninstance_id: uuid-2"]
        P3["Edge: Profile 1\ninstance_id: uuid-3"]
        P4["Chrome Dev: Daniel\ninstance_id: uuid-4"]
    end

    MCPClient <-->|stdio| MCPServer
    MCPServer <-->|Unix IPC| Broker
    Broker <--> Resolver
    Broker <-->|ws://127.0.0.1:29292| P1
    Broker <-->|ws://127.0.0.1:29292| P2
    Broker <-->|ws://127.0.0.1:29292| P3
    Broker <-->|ws://127.0.0.1:29293| P4
```

---

## 3. Component & Interface Design

### 3.1 Extension Identity Handshake & Jittered Backoff (`extension/src/transport/ReverseWSDownstreamTransport.ts`)

*(Satisfies Requirements 1.1, 1.2, 1.5, 2.2, 4.1)*

#### Handshake Payload (`modcdp.reverse.hello`)
On service worker startup, before opening the WebSocket connection, the extension resolves its persistent identity via a new helper `extension/src/identity/profile_identity.ts`:

```typescript
export interface ProfileIdentity {
  instance_id: string;        // Persistent UUIDv4 from chrome.storage.local["modcdp_instance_id"]
  session_nonce: number;      // Monotonic per-SW-process timestamp: Date.now() * 1000 + Math.floor(Math.random() * 1000)
  browser_tag: "main" | "dev";// Injected via MODCDP_BROWSER_TAG build define
  browser_brand: "chrome" | "chrome-dev" | "edge" | "chromium";
  browser_version: string;
  extension_id: string;       // chrome.runtime.id ("mdedooklbnfejodmnhmkdpkaedafkehf")
  ext_version: string;        // chrome.runtime.getManifest().version ("0.2.0")
  build_hash: string;         // Injected via MODCDP_BUILD_HASH build define
  email: string;              // From chrome.identity.getProfileUserInfo({ accountStatus: "ANY" })
  gaia_id: string;            // From chrome.identity.getProfileUserInfo({ accountStatus: "ANY" })
  profile_alias: string;      // Optional user override from chrome.storage.local["modcdp_profile_alias"]
  user_agent: string;         // self.navigator.userAgent
}
```

- **Brand Detection**:
  - Checks `navigator.userAgentData?.brands` and `navigator.userAgent`:
    - Contains `"Microsoft Edge"` or `"Edg/"` → `"edge"`
    - Contains `"Chrome/"` and `MODCDP_BROWSER_TAG === "dev"` → `"chrome-dev"`
    - Contains `"Google Chrome"` or `"Chrome/"` → `"chrome"`
    - Otherwise → `"chromium"`
- **WebSocket Reconnect Backoff & Heartbeat Coalescing**:
  - Remove the `5,000ms` `this.heartbeat_timer = setInterval(..., 5_000)` loop from `ReverseWSDownstreamTransport.ts` (browser WebSocket engines automatically reply to the broker's RFC 6455 Ping frames at the C++ network layer).
  - Replace fixed `DEFAULT_REVERSE_BRIDGE_RECONNECT_INTERVAL_MS = 2_000` with exponential backoff:
    - `baseDelayMs = 1_000`, `maxDelayMs = 30_000`, `attempt = 0`.
    - `delay = Math.min(maxDelayMs, baseDelayMs * Math.pow(2, attempt)) * (0.75 + Math.random() * 0.5)`.
    - Increment `attempt` on close/error; reset `attempt = 0` only after the socket has stayed open for `>= 10,000ms` (or after receiving a valid command from the broker).
- **Dynamic Alias Update**:
  - Listen to `chrome.storage.onChanged` for `modcdp_profile_alias`. When updated in `options.html`, immediately send a fresh `modcdp.reverse.hello` frame over the open WebSocket so the broker updates `slot.info` in real time.

---

### 3.2 Coalesced Offscreen Keepalive (`extension/src/pages/offscreen_keepalive.ts`)

*(Satisfies Requirement 2.1)*

- Update `offscreen_keepalive.ts` (and compiled `offscreen/offscreen_keepalive.js`):
  - Keepalive interval: **`25_000ms`** (`const KEEPALIVE_INTERVAL_MS = 25_000;`), safely inside Chromium MV3's `30,000ms` service-worker idle lifetime while reducing timer wakeups by **25×** compared to `1,000ms`.
  - Port name: unify on `"ModCDPOffscreenKeepAlive"` across both `service_worker.ts` and `offscreen_keepalive.ts`.
  - Reconnect delay on `onDisconnect`: `1,000ms`.

---

### 3.3 Native Debugger-Free MV3 Command Handlers & Idle Debugger Detach (`extension/src/server/ModCDPServer.ts`, `extension/src/transport/ChromeDebuggerUpstreamTransport.ts`)

*(Satisfies Requirements 2.3, 2.4, 2.5, 3.1, 3.2, 3.3, 3.4, 3.5)*

#### Native `Mod.*` Command Handlers in `ModCDPServer.ts`
Instead of routing static tools through `Mod.evaluate` → `evaluateInServiceWorker()` → `chrome.debugger.attach`, `ModCDPServer.ts` registers direct, debugger-free handlers in `DEFAULT_ROUTES` (or intercepts `Mod.*` methods before `client.upstream.send`):

| Method Name | Underlying Chrome MV3 APIs Used (Zero `chrome.debugger`) |
| :--- | :--- |
| `Mod.getActiveTab` | `chrome.tabs.query({ active: true, lastFocusedWindow: true })`, fallback `chrome.tabs.query({ active: true })` |
| `Mod.findTabsByTitle` | `chrome.tabs.query({})` filtered by regex/case-insensitive substring on `tab.title` and optional `url_pattern` on `tab.url` |
| `Mod.focusTab` | `chrome.tabs.update(tabId, { active: true })` + `chrome.windows.update(tab.windowId, { focused: true })` |
| `Mod.captureActiveTabScreenshot` | Resolves target tab (`tab_id` or active tab), obtains `windowId`, calls `chrome.tabs.captureVisibleTab(windowId, { format: "png" })` |
| `Mod.evalInTab` | Runs `chrome.scripting.executeScript({ target: { tabId }, world: params.world ?? "ISOLATED", func, args: [code] })`. First attempts `AsyncFunction` / expression evaluation in `"ISOLATED"` world (which uses the extension's isolated world CSP, bypassing page CSP restrictions that blocked `MAIN` world `eval` in 56.97% of historical `modcdp_eval` calls!). |
| `Mod.domQuery` | Runs a parameterized, zero-`eval` function via `chrome.scripting.executeScript({ target: { tabId }, world: "ISOLATED", func: domQueryRunner, args: [options] })` supporting `action`: `"query_all" \| "text" \| "html" \| "attribute" \| "click" \| "value" \| "wait"`. Never invokes `eval` or `new Function`, so it succeeds on 100% of strict-CSP pages (e.g., Google Cloud Console, GitHub, banking portals). |
| `Mod.openTab` | `chrome.tabs.create({ url, active: params.active ?? true, windowId: params.window_id })` |
| `Mod.navigateTab` | `chrome.tabs.update(tabId, { url })`; if `wait_until === "complete"`, attaches a bounded `chrome.tabs.onUpdated` listener until `changeInfo.status === "complete"` or `timeout_ms` (`15,000ms` default). |
| `Mod.reloadTab` | `chrome.tabs.reload(tabId, { bypassCache: Boolean(params.bypass_cache) })` |
| `Mod.closeTab` | `chrome.tabs.remove(tabIds)` |

#### Idle `chrome.debugger.detach()` in `ChromeDebuggerUpstreamTransport.ts`
- In `ChromeDebuggerUpstreamTransport.ts`:
  - Add `private idleDetachTimer: ReturnType<typeof setTimeout> | null = null;` and `private readonly idleDetachTimeoutMs = 30_000;`.
  - Every call to `send()` or `attachDebuggee()` resets `idleDetachTimer`.
  - When `idleDetachTimer` fires after `30,000ms` with no CDP activity, iterate over `this.attached_debuggees`, parse each serialized debuggee `{ tabId, targetId, extensionId }`, invoke `chrome.debugger.detach(debuggee)` (ignoring harmless `"Detached while handling command"` / `"No target with given id"` errors), and clear `this.attached_debuggees`.
  - Also expose `detachAllDebuggees(): Promise<void>` and call it on `stop()` / WebSocket disconnect.

---

### 3.4 Multi-Slot Broker, `Local State` Correlation & 3-Tier Profile Matcher (`internal/broker/`)

*(Satisfies Requirements 1.1–1.4, 2.2, 2.6, 4.2–4.4, 4.6, 5.1–5.4)*

#### Data Structures (`internal/broker/broker.go`)
```go
const (
	DefaultMainPort    = 29292
	DefaultDevPort     = 29293
	BrokerSockPath     = "/tmp/modcdp-broker.sock"
	handshakeTimeout   = 2000 * time.Millisecond
	heartbeatInterval  = 25 * time.Second
	heartbeatEvictAge  = 75 * time.Second
	defaultToolTimeout = 10 * time.Second
)

const (
	ErrBrowserUnavailable BrokerError = "BROWSER_UNAVAILABLE"
	ErrBrowserConnecting  BrokerError = "BROWSER_CONNECTING"
	ErrSessionStale       BrokerError = "SESSION_STALE"
	ErrEvalTimeout        BrokerError = "EVAL_TIMEOUT"
	ErrAmbiguousProfile   BrokerError = "AMBIGUOUS_PROFILE"
	ErrProfileNotFound    BrokerError = "PROFILE_NOT_FOUND"
)

type ProfileMetadata struct {
	SlotID         string `json:"slot_id"`          // e.g. "chrome:dabbido-everything-air" or "edge:profile-1"
	InstanceID     string `json:"instance_id"`      // Persistent UUID from chrome.storage.local
	PortTag        string `json:"port_tag"`         // "main" (29292) or "dev" (29293)
	BrowserBrand   string `json:"browser_brand"`    // "chrome", "chrome-dev", "edge", "chromium"
	BrowserVersion string `json:"browser_version"`
	ProfileDir     string `json:"profile_dir"`      // From Local State correlation, e.g. "Default", "Profile 19"
	ProfileName    string `json:"profile_name"`     // From Local State info_cache.name, e.g. "Dabbido (everything AIR)"
	GaiaName       string `json:"gaia_name"`        // From Local State info_cache.gaia_name, e.g. "Dabbidō f"
	Email          string `json:"email"`            // From hello.email or Local State info_cache.user_name
	GaiaID         string `json:"gaia_id"`          // From hello.gaia_id or Local State info_cache.gaia_id
	ProfileAlias   string `json:"profile_alias"`    // From options.html override
	ExtVersion     string `json:"ext_version"`
	BuildHash      string `json:"build_hash"`
}
```

- **Slot Registry & Lifecycle**:
  - `Broker` replaces `main BrowserSlot` and `dev BrowserSlot` with:
    - `slotsMu sync.RWMutex`
    - `slotsByInstance map[string]*BrowserSlot` (keyed by `InstanceID`; legacy extensions without `instance_id` synthesize `"legacy:" + portTag`)
  - When `handleWSUpgrade` receives `modcdp.reverse.hello`:
    1. Extracts `InstanceID` (or `"legacy:" + browserType` if empty) and `SessionNonce` (if `0`, assigns `time.Now().UnixNano()`).
    2. Looks up existing slot in `slotsByInstance[instanceID]`.
    3. If an existing slot for the **same `instanceID`** is `StateReady` and `slot.sessionNonce >= hello.SessionNonce`, closes incoming conn with `1008 "stale_nonce"`.
    4. If an existing slot for the **same `instanceID`** has an older `sessionNonce`, closes only that slot's old `ws` with `1001 "superseded"`. Connections for **other `instanceID`s are never touched**.
    5. Runs `CorrelateProfileMetadata(hello)` (`local_state_darwin.go`) to populate `slot.meta` (`ProfileMetadata`) and computes a human-readable, deterministic `SlotID` (e.g., `<browser_brand>:<slug(profile_alias || profile_name || email || instance_id[:8])>`, disambiguated with `-2` if needed).
    6. Registers per-connection `readExtensionLoop` and updates `failPendingForSlot(instanceID, conn)` so disconnecting one profile only cancels pending requests whose `pendingRequest.instanceID == instanceID && pendingRequest.conn == conn`.

#### Automatic macOS `Local State` + `Local Extension Settings` Correlation (`internal/broker/local_state_darwin.go`)
1. Scans the three Chromium user-data roots under `os.UserHomeDir()`:
   - `"chrome"`: `~/Library/Application Support/Google/Chrome`
   - `"chrome-dev"`: `~/Library/Application Support/Google/Chrome Dev`
   - `"edge"`: `~/Library/Application Support/Microsoft Edge`
2. For each candidate root (prioritizing the root matching `hello.BrowserBrand`):
   - Parses `<Root>/Local State` JSON (`profile.info_cache` map of `<ProfileDir>` → `{ name, gaia_name, user_name, gaia_id }`).
   - For each `<ProfileDir>` in `info_cache` (plus `"Default"` and `"Profile *"` glob):
     - Scans files in `<Root>/<ProfileDir>/Local Extension Settings/mdedooklbnfejodmnhmkdpkaedafkehf/` (`*.log`, `*.ldb`) for the ASCII byte sequence of `hello.InstanceID`.
     - When found, caches `instance_id → (BrowserBrand, ProfileDir)` in memory and enriches `ProfileMetadata` with `ProfileDir`, `ProfileName`, `GaiaName`, `Email` (preferring non-empty), and `GaiaID`.
   - **Fallback when LevelDB hasn't flushed to disk yet**:
     - If `hello.Email` or `hello.GaiaID` matches exactly one `<ProfileDir>` in `<Root>/Local State`, assigns that profile metadata immediately and re-verifies on the next `list_profiles` or query call once LevelDB flushes.

#### Unicode NFD Diacritic-Stripping & 3-Tier Profile Matcher (`internal/broker/profile_resolver.go`)
- **`NormalizeForMatch(s string) string`**:
  - Performs Unicode NFD decomposition (implementable in pure Go standard library by mapping UTF-8 runes through a canonical diacritic folding table + stripping Unicode category `Mn` non-spacing marks: `ō` → `o`, `ó` → `o`, `ä` → `a`, `ö` → `o`, `ü` → `u`, `ß` → `ss`, `ł` → `l`, `ń` → `n`, `ć` → `c`, `ś` → `s`, `ź` → `z`, `ż` → `z`, `ę` → `e`, `ą` → `a`, etc., so zero external `golang.org/x/text` dependency is required in `go.mod`!).
  - Converts to lowercase ASCII/UTF-8 and replaces punctuation `()[]{}/\_-:@.,*` with spaces.
- **`ResolveSlots(query string, isDiscovery bool) ([]*BrowserSlot, error)`**:
  - Filters to slots in `StateReady`. If zero slots are ready, returns `ErrBrowserUnavailable`.
  - Special queries `""`, `"any"`, `"all"`, `"*"`:
    - If `isDiscovery == true` (`find_tabs_by_title`, `get_active_tab`): returns all ready slots (sorted deterministically by `SlotID`).
    - If `isDiscovery == false` (action tools): if `len(readySlots) == 1`, returns that single slot; if `len(readySlots) > 1`, returns `AmbiguousProfileError(query, readySlots)`.
  - For any specific query `q`:
    - **Tier 1 (Exact Match)**: Checks if `NormalizeForMatch(q)` equals normalized `SlotID`, `InstanceID`, `ProfileAlias`, `Email` (full or local-part before `@`), `ProfileName`, `ProfileDir`, `BrowserBrand`, or `PortTag` (`"main"` / `"dev"`).
    - **Tier 2 (All-Token Substring Match)**: Splits `NormalizeForMatch(q)` into whitespace tokens `t_1 ... t_k`. Builds a composite normalized search string for each slot: `haystack = NormalizeForMatch(slot.SlotID + " " + slot.ProfileAlias + " " + slot.ProfileName + " " + slot.GaiaName + " " + slot.Email + " " + slot.ProfileDir + " " + slot.BrowserBrand + " " + slot.PortTag)`. A slot matches Tier 2 if **every** token `t_i` is a substring of `haystack` (e.g., query `"Dabbido AIR"` → tokens `["dabbido", "air"]` both match `"dabbido everything air dabbido f fukksta69 gmail com default chrome main"`).
    - **Tier 3 (Bounded Typo Fallback)**: Evaluated only if Tiers 1 and 2 return 0 slots. Splits `haystack` into words `w_1 ... w_m`. Every query token `t_i` must match at least one word `w_j` (or prefix of `w_j` of length `len(t_i)`) within Damerau-Levenshtein distance `maxEdits(len(t_i))` where `maxEdits(L) = 0` for `L < 4`, `1` for `4 <= L <= 6`, and `2` for `L >= 7`.
  - **Post-Tier Ambiguity Check**:
    - Let `matches` be the first non-empty tier's result.
    - If `len(matches) == 0`: returns `ProfileNotFoundError(query, readySlots)` listing all connected profiles so the LLM can self-correct.
    - If `len(matches) > 1` and `!isDiscovery`: returns `AmbiguousProfileError(query, matches)` with error code `AMBIGUOUS_PROFILE` and a JSON candidate table (`slot_id`, `profile_name`, `email`, `browser_brand`).

---

### 3.5 MCP Server & Tool Definitions (`internal/mcp/tools.go`, `internal/mcp/server.go`)

*(Satisfies Requirements 3.1–3.6, 4.6, 5.3–5.5)*

#### Target Parameter Normalization
Every tool in `Tools` accepts:
- `"profile"` (`type: "string"`, optional, default `"any"`): `"Target profile query (profile name substring like 'Dabbido AIR', email like 'fukksta69@gmail.com', alias, browser brand 'chrome'/'edge'/'chrome-dev', or slot_id). Diacritics and case are ignored."`
- `"browser"` (`type: "string"`, optional): Retained as a backward-compatible alias for `"profile"` without the `["main", "dev", "any"]` enum restriction. If both `"profile"` and `"browser"` are provided (and `"profile"` is not `"any"`), `"profile"` takes precedence.

#### Complete MCP Tool Table (`internal/mcp/tools.go`)

| Tool Name | Discovery / Action | Broker IPC Action / Method | Description & Behavior |
| :--- | :--- | :--- | :--- |
| `list_profiles` | Discovery | `action: "list_profiles"` | Lists all connected browser profile slots with `slot_id`, `profile_name`, `email`, `browser_brand`, `profile_dir`, `profile_alias`, `port_tag`, and `state`. |
| `get_active_tab` | Discovery (Fan-out) | `action: "send"`, `method: "Mod.getActiveTab"` | Returns active tab(s) across matching profile(s), each stamped with `profile` (`{ slot_id, profile_name, email, browser_brand }`). |
| `find_tabs_by_title` | Discovery (Fan-out) | `action: "send"`, `method: "Mod.findTabsByTitle"` | Searches tabs across all matching profile(s) by title/URL pattern, stamping each tab with its owning `profile` metadata. |
| `focus_tab` | Action (Strict) | `action: "send"`, `method: "Mod.focusTab"` | Focuses `tab_id` and its window in the target profile. |
| `eval_in_tab` | Action (Strict) | `action: "send"`, `method: "Mod.evalInTab"` | Evaluates JS expression in `tab_id` via `chrome.scripting.executeScript` (supports `world: "ISOLATED" \| "MAIN"`, default `"ISOLATED"` for CSP safety) without attaching `chrome.debugger`. |
| `dom_query` | Action (Strict) | `action: "send"`, `method: "Mod.domQuery"` | Zero-`eval`, CSP-safe DOM inspection/interaction (`query_all`, `text`, `html`, `attribute`, `click`, `value`, `wait`) in `tab_id`. |
| `open_tab` | Action (Strict) | `action: "send"`, `method: "Mod.openTab"` | Opens a new tab with `url` (`active`, `window_id`) in the target profile. |
| `navigate_tab` | Action (Strict) | `action: "send"`, `method: "Mod.navigateTab"` | Navigates `tab_id` to `url` (`wait_until: "loading" \| "complete"`, `timeout_ms`). |
| `reload_tab` | Action (Strict) | `action: "send"`, `method: "Mod.reloadTab"` | Reloads `tab_id` (`bypass_cache`). |
| `close_tab` | Action (Strict) | `action: "send"`, `method: "Mod.closeTab"` | Closes `tab_id` or `tab_ids` in the target profile. |
| `capture_active_tab_screenshot` | Action (Strict) | `action: "send"`, `method: "Mod.captureActiveTabScreenshot"` | Captures visible PNG screenshot of `tab_id` or active tab in the target profile. |
| `modcdp_eval` | Action (Strict) | `action: "send"`, `method: "Mod.evaluate"` | Evaluates raw JS in the extension service worker context (`chrome.debugger` auto-detaches after `30s` idle). |

#### Pinning `FallbackExpression` to `ResolvedSlotID` (`internal/mcp/server.go`)
- `IpcResponse` from `internal/broker/broker.go` includes `ResolvedSlotID string` (`json:"resolved_slot_id,omitempty"`).
- In `internal/mcp/server.go`, if a primary command fails with an extension-side method error (not `AMBIGUOUS_PROFILE` or `PROFILE_NOT_FOUND`) and `cmd.FallbackExpression != ""` is used, `fallbackReq.Browser` is set to `resp.ResolvedSlotID` (or `cmd.Browser` if `ResolvedSlotID` is empty), guaranteeing the fallback never jumps to a different profile.

---

### 3.6 Unified Extension Build Pipeline (`extension/src/` & `scripts/build-extensions.mjs`)

*(Satisfies Requirements 4.5, 6.1, 6.2, 6.3)*

1. **Source Tree Completion**:
   - Extract the 11 missing core TypeScript modules from `extension/base/modcdp/service_worker.js.map` (`sourcesContent`) into `extension/src/`:
     - `extension/src/translate/translate.ts`
     - `extension/src/transport/UpstreamTransport.ts`
     - `extension/src/transport/WSUpstreamTransport.ts`
     - `extension/src/transport/ChromeDebuggerUpstreamTransport.ts`
     - `extension/src/transport/NativeMessagingDownstreamTransport.ts`
     - `extension/src/transport/NATSDownstreamTransport.ts`
     - `extension/src/launcher/BrowserLauncher.ts`
     - `extension/src/launcher/NoneBrowserLauncher.ts`
     - `extension/src/router/AutoSessionRouter.ts`
     - `extension/src/injector/ExtensionInjector.ts`
     - `extension/src/client/ModCDPClient.ts`
2. **Entrypoints Compiled by `esbuild` in `scripts/build-extensions.mjs`**:
   - `extension/src/service_worker.ts` → `<outDir>/modcdp/service_worker.js`
   - `extension/src/pages/offscreen_keepalive.ts` → `<outDir>/offscreen/offscreen_keepalive.js`
   - `extension/src/pages/options.ts` → `<outDir>/options.js`
   - Build-time `define` constants passed to `esbuild.build`:
     - `MODCDP_BRIDGE_PORT`: `29292` (`main`) or `29293` (`dev`)
     - `MODCDP_BROWSER_TAG`: `"\"main\""` or `"\"dev\""`
     - `MODCDP_BUILD_HASH`: `"\"<git-short-sha>\""`
   - `manifest.json` generated with:
     - Canonical `key` (`mdedooklbnfejodmnhmkdpkaedafkehf`)
     - Permissions: `["activeTab", "tabs", "debugger", "offscreen", "scripting", "storage", "identity", "identity.email"]`

---

### 3.7 Complete MacBook (`dawgctor's den`) Filesystem Map, Install Locations & Cleanup Plan

*(Satisfies Requirements 7.1, 7.2, 7.3, 7.4, 7.5)*

#### 1. Unpacked Extension Install Locations & All 5 Browser Profile Bindings (`ext_id = mdedooklbnfejodmnhmkdpkaedafkehf`)
- **Active Unpacked Extension Install Directories (KEEP & UPDATE IN-PLACE)**:
  - `/Users/thedawgctor/.config/modcdp-mcp/extensions/main` (Reverse WS port `:29292`, `service_worker.js` `sha256 = 9e4d85c6b06a...`, `manifest.json` `sha256 = 991c3226c1ec...`)
  - `/Users/thedawgctor/.config/modcdp-mcp/extensions/dev` (Reverse WS port `:29293`, `service_worker.js` `sha256 = d13306eb03d2...`, `manifest.json` `sha256 = e909870c8cb5...`)
- **All 5 Browser Profiles with `mdedooklbnfejodmnhmkdpkaedafkehf` Installed (`location = 4` Unpacked in `Secure Preferences`)**:
  1. **Google Chrome — `Default`** (`name = "Dabbido (everything AIR)"`, `email = "fukksta69@gmail.com"`) → bound to `/Users/thedawgctor/.config/modcdp-mcp/extensions/main` (`Service Worker/Database/000020.log`).
  2. **Google Chrome — `Profile 13`** (`name = "D (TUHH/local shit)"`, `email = "da.golebiewski@tuhh.de"`) → bound to `/Users/thedawgctor/.config/modcdp-mcp/extensions/main` (`Service Worker/Database/000005.ldb`).
  3. **Google Chrome — `Profile 19`** (`name = "0x (dawgctor2.0)"`, `email = "0xdawgol@gmail.com"`) → bound to `/Users/thedawgctor/.config/modcdp-mcp/extensions/main` (`Service Worker/Database/000005.ldb`).
  4. **Google Chrome Dev — `Default`** (`name = "Daniel"`, `email = ""`) → bound to `/Users/thedawgctor/.config/modcdp-mcp/extensions/dev` (`Service Worker/Database/000003.log`).
  5. **Microsoft Edge — `Profile 1`** (`name = "Profile 2"`, `email = "dawid.golebiewski@isem-tuhh.de"`) → bound to `/Users/thedawgctor/.config/modcdp-mcp/extensions/main` (`Service Worker/Database/000005.ldb`, `000008.ldb`).

#### 2. Repository & Development Checkout Locations on This MacBook
| Path | Type & Git State | Unique / Notable Contents | Action |
| :--- | :--- | :--- | :--- |
| `/Users/thedawgctor/Desktop/dawgctor-personal-tools/modcdp-mcp` | Standalone Git repo (`branch = main`, `HEAD = 0c6dcf1`, `origin = https://github.com/le-dawg/modcdp-mcp.git`) | Contains the **only copy** of gitignored `extension/base/modcdp/service_worker.js.map` (`3,039,954` bytes with all 78 `.ts` sources in `sourcesContent`), `.kiro/specs/energy-and-profile-targeting/`, `scripts/modcdp_client.mjs` (consolidated CLI client), and `internal/mcp/{server_test.go,tools_test.go}` (rescued unit tests) | **KEEP (Canonical Repo)** — internal stale binaries/clutter (`modcdp-mcp`, `bin/modcdp-mcp`, `.agents/teamwork/`, `.claude/worktrees/`) **CLEANED** |
| `/Users/thedawgctor/Desktop/tempfuk/modcdp-mcp` | Linked Git worktree (`gitdir: /Users/thedawgctor/Desktop/tempfuk/terminal-help/.git/worktrees/modcdp-mcp`, `branch = fix/rfc6455-keepalive-resilience`, `HEAD = 0c6dcf1`) | Redundant worktree missing `service_worker.js.map` and `.kiro/` | **CLEANED / REMOVED** (`worktree remove` + `branch -D fix/rfc6455-keepalive-resilience`) |
| `/Users/thedawgctor/Desktop/tempfuk/terminal-help` | Legacy pre-extraction monorepo (`branch = screenpipe-tool-filtering`) | Contained pre-split ModCDP source/binaries alongside unrelated user backups (`Chrome Backup-Light/`, `Chromebackup-heavy/`, `LULU_BETTERBIRD_IMPLEMENTATION_PLAN.md`) | **CLEANED** — removed `origin` (`modcdp-mcp.git`), deleted all 28 pre-split ModCDP files + `node_modules/`, rescued `internal/mcp/*_test.go`, and preserved all unrelated user backups |
| `/Users/thedawgctor/Desktop/dawgctor-personal-tools/modcdp-mcp/scripts/modcdp_client.mjs` | Consolidated CLI client script (moved from `/Users/thedawgctor/Desktop/dawgctor-pai-agentspaces-v1/trader-agent/tools/modcdp_client.mjs`) | Generic JSON-RPC stdio client wrapper for `modcdp-mcp` (`list \| call <tool> '<json-args>'`); leftover `.orig` and `trader-agent/tools/` removed | **CONSOLIDATED IN CANONICAL REPO** |

#### 3. Binary, LaunchAgent, Log, Harness Config & Skill Locations
| Path | Category & Metadata | Action |
| :--- | :--- | :--- |
| `/Users/thedawgctor/.local/bin/modcdp-mcp` | Active installed binary (`9,267,794` bytes, `mtime = Oct 8 15:02`, `sha256 = 33bc9650c0b3...`) referenced by LaunchAgent and all MCP harnesses | **KEEP & OVERWRITE ON BUILD** |
| `/Users/thedawgctor/Desktop/dawgctor-personal-tools/modcdp-mcp/modcdp-mcp` | Stale repo-root binary (`9,250,386` bytes, `mtime = Oct 3 17:38`, `v0.2.1-0.20261003153654-70a9f30d2210+dirty`, `sha256 = 94a979f17efe...`) | **CLEANED / DELETED** |
| `/Users/thedawgctor/Desktop/dawgctor-personal-tools/modcdp-mcp/bin/modcdp-mcp` | Duplicate stale binary (`9,250,386` bytes, `mtime = Oct 3 17:37`, `sha256 = 94a979f17efe...`) | **CLEANED / DELETED** (including `bin/`) |
| `/Users/thedawgctor/Desktop/tempfuk/terminal-help/bin/modcdp-mcp` | Obsolete pre-split binary (`6,344,018` bytes, `mtime = Sep 27 00:46`, `github.com/modcdp/modcdp-harness`, `sha256 = 977231f86442...`) | **CLEANED / DELETED** |
| `/Users/thedawgctor/Library/LaunchAgents/com.dawgctor.modcdp-broker.plist` | LaunchAgent daemon definition running `/Users/thedawgctor/.local/bin/modcdp-mcp broker` | **KEEP & RESTART ON DEPLOY** |
| `/tmp/modcdp-broker.sock` | Active Unix domain socket for MCP-to-broker IPC | **KEEP (Managed by Broker)** |
| `/tmp/modcdp-broker.log` & `/tmp/modcdp-broker.err` | Broker stdout/stderr logs (`modcdp-broker.log` is bloated to **`22,700,242` bytes / `22.7 MB`** from the 1–2s reconnect eviction loop) | **TRUNCATE ON DEPLOY** (`: > /tmp/modcdp-broker.log`) |
| `/Users/thedawgctor/Library/Application Support/CrashReporter/modcdp-mcp_DA3D75EB-C9C7-5495-AB31-F3BC29E62E2F.plist` | Stale macOS CrashReporter metadata (`655` bytes, `Oct 2`) | **CLEANED / DELETED** |
| `/Users/thedawgctor/.gemini/antigravity-cli/mcp_config.json`, `/Users/thedawgctor/.claude.json`, `/Users/thedawgctor/.codex/config.toml` | Active MCP harness configs pointing `mcpServers.modcdp.command` to `/Users/thedawgctor/.local/bin/modcdp-mcp` | **KEEP** |
| `/Users/thedawgctor/.gemini/antigravity-cli/mcp/modcdp/modcdp_eval.json` | Cached Antigravity CLI tool schema for `modcdp` (`753` bytes, `Oct 8`) | **CLEAN UP / CLEAR CACHE DIR** so Antigravity re-indexes all 12 tools |
| `/Users/thedawgctor/Desktop/dawgctor-personal-tools/modcdp-mcp/.agents/skills/modcdp-browser/SKILL.md`, `/Users/thedawgctor/.gemini/config/skills/modcdp-browser/SKILL.md`, `/Users/thedawgctor/.agents/skills/modcdp-browser/SKILL.md` | Canonical repo skill and global skill copies (plus 6 symlinks under `~/.t3/userdata/providers/antigravity/*/config/skills/modcdp-browser/SKILL.md` → `~/.gemini/config/skills/modcdp-browser/SKILL.md`) | **KEEP & SYNCHRONIZE** with all 12 tools and `profile` targeting docs |

---

## 4. File Structure Plan

| File Path | Action | Single Responsibility |
| :--- | :--- | :--- |
| `cmd/modcdp-mcp/main.go` | Modify | Parse `--socket-path`, `--main-port`, `--dev-port` flags in `runBrokerOnly()`. |
| `internal/broker/broker.go` | Modify | Multi-slot registry (`slotsByInstance`), `25s`/`75s` heartbeat, per-slot `session_nonce` superseding, discovery fan-out, and `list_profiles` IPC action. |
| `internal/broker/local_state_darwin.go` | Create | Scan macOS `Google/Chrome`, `Google/Chrome Dev`, and `Microsoft Edge` `Local State` + `Local Extension Settings` to correlate `instance_id` → profile metadata. |
| `internal/broker/profile_resolver.go` | Create | Unicode NFD diacritic stripping, tokenization, 3-tier profile matching (exact, all-token substring, bounded Damerau-Levenshtein), and `AMBIGUOUS_PROFILE` error formatting. |
| `internal/broker/broker_test.go` | Modify | Unit & integration tests for multi-slot non-eviction, nonce superseding, NFD diacritic 3-tier matching, `Local State` correlation, discovery fan-out, and `AMBIGUOUS_PROFILE`. |
| `internal/mcp/tools.go` | Modify | Define all 12 MCP tools (`list_profiles`, 5 static tools, 5 new tab/DOM tools, `modcdp_eval`), flexible `profile`/`browser` targeting, and native `Mod.*` command builders. |
| `internal/mcp/server.go` | Modify | Support `list_profiles` IPC call, pass `profile` target to broker, and pin `FallbackExpression` to `ResolvedSlotID`. |
| `internal/mcp/tools_test.go` & `internal/mcp/server_test.go` | Modify | Expand rescued unit tests for `BuildCommandForTool` and `RunMcpServer` across all 12 tools, parameter validation, and profile/browser precedence. |
| `extension/src/{translate,transport,launcher,router,injector,client}/*` | Create (Restore) | Restore the 11 core TypeScript modules from `extension/base/modcdp/service_worker.js.map` (`sourcesContent`) and add `30s` idle `chrome.debugger.detach()` to `ChromeDebuggerUpstreamTransport.ts`. |
| `extension/src/identity/profile_identity.ts` | Create | Resolve persistent `instance_id` (`chrome.storage.local`), `profile_alias`, `chrome.identity` email/GAIA ID, and `browser_brand`. |
| `extension/src/transport/ReverseWSDownstreamTransport.ts` | Modify | Send enriched `modcdp.reverse.hello`, remove `5s` ping loop, implement jittered exponential reconnect backoff (`1s`→`30s`), and push alias updates on storage change. |
| `extension/src/server/ModCDPServer.ts` | Modify | Register native debugger-free `Mod.*` handlers for all 10 static/extended tools and reset/trigger idle debugger detachment on `Mod.evaluate`. |
| `extension/src/service_worker.ts` | Modify | Wire `ModCDPServer` with `ChromeDebuggerUpstreamTransport`, `ReverseWSDownstreamTransport`, and `"ModCDPOffscreenKeepAlive"` port handling. |
| `extension/src/pages/offscreen_keepalive.ts` | Modify | Coalesce keepalive interval to `25,000ms` and reconnect delay to `1,000ms`. |
| `extension/src/pages/options.ts` & `extension/base/options.html` | Create / Modify | Fix `"modcdp.config.status"` polling and add editable `profile_alias` input persisted to `chrome.storage.local`. |
| `scripts/build-extensions.mjs` | Modify | Replace regex patching of `extension/base/modcdp/service_worker.js` with clean `esbuild` compilation of `extension/src/` for `main` and `dev`. |
| `tests/*.test.mjs` | Modify | Update and expand E2E/integration tests for multi-profile concurrency, native `Mod.*` methods, `25s` keepalive, and profile targeting. |
| `.agents/skills/modcdp-browser/SKILL.md` (+ `~/.gemini/config/skills/modcdp-browser/SKILL.md`, `~/.agents/skills/modcdp-browser/SKILL.md`) | Modify & Sync | Document all 12 MCP tools, `profile` targeting (diacritic-insensitive substring, email, alias, brand), and zero-debugger energy behavior across repo and global skill paths. |
| `/Users/thedawgctor/.local/bin/modcdp-mcp` & `/Users/thedawgctor/.config/modcdp-mcp/extensions/{main,dev}` | Deploy / Overwrite | Install updated Go binary and compiled MV3 unpacked extensions in-place; remove stale worktree/binaries and truncate `/tmp/modcdp-broker.log`. |

---

## 5. Testing Strategy

1. **Go Broker & Profile Resolver Unit Tests (`go test ./internal/... -v`)**:
   - **Multi-profile coexistence (Req 1.1–1.4)**: Connect 3 mock extension clients (`instance_id`: `uuid-chrome-air`, `uuid-chrome-0x`, `uuid-edge-1`) simultaneously to `:29292`. Verify all 3 remain in `READY` state with zero `"superseded"` evictions, and disconnecting `uuid-edge-1` only fails in-flight requests on `uuid-edge-1`.
   - **`Local State` + `Local Extension Settings` correlation (Req 4.2–4.4)**: Create a temp directory mimicking `Google/Chrome/Local State` (`Default` → `"Dabbido (everything AIR)"`, `Profile 19` → `"0x (dawgctor2.0)"`, `Profile 14` → `"PHD/Career Profile"`) and `<ProfileDir>/Local Extension Settings/mdedooklbnfejodmnhmkdpkaedafkehf/000003.log` containing `instance_id` bytes. Verify automatic enrichment of `ProfileName`, `GaiaName`, `Email`, and `ProfileDir`.
   - **Diacritic-insensitive 3-tier matching (Req 5.1–5.2)**: Verify `"Dabbido AIR"` matches `"Dabbidō (everything AIR)"` (Tier 2), `"fukksta69@gmail.com"` matches `Default` (Tier 1), `"Dabido AIR"` (1 typo) matches via Tier 3 when Tiers 1–2 are empty, and `"dawid@ai-raadgivning.dk"` (shared across `Profile 2` and `Profile 15`) returns both slots.
   - **Discovery fan-out vs. strict action `AMBIGUOUS_PROFILE` (Req 5.3–5.4)**: With 2 profiles connected, verify `find_tabs_by_title` (`profile="any"`) fans out to both and tags each returned tab with its profile metadata, while `eval_in_tab` or `open_tab` (`profile="any"`) returns `AMBIGUOUS_PROFILE` listing both candidate profiles.
2. **MCP Tool Builder & Fallback Pinning Tests (`go test ./internal/mcp/... -v`)**:
   - Verify all 12 tools in `Tools` build native `Mod.*` commands (Req 2.3, 3.1–3.6) and `FallbackExpression` retries use `ResolvedSlotID` (Req 5.5).
3. **Extension Build & Node Integration Suite (`npm test`)**:
   - Verify `npm run build:extensions` compiles from `extension/src/` via `esbuild`, emits `25000` keepalive interval, includes `"storage"`, `"identity"`, `"identity.email"` permissions, contains zero `nats.ws` references, and passes all E2E mock browser tests (Req 2.1–2.5, 6.1–6.4).
