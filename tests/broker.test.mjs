// tests/broker.test.mjs — tests broker multi-profile WS connections, nonce superseding, Local State correlation, and IPC routing
import test from "node:test";
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import net from "node:net";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { WebSocket } from "ws";

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
let sockSeq = 0;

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

function sendIpc(sockPath, req) {
  return new Promise((resolve, reject) => {
    const client = net.createConnection(sockPath, () => {
      client.write(JSON.stringify(req) + "\n");
    });
    let buf = "";
    client.on("data", (chunk) => {
      buf += chunk.toString("utf8");
      const idx = buf.indexOf("\n");
      if (idx >= 0) {
        const line = buf.slice(0, idx).trim();
        client.end();
        try {
          resolve(JSON.parse(line));
        } catch (err) {
          reject(err);
        }
      }
    });
    client.on("error", reject);
  });
}

async function waitForSocket(sockPath, child) {
  for (let i = 0; i < 60; i++) {
    if (child.exitCode !== null) {
      throw new Error(`Broker exited prematurely with code ${child.exitCode}`);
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
  throw new Error(`Timed out waiting for broker Unix socket ${sockPath}`);
}

async function waitForProfiles(sockPath, expectedCount) {
  for (let i = 0; i < 60; i++) {
    const resp = await sendIpc(sockPath, { action: "list_profiles" });
    if (Array.isArray(resp.profiles) && resp.profiles.length === expectedCount) {
      return resp.profiles;
    }
    await new Promise((r) => setTimeout(r, 30));
  }
  const last = await sendIpc(sockPath, { action: "list_profiles" });
  throw new Error(`Timed out waiting for ${expectedCount} profiles, got: ${JSON.stringify(last)}`);
}

async function startIsolatedBroker(t) {
  const binPath = resolveModcdpBin();
  const mainPort = await getFreePort();
  const devPort = await getFreePort();
  const sockPath = `/tmp/modcdp-e2e-b-${process.pid}-${++sockSeq}.sock`;
  const tempHome = mkdtempSync(path.join(os.tmpdir(), "modcdp-broker-home-"));

  const child = spawn(
    binPath,
    ["broker", `--main-port=${mainPort}`, `--dev-port=${devPort}`, `--socket-path=${sockPath}`],
    {
      stdio: ["pipe", "pipe", "pipe"],
      env: { ...process.env, HOME: tempHome, XDG_CONFIG_HOME: path.join(tempHome, ".config") },
    }
  );

  let logs = "";
  child.stdout.on("data", (d) => {
    logs += d.toString();
  });
  child.stderr.on("data", (d) => {
    logs += d.toString();
  });

  t.after(async () => {
    if (child.exitCode === null) {
      child.kill("SIGTERM");
      await new Promise((r) => child.on("exit", r));
    }
    rmSync(sockPath, { force: true });
    rmSync(tempHome, { recursive: true, force: true });
  });

  await waitForSocket(sockPath, child);
  return { child, mainPort, devPort, sockPath, tempHome, getLogs: () => logs };
}

function connectProfileWS(port, helloPayload, onCommand) {
  return new Promise((resolve, reject) => {
    const ws = new WebSocket(`ws://127.0.0.1:${port}`);
    const closes = [];
    ws.on("close", (code, reasonBuf) => {
      closes.push({ code, reason: reasonBuf.toString("utf8") });
    });
    ws.on("message", (raw) => {
      const msg = JSON.parse(raw.toString("utf8"));
      if (onCommand && msg.id != null) {
        onCommand(ws, msg);
      }
    });
    ws.on("open", () => {
      ws.send(JSON.stringify(helloPayload));
      resolve({ ws, closes });
    });
    ws.on("error", reject);
  });
}

test("Broker --socket-path/--main-port/--dev-port multi-profile connections, nonce superseding, 1008 stale rejection, fan-out & ambiguity", async (t) => {
  const { mainPort, devPort, sockPath, getLogs } = await startIsolatedBroker(t);
  const openSockets = [];
  t.after(() => {
    for (const s of openSockets) {
      try {
        s.close();
      } catch {}
    }
  });

  const makeResponder = (profileTag, tabs) => (ws, msg) => {
    if (msg.method === "Mod.findTabsByTitle") {
      ws.send(JSON.stringify({ id: msg.id, result: { tabs } }));
    } else if (msg.method === "Mod.getActiveTab") {
      ws.send(JSON.stringify({ id: msg.id, result: tabs[0] }));
    } else if (msg.method === "Mod.focusTab") {
      ws.send(JSON.stringify({ id: msg.id, result: { focused: true, profileTag, tab_id: msg.params?.tab_id } }));
    }
  };

  // Connect 3 simultaneous profiles on mainPort and 1 on devPort
  const pAir = await connectProfileWS(
    mainPort,
    {
      type: "modcdp.reverse.hello",
      browser_tag: "main",
      instance_id: "uuid-air-1111",
      browser_brand: "chrome",
      profile_name: "Dabbidō (everything AIR)",
      email: "air@test.local",
      session_nonce: 1000,
      extension_version: "0.2.0",
      build_hash: "e2e-hash",
    },
    makeResponder("air", [
      { id: 101, title: "GitHub PR #101", url: "https://github.com/101", windowId: 1, active: true },
      { id: 102, title: "GitHub PR #102", url: "https://github.com/102", windowId: 1, active: false },
    ])
  );
  openSockets.push(pAir.ws);

  const p0x = await connectProfileWS(
    mainPort,
    {
      type: "modcdp.reverse.hello",
      browser_tag: "main",
      instance_id: "uuid-0x-2222",
      browser_brand: "chrome",
      profile_name: "0x (dawgctor2.0)",
      email: "0x@test.local",
      session_nonce: 2000,
      extension_version: "0.2.0",
    },
    makeResponder("0x", [
      { id: 201, title: "GitHub PR #201", url: "https://github.com/201", windowId: 2, active: true },
    ])
  );
  openSockets.push(p0x.ws);

  const pEdge = await connectProfileWS(
    mainPort,
    {
      type: "modcdp.reverse.hello",
      browser_tag: "main",
      instance_id: "uuid-edge-3333",
      browser_brand: "edge",
      profile_name: "Work Edge",
      email: "work@test.local",
      session_nonce: 3000,
      extension_version: "0.2.0",
    },
    makeResponder("edge", [
      { id: 301, title: "GitHub Edge #301", url: "https://github.com/301", windowId: 3, active: true },
    ])
  );
  openSockets.push(pEdge.ws);

  const pDev = await connectProfileWS(
    devPort,
    {
      type: "modcdp.reverse.hello",
      browser_tag: "dev",
      instance_id: "uuid-dev-4444",
      browser_brand: "chrome-dev",
      profile_name: "Daniel Dev",
      email: "daniel@test.local",
      session_nonce: 4000,
      extension_version: "0.2.0",
    },
    makeResponder("dev", [
      { id: 401, title: "Linear Dev #401", url: "https://linear.app/401", windowId: 4, active: true },
    ])
  );
  openSockets.push(pDev.ws);

  const profiles = await waitForProfiles(sockPath, 4);
  assert.equal(profiles.length, 4);
  assert.equal(pAir.closes.length, 0);
  assert.equal(p0x.closes.length, 0);
  assert.equal(pEdge.closes.length, 0);
  assert.equal(pDev.closes.length, 0);
  assert.ok(!getLogs().includes("superseded"), "Must have zero superseded evictions across distinct instance_ids");

  // Backward-compatible status action reports main + dev READY and profiles list
  const status = await sendIpc(sockPath, { action: "status" });
  assert.equal(status.main.state, "READY");
  assert.equal(status.dev.state, "READY");
  assert.equal(status.profiles.length, 4);

  // Stale nonce (<= 1000) for same instance_id must be rejected with 1008 stale_nonce without disturbing pAir
  const staleClosePromise = new Promise((resolve) => {
    const staleWs = new WebSocket(`ws://127.0.0.1:${mainPort}`);
    staleWs.on("open", () => {
      staleWs.send(
        JSON.stringify({
          type: "modcdp.reverse.hello",
          browser_tag: "main",
          instance_id: "uuid-air-1111",
          browser_brand: "chrome",
          profile_name: "Dabbidō (everything AIR)",
          session_nonce: 999,
        })
      );
    });
    staleWs.on("close", (code, reasonBuf) => resolve({ code, reason: reasonBuf.toString("utf8") }));
  });
  const staleClose = await staleClosePromise;
  assert.equal(staleClose.code, 1008);
  assert.equal(staleClose.reason, "stale_nonce");
  assert.equal(pAir.closes.length, 0, "Active slot must not be disturbed by stale_nonce reconnect");

  // Newer nonce (> 1000) for same instance_id supersedes ONLY pAir (1001 "superseded")
  const pAirOldClosed = new Promise((resolve) => {
    pAir.ws.once("close", (code, reasonBuf) => resolve({ code, reason: reasonBuf.toString("utf8") }));
  });
  const pAirNew = await connectProfileWS(
    mainPort,
    {
      type: "modcdp.reverse.hello",
      browser_tag: "main",
      instance_id: "uuid-air-1111",
      browser_brand: "chrome",
      profile_name: "Dabbidō (everything AIR)",
      email: "air@test.local",
      session_nonce: 1005,
      extension_version: "0.2.0",
    },
    makeResponder("air-new", [
      { id: 101, title: "GitHub PR #101", url: "https://github.com/101", windowId: 1, active: true },
      { id: 102, title: "GitHub PR #102", url: "https://github.com/102", windowId: 1, active: false },
    ])
  );
  openSockets.push(pAirNew.ws);

  const oldCloseInfo = await pAirOldClosed;
  assert.equal(oldCloseInfo.code, 1001);
  assert.equal(oldCloseInfo.reason, "superseded");
  await new Promise((r) => setTimeout(r, 40));
  assert.equal(p0x.closes.length, 0, "p0x must remain open during pAir superseding");
  assert.equal(pEdge.closes.length, 0, "pEdge must remain open during pAir superseding");
  assert.equal(pDev.closes.length, 0, "pDev must remain open during pAir superseding");

  // Discovery fan-out with { tabs: [...] } native response shape unwraps and stamps every tab
  const fanOut = await sendIpc(sockPath, {
    action: "send",
    browser: "any",
    method: "Mod.findTabsByTitle",
    params: { title_pattern: ".*" },
  });
  assert.ok(Array.isArray(fanOut.result), `Expected array result from fan-out, got: ${JSON.stringify(fanOut)}`);
  assert.equal(fanOut.result.length, 5);
  for (const tab of fanOut.result) {
    assert.equal(tab.tabs, undefined, `Fan-out tab must be unwrapped from { tabs }: ${JSON.stringify(tab)}`);
    assert.equal(typeof tab.id, "number");
    assert.ok(tab.profile?.slot_id, `Expected stamped profile.slot_id on tab: ${JSON.stringify(tab)}`);
    assert.ok(tab.profile?.browser_brand, `Expected stamped profile.browser_brand on tab: ${JSON.stringify(tab)}`);
  }

  // Action tool with ambiguous query ("any" or "main") rejects with AMBIGUOUS_PROFILE
  const ambigAny = await sendIpc(sockPath, {
    action: "send",
    browser: "any",
    method: "Mod.focusTab",
    params: { tab_id: 101 },
  });
  assert.equal(ambigAny.error?.code, "AMBIGUOUS_PROFILE");

  const ambigMain = await sendIpc(sockPath, {
    action: "send",
    browser: "main",
    method: "Mod.focusTab",
    params: { tab_id: 101 },
  });
  assert.equal(ambigMain.error?.code, "AMBIGUOUS_PROFILE");

  // Diacritic-insensitive targeting ("Dabbido AIR") resolves to the superseded AIR slot
  const focused = await sendIpc(sockPath, {
    action: "send",
    browser: "Dabbido AIR",
    method: "Mod.focusTab",
    params: { tab_id: 101 },
  });
  assert.equal(focused.resolved_slot_id, "chrome:dabbido-everything-air");
  assert.equal(focused.result?.focused, true);
  assert.equal(focused.result?.profileTag, "air-new");
});

test("Broker legacy handshake without instance_id falls back to legacy:<portTag>", async (t) => {
  const { mainPort, devPort, sockPath } = await startIsolatedBroker(t);

  const mainConn = await connectProfileWS(
    mainPort,
    {
      type: "hello",
      browser_tag: "main",
      extension_version: "0.2.0",
      session_nonce: 1001,
      build_hash: "hash-main",
    },
    (ws, msg) => {
      if (msg.method === "Mod.getActiveTab") {
        ws.send(JSON.stringify({ id: msg.id, result: { id: 101, title: "Legacy Main Tab", url: "https://github.com/test", active: true } }));
      }
    }
  );
  const devConn = await connectProfileWS(devPort, {
    type: "hello",
    browser_tag: "dev",
    extension_version: "0.2.0",
    session_nonce: 2001,
    build_hash: "hash-dev",
  });

  t.after(() => {
    mainConn.ws.close();
    devConn.ws.close();
  });

  const profiles = await waitForProfiles(sockPath, 2);
  const instanceIds = profiles.map((p) => p.instance_id).sort();
  assert.deepEqual(instanceIds, ["legacy:dev", "legacy:main"]);

  const status = await sendIpc(sockPath, { action: "status" });
  assert.equal(status.main.state, "READY");
  assert.equal(status.dev.state, "READY");

  const mainRes = await sendIpc(sockPath, {
    action: "send",
    browser: "main",
    method: "Mod.getActiveTab",
    params: {},
  });
  assert.equal(mainRes.result.title, "Legacy Main Tab");
  assert.equal(mainRes.result.profile.instance_id, "legacy:main");
});

test("Broker correlates instance_id via Local State and Local Extension Settings LevelDB on disk", async (t) => {
  const { mainPort, sockPath, tempHome } = await startIsolatedBroker(t);

  const chromeRoot =
    process.platform === "darwin"
      ? path.join(tempHome, "Library", "Application Support", "Google", "Chrome")
      : path.join(tempHome, ".config", "google-chrome");
  const extSettingsDir = path.join(chromeRoot, "Profile 19", "Local Extension Settings", "mdedooklbnfejodmnhmkdpkaedafkehf");
  mkdirSync(extSettingsDir, { recursive: true });
  writeFileSync(
    path.join(chromeRoot, "Local State"),
    JSON.stringify({
      profile: {
        info_cache: {
          "Profile 19": {
            name: "0x (dawgctor2.0)",
            gaia_name: "0x",
            user_name: "0xdawgol@test.local",
            gaia_id: "9988776655",
          },
        },
      },
    })
  );
  writeFileSync(path.join(extSettingsDir, "000003.log"), "binary-leveldb-prefix-uuid-disk-corr-19-suffix");

  const conn = await connectProfileWS(mainPort, {
    type: "modcdp.reverse.hello",
    browser_tag: "main",
    browser_brand: "chrome",
    instance_id: "uuid-disk-corr-19",
    session_nonce: 5000,
  });
  t.after(() => conn.ws.close());

  const profiles = await waitForProfiles(sockPath, 1);
  assert.equal(profiles[0].profile_dir, "Profile 19");
  assert.equal(profiles[0].profile_name, "0x (dawgctor2.0)");
  assert.equal(profiles[0].email, "0xdawgol@test.local");
  assert.equal(profiles[0].slot_id, "chrome:0x-dawgctor2-0");
});

test("Broker maintains 3 simultaneous v0.2.0 profiles idle with zero eviction or log churn", async (t) => {
  const { mainPort, sockPath, getLogs } = await startIsolatedBroker(t);
  const conns = [];
  for (const [idx, name] of ["Idle AIR", "Idle Work", "Idle Dev"].entries()) {
    const c = await connectProfileWS(mainPort, {
      type: "modcdp.reverse.hello",
      browser_tag: "main",
      browser_brand: idx === 2 ? "edge" : "chrome",
      instance_id: `uuid-idle-${idx}`,
      profile_name: name,
      ext_version: "0.2.0",
      build_hash: "idle-hash",
      session_nonce: 6000 + idx,
    });
    conns.push(c);
    t.after(() => c.ws.close());
  }

  const profiles = await waitForProfiles(sockPath, 3);
  for (const p of profiles) {
    assert.equal(p.ext_version, "0.2.0");
    assert.ok(!Number.isNaN(Date.parse(p.last_activity)), "last_activity must be valid timestamp");
  }

  const logSnapshot = getLogs();
  await new Promise((r) => setTimeout(r, 2000));
  const newLogs = getLogs().slice(logSnapshot.length);
  assert.equal(newLogs.trim(), "", `Expected zero idle log churn over 2s, got: ${newLogs}`);
  for (const c of conns) {
    assert.equal(c.closes.length, 0);
  }
});

function runCli(binPath, args, env = process.env) {
  return new Promise((resolve, reject) => {
    const child = spawn(binPath, args, {
      stdio: ["ignore", "pipe", "pipe"],
      env,
    });
    let stdout = "";
    let stderr = "";
    child.stdout.on("data", (d) => {
      stdout += d.toString("utf8");
    });
    child.stderr.on("data", (d) => {
      stderr += d.toString("utf8");
    });
    child.on("error", reject);
    child.on("close", (code) => {
      resolve({ code, stdout, stderr });
    });
  });
}

test("CLI modcdp-mcp reload-extensions supports --json, human-readable output, missing socket error, and failed > 0 exit code", async (t) => {
  const binPath = resolveModcdpBin();
  const { mainPort, devPort, sockPath } = await startIsolatedBroker(t);
  const openSockets = [];
  t.after(() => {
    for (const s of openSockets) {
      try {
        s.close();
      } catch {}
    }
  });

  const pChrome = await connectProfileWS(
    mainPort,
    {
      type: "modcdp.reverse.hello",
      browser_tag: "main",
      instance_id: "uuid-cli-chrome",
      browser_brand: "chrome",
      profile_name: "CLI Chrome",
      session_nonce: 7001,
      extension_version: "0.2.0",
      build_hash: "cli-hash-1",
    },
    (ws, msg) => {
      if (msg.method === "Mod.reloadSelf") {
        ws.send(JSON.stringify({ id: msg.id, result: { reloading: true, delay_ms: msg.params?.delay_ms ?? 50, build_hash: "cli-hash-1" } }));
      }
    }
  );
  openSockets.push(pChrome.ws);

  const pEdge = await connectProfileWS(
    devPort,
    {
      type: "modcdp.reverse.hello",
      browser_tag: "dev",
      instance_id: "uuid-cli-edge",
      browser_brand: "edge",
      profile_name: "CLI Edge",
      session_nonce: 7002,
      extension_version: "0.2.0",
      build_hash: "cli-hash-2",
    },
    (ws, msg) => {
      if (msg.method === "Mod.reloadSelf") {
        ws.send(JSON.stringify({ id: msg.id, result: { reloading: true, delay_ms: msg.params?.delay_ms ?? 50, build_hash: "cli-hash-2" } }));
      }
    }
  );
  openSockets.push(pEdge.ws);

  await waitForProfiles(sockPath, 2);

  // 1. --json returns { requested, reloaded, failed, results } and exits 0
  const jsonRes = await runCli(binPath, [
    "reload-extensions",
    `--socket-path=${sockPath}`,
    "--delay-ms=75",
    "--timeout-ms=2500",
    "--json",
  ]);
  assert.equal(jsonRes.code, 0, `Expected exit 0 for --json, stderr: ${jsonRes.stderr}`);
  const parsed = JSON.parse(jsonRes.stdout);
  assert.equal(parsed.requested, 2);
  assert.equal(parsed.reloaded, 2);
  assert.equal(parsed.failed, 0);
  assert.equal(parsed.results.length, 2);
  for (const r of parsed.results) {
    assert.equal(r.status, "reloading");
  }

  // 2. Human-readable mode prints per-profile status and exits 0
  const humanRes = await runCli(binPath, [
    "reload-extensions",
    `--socket-path=${sockPath}`,
    "--profile=CLI Chrome",
  ]);
  assert.equal(humanRes.code, 0, `Expected exit 0 for human mode, stderr: ${humanRes.stderr}`);
  assert.match(humanRes.stdout, /chrome:cli-chrome/);
  assert.match(humanRes.stdout, /reloading/);

  // 3. Non-existent --socket-path exits non-zero without auto-spawning
  const missingSock = `/tmp/modcdp-missing-${process.pid}-${++sockSeq}.sock`;
  const missingRes = await runCli(binPath, [
    "reload-extensions",
    `--socket-path=${missingSock}`,
  ]);
  assert.notEqual(missingRes.code, 0, "Expected non-zero exit for missing socket");
  assert.equal(existsSync(missingSock), false, "Must not auto-spawn broker on reload-extensions");

  // 4. When a connected profile returns -32601 (failed > 0), exits non-zero
  const pLegacy = await connectProfileWS(
    mainPort,
    {
      type: "modcdp.reverse.hello",
      browser_tag: "main",
      instance_id: "uuid-cli-legacy",
      browser_brand: "chrome",
      profile_name: "Legacy Worker",
      session_nonce: 7003,
      extension_version: "0.1.0",
      build_hash: "legacy-hash",
    },
    (ws, msg) => {
      if (msg.method === "Mod.reloadSelf") {
        ws.send(JSON.stringify({ id: msg.id, error: { code: -32601, message: "Unsupported method: Mod.reloadSelf" } }));
      }
    }
  );
  openSockets.push(pLegacy.ws);

  await waitForProfiles(sockPath, 3);

  const failRes = await runCli(binPath, [
    "reload-extensions",
    `--socket-path=${sockPath}`,
    "--json",
  ]);
  assert.notEqual(failRes.code, 0, "Expected non-zero exit when failed > 0");
  const failParsed = JSON.parse(failRes.stdout);
  assert.equal(failParsed.requested, 3);
  assert.equal(failParsed.reloaded, 2);
  assert.equal(failParsed.failed, 1);
  const legacyResult = failParsed.results.find((r) => r.instance_id === "uuid-cli-legacy");
  assert.equal(legacyResult?.status, "unsupported");
});
