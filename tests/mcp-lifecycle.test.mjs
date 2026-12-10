// tests/mcp-lifecycle.test.mjs — MCP stdio lifecycle, 12-tool schema verification, list_profiles, diacritic targeting & AMBIGUOUS_PROFILE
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
  throw new Error(`Timed out waiting for embedded broker socket ${sockPath}`);
}

test("MCP server lifecycle: initialize, 12-tool schema, list_profiles, diacritic profile targeting, and AMBIGUOUS_PROFILE", async (t) => {
  const binPath = resolveModcdpBin();
  const mainPort = await getFreePort();
  const devPort = await getFreePort();
  const sockPath = `/tmp/modcdp-e2e-mcp-${process.pid}.sock`;
  const tempHome = mkdtempSync(path.join(os.tmpdir(), "modcdp-mcp-home-"));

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
      } catch {
        // Ignore non-JSON lines
      }
    }
  });

  const sendRpc = (req) =>
    new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        pending.delete(req.id);
        reject(new Error(`RPC timeout waiting for id=${req.id} (${req.method})`));
      }, 5000);
      pending.set(req.id, (msg) => {
        clearTimeout(timer);
        resolve(msg);
      });
      child.stdin.write(JSON.stringify(req) + "\n");
    });

  let airWs;
  let devWs;
  t.after(async () => {
    try {
      airWs?.close();
    } catch {}
    try {
      devWs?.close();
    } catch {}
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

  airWs = new WebSocket(`ws://127.0.0.1:${mainPort}`);
  await new Promise((r) => airWs.on("open", r));
  airWs.send(
    JSON.stringify({
      type: "modcdp.reverse.hello",
      browser_tag: "main",
      instance_id: "uuid-mcp-air",
      browser_brand: "chrome",
      profile_name: "Dabbidō (everything AIR)",
      email: "air@test.local",
      extension_version: "0.2.0",
      session_nonce: Date.now(),
      build_hash: "test-hash",
    })
  );
  airWs.on("message", (raw) => {
    const msg = JSON.parse(raw.toString("utf8"));
    if (msg.method === "Mod.getActiveTab") {
      airWs.send(
        JSON.stringify({
          id: msg.id,
          result: { id: 42, title: "Test Active Tab", url: "https://example.com", windowId: 1, active: true },
        })
      );
    }
  });

  devWs = new WebSocket(`ws://127.0.0.1:${devPort}`);
  await new Promise((r) => devWs.on("open", r));
  devWs.send(
    JSON.stringify({
      type: "modcdp.reverse.hello",
      browser_tag: "dev",
      instance_id: "uuid-mcp-dev",
      browser_brand: "chrome-dev",
      profile_name: "Daniel Dev",
      email: "daniel@test.local",
      extension_version: "0.2.0",
      session_nonce: Date.now() + 1,
      build_hash: "test-hash",
    })
  );
  devWs.on("message", (raw) => {
    const msg = JSON.parse(raw.toString("utf8"));
    if (msg.method === "Mod.getActiveTab") {
      devWs.send(
        JSON.stringify({
          id: msg.id,
          result: { id: 84, title: "Dev Active Tab", url: "https://dev.example.com", windowId: 2, active: true },
        })
      );
    }
  });

  // 1. Initialize
  const initRes = await sendRpc({
    jsonrpc: "2.0",
    id: 1,
    method: "initialize",
    params: {
      protocolVersion: "2024-11-05",
      capabilities: {},
      clientInfo: { name: "test-harness", version: "1.0.0" },
    },
  });
  assert.equal(initRes.result.protocolVersion, "2024-11-05");
  assert.ok(initRes.result.capabilities.tools);
  assert.equal(initRes.result.serverInfo.name, "modcdp-mcp");

  // 2. Initialized notification
  child.stdin.write(JSON.stringify({ jsonrpc: "2.0", method: "notifications/initialized", params: {} }) + "\n");

  // 3. Tools list — all 12 tools with flexible profile/browser strings (no 3-value enum lock)
  const listRes = await sendRpc({ jsonrpc: "2.0", id: 2, method: "tools/list", params: {} });
  const toolsByName = new Map(listRes.result.tools.map((tool) => [tool.name, tool]));
  assert.equal(toolsByName.size, 12);
  for (const name of [
    "list_profiles",
    "get_active_tab",
    "find_tabs_by_title",
    "focus_tab",
    "eval_in_tab",
    "capture_active_tab_screenshot",
    "open_tab",
    "navigate_tab",
    "reload_tab",
    "close_tab",
    "dom_query",
    "modcdp_eval",
  ]) {
    assert.ok(toolsByName.has(name), `Missing tool ${name}`);
    if (name !== "list_profiles") {
      const props = toolsByName.get(name).inputSchema.properties;
      assert.ok(props.profile, `${name} missing 'profile' property`);
      assert.equal(props.profile.enum, undefined, `${name} 'profile' must not be enum-locked`);
      assert.ok(props.browser, `${name} missing backward-compatible 'browser' property`);
      assert.equal(props.browser.enum, undefined, `${name} 'browser' must not be enum-locked`);
    }
  }

  // Wait until both profiles are registered
  let profiles = [];
  for (let i = 0; i < 40; i++) {
    const profRes = await sendRpc({
      jsonrpc: "2.0",
      id: 100 + i,
      method: "tools/call",
      params: { name: "list_profiles", arguments: {} },
    });
    const parsed = JSON.parse(profRes.result.content[0].text);
    profiles = parsed.profiles || [];
    if (profiles.length === 2) break;
    await new Promise((r) => setTimeout(r, 30));
  }
  assert.equal(profiles.length, 2);

  // 4. Diacritic-insensitive profile targeting ("Dabbido AIR" -> "Dabbidō (everything AIR)")
  const callRes = await sendRpc({
    jsonrpc: "2.0",
    id: 3,
    method: "tools/call",
    params: {
      name: "get_active_tab",
      arguments: { profile: "Dabbido AIR" },
    },
  });
  assert.equal(callRes.result.content[0].type, "text");
  const tabInfo = JSON.parse(callRes.result.content[0].text);
  assert.equal(tabInfo.title, "Test Active Tab");
  assert.equal(tabInfo.profile.slot_id, "chrome:dabbido-everything-air");

  // 5. Backward-compatible browser="main" alias still works when unique on main port
  const compatRes = await sendRpc({
    jsonrpc: "2.0",
    id: 4,
    method: "tools/call",
    params: {
      name: "get_active_tab",
      arguments: { browser: "main" },
    },
  });
  assert.equal(JSON.parse(compatRes.result.content[0].text).title, "Test Active Tab");

  // 6. Action tool with profile="any" when 2 profiles connected rejects with AMBIGUOUS_PROFILE
  const ambigRes = await sendRpc({
    jsonrpc: "2.0",
    id: 5,
    method: "tools/call",
    params: {
      name: "open_tab",
      arguments: { url: "https://example.org", profile: "any" },
    },
  });
  assert.equal(ambigRes.result.isError, true);
  assert.match(ambigRes.result.content[0].text, /AMBIGUOUS_PROFILE/);
});

test("modcdp-mcp --help exits 0 cleanly without hanging on stdin", async () => {
  const binPath = resolveModcdpBin();
  const helpChild = spawn(binPath, ["--help"], {
    stdio: ["pipe", "pipe", "pipe"],
  });
  let out = "";
  helpChild.stdout.on("data", (d) => (out += d.toString()));
  helpChild.stderr.on("data", (d) => (out += d.toString()));
  const code = await Promise.race([
    new Promise((resolve) => helpChild.on("exit", (c) => resolve(c))),
    new Promise((_, reject) => setTimeout(() => reject(new Error("--help hung instead of exiting")), 2000)),
  ]);
  assert.equal(code, 0);
  assert.match(out, /socket-path/);
});
