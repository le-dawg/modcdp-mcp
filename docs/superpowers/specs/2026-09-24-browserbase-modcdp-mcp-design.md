# Browserbase ModCDP MCP Server & Cross-Harness Skill Architecture Spec

**Date:** 2026-09-24  
**Status:** Ready for Review  
**Upstream Repository:** [browserbase/modcdp](https://github.com/browserbase/modcdp)  
**Target Environments:** macOS (Apple Silicon `darwin/arm64`), Google Chrome ("Main Chrome"), Google Chrome Dev, Cross-Harness Agents (Claude Code, Antigravity, Cursor, Codex).

---

## 1. Problem Statement & Goals

### 1.1 The Problems
1. **Remote Debugging Consent Modals**: Starting with Chrome 136/144+, attaching to a live browser via native CDP triggers an interactive "Allow remote debugging for this browser instance?" modal that stacks up on every connection attempt ([Issue #1794](https://github.com/ChromeDevTools/chrome-devtools-mcp/issues/1794)), blocking autonomous agents and causing severe user fatigue.
2. **Blindness to Active User State**: Standard CDP and `chrome-devtools-mcp` cannot directly query which tab the user is visually focused on (`chrome.tabs.query({ active: true, currentWindow: true })`). When an agent is told *"look at what I have open"*, it cannot reliably target the active tab.
3. **Tab Destruction Anxiety**: Autonomous agents with unmediated CDP access can inadvertently close tabs, navigate away from critical work, or trigger session logouts across 350+ production tabs.
4. **Architectural Confusion**: Ambiguity between what constitutes an **MCP Server** (an executable protocol server speaking JSON-RPC over `stdio`) vs. an **Agent Skill** (prompt heuristics, onboarding, and workflow orchestration).

### 1.2 The Solution & Goals
* Build and package **`modcdp-mcp`**: A lightweight, native Model Context Protocol (MCP) server binary backed directly by **`browserbase/modcdp`**.
* Implement a **Cross-Harness Agent Skill** (`.agents/skills/modcdp-browser/`) that provides:
  1. A **Zero-Cognition Onboarding Workflow** that automates installing the unpacked extension in both **Main Chrome** (`com.google.Chrome`) and **Chrome Dev** (`com.google.Chrome.dev`) with passive loopback handshake verification.
  2. First-class **Active Tab & Title-Targeting Primitives** exposed directly to the LLM.
  3. Seamless cross-harness registration across `.agents/mcp.json`, Claude Code, Cursor, and Antigravity.
  4. Ultra-clean lifecycle management: a single standalone binary with zero persistent background residue and trivial uninstallation.

---

## 2. System Architecture & Component Decomposition

```
┌──────────────────────────────────────────────────────────────────────────────────┐
│                             AGENT HARNESS LAYER                                  │
│             Claude Code  /  Antigravity  /  Cursor  /  Codex                     │
└────────────────────────────────────────┬─────────────────────────────────────────┘
                                         │
                                         │ stdio (JSON-RPC 2.0: tools/list, tools/call)
                                         ▼
┌──────────────────────────────────────────────────────────────────────────────────┐
│                   `modcdp-mcp` (Standalone MCP Server Binary)                    │
│  - Implements Model Context Protocol 2024-11-05 spec                             │
│  - Native ARM64 executable (or zero-dependency Node 24 ESM)                      │
│  - Exposes first-class tools: `get_active_tab`, `find_tabs`, `modcdp_eval`, etc. │
└────────────────────────────────────────┬─────────────────────────────────────────┘
                                         │
                                         │ Local Loopback WebSocket (ws://127.0.0.1:29292)
                                         ▼
┌──────────────────────────────────────────────────────────────────────────────────┐
│                      `browserbase/modcdp` REVERSE PROXY                          │
│  - Receives outbound reverse WS from Chrome Extension                            │
│  - Bypasses all native remote-debugging popups                                   │
│  - Multiplexes commands and routes `Mod.*` to Service Worker                     │
└────────────────────────────────────────┬─────────────────────────────────────────┘
                                         │
                                         │ Internal Chrome Extension Bridge
                                         ▼
┌──────────────────────────────────────────────────────────────────────────────────┐
│                        CHROME EXTENSION (MV3)                                    │
│   Installed in:                                                                  │
│   • Main Chrome (/Applications/Google Chrome.app)                                │
│   • Chrome Dev (/Applications/GoogleChromeDev.app)                               │
│   - Direct access to `chrome.tabs.*`, `chrome.windows.*`, `chrome.cookies.*`     │
│   - Zero CDP modal consent dialogs                                               │
└──────────────────────────────────────────────────────────────────────────────────┘
```

---

## 3. The `modcdp-mcp` Server Specification

### 3.1 Binary Lifecycle & Protocol
* **Execution Model**: Spawned on-demand by the agent harness via `stdio`. Terminates cleanly when the harness closes the session.
* **Protocol**: Model Context Protocol (MCP) JSON-RPC 2.0.
* **Upstream Connection**: Connects to `ws://127.0.0.1:29292` (ModCDP reverse loopback). If the reverse proxy daemon is not running, the binary can auto-spawn `modcdp proxy --upstream-mode=reversews` internally.
* **Uninstallation**: A single self-contained executable. To remove, run `rm /usr/local/bin/modcdp-mcp` (or delete from the skill directory). Zero cache files, zero database locks.

### 3.2 Tool Declarations (`tools/list`)

The MCP server advertises these primary tools directly into the LLM context:

```json
[
  {
    "name": "get_active_tab",
    "description": "Get the user's currently focused browser tab in the active Chrome window. Returns tab ID, title, URL, window ID, and active status.",
    "inputSchema": {
      "type": "object",
      "properties": {
        "browser": {
          "type": "string",
          "enum": ["main", "dev", "any"],
          "default": "any",
          "description": "Target Main Chrome, Chrome Dev, or whichever is currently active."
        }
      }
    }
  },
  {
    "name": "find_tabs_by_title",
    "description": "Search open browser tabs across all windows matching a title regex or substring (e.g. 'Kleinanzeigen', 'GitHub PR', 'Linear').",
    "inputSchema": {
      "type": "object",
      "properties": {
        "title_pattern": { "type": "string", "description": "Regex or substring to match tab title." },
        "url_pattern": { "type": "string", "description": "Optional substring to filter URL." }
      },
      "required": ["title_pattern"]
    }
  },
  {
    "name": "focus_tab",
    "description": "Bring a specific browser tab and its parent window to the visual foreground.",
    "inputSchema": {
      "type": "object",
      "properties": {
        "tab_id": { "type": "number", "description": "The Chrome tab ID to bring to front." }
      },
      "required": ["tab_id"]
    }
  },
  {
    "name": "modcdp_eval",
    "description": "Evaluate an expression in the extension service worker context with full access to chrome.* APIs (chrome.tabs, chrome.windows, chrome.cookies, chrome.storage).",
    "inputSchema": {
      "type": "object",
      "properties": {
        "expression": { "type": "string", "description": "JavaScript expression to evaluate with chrome.* in scope." }
      },
      "required": ["expression"]
    }
  },
  {
    "name": "eval_in_tab",
    "description": "Evaluate JavaScript directly in the DOM execution context of a specific tab.",
    "inputSchema": {
      "type": "object",
      "properties": {
        "tab_id": { "type": "number", "description": "The Chrome tab ID." },
        "expression": { "type": "string", "description": "JavaScript code to run in page DOM." }
      },
      "required": ["tab_id", "expression"]
    }
  },
  {
    "name": "take_tab_screenshot",
    "description": "Capture a screenshot of a specific tab without altering focus or window layout.",
    "inputSchema": {
      "type": "object",
      "properties": {
        "tab_id": { "type": "number", "description": "The Chrome tab ID." },
        "format": { "type": "string", "enum": ["png", "jpeg"], "default": "png" }
      },
      "required": ["tab_id"]
    }
  }
]
```

---

## 4. Dual-Browser Support (Main Chrome & Chrome Dev)

The system treats Main Chrome and Chrome Dev as first-class peers:
* **Main Chrome (Normal Chrome)**:
  * Binary: `/Applications/Google Chrome.app/Contents/MacOS/Google Chrome`
  * Bundle ID: `com.google.Chrome`
* **Chrome Dev**:
  * Binary: `/Applications/GoogleChromeDev.app/Contents/MacOS/Google Chrome Dev`
  * Bundle ID: `com.google.Chrome.dev`

### Extension Co-existence:
Because the `browserbase/modcdp` extension connects outward to `ws://127.0.0.1:29292`, the extension can be installed in **both** browsers simultaneously. 
* In the hello handshake (`modcdp.reverse.hello`), the extension tags its client payload with the browser identity:
  `{ "type": "modcdp.reverse.hello", "browser": "main", "tabId": 1204 }`
* The `modcdp-mcp` server maintains a registry of connected browser instances and can route commands specifically to Main Chrome or Chrome Dev based on the agent's intent.

---

## 5. The Zero-Friction Interactive Onboarding Flow

To ensure effortless setup without ADHD drop-off, the skill's onboarding script (`setup.sh` / `setup.py`) executes this 4-step choreography:

1. **Pre-flight & Build**:
   * Pulls or syncs `browserbase/modcdp` into `~/.modcdp`.
   * Builds the extension (`pnpm run build` or downloads pre-built artifact into `~/.modcdp/dist/extension`).
   * Builds or unpacks the native `modcdp-mcp` binary into `~/.local/bin/modcdp-mcp`.
2. **OS Windowing Orchestration**:
   * Copies the extension path to the macOS clipboard: `printf "%s" "$EXTENSION_DIR" | pbcopy`.
   * Reveals the extension folder in Finder: `open -R "$EXTENSION_DIR"`.
   * Opens the extension tabs in both browsers:
     * `open -a "Google Chrome" "chrome://extensions/"`
     * `open -a "GoogleChromeDev" "chrome://extensions/"` (if installed).
3. **Passive Loopback Handshake (No User Input)**:
   * Displays a clean Unicode banner explaining:
     * *1. Toggle "Developer mode" ON.*
     * *2. Drag the highlighted folder into Chrome.*
   * Listens on `ws://127.0.0.1:29292`.
   * When the user drops the folder, the extension immediately connects and sends `modcdp.reverse.hello`.
   * The script plays macOS system chime (`afplay /System/Library/Sounds/Glass.aiff`), turns the status green, and exits successfully.
4. **Harness Registration**:
   * Automatically adds the MCP server definition to the target harness configs:
     * `.agents/mcp.json`
     * `~/.gemini/antigravity-cli/mcp_config.json`
     * `~/Library/Application Support/Claude/claude_desktop_config.json`

---

## 6. The Cross-Harness Skill Definition (`SKILL.md`)

Location: `.agents/skills/modcdp-browser/SKILL.md`

```markdown
---
name: modcdp-browser
description: Interact directly with live Main Chrome and Chrome Dev tabs via ModCDP. Zero prompt modals, active tab targeting, and full extension API access.
---

# ModCDP Browser Automation Skill

## Capabilities
- Target the user's currently focused browser tab (`get_active_tab`).
- Find tabs across windows by title or URL (`find_tabs_by_title`).
- Focus tabs and windows (`focus_tab`).
- Run code with full `chrome.*` extension API scope (`modcdp_eval`).
- Safe execution in DOM (`eval_in_tab`, `take_tab_screenshot`).

## Prompt Heuristics for Agents
1. **User asks about current work:** When the user says "look at what I have open", "check this page", or "summarize my active tab", ALWAYS call `get_active_tab()` first.
2. **Specific Site Tasks:** When tasked with a site (e.g. Kleinanzeigen, GitHub, Linear), call `find_tabs_by_title("Kleinanzeigen")` before opening a new tab. If found, use `focus_tab()` and operate in the existing tab.
3. **Tab Safety:** Never close or navigate tabs that were not explicitly created by the current task.
```

---

## 7. Verification & Success Criteria

1. **Zero Consent Prompts**: Running `get_active_tab` or `eval_in_tab` against a live running Main Chrome or Chrome Dev triggers **zero** "Allow remote debugging?" modals.
2. **Active Tab Precision**: Opening GitHub in Main Chrome and switching to it causes `get_active_tab()` to immediately return the GitHub tab URL and title.
3. **Title Search Precision**: Searching `find_tabs_by_title("Kleinanzeigen")` finds the target tab regardless of which window or desktop space it occupies.
4. **Zero Residue Uninstallation**: Deleting `~/.local/bin/modcdp-mcp` and removing the extension folder completely uninstalls the setup with zero running processes left behind.

## 8. Revised Architecture Corrections

### 8.1 Broker Architecture
* Introduce a **singleton broker daemon** (`modcdp-broker`) that owns the reverse‑proxy WebSocket port (`ws://127.0.0.1:29292`).
* The broker runs as a background process started on first MCP client launch and stops when the last client disconnects.
* It **multiplexes** connections for multiple browsers via distinct local sockets:
  * `/tmp/modcdp-broker-main.sock` → Main Chrome
  * `/tmp/modcdp-broker-dev.sock` → Chrome Dev
* MCP clients (the `modcdp-mcp` binary) connect to the appropriate socket, avoiding port collisions when multiple harnesses are active.

### 8.2 MCP Lifecycle Compliance
* The server now follows the **Model Context Protocol** JSON‑RPC 2.0 handshake:
  1. `initialize` request → server replies with `jsonrpc`, `id`, `result` containing `protocolVersion` and `capabilities`.
  2. Server sends `notifications/initialized` before any `tools/list`/`tools/call`.
* All tool schemas are announced in the `initialize` response under `capabilities.tools`.
* Errors use the standardized MCP error object (`code`, `message`, `data`).

### 8.3 Screenshot Contract
* `take_tab_screenshot` renamed to **`capture_active_tab_screenshot`** because CDP can only capture the currently active tab without UI focus change.
* For arbitrary tabs, the tool now performs a **temporary focus** using `focus_tab` followed by `Page.captureScreenshot`, then restores the previous active tab. This behavior is documented and includes a warning about brief UI flicker.

### 8.4 Permission Manifest
* Updated `manifest.json` snippet to request minimal permissions:
```json
{
  "manifest_version": 3,
  "name": "ModCDP Extension",
  "version": "1.0",
  "permissions": ["tabs", "scripting", "storage"],
  "host_permissions": ["<all_urls>"]
}
```
* Security note: permissions are limited to the extension’s own background service worker and do not expose any privileged APIs to webpages.

### 8.5 Config Registration & Uninstall
* **Atomic registration script** (`register.sh`):
  1. `cp <config>.json <config>.json.bak`
  2. Use `jq` to merge new tool entries into the existing array.
  3. Write back only if `jq` succeeds.
* **Uninstall command** (`uninstall.sh`):
  * Removes injected tool entries from `.agents/mcp.json`, `~/.gemini/antigravity-cli/mcp_config.json`, and `~/Library/Application Support/Claude/claude_desktop_config.json` using `jq` with backup.
  * Stops the broker daemon if no remaining clients are connected.
  * Deletes the extension folder and the `modcdp-mcp` binary.

### 8.6 Dual‑Browser Handling
* The broker tags each connection with a `browser` identifier (`"main"` or `"dev"`).
* MCP tools accept an optional `browser` field (default `"any"`) to route commands to the appropriate Chrome instance.
* Example `get_active_tab` request:
```json
{ "browser": "dev" }
```
* If the requested browser is not connected, the server returns a clear MCP error `CODE_BROWSER_NOT_AVAILABLE`.

### 8.7 Safety Guarantees
* **Tab Safety**: Tools never close or navigate tabs unless explicitly requested by the user task.
* **Zero‑Residue Uninstall**: After running `uninstall.sh`, no background processes, config entries, or extension files remain.
* **No Remote‑Debugging Prompts**: All interactions go through the ModCDP reverse‑proxy, bypassing Chrome’s native remote‑debugging consent dialogs.

