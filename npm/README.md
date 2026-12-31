# `@flintpay/cli`

Official command-line interface for Flint's public API.

Every command maps to a documented `/v1` route, so anything you can do over HTTP you can do from a shell, a script, or a CI job.

## Install

```bash
npm install -g @flintpay/cli
```

On macOS and Linux, run `flint upgrade` (or its alias `flint update`) to update the global package and its platform binary to the latest stable release. On Windows, the command prints the exact npm update to run after closing the CLI. `flint upgrade --check` only reports the current and latest stable versions and whether an update is available.

This package resolves a prebuilt binary for your platform. Node `>=18` is required to run the installer. On macOS and Linux you can install with Homebrew instead:

```bash
brew install flint-pay/tap/flint
```

## Sign in (recommended)

For local development, sign in through the Flint website:

```bash
flint auth login
flint doctor
```

Confirm the code shown in your terminal and approve CLI access on the website. Flint validates the OAuth session and stores its access and refresh tokens in your OS keychain. Use `--no-open` to open the printed link yourself, `--profile NAME` for an existing profile, or `--live` to explicitly request production access.

If browser login is unavailable, use `flint auth import` instead.

Browser login grants baseline permissions for common development workflows. Some command groups, including subscriptions, payouts, reports, risk, and advanced commerce operations, require additional access. Add scopes to the active context with `flint reauth --scope SCOPE`; repeat `--scope` when an operation requires multiple scopes. The browser may approve only part of a request, and the CLI reports what was approved. Known command requirements are checked before a request is sent.

Access tokens refresh automatically as needed. `flint auth logout --confirm` revokes the OAuth session before removing its local credentials. If the server does not confirm revocation, logout reports failure and retains the credentials for retry. Imported API-key logout still removes only the local key.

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

Environment credentials (`FLINT_API_KEY`, `FLINT_ACCESS_TOKEN`, or `FLINT_WORKLOAD_IDENTITY_ID`) override configured browser-session contexts. An explicit `--context` cannot be combined with these overrides. Merchant and sandbox guards still apply.

If `flint context list` reports that contexts are unavailable, your existing login remains usable and keeps its live-mode safeguards. Run `flint reauth` later to authorize multiple contexts.

### API keys and automation

For manual setup, create a key in the [Flint dashboard](https://app.withflintpay.com/developers/api-keys) and run `flint auth import`. For CI, supply `FLINT_API_KEY` through your secret store and set `FLINT_NO_INPUT=1`. `flint signup` remains available for creating an account from the terminal.

## Take a payment

```bash
flint checkout create \
  --quick-pay-name T-shirt \
  --amount 2500 \
  --currency USD \
  --open
```

Amounts are integers in the currency's smallest unit, so `2500` is $25.00.

## Forward webhooks to localhost

```bash
flint listen --forward-to http://localhost:8080/webhooks/flint
```

This streams your sandbox's events to a local server with a real signature, so you do not need a tunnel while developing.

## Scripting

For bounded commands, `--output json` prints one JSON envelope on stdout and disables terminal input prompts. `flint auth login` still requires approval on the website; `FLINT_NO_INPUT=1` suppresses opening the browser automatically while allowing website approval and polling. Use `FLINT_API_KEY` for unattended automation. Streaming commands emit newline-delimited JSON instead. `flint listen --output json` writes one listener, webhook event, delivery result, or checkpoint object per line; use `--max-events` or `--for` to bound it. Diagnostics and progress go to stderr, so stdout stays a clean data stream.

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

In CI, pass the key through `FLINT_API_KEY` instead of the keychain, and set `FLINT_OUTPUT=json` and `FLINT_NO_INPUT=1` to make every command non-interactive.

## Documentation

- Guide: https://developers.withflintpay.com/docs/guides/cli?ref=npm-cli
- API reference: https://developers.withflintpay.com/docs/api?ref=npm-cli
- `flint help` for starting points, `flint <command> --help` for any single command
- `flint schema commands customers --output json` for one group's machine-readable commands; omit the group for the complete, large catalog
- `flint schema input customers create --output json` for the JSON Schema of a command's `--input` body

## License

Apache-2.0
