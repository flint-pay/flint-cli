import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";

test("GitHub retries resume a draft, verify existing bytes, and never write to a public release", t => {
  const dir = mkdtempSync(join(tmpdir(), "flint-github-release-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const dist = join(dir, "dist");
  const state = join(dir, "state.json");
  const tag = "cli/v0.0.0";
  const hash = "a".repeat(64);
  mkdirSync(dist);
  for (const name of ["archive.tar.gz", "archive.zip", "checksums.txt"]) writeFileSync(join(dist, name), name);
  writeFileSync(join(dir, "gh"), `#!${process.execPath}
const { readFileSync, writeFileSync } = require("node:fs");
const { basename } = require("node:path");
const [command, verb, ...args] = process.argv.slice(2);
const path = process.env.MOCK_RELEASE;
const state = JSON.parse(readFileSync(path));
const release = state.release;
const save = () => writeFileSync(path, JSON.stringify(state));
if (command === "release" && verb === "create") {
  if (release || !args.includes("--draft") || !args.includes("--verify-tag")) process.exit(1);
  state.release = { id: 1, draft: true, prerelease: false, tag_name: args[0], body: args[args.indexOf("--notes") + 1], assets: [] };
  save();
} else if (command === "release" && verb === "upload") {
  const name = basename(args[1]);
  if (!release.draft || args.includes("--clobber") || release.assets.some(a => a.name === name)) process.exit(2);
  release.assets.push({ id: release.assets.length + 1, name, state: "uploaded", bytes: readFileSync(args[1], "utf8") });
  save();
  if (state.interruptFirst && release.assets.length === 1) process.exit(1);
} else if (verb === "--paginate") {
  if (state.unreadable) process.exit(5);
  console.log(JSON.stringify([[...(release ? [release] : []), ...(state.other ?? [])]]));
} else if (verb === "--allow-escape-sequences") {
  process.stdout.write(release.assets.find(a => a.id === Number(args.at(-1).split("/").at(-1))).bytes);
} else if (verb === "--method") {
  if (args[0] !== "PATCH" || !release.draft || release.assets.length !== 3) process.exit(3);
  release.draft = false;
  save();
} else if (command === "api" && verb.endsWith("/releases/1")) {
  console.log(JSON.stringify(release));
} else {
  process.exit(4);
}
`, { mode: 0o755 });
  writeFileSync(state, JSON.stringify({ interruptFirst: true }));
  const run = () => spawnSync("bash", [fileURLToPath(new URL("./publish-github.sh", import.meta.url)), dist], {
    encoding: "utf8", env: {
      ...process.env, PATH: `${dir}:${process.env.PATH}`, MOCK_RELEASE: state, GITHUB_REF_NAME: tag,
      GITHUB_REPOSITORY: "example/example", GITHUB_SHA: "b".repeat(40), CLI_VERSION: "0.0.0",
      MANIFEST_SHA256: hash, IS_PRERELEASE: "false",
    },
  });
  const readState = () => JSON.parse(readFileSync(state, "utf8"));
  assert.notEqual(run().status, 0);
  assert.equal(readState().release.draft, true);
  assert.equal(readState().release.assets.length, 1);
  const interrupted = readState();
  const newer = { tag_name: "cli/v0.0.1", draft: false };
  writeFileSync(state, JSON.stringify({ ...interrupted, other: [newer] }));
  assert.match(run().stderr, /Leave the older release/);
  assert.deepEqual(readState().release, interrupted.release);
  writeFileSync(state, JSON.stringify({ ...interrupted, unreadable: true }));
  assert.notEqual(run().status, 0);
  assert.deepEqual(readState().release, interrupted.release);
  writeFileSync(state, JSON.stringify({ ...interrupted, other: [{ ...newer, draft: true }] }));
  for (let attempt = 0; attempt < 2; attempt++) {
    const result = run();
    assert.equal(result.status, 0, result.stderr);
    assert.equal(readState().release.draft, false);
    assert.equal(readState().release.assets.length, 3);
  }
  const changed = readState();
  changed.release.assets[0].bytes = "unexpected published bytes";
  writeFileSync(state, JSON.stringify(changed));
  assert.notEqual(run().status, 0);
  assert.deepEqual(readState(), changed);
});
