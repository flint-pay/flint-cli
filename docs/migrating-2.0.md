# Migrating to 2.0.0

2.0.0 follows the public API's December 2026 request names. The API refuses the names in the "Remove" column with `400 INVALID_REQUEST`, so upgrade before you run these commands again. Commands that aren't listed keep their flags.

## Renamed inputs

| Command | Remove | Use |
|---|---|---|
| `customer-sessions create` | `--capabilities` | `--scopes` |
| `orders gift-cards create` | `--store-credit-id` | `--gift-card-id` |
| `payment-intents list` | `--decline-code` | `--failure-code` |
| `returns line-items update` | `--requested-variant` | `--requested-variant-id` |
| `returns create`, `returns line-items create`, `me returns create` | `requested_variant` in a line | `requested_variant_id` |
| `subscriptions create`, `subscription-previews create` | `period_ends_at` in an `imported` `billing_start` | `period_end_at` |
| `me payment-methods create` | `--bind-subscription-id` | `--subscription-id`, with `payment_source` in `--input` |
| `payment-methods create`, `me payment-methods create` | `--stripe-payment-method` | `payment_source` in `--input` |

`payment_source` names the credential type and the Stripe ID:

```sh
flint payment-methods create --input '{"customer_id":"cus_01KEZF7C003ACYXT6Q5EQZ78EE","payment_source":{"credential_type":"stripe_payment_method","stripe":{"payment_method":"pm_123"}}}'
```

## Removed inputs

| Command | Removed | Do this instead |
|---|---|---|
| `gift-cards lookup` | `--include-inactive` | Nothing. Lookup returns a card in any status. Check that `status` is `active`, and that `available_money` is positive, before you accept the card. |
| `packages create`, `shipments create` | `--pack-fulfillment-items` and `pack_fulfillment_items` in a package | List every entry of the fulfillment's `line_items` in the package's `items`. |
| `fulfillments dispatch`, `fulfillments complete`, `packages mark-shipped`, `mark-in-transit`, `mark-out-for-delivery`, `mark-delivery-attempted`, `mark-delivered` and `mark-returned` | `--allow-refunded-units` | Run `flint fulfillments release-hold` first, then the action. |
| `packages create`, `shipments create` | `--allow-refunded-units` | The API never accepted it on these commands. Run `flint fulfillments release-hold` first. |
| `payment-links update` | `--notify-ticket-holders` | Nothing. Flint always emails ticket holders when the event's time or venue changes. |

## Removed command

`flint payment-intents attempts block-signals` is gone. To block a card fingerprint, email or IP address from a failed attempt, add it to the matching list with `flint risk-lists items create <risk_list_id> --values VALUE`.

## Changed output

Several resources also changed names in responses, such as `refundable.subtotal_money` on order lines and `billing_hold.started_at` on subscriptions. If a script reads them with `--jq`, `--field` or `--select`, check it against `flint schema output COMMAND --output json` and the [API changelog](https://developers.withflintpay.com/changelog?ref=github-flint-cli).
