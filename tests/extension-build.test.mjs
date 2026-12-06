// tests/extension-build.test.mjs — verifies built extension bundle integrity
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import path from "node:path";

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
