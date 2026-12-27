import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import { requireLatestReleaseTag } from "./check-release-tag.mjs";

process.env.GITHUB_REPOSITORY = "example/example";
const publicTags = (...pages) => () => ({
  status: 0,
  stdout: JSON.stringify(pages.map(page => page.map(name => ({ name })))),
});

test("release tags follow SemVer and stable and prerelease precedence", () => {
  for (const [older, newer] of [
    ["1.9.9", "1.10.0"],
    ["1.0.0-beta.2", "1.0.0-beta.10"],
    ["1.0.0-beta.1", "1.0.0-beta.alpha"],
    ["1.0.0-beta", "1.0.0-beta.0"],
    ["1.0.0-beta.2", "1.0.0-rc.1"],
    ["9007199254740992.0.0", "9007199254740993.0.0"],
    ["3.0.0-beta.1", "3.0.0"],
  ]) {
    const tags = publicTags([`cli/v${older}`], [`cli/v${newer}`]);
    assert.throws(() => requireLatestReleaseTag(`cli/v${older}`, tags), /Leave this release .* unfinished/);
    requireLatestReleaseTag(`cli/v${newer}`, tags);
  }
  requireLatestReleaseTag("cli/v3.0.0-beta.1", publicTags(["cli/v3.0.0-beta.1", "cli/v2.0.0", "cli/v0.24.1-beta.1"]));
  requireLatestReleaseTag("cli/v2.0.1", publicTags(["cli/v3.0.0-beta.1", "cli/v2.0.1"]));
});

test("the guard rejects an empty tag list or one containing only older tags", () => {
  for (const tags of [publicTags([]), publicTags(["cli/v2.0.0", "cli/v1.9.0"])]) {
    assert.throws(() => requireLatestReleaseTag("cli/v2.1.0", tags), /Cannot read GitHub release tags/);
  }
});

test("the guard logs invalid release tags and fails closed on unreadable results", t => {
  const warn = t.mock.method(console, "warn", () => {});
  requireLatestReleaseTag("cli/v2.1.0", publicTags(["cli/v2.1.0", "cli/v02.2.0", "cli/v3.0.0-beta.01", "other/v99.0.0"]));
  assert.deepEqual(warn.mock.calls.map(call => call.arguments[0]), [
    'Ignoring invalid release tag "cli/v02.2.0"', 'Ignoring invalid release tag "cli/v3.0.0-beta.01"',
  ]);
  for (const response of [{ status: 1 }, { status: 0, stdout: "{}" }, { status: 0, stdout: "[[{}]]" }]) {
    assert.throws(() => requireLatestReleaseTag("cli/v2.1.0", () => response), /Cannot read GitHub release tag/);
  }
});

test("each tag check fetches all GitHub pages with the workflow token and revalidates cached responses", () => {
  const env = process.env;
  try {
    process.env = { ...env, GITHUB_TOKEN: "workflow-token", GH_TOKEN: "tap-token" };
    let reads = 0;
    const run = (command, args, options) => {
      assert.equal(command, "gh");
      assert.deepEqual(args, ["api", "--paginate", "--slurp", "-H", "Cache-Control: no-cache", "repos/example/example/tags?per_page=100"]);
      assert.equal(options.env.GH_TOKEN, "workflow-token");
      return ++reads === 1 ? publicTags(["cli/v2.1.0"])() : publicTags(["cli/v2.1.0"], ["cli/v2.2.0"])();
    };
    requireLatestReleaseTag("cli/v2.1.0", run);
    assert.throws(() => requireLatestReleaseTag("cli/v2.1.0", run), /cli\/v2\.2\.0/);
  } finally {
    process.env = env;
  }
});

test("the tap may advance or verify an existing formula, but rejects different bytes for the same version", t => {
  const dir = mkdtempSync(join(tmpdir(), "flint-tap-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  mkdirSync(join(dir, "Formula"));
  const current = join(dir, "Formula", "flint.rb");
  const candidate = join(dir, "candidate.rb");
  const formula = version => `  version "${version}"\n`;
  writeFileSync(candidate, formula("1.2.0"));
  const script = fileURLToPath(new URL("./check-homebrew-update.sh", import.meta.url));
  for (const [contents, error] of [
    ["unknown", /Cannot read/],
    [formula("1.2.0") + "# different bytes\n", /different Homebrew bytes/],
    [formula("1.2.0"), null],
    [formula("1.1.0"), null],
  ]) {
    writeFileSync(current, contents);
    const result = spawnSync("bash", [script, dir, candidate], { encoding: "utf8" });
    if (error) {
      assert.notEqual(result.status, 0);
      assert.match(result.stderr, error);
    } else {
      assert.equal(result.status, 0, result.stderr);
    }
  }
});
