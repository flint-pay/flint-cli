import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { pathToFileURL } from "node:url";
import { releaseVersion } from "./release-version.mjs";

const numeric = /^\d+$/;

function parse(tag) {
  const [core, ...suffix] = releaseVersion(tag).split("-");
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

export function requireLatestReleaseTag(tag, run = spawnSync) {
  const requested = parse(tag);
  const repo = process.env.GITHUB_REPOSITORY;
  assert.ok(repo, "GITHUB_REPOSITORY is required to read release tags");
  // Query GitHub on each call, independent of checkout depth and local refs.
  // Revalidate any HTTP cache and let gh exhaust pagination before comparing.
  const result = run("gh", ["api", "--paginate", "--slurp", "-H", "Cache-Control: no-cache", `repos/${repo}/tags?per_page=100`], {
    encoding: "utf8",
    env: { ...process.env, GH_TOKEN: process.env.GITHUB_TOKEN || process.env.GH_TOKEN },
  });
  if (result.error) throw new Error("Cannot read GitHub release tags", { cause: result.error });
  assert.equal(result.status, 0, "Cannot read GitHub release tags");
  let pages;
  try {
    pages = JSON.parse(result.stdout);
  } catch (error) {
    throw new Error("Cannot read GitHub release tags", { cause: error });
  }
  assert.ok(Array.isArray(pages) && pages.length && pages.every(Array.isArray), "Cannot read GitHub release tags");
  const entries = pages.flat();
  assert.ok(entries.some(entry => entry?.name === tag), "Cannot read GitHub release tags");

  let newest = requested;
  let newerTag;
  for (const entry of entries) {
    assert.equal(typeof entry?.name, "string", "Cannot read GitHub release tag name");
    if (!entry.name.startsWith("cli/v")) continue;
    let current;
    try {
      current = parse(entry.name);
    } catch {
      console.warn(`Ignoring invalid release tag ${JSON.stringify(entry.name)}`);
      continue;
    }
    if ((requested.prerelease.length || !current.prerelease.length) && compare(current, newest) > 0) {
      newest = current;
      newerTag = entry.name;
    }
  }
  if (newerTag) throw new Error(`A newer release exists (${newerTag}). Leave this release (${tag}) unfinished.`);
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  requireLatestReleaseTag(process.argv[2]);
}
