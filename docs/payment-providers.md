# Payment providers

Real fiat/crypto checkouts for Stars top-ups, Star gifts, giveaways, and
Premium purchases. This replaces the dev-only `/payments/dev-stars` checkout as
the default path while keeping it available for local testing.

## Supported providers

| Provider | Rail | Invoices in | Callback auth |
|---|---|---|---|
| CryptoBot (Crypto Pay API) | crypto | USD | `Crypto-Pay-API-Signature`: HMAC-SHA256 over the raw body, key = SHA-256 digest of the API token |
| Heleket | crypto | RUB | body `sign`: MD5 over `base64(json-with-sign-removed) + api_key` |
| Platega | fiat + crypto | RUB | `X-MerchantId` / `X-Secret` header pair |
| Stripe | fiat (cards) | USD | `Stripe-Signature`: HMAC-SHA256 over `<timestamp>.<body>` |

Only the providers whose credentials are set are constructed. The first
configured provider in `TELESRV_PAYMENT_PROVIDER_ORDER` serves the displayed
Stars catalog; because each provider claims one currency, a USD and a RUB
gateway can coexist and both currencies are exposed.

## Flow

```
client: payments.getPaymentForm
  -> rpc: persist PaymentIntent (pending) + provider.Create -> payments.paymentForm{URL}
  -> client opens  GET /payments/checkout?token=...   (public-link listener)
       shows the provider pay page/QR and polls GET /payments/status
  -> user pays at the gateway
  -> gateway -> POST /payments/webhook/<provider>
       signature verified; intent flips pending -> paid (idempotent)
  -> checkout page sees paid -> posts payment_form_submit
  -> client: payments.sendPaymentForm
  -> rpc: requires intent status == paid, then runs the existing
       Stars.Purchase / Premium.Purchase settlement (idempotent)
```

The provider callback is the only source of truth for payment. The client's
credentials are a token that names the intent; the RPC layer never trusts them
for payment status. A replayed callback is a no-op, and a replayed
`sendPaymentForm` settles exactly once through the existing form idempotency.

## Pricing

`TELESRV_STARS_TOPUP_TIERS` is the Stars catalog in USD minor units, e.g.
`1000:99,2500:199`. The active provider re-prices each tier into its own
currency. `TELESRV_PAYMENT_USD_RUB_RATE` is the operator-set USD->RUB rate used
when a gateway invoices in a different currency than the client displayed. There
is no live FX feed yet; treat the rate as a manual setting (the same approach
the crypto donation watcher uses).

## Configuration

| Variable | Default | Meaning |
|---|---|---|
| `TELESRV_STARS_TOPUP_TIERS` | `1000:99,2500:199,5000:399` | Stars catalog, USD minor units |
| `TELESRV_PAYMENT_PROVIDER_ORDER` | `cryptobot,heleket,platega` | Provider preference order |
| `TELESRV_PAYMENT_USD_RUB_RATE` | `90` | USD->RUB conversion rate |
| `TELESRV_PAYMENT_INTENT_TTL` | `15m` | Checkout intent lifetime |
| `TELESRV_CRYPTOBOT_API_TOKEN` | (empty) | Enables CryptoBot |
| `TELESRV_CRYPTOBOT_ASSETS` | `USDT,TON,BTC,ETH` | Accepted assets; the first is used |
| `TELESRV_CRYPTOBOT_TESTNET` | `false` | Use the CryptoBot testnet base URL |
| `TELESRV_CRYPTOBOT_EXPIRES_HOURS` | `24` | Invoice expiry |
| `TELESRV_HELEKET_MERCHANT_ID` / `_API_KEY` | (empty) | Enables Heleket |
| `TELESRV_HELEKET_DEFAULT_CURRENCY` / `_NETWORK` | `USDT` / (empty) | Payout asset/network |
| `TELESRV_HELEKET_LIFETIME_SECONDS` | `3600` | Invoice lifetime (clamped 300..43200) |
| `TELESRV_PLATEGA_MERCHANT_ID` / `_SECRET` | (empty) | Enables Platega |
| `TELESRV_PLATEGA_API_VERSION` | `v1` | `v1` or `v2` |
| `TELESRV_PLATEGA_CURRENCY` | `RUB` | Invoice currency |
| `TELESRV_PLATEGA_METHODS` | `2` | Method codes; `2`=SBP, `11`=cards RUB, `12`=international, `13`=crypto |
| `TELESRV_STRIPE_SECRET_KEY` | (empty) | Enables Stripe Checkout |
| `TELESRV_STRIPE_WEBHOOK_SECRET` | (empty) | Stripe webhook signing secret |
| `TELESRV_STRIPE_CURRENCY` | `USD` | Session currency |
| `TELESRV_PAYMENT_RECONCILE_INTERVAL` | `1m` | Reconciler sweep; `0` disables |

## Operational notes

- The checkout page and webhooks live on the public-link listener, so
  `TELESRV_PUBLIC_LINK_WEB_ADDR` and `TELESRV_PUBLIC_BASE_URL` must be reachable
  by both the client and the gateway. Without them the hosted checkout and
  callbacks cannot work.
- The gateway must be configured to call
  `https://<TELESRV_PUBLIC_BASE_URL>/payments/webhook/<provider>`.
- Payment intents are stored in `payment_intents` (migration
  `20261129010000_payment_providers`).
- A paid intent settles during `payments.sendPaymentForm`. If the client
  disappears after paying, the reconciler (`TELESRV_PAYMENT_RECONCILE_INTERVAL`)
  rebuilds the persisted form and settles the intent with no origin session, so
  the credit lands anyway. Settlement is idempotent, so a late
  `sendPaymentForm` returns the original receipt.

## Admin panel

The **Economy > Payment providers** tab (`/payments`, right
`payments.manage`) lists the configured providers and recent checkout intents
and offers a **Reconcile now** button. The browser talks to the panel server,
which proxies reads and the sweep to the internal Admin API
(`GET /v1/payments/providers`, `GET /v1/payments/intents`,
`POST /v1/payments/reconcile`). Providers are environment-configured, so the
page is read-only; no route exposes a provider credential.
