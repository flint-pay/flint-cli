import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";

const workflow = readFileSync(new URL("../.github/workflows/cli-release.yml", import.meta.url), "utf8");
// Job-level blocks have two-space indentation; nested steps cannot match.
const jobs = new Map([...workflow.matchAll(/^  ([\w-]+):\n([\s\S]*?)(?=^  [\w-]+:|$(?![\s\S]))/gm)]
  .map(([, name, body]) => [name, body]));

test("sandbox identity guard accepts API test mode and refuses unsafe contexts", () => {
  const sandbox = readFileSync(new URL("../.github/workflows/cli-sandbox-check.yml", import.meta.url), "utf8");
  const script = sandbox.match(/python3 - <<'PYTHON'\n([\s\S]*?)          PYTHON/)[1].replace(/^ {10}/gm, "");
  const valid = {mode: "test", merchant_id: "mer_fixture", sandbox_id: "test_fixture", auth_type: "api_key"};
  for (const [name, context, accepted] of [
    ["test", valid, true],
    ["live despite legacy field", {...valid, mode: "live", environment: "sandbox"}, false],
    ["missing mode", {...valid, mode: undefined, environment: "sandbox"}, false],
    ["unknown mode", {...valid, mode: "sandbox"}, false],
    ["missing merchant", {...valid, merchant_id: undefined}, false],
    ["missing sandbox", {...valid, sandbox_id: undefined}, false],
  ]) {
    const result = spawnSync("python3", ["-c", `
import io, json, urllib.request
urllib.request.urlopen = lambda request, timeout: io.StringIO(json.dumps({"data": ${JSON.stringify(context)}}))
${script}`], {
      encoding: "utf8",
      env: {...process.env, FLINT_BASE_URL: "https://api.staging.withflintpay.com", FLINT_API_KEY: "flint_test_fixture"},
    });
    assert.equal(result.status, accepted ? 0 : 1, `${name}: ${result.stderr}`);
    if (accepted) assert.deepEqual(JSON.parse(result.stdout), valid);
    else assert.match(result.stderr, /A configured staging sandbox identity is required/);
  }
});

test("GitHub update discovery waits for public npm installation readiness", () => {
  const github = jobs.get("publish-github");
  const needs = github.match(/^    needs: \[([^\]]+)\]/m)[1].split(",").map(value => value.trim());
  assert.ok(needs.includes("npm-readiness"), "GitHub publication must wait for registry propagation");

  const readiness = jobs.get("npm-readiness");
  assert.match(readiness, /needs: \[release, npm\]/,
    "An npm failure or pending approval must block readiness checks");
  assert.match(readiness, /os: \[ubuntu-latest, macos-latest\]/,
    "Readiness must cover runnable public installations on Linux and macOS");
  assert.match(readiness, /runs-on: \$\{\{ matrix\.os \}\}/);
  assert.match(readiness, /run: bash scripts\/verify-npm-install\.sh/);
  assert.match(readiness, /CLI_VERSION: \$\{\{ needs\.release\.outputs\.cli_version \}\}/);
  assert.match(readiness, /NPM_TAG: \$\{\{ needs\.release\.outputs\.npm_tag \}\}/);
});

const dependencies = name => {
  const value = jobs.get(name).match(/^    needs: (.+)$/m)?.[1];
  return value ? value.replace(/[\[\]]/g, "").split(",").map(item => item.trim()) : [];
};

test("npm is the single approval and every publisher depends on it", () => {
  const prerequisites = name => new Set(dependencies(name).flatMap(dep => [dep, ...prerequisites(dep)]));
  assert.deepEqual([...jobs.keys()].filter(name => /^    environment: npm$/m.test(jobs.get(name))), ["npm"]);
  assert.deepEqual(dependencies("npm"), ["release", "sandbox-listener-e2e", "install-preflight"]);
  assert.ok(prerequisites("npm").has("verify"));
  for (const publisher of ["docker", "publish-github", "homebrew"]) {
    assert.ok(prerequisites(publisher).has("npm"));
    assert.doesNotMatch(jobs.get(publisher), /always\(\)|!cancelled\(\)/);
  }
  assert.doesNotMatch(workflow, /CLI_RELEASE_REVIEW_|overwrite: true/);
});

test("both CLI images require a persistent destination for one-time secrets", () => {
  for (const file of ["Dockerfile", ".github/release.Dockerfile"]) {
    const source = readFileSync(new URL(`../${file}`, import.meta.url), "utf8");
    const runtime = source.split(/^FROM /im).at(-1);
    assert.match(runtime, /^ENV FLINT_CLI_CONTAINER=true$/m, file);
  }
});

test("install checks and publishers use the same immutable release artifact", () => {
  for (const name of ["sandbox-listener-e2e", "install-preflight", "npm", "docker", "publish-github", "homebrew"]) {
    const job = jobs.get(name);
    assert.match(job, /artifact-ids?: \$\{\{ needs\.release\.outputs\.artifact_id \}\}/);
    assert.match(job, /needs\.release\.outputs\.manifest_sha256/);
    assert.doesNotMatch(job, /build-push-action|go build|npm pack|scripts\/package-npm/);
  }
  const release = jobs.get("release");
  assert.doesNotMatch(release, /(?:contents|packages|attestations): write|push: true/);
  assert.match(release, /name: flint-cli-release-\$\{\{ github.run_attempt \}\}/);
  assert.match(release, /outputs: type=oci,/);
  assert.match(release, /provenance: mode=max/);
  assert.match(release, /sbom: true/);
  assert.match(release, /dist\/server\.json/);
  assert.match(jobs.get("publish-github"), /release-manifest\.mjs verify dist archives/);
  assert.match(jobs.get("homebrew"), /release-manifest\.mjs verify dist homebrew/);
  assert.match(jobs.get("homebrew"), /is_prerelease == 'false'/);
  assert.match(jobs.get("verify-published"), /needs\.docker\.result == 'success'/);
});

test("the release sandbox step retries only a stream connection failure", t => {
  const step = jobs.get("sandbox-listener-e2e").split("      - name: Exercise listener forwarding and signature verification")[1];
  assert.match(step, /^        shell: bash$/m);
  const run = step.match(/^        run: \|\n((?:^ {10}.*\n)+)/m)[1].replace(/^ {10}/gm, "");
  const dir = mkdtempSync(join(tmpdir(), "flint-sandbox-retry-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  mkdirSync(join(dir, "scripts"));
  writeFileSync(join(dir, "scripts", "release-manifest.mjs"), "");
  for (const command of ["tar", "npm"]) {
    writeFileSync(join(dir, command), "#!/bin/bash\nexit 0\n", { mode: 0o755 });
  }
  writeFileSync(join(dir, "scripts", "test-sandbox-listener.sh"), `
count="$(cat calls 2>/dev/null || echo 0)"
echo "$((count + 1))" > calls
if [[ "$count" == 0 ]]; then result="$FIRST"; else result="$SECOND"; fi
if [[ "$result" == success ]]; then exit 0; fi
printf '{"code":"%s"}\n' "$result" >&2
exit 1
`);
  for (const [first, second, status, calls] of [
    ["success", "OTHER", 0, 1],
    ["OTHER", "success", 1, 1],
    ["STREAM_NOT_CONNECTED", "success", 0, 2],
    ["STREAM_NOT_CONNECTED", "STREAM_NOT_CONNECTED", 1, 2],
  ]) {
    writeFileSync(join(dir, "calls"), "0");
    const result = spawnSync("bash", ["--noprofile", "--norc", "-eo", "pipefail", "-c", run], {
      encoding: "utf8", cwd: dir, env: {
        ...process.env, PATH: `${dir}:${process.env.PATH}`, RUNNER_TEMP: dir,
        FLINT_API_KEY: "flint_test_fixture", FIRST: first, SECOND: second,
      },
    });
    assert.equal(result.status, status, result.stderr);
    assert.equal(Number(readFileSync(join(dir, "calls"), "utf8")), calls);
  }
});

test("snapshot and release prepare packages on Linux before the OS install matrix", () => {
  const ci = readFileSync(new URL("../.github/workflows/ci.yml", import.meta.url), "utf8");
  const install = readFileSync(new URL("../.github/workflows/install-checks.yml", import.meta.url), "utf8");
  for (const source of [ci, jobs.get("release")]) {
    assert.match(source, /runs-on: ubuntu-latest/);
    assert.match(source, /bash scripts\/prepare-release-packages\.sh/);
    assert.match(source, /dist\/npm-packages\/\*\.tgz/);
    assert.match(source, /dist\/flint\.rb/);
  }
  assert.match(install, /os: \[ubuntu-latest, macos-latest, windows-latest\]/);
  assert.match(install, /run: node scripts\/test-install\.mjs/);
  assert.doesNotMatch(install, /prepare-release-packages|run: npm pack|package-npm/);
});

test("a Homebrew write uses the live release tags and the CLI repository token", t => {
  const step = jobs.get("homebrew").split("      - name: Publish Homebrew formula")[1];
  const run = step.match(/^        run: \|\n((?:^ {10}.*\n)+)/m)[1].replace(/^ {10}/gm, "");
  const dir = mkdtempSync(join(tmpdir(), "flint-tap-publish-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const tap = join(dir, "tap");
  const working = join(dir, "working");
  mkdirSync(join(working, "dist"), { recursive: true });
  const scripts = join(working, "scripts");
  mkdirSync(scripts);
  for (const name of ["check-homebrew-update.sh", "check-release-tag.mjs", "release-version.mjs"]) {
    copyFileSync(fileURLToPath(new URL(name, import.meta.url)), join(scripts, name));
  }
  const git = (...args) => {
    const result = spawnSync("git", args, { encoding: "utf8" });
    assert.equal(result.status, 0, result.stderr);
    return result.stdout.trim();
  };
  git("init", tap);
  mkdirSync(join(tap, "Formula"));
  writeFileSync(join(tap, "Formula", "flint.rb"), '  version "2.0.0"\n');
  git("-C", tap, "add", "Formula/flint.rb");
  git("-C", tap, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.com", "commit", "-m", "Initial formula");
  git("-C", tap, "config", "receive.denyCurrentBranch", "updateInstead");
  const initial = git("-C", tap, "rev-parse", "HEAD");
  writeFileSync(join(working, "dist", "flint.rb"), '  version "2.1.0"\n');
  writeFileSync(join(dir, "gh"), `#!/usr/bin/env bash
set -eu
case "$1" in
  auth) test "$GH_TOKEN" = tap-token ;;
  repo) test "$GH_TOKEN" = tap-token; git clone "$TEST_TAP" "$4" ;;
  api) test "$GH_TOKEN" = workflow-token; test "$TAG_DATA" != unreadable; printf '%s\\n' "$TAG_DATA" ;;
  *) exit 1 ;;
esac
`, { mode: 0o755 });
  for (const [tags, error] of [
    ['[[{"name":"cli/v2.2.0"},{"name":"cli/v2.1.0"}]]', /Leave this release .* unfinished/],
    ["unreadable", /Cannot read GitHub release tags/],
    ['[[{"name":"cli/v2.1.0"}]]', null],
    ['[[{"name":"cli/v2.1.0"}]]', null],
  ]) {
    const result = spawnSync("bash", ["-eo", "pipefail", "-c", run], {
      encoding: "utf8", cwd: working, env: {
        ...process.env, PATH: `${dir}:${process.env.PATH}`, TEST_TAP: tap, TAG_DATA: tags,
        TMPDIR: dir, GITHUB_REPOSITORY: "example/example", GITHUB_REF_NAME: "cli/v2.1.0",
        GITHUB_TOKEN: "workflow-token", GH_TOKEN: "tap-token", CLI_VERSION: "2.1.0",
      },
    });
    if (error) {
      assert.notEqual(result.status, 0);
      assert.match(result.stderr, error);
      assert.equal(git("-C", tap, "rev-parse", "HEAD"), initial);
    } else {
      assert.equal(result.status, 0, result.stderr);
      assert.equal(readFileSync(join(tap, "Formula", "flint.rb"), "utf8"), '  version "2.1.0"\n');
      assert.equal(git("-C", tap, "rev-list", "--count", "HEAD"), "2");
    }
  }
});

test("all four publishers authorize live tag reads with the workflow token", () => {
  for (const job of ["npm", "docker", "publish-github", "homebrew"]) {
    const body = jobs.get(job);
    assert.match(body, /^      contents: (read|write)$/m);
    assert.match(body, /GITHUB_TOKEN: \$\{\{ github\.token \}\}/);
  }
});
