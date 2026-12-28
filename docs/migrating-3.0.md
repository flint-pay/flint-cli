# Migrating to 3.0.0

## Pass resource IDs directly

Replace `@last` and qualified references such as `@last.ord` with the ID from the previous command. Flint rejects either form before sending a request. In scripts, capture the ID with `--field`.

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

Omit the flag for a verified sandbox credential. Keep `--confirm` wherever the operation requires it. Commands such as `flint logout`, `flint version`, and `flint doctor` need no live acknowledgement.

## Update MCP client configuration and calls

Remove `--tools` and its values from the server arguments. Replace individual operation tools in prompts and allowlists. Use `flint_search` to find an operation, `flint_describe` to inspect its inputs, and `flint_help` for guidance.

Call `flint_read` or `flint_write` with the dotted operation ID. For example, replace `orders_get` with this call.

```json
{"name":"flint_read","arguments":{"operation":"orders.get","arguments":{"order_id":"ord_123"}}}
```

Put execution controls alongside `operation`. Keep the API inputs inside `arguments`.

```json
{"name":"flint_write","arguments":{"operation":"refunds.create","arguments":{"order_id":"ord_123","refund_type":"full"},"idempotency_key":"refund-ord-123-1","dry_run":true}}
```

The MCP server keeps its own live controls. Start it with `flint mcp serve --allow-live` and pass `live: true` on each live call. Approval and masking rules still apply. With `--read-only`, the server omits `flint_write` and refuses write operations.
