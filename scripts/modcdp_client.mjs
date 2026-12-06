#!/usr/bin/env node

import { spawn } from "node:child_process";

const [command, toolName, toolArgsJson] = process.argv.slice(2);
if (!command || (command === "call" && !toolName)) {
  console.error("usage: modcdp_client.mjs list | call <tool> '<json-args>'");
  process.exit(2);
}

const child = spawn("/Users/thedawgctor/.local/bin/modcdp-mcp", {
  stdio: ["pipe", "pipe", "pipe"],
});

let nextId = 1;
const pending = new Map();

function send(method, params = {}) {
  const id = nextId++;
  child.stdin.write(Buffer.from(`${JSON.stringify({ jsonrpc: "2.0", id, method, params })}\n`));
  return new Promise((resolve, reject) => {
    pending.set(id, { resolve, reject });
  });
}

let buffer = "";
child.stdout.on("data", chunk => {
  buffer += chunk.toString();
  let index;
  while ((index = buffer.indexOf("\n")) >= 0) {
    const line = buffer.slice(0, index).trim();
    buffer = buffer.slice(index + 1);
    if (!line) continue;
    let message;
    try {
      message = JSON.parse(line);
    } catch {
      continue;
    }
    if (message.id && pending.has(message.id)) {
      const { resolve, reject } = pending.get(message.id);
      pending.delete(message.id);
      if (message.error) reject(new Error(JSON.stringify(message.error)));
      else resolve(message.result);
    }
  }
});

child.stderr.on("data", chunk => {
  process.stderr.write(chunk);
});

try {
  await send("initialize", {
    protocolVersion: "2025-03-26",
    capabilities: {},
    clientInfo: { name: "local-modcdp-client", version: "0.1.0" },
  });
  child.stdin.write(Buffer.from(`${JSON.stringify({ jsonrpc: "2.0", method: "notifications/initialized" })}\n`));

  if (command === "list") {
    const result = await send("tools/list");
    console.log(JSON.stringify(result, null, 2));
  } else {
    let args;
    try {
      args = toolArgsJson ? JSON.parse(toolArgsJson) : {};
    } catch {
      console.error("tool args must be valid JSON");
      child.kill();
      process.exit(2);
    }
    const result = await send("tools/call", { name: toolName, arguments: args });
    console.log(JSON.stringify(result, null, 2));
  }
} catch (error) {
  console.error(error.message);
  child.kill();
  process.exit(1);
} finally {
  child.stdin.end();
  child.kill();
}
