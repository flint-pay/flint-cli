import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { spawnSync } from "node:child_process";
import { mkdir, mkdtemp, readFile, rm, symlink, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import test from "node:test";
import { createManifest, releaseFiles, verifyManifest, verifyFiles } from "./release-manifest.mjs";
import { publishContainer, registryDigest } from "./publish-container.mjs";
import { publishNpm } from "./publish-npm.mjs";

const commit = "a".repeat(40), schema = "b".repeat(64), date = "2026-10-06T12:00:00Z";
// Synthetic bytes exercise the gate and publisher decisions. They are not OCI
// images, npm payloads, or evidence of a Docker build or registry publication.
const raw = Buffer.from('{"schemaVersion":2,"manifests":[]}');
const digest = `sha256:${createHash("sha256").update(raw).digest("hex")}`;
const hash = bytes => createHash("sha256").update(bytes).digest("hex");

async function fixture(t, tag = "cli/v0.0.0-test.1") {
  const directory = await mkdtemp(join(tmpdir(), "flint-publication-gate-"));
  t.after(() => rm(directory, { recursive: true, force: true }));
  for (const file of Object.values(releaseFiles(tag)).flat()) {
    await mkdir(dirname(join(directory, file)), { recursive: true });
    await writeFile(join(directory, file), file === "container-digest.txt" ? `${digest}\n` : `synthetic ${file}\n`);
  }
  const manifest = await createManifest(directory, tag, commit, date, schema);
  const bytes = `${JSON.stringify(manifest, null, 2)}\n`;
  await writeFile(join(directory, "release.json"), bytes);
  return { directory, tag, commit, reviewHash: hash(bytes), authfile: "/synthetic/auth.json", manifest, bytes };
}

test("the manifest requires the recorded hash and exact source identity", async t => {
  const f = await fixture(t);
  verifyManifest(f.bytes, f.reviewHash, f.tag, commit);
  for (const anchor of [undefined, "", "0".repeat(64)]) {
    assert.throws(() => verifyManifest(f.bytes, anchor, f.tag, commit));
  }
  assert.throws(() => verifyManifest(f.bytes, f.reviewHash, "cli/v0.0.0-test.2", commit), /another tag/);
  assert.throws(() => verifyManifest(f.bytes, f.reviewHash, f.tag, "c".repeat(40)), /another source commit/);
  const omitted = structuredClone(f.manifest);
  delete omitted.files["container.oci.tar"];
  const bytes = JSON.stringify(omitted);
  assert.throws(() => verifyManifest(bytes, hash(bytes), f.tag, commit), /every publication artifact/);
});

test("every archive, checksum, npm tarball, formula, and OCI byte is gated", async t => {
  const f = await fixture(t);
  for (const [group, files] of Object.entries(releaseFiles(f.tag))) {
    for (const file of files) {
      const path = join(f.directory, file), original = await readFile(path);
      await writeFile(path, Buffer.concat([original, Buffer.from("changed")]));
      await assert.rejects(verifyFiles(f.directory, group, f.bytes, f.reviewHash, f.tag, commit), /artifact differs/);
      await assert.rejects(verifyFiles(f.directory, "all", f.bytes, f.reviewHash, f.tag, commit), /artifact differs/);
      await writeFile(path, original);
    }
    await verifyFiles(f.directory, group, f.bytes, f.reviewHash, f.tag, commit);
  }
  const wrongIntegrity = structuredClone(f.manifest);
  wrongIntegrity.npm[0].integrity = "sha512-wrong";
  const bytes = JSON.stringify(wrongIntegrity);
  await assert.rejects(verifyFiles(f.directory, "npm", bytes, hash(bytes), f.tag, commit), /npm integrity differs/);
});

test("unreviewed archives, missing artifacts, and symlink payloads stop comparison", async t => {
  const f = await fixture(t);
  const extra = join(f.directory, "unreviewed.tar.gz");
  await writeFile(extra, "extra");
  await assert.rejects(createManifest(f.directory, f.tag, commit, date, schema), /Unexpected publication archives/);
  await assert.rejects(verifyFiles(f.directory, "archives", f.bytes, f.reviewHash, f.tag, commit), /Unexpected publication archives/);
  await rm(extra);
  const path = join(f.directory, "container.oci.tar");
  await rm(path);
  await assert.rejects(createManifest(f.directory, f.tag, commit, date, schema), { code: "ENOENT" });
  await symlink(join(f.directory, "flint.rb"), path);
  await assert.rejects(createManifest(f.directory, f.tag, commit, date, schema), /regular artifact/);
});

test("manifest creation records the written bytes and shows the approver their digests", async t => {
  const f = await fixture(t);
  await rm(join(f.directory, "release.json"));
  const result = spawnSync(process.execPath, [new URL("./release-manifest.mjs", import.meta.url).pathname,
    "create", f.directory, f.tag, commit, date, schema], {
    encoding: "utf8", env: { ...process.env, GITHUB_OUTPUT: join(f.directory, "outputs"), GITHUB_STEP_SUMMARY: join(f.directory, "summary") },
  });
  assert.equal(result.status, 0, result.stderr);
  assert.equal(await readFile(join(f.directory, "release.json"), "utf8"), f.bytes);
  assert.equal(await readFile(join(f.directory, "outputs"), "utf8"), `manifest_sha256=${f.reviewHash}\n`);
  const summary = await readFile(join(f.directory, "summary"), "utf8");
  for (const value of ["CHANGELOG.md", commit, f.reviewHash, digest, ...Object.values(f.manifest.files)]) {
    assert.ok(summary.includes(value), `Missing approval detail ${value}`);
  }
});

test("container registry failures establish absence only with explicit not-found errors", () => {
  assert.equal(registryDigest({ status: 0, stdout: raw }), digest);
  assert.equal(registryDigest({ status: 1, stderr: Buffer.from("reading manifest: manifest unknown") }), null);
  for (const error of ["unauthorized", "denied", "TLS handshake timeout", "connection refused", "503 Service Unavailable"]) {
    assert.throws(() => registryDigest({ status: 1, stderr: Buffer.from(error) }), /Cannot establish/);
  }
  assert.throws(() => registryDigest({ status: null, error: new Error("skopeo unavailable") }), /Cannot establish/);
  assert.throws(() => registryDigest({ status: 0, stdout: raw, error: new Error("EPERM") }), /Cannot establish/);
  assert.throws(() => registryDigest({ status: 0, stdout: Buffer.from("invalid") }));
});

process.env.GITHUB_REPOSITORY = "example/example";
const gitTags = (...tags) => ({ status: 0, stdout: JSON.stringify([tags.map(name => ({ name }))]) });
const missingNpm = { status: 1, stdout: '{"error":{"code":"E404"}}' };

test("container retries verify existing version digests without overwriting versions", async t => {
  const f = await fixture(t);
  for (const state of ["same", "different", "missing", "unauthorized", "timeout"]) {
    const copies = [];
    let inspected = false;
    const run = (command, args) => {
      if (command === "gh") return gitTags(f.tag);
      assert.equal(command, "skopeo");
      const reference = args.at(-1);
      if (args[0] === "copy") {
        copies.push(args);
        return { status: 0 };
      }
      if (reference.startsWith("oci-archive:")) return { status: 0, stdout: raw };
      if (!inspected) {
        inspected = true;
        if (state === "different") return { status: 0, stdout: Buffer.from('{"different":true}') };
        if (state === "missing") return { status: 1, stderr: Buffer.from("manifest unknown") };
        if (state === "unauthorized" || state === "timeout") return { status: 1, stderr: Buffer.from(state) };
      }
      return { status: 0, stdout: raw };
    };
    if (["different", "unauthorized", "timeout"].includes(state)) await assert.rejects(publishContainer(f, run));
    else await publishContainer(f, run);
    assert.equal(copies.length, state === "missing" ? 1 : 0, state);
    if (copies.length) {
      assert.ok(copies[0].includes("--all"));
      assert.ok(copies[0].includes("--preserve-digests"));
      assert.ok(copies[0].at(-2).startsWith("oci-archive:"));
      assert.match(copies[0].at(-1), /:v0\.0\.0-test\.1$/);
    }
  }
});

test("container publication verifies its exported and final digest and preserves stable latest routing", async t => {
  const f = await fixture(t, "cli/v0.0.0");
  const copies = [];
  let updatedLatest = false;
  await publishContainer(f, (command, args) => {
    if (command === "gh") return gitTags(f.tag);
    if (args[0] === "copy") {
      copies.push(args);
      updatedLatest = true;
      return { status: 0 };
    }
    if (args.at(-1).endsWith(":latest") && !updatedLatest) return { status: 1, stderr: "manifest unknown" };
    return { status: 0, stdout: raw };
  });
  assert.equal(copies.length, 1, "An existing version is immutable; only stable latest is copied");
  assert.ok(copies[0].at(-2).endsWith(`@${digest}`));
  assert.ok(copies[0].at(-1).endsWith(":latest"));
  await assert.rejects(publishContainer(f, () => ({ status: 0, stdout: Buffer.from('{"wrong":true}') })), /Prepared OCI manifest/);
  let versionChecks = 0;
  await assert.rejects(publishContainer(f, (command, args) => {
    if (command === "gh") return gitTags(f.tag);
    if (args[0] === "copy") return { status: 0 };
    if (args.at(-1).startsWith("oci-archive:")) return { status: 0, stdout: raw };
    if (++versionChecks === 1) return { status: 1, stderr: Buffer.from("manifest unknown") };
    return { status: 0, stdout: Buffer.from('{"wrong":true}') };
  }), /Published container digest/);
});

test("npm publishes frozen tarballs in platform-before-wrapper order and verifies retries", async t => {
  for (const tag of ["cli/v0.0.0-test.1", "cli/v0.0.0"]) {
    const f = await fixture(t, tag), publications = [];
    let tagChecks = 0;
    await publishNpm(f, (command, args) => {
      if (command === "gh") {
        tagChecks++;
        return gitTags(tag, "cli/v0.0.0-test.0");
      }
      assert.equal(command, "npm");
      if (args[0] === "view") {
        assert.equal(args[2], "dist.integrity");
        return missingNpm;
      }
      assert.equal(tagChecks, publications.length + 1, "Check live tags before every npm write");
      publications.push(args);
      return { status: 0 };
    });
    assert.deepEqual(publications.map(args => args[1]), f.manifest.npm.map(item => join(f.directory, item.filename)));
    assert.ok(publications.every(args => args.at(-1) === (tag.includes("-") ? "next" : "latest")));
    await publishNpm(f, (command, args) => {
      assert.equal(args[0], "view", "Retries must not write existing npm versions");
      return { status: 0, stdout: JSON.stringify(f.manifest.npm.find(item => args[1].startsWith(`${item.name}@`)).integrity) };
    });
    await publishNpm(f, (command, args) => {
      assert.equal(args[0], "view", "npm 12 array output must also verify existing versions");
      return { status: 0, stdout: JSON.stringify([f.manifest.npm.find(item => args[1].startsWith(`${item.name}@`)).integrity]) };
    });
    for (const result of [{ status: 0, stdout: '"sha512-wrong"' }, { status: 0, stdout: '["sha512-wrong"]' }, { status: 0, stdout: '["sha512-a","sha512-b"]' }, { status: 1, stdout: '{"error":{"code":"E401"}}' }, { status: 1, stdout: "network error" }]) {
      await assert.rejects(publishNpm(f, () => result));
    }
  }
});

test("publisher byte checks reject changes before any registry read or write", async t => {
  const f = await fixture(t);
  const run = () => assert.fail("A changed reviewed payload cannot reach a registry");
  await writeFile(join(f.directory, "container.oci.tar"), "changed");
  await assert.rejects(publishContainer(f, run), /artifact differs/);
  await assert.rejects(publishNpm(f, run), /artifact differs/);
  await writeFile(join(f.directory, "container.oci.tar"), "synthetic container.oci.tar\n");
  await writeFile(join(f.directory, f.manifest.npm[0].filename), "changed");
  await assert.rejects(publishNpm(f, run), /artifact differs/);
});

test("an ambiguous npm failure is reconciled by readback without another write", async t => {
  const f = await fixture(t);
  const wrapper = f.manifest.npm.at(-1);
  let writes = 0;
  let wrapperReads = 0;
  const run = (command, args) => {
    if (args[0] === "publish") {
      writes++;
      assert.equal(args[1], join(f.directory, wrapper.filename));
      return { status: 1 };
    }
    if (command === "gh") return gitTags(f.tag);
    const item = f.manifest.npm.find(({ name }) => args[1].startsWith(`${name}@`));
    if (item === wrapper && ++wrapperReads <= 2) return { status: 1, stdout: '{"error":{"code":"E404"}}' };
    return { status: 0, stdout: JSON.stringify([item.integrity]) };
  };
  await publishNpm(f, run, async () => {});
  assert.equal(writes, 1);
});

test("npm refuses an older tag or unreadable tags even for an unpublished package", async t => {
  const f = await fixture(t, "cli/v2.1.0");
  for (const [tags, error] of [
    [gitTags(f.tag, "cli/v2.2.0"), /Leave this release .* unfinished/],
    [{ status: 1 }, /Cannot read GitHub release tags/],
  ]) {
    await assert.rejects(publishNpm(f, (command, args) => {
      if (command === "gh") return tags;
      assert.deepEqual([args[0], args[2]], ["view", "dist.integrity"]);
      return missingNpm;
    }), error);
  }
});

test("GHCR refuses version and latest writes on an older tag or unreadable tags", async t => {
  const f = await fixture(t, "cli/v2.1.0");
  for (const [tags, error] of [
    [gitTags(f.tag, "cli/v2.2.0"), /Leave this release .* unfinished/],
    [{ status: 1 }, /Cannot read GitHub release tags/],
  ]) {
    for (const existing of [true, false]) {
      await assert.rejects(publishContainer(f, (command, args) => {
        if (command === "gh") return tags;
        assert.equal(args[0], "inspect");
        if (args.at(-1).startsWith("oci-archive:") || (existing && args.at(-1).endsWith(":v2.1.0"))) {
          return { status: 0, stdout: raw };
        }
        return { status: 1, stderr: "manifest unknown" };
      }), error);
    }
  }
});

test("GHCR rereads tags between the version write and the latest write", async t => {
  const f = await fixture(t, "cli/v2.1.0");
  let copied = false;
  await assert.rejects(publishContainer(f, (command, args) => {
    if (command === "gh") return copied ? gitTags(f.tag, "cli/v2.2.0") : gitTags(f.tag);
    const destination = args.at(-1);
    if (args[0] === "copy") {
      assert.match(destination, /:v2\.1\.0$/);
      assert.equal(copied, false);
      copied = true;
      return { status: 0 };
    }
    if (destination.startsWith("oci-archive:") || (copied && destination.endsWith(":v2.1.0"))) {
      return { status: 0, stdout: raw };
    }
    return { status: 1, stderr: "manifest unknown" };
  }), /Leave this release .* unfinished/);
  assert.equal(copied, true);
});
