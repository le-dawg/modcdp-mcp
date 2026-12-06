# Research & Discovery Log: `energy-and-profile-targeting`

## 1. Summary

This document records the empirical, statistical, and architectural research conducted across `dawgctor's den` (`Apple M4 Max`, macOS) and `Mac mini` (`10.80.225.139`) to diagnose the Apple Silicon energy drain, the persistent `"ModCDP Bridge (main) started debugging this browser"` banner, and the multi-profile targeting gap in `modcdp-mcp`.

### Key Empirical Findings
1. **Apple Silicon Energy Drain Root Causes (`PID 41713`, `com.dawgctor.modcdp-broker`)**:
   - `launchctl print gui/501/com.dawgctor.modcdp-broker` flags the service with `immediate reason = inefficient`.
   - `top -pid 41713` shows `13 MB` RSS, `0.0%` CPU, `02:03.97` cumulative CPU time, and **`4,601,790+` context switches rising at ~35–40 CSW/sec while idle**.
   - `/tmp/modcdp-broker.log` grew to **280,306 lines (`11.2 MB`)** of continuous `[Broker] main connected — nonce=...` / `[Broker] main extension disconnected` churn every 1–2 seconds.
   - **Mechanism**: `internal/broker/broker.go` has only two hardcoded `BrowserSlot` fields (`main` on `:29292` and `dev` on `:29293`). Because the extension (`mdedooklbnfejodmnhmkdpkaedafkehf`) is loaded in multiple profiles/browsers simultaneously (Google Chrome `Default`, Google Chrome `Profile 19`, Microsoft Edge `Profile 1`) and sends no `session_nonce`, `handleWSUpgrade` (`broker.go:308-330`) assigns `time.Now().UnixNano()` and immediately closes the existing socket with `1001 "superseded"`. The evicted extension reconnects every `2,000ms` (`DEFAULT_REVERSE_BRIDGE_RECONNECT_INTERVAL_MS = 2_000`, zero backoff) and evicts the incumbent in an endless loop.
   - **Stacked Timers**: Even with a single profile, `offscreen_keepalive.js` ticks every `1,000ms`, `ReverseWSDownstreamTransport.ts` sends a JSON `"ping"` every `5,000ms`, and `broker.go` sends RFC 6455 Ping frames every `10,000ms`.
2. **Univariate Statistical Audit of Historical ModCDP Usage ($N = 889$ deduplicated calls across $25$ sessions)**:
   - Scanned all deduplicated transcripts and SQLite databases across `dawgctor's den` (`17` sessions, `692` calls) and `Mac mini` (`8` sessions, `197` calls).
   - **Null Hypothesis ($H_0: p \le p_0$) Falsified**:
     - Against $p_0 = 0.05$: exact one-sided binomial $p = 1.98 \times 10^{-38}$ ($z = 16.24$).
     - Against $p_0 = 0.10$: exact one-sided binomial $p = 2.02 \times 10^{-10}$ ($z = 6.83$).
   - **Static Tools Share**: The 5 static tools (`find_tabs_by_title` = 41, `eval_in_tab` = 41, `capture_active_tab_screenshot` = 30, `get_active_tab` = 27, `focus_tab` = 11) represent **16.87%** ($150 / 889$, 95% Wilson CI `[14.55%, 19.48%]`) of all calls, and **50.00%** ($14 / 28$) of direct MCP tool calls.
   - **Session-Level Latching**: **96.00%** ($24 / 25$) of sessions invoke $\ge 1$ static tool, and **80.00%** ($20 / 25$) **open** with one (`get_active_tab` = 11, `find_tabs_by_title` = 9). Because `tools.go` translates every static tool into `Mod.evaluate` (or `FallbackExpression`) and `ChromeDebuggerUpstreamTransport` calls `chrome.debugger.attach(debuggee, "1.3")` + `Target.setAutoAttach` without ever calling `chrome.debugger.detach` (`0` occurrences in the entire codebase), the very first static call latches Chrome into global debugging mode for the rest of the browser session.
   - **`modcdp_eval` Payload Breakdown ($n = 739$)**:
     - `chrome.scripting.executeScript`: **421 / 739 (56.97%)** — primarily used because `eval_in_tab` uses `func: (code) => eval(code)`, which fails on strict-CSP pages.
     - `chrome.tabs.*` (`query`, `get`, `update`, `create`, `reload`, `remove`): **136 / 739 (18.40%)** — used because no static tools existed for open/navigate/reload/close tab.
     - `chrome.debugger.*`: **135 / 739 (18.27%)** (+17 `attachDebuggee` = **20.57%**).
     - `chrome.windows.*` / `cookies.*` / `other`: **47 / 739 (6.36%)**.
     - **75.37% (557 / 739)** of `modcdp_eval` calls only needed `chrome.scripting` or `chrome.tabs`.
3. **macOS Chromium Profile Isolation & Identity Discovery**:
   - Inspecting `/Applications/Google Chrome.app/Contents/Resources/scripting.sdef` and `/Applications/Microsoft Edge.app/Contents/Resources/scripting.sdef` confirms AppleScript exposes zero profile properties.
   - Inspecting `profile_sender_host.swift` and `~/.gemini/profile_sender_host.log` confirms Native Messaging PPID inspection reports `Detected active parent profile directory: None` because Chrome spawns native messaging hosts from the main browser process without `--profile-directory`.
   - Inspecting `~/Library/Application Support/{Google/Chrome,Google/Chrome Dev,Microsoft Edge}/Local State` shows 17 Chrome profiles, 1 Chrome Dev profile, and 2 Edge profiles. Notably, `Default` (`Dabbido (everything AIR)`, `fukksta69@gmail.com`), `Profile 2` (`RAG Testground`, `dawid@ai-raadgivning.dk`), and `Profile 15` (`INFOQ PIPELINE`, `dawid@ai-raadgivning.dk`) share the same GAIA ID (`112155001667945588323`), `Profile 2` and `Profile 15` share the same email, and several profiles (`Profile 10`, `Profile 14` `PHD/Career Profile`, `Profile 18`) are unsigned.
   - Correlating a per-profile `chrome.storage.local` UUID (`modcdp_instance_id`) against `<BrowserUserDataDir>/<ProfileDir>/Local Extension Settings/mdedooklbnfejodmnhmkdpkaedafkehf/` (`*.ldb` / `*.log`) and `<BrowserUserDataDir>/Local State` (`profile.info_cache`) uniquely identifies every profile's exact directory, display name, GAIA name, and email with zero manual setup.
4. **Extension Source Map Recovery**:
   - `extension/src/` contains 66 of the 78 TypeScript source files; the remaining 12 core files (`translate/translate.ts`, `transport/UpstreamTransport.ts`, `launcher/BrowserLauncher.ts`, `transport/WSUpstreamTransport.ts`, `router/AutoSessionRouter.ts`, `launcher/NoneBrowserLauncher.ts`, `injector/ExtensionInjector.ts`, `client/ModCDPClient.ts`, `transport/ChromeDebuggerUpstreamTransport.ts`, `transport/NativeMessagingDownstreamTransport.ts`, `transport/NATSDownstreamTransport.ts`, `service_worker.ts`) are 100% present with full TypeScript source in `extension/base/modcdp/service_worker.js.map` (`sourcesContent`).

5. **Complete MacBook (`dawgctor's den`) Filesystem Audit (Repos, Extension Installs, Binaries & Clutter)**:
   - **Unpacked Extension Install Root**: `/Users/thedawgctor/.config/modcdp-mcp/extensions/`
     - `main` (`:29292`): `/Users/thedawgctor/.config/modcdp-mcp/extensions/main/` (`manifest.json` sha256 `991c3226...`, `modcdp/service_worker.js` sha256 `9e4d85c6...`, built Oct 8 15:02).
     - `dev` (`:29293`): `/Users/thedawgctor/.config/modcdp-mcp/extensions/dev/` (`manifest.json` sha256 `e909870c...`, `modcdp/service_worker.js` sha256 `d13306eb...`, built Oct 8 15:02).
   - **Browser Profiles Referencing Those Install Paths (`ext_id = mdedooklbnfejodmnhmkdpkaedafkehf`, `location = 4` Unpacked)**:
     - **Google Chrome** (`~/Library/Application Support/Google/Chrome`):
       1. `Default` (`Dabbido (everything AIR)` / `fukksta69@gmail.com`) → `/Users/thedawgctor/.config/modcdp-mcp/extensions/main` (`Secure Preferences` + `Service Worker/Database/000020.log`).
       2. `Profile 13` (`D (TUHH/local shit)` / `da.golebiewski@tuhh.de`) → `/Users/thedawgctor/.config/modcdp-mcp/extensions/main` (`Secure Preferences` + `Service Worker/Database/000005.ldb`).
       3. `Profile 19` (`0x (dawgctor2.0)` / `0xdawgol@gmail.com`) → `/Users/thedawgctor/.config/modcdp-mcp/extensions/main` (`Secure Preferences` + `Service Worker/Database/000005.ldb`).
     - **Google Chrome Dev** (`~/Library/Application Support/Google/Chrome Dev`):
       4. `Default` (`Daniel`) → `/Users/thedawgctor/.config/modcdp-mcp/extensions/dev` (`Secure Preferences` + `Service Worker/Database/000003.log`).
     - **Microsoft Edge** (`~/Library/Application Support/Microsoft Edge`):
       5. `Profile 1` (`Profile 2` / `dawid.golebiewski@isem-tuhh.de`) → `/Users/thedawgctor/.config/modcdp-mcp/extensions/main` (`Secure Preferences` + `Service Worker/Database/000005.ldb`, `000008.ldb`).
     - **Brave Browser & Chromium**: `0` profiles have `mdedooklbnfejodmnhmkdpkaedafkehf` installed.
   - **Repository & Development Checkouts on Disk (3 Locations)**:
     1. `/Users/thedawgctor/Desktop/dawgctor-personal-tools/modcdp-mcp` (**Canonical Standalone Repo — KEEP**):
        - Standalone `.git` repo on branch `main` at commit `0c6dcf1` (`origin: https://github.com/le-dawg/modcdp-mcp.git`).
        - Uniquely contains `extension/base/modcdp/service_worker.js.map` (`3,039,954` bytes — gitignored source map holding the 11 missing `.ts` files) and `.kiro/specs/energy-and-profile-targeting/`.
        - Contains stale artifacts to clean up: `./modcdp-mcp` and `./bin/modcdp-mcp` (`9,250,386` bytes each, `sha256 = 94a979f1...`, built Oct 3 from `70a9f30d2210+dirty`), empty `.claude/worktrees/`, and untracked `.agents/teamwork/victory_auditor_1/`.
     2. `/Users/thedawgctor/Desktop/tempfuk/modcdp-mcp` (**Redundant Git Worktree — REMOVE**):
        - Linked git worktree (`gitdir: /Users/thedawgctor/Desktop/tempfuk/terminal-help/.git/worktrees/modcdp-mcp`) on branch `fix/rfc6455-keepalive-resilience` at commit `0c6dcf1`.
        - Clean working tree, missing `service_worker.js.map`, and completely superseded by `/Users/thedawgctor/Desktop/dawgctor-personal-tools/modcdp-mcp`.
     3. `/Users/thedawgctor/Desktop/tempfuk/terminal-help` (**Pre-Extraction Monorepo Checkout — CLEAN STALE BINARY & WORKTREE REF**):
        - Git checkout on branch `screenpipe-tool-filtering` at older commit `369f011` (Sep 27/Oct 2 pre-standalone extraction).
        - Contains obsolete binary `/Users/thedawgctor/Desktop/tempfuk/terminal-help/bin/modcdp-mcp` (`6,344,018` bytes, `sha256 = 977231f8...`, module `github.com/modcdp/modcdp-harness` `3e66a493b818+dirty`). Also contains unrelated user backup folders (`Chrome Backup-Light/`, `Chromebackup-heavy/`, `LULU_BETTERBIRD_IMPLEMENTATION_PLAN.md`) which must NOT be deleted when pruning the `modcdp-mcp` worktree and stale binary.
   - **Installed Binary, LaunchAgent, Runtime Logs, Harness Configs & Skills**:
     - **Active Binary**: `/Users/thedawgctor/.local/bin/modcdp-mcp` (`9,267,794` bytes, `sha256 = 33bc9650...`, built Oct 8 15:02 from `0c6dcf1`).
     - **LaunchAgent**: `/Users/thedawgctor/Library/LaunchAgents/com.dawgctor.modcdp-broker.plist` → runs `/Users/thedawgctor/.local/bin/modcdp-mcp broker`.
     - **Socket & Log**: `/tmp/modcdp-broker.sock` and `/tmp/modcdp-broker.log` (`22,700,242` bytes / `22.7 MB` of reconnect churn).
     - **CrashReporter Residue**: `/Users/thedawgctor/Library/Application Support/CrashReporter/modcdp-mcp_DA3D75EB-C9C7-5495-AB31-F3BC29E62E2F.plist`.
     - **MCP Harness Configs**:
       - `/Users/thedawgctor/.gemini/antigravity-cli/mcp_config.json` (`mcpServers.modcdp`) + stale schema cache `/Users/thedawgctor/.gemini/antigravity-cli/mcp/modcdp/modcdp_eval.json`.
       - `/Users/thedawgctor/.claude.json` (`mcpServers.modcdp`).
       - `/Users/thedawgctor/.codex/config.toml` (`[mcp_servers.modcdp]`).
     - **Skill Files (`modcdp-browser/SKILL.md`, `sha256 = 879fa5ef5a17`)**:
       - `/Users/thedawgctor/.gemini/config/skills/modcdp-browser/SKILL.md` (symlinked by all 6 `~/.t3/userdata/providers/antigravity/*/config/skills/modcdp-browser/SKILL.md` provider dirs).
       - `/Users/thedawgctor/.agents/skills/modcdp-browser/SKILL.md`.
       - `/Users/thedawgctor/Desktop/dawgctor-personal-tools/modcdp-mcp/.agents/skills/modcdp-browser/SKILL.md`.

---

## 2. Design Synthesis & Locked Decisions

| Decision Area | Evaluated Options | Selected Architecture (User-Approved via `/grill-me`) |
| :--- | :--- | :--- |
| **1. Energy & Execution Architecture** | A. Balanced (`25s` keepalive + backoff + native SW handlers + extended tab/DOM tools + idle debugger detach)<br>B. Zero-idle wake-on-demand via Native Messaging<br>C. Minimal port collision fix only | **Option A (Extended):** Coalesce keepalive to `25s`, add jittered exponential WS backoff, implement native debugger-free SW handlers for the 5 static tools + 5 new tab/CSP-safe DOM tools (`open_tab`, `navigate_tab`, `reload_tab`, `close_tab`, `dom_query`), and auto-detach `chrome.debugger` after `30s` idle on `modcdp_eval`. |
| **2. Profile Identity Discovery** | A. Automatic `Local State` + `Local Extension Settings` UUID correlation + `chrome.identity` + `options.html` alias<br>B. Pure in-browser `chrome.identity` + manual naming<br>C. Static build-per-profile | **Option A:** Zero-config automatic correlation of `chrome.storage.local` `instance_id` against macOS `Local State` + `Local Extension Settings` across Chrome, Chrome Dev, and Edge, plus `chrome.identity` email, `userAgentData` brand, and optional `options.html` alias override. |
| **3. Profile Query Matching & Ambiguity** | A. NFD diacritic-stripping + 3-tier matching; fan-out on discovery, strict `AMBIGUOUS_PROFILE` on actions<br>B. Strict everywhere<br>C. Auto-pick last focused | **Option A:** Unicode NFD diacritic stripping + 3-tier matching (Exact → All-token substring → Bounded edit distance). Fan out `find_tabs_by_title` and `get_active_tab` with profile tags; reject multi-match action tools with `AMBIGUOUS_PROFILE` + candidate list. |
| **4. Extension Build Pipeline & Browser Scope** | A. Unify TS + `esbuild` from `extension/src/` + Chrome/Dev/Edge support<br>B. Keep regex patching of `extension/base/`<br>C. Exclude Edge | **Option A:** Restore the 12 core TS modules from `service_worker.js.map` into `extension/src/`, compile directly via `esbuild`, fix `options.js` (`"modcdp.config.status"`), and support Chrome, Chrome Dev, and Edge. |
| **5. Deliverable Scope** | A. Write `.kiro/specs/energy-and-profile-targeting/` + `$kiro-debug` report (spec-only)<br>B. Artifact only<br>C. Implement immediately | **Option A:** Spec-only deliverable in `.kiro/specs/energy-and-profile-targeting/` ready for `/kiro-impl energy-and-profile-targeting`. |
