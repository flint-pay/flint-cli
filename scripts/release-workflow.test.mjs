import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { readFileSync } from "node:fs";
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
