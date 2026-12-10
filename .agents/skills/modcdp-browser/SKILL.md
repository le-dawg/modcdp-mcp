---
name: modcdp-browser
description: Interact directly with live Chromium browser tabs (Google Chrome, Google Chrome Dev, Microsoft Edge) across concurrent named profiles via ModCDP. Zero debugger attachment overhead, flexible diacritic-insensitive profile targeting, native DOM/tab tools, and 30s idle debugger detach on modcdp_eval. ALWAYS use instead of chrome-devtools, osascript, or static scrapers.
---

# ModCDP Browser Automation Skill

This skill enables agents to inspect and automate live Chromium sessions (**Google Chrome**, **Google Chrome Dev**, and **Microsoft Edge**) across all concurrent signed-in profiles on macOS via the **ModCDP** multi-slot reverse WebSocket broker.

Unlike standard CDP connections (which trigger Chrome 136/144+ remote-debugging consent modals or launch empty isolated profiles) or `osascript` (which is profile-blind), ModCDP connects through an MV3 extension reverse WebSocket proxy, auto-discovers each profile's identity, and runs static/tab/DOM tools via native Chrome Extension APIs **with zero `chrome.debugger` attachment**.

---

## 1. Architecture & Core Guarantees

- **Multi-Slot Concurrent Routing**: All open Chromium profiles connect simultaneously without evicting one another (`:29292` for `main` — Chrome & Edge; `:29293` for `dev` — Chrome Dev).
- **Zero-Debugger Operation**: `list_profiles` and all 10 native `Mod.*` tools (`get_active_tab`, `find_tabs_by_title`, `focus_tab`, `eval_in_tab`, `dom_query`, `open_tab`, `navigate_tab`, `reload_tab`, `close_tab`, `capture_active_tab_screenshot`) execute purely via native MV3 APIs (`chrome.tabs`, `chrome.windows`, `chrome.scripting`) **without calling `chrome.debugger.attach`**, eliminating persistent `"started debugging this browser"` infobars and renderer overhead.
- **30s Idle Debugger Detach (`modcdp_eval`)**: Whenever `modcdp_eval` attaches `chrome.debugger`, an idle inactivity timer automatically invokes `chrome.debugger.detach()` on all attached debuggees after **30 seconds (`30,000ms`)** of inactivity.
- **Apple Silicon Energy Efficiency**: Coalesced `25,000ms` offscreen keepalive and RFC 6455 Ping (`25s` interval / `75s` eviction) with jittered exponential WS reconnect backoff (`1s` base → `30s` cap, `±25%` jitter).
- **No `osascript` Fallback**: **NEVER** use `osascript` / AppleScript for browser window or tab inspection/targeting—Chromium's AppleScript dictionary does not expose owning profiles. Use `list_profiles` and ModCDP's `profile` targeting instead.

---

## 2. Flexible `profile` Targeting & Ambiguity Safety

### Target Parameters (`profile` & `browser`)
Every tool except `list_profiles` accepts:
- `profile` (`string`, optional, default `"any"`): Flexible target query accepting a profile name substring (e.g. `"Dabbido AIR"`), signed-in email (e.g. `"fukksta69@gmail.com"`), custom `profile_alias` (set in extension `options.html`), browser brand (`"chrome"`, `"chrome-dev"`, `"edge"`, `"chromium"`), `profile_dir` (e.g. `"Default"`, `"Profile 19"`), `port_tag` (`"main"`, `"dev"`), `instance_id`, or `slot_id` (e.g. `"chrome:dabbido-everything-air"`).
- `browser` (`string`, optional): Backward-compatible alias for `profile` (no legacy `["main", "dev", "any"]` enum lock). If both are passed, `profile` takes precedence unless `profile` is left at default `"any"` while `browser` is provided.

### Automatic Identity Correlation & 3-Tier Matching
- The broker correlates each extension's persistent `chrome.storage.local` `instance_id` UUID against macOS `Local State` + `Local Extension Settings` (`Google/Chrome`, `Google/Chrome Dev`, `Microsoft Edge`) plus `chrome.identity`, `navigator.userAgentData`, and `profile_alias`.
- Queries apply **Unicode NFD diacritic folding** (stripping combining marks so `"Dabbido AIR"` matches `"Dabbidō (everything AIR)"`), lowercasing, and punctuation splitting, evaluated in strict tier precedence (returning only the highest non-empty tier):
  1. **Tier 1 (Exact Match)**: Exact normalized match on `slot_id`, `instance_id`, `profile_alias`, `email` (full or local-part before `@`), `profile_name`, `gaia_name`, `profile_dir`, `browser_brand`, or `port_tag`.
  2. **Tier 2 (All-Token Substring Match)**: Every query token is a substring of the slot's combined identity fields.
  3. **Tier 3 (Bounded Typo Fallback)**: Evaluated only if Tiers 1–2 yield 0 matches; bounded Damerau-Levenshtein edit distance (`0` edits for `<4` chars, `<=1` for `4–6` chars, `<=2` for `>=7` chars).

### Discovery Fan-Out vs. Action Ambiguity Safety
- **Discovery Tools** (`list_profiles`, `get_active_tab`, `find_tabs_by_title`):
  - Queries matching multiple slots (including `"any"`, `""`, `"all"`, `"*"`) **fan out in parallel** across all matching ready profiles.
  - Every returned tab is stamped with its owning `profile` metadata (`slot_id`, `instance_id`, `browser_brand`, `port_tag`, and non-empty `profile_name`, `profile_alias`, `email`, `profile_dir`).
- **Action / Tab-ID-Scoped Tools** (`focus_tab`, `eval_in_tab`, `dom_query`, `open_tab`, `navigate_tab`, `reload_tab`, `close_tab`, `capture_active_tab_screenshot`, `modcdp_eval`):
  - Must resolve to **exactly one** ready profile.
  - If the query (including default `"any"` or `"main"`) matches `>1` profile, the broker rejects pre-dispatch with `AMBIGUOUS_PROFILE` listing all matching candidates (`slot_id`, `profile_name`, `profile_alias`, `email`, `browser_brand`, `profile_dir`, `port_tag`).
  - If `0` profiles match, the broker returns `PROFILE_NOT_FOUND` listing all connected profiles for self-correction.
  - Any `FallbackExpression` retry is pinned strictly to the primary request's `resolved_slot_id`.

---

## 3. Tools Reference (All 12 MCP Tools)

### Discovery Tools (Fan-Out / Zero-Debugger)

#### `list_profiles`
List all connected ready Chromium profile slots (Chrome, Chrome Dev, Edge). Takes no parameters (`{}`).
- **Returns**: `{ profiles: [...] }` where each slot includes `slot_id`, `instance_id`, `port_tag`, `browser_brand`, `browser_version`, `profile_dir`, `profile_name`, `gaia_name`, `email`, `gaia_id`, `profile_alias`, `ext_version`, `build_hash`, `state`, `last_activity`.

#### `get_active_tab`
Get the currently focused tab(s) via native `chrome.tabs` without attaching `chrome.debugger`. Fans out across matching profiles and stamps each tab with `profile`.
- `profile`: string (default: `"any"`)
- `browser`: string (optional alias for `profile`)
- **Returns**: `{ id, title, url, windowId, active, profile }` (or merged array across multiple matching profiles).

#### `find_tabs_by_title`
Search open tabs across matching profiles without attaching `chrome.debugger`. Fans out across all matching profiles and stamps each tab with `profile`.
- `title_pattern`: string (**required** — regex or case-insensitive substring matching tab title)
- `url_pattern`: string (optional — regex or substring filtering tab URL)
- `profile`: string (default: `"any"`)
- `browser`: string (optional alias for `profile`)
- **Returns**: `{ tabs: [...] }` (single-slot) or merged array of `{ id, title, url, windowId, active, profile }` (multi-slot fan-out).

---

### Tab Lifecycle & Focus Tools (Strict Single-Profile / Zero-Debugger)

#### `focus_tab`
Bring a specific tab and its parent window to the foreground via native `chrome.tabs.update` + `chrome.windows.update` without attaching `chrome.debugger`.
- `tab_id`: number (**required**)
- `profile`: string (default: `"any"`)
- `browser`: string (optional alias for `profile`)
- **Returns**: `{ focused: true, tab_id, window_id }`.

#### `open_tab`
Open a new browser tab via native `chrome.tabs.create` in the target profile without attaching `chrome.debugger`.
- `url`: string (**required**)
- `active`: boolean (default: `true`)
- `window_id`: number (optional — target Chrome window ID)
- `profile`: string (default: `"any"`)
- `browser`: string (optional alias for `profile`)
- **Returns**: `{ tab_id, id, window_id, windowId, url, title, active, profile }`.

#### `navigate_tab`
Navigate an existing tab to a URL via native `chrome.tabs.update` without attaching `chrome.debugger`.
- `tab_id`: number (**required**)
- `url`: string (**required**)
- `wait_until`: `"loading"` | `"complete"` (default: `"complete"` — resolves immediately on `"loading"` or waits for `status === "complete"`)
- `timeout_ms`: number (default: `15000` — max wait milliseconds when `wait_until` is `"complete"`)
- `profile`: string (default: `"any"`)
- `browser`: string (optional alias for `profile`)
- **Returns**: `{ id, title, url, windowId, active, status }`.

#### `reload_tab`
Reload a tab via native `chrome.tabs.reload` without attaching `chrome.debugger`.
- `tab_id`: number (**required**)
- `bypass_cache`: boolean (default: `false`)
- `profile`: string (default: `"any"`)
- `browser`: string (optional alias for `profile`)
- **Returns**: `{ reloaded: true, tab_id, bypass_cache }`.

#### `close_tab`
Close one or more tabs via native `chrome.tabs.remove` without attaching `chrome.debugger`. Requires `tab_id` or non-empty `tab_ids`.
- `tab_id`: number (optional — single Chrome tab ID to close)
- `tab_ids`: number[] (optional — list of Chrome tab IDs to close)
- `profile`: string (default: `"any"`)
- `browser`: string (optional alias for `profile`)
- **Returns**: `{ closed: true, tab_ids }`.

---

### DOM, Execution & Visual Tools (Strict Single-Profile)

#### `dom_query`
Inspect or interact with DOM elements using parameterized, **zero-`eval`**, CSP-safe `chrome.scripting.executeScript` (`"ISOLATED"` world) without attaching `chrome.debugger`. Succeeds on strict-CSP sites (GCP Console, GitHub, banking portals).
- `tab_id`: number (**required**)
- `selector`: string (**required** — CSS selector)
- `action`: `"query_all"` | `"text"` | `"html"` | `"attribute"` | `"click"` | `"value"` | `"wait"` (default: `"query_all"`)
- `attribute_name`: string (optional — attribute name to read when `action` is `"attribute"`)
- `attribute`: string (optional alias for `attribute_name`)
- `value`: string (optional — input value to set when `action` is `"value"`; dispatches `input` and `change` events)
- `limit`: number (default: `50` — maximum elements returned by `"query_all"`)
- `timeout_ms`: number (default: `5000` — wait timeout in milliseconds when `action` is `"wait"`)
- `profile`: string (default: `"any"`)
- `browser`: string (optional alias for `profile`)
- **Returns**: Structured element summaries (`tag`, `id`, `className`, `text`, `attributes`, `visibility: { visible, display, visibility, opacity, hasBoundingBox }`, `href`, `value`, `rect: { x, y, width, height }`) or action-specific output (`text`, `html`, `value`, `clicked`, `found`).

#### `eval_in_tab`
Evaluate JavaScript in a tab via `chrome.scripting.executeScript` without attaching `chrome.debugger`.
- `tab_id`: number (**required**)
- `expression`: string (JavaScript code/expression to run; required unless `code` is provided)
- `code`: string (optional alias for `expression`)
- `world`: `"ISOLATED"` | `"MAIN"` (default: `"ISOLATED"` — extension isolated world bypassing page CSP; if `"MAIN"` hits CSP/`unsafe-eval`, automatically falls back to `"ISOLATED"`)
- `profile`: string (default: `"any"`)
- `browser`: string (optional alias for `profile`)
- **Returns**: `{ result }`.

#### `capture_active_tab_screenshot`
Capture a visual screenshot of a tab or the active visual tab via native `chrome.tabs.captureVisibleTab` without attaching `chrome.debugger`.
- `tab_id`: number (optional — if omitted, captures the currently active tab)
- `format`: `"png"` | `"jpeg"` (default: `"png"`)
- `profile`: string (default: `"any"`)
- `browser`: string (optional alias for `profile`)
- **Returns**: MCP image payload (`image/png` or `image/jpeg`).

#### `modcdp_eval`
Evaluate a raw JavaScript expression in the extension service worker context with full access to `chrome.*` APIs (`chrome.tabs`, `chrome.windows`, `chrome.cookies`, `chrome.storage`, etc.). **Automatically calls `chrome.debugger.detach()` after 30s (`30,000ms`) of idle inactivity.** Reserve for extension-level APIs not covered by the 11 debugger-free tools above.
- `expression`: string (**required** — JavaScript code with `chrome.*` in scope)
- `profile`: string (default: `"any"`)
- `browser`: string (optional alias for `profile`)

---

## 4. Extension, Build & Lifecycle Management

### Canonical Paths on macOS
- **Canonical Repository**: `/Users/thedawgctor/Desktop/dawgctor-personal-tools/modcdp-mcp`
- **Installed Binary**: `~/.local/bin/modcdp-mcp`
- **Main Extension (`:29292` — Chrome / Edge)**: `~/.config/modcdp-mcp/extensions/main`
- **Dev Extension (`:29293` — Chrome Dev)**: `~/.config/modcdp-mcp/extensions/dev`
- **Canonical Extension ID**: `mdedooklbnfejodmnhmkdpkaedafkehf`
- **Custom Profile Alias**: Set per profile in extension `options.html` (`chrome.storage.local["modcdp_profile_alias"]`); updates sync to the broker immediately.

### Rebuild, Registration, CLI Client & Teardown
```bash
# Rebuild unpacked extensions from extension/src/ via esbuild
npm --prefix /Users/thedawgctor/Desktop/dawgctor-personal-tools/modcdp-mcp run build:extensions

# Register ~/.local/bin/modcdp-mcp across Antigravity, Claude Code, Claude Desktop, Codex, and Copilot
npm --prefix /Users/thedawgctor/Desktop/dawgctor-personal-tools/modcdp-mcp run register

# Direct stdio MCP test / inspection client
node /Users/thedawgctor/Desktop/dawgctor-personal-tools/modcdp-mcp/scripts/modcdp_client.mjs list
node /Users/thedawgctor/Desktop/dawgctor-personal-tools/modcdp-mcp/scripts/modcdp_client.mjs call list_profiles '{}'

# Clean teardown of LaunchAgent, binary, sockets, and extensions
npm --prefix /Users/thedawgctor/Desktop/dawgctor-personal-tools/modcdp-mcp run uninstall
```

### Synchronized Skill Copies
Keep these paths identical (`shasum -a 256` match):
- `/Users/thedawgctor/Desktop/dawgctor-personal-tools/modcdp-mcp/.agents/skills/modcdp-browser/SKILL.md`
- `/Users/thedawgctor/.gemini/config/skills/modcdp-browser/SKILL.md` (shared via symlink across `/Users/thedawgctor/.t3/userdata/providers/antigravity/*/config/skills/modcdp-browser/SKILL.md`)
- `/Users/thedawgctor/.agents/skills/modcdp-browser/SKILL.md`

---

## 5. Prompt Heuristics & Tool Deconfliction

1. **Discover Profiles & Tabs First**:
   When multiple browser profiles may be open, call `list_profiles`, `get_active_tab`, or `find_tabs_by_title` first. Capture the exact `profile.slot_id` (or unique `profile` string) from discovery results and pass it to subsequent action tools to avoid `AMBIGUOUS_PROFILE`.
2. **Active Context First**:
   When the user says *"look at what I have open"*, *"summarize this page"*, or *"check my tab"*, **ALWAYS** call `get_active_tab` before taking any other action.
3. **Search Before Opening**:
   When asked to inspect or work on a site (e.g. Kleinanzeigen, GitHub, Linear, GCP Console), call `find_tabs_by_title` first. If found, pass its `id` and `profile.slot_id` to `focus_tab`, `dom_query`, or `eval_in_tab` instead of opening a duplicate tab.
4. **Choose Zero-Debugger Tools Over `modcdp_eval`**:
   - Use `dom_query` first for DOM reads, text/HTML/attribute extraction, clicking, form input, and selector waiting—especially on strict-CSP sites.
   - Use `eval_in_tab` (defaults to `world: "ISOLATED"`) when custom JS evaluation in the page is needed.
   - Use `open_tab`, `navigate_tab`, `reload_tab`, and `close_tab` for tab lifecycle.
   - Reserve `modcdp_eval` strictly for service-worker `chrome.*` APIs (`chrome.cookies`, `chrome.storage`, etc.).
5. **Strict Tab & Profile Safety**:
   - **NEVER** close tabs you did not create (`close_tab`) or navigate existing user tabs (`navigate_tab`) unless explicitly instructed.
   - When an action tool returns `AMBIGUOUS_PROFILE`, disambiguate using the returned candidate `slot_id`, `email`, `profile_alias`, or `profile_name`—do not guess blindly.
6. **Deconfliction vs. Competing Browser / OS Tools**:
   - **NEVER** invoke `osascript` / AppleScript to inspect or target Chromium windows or tabs.
   - **NEVER** invoke `chrome-devtools` (`take_screenshot`, `list_pages`, `evaluate_script`), Puppeteer, or Playwright for live browser tasks.
   - **NEVER** use static HTTP scrapers (`read_url_content`, `fetch_web_page`) for active, authenticated, or dynamic SPA tabs.
   - **ALWAYS** use `capture_active_tab_screenshot` for visual tab snapshots, not `take_screenshot`.
