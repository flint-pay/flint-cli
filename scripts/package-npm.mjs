import { cpSync, chmodSync, mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { execFileSync } from "node:child_process";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { releaseVersion } from "./release-version.mjs";
import { stampServerManifest } from "./server-manifest.mjs";

const scriptDir = dirname(fileURLToPath(import.meta.url));
const cliDir = resolve(scriptDir, "..");
const distDir = resolve(cliDir, "dist");
const outputDir = resolve(distDir, "npm");
const version = releaseVersion(`cli/v${process.env.FLINT_CLI_VERSION?.replace(/^v/, "")}`);

const targets = [
  ["darwin", "arm64", "tar.gz"],
  ["darwin", "amd64", "tar.gz"],
  ["linux", "arm64", "tar.gz"],
  ["linux", "amd64", "tar.gz"],
  ["windows", "amd64", "zip"],
];

// This directory contains generated packages only. Start clean so repeated
// preparation cannot retain files from another version or prompt during unzip.
rmSync(outputDir, { recursive: true, force: true });
mkdirSync(outputDir, { recursive: true });
const wrapperDir = join(outputDir, "wrapper");
cpSync(resolve(cliDir, "npm"), wrapperDir, { recursive: true });
cpSync(resolve(cliDir, "LICENSE"), join(wrapperDir, "LICENSE"));
cpSync(resolve(cliDir, "THIRD_PARTY_NOTICES"), join(wrapperDir, "THIRD_PARTY_NOTICES"));
const wrapperManifestPath = join(wrapperDir, "package.json");
const wrapperManifest = JSON.parse(readFileSync(wrapperManifestPath, "utf8"));
wrapperManifest.version = version;
for (const dependency of Object.keys(wrapperManifest.optionalDependencies)) {
  wrapperManifest.optionalDependencies[dependency] = version;
}
writeFileSync(wrapperManifestPath, `${JSON.stringify(wrapperManifest, null, 2)}\n`);
const serverManifest = JSON.parse(readFileSync(resolve(cliDir, "server.json"), "utf8"));
writeFileSync(resolve(distDir, "server.json"), `${JSON.stringify(stampServerManifest(serverManifest, version), null, 2)}\n`);

for (const [os, arch, format] of targets) {
  const packageDir = join(outputDir, `${os}-${arch}`);
  const binDir = join(packageDir, "bin");
  mkdirSync(binDir, { recursive: true });
  const archive = join(distDir, `flint_${version}_${os}_${arch}.${format}`);
  if (format === "zip") {
    if (process.platform === "win32") {
      execFileSync("tar", ["-xf", archive, "-C", binDir]);
    } else {
      execFileSync("unzip", ["-q", archive, "-d", binDir]);
    }
  } else {
    execFileSync("tar", ["-xzf", archive, "-C", binDir]);
  }
  cpSync(resolve(cliDir, "LICENSE"), join(packageDir, "LICENSE"));
  cpSync(resolve(cliDir, "THIRD_PARTY_NOTICES"), join(packageDir, "THIRD_PARTY_NOTICES"));
  const binary = join(binDir, os === "windows" ? "flint.exe" : "flint");
  if (os !== "windows") chmodSync(binary, 0o755);
  const manifest = {
    name: `@flintpay/cli-${os}-${arch}`,
    version,
    description: `Flint CLI binary for ${os}-${arch}`,
    license: "Apache-2.0",
    repository: { type: "git", url: "https://github.com/flint-pay/flint-cli.git" },
    os: [os === "windows" ? "win32" : os],
    cpu: [arch === "amd64" ? "x64" : arch],
    files: [os === "windows" ? "bin/flint.exe" : "bin/flint", "THIRD_PARTY_NOTICES"],
  };
  writeFileSync(join(packageDir, "package.json"), `${JSON.stringify(manifest, null, 2)}\n`);
}
