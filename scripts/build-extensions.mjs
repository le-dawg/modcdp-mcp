#!/usr/bin/env node
// build-extensions.mjs — compiles dual-slot MV3 extensions directly from extension/src/ via esbuild

import { mkdir, writeFile, readFile, rm, cp } from "node:fs/promises";
import { existsSync } from "node:fs";
import { execSync } from "node:child_process";
import path from "node:path";
import { fileURLToPath } from "node:url";
import os from "node:os";
import * as esbuild from "esbuild";

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const HOME = os.homedir();
const DEST_BASE = path.join(HOME, ".config", "modcdp-mcp", "extensions");

const EXT_DIR = path.join(ROOT, "extension");
const SRC_DIR = path.join(EXT_DIR, "src");
const BASE_EXT = path.join(EXT_DIR, "base");

let buildHash = "dev";
try {
  buildHash = execSync("git rev-parse --short HEAD", { cwd: ROOT, stdio: ["ignore", "pipe", "ignore"] })
    .toString()
    .trim();
} catch {
  // Fallback if git is unavailable
}

const SLOTS = [
  { tag: "main", port: 29292, dest: path.join(DEST_BASE, "main") },
  { tag: "dev",  port: 29293, dest: path.join(DEST_BASE, "dev") },
];

const CANONICAL_PERMISSIONS = [
  "activeTab",
  "tabs",
  "debugger",
  "offscreen",
  "scripting",
  "storage",
  "identity",
  "identity.email",
];

const baseManifestPath = existsSync(path.join(BASE_EXT, "manifest.json"))
  ? path.join(BASE_EXT, "manifest.json")
  : path.join(EXT_DIR, "manifest.json");
const baseManifest = JSON.parse(await readFile(baseManifestPath, "utf8"));

for (const slot of SLOTS) {
  console.log(`\nBuilding extension slot: ${slot.tag} (port ${slot.port}, hash ${buildHash}) → ${slot.dest}`);

  await rm(slot.dest, { recursive: true, force: true });
  await mkdir(path.join(slot.dest, "modcdp"), { recursive: true });
  await mkdir(path.join(slot.dest, "offscreen"), { recursive: true });

  const defines = {
    MODCDP_BRIDGE_PORT: String(slot.port),
    MODCDP_BROWSER_TAG: JSON.stringify(slot.tag),
    MODCDP_BUILD_HASH: JSON.stringify(buildHash),
  };

  // 1. Compile service_worker.ts -> modcdp/service_worker.js
  await esbuild.build({
    entryPoints: [path.join(SRC_DIR, "service_worker.ts")],
    bundle: true,
    format: "esm",
    platform: "browser",
    target: "es2022",
    outfile: path.join(slot.dest, "modcdp", "service_worker.js"),
    define: defines,
  });

  // 2. Compile offscreen_keepalive.ts -> offscreen/offscreen_keepalive.js
  await esbuild.build({
    entryPoints: [path.join(SRC_DIR, "pages", "offscreen_keepalive.ts")],
    bundle: true,
    format: "esm",
    platform: "browser",
    target: "es2022",
    outfile: path.join(slot.dest, "offscreen", "offscreen_keepalive.js"),
    define: defines,
  });

  // 3. Compile options.ts -> options.js
  await esbuild.build({
    entryPoints: [path.join(SRC_DIR, "pages", "options.ts")],
    bundle: true,
    format: "esm",
    platform: "browser",
    target: "es2022",
    outfile: path.join(slot.dest, "options.js"),
    define: defines,
  });

  // 4. Copy static HTML files (offscreen/keepalive.html and options.html)
  const keepaliveHtmlSrc = path.join(BASE_EXT, "offscreen", "keepalive.html");
  if (existsSync(keepaliveHtmlSrc)) {
    await cp(keepaliveHtmlSrc, path.join(slot.dest, "offscreen", "keepalive.html"));
  }
  const optionsHtmlSrc = path.join(BASE_EXT, "options.html");
  if (existsSync(optionsHtmlSrc)) {
    await cp(optionsHtmlSrc, path.join(slot.dest, "options.html"));
  }

  // 5. Generate manifest.json with canonical key and required permissions
  const manifest = {
    manifest_version: 3,
    name: `ModCDP Bridge (${slot.tag})`,
    version: "0.2.0",
    description: `ModCDP multi-profile MCP bridge (${slot.tag}) on port ${slot.port}`,
    key: baseManifest.key,
    minimum_chrome_version: "116",
    background: {
      service_worker: "modcdp/service_worker.js",
      type: "module",
    },
    action: {
      default_title: `ModCDP (${slot.tag})`,
    },
    options_ui: {
      page: "options.html",
      open_in_tab: true,
    },
    permissions: CANONICAL_PERMISSIONS,
    host_permissions: [
      "<all_urls>",
      "http://localhost/*",
      "http://127.0.0.1/*",
      "ws://localhost/*",
      "ws://127.0.0.1/*",
    ],
  };

  await writeFile(path.join(slot.dest, "manifest.json"), JSON.stringify(manifest, null, 2) + "\n");

  // --- POST-BUILD ASSERTIONS ---
  const builtSW = await readFile(path.join(slot.dest, "modcdp", "service_worker.js"), "utf8");
  const builtKeepalive = await readFile(path.join(slot.dest, "offscreen", "offscreen_keepalive.js"), "utf8");
  const builtOptions = await readFile(path.join(slot.dest, "options.js"), "utf8");
  const builtManifest = JSON.parse(await readFile(path.join(slot.dest, "manifest.json"), "utf8"));

  if (!builtSW.includes(String(slot.port))) {
    throw new Error(`ASSERTION FAILED: Built service_worker.js missing port ${slot.port}`);
  }
  if (builtSW.includes("ws://127.0.0.1:4223") || builtSW.includes("nats.ws")) {
    throw new Error(`ASSERTION FAILED: Built service_worker.js contains NATS references!`);
  }
  if (!builtKeepalive.includes("25000") && !builtKeepalive.includes("25e3")) {
    throw new Error(`ASSERTION FAILED: offscreen_keepalive.js missing 25000ms interval!`);
  }
  if (!builtOptions.includes("modcdp.config.status")) {
    throw new Error(`ASSERTION FAILED: options.js missing modcdp.config.status!`);
  }
  for (const perm of CANONICAL_PERMISSIONS) {
    if (!builtManifest.permissions.includes(perm)) {
      throw new Error(`ASSERTION FAILED: manifest.json missing "${perm}" permission`);
    }
  }

  console.log(`  ✓ esbuild compiled service_worker.js, offscreen_keepalive.js, and options.js`);
  console.log(`  ✓ port=${slot.port}, hash=${buildHash}`);
  console.log(`  ✓ 25,000ms offscreen keepalive verified`);
  console.log(`  ✓ Permissions verified: ${CANONICAL_PERMISSIONS.join(", ")}`);
}

console.log("\n✓ Both main and dev extensions cleanly compiled from extension/src/ via esbuild.");
