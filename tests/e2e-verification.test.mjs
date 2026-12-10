// tests/e2e-verification.test.mjs — end-to-end multi-profile verification across all 12 MCP tools and native Mod.* handlers
import test from "node:test";
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { existsSync, mkdtempSync, rmSync } from "node:fs";
import net from "node:net";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { WebSocket } from "ws";

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");

function resolveModcdpBin() {
  if (process.env.MODCDP_BIN) return process.env.MODCDP_BIN;
  const localBin = path.join(ROOT, "modcdp-mcp");
  if (existsSync(localBin)) return localBin;
  return path.join(process.env.HOME, ".local", "bin", "modcdp-mcp");
}

function getFreePort() {
  return new Promise((resolve, reject) => {
    const srv = net.createServer();
    srv.unref();
    srv.on("error", reject);
    srv.listen(0, "127.0.0.1", () => {
      const addr = srv.address();
      const port = typeof addr === "object" && addr ? addr.port : 0;
      srv.close((err) => (err ? reject(err) : resolve(port)));
    });
  });
}

async function waitForSocket(sockPath, child) {
  for (let i = 0; i < 60; i++) {
    if (child.exitCode !== null) {
      throw new Error(`modcdp-mcp exited prematurely with code ${child.exitCode}`);
    }
    try {
      await new Promise((resolve, reject) => {
        const s = net.createConnection(sockPath);
        s.on("connect", () => {
          s.end();
          resolve();
        });
        s.on("error", reject);
      });
      return;
    } catch {
      await new Promise((r) => setTimeout(r, 50));
    }
  }
  throw new Error(`Timed out waiting for socket ${sockPath}`);
}

const PNG_1X1_DATA_URL =
  "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==";

test("End-to-End Multi-Profile MCP Verification across all 12 tools, native Mod.* handlers, fan-out, ambiguity & fallback pinning", async (t) => {
  const binPath = resolveModcdpBin();
  const mainPort = await getFreePort();
  const devPort = await getFreePort();
  const sockPath = `/tmp/modcdp-e2e-v-${process.pid}.sock`;
  const tempHome = mkdtempSync(path.join(os.tmpdir(), "modcdp-e2e-home-"));

  const child = spawn(
    binPath,
    [`--main-port=${mainPort}`, `--dev-port=${devPort}`, `--socket-path=${sockPath}`],
    {
      stdio: ["pipe", "pipe", "pipe"],
      env: { ...process.env, HOME: tempHome },
    }
  );

  const pending = new Map();
  let stdoutBuffer = "";

  child.stdout.on("data", (chunk) => {
    stdoutBuffer += chunk.toString("utf8");
    const lines = stdoutBuffer.split("\n");
    stdoutBuffer = lines.pop() ?? "";

    for (const line of lines) {
      const trimmed = line.trim();
      if (!trimmed) continue;
      try {
        const msg = JSON.parse(trimmed);
        if (msg.id != null && pending.has(msg.id)) {
          const resolve = pending.get(msg.id);
          pending.delete(msg.id);
          resolve(msg);
        }
      } catch {}
    }
  });

  const sendRpc = (req) =>
    new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        pending.delete(req.id);
        reject(new Error(`RPC timeout for id=${req.id} (${req.method})`));
      }, 5000);
      pending.set(req.id, (msg) => {
        clearTimeout(timer);
        resolve(msg);
      });
      child.stdin.write(JSON.stringify(req) + "\n");
    });

  const sockets = [];
  t.after(async () => {
    for (const ws of sockets) {
      try {
        ws.close();
      } catch {}
    }
    child.stdin.end();
    if (child.exitCode === null) {
      await Promise.race([
        new Promise((r) => child.on("exit", r)),
        new Promise((r) => setTimeout(r, 1500)),
      ]);
      if (child.exitCode === null) child.kill("SIGTERM");
    }
    rmSync(sockPath, { force: true });
    rmSync(tempHome, { recursive: true, force: true });
  });

  await waitForSocket(sockPath, child);

  const callLogs = { air: [], edge: [], dev: [] };
  const closeCounts = { air: 0, edge: 0, dev: 0 };

  const connectMockExtension = (port, key, hello, activeTab, tabs) =>
    new Promise((resolve, reject) => {
      const ws = new WebSocket(`ws://127.0.0.1:${port}`);
      ws.on("close", () => {
        closeCounts[key] += 1;
      });
      ws.on("open", () => {
        ws.send(JSON.stringify(hello));
        resolve(ws);
      });
      ws.on("error", reject);
      ws.on("message", (raw) => {
        const msg = JSON.parse(raw.toString("utf8"));
        if (msg.id == null) return;
        callLogs[key].push({ method: msg.method, params: msg.params });

        // Simulate legacy missing Mod.focusTab ONLY when params.tab_id === 9999 to verify fallback slot pinning
        if (msg.method === "Mod.focusTab" && msg.params?.tab_id === 9999) {
          ws.send(
            JSON.stringify({
              id: msg.id,
              error: { code: -32601, message: "Unknown method Mod.focusTab" },
            })
          );
          return;
        }

        switch (msg.method) {
          case "Mod.getActiveTab":
            ws.send(JSON.stringify({ id: msg.id, result: activeTab }));
            break;
          case "Mod.findTabsByTitle":
            // Exact contract from extension/src/server/native_mod_handlers.ts:72
            ws.send(JSON.stringify({ id: msg.id, result: { tabs } }));
            break;
          case "Mod.focusTab":
            ws.send(JSON.stringify({ id: msg.id, result: { focused: true, tab_id: msg.params.tab_id, window_id: 1 } }));
            break;
          case "Mod.openTab":
            ws.send(
              JSON.stringify({
                id: msg.id,
                result: {
                  id: 205,
                  title: "Opened Tab",
                  url: msg.params.url,
                  windowId: 2,
                  active: Boolean(msg.params.active),
                },
              })
            );
            break;
          case "Mod.navigateTab":
            ws.send(
              JSON.stringify({
                id: msg.id,
                result: {
                  id: msg.params.tab_id,
                  title: "Navigated Example",
                  url: msg.params.url,
                  windowId: 2,
                  active: true,
                  status: msg.params.wait_until === "complete" ? "complete" : "loading",
                },
              })
            );
            break;
          case "Mod.reloadTab":
            ws.send(
              JSON.stringify({
                id: msg.id,
                result: { reloaded: true, tab_id: msg.params.tab_id, bypass_cache: Boolean(msg.params.bypass_cache) },
              })
            );
            break;
          case "Mod.closeTab":
            ws.send(
              JSON.stringify({
                id: msg.id,
                result: { closed: true, tab_ids: msg.params.tab_ids ?? [msg.params.tab_id] },
              })
            );
            break;
          case "Mod.domQuery":
            ws.send(
              JSON.stringify({
                id: msg.id,
                result: { ok: true, action: msg.params.action, selector: msg.params.selector, text: "CSP-Safe Heading" },
              })
            );
            break;
          case "Mod.evalInTab":
            ws.send(
              JSON.stringify({
                id: msg.id,
                result: { result: `Title(${msg.params.world})` },
              })
            );
            break;
          case "Mod.captureActiveTabScreenshot":
            ws.send(
              JSON.stringify({
                id: msg.id,
                result: { format: msg.params.format || "png", dataUrl: PNG_1X1_DATA_URL },
              })
            );
            break;
          case "Mod.evaluate":
            ws.send(
              JSON.stringify({
                id: msg.id,
                result: { evaluated: true, profileKey: key, expression: msg.params.expression },
              })
            );
            break;
          default:
            ws.send(
              JSON.stringify({
                id: msg.id,
                error: { code: -32601, message: `Unknown method ${msg.method}` },
              })
            );
        }
      });
    });

  // Connect 2 simultaneous profiles on mainPort + 1 on devPort
  sockets.push(
    await connectMockExtension(
      mainPort,
      "air",
      {
        type: "modcdp.reverse.hello",
        browser_tag: "main",
        instance_id: "uuid-e2e-air",
        browser_brand: "chrome",
        profile_name: "Dabbidō (everything AIR)",
        email: "air@test.local",
        session_nonce: 1001,
        ext_version: "0.2.0",
        build_hash: "e2e-air",
      },
      { id: 101, title: "GitHub AIR", url: "https://github.com/air", windowId: 1, active: true },
      [{ id: 101, title: "Kleinanzeigen AIR", url: "https://kleinanzeigen.de/air", windowId: 1, active: true }]
    )
  );

  sockets.push(
    await connectMockExtension(
      mainPort,
      "edge",
      {
        type: "modcdp.reverse.hello",
        browser_tag: "main",
        instance_id: "uuid-e2e-edge",
        browser_brand: "edge",
        profile_name: "Work Edge",
        email: "work@test.local",
        session_nonce: 1002,
        extension_version: "0.2.0",
        build_hash: "e2e-edge",
      },
      { id: 201, title: "Console Edge", url: "https://console.cloud.google.com", windowId: 2, active: true },
      [{ id: 201, title: "Kleinanzeigen Edge", url: "https://kleinanzeigen.de/edge", windowId: 2, active: true }]
    )
  );

  sockets.push(
    await connectMockExtension(
      devPort,
      "dev",
      {
        type: "modcdp.reverse.hello",
        browser_tag: "dev",
        instance_id: "uuid-e2e-dev",
        browser_brand: "chrome-dev",
        profile_name: "Daniel Dev",
        email: "daniel@test.local",
        session_nonce: 1003,
        extension_version: "0.2.0",
        build_hash: "e2e-dev",
      },
      { id: 301, title: "Linear Dev", url: "https://linear.app", windowId: 3, active: true },
      [{ id: 301, title: "Kleinanzeigen Dev", url: "https://kleinanzeigen.de/dev", windowId: 3, active: true }]
    )
  );

  // 1. initialize + initialized
  const initRes = await sendRpc({
    jsonrpc: "2.0",
    id: 1,
    method: "initialize",
    params: { protocolVersion: "2024-11-05", capabilities: {} },
  });
  assert.equal(initRes.result.serverInfo.name, "modcdp-mcp");
  child.stdin.write(JSON.stringify({ jsonrpc: "2.0", method: "notifications/initialized", params: {} }) + "\n");

  // 2. tools/list must expose all 12 tools
  const listRes = await sendRpc({ jsonrpc: "2.0", id: 2, method: "tools/list", params: {} });
  assert.equal(listRes.result.tools.length, 12);

  // 3. Wait for all 3 profiles via list_profiles
  let profiles = [];
  for (let i = 0; i < 40; i++) {
    const profRes = await sendRpc({
      jsonrpc: "2.0",
      id: 100 + i,
      method: "tools/call",
      params: { name: "list_profiles", arguments: {} },
    });
    const decoded = JSON.parse(profRes.result.content[0].text);
    profiles = decoded.profiles || [];
    if (profiles.length === 3) break;
    await new Promise((r) => setTimeout(r, 30));
  }
  assert.equal(profiles.length, 3);
  assert.deepEqual(closeCounts, { air: 0, edge: 0, dev: 0 }, "Zero cross-instance eviction when sharing mainPort");
  for (const p of profiles) {
    assert.ok(p.last_activity, `profile ${p.slot_id} must expose last_activity`);
  }
  const airMeta = profiles.find((p) => p.slot_id === "chrome:dabbido-everything-air");
  assert.equal(airMeta?.ext_version, "0.2.0");

  // 4. get_active_tab fan-out (profile: "any") returns 3 stamped tabs
  const fanActiveRes = await sendRpc({
    jsonrpc: "2.0",
    id: 3,
    method: "tools/call",
    params: { name: "get_active_tab", arguments: { profile: "any" } },
  });
  const fanActiveTabs = JSON.parse(fanActiveRes.result.content[0].text);
  assert.equal(fanActiveTabs.length, 3);
  for (const tab of fanActiveTabs) {
    assert.ok(tab.profile?.slot_id);
    assert.ok(tab.profile?.browser_brand);
  }

  // 5. get_active_tab targeted via diacritic-insensitive query ("Dabbido AIR")
  const airActiveRes = await sendRpc({
    jsonrpc: "2.0",
    id: 4,
    method: "tools/call",
    params: { name: "get_active_tab", arguments: { profile: "Dabbido AIR" } },
  });
  const airTab = JSON.parse(airActiveRes.result.content[0].text);
  assert.equal(airTab.title, "GitHub AIR");
  assert.equal(airTab.profile.slot_id, "chrome:dabbido-everything-air");

  // 6. find_tabs_by_title fan-out across all 3 profiles with { tabs: [...] } unwrapping
  const findFanRes = await sendRpc({
    jsonrpc: "2.0",
    id: 5,
    method: "tools/call",
    params: { name: "find_tabs_by_title", arguments: { title_pattern: "Kleinanzeigen" } },
  });
  const foundAll = JSON.parse(findFanRes.result.content[0].text);
  assert.equal(foundAll.length, 3);
  for (const item of foundAll) {
    assert.equal(item.tabs, undefined, `Unwrapped tab must not have nested tabs field: ${JSON.stringify(item)}`);
    assert.equal(typeof item.id, "number");
  }
  assert.deepEqual(
    foundAll.map((item) => item.profile.slot_id).sort(),
    ["chrome-dev:daniel-dev", "chrome:dabbido-everything-air", "edge:work-edge"]
  );

  // 7. find_tabs_by_title single-profile preserves { tabs: [...] } and stamps inner tab
  const findSingleRes = await sendRpc({
    jsonrpc: "2.0",
    id: 6,
    method: "tools/call",
    params: { name: "find_tabs_by_title", arguments: { title_pattern: "Kleinanzeigen", profile: "Dabbido AIR" } },
  });
  const foundSingle = JSON.parse(findSingleRes.result.content[0].text);
  assert.equal(foundSingle.profile, undefined, "Outer { tabs } wrapper must not be stamped with profile");
  assert.equal(foundSingle.tabs.length, 1);
  assert.equal(foundSingle.tabs[0].profile.slot_id, "chrome:dabbido-everything-air");

  // 8. Action tools: focus_tab, open_tab, navigate_tab, reload_tab, close_tab, dom_query, eval_in_tab, screenshot, modcdp_eval
  const focusRes = await sendRpc({
    jsonrpc: "2.0",
    id: 7,
    method: "tools/call",
    params: { name: "focus_tab", arguments: { tab_id: 101, profile: "Dabbido AIR" } },
  });
  assert.equal(JSON.parse(focusRes.result.content[0].text).focused, true);

  const openRes = await sendRpc({
    jsonrpc: "2.0",
    id: 8,
    method: "tools/call",
    params: { name: "open_tab", arguments: { url: "https://example.org", active: true, profile: "edge" } },
  });
  const openedTab = JSON.parse(openRes.result.content[0].text);
  assert.equal(openedTab.tab_id, 205);
  assert.equal(openedTab.window_id, 2);
  assert.equal(openedTab.url, "https://example.org");
  assert.equal(openedTab.profile?.slot_id, "edge:work-edge");

  const navRes = await sendRpc({
    jsonrpc: "2.0",
    id: 9,
    method: "tools/call",
    params: {
      name: "navigate_tab",
      arguments: { tab_id: 205, url: "https://example.com", wait_until: "complete", profile: "edge" },
    },
  });
  assert.equal(JSON.parse(navRes.result.content[0].text).status, "complete");

  const reloadRes = await sendRpc({
    jsonrpc: "2.0",
    id: 10,
    method: "tools/call",
    params: { name: "reload_tab", arguments: { tab_id: 205, bypass_cache: true, profile: "edge" } },
  });
  assert.equal(JSON.parse(reloadRes.result.content[0].text).bypass_cache, true);

  const closeRes = await sendRpc({
    jsonrpc: "2.0",
    id: 11,
    method: "tools/call",
    params: { name: "close_tab", arguments: { tab_ids: [205], profile: "edge" } },
  });
  assert.deepEqual(JSON.parse(closeRes.result.content[0].text).tab_ids, [205]);

  const domRes = await sendRpc({
    jsonrpc: "2.0",
    id: 12,
    method: "tools/call",
    params: { name: "dom_query", arguments: { tab_id: 101, selector: "h1", action: "text", profile: "Dabbido AIR" } },
  });
  assert.equal(JSON.parse(domRes.result.content[0].text).text, "CSP-Safe Heading");

  const evalTabRes = await sendRpc({
    jsonrpc: "2.0",
    id: 13,
    method: "tools/call",
    params: { name: "eval_in_tab", arguments: { tab_id: 101, expression: "document.title", profile: "Dabbido AIR" } },
  });
  assert.equal(JSON.parse(evalTabRes.result.content[0].text).result, "Title(ISOLATED)");

  const shotRes = await sendRpc({
    jsonrpc: "2.0",
    id: 14,
    method: "tools/call",
    params: { name: "capture_active_tab_screenshot", arguments: { format: "png", profile: "Dabbido AIR" } },
  });
  assert.equal(shotRes.result.content[0].type, "image");
  assert.equal(shotRes.result.content[0].mimeType, "image/png");

  const modEvalRes = await sendRpc({
    jsonrpc: "2.0",
    id: 15,
    method: "tools/call",
    params: { name: "modcdp_eval", arguments: { expression: "chrome.runtime.id", profile: "dev" } },
  });
  assert.equal(JSON.parse(modEvalRes.result.content[0].text).profileKey, "dev");

  // 9. AMBIGUOUS_PROFILE rejection on action tools when query matches >1 slot (must not dispatch to any extension)
  const countsBeforeAmbig = {
    air: callLogs.air.length,
    edge: callLogs.edge.length,
    dev: callLogs.dev.length,
  };
  for (const [idx, call] of [
    ["focus_tab", { tab_id: 101, profile: "any" }],
    ["open_tab", { url: "https://example.org", profile: "main" }],
    ["eval_in_tab", { tab_id: 101, expression: "1+1", profile: "any" }],
    ["dom_query", { tab_id: 101, selector: "h1", profile: "main" }],
  ].entries()) {
    const [toolName, toolArgs] = call;
    const ambigRes = await sendRpc({
      jsonrpc: "2.0",
      id: 20 + idx,
      method: "tools/call",
      params: { name: toolName, arguments: toolArgs },
    });
    assert.equal(ambigRes.result.isError, true, `${toolName} should fail on ambiguous target`);
    assert.match(ambigRes.result.content[0].text, /AMBIGUOUS_PROFILE/);
  }
  assert.deepEqual(
    { air: callLogs.air.length, edge: callLogs.edge.length, dev: callLogs.dev.length },
    countsBeforeAmbig,
    "Ambiguous action calls must be rejected before dispatching to any extension WebSocket"
  );

  // 10. FallbackExpression slot pinning: when AIR returns -32601 on Mod.focusTab(9999), fallback runs ONLY on AIR
  const edgeEvalBefore = callLogs.edge.filter((c) => c.method === "Mod.evaluate").length;
  const devEvalBefore = callLogs.dev.filter((c) => c.method === "Mod.evaluate").length;
  const fbRes = await sendRpc({
    jsonrpc: "2.0",
    id: 30,
    method: "tools/call",
    params: { name: "focus_tab", arguments: { tab_id: 9999, profile: "Dabbido AIR" } },
  });
  assert.equal(JSON.parse(fbRes.result.content[0].text).profileKey, "air");
  assert.equal(callLogs.edge.filter((c) => c.method === "Mod.evaluate").length, edgeEvalBefore);
  assert.equal(callLogs.dev.filter((c) => c.method === "Mod.evaluate").length, devEvalBefore);

  // 11. PROFILE_NOT_FOUND when querying unknown profile while profiles are connected
  const notFoundRes = await sendRpc({
    jsonrpc: "2.0",
    id: 31,
    method: "tools/call",
    params: { name: "get_active_tab", arguments: { profile: "firefox" } },
  });
  assert.equal(notFoundRes.result.isError, true);
  assert.match(notFoundRes.result.content[0].text, /PROFILE_NOT_FOUND/);

  // 12. BROWSER_UNAVAILABLE once all extension connections close
  for (const ws of sockets) {
    ws.close();
  }
  let unavailRes;
  for (let i = 0; i < 40; i++) {
    unavailRes = await sendRpc({
      jsonrpc: "2.0",
      id: 200 + i,
      method: "tools/call",
      params: { name: "get_active_tab", arguments: { profile: "any" } },
    });
    if (unavailRes.result.isError && /BROWSER_UNAVAILABLE/.test(unavailRes.result.content[0].text)) {
      break;
    }
    await new Promise((r) => setTimeout(r, 30));
  }
  assert.equal(unavailRes.result.isError, true);
  assert.match(unavailRes.result.content[0].text, /BROWSER_UNAVAILABLE/);
});
