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
  const tag = "cli/v2.1.0";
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
  if (args.at(-1).includes("/tags?")) {
    if (state.unreadable) process.exit(5);
    const names = state.tags ?? ["cli/v2.1.0"];
    if (state.tagAppearsBeforePublish && release?.assets.length === 3) names.push("cli/v2.2.0");
    console.log(JSON.stringify([names.map(name => ({ name }))]));
  } else {
    const listed = release && !state.listingsBeforeDraft;
    if (release && state.listingsBeforeDraft) {
      state.listingsBeforeDraft--;
      save();
    }
    console.log(JSON.stringify([listed ? [release] : []]));
  }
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

  const run = () => spawnSync("bash", [fileURLToPath(new URL("./publish-github.sh", import.meta.url)), dist], {
    encoding: "utf8", env: {
      ...process.env, PATH: `${dir}:${process.env.PATH}`, MOCK_RELEASE: state, GITHUB_REF_NAME: tag,
      GITHUB_REPOSITORY: "example/example", GITHUB_SHA: "b".repeat(40), CLI_VERSION: "2.1.0",
      MANIFEST_SHA256: hash, IS_PRERELEASE: "false",
    },
  });
  const readState = () => JSON.parse(readFileSync(state, "utf8"));
  for (const [config, error] of [
    [{ tags: ["cli/v2.1.0", "cli/v2.2.0"] }, /Leave this release .* unfinished/],
    [{ unreadable: true }, /Cannot read GitHub release tags/],
  ]) {
    writeFileSync(state, JSON.stringify(config));
    assert.match(run().stderr, error);
    assert.deepEqual(readState(), config, "No draft creation when the tag check fails");
  }
  writeFileSync(state, JSON.stringify({ interruptFirst: true, listingsBeforeDraft: 1 }));
  assert.notEqual(run().status, 0);
  assert.equal(readState().release.draft, true);
  assert.equal(readState().release.assets.length, 1);

  writeFileSync(state, JSON.stringify({ ...readState(), tagAppearsBeforePublish: true }));
  assert.match(run().stderr, /Leave this release .* unfinished/);
  assert.equal(readState().release.draft, true);
  assert.equal(readState().release.assets.length, 3);
  writeFileSync(state, JSON.stringify({ release: readState().release }));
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
