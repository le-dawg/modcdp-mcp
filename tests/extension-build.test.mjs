// tests/extension-build.test.mjs — verifies built extension bundle integrity and post-build reload hook
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFile, rm } from "node:fs/promises";
import { execFile } from "node:child_process";
import { promisify } from "node:util";
import net from "node:net";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

const execFileAsync = promisify(execFile);
const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const BUILD_SCRIPT = path.join(ROOT, "scripts", "build-extensions.mjs");

const HOME = process.env.HOME;
const EXT_BASE = path.join(HOME, ".config", "modcdp-mcp", "extensions");

const SLOTS = [
  { tag: "main", port: 29292 },
  { tag: "dev",  port: 29293 },
];

for (const slot of SLOTS) {
  const swPath = path.join(EXT_BASE, slot.tag, "modcdp", "service_worker.js");
  const manifestPath = path.join(EXT_BASE, slot.tag, "manifest.json");
  const keepalivePath = path.join(EXT_BASE, slot.tag, "offscreen", "offscreen_keepalive.js");
  const optionsJsPath = path.join(EXT_BASE, slot.tag, "options.js");

  test(`${slot.tag}: service_worker.js contains port ${slot.port}, profile identity, and native Mod.* handlers`, async () => {
    const sw = await readFile(swPath, "utf8");
    assert(sw.includes(String(slot.port)), `Expected port ${slot.port} in ${swPath}`);
    assert(sw.includes("modcdp_instance_id"), `Expected modcdp_instance_id in ${swPath}`);
    assert(sw.includes("Mod.domQuery"), `Expected native Mod.domQuery handler in ${swPath}`);
  });

  test(`${slot.tag}: service_worker.js does NOT contain NATS port 4223 or nats.ws`, async () => {
    const sw = await readFile(swPath, "utf8");
    assert(!sw.includes("ws://127.0.0.1:4223"), `Found forbidden NATS URL ws://127.0.0.1:4223 in ${swPath}`);
    assert(!sw.includes("nats.ws"), `Found forbidden nats.ws bundle in ${swPath}`);
  });

  test(`${slot.tag}: manifest.json contains required permissions (scripting, offscreen, storage, identity, identity.email)`, async () => {
    const manifest = JSON.parse(await readFile(manifestPath, "utf8"));
    for (const perm of ["activeTab", "tabs", "debugger", "offscreen", "scripting", "storage", "identity", "identity.email"]) {
      assert(
        Array.isArray(manifest.permissions) && manifest.permissions.includes(perm),
        `"${perm}" missing from permissions in ${manifestPath}`
      );
    }
    assert(
      manifest.name.toLowerCase().includes(slot.tag),
      `manifest name should include slot tag '${slot.tag}', got '${manifest.name}'`
    );
  });

  test(`${slot.tag}: offscreen_keepalive.js uses 25000ms keepalive interval`, async () => {
    const content = await readFile(keepalivePath, "utf8");
    assert.match(
      content,
      /KEEPALIVE_INTERVAL_MS\s*=\s*(25000|25_000|25e3)/,
      `offscreen_keepalive.js must set KEEPALIVE_INTERVAL_MS to 25000ms in ${keepalivePath}`
    );
  });

  test(`${slot.tag}: options.js queries modcdp.config.status`, async () => {
    const content = await readFile(optionsJsPath, "utf8");
    assert(content.includes("modcdp.config.status"), `options.js must query modcdp.config.status`);
    assert(!content.includes("modcdp.options.status"), `options.js must not use broken modcdp.options.status`);
  });
}

function makeTempSockPath(label) {
  return `/tmp/modcdp-bt-${label}-${process.pid}-${Date.now()}.sock`;
}

async function startMockBroker(sockPath, handler) {
  await rm(sockPath, { force: true });
  const server = net.createServer((socket) => {
    let buffer = "";
    socket.on("data", (chunk) => {
      buffer += chunk.toString("utf8");
      const nlIdx = buffer.indexOf("\n");
      if (nlIdx !== -1) {
        const line = buffer.slice(0, nlIdx).trim();
        buffer = buffer.slice(nlIdx + 1);
        const req = JSON.parse(line);
        const resp = handler(req);
        socket.end(JSON.stringify(resp) + "\n");
      }
    });
  });
  await new Promise((resolve, reject) => {
    server.once("error", reject);
    server.listen(sockPath, resolve);
  });
  return {
    close: async () => {
      await new Promise((resolve) => server.close(resolve));
      await rm(sockPath, { force: true });
    },
  };
}

test("build-extensions.mjs --no-reload and MODCDP_NO_RELOAD=1 skip broker socket connection", async () => {
  const sockPath = makeTempSockPath("no-reload");
  let connected = false;
  const server = net.createServer((socket) => {
    connected = true;
    socket.destroy();
  });
  await new Promise((resolve, reject) => {
    server.once("error", reject);
    server.listen(sockPath, resolve);
  });

  try {
    const { stdout: out1 } = await execFileAsync(process.execPath, [BUILD_SCRIPT, "--no-reload"], {
      cwd: ROOT,
      env: { ...process.env, MODCDP_BROKER_SOCK: sockPath },
    });
    assert.equal(connected, false, "--no-reload must not connect to broker socket");
    assert(out1.includes("cleanly compiled"), "Expected build completion output with --no-reload");

    await execFileAsync(process.execPath, [BUILD_SCRIPT, "--reload-only"], {
      cwd: ROOT,
      env: { ...process.env, MODCDP_BROKER_SOCK: sockPath, MODCDP_NO_RELOAD: "1" },
    });
    assert.equal(connected, false, "MODCDP_NO_RELOAD=1 must not connect to broker socket");
  } finally {
    await new Promise((resolve) => server.close(resolve));
    await rm(sockPath, { force: true });
  }
});

test("build-extensions.mjs exits 0 with informational notice when broker socket does not exist (ENOENT)", async () => {
  const missingSock = makeTempSockPath("missing");
  await rm(missingSock, { force: true });

  const { stdout } = await execFileAsync(process.execPath, [BUILD_SCRIPT, "--reload-only"], {
    cwd: ROOT,
    env: { ...process.env, MODCDP_BROKER_SOCK: missingSock },
  });
  assert.match(
    stdout,
    /Broker socket not running|skipping live extension reload/i,
    `Expected informational notice when socket is missing, got: ${stdout}`
  );
});

test("build-extensions.mjs --reload-only sends reload_extensions and prints per-profile summary", async () => {
  const sockPath = makeTempSockPath("live-reload");
  let receivedReq = null;
  const broker = await startMockBroker(sockPath, (req) => {
    receivedReq = req;
    return {
      requested: 3,
      reloaded: 2,
      failed: 1,
      results: [
        {
          slot_id: "main:chrome:Default",
          instance_id: "inst-1",
          browser_brand: "Google Chrome",
          profile_name: "Default",
          status: "reloading",
        },
        {
          slot_id: "main:edge:Profile 1",
          instance_id: "inst-2",
          browser_brand: "Microsoft Edge",
          profile_name: "Profile 1",
          status: "unsupported",
          error: "Method Mod.reloadSelf not found (-32601)",
        },
        {
          slot_id: "dev:chrome-dev:Default",
          instance_id: "inst-3",
          browser_brand: "Google Chrome Dev",
          profile_name: "Default",
          status: "reloading",
        },
      ],
    };
  });

  try {
    const { stdout } = await execFileAsync(process.execPath, [BUILD_SCRIPT, "--reload-only"], {
      cwd: ROOT,
      env: { ...process.env, MODCDP_BROKER_SOCK: sockPath },
    });

    assert.deepEqual(receivedReq, {
      action: "reload_extensions",
      params: { delay_ms: 50 },
    });
    assert(stdout.includes("main:chrome:Default"), `Expected slot_id in output: ${stdout}`);
    assert(stdout.includes("Google Chrome"), `Expected browser_brand in output: ${stdout}`);
    assert(stdout.includes("reloading"), `Expected reloading status in output: ${stdout}`);
    assert(stdout.includes("Microsoft Edge"), `Expected Edge in output: ${stdout}`);
    assert(stdout.includes("unsupported"), `Expected unsupported status in output: ${stdout}`);
    assert(stdout.includes("Google Chrome Dev"), `Expected Chrome Dev in output: ${stdout}`);
  } finally {
    await broker.close();
  }
});

test("package.json defines reload:extensions script", async () => {
  const pkg = JSON.parse(await readFile(path.join(ROOT, "package.json"), "utf8"));
  assert.equal(pkg.scripts?.["reload:extensions"], "node scripts/build-extensions.mjs --reload-only");
});
