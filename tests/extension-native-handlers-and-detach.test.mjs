import { test, describe } from "node:test";
import assert from "node:assert";
import path from "node:path";
import { fileURLToPath } from "node:url";
import * as esbuild from "esbuild";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const rootDir = path.resolve(__dirname, "..");

async function importTsModule(relPath) {
  const fullPath = path.join(rootDir, relPath);
  const result = await esbuild.build({
    entryPoints: [fullPath],
    bundle: true,
    format: "esm",
    platform: "neutral",
    write: false,
    define: {
      MODCDP_BROWSER_TAG: '"main"',
      MODCDP_BUILD_HASH: '"abc1234"',
      MODCDP_BRIDGE_PORT: "29292",
    },
  });
  const code = result.outputFiles[0].text;
  const dataUrl = `data:text/javascript;base64,${Buffer.from(code).toString("base64")}`;
  return import(dataUrl);
}

describe("Task 1.3 — Native Debugger-Free Mod.* Handlers and 30s Idle Debugger Detach", () => {
  test("All 10 native Mod.* commands execute via chrome.tabs/windows/scripting with zero chrome.debugger.attach calls", async () => {
    let debuggerAttachCount = 0;
    const mockTabs = [
      { id: 101, title: "GitHub - Pull Requests", url: "https://github.com/pulls", windowId: 1, active: true, status: "complete" },
      { id: 102, title: "Google Cloud Console", url: "https://console.cloud.google.com", windowId: 1, active: false, status: "complete" },
    ];

    globalThis.chrome = {
      runtime: {
        id: "mdedooklbnfejodmnhmkdpkaedafkehf",
        getManifest: () => ({ version: "0.2.0" }),
        getURL: (p) => `chrome-extension://mdedooklbnfejodmnhmkdpkaedafkehf/${p}`,
        onStartup: { addListener: () => {} },
        onInstalled: { addListener: () => {} },
        onConnect: { addListener: () => {} },
        onMessage: { addListener: () => {} },
      },
      debugger: {
        attach: () => {
          debuggerAttachCount += 1;
          throw new Error("chrome.debugger.attach MUST NOT be called by native Mod.* handlers");
        },
        getTargets: async () => [],
        onEvent: { addListener: () => {} },
        onDetach: { addListener: () => {} },
      },
      tabs: {
        query: async (q) => {
          if (q.active) return mockTabs.filter((t) => t.active);
          return mockTabs;
        },
        get: async (id) => mockTabs.find((t) => t.id === id) || { id, title: "Updated", url: "https://example.com", windowId: 1, status: "complete" },
        update: async (id, props) => ({ id, title: "Updated", url: props.url || "https://example.com", windowId: 1, active: props.active ?? true, status: "complete" }),
        create: async (props) => ({ id: 103, title: "New Tab", url: props.url, windowId: props.windowId ?? 1, active: props.active ?? true }),
        reload: async () => {},
        remove: async () => {},
        captureVisibleTab: async (_winId, opts) => `data:image/${opts?.format || "png"};base64,AAA`,
        onCreated: { addListener: () => {} },
        onUpdated: { addListener: () => {}, removeListener: () => {} },
      },
      windows: {
        update: async (winId) => ({ id: winId, focused: true }),
      },
      scripting: {
        executeScript: async ({ target, world, args }) => {
          assert.ok(target.tabId, "target.tabId required");
          if (args && args[0] && typeof args[0] === "object" && args[0].selector) {
            return [{ result: { ok: true, data: [{ tag: "h1", text: "Hello CSP Safe", world }] } }];
          }
          return [{ result: { ok: true, result: `eval_ok_${world}` } }];
        },
      },
    };

    const { ModCDPServer } = await importTsModule("extension/src/server/ModCDPServer.ts");
    const server = new ModCDPServer();

    const active = await server.handleCommand("Mod.getActiveTab", {});
    assert.strictEqual(active.id, 101);

    const found = await server.handleCommand("Mod.findTabsByTitle", { title_pattern: "Cloud Console" });
    assert.strictEqual(found.tabs.length, 1);
    assert.strictEqual(found.tabs[0].id, 102);

    const focused = await server.handleCommand("Mod.focusTab", { tab_id: 102 });
    assert.strictEqual(focused.focused, true);

    const shot = await server.handleCommand("Mod.captureActiveTabScreenshot", { tab_id: 101, format: "png" });
    assert.match(shot.dataUrl, /^data:image\/png;base64,/);

    const evalRes = await server.handleCommand("Mod.evalInTab", { tab_id: 101, expression: "document.title" });
    assert.strictEqual(evalRes.result, "eval_ok_ISOLATED");

    const domRes = await server.handleCommand("Mod.domQuery", { tab_id: 102, selector: "h1", action: "text" });
    assert.ok(domRes.data);

    const opened = await server.handleCommand("Mod.openTab", { url: "https://news.ycombinator.com", active: true });
    assert.strictEqual(opened.id, 103);

    const nav = await server.handleCommand("Mod.navigateTab", { tab_id: 103, url: "https://example.org", wait_until: "loading" });
    assert.strictEqual(nav.url, "https://example.org");

    const reloaded = await server.handleCommand("Mod.reloadTab", { tab_id: 103, bypass_cache: true });
    assert.strictEqual(reloaded.reloaded, true);

    const closed = await server.handleCommand("Mod.closeTab", { tab_ids: [103] });
    assert.strictEqual(closed.closed, true);
    assert.deepStrictEqual(closed.tab_ids, [103]);

    assert.strictEqual(debuggerAttachCount, 0, "chrome.debugger.attach must never be called by the 10 native Mod.* methods");
  });

  test("ChromeDebuggerUpstreamTransport automatically detaches idle debuggees after inactivity timeout", async () => {
    const attached = [];
    const detached = [];
    globalThis.chrome = {
      runtime: { lastError: null },
      debugger: {
        getTargets: async () => [{ id: "t-1", tabId: 55, type: "page", title: "Test", url: "https://example.com", attached: false }],
        attach: (debuggee, _ver, cb) => {
          attached.push(debuggee);
          cb();
        },
        detach: (debuggee, cb) => {
          detached.push(debuggee);
          if (cb) cb();
        },
        sendCommand: (_debuggee, _method, _params, cb) => {
          cb({});
        },
        onEvent: { addListener: () => {} },
        onDetach: { addListener: () => {} },
      },
    };

    const { ChromeDebuggerUpstreamTransport } = await importTsModule("extension/src/transport/ChromeDebuggerUpstreamTransport.ts");
    const transport = new ChromeDebuggerUpstreamTransport({ idle_detach_timeout_ms: 40 });
    await transport.attachToTarget("t-1");
    assert.strictEqual(attached.length, 1);
    assert.strictEqual(transport.toJSON().state.attached_debuggees, 1);

    await new Promise((r) => setTimeout(r, 90));
    assert.strictEqual(detached.length, 1, "must auto-detach after idle timeout");
    assert.strictEqual(transport.toJSON().state.attached_debuggees, 0);
  });
});
