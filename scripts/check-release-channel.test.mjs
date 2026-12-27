import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import { requireCurrentChannel } from "./check-release-channel.mjs";

test("only newer public versions in the same channel block a release, in SemVer order", () => {
  const examples = [
    ["1.9.9", "1.10.0"],
    ["1.0.0-beta.2", "1.0.0-beta.10"],
    ["1.0.0-beta.1", "1.0.0-beta.alpha"],
    ["1.0.0-beta", "1.0.0-beta.0"],
    ["1.0.0-beta.2", "1.0.0-rc.1"],
    ["9007199254740992.0.0", "9007199254740993.0.0"],
  ];
  for (const [older, newer] of examples) {
    assert.throws(() => requireCurrentChannel(older, [newer], "test"), /Leave the older release/);
    requireCurrentChannel(newer, [older, newer], "test");
  }
  requireCurrentChannel("1.0.0", ["2.0.0-beta.1", "1.0.0"], "latest");
  requireCurrentChannel("2.0.0-beta.2", ["2.0.0", "2.0.0-beta.1"], "next");
  assert.throws(() => requireCurrentChannel("1.0.0", ["unknown"], "test"), /SemVer/);
});

test("Homebrew rejects downgrades, unreadable versions and changed bytes at the same version", t => {
  const dir = mkdtempSync(join(tmpdir(), "flint-tap-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  mkdirSync(join(dir, "Formula"));
  const current = join(dir, "Formula", "flint.rb");
  const candidate = join(dir, "candidate.rb");
  const formula = version => `  version "${version}"\n`;
  writeFileSync(candidate, formula("1.2.0"));
  const script = fileURLToPath(new URL("./check-homebrew-update.sh", import.meta.url));
  for (const [contents, error] of [
    [formula("1.10.0"), /Leave the older release/],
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
