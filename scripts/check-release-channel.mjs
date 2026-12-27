import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { pathToFileURL } from "node:url";
import { releaseVersion } from "./release-version.mjs";

const numeric = /^\d+$/;

function parse(version) {
  const [core, ...suffix] = releaseVersion(`cli/v${version}`).split("-");
  return { core: core.split(".").map(BigInt), prerelease: suffix.length ? suffix.join("-").split(".") : [] };
}

function compare(left, right) {
  for (let index = 0; index < 3; index++) {
    if (left.core[index] !== right.core[index]) return left.core[index] > right.core[index] ? 1 : -1;
  }
  const a = left.prerelease;
  const b = right.prerelease;
  if (!a.length || !b.length) return Math.sign(b.length - a.length);
  for (let index = 0; index < Math.min(a.length, b.length); index++) {
    if (a[index] === b[index]) continue;
    const aNumeric = numeric.test(a[index]);
    const bNumeric = numeric.test(b[index]);
    if (aNumeric && bNumeric) return BigInt(a[index]) > BigInt(b[index]) ? 1 : -1;
    if (aNumeric !== bNumeric) return aNumeric ? -1 : 1;
    return a[index] > b[index] ? 1 : -1;
  }
  return Math.sign(a.length - b.length);
}

export function requireCurrentChannel(version, publicVersions, channel) {
  assert.ok(Array.isArray(publicVersions), `Cannot read public versions for ${channel}`);
  const requested = parse(version);
  for (const publicVersion of publicVersions) {
    assert.equal(typeof publicVersion, "string", `Cannot read public versions for ${channel}`);
    const current = parse(publicVersion);
    if (Boolean(current.prerelease.length) === Boolean(requested.prerelease.length) && compare(current, requested) > 0) {
      throw new Error(`${channel} already has ${publicVersion}. Leave the older release ${version} unfinished.`);
    }
  }
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const [version, channel] = process.argv.slice(2);
  requireCurrentChannel(version, JSON.parse(readFileSync(0, "utf8")), channel);
}
