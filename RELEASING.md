# Releasing

Pushing a tag like `v0.1.0` runs [`.github/workflows/release.yml`](.github/workflows/release.yml), which:

1. runs the tests and builds binaries for Linux, macOS and Windows (amd64 and arm64) with [GoReleaser](https://goreleaser.com) ([`.goreleaser.yaml`](.goreleaser.yaml));
2. creates the GitHub Release with the archives, `checksums.txt` and a changelog;
3. builds the npm packages with [`npm/build.mjs`](npm/build.mjs) and publishes them.

Pre-release tags (anything with a `-`, e.g. `v0.2.0-rc.1`) get a GitHub Release but are not published to npm.

## How the npm packages work

`payday-mcp` is a small Node launcher ([`npm/payday-mcp/bin/payday-mcp.js`](npm/payday-mcp/bin/payday-mcp.js)). It lists one package per platform as `optionalDependencies`:

```
@clockwork-is/payday-mcp-linux-x64     @clockwork-is/payday-mcp-darwin-x64     @clockwork-is/payday-mcp-win32-x64
@clockwork-is/payday-mcp-linux-arm64   @clockwork-is/payday-mcp-darwin-arm64   @clockwork-is/payday-mcp-win32-arm64
```

Each holds one binary and declares `os`/`cpu`, so npm installs only the matching one. There is no install script and no download from GitHub at install time, so it works with `--ignore-scripts` and behind proxies that allow the npm registry. The launcher runs the binary with inherited stdio and sets `PAYDAY_MCP_VIA_NPX=1`. `setup` then copies the binary to a private folder and registers that absolute path. Registering `npx -y payday-mcp` itself would be unsafe: MCP clients start servers inside the open project, and npx prefers a `payday-mcp` provided by that project.

## One-time setup

1. **npm organisation.** The platform packages are published under the `clockwork-is` organisation on npmjs.com.
2. **npm token.** Create a granular access token with read/write access to the `payday-mcp` package and the `@clockwork-is` scope (packages: read and write; organisations: none), and save it as the `NPM_TOKEN` secret in the GitHub repository (Settings → Secrets and variables → Actions). Once the packages exist, you can switch to npm trusted publishing (OIDC) and delete the token.
3. Optionally, reserve the name now by publishing a placeholder, so nobody else takes `payday-mcp` before the first release.

## Switching to trusted publishing (after the first release)

Trusted publishing lets npm accept uploads from this repository's release workflow without any stored token: GitHub proves to npm which repo and workflow is publishing. It also attaches provenance, which shows on npmjs.com that each version was built from this repo. npm only lets you set it up for packages that already exist, so the first release uses `NPM_TOKEN`.

Once v0.1.0 is on npm, run this while logged in to npm (`npm login`, with 2FA):

```sh
for p in payday-mcp @clockwork-is/payday-mcp-{linux,darwin,win32}-{x64,arm64}; do
  npm trust github "$p" --repo clockwork-iceland/payday-mcp --file release.yml --allow-publish --yes
done
```

Then delete the `NPM_TOKEN` repository secret and revoke the token on npmjs.com. Optionally, under each package's settings, require 2FA and disallow tokens, so trusted publishing becomes the only way to publish.

## Cutting a release

```sh
git checkout main && git pull
go test ./...
git tag -a v0.1.0 -m "v0.1.0"
git push origin v0.1.0
```

Watch the run under the repository's Actions tab. If the npm step fails partway, re-run the job: packages already published at that version are skipped.

## Dry run locally

```sh
go run github.com/goreleaser/goreleaser/v2@latest release --snapshot --clean   # binaries in dist/, nothing uploaded
node npm/build.mjs --version 0.0.0-test.1                                       # npm packages in dist/npm/
npm pack dist/npm/payday-mcp-linux-x64 dist/npm/payday-mcp                      # tarballs you can npm install to try
```

## Supply chain

Every action in `.github/workflows` is pinned to a full commit SHA (with the version in a comment), and GoReleaser to an exact version, because the release job holds the repository write token and the npm token. Dependabot (`.github/dependabot.yml`) opens weekly PRs to bump the pins and Go modules; review those like any other change. When bumping GoReleaser, update `version:` in `release.yml` and run `goreleaser check`.
