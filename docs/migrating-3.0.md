# Migrating to 3.0.0

## Handle exit 7 before retrying

Scripts that retry on network errors must now handle exit 7 separately. A timeout after sending a write can mean it succeeded.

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

For `listen`, `trigger`, `--wait-for`, and pagination, check the failed request separately from completed steps. MCP reports the whole call in `cli.outcome` and `cli.unanswered`. An API error in the same result describes the last response.

## Pass resource IDs directly

Replace `@last` and qualified references such as `@last.ord` with the ID from the previous command. Flint rejects both forms in ID arguments, ID flags, and MCP path and query inputs before it sends a request. As in 2.0.0, Flint sends them as plain text in `--input` JSON, MCP body fields, and raw `flint api` paths.

In scripts, capture the ID with `--field`.

```sh
customer_id=$(flint customers create --email buyer@example.com --field customer_id)
flint customers get "$customer_id"
```

Run `flint history` to find a recent ID or `flint history --clear --confirm` to clear the list.

## Update scripts that read secrets

If a script reads a secret with `--field`, add `--reveal`. Without it, Flint refuses a known hidden field before sending a request. For example, to capture a new sandbox key, run the command in a private shell with tracing off.

```sh
key=$(flint api-keys create --name ci --access read_only --confirm --reveal --field secret_key)
```

To keep the key out of stdout, choose a new file instead. The key is in `.fields["/data/secret_key"]`.

```sh
flint api-keys create --name ci --access read_only --confirm --secrets-file ./ci-key.json
```

- Human, JSON, NDJSON, `--select`, and `--jq` output now show `[REDACTED]` for hidden values. Checkout, invoice, access, exchange payment, and payment action links stay visible.
- Masked lists and objects keep their structure. For example, `--jq '.data.gift_card_codes[0].code'` returns `[REDACTED]` when the refund includes a gift card code.
- If output fails after a successful write, Flint exits with code 7 and sets `error.retryable` to `false` in JSON. Don't repeat the write. Check the error for the resource ID and saved file path.
- In the [official container](../README.md#run-in-a-container) or with `CI=true`, choose a persistent `--secrets-file` or pass `--reveal`. Otherwise, commands that can issue one-time secrets stop before sending.
- On a persistent machine, Flint saves one-time keys (including demo keys), signing secrets, partner app client secrets, and gift card codes under `secrets/` in the Flint config directory. The path goes to stderr. For unknown raw writes, Flint saves every field it hides.
- `--secrets-file PATH` saves all hidden fields from a write, including customer session tokens and upload targets. Reads never create a file. Flint refuses existing files and symbolic links at the destination and removes unused files. Move the values to your secret store, then delete the file.
- Keep logs private. If saving fails after issuance, stderr includes the one-time secret and a warning. If you requested the file, the command also exits with an error. Don't repeat the write.
- After Ctrl-C during a write that can issue a secret, check stderr for recovery instructions. Press Ctrl-C again to stop waiting.
- `flint auth token` and `flint license-keys reveal` still print the credential. Add `--reveal` to `license-keys rotate-key` to print the rotated key. Invoice PDF output stays the same. Use `--save-to invoice.pdf` to save a copy or `--save-to -` to pipe it without `--reveal`.
- `flint listen` hides secrets in displayed events. Forwarded webhook bodies and signatures stay unchanged. `flint webhook-endpoints sign-delivery` still prints the signed body and headers.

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

### Calls without a credential

Pass `--live` for `license-keys validate`, `license-key-activations create`, and `license-key-activations release` when you omit the credential. The first product ID picks the environment. Also pass `--live` for `customer-sessions refresh`, where the refresh token picks the session.

Use `--live` for `payment-links resolve` and `shops resolve`. Both can create a checkout session. Resolving a shop can also create an order. These rules apply to raw `flint api` calls too.

The following public routes keep their existing rules.

- `openapi get` returns the public API description. Demo session creation and reset use isolated demo data.
- Onboarding start and email verification set up a new account. OAuth device authorization, reauthorization, contexts, token exchange, and revocation handle sign-in. The partner authorization preview describes the consent request. Authorization with `mode=live` still needs `--live`.
- Public shop, listing, and payment link reads show the published offer.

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

The MCP server keeps its own live controls. Start it with `flint mcp serve --allow-live` and pass `live: true` on each live read and write. Use both controls whenever Flint can't verify the environment, including calls with a partner token. MCP still masks secrets, including shareable links. Neither terminal flag is available through MCP. With `--read-only`, the server omits `flint_write` and refuses write operations.
