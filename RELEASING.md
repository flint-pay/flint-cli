# Releasing the Flint CLI

1. Merge the release PR with its changelog to `main`. Choose an unused version
   and tag the exact reviewed commit `cli/vX.Y.Z` (or `cli/vX.Y.Z-beta.N`).
   Push the tag and open the [CLI Release run](https://github.com/flint-pay/flint-cli/actions/workflows/cli-release.yml).
2. Review the **release** job summary for the version, commit, changelog and
   digests. After CI, the staging sandbox and macOS, Linux and Windows install
   checks pass, approve the **npm** deployment once. The workflow prepares all
   files before approval. Each publisher checks those files against the same
   release manifest.
3. Wait for **verify-published**. npm publishes the platform packages before the
   wrapper. GitHub exposes the release only after public npm installs work.
   GHCR publishes the approved OCI image and verifies its digest. Stable releases
   update Homebrew and the `latest` pointers. Prereleases use npm `next` and a
   version-only container tag. The bundle also contains the stamped MCP
   `server.json` for registry submission.

## Retry an interrupted release

Rerun **failed jobs** in the original run. Keep its build artifact. npm and GHCR
verify versions that already exist. GitHub resumes its draft by uploading only
missing assets, verifies all bytes, then publishes. Homebrew checks the formula
before updating the tap. An existing version with different bytes requires
investigation and a new version.
Leave the release unfinished if a newer tag exists, even before publication. For a stable release, only newer stable tags count.
If npm is slow to propagate, rerun readiness after it becomes visible. If the
original artifact has expired after partial publication, use a new version.

## Repository setup

`cli/v*` tags cannot be moved or deleted by anyone. The `main` branch cannot
be force-pushed or deleted. Keep the `npm` environment restricted to release tags
with required reviewers. Each of the six `@flintpay/cli*` packages trusts GitHub Actions direct
publishing from `flint-pay/flint-cli`, workflow `cli-release.yml`, environment
`npm`. Keep GHCR public with Actions write access, and give
`HOMEBREW_TAP_TOKEN` write access to the public tap.

Restrict `cli-release-staging-sandbox` to `main` and `cli/v*`, with a disposable
staging-only `FLINT_TEST_API_KEY` and no required reviewers. For a known staging
outage, set `CLI_SANDBOX_WAIVER_TAG` to the exact tag and set a public
`CLI_SANDBOX_WAIVER_REASON`. The waiver appears in release notes and leaves every
other check and the npm approval in place. Remove both variables afterward.

Pull request CI runs snapshot install checks without publishing or using the
sandbox credential.
