# Flint CLI

`flint` is the command-line client for Flint's public API. Every command maps to a documented `/v1` route, so anything you can do over HTTP you can do from a shell, a script, or a CI job.

- Guide: https://developers.withflintpay.com/docs/guides/cli?ref=github-flint-cli
- Command reference: https://developers.withflintpay.com/docs/cli?ref=github-flint-cli
- npm package source: [`npm/`](npm/)
- [Migrate to 3.0.0](docs/migrating-3.0.md) · [Changelog](CHANGELOG.md)

## Install

```bash
npm install -g @flintpay/cli      # resolves a prebuilt binary for your platform
brew install flint-pay/tap/flint   # macOS and Linux
```

After installation, `flint upgrade` checks for the latest stable release using GitHub's `releases/latest` web redirect. If that lookup fails, it falls back to the GitHub REST API and uses `GITHUB_TOKEN` when set. Run `flint upgrade --check` to see the current and latest stable versions without changing anything; it exits 0 whether or not an update is available, and `--output json` reports `update_available`. On macOS and Linux it uses npm or Homebrew when they own the installation, or securely replaces a standalone binary after verifying the release checksum. On Windows it prints the exact npm or manual update step to run after closing the CLI. Progress appears on stderr, with an elapsed-time update every 10 seconds during longer steps. Use `--quiet` to hide it, or `--output json --progress json` for structured results and progress on separate streams. Releases from 0.20.1 accept the legacy version check used by 0.14.x upgraders. If `flint upgrade` fails on an older release, update with `npm install -g @flintpay/cli@latest` or `brew upgrade flint`; the [0.15.0 migration notes](docs/migrating-0.15.md#upgrading-from-014x) explain why.

Prebuilt archives for macOS, Linux, and Windows are attached to each `cli/v*` [release](https://github.com/flint-pay/flint-cli/releases) with a `checksums.txt`. [`scripts/install.sh`](scripts/install.sh) downloads and verifies the right one.

For manual installation on macOS or Linux:

```bash
curl -fsSL https://raw.githubusercontent.com/flint-pay/flint-cli/main/scripts/install.sh -o /tmp/flint-install.sh
sh /tmp/flint-install.sh
```

The installer uses `/usr/local/bin` when you can write to it and `$HOME/.local/bin` otherwise, and tells you if that directory is not on your `PATH`. Set `FLINT_INSTALL_DIR` to choose another directory, or `FLINT_CLI_VERSION=X.Y.Z` to install a specific version. Without `FLINT_CLI_VERSION`, the installer resolves the latest stable release through GitHub's `releases/latest` web redirect, avoiding the REST API's anonymous rate limit. If the redirect lookup fails, it falls back to the REST API; set `GITHUB_TOKEN` to raise the fallback rate limit. The token is sent only with the API request. On Windows, download the ZIP and `checksums.txt` from the same release, verify the ZIP with `Get-FileHash -Algorithm SHA256`, and extract `flint.exe` into a directory on `PATH`.

### Run in a container

Flint CLI images use `vX.Y.Z` tags and a `latest` tag. Run a pinned image to check its CLI and API versions.

```bash
docker run --rm ghcr.io/flint-pay/flint-cli:v3.0.0 version
```

Put Flint arguments after the image name. Export your sandbox API key as `FLINT_API_KEY` to make it available in the container.

```bash
docker run --rm -e FLINT_API_KEY ghcr.io/flint-pay/flint-cli:v3.0.0 whoami
```

The official image and jobs with `CI=true` require `--secrets-file PATH` or `--reveal` before any command that can issue a one-time secret. To keep a new key after the container exits, mount a private host folder and run the container as its owner.

```bash
mkdir -m 700 "$HOME/flint-secrets"
docker run --rm -e FLINT_API_KEY -e HOME=/tmp \
  --user "$(id -u):$(id -g)" --workdir /secrets \
  --mount "type=bind,source=$HOME/flint-secrets,target=/secrets" \
  ghcr.io/flint-pay/flint-cli:v3.0.0 \
  api-keys create --name ci --access read_only --confirm --secrets-file /secrets/ci-key.json
```

Move the key from `$HOME/flint-secrets/ci-key.json` to your secret store, then delete the file. Use `--reveal` only when you can keep the output out of logs.

For profiles and forwarding webhooks to the host, see [Run in a container](https://developers.withflintpay.com/docs/guides/cli?ref=github-flint-cli#run-in-a-container).

## Sign up and make a test payment

`flint signup` creates an account without an invitation. In an interactive terminal it asks for your name, email, and the emailed verification code. Set `--business-name` to provide the name buyers see. Incorrect codes can be retried up to five times per code; expired codes offer to send a new one.

For scripts, start signup first, then finish after receiving the email:

```sh
flint signup --email dev@example.com --first-name Ada --last-name Lovelace --business-name "Ada Labs" --no-input --output json
flint signup --verification-code 482193 --no-input --output json
```

The first command succeeds with `data.status` set to `verification_required`. The CLI stores the temporary verification token, email, and name in the private profile config and prints the command to finish. Resume using the same profile and API server; no name or email flags are needed. The pending signup retains an explicit credential store, and file-store continuation commands include `--credential-store file`. Successful verification saves the onboarding session and its expiry until signup finishes, so retrying after a later failure does not consume another code attempt. If progress is missing, the code expires, or five attempts are used, start again without `--verification-code`. MCP's `signup` operation, called through `flint_write`, uses the same two calls: first pass `email`, `first_name`, and `last_name`, then pass only `verification_code`. It uses the server's profile and refuses to run when that profile already has a saved credential.

Use `--timezone` with an IANA name such as `America/Chicago` to set the business time zone during signup. This sets the default for reports and business dates. For MCP signup, pass `timezone` with the first call. The optional `--business-name` sets the name buyers see at checkout, on receipts, and in gift card emails. `--website-url`, `--support-email`, `--support-phone`, and `--support-url` also set the new merchant's profile. Send these with the first command; changed profile flags are rejected when resuming verification. Existing merchants keep their profile. The result reports the actual merchant details and warns when a requested value was not applied. To change the shared business profile later, use the Dashboard or run `flint login --live --new-session`, approve live access, then run `flint merchant update --context <live context ID> --business-name "Ada Labs" --confirm`. Sandbox API keys cannot change the shared profile.

Successful signup saves and activates the new sandbox key, replacing the profile's previous login context. Signup sends the default sandbox ID and `access: "full"` to `POST /v1/api-keys`. JSON output includes `data.next_command`. For a custom API server, the printed continuation and payment commands include the required `FLINT_BASE_URL`; keep that environment setting when using the saved key. If the project pins an OAuth context in `.flint/config.json`, run signup outside the project or remove that pin first.

Signup prints the link where the owner can connect Stripe or set up payments with Flint. In JSON and MCP, the completed signup returns the link as `data.payments_account_url`. For `--no-input` and MCP, use the result from the second call. For example, the following is an excerpt from a completed signup.

```json
{
  "data": {
    "payments_account_url": "https://app.withflintpay.com/go-live/stripe?merchant=mer_01KEZF7C00MPP0T9S0KH5BB4CC"
  }
}
```

If `flint onboarding state get --live` or a live merchant readiness response returns `connect_payments_account`, send the link to the owner. The owner signs in to Flint with the email used to sign up. The sandbox key works immediately.

Make your first test payment with:

```sh
flint payment-links create --name "Test payment" --item-name "Test payment" --amount 1000 --currency USD --open
```

`--open` opens the payment link in your browser in an interactive terminal with human output. The URL is printed either way; JSON output, non-interactive runs, and `--no-input` never open a browser. Pay with card 4242 4242 4242 4242, any future expiry date, and any CVC.

## Sign in (recommended)

For local development, start with `flint login`. It opens the Flint website, displays a confirmation code, and saves OAuth access and refresh tokens in your OS keychain. The printed approval link includes the pairing code, and the code also appears on its own line. Use `--no-open` to open the printed link yourself, `--profile NAME` to use or create a profile without changing the default profile, or `--live` to explicitly request production access. Login waits up to 10 minutes by default; `--timeout 5m` overrides that limit. With `--no-input`, JSON output, or no TTY, it prints the approval link and code without opening a browser. JSON polling emits a `login_pending` JSON record on stderr with `verification_url`, `user_code`, and `expires_at`.

Use `flint login --no-wait --output json` to start approval and exit successfully with `data.status: "approval_pending"`, the link, code, expiry, and `next_command`. Run `next_command` to resume polling with the same profile, credential store, `--live` acknowledgement, scopes, and context guards; keep the same API server and project sandbox guard. Conflicting environment or guard flags fail before redeeming approval and preserve the pending login. Pending device approval is saved in its own private 0600 file in the config directory and removed when completed or expired. Successful login saves OAuth tokens in the selected credential store.

If browser login is unavailable, use `flint auth import` instead. Browser approval requires a person; automation should use [workload identity](#workload-identity-and-automation), with an API key as a fallback.

Browser login grants permissions for shop operations: catalog, inventory, locations, promotions, gift cards, orders, returns, subscriptions, checkout, invoices, refunds, customers, settings, webhooks, reports, and analytics, plus financial reads and API key management. Payout and payout-setting writes, dispute responses, gift card codes and balance adjustments, customer sessions, workload identities, risk controls, platform operations, sandbox and test-clock management, and hardware need explicit scopes. Add scopes to the active context with `flint reauth --scope SCOPE`; repeat `--scope` when an operation requires multiple scopes. The browser may approve only part of a request, and the CLI reports what was approved. Known command requirements are checked before a request is sent. Running `flint reauth` without `--scope` starts each existing context with its current permissions selected; you can change those selections before approving.

Missing scopes that the public API limits to live keys cannot be added to a sandbox key or browser context. The CLI reports `MISSING_REQUIRED_SCOPES` with `details.reason: "live_mode_required"` when those scopes are necessary, and asks you to use a live key. When any one of several scopes is sufficient, sandbox guidance lists only scopes available in sandbox mode. Doctor excludes live-only scopes from its missing sandbox baseline list and explains the live-mode limitation.

Access tokens refresh automatically as needed. `flint auth logout --confirm` revokes the OAuth session before removing its local credentials. If the server does not confirm revocation, logout reports failure and retains the credentials for retry. Imported API-key logout still removes only the local key. A credential-store override on logout must match the profile's saved backend; omit the override to use that backend.

To pass a short-lived bearer token to another local tool, run `flint auth token --output json`. The flat JSON contains `access_token`, `token_type` (`Bearer`), and `expires_at` (RFC3339) when the expiry is known. Saved OAuth sessions refresh before export; configured workload identities exchange their OIDC token. The command validates the active context, merchant and sandbox guards, and live-mode acknowledgement before exporting. Imported and environment API keys fail with `API_KEY_NOT_EXPORTABLE`. Other session token types cannot be exported. Treat the output as a secret and never write it to logs. Token export is unavailable through MCP.

`flint login` is a shortcut for `flint auth login`. Related shortcuts: `flint logout` for `flint auth logout`, and `flint whoami` for `flint auth status`.

`whoami`, `auth status`, `doctor`, and `config get` show the API base URL, credential source, and selected profile in human output and under `data.cli` in JSON. Doctor results are under `data.checks`. `config get` resolves local configuration without an API request; an unreadable credential store is shown as `credential_source: "unavailable"`. Auth-context accepts `mode` (with `environment` as a fallback), `access`, and `auth_type: "cli_login"`. Live-mode guards use the verified auth-context mode. Set `FLINT_COLOR=auto|always|never` to choose color, or override it with `--color`.

### Sessions and contexts

Approve access to selected merchants, sandboxes, and live contexts once in the browser, then select where commands run:

```sh
flint login
flint context list
flint context switch                        # interactive selector
flint context switch ctx_development        # select an authorized sandbox
flint context switch ctx_production --live   # explicitly select a live default
flint auth status --context ctx_development  # one command, without changing the default
flint reauth                                # change browser-approved access
```

`flint login` reuses a valid saved OAuth session and starts browser approval again when the server confirms that the session expired or was revoked. Temporary connection failures or loss of access to one context do not automatically replace the session. Use `flint login --new-session` to replace it after browser approval; the CLI then attempts to revoke the previous session. `flint logout --confirm` revokes the entire session across its contexts.

Manage and revoke sessions on the [CLI sessions page](https://app.withflintpay.com/developers/cli).

Context selection uses `--context ID`, then a project's `.flint/config.json` `context_id` field, then the profile default. For example, `{"context_id":"ctx_development"}` pins a project. Switching changes the profile default, not a project pin. Each running command retains its starting context. Access tokens remain restricted to one context and refresh automatically. The selector and command diagnostics label live contexts with `LIVE`.

Pass `--live` on every command that reads or changes live merchant data, including raw `flint api` requests. This applies to API keys, browser logins, and workload identities. A saved context, project file, or environment variable can't supply the flag. Commands such as `flint doctor`, `flint version`, and `flint logout` don't need it.

```sh
flint orders list --live
flint orders get ord_123 --live
```

When Flint can't verify a token's environment, `--live` acknowledges that the command may reach live data. Pass it even for a partner app or buyer session token you expect to use in a sandbox. The flag doesn't change the token's environment or replace `--confirm`.

Pass `--live` for `customer-sessions refresh` and for license validation, activation, and release without a credential. The refresh token or product ID can select live data. Also pass `--live` for `shops resolve` and `payment-links resolve`. Both can create a live checkout session, and resolving a shop can create an order. Public shop, listing, and payment link reads still work without the flag.

Environment credentials (`FLINT_API_KEY`, `FLINT_ACCESS_TOKEN`, or `FLINT_WORKLOAD_IDENTITY_ID`) override configured browser-session contexts. An explicit `--context` cannot be combined with these overrides. Merchant and sandbox guards still apply.

Buyer session commands require `FLINT_ACCESS_TOKEN` with the buyer credential named in their help. For example, `flint me orders list --live` requires a customer session secret (`flint_cses_...`); merchant API keys, saved logins, and workload identities cannot call it. Create a customer session with a merchant credential using `flint customer-sessions create --input '{"customer_id":"CUSTOMER_ID"}' --reveal --field secret`, then set `FLINT_ACCESS_TOKEN` to its secret. Checkout-only commands require a checkout session access token (`ckat_v1.`).

The CLI rejects known credential classes that a route cannot accept before credential lookup or requests, including client dry runs. Customer and checkout session credentials cannot call merchant-only commands. Unset `FLINT_ACCESS_TOKEN` to use your saved merchant login. Partner access tokens only call install-scoped operations. Select their connected merchant with `--merchant` or `FLINT_MERCHANT`. The API validates unknown access token formats.

If `flint context list` reports that contexts are unavailable, your existing login remains usable and keeps its live-mode safeguards. Run `flint reauth` later to authorize multiple contexts.

### Use the CLI as your partner app

Set `FLINT_ACCESS_TOKEN` to a short-lived partner app token obtained by your backend with the app's client credential. Keep tokens out of shell history and logs. Select the connected merchant on each command:

```sh
flint orders list --merchant mer_123 --live
flint orders list --merchant mer_123 --sandbox test_123 --live
flint mcp serve --allow-live --merchant mer_123 --sandbox test_123
```

With a partner app token, `--merchant` sends `Flint-Merchant-Id` on every API request. `FLINT_MERCHANT`, `flint config set merchant mer_123`, and a project's `.flint/config.json` `merchant_id` use the same selection. Flags override environment, project, and profile settings in that order. `--sandbox` or `FLINT_SANDBOX` sends `Flint-Sandbox-Id`; a project `sandbox_id` also applies. Only send a sandbox with a test-mode token. A merchant-bound token can omit the merchant; the API checks any explicit selection against its binding and grant. With API keys and other credentials, these settings remain guards against the credential's own context.

If the MCP server has no pinned merchant, pass `merchant` alongside `operation` in `flint_read` or `flint_write`.

```json
{"operation":"orders.list","merchant":"mer_123","live":true}
```

A call cannot replace a merchant selected in the server's flags, environment, project, or profile. Start an unpinned server to work across connected merchants. Partner tokens keep their mode in Flint; the CLI treats it as unverified and requires confirmation for sensitive writes. MCP also requires user approval through elicitation unless the server permits agent confirmation with `--allow-destructive`. Dry-run headers and confirmation output identify the selected merchant. The API still checks the app's permissions and merchant grant.

### Workload identity and automation

For CI and containers, configure a Flint workload identity that trusts your platform's OIDC issuer, subject, and audience. Set the non-secret `FLINT_WORKLOAD_IDENTITY_ID` and `FLINT_NO_INPUT=1`. The CLI exchanges the platform token for a short-lived Flint access token, without saving credentials or using the OS keyring. The Flint server must support workload identity token exchange.

For GitHub Actions, grant the job `permissions: id-token: write` and set `FLINT_WORKLOAD_IDENTITY_ID` in its environment, or use the [setup-flint](https://github.com/marketplace/actions/setup-flint) action, which installs the CLI and configures the identity. For GitLab CI, issue a token into `FLINT_OIDC_TOKEN`:

```yaml
id_tokens:
  FLINT_OIDC_TOKEN:
    aud: https://api.withflintpay.com
```

`FLINT_OIDC_SOURCE` defaults to `auto`, trying `FLINT_OIDC_TOKEN`, `FLINT_OIDC_TOKEN_FILE`, GitHub Actions, GitLab CI, Kubernetes, GCP, Azure, then AWS. In auto mode, platform sources require an environment marker; the CLI does not probe metadata servers to discover a platform. You can select `token`, `token_file`, `github_actions`, `gitlab_ci`, `kubernetes`, `gcp`, `azure`, or `aws` explicitly. Explicit Kubernetes and cloud sources do not require a platform marker. `none` disables source discovery and reports an error while a workload identity is configured.

- Kubernetes auto detection requires `KUBERNETES_SERVICE_HOST`. Set `FLINT_OIDC_SOURCE=kubernetes` to use projected tokens without this marker. The CLI reads a projected token at `/var/run/secrets/flint/token`. Mount a token with the Flint audience there or set `FLINT_OIDC_TOKEN_FILE`. Files are read again on each exchange.
- GCP auto detection requires `K_SERVICE`, `FUNCTION_TARGET`, or `GCE_METADATA_HOST`. On GCE or GKE workloads without these markers, set `FLINT_OIDC_SOURCE=gcp`. The CLI requests a full identity token from `metadata.google.internal` for the configured audience, using the workload's default service account. `GCE_METADATA_HOST` is a platform marker; it does not override the metadata endpoint.
- Azure App Service and Container Apps require both `IDENTITY_ENDPOINT` and `IDENTITY_HEADER`. On an Azure VM, set `FLINT_OIDC_SOURCE=azure` to use IMDS. Set both endpoint variables for App Service or Container Apps, or unset both for VM IMDS. Set `FLINT_OIDC_AUDIENCE` to your own Entra app ID URI. Set `FLINT_AZURE_CLIENT_ID` to select a user-assigned managed identity; omit it to use the default identity.
- AWS auto detection requires `AWS_EXECUTION_ENV` starting with `AWS_Lambda_` or `AWS_ECS_`, `AWS_LAMBDA_FUNCTION_NAME`, `ECS_CONTAINER_METADATA_URI`, or `ECS_CONTAINER_METADATA_URI_V4`. On EC2, set `FLINT_OIDC_SOURCE=aws`. The AWS SDK's default credential chain supplies AWS credentials for regional STS `GetWebIdentityToken`, requesting an ES384 JWT for the configured audience. Configure `AWS_REGION` or a regional AWS profile and grant `sts:GetWebIdentityToken` to the workload role. Inbound web identity file providers are disabled, including those in shared profiles.

Cloud identity requests bypass proxies, refuse redirects, and time out after five seconds. The CLI never reads `AWS_WEB_IDENTITY_TOKEN_FILE`, `AZURE_FEDERATED_TOKEN_FILE`, or the default Kubernetes service account token as a Flint identity source.

The audience defaults to the origin of `FLINT_BASE_URL`, or `https://api.withflintpay.com`. Use `FLINT_OIDC_AUDIENCE` to override it and `FLINT_OIDC_SCOPE` to request narrower scopes. Live identities require `--live`. Merchant and sandbox guards apply to workload identities.

Environment access tokens take precedence over API keys, with a warning when both are set. API keys and access tokens take precedence over workload identity, which takes precedence over the saved login. Workload identity overrides configured contexts and cannot be combined with `--context`.

If your platform cannot provide a Flint audience OIDC token, supply `FLINT_API_KEY` through your secret store as a fallback. For manual setup, create a key in the [Flint dashboard](https://app.withflintpay.com/developers/api-keys) and run `flint auth import`. Unset environment credentials before signup or browser login.

### Credential storage and configuration

The OS keyring is the default credential store. On Linux, if the default keyring is unavailable and the profile has no saved credentials, `flint signup` uses the private credential file and prints its path to stderr. To select the file directly, pass `--credential-store file` to `flint login`, `flint auth import`, or `flint signup`, or set `FLINT_CREDENTIAL_STORE=file`. An explicit keyring selection requires a working keyring. A flag takes precedence over the environment, then the profile's saved choice, then `keyring`. Successful authentication persists the selected backend per profile. File credentials are separate from `config.json`, under `credentials/store.json` in the Flint config directory, with owner-only directory and file permissions (0700 and 0600 on Unix). File updates are locked and atomic. The file is not encrypted by the OS keyring; each committed save prints that notice. `--credential-store` is accepted by every command, including `flint mcp serve`.

Fresh profiles skip keyring lookup. Existing profiles without a presence marker receive one bounded legacy lookup; a configured but unavailable store reports its failure. Doctor continues public connectivity, API-version and CLI-version checks when credentials are absent or unavailable. `flint auth import --profile NAME`, `flint login --profile NAME`, and `flint signup --profile NAME` create missing profiles without changing the default profile.

API-key auth-context metadata is cached in memory and in a separate 0600 file for five minutes, keyed by a SHA-256 hash of the key and API base URL. The cache contains no API key. Commands whose scope checks pass use the cached metadata. Before refusing a command for missing scopes in cached metadata, the CLI fetches the current context once and checks it again, including environment, merchant, sandbox, and confirmation requirements. A failed refresh stops the command before its target request. `flint auth status` (also `flint whoami`) always fetches the current context, so scope, expiry, and revocation changes are visible immediately. A later HTTP 401 or 403 invalidates the cache; OAuth credential handling is unchanged.

Configuration selection uses `--profile`, `FLINT_PROFILE`, a project pin in `.flint/config.json`, then the default profile. An unknown selected profile is an error, including with environment credentials. Create profiles with `login`, `auth import`, or `signup`; `config set profile NAME` selects an existing profile, and `config unset profile` resets the default to `default`. `config get` lists saved profiles. Logout deletes the selected profile after removing its credential. Unknown config fields are errors, including inside saved profiles. Project keys are `merchant_id`, `sandbox_id`, `context_id`, and `profile`; the old `merchant`, `sandbox`, and `context` keys must be renamed. Run `flint init` with a configured credential to write `.flint/config.json` in the current directory, pinning its verified merchant and sandbox. Commit this file with your project. An existing file is validated and preserved; `flint init --force` replaces it using the active credential. Use `flint config unset merchant` to clear the selected profile's saved merchant guard. Project and environment guards still apply, and mismatch errors identify their source. `flint init --dry-run=client` previews the project config path without network requests or file changes; execution verifies the credential first. MCP `init` can create or validate guards, but replacing project guards with `--force` requires a terminal.

## Command names

API commands follow their routes: keep literal path segments, supply path IDs as
positionals, then use `get`, `list`, `create`, `update`, `replace`, or `delete`.
GET collections use `list` when response `data` is an array, including lists
without page tokens. Pagination flags appear only when the route accepts them.

POST action routes keep their action, such as `orders pay` and
`webhook-endpoints rotate-secret`. Nested collections include their verb:
`orders discounts create`, `orders line-items create`, and
`webhook-deliveries attempts list`.

The route is the naming source: use `merchant get`, `api-request-logs list`,
`resource-timelines get RESOURCE_ID`, and `webhook-endpoints test-events create`.
Only `login`, `logout`, `reauth`, and `whoami` remain shortcuts. Use
`checkout-sessions create|get|list`, `payment-intents create`,
`api-keys create --sandbox-id`, `invoices late-fees create`, and `upgrade` in scripts.
OAuth protocol routes are available through `flint api`; sign-in commands handle
the browser protocol for you. Flint-hosted account operations need Flint's hosted
account sign-in and are excluded from the CLI and from MCP discovery. `trigger`
and `completion` are CLI-owned commands; each generated command calls one route.

MCP operation IDs use the same dotted command names.

`payment-intents create --order` is removed. Use
`payment-intents create --order-id ORDER_ID` for an order-owned payment.

## License keys

Use `flint license-keys` to find, manage, and check issued keys,
`flint license-key-activations` to manage devices, and `flint license-key-pools`
to manage stock. `license-keys validate` and `license-key-activations create`
and `release` accept a license key and one or more `--product-ids` values
without an API credential. Pass `--live` in that case because the first product ID selects the environment.
Use a credential-free profile with no environment credentials for that check,
and use sandbox product IDs to test sandbox keys. Pass the key in JSON
through `--input -` to keep it out of the command line.

`license-key-pools add-keys POOL_ID --file keys.csv` reads one key per line or a
CSV with a `license_key` or `key` column. Use `.txt` for plain text. In scripts, pass
`--seller-authorization-confirmed` after verifying your right to sell the keys.
An interactive run prompts for that confirmation. The CLI uploads distinct keys
in batches of up to 1,000 and reports added, existing, and rejected counts.
Locally invalid rows count as rejected. If Flint refuses a batch, the import
stops and reports its progress. Save an `--idempotency-key` for the import and
reuse it with the same file and pool within 24 hours to recover the same batch
outcomes on retry.

`license-keys reveal` prints the full key. Keep its output private.
`license-keys rotate-key` hides the new key unless you pass `--reveal`.
MCP requires confirmation for both. Use the `keys` array and explicit
seller authorization to add pool keys through MCP. For anonymous validation,
activation, or release, start the MCP server with `--allow-live` and pass
`live: true` on the call.

## Request flags

Query filters use their field names, such as `orders list --customer-id` and
`refunds list --order-id` or `--payment-intent-id`. Body flags use the schema field names: `--customer-id`, `--scopes`,
`--payment-options`, `--enabled-events`, `--signing-methods`, `--order-id`,
`--payment-intent-id`, `--parent-organization-id`, `--payment-method-id`,
and `invoices late-fees waive --reason-message`.

Every top-level scalar or scalar array has a flag. Repeat array flags or separate
values with commas. Use `--input` for objects and object arrays. Nested money,
quick-pay, payment-link item, and confirmation-token shortcuts remain available.
Boolean flags accept `--tax-exempt`, `--tax-exempt=false`, or `--tax-exempt false`.
Nullable fields accept `null` to clear; use `--input` for the string "null".
Body times accept RFC3339, reporting-timezone dates, `now`, `+14d`, or `-2h`.
Unsigned relative body times are rejected; query durations still mean the past.
Help and `schema commands --output json` list allowed values and required fields.

Flags override `--input` field by field, including replacing complete arrays.
Nested shortcuts override their field inside an object. Conflicting duplicate
body flags and shortcuts below a scalar input value stop locally. Client dry runs
list `overridden_fields`; `--debug` also prints each override.

Variant-only flags infer an explicit schema discriminator: `api-keys create
--scopes customers.read` selects restricted access, and `invoices create
--order-id ord_123` selects the order type. A conflicting discriminator in
`--input` is rejected. Non-discriminated unions require explicit choices:
`api-keys update --scopes X` needs `--access restricted`, and `sandboxes create
--scopes X` needs both `--access restricted` and `--issue-test-key true`.
`payment-intents confirm` with no credential flag continues with the attached source. Credential shortcuts fill the nested `payment_source` object.

For readable, version-guarded PATCH routes, scalar arrays also have `--add-FIELD`
and `--remove-FIELD`, for example `webhook-endpoints update ID --add-enabled-events
refund.succeeded`. They read the current list and version, merge values, and PATCH;
a version conflict is retried once after a fresh read. Adding an existing value or
removing an absent one sends no PATCH when nothing else changes. Omit
`--expected-version` with these flags. Use replacement flags for client dry runs.

```sh
flint webhook-endpoints update whep_123 --add-enabled-events refund.succeeded
flint webhook-endpoints update whep_123 --remove-enabled-events payment_intent.created
```

`--enabled-events` and other plain array flags replace the whole list. Object
arrays remain `--input` replacements. Add/remove flags are absent when the PATCH
route has no GET at the same path.

## Use

```bash
flint login         # recommended: approve browser sign-in; credential saved in the OS keychain
flint doctor        # config, credential, connectivity, environment, merchant, scopes, version
flint payment-links create --name T-shirt --item-name T-shirt --amount 2500 --currency USD --open
flint listen --forward-to http://localhost:8080/webhooks/flint
```

`flint listen --forward-to` creates or reuses a CLI-managed sandbox endpoint with JWT signing. It prints a stable `whep_...` ID; set it as `FLINT_WEBHOOK_ENDPOINT_ID` in your receiver and use it as the JWT audience. The endpoint belongs to your merchant and sandbox and is shared across profiles, forward URLs, and teammates. Your credential needs `webhooks.write` and read access to each event's resource. The CLI calls `POST /v1/webhook-endpoints/{id}/sign-delivery` for each event and forwards the returned body bytes and headers unchanged. Your receiver's default JWT verification works unchanged. Forwarding runs only with a sandbox credential.

The managed endpoint stays registered after the listener exits so its ID remains stable. Flint delivers this endpoint's events only through the listener stream, so it has no deliveries of its own. Delete it with `flint webhook-endpoints delete whep_... --confirm` when you no longer need it. The next listener run creates a new one. Pass `--webhook-endpoint-id whep_...` to test an existing sandbox JWT endpoint's subscriptions; the CLI never modifies endpoints passed by flag.

Without `--forward-to`, `listen` prints events with secrets hidden by default. `--forward-to` accepts localhost, loopback IPs, and `host.docker.internal`. Signed frames stay in memory and are never printed or saved. The local `--webhook-secret`, `--print-secret`, and `FLINT_WEBHOOK_SECRET` signing path is retired; remove those flags and configure your receiver for its registered endpoint's default JWT verification.

`listen --event-type` accepts repeated flags and comma-separated values, including newer server event names. The listener record returns `event_type` as an array, plus `webhook_endpoint_id`, `webhook_endpoint_source` (`created`, `reused`, or `flag`), and `issuer` when forwarding. Without an explicit filter, forwarding follows the endpoint's enabled events. Explicit types must be enabled on that endpoint. Filters over 50 types run only on the client. Confirmed signing refusals for individual events can emit `skipped` records and advance the cursor; skips do not count toward `--max-events`. The checkpoint includes `skipped`. Local delivery is at-least-once, so handlers should deduplicate by webhook event ID. Transport errors, timeouts, 429 and 5xx receive up to three delivery attempts with 1-second and 2-second delays, extended by `Retry-After` when present. Each delivery attempt requests a fresh signed frame; expired frames are re-signed before forwarding. Signing retries transient API failures with backoff until the listener stops. Signing throttles honor `Retry-After-Ms` when present and fall back to `Retry-After`. A `409 LIMIT_REACHED` stops the listener and reports `resets_at` so you can resume after the daily quota resets. Receiver response bodies are omitted from diagnostics because they may echo signed data.

With `--max-events` or `--for`, it exits 1 if any delivery failed, 5 if it never connected, and 6 if fewer than `--max-events` events arrived before `--for` ended. An unresolved API write exits 7 even if the listener stops during signing. The checkpoint's `replay_cursor` resumes from the first failed delivery with `--cursor`; a signing failure leaves the checkpoint before the unsigned event. `--save-to -` writes a downloaded file to stdout.

Create a webhook endpoint with JWT signing (the default):

```sh
flint webhook-endpoints create --url https://example.com/webhooks/flint --enabled-events payment_intent.succeeded --signing-methods jwt
```

Repeat `--signing-methods` to select `jwt`, `hmac`, or both. JWT deliveries carry `Authorization: Bearer <token>`; verify the token with [Flint's JWKS](https://api.withflintpay.com/.well-known/jwks.json), including its issuer, endpoint audience, expiry, and raw body hash. Creation returns `secret` only when `hmac` is included. Flint saves it in a private file by default. `webhook-endpoints update --signing-methods ... --expected-version N` replaces the set; omitting the flag leaves it unchanged. Removing `hmac` deletes shared secrets. Adding `hmac` without an issued secret returns `409 ACTION_NOT_ALLOWED` with reason `secret_not_issued` (param `signing_methods`); run `flint webhook-endpoints rotate-secret whep_... --confirm` to issue the first secret and enable `hmac`.

Delivery rate callbacks take the same repeatable `--signing-methods jwt|hmac` flag on `delivery-rate-callbacks create` and `delivery-rate-callbacks update`, also defaulting to `jwt`. JWT callback requests carry `Authorization: Bearer <token>` whose `aud` is the callback's `dcb_` ID. Creation returns `secret` and `key_id` only when `hmac` is included. Updating signing methods replaces the set and requires `--expected-version`, and `flint delivery-rate-callbacks rotate-secret dcb_... --confirm` issues the first secret and enables `hmac`, or rotates an existing one.

`flint`, `flint --help`, and `flint help` group commands into Developer tools, Merchant resources, and Buyer session. Use `flint help customers create`, `flint help customers.create`, or `flint customers create --help` for the same help. `flint help --all` lists every command; add `--output json` for a structured index. `flint schema commands --output json` returns the same command tree as a full catalog, including each command's section and credential audience. Buyer help identifies the required session credential.

`flint help search <words>` searches commands, webhook events, and reference topics offline, without a credential or network request. Run `flint COMMAND --help` for a result's flags, or use `flint support open` to ask Flint.

Use `flint describe customers create` or `flint describe createCustomer --output json` for a short offline summary of the route, required inputs, key flags, scopes, effects, idempotency, and an example.

`flint schema errors --output json` lists CLI and public API error types, exit codes, and listen error codes under `data`. `flint schema events --output json` returns a compact event list under `data`; pass an exact type such as `payment_intent.succeeded` or a prefix such as `payment_intent` to get a raw OpenAPI document with the matching payload schemas and their referenced components.

Primitives use their resource names, such as `customers`, `products`, `orders`, and `subscription-plans`. Start with `flint <resource> --help` to list operations, then `flint <resource> create --help` to see flags, examples, and required top-level request fields when creation is supported. Some groups are read-only or use nested command paths; their resource help lists the exact commands.

Commands with convenience flags can create a resource directly. Other commands take a JSON request body through `--input FILE.json`, `--input -` for stdin, or inline JSON such as `--input '{"email":"jane@example.com"}'`, which the CLI sends as the API request body. Use `flint schema input <resource>.create --output json` to see the JSON Schema of that body, prepare the file, then run the create command. Path arguments such as IDs and execution controls such as `--live` or `--idempotency-key` are not part of the body; pass them as arguments and flags. Convenience flags set their body fields on top of the file.

Command help uses the API snapshot's request examples. It prefers flags when they can express the complete example body, and otherwise includes inline JSON. Run `flint schema input refunds.create --example > refund.json` to save a documented body, then replace its sample IDs and values before submitting it. Without `--example`, the command still prints the full schema. MCP `flint_describe` includes complete request examples within a 600-byte budget; larger bodies remain available through `schema input --example`.

Writes that require an idempotency key, such as `flint refunds create` and `flint orders pay`, require `--idempotency-key KEY`, including with `--dry-run=client`. Save the key with the action before the first command and reuse it on retry. For writes with an optional key, the CLI generates a `flint-cli-…` key and reuses it across its own retries. Operations that take no key send none. The API never generates keys.

```sh
flint payment-intents create --amount 2500 --currency USD --payment-options card --idempotency-key quickstart-pi-1
```

Running the command again with the same key returns the same payment intent; change the key to create another.

```bash
flint customers create --email jane@example.com
flint products create --help
flint schema input products.create --output json  # schema for product.json

cat > product.json <<'JSON'
{
  "name": "T-shirt",
  "product_type": "physical",
  "default_variant": {
    "unit_price_money": {"amount": 2500, "currency": "USD"}
  }
}
JSON
flint products create --input product.json
```

The product example sets a $25.00 USD price; money amounts use the smallest currency unit. Before sending, the CLI checks the final JSON body, after merging convenience flags, against the same schema `flint schema input` prints. A missing required field, wrong type, invalid value, or unknown field fails locally with exit code 2 and `INVALID_REQUEST_BODY`. `error.details.problems` lists each problem and its JSON path, such as `$.default_variant.unit_price_money.currency`; likely misspellings include a "did you mean" suggestion. Problems caused by convenience flags identify the flag and set `error.param` to its name. Currency convenience flags accept lowercase values and send uppercase currency codes. The retired `_flint` control object is rejected; terminal commands use flags and MCP calls use top-level controls. Invalid JSON reports its line and column. Use the raw `flint api` command to send undocumented fields without local schema validation.

Add `--dry-run=client` to validate and inspect the prepared request locally, with or without credentials:

```bash
flint products create --input product.json --dry-run=client --output json
```

Client dry runs make no API requests and need no live acknowledgement. When no credential is configured, they use a sandbox context, or live with `--live`, and warn that scope, merchant-guard, and sandbox-guard checks were skipped. Configured credentials retain their environment and guard checks; an unreadable credential store still reports an error. Workload identity dry runs validate source configuration without requesting or exchanging tokens. Client dry runs do not check server permissions or server-side business rules, such as whether referenced IDs exist. Remove `--dry-run=client` to submit the create request; execution requires a credential.

The same workflow applies to other primitives. Inspect each schema, prepare the corresponding JSON request body file, then create it:

```bash
flint schema input orders.create --output json
# Prepare order.json using the fields and requirements in the schema.
flint orders create --input order.json

flint schema input subscription-plans.create --output json
# Prepare plan.json using the fields and requirements in the schema.
flint subscription-plans create --input plan.json
```

`--output human` formats Money objects in their currency units, including currencies with zero or three decimal places. List commands show compact tables; use `--output json` for complete records and unchanged minor-unit amounts. Detail fields align within each object.

Offline reference topics render as tables. Run `flint help test-cards` for sandbox API tokens covering payments, authentication, declines, disputes, risk levels, fraud blocks, and available-balance testing. Card numbers in that topic are for hosted checkout forms.

`flint support open` opens the Flint Help composer; you review and post in the browser. Use `--private` for a private thread or `--no-open` to print the link only.

```bash
flint support open --title "Webhook delivery failed" --body "My endpoint returned 500." --area webhooks --private
```

The CLI sends `--title` and `--body` as URL parameters, preserving multiline text, and Flint Help prefills the composer with them. Accepted product areas are `checkout`, `payments`, `payouts`, `disputes`, `invoices`, `subscriptions`, `payment_links`, `api`, `webhooks`, `dashboard`, `documentation`, `flint_billing`, `account`, and `sales`.

Add `--ai-agent` to identify the reporter as an AI agent. It defaults to false and accepts `--ai-agent=false`. The CLI emits `ai_agent=true` in the link when enabled and a boolean `ai_agent` in JSON output. Flint Help records the thread as reported by an AI agent; this is self-reported metadata, not verified identity.

`flint api METHOD /v1/PATH` also accepts canonical relative public paths absent from the embedded snapshot. It warns with the CLI version and snapshot hash, skips unavailable body and scope validation, and keeps credential, environment, redirect, and write-confirmation checks. Unknown writes forward `--idempotency-key` when supplied, generate no key, and run once without automatic retries. Absolute URLs, fragments, traversal, and ambiguous path separators are rejected. MCP operations remain limited to the snapshot.

`flint openapi get` and `flint api get /v1/openapi.json` accept up to 64 MiB after decompression; other API responses retain the 16 MiB limit. Doctor discovers the server's current API version through an unauthenticated, unpinned GET of the configured base URL's OpenAPI endpoint, reads its version header, and closes the body. Discovery warnings do not stop the later CLI-version check.

Live partner OAuth installs require `--mode live --live`. Raw `flint api get /v1/oauth/authorize` follows the shared operation classification, which currently requires no confirmation. Raw API pagination (`--all` or `--paginate`) accepts only read-only GET operations.

### Trigger sandbox events

`flint trigger` creates sandbox resources through the public API to produce a webhook event:

```bash
flint trigger --list
flint listen --event-type order.paid
# In another terminal, with the same sandbox selected:
flint trigger order.paid
flint trigger dispute.won --for 2m
flint trigger test_clock.ready --for 5m
```

Trigger refuses live and unverified credentials before creating resources. `--list` works offline.
The output names the primary expected event, related events that also arrive, resource IDs, and
request IDs. Event delivery can finish after the command returns. Disputes need Stripe webhook
forwarding; subscription and test-clock recipes need background workers.

Every write uses a separate idempotency key under one run prefix. For resumable recipes, use the
printed recovery command to replay completed writes and continue. It preserves the resolved
profile, OAuth context, merchant guard, explicit credential store, and wait limit. Keep the same
API server, environment credential (if any), and project sandbox guard when resuming.
Checkout-session recipes cannot resume: a paid session credential cannot replay payment.
They omit recovery commands and reject `--idempotency-key` before any request; start a new run.
`--dry-run=client` authenticates and prints the recipe without writing.
Resuming accepts wait states that have already progressed. The monthly clock recipe advances to
one calendar month after the clock's original frozen time (clamped to the month's last day), plus
one minute to include due work. That target stays the same when the run is resumed. `--output json` returns one
result; `--output ndjson` streams finished steps and bounded wait observations. Trigger creates new
test resources and does not delete them. Reset the sandbox when finished.

Use `--for DURATION` to change how long `trigger` waits for background work. The default is 2 minutes, or 5 minutes for subscription and test clock recipes. A wait that runs out exits 6.

### Test clocks and dispute simulation

Test clocks and dispute simulation exist only in sandboxes. A test clock holds a frozen time for the customers and subscriptions attached to it; advance it to run renewals and billing without waiting. `disputes simulate` moves a sandbox dispute to an outcome.

```sh
flint test-clocks create --name "Annual renewal test" --frozen-at 2026-11-01T00:00:00Z
flint test-clocks advance TEST_CLOCK_ID --frozen-at 2026-12-01T00:00:00Z --expected-version 1 --confirm
flint test-clocks get TEST_CLOCK_ID
flint disputes simulate DISPUTE_ID --outcome won
```

`--outcome` accepts `won`, `lost`, `inquiry_closed`, or `escalated`. A clock only moves forward, and the API limits how far one advance can go; `flint test-clocks advance --help` lists the limits. Advancing asks for confirmation in a sandbox. `flint trigger` uses these routes for its subscription, test clock, and dispute recipes.

### Follow API requests

Run `flint api-request-logs list --follow` to show requests Flint recorded as they arrive.
The first poll starts at server time. Add `--created-after 10m` to backfill first.
All generated request-log filters work in follow mode, for example
`--status-bucket client_error,server_error` or `--client-request-id checkout-1842`.
A key with only `developer.request_logs.self.read` sees only its own requests.

Follow polls every 2 seconds with a 90-second overlap and deduplicates log IDs.
Late records print when they arrive. Rate limits and transient connection errors pause
and retry from the same cursor. Ctrl-C exits successfully.

Use `--output ndjson` for one unchanged log per line and a final end marker with the
count and cursor. JSON requires `--max-events N` or `--for DURATION` and returns
`{"data":[...],"cursor":"..."}`. Both bounds also work with human and NDJSON output.
`--created-before`, `--all`, `--limit`, `--page-token`, and output transforms do not
apply to follow mode. Normal list behavior stays available without `--follow`.

### Shell completion

Completion is offline and uses the embedded command tree, flags, and enum values.
It does not suggest resource IDs or history values. Reload after upgrading Flint.

- Bash: add `source <(flint completion bash)` to `~/.bashrc`.
- Zsh: run `autoload -Uz compinit; compinit`, then add `source <(flint completion zsh)` to `~/.zshrc`.
- Fish: run `flint completion fish > ~/.config/fish/completions/flint.fish`.

## Scripts and agents

### Read or save secrets

Flint shows `[REDACTED]` for secrets in human, JSON, and NDJSON output. Masked lists and objects keep their structure, so you can still use `--select` and `--jq` on them. Checkout URLs, public invoice URLs, access links, exchange payment links, and payment action links stay visible. Share them only with the intended recipient.

By default, Flint saves one-time API keys (including sandbox and demo keys), webhook and callback signing secrets, partner app client secrets, and gift card codes in a new file under `secrets/` in the Flint config directory. It prints the path on stderr, even with `--quiet`. Short-lived tokens, payment client secrets, upload targets, and values you can read again stay hidden without an automatic file.

Use `--secrets-file` to save all hidden fields from a write. Reads never create a secrets file, even with this flag. To capture a secret directly, add `--reveal` to `--field`. Choose one of these examples for a sandbox key.

```sh
flint api-keys create --name ci --access read_only --confirm --secrets-file ./ci-key.json
```

```sh
key=$(flint api-keys create --name ci --access read_only --confirm --reveal --field secret_key)
```

Flint checks the destination before sending a write. It won't overwrite a file or follow a symbolic link at the file or the automatic `secrets` directory. Parent directories can be links. On Unix, the file has mode `0600` and the automatic directory has mode `0700`. The JSON file contains `operation`, `resource_id`, `created_at` (UTC), and `fields` keyed by JSON Pointer, such as `/data/secret_key`. Move secrets to your secret store and delete the file.

In [the official container](#run-in-a-container) or with `CI=true`, choose a persistent file or pass `--reveal` before running a command that can issue a one-time secret. For webhook endpoint creation and updates, this applies when you request `hmac` signing. For sandbox creation, it applies when you request a test key. Refunds can issue gift card codes, so `refunds create` always requires a choice in these environments.

With `--reveal`, Flint skips the automatic file. For a raw write to a route the CLI doesn't recognize, Flint treats every hidden field as a one-time secret.

Keep stderr private. If Flint can't save a one-time secret after a write, it prints the value and a warning there. A command that only sometimes issues a secret, such as `refunds create`, can still run when the automatic directory is unavailable. If a requested file fails after the write succeeds, Flint exits with an error. Don't send the write again.

If you press Ctrl-C while waiting for a one-time secret, Flint keeps waiting and prints recovery instructions, including the idempotency key when available. Press Ctrl-C again to stop waiting.

Flint rejects `--field` for a known hidden field before sending the request unless you add `--reveal`. If Flint first recognizes a secret in the response, it exits with an error instead of printing the marker as the selected value. Flint checks `--jq` syntax before sending a request.

If output fails after a successful write, Flint exits with code 7 and reports the resource ID and saved file path when available. Don't repeat the write. If a jq error hides a one-time secret you requested with `--reveal`, follow the recovery instructions in the error. Use the idempotency key Flint prints to retrieve the response without `--jq`.

`flint auth token` and `flint license-keys reveal` print the requested credential. `flint webhook-endpoints sign-delivery` prints the signed body and headers. Invoice PDFs contain the shareable invoice link. You can still use `--save-to invoice.pdf` or pipe the bytes with `--save-to -` without adding `--reveal`.

### Work with lists and fields

Lists return one page. Check `next_page_token`; it is omitted when no more pages remain. Pass it with `--page-token TOKEN`, use `--all` for every page, or `--limit N` to collect up to N resources automatically. `--limit` requests `min(remaining, 100)` items on each page and preserves the exact continuation token. If a server returns more items than requested, the CLI truncates the result and omits the token to avoid skipping resources.

Use `--output ndjson` on paginated list commands to print one resource per line as each page arrives, without an envelope or collection array. Timeline output prints individual `data.entries`. It fetches one page by default; add `--all` or `--limit N` to fetch more. Continuation tokens are never printed in this mode. `--select` chooses resource fields on each page; `--jq`, `--field`, and `--wait-for` are rejected. Errors use the normal JSON error shape on stderr and a nonzero exit code; resources already printed remain on stdout if a later page fails.

Use `--expand a,b` for documented relationships; command help lists valid expansions, and `flint schema command <name> --output json` includes an `expansions` array.

Run `flint history` to list recent resource IDs. Pass the ID to the next command, for example `flint orders get ord_123`. Reads leave history unchanged. Clear the list with `flint history --clear --confirm`.

`--field`, `--select`, and `--wait-for` paths start inside the resource: use `--field email`, not `--field data.email`. On lists, paths apply to each element. Timeline NDJSON paths refer to each emitted entry. Numeric indexes (`line_items.0.name`) and metadata keys are supported. The CLI checks paths against the output schema before sending a request; an unknown field exits 2 with `UNKNOWN_OUTPUT_FIELD` and a suggestion. A mistaken `data.` prefix returns `OUTPUT_FIELD_ROOT`; webhook resources that declare their own `data` field keep it. Declared but absent or null fields render as `null`. `--select` preserves the envelope, including `next_page_token`, `request_id`, and `meta`. `--field` prints strings raw and other values as compact JSON, with one line per resource on lists. Use `--jq` to read the envelope, for example `--jq .next_page_token`.

`FLINT_OUTPUT` accepts human, json, or ndjson (streams and paginated lists), case-insensitively. Its ndjson setting falls back to JSON for other commands; explicit `--output ndjson` requires a stream or paginated list. `FLINT_NO_INPUT` accepts `1`, `true`, `yes`, and `on`, case-insensitively. Boolean flags accept `--flag=true` and `--flag true` forms.

### Handle errors and retries

| Exit | Meaning |
| --- | --- |
| 0 | The request succeeded. A payment can still be declined. |
| 1 | API refusal, invalid response, or webhook delivery error |
| 2 | Invalid command, arguments, or input |
| 3 | Authentication, permissions, or configuration error |
| 4 | Confirmation required |
| 5 | Network failure, timeout, or cancellation with no write applied |
| 6 | Wait condition or expected event count unmet |
| 7 | A write may have taken effect. Check before retrying. |
| 70 | Internal CLI error, including a missing or unsupported platform binary |

A declined payment can be a successful request. In that case `flint orders pay` exits 0. Save the response from `--output json` to `result.json` and check that the order was paid before fulfilling it.

```sh
jq -e '.data.order.payment_status == "paid"' result.json
```

Check `error.outcome` before following retry advice. For `GET`, `HEAD`, or a request that never went out, the value is `not_applied`. After a write, only a Flint error that explicitly says `not_applied` can rule out a change. A missing or unfamiliar value means `unknown`, even on a 4xx response. Exit 7 takes precedence over the usual exit code.

- With `unknown` and `error.unanswered: false`, Flint refused the write but couldn't rule out changes.
- With `unknown` and `error.unanswered: true`, at least one attempt got no usable answer. This includes a lost connection, an unreadable response, a redirect, or a proxy error.
- If `error.details.request_succeeded` is true, the write succeeded and local output failed. Don't send the write again.

A later refusal, local error, or interrupt can't settle an earlier uncertain attempt. Only success or a Flint `not_applied` response with `Idempotency-Replayed: true` settles it. Each CLI invocation tracks its own attempts. A failed check in a new invocation says nothing about the earlier write.

On 7, inspect the resource and request logs first. For keyed writes, `error.details.idempotency_key` holds the key sent and `error.details.retry_command` shows how to repeat the request. The command is for POSIX shells. Review it before running it. For `--input -`, supply the original JSON on stdin. Flint omits sensitive, unrecognized, or large inputs from the command. Keyless writes and raw routes outside the API snapshot have no replay guarantee. Never start a replacement while the first write is unresolved.

`error.details.recovery_reads` lists available checks. For a payment confirmation or capture, read the payment intent. For an order payment, read the order and list payment attempts by key. For a refund, list refunds by key. An empty list doesn't prove the write had no effect.

Save one key per action before sending. Keep the same credential, environment, target, key, and request body. This example retries a network failure once and stops on 7 so you can check the result. Set `CUSTOMER_CREATE_KEY` to the key you saved and keep `customer.json` unchanged.

```sh
create_customer() {
  flint customers create --input customer.json --output json \
    --idempotency-key "${CUSTOMER_CREATE_KEY:?Set the saved key}"
}

status=0
create_customer > result.json || status=$?
if [ "$status" -eq 5 ] && jq -e '.error.retryable == true' result.json >/dev/null
then
  sleep 2
  status=0
  create_customer > result.json || status=$?
fi
if [ "$status" -eq 7 ]
then
  jq '.error | {message, unanswered, details}' result.json >&2
fi
exit "$status"
```

JSON errors include `type`, `code`, `message`, `outcome`, `unanswered`, `retryable`, and `details` under `error`. Look for `param`, `request_id`, `http_status`, and `retry_after_ms` when available. Unknown commands and flags include the input and suggestions. Failed waits include the conditions, observed values, and last resource. For pagination, `--wait-for`, `listen`, `trigger`, and `license-key-pools add-keys --file`, the outcome describes the failed request. Earlier steps or batches may have succeeded. To resume a license key import within 24 hours, use the unchanged file and the original upload key in `error.details.upload.idempotency_key`. The CLI derives a separate key for each batch.

`--timeout` defaults to 150 seconds per operation, including retries. MCP sets this budget at server startup. The CLI makes up to three attempts for reads and documented keyed writes, honoring `Retry-After` or backing off with jitter. It can retry a connection failure, a Flint `same_request` response, or a response without a Flint envelope on HTTP 429, 500, 502, 503, or 504. The HTTP transport never retries a write on its own.

An unresolved write has `retryable: false`. Check `details.attempt_count`, `details.attempts`, `details.request_ids`, and `details.last_error` for diagnostics. The last response can describe just one attempt. For `not_applied`, follow `error.remediation.retry`. With `same_request`, back off and repeat the identical request. With `after_refresh`, follow `next_steps` or read the current state and rebuild with a new key. With `none`, don't retry automatically. Local timeout and cancellation codes are `CLIENT_TIMEOUT` and `CLIENT_CANCELED`. Invalid local API keys use `CREDENTIAL_FORMAT_INVALID`.

Credential class failures exit 3 with `BUYER_CREDENTIAL_REQUIRED`, `MERCHANT_CREDENTIAL_REQUIRED`, or `PARTNER_ACCESS_NOT_ALLOWED`, type `authentication_error`, accepted schemes and the selected credential source in `details`, and `remediation.retry: "none"`. They include `cli.origin: "cli"` and `error.error_source: "caller"`, with no request ID because no request was sent.

### Confirm writes

`--confirm` is accepted on every mutation, so scripts can pass it defensively. The terminal uses the shared operation index classification. In live or unverified environments, sensitive or irreversible operations require confirmation; in sandbox, irreversible operations require it except payment collection (pay, confirm, capture, collect): an interactive terminal asks "Continue? [y/N]"; scripts need `--confirm`. Ordinary writes and reversible overwrites do not require confirmation. Known raw `api` calls use the same operation classification. For routes absent from the snapshot, raw DELETE requires confirmation in every environment; other unknown writes require it in live or unverified environments. Before merchant-route mutations, `FLINT_ACCESS_TOKEN` is introspected for environment and guard checks. If introspection cannot verify the environment, sensitive operations require `--confirm` with `UNVERIFIED_ENVIRONMENT_CONFIRMATION_REQUIRED`; network failures stop the command.


Time filters accept RFC 3339 instants, dates (`YYYY-MM-DD`), `today`, `yesterday`, `this_week`, and rolling durations such as `2h`, `7d`, or `2w`. Dates and calendar words start at midnight in the merchant's timezone; weeks start on Monday. The CLI caches `timezone` from `GET /v1/merchant` for one hour. Without `merchants.profile.read`, or during an offline dry run without a cached value, it uses UTC and prints a note. Resolved values appear on stderr and in MCP notes. Body time flags take RFC 3339, merchant-timezone dates, `now`, and signed relative times such as `+14d` or `-2h`; times inside `--input` bodies are sent as written, so use RFC 3339 there. Enum arguments show their allowed values in help and the command catalog. An unknown value fails locally with an upgrade hint; `listen --event-type` passes newer names to the server. Array filter help shows repeat or comma syntax from the API contract. `--help` and `-h` before `--` show help even when other arguments are incomplete or invalid.

## MCP server

`flint mcp serve` exposes five Model Context Protocol tools over stdio: `flint_search`, `flint_describe`, `flint_read`, `flint_write`, and `flint_help`. The server uses your CLI credential and profile.

Find an operation, inspect its public arguments, then call it:

```json
{"name":"flint_search","arguments":{"query":"refund an order"}}
{"name":"flint_describe","arguments":{"operation":"refunds.create"}}
{"name":"flint_write","arguments":{"operation":"refunds.create","arguments":{"order_id":"ord_123","refund_type":"full"},"idempotency_key":"refund-ord-123-1","dry_run":true}}
```

Operation IDs follow CLI commands, such as `orders.list` and `delivery-quotes.create`. Read and write calls also accept space-separated command names. Use the public JSON argument names from `flint_describe`. Pass execution controls such as `select`, `idempotency_key`, and `dry_run` alongside `operation`, outside `arguments`. The former `_flint` object is removed.

Successful results contain one compact JSON text block and, when needed, one notes block with the environment, notes, and warnings. No result is duplicated in `structuredContent`. Reads have a 49,152-byte cap; narrow larger results with `select`, filters, or a smaller `page_size`. MCP lists default to 10 items per page. `all: true` stops fetching as soon as the projected result exceeds the limit. Completed writes return their result with a warning if oversized.

MCP accepts neither `--reveal` nor `--secrets-file`. It masks credentials in read and write results, including API keys, client secrets, webhook signing secrets, and bearer links. An API key result still includes its ID and a masked prefix. When a result contains a secret, the notes show the path to a private JSON file on the machine running Flint (mode `0600` on Unix). Open the file yourself, move the values to the intended destination, and delete the file when you are done. Keys in the JSON file are pointers to fields in the original response. Invoice PDF downloads use the same private handoff and save directly as PDFs.

`select` paths start inside each resource and are checked before sending. Array paths such as `line_items.name` and `line_items.quantity` select those fields from every item. Missing fields are omitted with a warning, including guidance to pass `arguments.expand` for unexpanded relationships. Explicit null values are preserved. Selected writes retain the resource's ID and status.

Failed calls return one JSON text block with `error` and `cli`. API errors retain their detail arrays and `error_source` with credentials masked. Local failures use `error_source: "caller"`; invalid inputs use `INVALID_REQUEST` with public field paths in `details[].param`. The `cli` block identifies the origin, operation, exit code, environment, and who must act next. Follow agent actions directly; tell the user about actions marked `user`. Use `cli.outcome` and `cli.unanswered` for the whole call, even if the last API error says something different. For an uncertain keyed write, check `cli.idempotency_key`, `cli.retry_command`, and the recovery reads in `cli.next_actions`.

`flint_describe` supports `kind: "result"`, nested `path`, `depth` from 1 to 3, and request `variant`. Pass `event` instead of `operation` to inspect a webhook payload. `flint_help` lists resource groups or explains `safety`, `errors`, `events`, and `test-cards`.

Add the server to Claude Code:

```sh
claude mcp add --transport stdio flint -- flint mcp serve
claude mcp add --transport stdio flint-read -- flint mcp serve --read-only
```

Cursor and other clients that use `mcpServers`:

```json
{
  "mcpServers": {
    "flint": {
      "command": "npx",
      "args": ["-y", "@flintpay/cli", "mcp", "serve"],
      "env": {"FLINT_PROFILE": "development"}
    }
  }
}
```

- `--read-only` removes the write tool and refuses writes, including direct calls.
- Discovery waits for a bounded startup permission lookup. Search and describe report `permission_check.status` as `pass`, `fail`, or `unknown`, and include `missing_scopes` when known. Guard mismatches provide a user-owned action to correct the intended target or credential and restart the server.
- Credential class restricts discovery and calls. A merchant API key cannot reach buyer-session operations; a partner access token reaches only install-scoped operations. Raw `api`, `help_search`, and `schema_*` tools are removed.
- For live or unverified environments, start the server with `--allow-live` and include `live: true` on each read and write. The server's profile, merchant, sandbox, mode, credential, and timeout are fixed at startup. If the saved context, profile selection, guards, or credential changes, the next tool call fails with `MCP_CONTEXT_CHANGED`; restart `flint mcp serve` to use the new selection. OAuth tokens can refresh within the same browser session and pinned context. Revoked sessions and unavailable contexts fail instead of selecting another context.

Use `dry_run: true` to validate a write without sending the write request. The prepared request includes an `effect` with its confirmation rule, resource IDs, and formatted amounts. For amounts omitted from refunds, invoices, order payments, and payout cancellations, MCP reads the relevant resources before showing the dry run or live approval. The summary names the affected customer and invoice recipient when available. Amounts are labeled as a current snapshot, an upper bound, or a subtotal. When the credential cannot read the resource, live reads are disabled, or Flint must calculate a new invoice's catalog pricing and tax, the effect explicitly says the final amount is unresolved. These reads do not reserve an amount; Flint resolves it when executing. Dry runs need neither `confirm` nor live acknowledgement. When Flint can't verify the environment, amount lookups still require both live controls. Required idempotency keys are checked on dry runs too. Reuse the same key when retrying an uncertain write. Sensitive or irreversible operations need `confirm: true` in every environment, including sandbox refunds. In sandbox the agent confirms after checking the effect; the server never asks the user. In live or unverified environments, `confirm: true` also asks the user through MCP elicitation. Only an accepted approval runs the request. Without elicitation, `CONFIRMATION_NEEDS_USER` supplies an exact terminal command using the same request and idempotency key. Run it with the same credential this server uses and from the same project directory; the command omits `--confirm` so the terminal prompts. `--allow-destructive` permits agent confirmation in live or unverified environments; it does not change sandbox gating.

| Environment | Reads and ungated writes | Sensitive or irreversible writes |
|---|---|---|
| Sandbox | Run | Require `confirm: true`; no user prompt |
| Live, elicitation | Require `--allow-live` and per-call `live: true` | Also require `confirm: true` and user approval |
| Live, no elicitation | Require `--allow-live` and per-call `live: true` | Return `CONFIRMATION_NEEDS_USER` and a terminal command |
| Live, `--allow-destructive` | Require `--allow-live` and per-call `live: true` | Also require `confirm: true` |
| Read-only server | Reads run under the environment rules | All writes are unavailable, including dry runs |

The live rows also apply when Flint can't verify the environment, including calls with partner tokens. Local operations such as `history.clear` count as sandbox.

Local commands are operations reached through read or write, including `version`, read-only `doctor`, `history`, `history.clear`, and sandbox-only `trigger`. Trigger waits are capped at 60 seconds. Agents cannot change credential stores, update config, or log out through MCP.

## Migrating from 2.0.0

[Update scripts and MCP clients for 3.0.0](docs/migrating-3.0.md). Pass resource IDs directly, acknowledge live access on each command, and use the five MCP tools.

## Migrating from 0.18.x

0.20.0 removes subscription quantity multipliers and plan quantity options. Change seats with repeatable `--line-item sli_ID=QUANTITY` flags on `subscriptions change-quantity`; signup quantities use plan-line IDs in JSON input. See [the 0.20.0 migration notes](docs/migrating-0.20.md) before updating scripts or MCP calls.

0.19.0 moves buyer credit notes from `me invoices credit-notes` to `me credit-notes`, renames five request version fields to name their parent resource, moves order payment-intent and return-child creation to their top-level collections, nests payment credentials, and updates quantity constraints and filter values. It adds custom-line `product_type` flags and customer email-change requests, invoice late-fee lists, remembered-buyer management, and subscription line-item lists. See [the 0.19.0 migration notes](docs/migrating-0.19.md) before updating scripts or MCP calls.

## Migrating from 0.17.x

0.18.0 mints sandbox keys through `flint api-keys create --sandbox-id`, removes the retired sandbox and onboarding mint commands, and uses `mode` for device authorization. Local scope refusals now use the API’s `INSUFFICIENT_SCOPE` detail array. `flint schema command` exposes `scope_requirement`, and `flint auth status` and `flint doctor` show scope access and credential-specific remediation. The API snapshot also removes other commands and changes request schemas. See [the 0.18.0 migration notes](docs/migrating-0.18.md) before updating scripts or MCP operation IDs.

## Migrating from 0.16.x

0.17.0 refreshes the embedded public API snapshot. `fulfillments transitions create` and `packages transitions create` are replaced by one command per action, such as `fulfillments mark-ready` and `packages mark-shipped`; `credit-notes refunds create` and `credit-notes refunds list` are replaced by `refunds create --refund-type credit_note` and `refunds list --credit-note-id`; and `orders inventory-exception resolve` is now `orders resolve-inventory-exception`. See [the 0.17.0 migration notes](docs/migrating-0.17.md) for the full command list.

## Migrating from 0.14.x

0.15.0 has two breaking redesigns. API commands and request flags now follow the API contract: 22 commands are renamed, seven aliases and the OAuth protocol commands are gone, 26 flags are renamed or removed to match their field names, and `--field`, `--select`, and `--wait-for` resolve inside the resource. Dates and calendar words such as `today` use the reporting timezone, and the terminal asks for confirmation by environment, so some sandbox commands now ask and some live commands no longer do. Version 0.15.0 introduced the five MCP tools and `--read-only`. Project config keys are `merchant_id`, `sandbox_id`, and `context_id`, unknown config keys are errors, `flint doctor --output json` returns `data.checks`, and `flint listen` records `event_type` as an array. Releases from 0.20.1 restore upgrades from 0.14.x. If an older target release fails verification, run `npm install -g @flintpay/cli@latest` or `brew upgrade flint`. See [the 0.15.0 migration notes](docs/migrating-0.15.md) for each change with before and after forms.

## Migrating from 0.13.0

0.14.1 adds `--access` and `--scope` to `api-keys create`, `api-keys update`, `sandboxes api-keys create` (removed in 0.18.0), and `sandboxes create`; `--scope` alone selects restricted access. 0.14.2 fixes `flint listen` withholding every event from current Flint servers. 0.14.3 raises the total timeout budget to 150 seconds, adds explicit file credential storage and NDJSON lists, and renames CLI-local error codes to `CLIENT_TIMEOUT`, `CLIENT_CANCELED`, and `CREDENTIAL_FORMAT_INVALID`. Scripts matching the old codes must be updated. See [the 0.14.3 migration notes](docs/migrating-0.14.md) for details.

## Migrating from 0.12.0

0.13.0 moves every command to Flint's canonical API paths, so it needs a Flint API that serves them; for example, it checks credentials with `GET /v1/auth-context`, `developer partner apps` commands are now `partner-apps`, and `me payments` commands are now `me payment-intents`. Convenience flags set the union tags request bodies now require, such as `credential_type` on `payment-intents confirm` (nested under `payment_source` since 0.19.0), and bot-check tokens come from `FLINT_CHALLENGE_TOKEN`. It also adds webhook endpoint and delivery rate callback signing method flags, which default to JWT and return a shared secret only when HMAC is included, partner-app credential, tax-connection, and `disputes accept` commands, requires `--access` on `api-keys create`, and removes older subscription actions and the address `set-default` commands. See [the 0.13.0 migration notes](docs/migrating-0.13.md) for details.

## Migrating from 0.11.0

0.12.0 refreshes the embedded public API snapshot, which renames and removes commands; for example, `payout-settings destinations` commands are now `payout-destinations`, `merchant-account-sessions refresh` is now `merchant-account-session-refreshes create`, and organization creation in 0.12.x required `--parent-organization`. Organization commands were removed in 0.18.0. See [the 0.12.0 migration notes](docs/migrating-0.12.md) for the command and MCP tool changes.

## Migrating from 0.10.0

0.11.0 refreshes the embedded public API snapshot, which renames and removes commands; for example, `reviews` commands are now `payment-reviews` and `flint sandboxes test-key` became `flint sandboxes api-keys create`, which was available from 0.11.0 through 0.17.x. The old alias remained available through 0.14.x. In 0.18.0, use `flint api-keys create --sandbox-id SANDBOX_ID`. See [the 0.11.0 migration notes](docs/migrating-0.11.md) for the command and MCP tool changes.

If upgrading from 0.9.0, also follow [the 0.10.0 migration notes](docs/migrating-0.10.md) for required idempotency keys, retry rules, and error fields. If upgrading from 0.8.0, also follow [the 0.9.0 migration notes](docs/migrating-0.9.md) for the public API refresh's command and MCP tool lists, parameter changes, and schema field inventory. In particular, use `flint gift-cards adjust-balance`, `flint gift-cards cash-out`, and `flint webhook-deliveries list --webhook-event-id whev_123`; create refunds with an explicit `--refund-type full|amount|targets`.

## Develop

```bash
go generate ./internal/cli  # regenerate the embedded command and operation index
make build      # bin/flint
make test       # go test ./...
make contract   # tests, then diff the API coverage report against coverage.json
make coverage   # regenerate coverage.json after intentionally changing the surface
```

After `make build`, run `./bin/flint --help` to inspect workspace changes. Use `./bin/flint` for subsequent commands to run the binary you just built; `flint` resolves through your shell's `PATH`.

Layout:

| Path | What it holds |
| --- | --- |
| `cmd/flint` | Entry point; version, commit, build date, and schema hash are injected at link time. |
| `cmd/flint-coverage` | Emits `coverage.json`: every public route and whether a first-class command covers it. |
| `internal/cli` | Command registry, parsing, transport, output, and the local commands. |
| `internal/opindex` | Offline operation, event, and topic metadata with shared credential classification and search ranking. |
| `internal/schemaview` | Reference resolution, variant-aware schema views, and bounded schemas for discovery tools. |
| `internal/spec` | The embedded public OpenAPI snapshot every command is built against. |
| `internal/contract` | Coverage report generation. |
| `e2e` | Tests that run the built binary against a local server. |

Sandbox and live requests both use `https://api.withflintpay.com`. Browser login and saved API keys use the server where you signed in or saved the key. If you upgrade with an older API-key profile, set `FLINT_BASE_URL` to the intended server and run `flint auth import` again to save that server. Set `FLINT_BASE_URL` before signing in to a development server, using a separate profile. Saved OAuth sessions stay bound to that server and reject a conflicting URL override. A trailing `/v1` in `FLINT_BASE_URL` is stripped with a warning on stderr unless `--quiet`.

`internal/spec/openapi.json` is the reviewed public API snapshot used to generate the embedded command catalog. Its source commit, export path, SHA-256, operation count, and operation-set SHA-256 are pinned in `internal/spec/provenance.json`. The CLI embeds `internal/spec/data/catalog.bin`, a versioned catalog with independently compressed command groups and snapshot pages. It verifies the catalog’s committed SHA-256 and the reviewed snapshot pin before running a command, then decodes the sections it needs. Schema inspection can recover the full snapshot. Generation and parity tests run offline. Regenerate the distribution license notices with `go generate ./cmd/flint-notices` when linked dependencies change.

When updating it, use `git show <reviewed-commit>:web/apps/developers/src/generated/openapi.json` from a local Flint repository, update the provenance pin and coverage classifications, run `go generate ./internal/cli`, then run `make coverage` and `make contract`. Regenerate the catalog after changes to command definitions, examples, or help metadata too. Set `FLINT_SPEC_REPO` to that local repository when running `go test ./internal/spec` to also compare the pinned source bytes and operation set. The coverage report checks that every public operation has a dedicated command or an explicit exclusion with a reason. Feedback commands are retired; use `flint support open` to start a thread on Flint Help. `x-flint-destructive` alone determines irreversible operations, and `x-flint-secret` marks secret fields.

Tests use local HTTP servers and synthetic credentials. They do not require an API key or write to a Flint account.

## Release

Follow [RELEASING.md](RELEASING.md) for one-time publishing setup, release PRs, tagging a reviewed commit on `main`, installation verification, and recovery from partial publication.

Push a `cli/vX.Y.Z` tag. [`.github/workflows/cli-release.yml`](.github/workflows/cli-release.yml) runs the tests and a sandbox listener check, builds every platform with GoReleaser, then publishes the GitHub release with build provenance, the npm platform packages plus the `@flintpay/cli` wrapper, the container image, and the Homebrew formula in `flint-pay/homebrew-tap`. A tag with a prerelease suffix publishes to the npm `next` tag and skips Homebrew.

GitHub and npm publication verify the contents of an existing release before accepting a rerun.

Before tagging a release, create `flint-pay/homebrew-tap` and configure `FLINT_TEST_API_KEY` in the `cli-release-staging-sandbox` GitHub environment, npm trusted publishing for the six packages, and `HOMEBREW_TAP_TOKEN` for the tap. Use a disposable staging sandbox key for the listener check against `https://api.staging.withflintpay.com`, which creates a customer; never use a live key. Configure the environment to require release approval as described in [RELEASING.md](RELEASING.md#one-time-setup).

The npm trusted publisher must name the `npm` GitHub environment and the `cli-release.yml` workflow. Release installation tests run before publication; public npm, manual, and stable Homebrew installations are verified afterward.

## License

Apache-2.0. See [LICENSE](LICENSE).
