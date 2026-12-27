import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { readFile } from "node:fs/promises";
import { join } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { pathToFileURL } from "node:url";
import { verifyFiles } from "./release-manifest.mjs";
import { requireCurrentChannel } from "./check-release-channel.mjs";
import { releaseVersion } from "./release-version.mjs";

const registryOptions = ["--prefer-online", "--fetch-retries=0", "--fetch-timeout=15000"];

function publishedIntegrity(run, name, version) {
  const result = run("npm", ["view", `${name}@${version}`, "dist.integrity", "--json", ...registryOptions], { encoding: "utf8" });
  if (result.error) throw result.error;
  let metadata;
  try { metadata = JSON.parse(result.stdout); } catch { throw new Error(`Cannot establish npm version state for ${name}`); }
  if (result.status === 0) {
    // npm 12 wraps a single version's field in an array.
    const value = Array.isArray(metadata) && metadata.length === 1 ? metadata[0] : metadata;
    assert.equal(typeof value, "string", `Cannot establish npm integrity for ${name}@${version}`);
    return value;
  }
  assert.ok(result.status !== null && metadata?.error?.code === "E404", `Cannot establish npm version state for ${name}: ${metadata?.error?.code}`);
  return null;
}

export async function publishNpm({ directory, reviewHash, tag, commit }, run = spawnSync, wait = delay) {
  const reviewed = await verifyFiles(directory, "all", await readFile(join(directory, "release.json")), reviewHash, tag, commit);
  const version = releaseVersion(tag);
  const channel = version.includes("-") ? "next" : "latest";
  const checkChannel = name => {
    const result = run("npm", ["view", name, "dist-tags", "versions", "--json", ...registryOptions], { encoding: "utf8" });
    if (result.error) throw result.error;
    assert.equal(result.status, 0, `Cannot read public versions for ${name}`);
    const data = JSON.parse(result.stdout);
    const metadata = Array.isArray(data) && data.length === 1 ? data[0] : data;
    const pointer = metadata?.["dist-tags"]?.[channel];
    assert.ok(Array.isArray(metadata?.versions) && typeof pointer === "string" && metadata.versions.includes(pointer),
      `Cannot read ${channel} for ${name}`);
    requireCurrentChannel(version, metadata.versions, `${name} ${channel}`);
  };
  checkChannel("@flintpay/cli");
  const check = ({ name, integrity }) => {
    const actual = publishedIntegrity(run, name, version);
    if (actual === null) return false;
    assert.equal(actual, integrity, `Published ${name}@${version} differs from review`);
    return true;
  };
  // Check every package before the first write. Platforms precede the wrapper.
  const missing = reviewed.npm.filter(artifact => !check(artifact));
  for (const artifact of missing) {
    checkChannel(artifact.name);
    const result = run("npm", ["publish", join(directory, artifact.filename), "--ignore-scripts", "--access", "public", "--provenance", ...registryOptions, "--tag", channel], { stdio: "inherit" });
    if (result.error) throw result.error;
    if (result.status === 0) continue;

    // A failed client or an already-staged response can follow a successful
    // upload. Wait for its immutable integrity to become public before failing.
    for (let attempt = 0; attempt < 6; attempt++) {
      if (attempt > 0) await wait(20_000);
      if (check(artifact)) break;
      if (attempt === 5) throw new Error(`npm publication failed for ${artifact.name}; integrity did not become visible`);
    }
  }
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const [directory, reviewHash, tag, commit] = process.argv.slice(2);
  await publishNpm({ directory, reviewHash, tag, commit });
}
