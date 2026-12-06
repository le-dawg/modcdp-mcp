# ModCDP Browser Automation Skill & MCP Server Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build a reliable, cross-harness skill and native Model Context Protocol (MCP) server integration (`modcdp-browser`) powered by `browserbase/modcdp` to enable CLI agents (Claude Code, Antigravity, Cursor, Codex) to interact seamlessly with live Main Chrome (`com.google.Chrome`) and Chrome Dev (`com.google.Chrome.dev`) sessions without modal remote-debugging popups, with active-tab targeting, tab safety, and zero-cognition onboarding.

**Architecture:** A lightweight standalone MCP server executable (`modcdp-mcp`) connects over `stdio` implementing MCP 2024-11-05 JSON-RPC 2.0. It interfaces with a singleton broker (`modcdp-broker`) managing reverse WebSocket connections from the ModCDP extension installed in Main Chrome (port 29292) and Chrome Dev (port 29293). The cross-harness skill (`.agents/skills/modcdp-browser/SKILL.md`) provides prompt heuristics, interactive onboarding orchestration (Finder reveal, `chrome://extensions/` auto-open, loopback handshake probe with audio chime), and atomic config registration.

**Tech Stack:** Node.js 24 ESM, TypeScript, ModCDP MV3 Chrome Extension (`browserbase/modcdp`), Go 1.26 / Node native CLI, macOS system utilities (`open`, `pbcopy`, `afplay`).

## Global Constraints

- Never trigger Chrome 136/144+ "Allow remote debugging for this browser instance?" modal consent dialogs.
- Rely exclusively on `browserbase/modcdp` reverse WebSocket architecture (`ws://127.0.0.1:29292` / `29293`).
- Support both Main Chrome (`com.google.Chrome`) and Chrome Dev (`com.google.Chrome.dev`) as first-class selectable targets.
- All MCP tools must strictly adhere to Model Context Protocol JSON-RPC 2.0 specifications (`initialize` -> `notifications/initialized` -> `tools/list` -> `tools/call`).
- Active tab screenshot tool must be named `capture_active_tab_screenshot` and target the active visual tab without destroying tab context.
- Config mutations must be atomic with `.bak` backups. Uninstallation must leave zero persistent background processes or configuration residue.
- Follow all Antigravity user rules: ONLY `uv` for python, `volta install` for global npm packages, github-style markdown links for files.

---

### Task 1: Build & Package ModCDP Extension Assets for Dual Browsers

**Files:**
- Create: `scripts/build-extensions.mjs`
- Test: `tests/extension-build.test.mjs`
- Artifacts: `~/.modcdp/dist/extension-main/`, `~/.modcdp/dist/extension-dev/`

**Interfaces:**
- Consumes: `~/.modcdp/extension/`, `~/.modcdp/js/`
- Produces: Two pre-configured unpacked extension directories:
  - `extension-main`: reverse bridge points to `ws://127.0.0.1:29292`, name "ModCDP Bridge (Main Chrome)"
  - `extension-dev`: reverse bridge points to `ws://127.0.0.1:29293`, name "ModCDP Bridge (Chrome Dev)"

- [x] **Step 1: Write build test verifying extension asset generation**
  Create `tests/extension-build.test.mjs` checking that both `extension-main` and `extension-dev` directories exist, contain valid `manifest.json`, and distinct reverse bridge URLs.

- [x] **Step 2: Run test to verify it fails**
  Run: `node tests/extension-build.test.mjs`
  Expected: FAIL with missing build directories.

- [x] **Step 3: Implement build script for dual extensions**
  Create `scripts/build-extensions.mjs` that builds `~/.modcdp` assets and outputs two unpacked directories:
  - `~/.modcdp/dist/extension-main/` configured for `ws://127.0.0.1:29292`
  - `~/.modcdp/dist/extension-dev/` configured for `ws://127.0.0.1:29293`

- [x] **Step 4: Run build script and verify tests pass**
  Run: `node scripts/build-extensions.mjs && node tests/extension-build.test.mjs`
  Expected: PASS

- [x] **Step 5: Commit**
  ```bash
  git add scripts/build-extensions.mjs tests/extension-build.test.mjs
  git commit -m "feat(modcdp): add dual-browser extension build script and test"
  ```

---

### Task 2: Build the Singleton Broker Daemon (`modcdp-broker`)

**Files:**
- Create: `src/broker/broker.mjs`
- Create: `src/broker/cli.mjs`
- Test: `tests/broker.test.mjs`

**Interfaces:**
- Consumes: Incoming reverse WebSocket connections from Main Chrome (`ws://127.0.0.1:29292`) and Chrome Dev (`ws://127.0.0.1:29293`).
- Produces: Unix Domain Socket or local loopback IPC `/tmp/modcdp-broker.sock` providing:
  - `status`: list connected browsers (`main`, `dev`) and their active tab info.
  - `send_command`: route CDP / Mod command to targeted browser instance (`main` or `dev`).
  - `shutdown`: clean daemon termination when idle or requested.

- [x] **Step 1: Write broker unit test**
  Create `tests/broker.test.mjs` to test starting the broker, connecting mock WebSocket clients representing Main Chrome and Chrome Dev, verifying browser presence tracking, routing commands, and handling disconnections.

- [x] **Step 2: Run test to verify it fails**
  Run: `node tests/broker.test.mjs`
  Expected: FAIL with module not found.

- [x] **Step 3: Implement `broker.mjs` and `cli.mjs`**
  Implement the broker daemon with:
  - WebSocket servers on `127.0.0.1:29292` and `127.0.0.1:29293`.
  - Registration on connection with `modcdp.reverse.hello`.
  - IPC server on `/tmp/modcdp-broker.sock`.
  - Routing layer supporting targeted dispatch by `browser: "main" | "dev" | "any"`.

- [x] **Step 4: Run test to verify it passes**
  Run: `node tests/broker.test.mjs`
  Expected: PASS

- [x] **Step 5: Commit**
  ```bash
  git add src/broker/ tests/broker.test.mjs
  git commit -m "feat(broker): implement singleton modcdp-broker daemon"
  ```

---

### Task 3: Build the Standard MCP Server (`modcdp-mcp`)

**Files:**
- Create: `src/mcp/server.mjs`
- Create: `src/mcp/tools.mjs`
- Create: `bin/modcdp-mcp`
- Test: `tests/mcp-lifecycle.test.mjs`

**Interfaces:**
- Consumes: `/tmp/modcdp-broker.sock` IPC.
- Produces: Executable `bin/modcdp-mcp` speaking Model Context Protocol JSON-RPC 2.0 over `stdio`.
  - Tools exposed:
    - `get_active_tab` (`browser`)
    - `find_tabs_by_title` (`title_pattern`, `url_pattern`, `browser`)
    - `focus_tab` (`tab_id`, `browser`)
    - `modcdp_eval` (`expression`, `browser`)
    - `eval_in_tab` (`tab_id`, `expression`, `browser`)
    - `capture_active_tab_screenshot` (`tab_id`, `browser`, `format`)

- [x] **Step 1: Write MCP lifecycle and tool dispatch test**
  Create `tests/mcp-lifecycle.test.mjs` that spawns the MCP server via `stdio`, runs `initialize`, sends `notifications/initialized`, calls `tools/list`, and tests `tools/call` for `get_active_tab`.

- [x] **Step 2: Run test to verify it fails**
  Run: `node tests/mcp-lifecycle.test.mjs`
  Expected: FAIL with binary/module not found.

- [x] **Step 3: Implement `server.mjs`, `tools.mjs`, and `bin/modcdp-mcp`**
  Implement strict MCP 2024-11-05 protocol handling:
  - `initialize` returns `protocolVersion: "2024-11-05"`, `capabilities.tools: {}`, `serverInfo: { name: "modcdp-mcp", version: "1.0.0" }`.
  - `tools/list` returns all 6 tools with rich JSON schemas.
  - `tools/call` forwards tool arguments to the broker daemon via IPC, returning standard MCP content objects.
  - `bin/modcdp-mcp` is an executable wrapper with `chmod +x` and `# !/usr/bin/env node`.

- [x] **Step 4: Run test to verify it passes**
  Run: `node tests/mcp-lifecycle.test.mjs`
  Expected: PASS

- [x] **Step 5: Commit**
  ```bash
  git add src/mcp/ bin/modcdp-mcp tests/mcp-lifecycle.test.mjs
  git commit -m "feat(mcp): implement modcdp-mcp server and protocol lifecycle"
  ```

---

### Task 4: Interactive Zero-Friction Onboarding & Lifecycle Orchestration

**Files:**
- Create: `scripts/onboarding.mjs`
- Create: `scripts/uninstall.mjs`
- Test: `tests/onboarding.test.mjs`

**Interfaces:**
- Consumes: Built extension paths and broker listener.
- Produces:
  - Interactive onboarding workflow that reveals extension folders in Finder, opens `chrome://extensions/` in Main Chrome and Chrome Dev, and waits passively for WebSocket loopback hello.
  - Safe uninstallation script that cleans up config entries, stops broker, and removes runtime artifacts.

- [x] **Step 1: Write onboarding test for probe and uninstallation**
  Create `tests/onboarding.test.mjs` to test loopback handshake probe detection and configuration cleanup.

- [x] **Step 2: Run test to verify it fails**
  Run: `node tests/onboarding.test.mjs`
  Expected: FAIL with script not found.

- [x] **Step 3: Implement `onboarding.mjs` and `uninstall.mjs`**
  Implement the onboarding script:
  - Checks if Main Chrome and Chrome Dev are installed.
  - Copies folder paths to clipboard using `pbcopy`.
  - Opens `chrome://extensions/` via `open -a "Google Chrome" "chrome://extensions/"` and `open -a "GoogleChromeDev" "chrome://extensions/"`.
  - Reveals unpacked directories in Finder with `open -R`.
  - Listens on `29292` and `29293` with a clean CLI progress spinner.
  - On handshake receipt: plays `afplay /System/Library/Sounds/Glass.aiff` and prints confirmation.
  Implement `uninstall.mjs`:
  - Stops running `modcdp-broker` processes.
  - Cleans up harness configurations.
  - Removes temporary sockets and dist folders.

- [x] **Step 4: Run test to verify it passes**
  Run: `node tests/onboarding.test.mjs`
  Expected: PASS

- [x] **Step 5: Commit**
  ```bash
  git add scripts/onboarding.mjs scripts/uninstall.mjs tests/onboarding.test.mjs
  git commit -m "feat(onboarding): implement zero-cognition onboarding and uninstall workflows"
  ```

---

### Task 5: Cross-Harness Configuration Registration

**Files:**
- Create: `scripts/register-harnesses.mjs`
- Test: `tests/harness-registration.test.mjs`

**Interfaces:**
- Consumes: Absolute path to `bin/modcdp-mcp`.
- Produces: Atomic updates to:
  - `.agents/mcp.json`
  - `~/.gemini/antigravity-cli/mcp_config.json`
  - `~/Library/Application Support/Claude/claude_desktop_config.json` (if Claude Desktop exists)

- [x] **Step 1: Write registration safety and idempotency test**
  Create `tests/harness-registration.test.mjs` verifying that registration creates `.bak` backups, merges existing keys without overwriting other servers, and can be run idempotently.

- [x] **Step 2: Run test to verify it fails**
  Run: `node tests/harness-registration.test.mjs`
  Expected: FAIL with script not found.

- [x] **Step 3: Implement `register-harnesses.mjs`**
  Implement atomic JSON read-modify-write with backup:
  - Registers `modcdp` server with `command: "node"` and `args: ["<absolute_path>/bin/modcdp-mcp"]`.
  - Supports `--unregister` for clean rollback.

- [x] **Step 4: Run test to verify it passes**
  Run: `node tests/harness-registration.test.mjs`
  Expected: PASS

- [x] **Step 5: Commit**
  ```bash
  git add scripts/register-harnesses.mjs tests/harness-registration.test.mjs
  git commit -m "feat(config): implement atomic cross-harness MCP registration"
  ```

---

### Task 6: The Agent Skill Specification (`SKILL.md`)

**Files:**
- Create: `.agents/skills/modcdp-browser/SKILL.md`
- Create: `~/.gemini/config/skills/modcdp-browser/SKILL.md` (for global Antigravity discovery)

**Interfaces:**
- Consumes: The `modcdp-mcp` tools and scripts.
- Produces: Skill documentation with prompt heuristics, tool reference, onboarding guidance, and tab safety rules.

- [x] **Step 1: Draft `.agents/skills/modcdp-browser/SKILL.md`**
  Author the complete skill file following Agent Skills format with YAML frontmatter:
  - `name: modcdp-browser`
  - `description`: "Interact with live Main Chrome and Chrome Dev tabs via ModCDP. Zero prompt modals, active tab targeting, and full extension API access."
  - Complete prompt heuristics for when user asks "look at my screen / active tab", tab title searches, and safety constraints against unprompted tab navigation or closure.

- [x] **Step 2: Link skill to Antigravity global skill directory**
  Ensure `.agents/skills/modcdp-browser/SKILL.md` is copied or symlinked to `~/.gemini/config/skills/modcdp-browser/SKILL.md`.

- [x] **Step 3: Verify skill validity**
  Verify file exists, yaml frontmatter is valid, and all tool names match Task 3.

- [x] **Step 4: Commit**
  ```bash
  git add .agents/skills/modcdp-browser/SKILL.md
  git commit -m "feat(skill): add modcdp-browser agent skill specification"
  ```

---

### Task 7: End-to-End Verification & Protocol Validation

**Files:**
- Create: `tests/e2e-verification.test.mjs`

- [x] **Step 1: Write comprehensive end-to-end integration test**
  Create `tests/e2e-verification.test.mjs` that launches the broker, starts an MCP client over stdio, registers a mock browser session, executes all 6 tools, and validates clean shutdown.

- [x] **Step 2: Run end-to-end test**
  Run: `node tests/e2e-verification.test.mjs`
  Expected: All checks PASS with zero errors and clean process exit.

- [x] **Step 3: Commit**
  ```bash
  git add tests/e2e-verification.test.mjs
  git commit -m "test(e2e): add comprehensive protocol and lifecycle verification"
  ```
