# Migrating to 3.0.0

## Pass resource IDs directly

Replace `@last` and qualified references such as `@last.ord` with the ID from the previous command. Flint rejects both forms in ID arguments, ID flags, and MCP path and query inputs before it sends a request. As in 2.0.0, Flint sends them as plain text in `--input` JSON, MCP body fields, and raw `flint api` paths.

In scripts, capture the ID with `--field`.

```sh
customer_id=$(flint customers create --email buyer@example.com --field customer_id)
flint customers get "$customer_id"
```

Run `flint history` to find a recent ID or `flint history --clear --confirm` to clear the list.

## Acknowledge live access on every command

Add `--live` to each live read and write, including raw API calls. This applies to API keys, browser logins, and workload identities. Selecting a live context sets the target. You still need the flag for each command, even if a project file or environment variable selects the credential.

```sh
flint context switch ctx_production --live
flint orders list --live
flint api get /v1/orders --live
```

If Flint can't verify the environment of a partner app, buyer session, or other access token, `--live` acknowledges that the request may reach live data. It leaves the token's environment unchanged. Pass it even when targeting a partner sandbox.

```sh
flint orders list --merchant mer_123 --sandbox test_123 --live
```

Omit `--live` for a verified sandbox credential. Commands such as `flint logout`, `flint version`, and `flint doctor` need no live acknowledgement.

### When you can omit `--live` with a live credential

- `flint whoami`, `flint auth status`, and `flint config validate` can check your credential without `--live`. Use `flint init --live` to set up a project against live data.
- `flint login` can reuse a saved live session. To request live access in a new session, pass `--live`.
- Client dry runs (`--dry-run=client`) and most `--preview` runs no longer need the flag. `flint orders pay --preview` still needs `--live` when you pass a `--payment-source-token` without a payment intent ID. Flint reads the order's payment intents to find a match. Supply the ID with each token, as in `--payment-source-token pi_123=TOKEN`, to skip that lookup.

### Confirm buyer and checkout writes in scripts

If your script uses a buyer token or another token whose environment Flint can't verify, add both `--live` and `--confirm` to 23 commands. The 11 named commands and 12 raw `flint api` calls cover these actions.

- Create a buyer checkout session, send a checkout verification code, or confirm the code.
- Request an email change or account deletion.
- Save a gift card, add a payment method, or set up a Flint Wallet card.
- Resend a license key or an order receipt.
- Pause or resume a subscription.

For example, with the buyer's session token in `FLINT_ACCESS_TOKEN`, pause a subscription with both flags.

```sh
flint me subscriptions pause sub_123 --live --confirm
```

## Update MCP client configuration and calls

Remove `--tools` and its values from the server arguments. Replace individual operation tools in prompts and allowlists. Use `flint_search` to find an operation, `flint_describe` to inspect its inputs, and `flint_help` for guidance. Both `flint_describe` and `flint_help` now reject underscore names such as `refunds_create`. Pass `refunds.create` instead.

Call `flint_read` or `flint_write` with the dotted operation ID. For example, replace `orders_get` with this call.

```json
{"name":"flint_read","arguments":{"operation":"orders.get","arguments":{"order_id":"ord_123"}}}
```

Put execution controls alongside `operation`. Keep the API inputs inside `arguments`.

```json
{"name":"flint_write","arguments":{"operation":"refunds.create","arguments":{"order_id":"ord_123","refund_type":"full"},"idempotency_key":"refund-ord-123-1","dry_run":true}}
```

The MCP server keeps its own live controls. Start it with `flint mcp serve --allow-live` and pass `live: true` on each live call. Approval and masking rules still apply. With `--read-only`, the server omits `flint_write` and refuses write operations.
