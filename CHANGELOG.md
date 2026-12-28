# Changelog

## 3.0.0-beta.1

See [Migrating to 3.0.0](docs/migrating-3.0.md) for script and MCP examples.

- When Flint sends a positive `Retry-After`, the CLI waits at least that long and adds up to five seconds of random delay so commands retry at different times.
- **Breaking** Exit 7 means a write may have taken effect. Check `error.outcome` and `error.unanswered` in JSON or `cli.outcome` and `cli.unanswered` in MCP. A network error exits 5 only when no write was applied.
- Uncertain keyed writes show the key and the command to repeat the same request. The CLI counts each write attempt and keeps track of unanswered attempts even after a later refusal.
- `flint signup` creates the initial sandbox key through `POST /v1/api-keys`. You can correct a mistyped verification code when Flint refuses it.
- **Breaking** `flint signup` no longer accepts `--country` or `--requested-capability`. Flint doesn't use them when it creates the account.
- `flint listen --forward-to` skips events Flint refuses to sign and keeps listening.
- **Breaking** Flint hides response secrets by default and saves one-time secrets in a private file. Use `--secrets-file PATH` to choose a new file or `--reveal --field secret_key` to read a key directly. In the official container or with `CI=true`, commands that can issue one-time secrets require one of these flags. Reads never create a secrets file. Checkout, invoice, access, exchange payment, and payment action links stay visible. You can still pipe invoice PDFs with `--save-to -`.
- **Breaking** Without a credential, pass `--live` for customer session refresh, license validation, activation or release, `payment-links resolve`, and `shops resolve`. When Flint can't verify an environment, MCP reads and writes require both `--allow-live` and `live: true`.
- **Breaking** Pass resource IDs directly. If you use `@last` or `@last.<prefix>` in ID arguments, ID flags, or MCP path and query inputs, Flint stops before sending a request. As in 2.0.0, Flint sends them as plain text in `--input` JSON, MCP body fields, and raw `flint api` paths. You can still list and clear history.
- **Breaking** Pass `--live` on every command that reads or changes live merchant data, even with a saved live context. Tokens whose environment Flint can't verify also require `--live`.
- **Breaking** With a buyer token or any token whose environment Flint can't verify, scripts now need `--live` and `--confirm` on 23 commands. These cover buyer checkouts, checkout verification, account changes, gift cards, payment methods, wallet card setup, resending license keys and receipts, and pausing or resuming subscriptions. For example, run `flint me subscriptions pause sub_123 --live --confirm`.
- With a live credential, you can now omit `--live` for `whoami`, `auth status`, `config validate`, `login` with a saved session, client dry runs, and most `--preview` runs. `orders pay --preview` still needs `--live` when a `--payment-source-token` lacks a payment intent ID and Flint has to look it up.
- **Breaking** The MCP server no longer accepts `--tools` or individual operation tools. Use `flint_search`, `flint_describe`, `flint_read`, `flint_write`, and `flint_help`. For `flint_describe` and `flint_help`, replace underscore names such as `refunds_create` with dotted IDs such as `refunds.create`.

## 2.0.0

- **Breaking:** flags follow the API's December 2026 request names. For example, `customer-sessions create` takes `--scopes` instead of `--capabilities`, and `orders gift-cards create` takes `--gift-card-id` instead of `--store-credit-id`. The [migration guide](docs/migrating-2.0.md) lists every renamed and removed flag. The API refuses the old names, so CLI 1.0.0 can't send these inputs.
- **Breaking:** `flint payment-intents attempts block-signals` is removed. Add entries to the default block lists with `flint risk-lists items create`.
- `flint gift-cards lookup` returns a card in any status, including pending, frozen and closed cards. A frozen card can carry a positive `available_money`, so check that `status` is `active` before you accept a card as payment.
- Set a live shop's address with `flint shops create --handle` or `flint shops update --handle`.
- The embedded API snapshot matches the current public API.

## 1.0.0

- The CLI and its local MCP server send `Flint-Version: 2026-12-14`, the stable API baseline. The server must support this date.
- The command catalog includes the latest stable API operations, including guest exchange payment links. Run `flint help` to see the commands available for your credentials.
- Completed lists fetched with `--all` omit `next_page_token`. Check for that field before trying to continue a list.

## 0.24.1-beta.1

Install this CLI prerelease with `npm install -g @flintpay/cli@0.24.1-beta.1`.

- Completed lists fetched with `--all` omit `next_page_token`. Scripts can check whether the field exists to detect a continuation token.
- When an API error tells you how to retry after refreshing a resource, the CLI shows the API's instructions. If a payment outcome is unclear, keep the original idempotency key and follow the API's recovery instructions.

## 0.24.0 (2026-11-28)

- The CLI and local MCP use the current public API schema, including checkout custom fields, platform fee rules, customer marketing consent, and shop buyer fields.
- Saved API-key profiles use the server where the key was imported or created. Re-import older saved keys with the intended `FLINT_BASE_URL` to bind them.
- Staging credential guidance links to the staging Dashboard. Sandbox listing explains its live credential requirement up front. Shop listing summaries show the listing ID, name, and price range.

## 0.23.0 (2026-11-25)

- Create, list, get, update, and archive shops with `flint shops create`, `list`, `get`, `update`, and `delete`. List a shop's listings with `flint shops listings list`.
- Use `flint shops public get` and `flint shops listings public get` to read public shops and listings. Use `flint shops resolve` to create a checkout session for a shop cart. Keep and reuse the same resolution context and idempotency key when retrying a resolve.
- The embedded API snapshot now matches Flint `a99c1d7b20`. See the [SDK migration notes](https://github.com/flint-pay/flint-sdks/blob/v8.0.0-beta.12/MIGRATION.md#changes-in-800-beta12) for changes to shared payment-link models and the API fields used in request bodies and JSON output.

## 0.22.0 (2026-11-21)

- Add the card fingerprint, email, and IP address from a failed or blocked payment attempt to the default block lists with `flint payment-intents attempts block-signals <payment_intent_id> <payment_attempt_id>`. Existing entries are kept, and MCP routes the operation through `flint_write`. The embedded API snapshot now matches Flint `cfe039b718`.
- Payment intent attempt arguments expect `pia_` IDs, and order payment attempt arguments expect `opat_` IDs. MCP keeps `checkout_session_id` in selected results from `checkout-sessions.create` and `me.checkout-sessions.create`.
- `flint payout-destinations list` shows each destination's bank name, last four digits, currency, and whether it is the default for that currency.
- `flint support open` opens the staging Help site when the CLI uses the staging API, including through a saved staging login.
- On Linux, `flint signup` saves a new profile's credential in the private credential file when the default keyring is unavailable and prints the file's path. An explicit `--credential-store keyring` still requires a working keyring.
- The README shows how to run the published container image.

## 0.21.0 (2026-11-19)

- Manage license keys and pools from the CLI or MCP. Import keys from text or CSV with `flint license-key-pools add-keys`. MCP routes license lookup and validation through `flint_read`.
- MCP redacts credentials from tool results and discards credentials echoed in errors. Credentials issued by successful calls and eligible remediation links go to a private file on the machine running Flint. Open the file there and delete it after use.
- Set the business time zone on the first signup call with `flint signup --timezone` or the MCP `timezone` field. Use an IANA name such as `America/Chicago`.
- `flint listen` retries webhook signing after throttling and transient failures and retains pending events across transport failures. Help search prioritizes listener and signing commands for webhook verification queries.
- The CLI and MCP validate positive payment amounts locally, including payment link amounts, payment intent amounts, and explicit capture amounts.
- Buyer subscription previews use `flint_write` in MCP. The CLI advertises idempotency only for API operations that support it.
- Help search finds commands for common merchant tasks. Unscheduled invoice drafts avoid the confirmation required to issue or schedule an invoice, and revoking the active API key warns that calls with that key will stop.
- `flint settings get` and `flint settings update` include the `receipts` section. Set `receipts.footer_text` to change the receipt note. Use `flint orders edits cancel` to cancel an order edit.
- Customer phone flags explain the required E.164 format and that the CLI trims surrounding whitespace.

## 0.20.5 (2026-11-17)

- MCP servers pin their startup context and credential. Changing the saved selection or replacing the credential returns `MCP_CONTEXT_CHANGED` and requires a server restart. OAuth refresh and live-access safeguards remain in effect.

## 0.20.3 (2026-11-16)

- Default browser login requests permissions for shop operations and financial reads. More sensitive operations still require explicit scopes.
- `flint reauth` without `--scope` retains prior permissions for each existing context unless you remove them in the browser. Servers without this support return `REAUTH_PRESERVE_UNAVAILABLE`.
- `flint signup` accepts `--business-name` and applies the supplied website and support details to a new merchant. Interrupted signup retains the verified merchant details; existing merchants keep their profile.
- Live-mode MCP guidance explains how to authorize and select a live login context.

## 0.20.2 (2026-11-16)

- `flint listen --forward-to URL` now creates or reuses a sandbox JWT endpoint and prints its stable ID for receiver verification. Existing endpoints passed with `--webhook-endpoint-id` keep their configuration and subscriptions. Event filters follow those subscriptions, and individual signing refusals produce `skipped` records without ending the session or counting toward `--max-events`.
- Calendar filters use the merchant's `timezone` from `GET /v1/merchant`.
- Piped or redirected downloads write raw file bytes in human output. Delivery-method validation reports the selected request variant.
- Order summaries include the receipt number, payment status, total, and buyer, including buyer order lists.
- Promotion attribute discovery includes the complete attribute, type, and operator matrix. CLI and MCP dry runs reject unknown attributes while preserving metadata keys.
