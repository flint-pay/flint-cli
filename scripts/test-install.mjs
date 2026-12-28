import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { execFileSync, spawnSync } from "node:child_process";
import { chmodSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { delimiter, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { releaseVersion } from "./release-version.mjs";
import { npmNames, releaseFiles } from "./release-manifest.mjs";

// Keep version checks out of the shared OS keyring.
process.env.FLINT_API_KEY = "flint_test_xxx";

const root = fileURLToPath(new URL("../", import.meta.url));
const dist = join(root, "dist");
const version = releaseVersion(`cli/v${process.env.FLINT_CLI_VERSION}`);
const os = process.platform === "win32" ? "windows" : process.platform;
const arch = process.arch === "x64" ? "amd64" : process.arch;
const target = `${os}-${arch}`;
const binary = os === "windows" ? "flint.exe" : "flint";
const archive = `flint_${version}_${os}_${arch}.${os === "windows" ? "zip" : "tar.gz"}`;
const temp = mkdtempSync(join(tmpdir(), "flint-install-"));
const run = (command, args, options = {}) => execFileSync(command, args, { encoding: "utf8", ...options });
// Invoke npm's JS entrypoint directly so paths with spaces work on Windows.
const npmCLI = process.env.npm_execpath || (process.platform === "win32"
  ? join(resolve(process.execPath, ".."), "node_modules/npm/bin/npm-cli.js")
  : run("which", ["npm"]).trim());
const npm = (args, options = {}) => run(process.execPath, [npmCLI, ...args], options);
const schemaHash = createHash("sha256").update(readFileSync(join(root, "internal/spec/openapi.json"))).digest("hex");
const checkVersion = (command, args = []) => {
  const result = JSON.parse(run(command, [...args, "version", "--output", "json"]));
  assert.equal(result.data.cli_version, version);
  assert.equal(result.data.schema_hash, schemaHash);
};

try {
  const checksums = readFileSync(join(dist, "checksums.txt"), "utf8");
  const expected = checksums.split("\n").map(line => line.trim().split(/\s+/)).find(parts => parts[1] === archive)?.[0];
  assert.ok(expected, `Missing checksum for ${archive}`);
  assert.equal(createHash("sha256").update(readFileSync(join(dist, archive))).digest("hex"), expected);
  const extracted = join(temp, "archive");
  mkdirSync(extracted);
  // Windows' built-in bsdtar reads ZIPs. A relative archive path avoids
  // drive letters being mistaken for remote archive syntax by GNU tar.
  const tar = os === "windows" ? join(process.env.SystemRoot, "System32", "tar.exe") : "tar";
  run(tar, ["-xf", archive, "-C", extracted], { cwd: dist });
  checkVersion(join(extracted, binary));

  // Install real tarballs in a clean consumer, without registry access or scripts.
  const serverManifest = JSON.parse(readFileSync(join(dist, "server.json"), "utf8"));
  assert.equal(serverManifest.version, version);
  assert.deepEqual(serverManifest.packages.map(entry => entry.version), [version]);
  const packages = releaseFiles(`cli/v${version}`).npm;
  const tarballs = [target, "wrapper"].map(name => join(dist, packages[npmNames.indexOf(name)]));
  const consumer = join(temp, "consumer");
  mkdirSync(consumer);
  writeFileSync(join(consumer, "package.json"), '{"private":true}');
  npm(["install", "--offline", "--ignore-scripts", "--no-audit", "--no-fund", ...tarballs], { cwd: consumer });
  checkVersion(process.execPath, [join(consumer, "node_modules/@flintpay/cli/bin/flint.js")]);
  // Check that npm created the user-facing command as well.
  const shim = join(consumer, "node_modules/.bin", os === "windows" ? "flint.cmd" : "flint");
  if (os === "windows") {
    const result = spawnSync(`"${shim}" version --output json`, { shell: true, encoding: "utf8" });
    assert.equal(result.status, 0, result.stderr);
    assert.equal(JSON.parse(result.stdout).data.cli_version, version);
  } else {
    checkVersion(shim);
  }

  if (os !== "windows") {
    // Intercept only the transport: the real installer still selects its target,
    // verifies SHA-256, extracts the archive, and installs the actual binary.
    const mockBin = join(temp, "mock-bin");
    mkdirSync(mockBin);
    const curl = join(mockBin, "curl");
    writeFileSync(curl, `#!/usr/bin/env node
const fs = require('node:fs');
const path = require('node:path');
const args = process.argv.slice(2);
const url = args.find(arg => arg.startsWith('https://'));
if (url === 'https://github.com/flint-pay/flint-cli/releases/latest') {
  fs.writeFileSync(args[args.indexOf('-D') + 1], 'HTTP/2 302\\r\\nlocation: https://github.com/flint-pay/flint-cli/releases/tag/cli/v${version}\\r\\n\\r\\n');
  process.stdout.write(process.env.FLINT_TEST_REDIRECT_FAIL ? '503' : '302');
} else if (url === 'https://api.github.com/repos/flint-pay/flint-cli/releases?per_page=100') {
  if (!process.env.FLINT_TEST_REDIRECT_FAIL) throw new Error('Unexpected API fallback after a valid redirect');
  fs.writeFileSync(args[args.indexOf('-o') + 1], JSON.stringify([{tag_name:'cli/v99.0.0-beta.1',prerelease:true},{tag_name:'cli/v${version}',prerelease:false}], null, 2));
  if (args[args.indexOf('-w') + 1] === '%{http_code}') process.stdout.write('200');
} else {
  const prefix = 'https://github.com/flint-pay/flint-cli/releases/download/cli%2Fv${version}/';
  if (!url?.startsWith(prefix)) throw new Error('Unexpected download URL: ' + url);
  const name = url.slice(prefix.length);
  if (!['${archive}', 'checksums.txt'].includes(name)) throw new Error('Unexpected asset: ' + name);
  const destination = args[args.indexOf('-o') + 1];
  fs.copyFileSync(path.join(process.env.FLINT_TEST_DIST, name), destination);
  if (name === 'checksums.txt' && process.env.FLINT_TEST_BAD_CHECKSUM) {
    fs.writeFileSync(destination, '0'.repeat(64) + '  ${archive}\\n');
  }
}
`);
    chmodSync(curl, 0o755);
    const env = { ...process.env, PATH: `${mockBin}${delimiter}${process.env.PATH}`, FLINT_TEST_DIST: dist };
    delete env.GITHUB_TOKEN;
    for (const selected of [version, ...(version.includes("-") ? [] : ["latest", "latest-fallback"])]) {
      const installDir = join(temp, `installed-${selected}`);
      run("sh", [join(root, "scripts/install.sh")], { env: { ...env, FLINT_CLI_VERSION: selected.startsWith("latest") ? "latest" : selected, FLINT_INSTALL_DIR: installDir, FLINT_TEST_REDIRECT_FAIL: selected === "latest-fallback" ? "1" : "" } });
      checkVersion(join(installDir, binary));
    }
    const rejected = spawnSync("sh", [join(root, "scripts/install.sh")], {
      encoding: "utf8",
      env: { ...env, FLINT_CLI_VERSION: version, FLINT_INSTALL_DIR: join(temp, "rejected"), FLINT_TEST_BAD_CHECKSUM: "1" },
    });
    assert.equal(rejected.status, 5, rejected.stderr);
    assert.match(rejected.stderr, /Checksum verification failed/);
  }
  console.log(`Archive, npm, and supported installer checks passed for ${target} ${version}`);
} finally {
  rmSync(temp, { recursive: true, force: true });
}
