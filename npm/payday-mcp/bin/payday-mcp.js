#!/usr/bin/env node
// Launcher for the payday-mcp Go binary. npm installs exactly one of the
// optional @clockwork-iceland/payday-mcp-<os>-<arch> packages, matching this
// machine; this script finds its binary and runs it with the same stdio, so
// MCP traffic on stdin/stdout passes straight through.
"use strict";

const { spawn } = require("node:child_process");

const PLATFORMS = {
  "linux-x64": "linux-x64",
  "linux-arm64": "linux-arm64",
  "darwin-x64": "darwin-x64",
  "darwin-arm64": "darwin-arm64",
  "win32-x64": "win32-x64",
  "win32-arm64": "win32-arm64",
};

const key = `${process.platform}-${process.arch}`;
const target = PLATFORMS[key];
if (!target) {
  console.error(`payday-mcp: no prebuilt binary for ${key}.`);
  console.error("Build from source instead: https://github.com/clockwork-iceland/payday-mcp#install");
  process.exit(1);
}

const pkg = `@clockwork-iceland/payday-mcp-${target}`;
const exe = process.platform === "win32" ? "payday-mcp.exe" : "payday-mcp";
let binary;
try {
  binary = require.resolve(`${pkg}/bin/${exe}`);
} catch {
  console.error(`payday-mcp: the platform package ${pkg} is not installed.`);
  console.error("It is an optional dependency; reinstall without --no-optional / --omit=optional.");
  process.exit(1);
}

const child = spawn(binary, process.argv.slice(2), {
  stdio: "inherit",
  env: { ...process.env, PAYDAY_MCP_LAUNCH_COMMAND: "npx -y payday-mcp" },
});
for (const sig of ["SIGINT", "SIGTERM", "SIGHUP"]) {
  process.on(sig, () => child.kill(sig));
}
child.on("error", (err) => {
  console.error(`payday-mcp: could not start ${binary}: ${err.message}`);
  process.exit(1);
});
child.on("exit", (code, signal) => {
  if (signal) {
    // Die the same way the binary did; drop our forwarder so it can't swallow it.
    process.removeAllListeners(signal);
    process.kill(process.pid, signal);
  } else {
    process.exit(code ?? 1);
  }
});
