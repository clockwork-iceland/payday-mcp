#!/usr/bin/env node
// Assembles the npm packages from GoReleaser output.
//
//   node npm/build.mjs --version 1.2.3 [--dist dist] [--out dist/npm]
//
// Produces one package per platform (@clockwork-iceland/payday-mcp-<os>-<arch>,
// holding just the binary, restricted with "os"/"cpu" so npm installs only the
// matching one) plus the payday-mcp launcher package that lists them all as
// optionalDependencies. Prints the package directories in publish order.
import { cpSync, chmodSync, mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { parseArgs } from "node:util";

const here = dirname(fileURLToPath(import.meta.url));
const root = resolve(here, "..");
const { values } = parseArgs({
  options: {
    version: { type: "string" },
    dist: { type: "string", default: join(root, "dist") },
    out: { type: "string" },
  },
});
const version = (values.version ?? "").replace(/^v/, "");
if (!/^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$/.test(version)) {
  console.error("usage: node npm/build.mjs --version X.Y.Z [--dist dist] [--out dir]");
  process.exit(2);
}
const dist = resolve(values.dist);
const out = resolve(values.out ?? join(dist, "npm"));

const GOOS = { linux: "linux", darwin: "darwin", windows: "win32" };
const GOARCH = { amd64: "x64", arm64: "arm64" };
const SCOPE = "@clockwork-iceland";

const launcher = JSON.parse(readFileSync(join(here, "payday-mcp", "package.json"), "utf8"));
const common = {
  version,
  license: launcher.license,
  homepage: launcher.homepage,
  repository: launcher.repository,
};

const artifacts = JSON.parse(readFileSync(join(dist, "artifacts.json"), "utf8"))
  .filter((a) => a.type === "Binary" && GOOS[a.goos] && GOARCH[a.goarch]);
if (artifacts.length === 0) {
  console.error(`no binaries found in ${join(dist, "artifacts.json")}`);
  process.exit(1);
}

rmSync(out, { recursive: true, force: true });
const dirs = [];
const optional = {};
for (const a of artifacts) {
  const os = GOOS[a.goos], cpu = GOARCH[a.goarch];
  const name = `${SCOPE}/payday-mcp-${os}-${cpu}`;
  const dir = join(out, `payday-mcp-${os}-${cpu}`);
  const exe = os === "win32" ? "payday-mcp.exe" : "payday-mcp";
  mkdirSync(join(dir, "bin"), { recursive: true });
  cpSync(resolve(root, a.path), join(dir, "bin", exe));
  chmodSync(join(dir, "bin", exe), 0o755);
  cpSync(join(root, "LICENSE"), join(dir, "LICENSE"));
  writeFileSync(join(dir, "README.md"),
    `# ${name}\n\nThe ${os}/${cpu} binary for [payday-mcp](https://www.npmjs.com/package/payday-mcp). Install \`payday-mcp\` instead of this package.\n`);
  writeFileSync(join(dir, "package.json"), JSON.stringify({
    name,
    ...common,
    description: `payday-mcp binary for ${os}/${cpu}`,
    os: [os],
    cpu: [cpu],
    files: ["bin/", "README.md", "LICENSE"],
    preferUnplugged: true,
  }, null, 2) + "\n");
  optional[name] = version;
  dirs.push(dir);
}

const main = join(out, "payday-mcp");
cpSync(join(here, "payday-mcp"), main, { recursive: true });
cpSync(join(root, "README.md"), join(main, "README.md"));
cpSync(join(root, "LICENSE"), join(main, "LICENSE"));
writeFileSync(join(main, "package.json"), JSON.stringify({
  ...launcher,
  version,
  optionalDependencies: Object.fromEntries(Object.entries(optional).sort()),
}, null, 2) + "\n");
dirs.push(main); // last: its optional dependencies must already be published

console.log(dirs.join("\n"));
