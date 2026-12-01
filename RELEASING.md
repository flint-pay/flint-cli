# Releasing the Flint CLI

The CLI follows the [Flint SDK release process](https://github.com/flint-pay/flint-sdks/blob/main/RELEASING.md): prepare a release PR, merge a reviewed commit to `main`, tag that commit, publish immutable versions, then verify installation from each public channel.

The CLI version is independent of the API version and SDK package versions. One `cli/vX.Y.Z` tag supplies the version for the binary, npm packages, Homebrew formula, and container. The development versions in `npm/package.json` and `server.json` are replaced during packaging (`scripts/package-npm.mjs` writes the stamped MCP registry manifest to `dist/server.json`); do not bump them manually. Stable versions use npm `latest`; prereleases such as `cli/v0.1.0-beta.1` use `next` and do not update Homebrew or the container's `latest` tag. Release tags do not accept SemVer build metadata (`+build`).

## One-time setup

1. Keep `flint-pay/flint-cli` public. The manual installer and Homebrew download its GitHub Release assets anonymously; npm provenance also requires a public source repository. Merge `.github/workflows/cli-release.yml` before configuring publication.
2. Create the public `flint-pay/homebrew-tap` repository with an initial README commit. The release workflow writes `Formula/flint.rb` to its default branch. Add `HOMEBREW_TAP_TOKEN` as a secret in the CLI repository: use a fine-grained GitHub token restricted to the tap with Contents read/write permission, authorized for the organization. The CLI repository's default `GITHUB_TOKEN` cannot write to another repository.
3. Create the GitHub environment `cli-release-staging-sandbox`, require reviewer `athammer` with self-review allowed, and restrict deployment policies to the `main` branch and `cli/v*` tags. Add the environment secret `FLINT_TEST_API_KEY` with a disposable staging sandbox key. Both sandbox workflows run against `https://api.staging.withflintpay.com`; the listener check creates a disposable JWT endpoint and customer, validates a server-signed delivery with the Node SDK, and removes the endpoint. It must never use a live key.

   The old `cli-release-sandbox` environment is unused and can be deleted by a repository admin.
4. Create the GitHub environment `npm`, using the same naming convention as the SDK repository. Restrict it to release tags, require maintainer approval, and prevent self-approval. The `publication-approval` job uses this environment as the shared barrier for npm, GitHub, Homebrew, and GHCR. Configure a GitHub Actions trusted publisher on **each** of these npm packages:

   - `@flintpay/cli`
   - `@flintpay/cli-darwin-arm64`
   - `@flintpay/cli-darwin-amd64`
   - `@flintpay/cli-linux-arm64`
   - `@flintpay/cli-linux-amd64`
   - `@flintpay/cli-windows-amd64`

   Use organization `flint-pay`, repository `flint-cli`, workflow filename **`cli-release.yml`** (not its path), and environment **`npm`**. Allow direct `npm publish`. The npm scope is `flintpay`; the GitHub organization is `flint-pay`. The workflow uses GitHub-hosted runners and `id-token: write`, with a pinned npm version supporting OIDC. No permanent npm token is needed in GitHub.
5. If the npm packages do not exist yet, bootstrap them from a reviewed prerelease using an authenticated maintainer npm session, then configure trusted publishing in their package settings. Follow the preparation steps below, run `npm login`, publish the five prepared platform directories first, and publish the wrapper last with `npm publish <directory> --access public --tag next`. Do not publish empty placeholder packages. Local publication does not use GitHub OIDC; do not add `--provenance` locally. Reserve that prerelease version, keep its source tag and artifacts, and use a new version for the first full workflow release. Package settings may require interactive two-factor authentication.
6. Protect `main` with required CI/review and protect `cli/v*` tags against updates/deletion. The workflow checks main ancestry, but repository rules establish who may approve and tag a release. The existing container channel also requires GitHub Actions package write access; make the GHCR package public if it is intended for anonymous installation.

References: [npm trusted publishing](https://docs.npmjs.com/trusted-publishers/), [GitHub environments](https://docs.github.com/en/actions/how-tos/deploy/configure-and-manage-deployments/manage-environments), and [Homebrew taps](https://docs.brew.sh/How-to-Create-and-Maintain-a-Tap).

## Prepare a release PR

1. Choose a new, unused version. Use patch releases for compatible fixes, minor releases for compatible additions, and the appropriate breaking-change bump. Before 1.0, review breaking changes explicitly and bump the minor version. Prerelease changes need a new prerelease counter.
2. Include the user-facing changes, installation documentation, and migration notes in the PR. Update `internal/spec/openapi.json` and regenerate `coverage.json` only if the API snapshot changed.
3. Run the checks:

   ```sh
   make contract
   go vet ./...
   node --test scripts/*.test.mjs
   ```

4. Prepare packages locally when changing distribution code. Use Go 1.25.14, GoReleaser 2.17.0, and Node/npm compatible with the release workflow. `--clean` replaces the ignored `dist/` directory; preserve an earlier preparation if needed for comparison.

   ```sh
   export CLI_VERSION=0.1.0-beta.1 # replace with the version under review
   export FLINT_CLI_VERSION="$CLI_VERSION"
   export BUILD_DATE="$(git show -s --format=%cI HEAD)"
   export FLINT_SCHEMA_HASH="$(shasum -a 256 internal/spec/openapi.json | awk '{print $1}')"
   goreleaser release --snapshot --clean
   node scripts/test-install.mjs
   # On a Mac without flint installed:
   bash scripts/test-homebrew.sh
   ```

   This builds but does not publish. The installation test checks the native archive checksum and version, installs actual npm tarballs into a clean consumer without registry access, and tests the Unix installer with local download fixtures, including rejection of a bad checksum. The Homebrew test creates a temporary tap and installs the generated formula using local archives, then removes the installation and tap.
PR and main-branch CI also build snapshot archives and run the same macOS, Linux, Windows, and Homebrew installation checks used by the release workflow; no sandbox key or publication is needed.

5. Review and merge after CI passes. Tag the exact reviewed commit on `main`, never the current feature branch by accident.

## Publish the reviewed commit

Run **CLI Sandbox Check** from `main` and approve its `cli-release-staging-sandbox` deployment before tagging. This checks the configured staging sandbox credential and webhook forwarding without publishing. Failures report CLI error codes without exposing signed frames.

Check that the version is unused on GitHub and all six npm packages. A registry authentication or network error does not establish that a version is available.

```sh
git fetch origin main --tags
git log -1 --oneline origin/main
# Replace this example with the approved, unused version.
git tag -a cli/v0.1.0-beta.1 origin/main -m 'Flint CLI 0.1.0-beta.1'
git push origin cli/v0.1.0-beta.1
gh run list --workflow cli-release.yml --limit 5
```

Approve the release run's `cli-release-staging-sandbox` deployment when prompted by GitHub. The workflow validates the tag and main ancestry, runs CI and the sandbox check, builds archives once, and runs installation tests on macOS, Linux, and Windows before any publication. Homebrew is tested on macOS using the generated formula. It prepares the six actual npm tarballs and formula, and exports a multi-platform OCI container archive with provenance and SBOM without pushing it.

Before approving publication, independently review the frozen artifacts and `flint-cli-candidate-manifest` workflow artifact. The manifest records the exact tag, source commit, build date, schema hash, archive/checksum/formula/npm/OCI file SHA-256 hashes, all six npm SHA-512 integrities, and the exported container manifest digest. Archive and npm bytes must match the previously frozen release review. The container requires review of the actual exported OCI bytes and digest; a source inspection or unavailable Docker daemon does not establish container identity. If a container rebuild changes bytes or provenance, stop and obtain fresh artifact review.

Set the repository variables `CLI_RELEASE_REVIEW_MANIFEST` to the exact independently approved JSON bytes and `CLI_RELEASE_REVIEW_SHA256` to their externally recorded SHA-256. These public values must be set by the release approver, outside the build workflow. GitHub strips the manifest's trailing newline when storing a variable, and the comparison hashes the stored bytes, so take the SHA-256 of the stored value: `gh variable set CLI_RELEASE_REVIEW_MANIFEST < candidate-release.json`, then hash `gh api repos/flint-pay/flint-cli/actions/variables/CLI_RELEASE_REVIEW_MANIFEST --jq .value | head -c -1`. Missing values, a wrong tag/commit, or any artifact difference fail `frozen-compare` before any publisher can run. After reviewing an initially held hosted build, rerun only the failed comparison and downstream jobs from that original run, retaining its successful build artifacts. The candidate manifest is regenerated from those same files. Do not rerun successful build jobs to substitute different artifacts.

After comparison succeeds, approve the `publication-approval` deployment through the protected `npm` environment. Every publisher waits for this barrier and verifies its downloaded files against the carried frozen manifest and approved hash. npm retains its own `npm` environment for trusted publishing and publishes the exact reviewed tarballs, with platform packages before the wrapper. The `npm-readiness` job then downloads all five public platform packages and checks their versions and executable contents, installs and runs the native CLI on macOS and Linux, and verifies the npm dist-tag. GitHub publication waits for both readiness checks because GitHub releases drive CLI update discovery. GHCR copies the exact reviewed OCI archive with all manifests and digest preservation after the shared barrier. Stable releases update the public tap after the npm, GitHub, and container publishing jobs succeed.

GitHub Releases retain the binary archives and `checksums.txt`; the workflow also creates build provenance attestations. npm packages embed the same binaries. The container is prepared separately from the same commit and build metadata, then published from the reviewed OCI archive without rebuilding.

## Verify publication

The `verify-published` job downloads and checks all five npm platform packages, installs the exact npm version and checks its `latest`/`next` tag, installs from the public GitHub downloads on macOS and Linux, and installs/tests the public Homebrew formula on macOS for stable releases. A publishing job succeeding is not sufficient: require the verification job to pass too.

For a manual check, replace `0.1.0-beta.1` below with the released version:

```sh
gh release view cli/v0.1.0-beta.1 --repo flint-pay/flint-cli
npm view @flintpay/cli@0.1.0-beta.1 version dist.integrity
npm view @flintpay/cli dist-tags --json
npm install -g @flintpay/cli@0.1.0-beta.1
flint version --output json
```

Stable installations use `npm install -g @flintpay/cli` or `brew install flint-pay/tap/flint`; beta installations use `npm install -g @flintpay/cli@next`. On macOS and Linux, stable installations can run `flint upgrade`; the command delegates to npm or Homebrew when appropriate and updates standalone binaries directly. On Windows it prints the exact update step to run after the process exits.

For manual installation on macOS or Linux, download the installer from the release's source tag and select the same version:

```sh
curl -fsSL https://raw.githubusercontent.com/flint-pay/flint-cli/refs/tags/cli/v0.1.0-beta.1/scripts/install.sh -o /tmp/flint-install.sh
FLINT_CLI_VERSION=0.1.0-beta.1 FLINT_INSTALL_DIR="$HOME/.local/bin" sh /tmp/flint-install.sh
"$HOME/.local/bin/flint" version --output json
```

Add `$HOME/.local/bin` to your shell's `PATH` if needed. Omitting `FLINT_CLI_VERSION` selects the latest stable release using GitHub's `releases/latest` web redirect, as does `flint upgrade` (including `--check`). If the redirect lookup fails, both fall back to the REST API; set `GITHUB_TOKEN` to raise that fallback's rate limit. The token is sent only to the API. If `FLINT_INSTALL_DIR` is omitted, the installer uses `/usr/local/bin` when it is writable and `$HOME/.local/bin` otherwise.

For Windows, download `flint_VERSION_windows_amd64.zip` and `checksums.txt` from the same GitHub Release. Compare `Get-FileHash .\flint_VERSION_windows_amd64.zip -Algorithm SHA256` with its entry in `checksums.txt`, extract `flint.exe` into a directory on `PATH`, and run `flint version --output json`. macOS/Linux users can likewise verify and extract the relevant `.tar.gz` manually.

## Partial publication and retries

Publication is not atomic: every publisher first waits for frozen comparison and shared approval; npm must pass its public installation check before GitHub exposes the release, and the stable tap waits for npm, GitHub, and GHCR. Check the actual GitHub release, npm versions/dist-tags, tap commit, and container tags before retrying. Never move a published source tag, overwrite release assets, or publish changed contents under an existing version. Fix code with a new version.

For a transient failure, rerun the failed jobs of the original workflow run. GitHub and npm publication verify existing content before accepting a rerun. GHCR first compares an existing version tag's raw manifest digest with the reviewed digest and skips the version write only on an exact match. A different digest fails and requires a new version. Only an explicit registry manifest/name-not-found response permits the first version write; authentication and transport failures stop publication. The copy preserves all manifests and digests and verifies the remote digest afterward. Stable releases then copy that verified immutable digest to `latest`; prereleases never write `latest`. Keep exclusive GHCR version-write access and source-tag protections: the workflow serializes its own publishers, but the registry does not provide a conditional tag-create operation against independent writers.

The workflow pins build tools and derives build metadata from the source commit. If a rebuilt artifact differs, stop and investigate; do not bypass the integrity check. A partially uploaded GitHub Release may require carefully adding only the missing original artifacts before rerunning. Workflow artifacts must remain available for retry; missing or expired artifacts require renewed preparation and review. The final public verification job also requires GHCR publication and digest verification to succeed.

npm can take several minutes to expose accepted versions. Verification retries platform archive downloads, installation, CLI execution, and the npm dist-tag check up to 61 times, with a fresh directory and npm cache each time. The 20-second delay between checks allows 20 minutes for registry processing, plus the time spent running the checks. If `npm-readiness` still fails, wait and rerun the failed jobs; GitHub publication resumes only after both readiness checks pass, without republishing npm packages. If the later `verify-published` job fails, rerun only that failed verification job. Do not bump or republish solely to work around registry propagation. When retrying an older release after a newer release has shipped, inspect the channel pointers first: publishing an older stable version can move `latest` or the Homebrew formula backward. The automatic dist-tag verification deliberately fails if the expected pointer does not match.

For npm OIDC failures, check the exact repository/workflow/environment fields, direct publishing permission, the public repository URL in the package, and `id-token: write`. `npm whoami` does not test OIDC. For tap failures, check token expiry, organization authorization, Contents write access, and the tap's branch rules. Do not paste credentials into issues, PRs, or release notes.

## Explicit sandbox waiver

For an approved release during a known staging sandbox API outage, set repository variables `CLI_SANDBOX_WAIVER_TAG` to the exact release tag and `CLI_SANDBOX_WAIVER_REASON` to a nonempty public explanation. The `cli-release-staging-sandbox` environment still requires approval. Only that tag skips the sandbox check against the staging API; CI, security, installation, and public-channel verification remain required. The reason appears in the job summary and GitHub Release notes. Remove both variables after the release. The standalone CLI Sandbox Check never uses this waiver.
