import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

test("the README, migration guide and npm page publish the same exit codes", () => {
  function table(file) {
    const text = readFileSync(new URL("../" + file, import.meta.url), "utf8");
    const match = text.match(/^\| Exit \| Meaning \|\n(?:\|[^\n]+\n)+/m);
    assert.ok(match, "Missing exit codes in " + file);
    return match[0];
  }

  const readme = table("README.md");
  assert.deepEqual([...readme.matchAll(/^\| (\d+) \|/gm)].map(row => Number(row[1])), [0, 1, 2, 3, 4, 5, 6, 7, 70]);
  for (const file of ["docs/migrating-3.0.md", "npm/README.md"]) {
    assert.equal(table(file), readme, file);
  }
});
