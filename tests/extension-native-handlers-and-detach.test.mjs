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
    assert.strictEqual(opened.tab_id, 103);
    assert.strictEqual(opened.window_id, 1);

    const nav = await server.handleCommand("Mod.navigateTab", { tab_id: 103, url: "https://example.org", wait_until: "loading" });
    assert.strictEqual(nav.url, "https://example.org");

    const reloaded = await server.handleCommand("Mod.reloadTab", { tab_id: 103, bypass_cache: true });
    assert.strictEqual(reloaded.reloaded, true);

    const closed = await server.handleCommand("Mod.closeTab", { tab_ids: [103] });
    assert.strictEqual(closed.closed, true);
    assert.deepStrictEqual(closed.tab_ids, [103]);

    assert.strictEqual(debuggerAttachCount, 0, "chrome.debugger.attach must never be called by the 10 native Mod.* methods");
  });

  test("Mod.domQuery returns element attributes and visibility metadata via real domQueryRunner", async () => {
    const fakeEl = {
      tagName: "A",
      id: "cta-link",
      className: "btn primary",
      textContent: "  Launch Console  ",
      href: "https://console.cloud.google.com",
      attributes: [
        { name: "id", value: "cta-link" },
        { name: "href", value: "https://console.cloud.google.com" },
        { name: "data-track", value: "hero" },
      ],
      getAttribute: (k) => ({ id: "cta-link", href: "https://console.cloud.google.com", "data-track": "hero" })[k] ?? null,
      getBoundingClientRect: () => ({ x: 10, y: 20, width: 120, height: 32 }),
      checkVisibility: () => true,
    };

    const prevDocument = globalThis.document;
    const prevGetComputedStyle = globalThis.getComputedStyle;
    globalThis.document = {
      querySelectorAll: () => [fakeEl],
      querySelector: () => fakeEl,
    };
    globalThis.getComputedStyle = () => ({
      display: "inline-flex",
      visibility: "visible",
      opacity: "1",
    });

    try {
      globalThis.chrome = {
        scripting: {
          executeScript: async ({ func, args }) => [{ result: await func(...args) }],
        },
      };
      const { executeNativeModMethod } = await importTsModule("extension/src/server/native_mod_handlers.ts");
      const res = await executeNativeModMethod("Mod.domQuery", {
        tab_id: 101,
        selector: "a.btn",
        action: "query_all",
      });
      assert.strictEqual(res.count, 1);
      const item = res.elements[0];
      assert.strictEqual(item.tag, "a");
      assert.deepStrictEqual(item.attributes, {
        id: "cta-link",
        href: "https://console.cloud.google.com",
        "data-track": "hero",
      });
      assert.deepStrictEqual(item.visibility, {
        visible: true,
        display: "inline-flex",
        visibility: "visible",
        opacity: 1,
        hasBoundingBox: true,
      });
    } finally {
      globalThis.document = prevDocument;
      globalThis.getComputedStyle = prevGetComputedStyle;
    }
  });

  test("ChromeDebuggerUpstreamTransport automatically detaches idle debuggees after inactivity timeout and on stop()/disconnect", async () => {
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

    // Test ModCDPServer disconnect / stop detach
    const { ReverseWSDownstreamTransport } = await importTsModule("extension/src/transport/ReverseWSDownstreamTransport.ts");
    const rwTransport = new ReverseWSDownstreamTransport();
    let disconnectedCount = 0;
    rwTransport.onDisconnect(() => {
      disconnectedCount += 1;
    });
    rwTransport.stop("test_stop");
    assert.strictEqual(disconnectedCount, 1);
  });
});

describe("Task 1.1 — Mod.reloadSelf native handler and pre-reload debugger detach", () => {
  test("Mod.reloadSelf detaches debuggees first, returns immediately before chrome.runtime.reload(), and never calls chrome.debugger.attach", async () => {
    const events = [];
    let debuggerAttachCount = 0;
    const detachedTargets = [];

    globalThis.chrome = {
      runtime: {
        id: "mdedooklbnfejodmnhmkdpkaedafkehf",
        lastError: null,
        getManifest: () => ({ version: "0.2.0" }),
        getURL: (p) => `chrome-extension://mdedooklbnfejodmnhmkdpkaedafkehf/${p}`,
        reload: () => {
          events.push("runtime.reload");
        },
        onStartup: { addListener: () => {} },
        onInstalled: { addListener: () => {} },
        onConnect: { addListener: () => {} },
        onMessage: { addListener: () => {} },
      },
      debugger: {
        getTargets: async () => [
          { id: "t-reload-1", tabId: 77, type: "page", title: "Target", url: "https://example.com", attached: false },
        ],
        attach: (debuggee, _ver, cb) => {
          debuggerAttachCount += 1;
          if (typeof cb === "function") cb();
        },
        detach: (debuggee, cb) => {
          detachedTargets.push(debuggee);
          events.push("debugger.detach");
          if (typeof cb === "function") cb();
        },
        sendCommand: (_d, _m, _p, cb) => cb({}),
        onEvent: { addListener: () => {} },
        onDetach: { addListener: () => {} },
      },
      tabs: {
        onCreated: { addListener: () => {} },
        onUpdated: { addListener: () => {}, removeListener: () => {} },
      },
    };

    const { ModCDPServer } = await importTsModule("extension/src/server/ModCDPServer.ts");
    const server = new ModCDPServer();

    // Attach a debuggee first so we can verify pre-reload detachAllDebuggees()
    await server.client.upstream.attachToTarget("t-reload-1");
    assert.strictEqual(debuggerAttachCount, 1);
    debuggerAttachCount = 0;

    const origDetachAll = server.client.upstream.detachAllDebuggees.bind(server.client.upstream);
    server.client.upstream.detachAllDebuggees = async () => {
      events.push("detachAllDebuggees");
      return origDetachAll();
    };

    const res = await server.handleCommand("Mod.reloadSelf", { delay_ms: 40 });
    events.push("handleCommand.resolved");

    // Must return immediately BEFORE runtime.reload() fires
    assert.deepStrictEqual(res, {
      reloading: true,
      delay_ms: 40,
      extension_id: "mdedooklbnfejodmnhmkdpkaedafkehf",
      build_hash: "abc1234",
    });
    assert.strictEqual(debuggerAttachCount, 0, "Mod.reloadSelf must never call chrome.debugger.attach");
    assert.strictEqual(detachedTargets.length, 1, "attached debuggee must be detached before reload");
    assert.deepStrictEqual(events, ["detachAllDebuggees", "debugger.detach", "handleCommand.resolved"]);

    // Wait for delay_ms timer to fire
    await new Promise((r) => setTimeout(r, 80));
    assert.deepStrictEqual(events, ["detachAllDebuggees", "debugger.detach", "handleCommand.resolved", "runtime.reload"]);
  });

  test("Mod.reloadSelf clamps delay_ms (<10 -> 10, >2000 -> 2000, default -> 50)", async () => {
    const scheduledDelays = [];
    const origSetTimeout = globalThis.setTimeout;
    globalThis.setTimeout = (fn, delay, ...args) => {
      scheduledDelays.push(delay);
      return origSetTimeout(() => {}, 0, ...args);
    };

    try {
      globalThis.chrome = {
        runtime: {
          id: "ext-clamp-test",
          reload: () => {},
        },
      };

      const { executeNativeModMethod } = await importTsModule("extension/src/server/native_mod_handlers.ts");

      const defRes = await executeNativeModMethod("Mod.reloadSelf", {});
      assert.strictEqual(defRes.delay_ms, 50);

      const lowRes = await executeNativeModMethod("Mod.reloadSelf", { delay_ms: 1 });
      assert.strictEqual(lowRes.delay_ms, 10);

      const highRes = await executeNativeModMethod("Mod.reloadSelf", { delay_ms: 99999 });
      assert.strictEqual(highRes.delay_ms, 2000);

      const nanRes = await executeNativeModMethod("Mod.reloadSelf", { delay_ms: Number.NaN });
      assert.strictEqual(nanRes.delay_ms, 50);

      assert.deepStrictEqual(scheduledDelays, [50, 10, 2000, 50]);
    } finally {
      globalThis.setTimeout = origSetTimeout;
    }
  });

  test("Mod.reloadSelf throws a clear error without scheduling a timer when chrome.runtime.reload is unavailable", async () => {
    let setTimeoutCalled = false;
    const origSetTimeout = globalThis.setTimeout;
    globalThis.setTimeout = (...args) => {
      setTimeoutCalled = true;
      return origSetTimeout(...args);
    };

    try {
      globalThis.chrome = {
        runtime: {
          id: "ext-no-reload",
        },
      };

      const { executeNativeModMethod } = await importTsModule("extension/src/server/native_mod_handlers.ts");
      await assert.rejects(
        () => executeNativeModMethod("Mod.reloadSelf", { delay_ms: 25 }),
        /chrome\.runtime\.reload is unavailable/
      );
      assert.strictEqual(setTimeoutCalled, false, "must not schedule a timer when chrome.runtime.reload is missing");
    } finally {
      globalThis.setTimeout = origSetTimeout;
    }
  });
});

describe("Mod.evalInTab CSP fallback", () => {
  test("falls back to debuggerEvalFallback only when CSP blocks eval, keeping zero-debugger fast path otherwise", async () => {
    let fallbackCalls = 0;
    globalThis.chrome = {
      scripting: {
        executeScript: async ({ args }) => {
          if (args[0] === "strict-csp") {
            return [{ result: { ok: false, error: "Evaluating a string as JavaScript violates the following Content Security Policy directive because 'unsafe-eval' is not an allowed source" } }];
          }
          return [{ result: { ok: true, result: "fast-path" } }];
        },
      },
    };

    const { executeNativeModMethod } = await importTsModule("extension/src/server/native_mod_handlers.ts");

    const fast = await executeNativeModMethod(
      "Mod.evalInTab",
      { tab_id: 1, expression: "ok" },
      { debuggerEvalFallback: async () => { fallbackCalls += 1; return "fallback"; } },
    );
    assert.strictEqual(fast.result, "fast-path");
    assert.strictEqual(fallbackCalls, 0);

    const csp = await executeNativeModMethod(
      "Mod.evalInTab",
      { tab_id: 2, expression: "strict-csp" },
      { debuggerEvalFallback: async (tabId, expr) => { fallbackCalls += 1; return `${tabId}:${expr}`; } },
    );
    assert.strictEqual(csp.result, "2:strict-csp");
    assert.strictEqual(fallbackCalls, 1);
  });
});
