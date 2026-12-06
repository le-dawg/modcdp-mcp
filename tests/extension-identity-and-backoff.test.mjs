import { test, describe } from "node:test";
import assert from "node:assert";
import fs from "node:fs";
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

describe("Task 1.2 — Extension Profile Identity, Jittered Backoff, and 25s Keepalive", () => {
  test("extension/src/identity/profile_identity.ts resolves persistent instance_id, email, gaia_id, alias, and brand", async () => {
    const filePath = path.join(rootDir, "extension", "src", "identity", "profile_identity.ts");
    assert.ok(fs.existsSync(filePath), "profile_identity.ts must exist");

    const store = { modcdp_profile_alias: "Dabbido AIR" };
    globalThis.chrome = {
      runtime: {
        id: "mdedooklbnfejodmnhmkdpkaedafkehf",
        getManifest: () => ({ version: "0.2.0" }),
      },
      storage: {
        local: {
          get: (keys, cb) => cb(store),
          set: (items, cb) => {
            Object.assign(store, items);
            if (cb) cb();
          },
        },
      },
      identity: {
        getProfileUserInfo: (_opts, cb) => cb({ email: "fukksta69@gmail.com", id: "gaia-123" }),
      },
    };
    Object.defineProperty(globalThis, "navigator", {
      value: {
        userAgent: "Mozilla/5.0 AppleWebKit/537.36 Chrome/136.0.0.0 Safari/537.36",
        userAgentData: { brands: [{ brand: "Google Chrome", version: "136" }] },
      },
      configurable: true,
    });

    const mod = await importTsModule("extension/src/identity/profile_identity.ts");
    assert.strictEqual(mod.detectBrowserBrand("Mozilla/5.0 Edg/136.0.0.0", [], "main"), "edge");
    assert.strictEqual(mod.detectBrowserBrand("Mozilla/5.0 Chrome/136.0.0.0", [], "dev"), "chrome-dev");
    assert.strictEqual(mod.detectBrowserBrand("Mozilla/5.0 Chrome/136.0.0.0", [], "main"), "chrome");

    const id1 = await mod.resolveProfileIdentity();
    assert.ok(id1.instance_id && id1.instance_id.length >= 32, "must generate UUID instance_id");
    assert.strictEqual(id1.email, "fukksta69@gmail.com");
    assert.strictEqual(id1.gaia_id, "gaia-123");
    assert.strictEqual(id1.profile_alias, "Dabbido AIR");
    assert.strictEqual(id1.browser_brand, "chrome");
    assert.strictEqual(id1.browser_version, "136.0.0.0");
    assert.strictEqual(id1.build_hash, "abc1234");

    const id2 = await mod.resolveProfileIdentity();
    assert.strictEqual(id2.instance_id, id1.instance_id, "instance_id must persist across calls");
    assert.strictEqual(id2.session_nonce, id1.session_nonce, "session_nonce must be stable per process");
  });

  test("ReverseWSDownstreamTransport.ts uses jittered exponential backoff (1s->30s), removes 5s ping timer, and sends enriched hello", async () => {
    const filePath = path.join(rootDir, "extension", "src", "transport", "ReverseWSDownstreamTransport.ts");
    const src = fs.readFileSync(filePath, "utf8");
    assert.ok(!src.includes("}, 5_000)"), "5,000ms WS ping timer must be removed");
    assert.match(src, /resolveProfileIdentity/);
    assert.match(src, /computeReconnectDelayMs/);

    const mod = await importTsModule("extension/src/transport/ReverseWSDownstreamTransport.ts");
    // randFn = 0 -> 0.75x, randFn = 1 -> 1.25x, randFn = 0.5 -> 1.0x
    assert.strictEqual(mod.computeReconnectDelayMs(0, 1000, 30000, () => 0.5), 1000);
    assert.strictEqual(mod.computeReconnectDelayMs(0, 1000, 30000, () => 0), 750);
    assert.strictEqual(mod.computeReconnectDelayMs(0, 1000, 30000, () => 1), 1250);
    assert.strictEqual(mod.computeReconnectDelayMs(3, 1000, 30000, () => 0.5), 8000);
    assert.strictEqual(mod.computeReconnectDelayMs(10, 1000, 30000, () => 0.5), 30000);
  });

  test("offscreen_keepalive.ts uses 25,000ms interval, 1,000ms reconnect delay, and ModCDPOffscreenKeepAlive port", () => {
    const filePath = path.join(rootDir, "extension", "src", "pages", "offscreen_keepalive.ts");
    assert.ok(fs.existsSync(filePath), "extension/src/pages/offscreen_keepalive.ts must exist");
    const src = fs.readFileSync(filePath, "utf8");
    assert.match(src, /25_000|25000/);
    assert.match(src, /1_000|1000/);
    assert.match(src, /ModCDPOffscreenKeepAlive/);
  });

  test("options.ts queries modcdp.config.status and options.html provides profile_alias form", () => {
    const optionsTsPath = path.join(rootDir, "extension", "src", "pages", "options.ts");
    const optionsHtmlPath = path.join(rootDir, "extension", "base", "options.html");
    assert.ok(fs.existsSync(optionsTsPath), "extension/src/pages/options.ts must exist");
    const tsSrc = fs.readFileSync(optionsTsPath, "utf8");
    const htmlSrc = fs.readFileSync(optionsHtmlPath, "utf8");
    assert.match(tsSrc, /modcdp\.config\.status/);
    assert.ok(!tsSrc.includes("modcdp.options.status"), "must not use broken modcdp.options.status");
    assert.match(tsSrc, /modcdp_profile_alias/);
    assert.match(htmlSrc, /profile-alias/);
  });
});
