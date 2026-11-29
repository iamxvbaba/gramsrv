# Payment providers

Real fiat/crypto checkouts for Stars top-ups, Star gifts, giveaways, and
Premium purchases. This replaces the dev-only `/payments/dev-stars` checkout as
the default path while keeping it available for local testing.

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

For gateways whose callback is unsigned or merely a trigger (YooKassa, Overpay,
MulenPay), the service re-reads the authoritative status from the gateway
(`StatusChecker`) before marking the intent paid, so a forged callback cannot
credit anyone.

## Supported providers

| Provider | Rail | Invoices in | Callback auth |
|---|---|---|---|
| CryptoBot | crypto | USD | `Crypto-Pay-API-Signature`: HMAC-SHA256 over the raw body, key = SHA-256 of the API token |
| Heleket | crypto | RUB | body `sign`: MD5 over `base64(json-with-sign-removed) + api_key` |
| Platega | fiat + crypto | RUB | `X-MerchantId` / `X-Secret` header pair |
| Stripe | fiat (cards) | USD | `Stripe-Signature`: HMAC-SHA256 over `<timestamp>.<body>` |
| YooKassa | fiat (cards/SBP) | RUB | unsigned; re-read via API |
| Tribute | fiat | RUB | `trbt-signature`: HMAC-SHA256 hex over the raw body |
| MulenPay | fiat | RUB | SHA-1 body `sign`; re-read via API |
| Pal24 | fiat | RUB | body `SignatureValue`: MD5 upper(`"{OutSum}:{InvId}:{token}"`) |
| WATA | fiat | RUB | `X-Signature`: RSA PKCS#1 v1.5 + SHA-512 over the raw body |
| CloudPayments | fiat (cards) | RUB | `X-Content-HMAC`/`Content-HMAC`: base64 HMAC-SHA256 |
| Freekassa | fiat | RUB | MD5(`shop:amount:secret2:order`) |
| Kassa AI | fiat | RUB | MD5(`shop:amount:secret2:order`) |
| RioPay | fiat | RUB | `X-Signature`: HMAC-SHA512 hex over the raw body |
| SeverPay | fiat | RUB | body `sign`: HMAC-SHA256 over canonical sorted JSON |
| RollyPay | fiat + crypto | RUB | `X-Signature`: HMAC-SHA256 over `"<X-Timestamp>.<body>"` |
| Overpay | fiat | RUB | unsigned; re-read via API (mTLS at the operator proxy) |
| AuraPay | fiat | RUB | `X-SIGNATURE`: HMAC-SHA256 over concatenated sorted values |
| Etoplatezhi | fiat | RUB | body `signature`: HMAC-SHA512 base64 over sorted `key:value` entries |
| Antilopay | fiat | RUB | `X-Apay-Callback`: RSA PKCS#1 v1.5 + SHA-256 over the raw body |
| Jupiter | fiat | RUB | body `signature`: HMAC-SHA256 over `key=value` chunks |
| CisPay | fiat + crypto | RUB | `X-Signature`: HMAC-SHA256 hex over the raw body |
| TabPay | fiat | RUB | `X-Signature-V2`: HMAC-SHA256 over `"<X-Timestamp>.<body>"` |
| Anore | fiat | RUB | `Anore-Signature`: HMAC-SHA256 hex over the raw body |
| PayHot | fiat + crypto | RUB | `PayHot-Signature`: `t=..,v2=..` HMAC-SHA256 over `"<t>.<body>"` |
| ParityPay | fiat | RUB | `X-SIGNATURE`: HMAC-SHA256 over concatenated sorted values |
| Donut | fiat | RUB | body `signature`: HMAC-SHA256 over `key=value` chunks |
| Lava | fiat | RUB | `Authorization`/`Signature`: HMAC-SHA256 (raw body or canonical JSON) |
| Cashera | fiat + crypto | RUB | `X-Api-Key` + `X-Secret` constant-time compare |
| Apple IAP | fiat (Apple) | USD | `signedPayload` JWS: ES256/RS256 over the x5c chain up to an Apple root |

Only providers whose credentials are set are constructed. The first configured
provider in `TELESRV_PAYMENT_PROVIDER_ORDER` serves the displayed Stars catalog;
because each gateway claims one currency, USD and RUB gateways coexist.

**Apple IAP** verifies App Store Server Notifications v2 rather than hosting a
checkout. The iOS client obtains the checkout token, completes the StoreKit
purchase with `appAccountToken` set to that token, and the notification's
`signedTransactionInfo` is verified (JWS signature over the `x5c` leaf, chain up
to the configured Apple root certificates) and matched back to the intent. Set
`BUNDLE_ID` and `ROOT_CERT_PATHS` (comma-separated Apple root PEM files);
`ALLOW_UNVERIFIED=true` skips chain verification and is for local testing only.

## Configuration

Every gateway uses one naming scheme: `TELESRV_PAYMENT_<NAME>_<FIELD>`, with the
lowercase gateway id from the table above. `TELESRV_PAYMENT_PROVIDERS` lists the
gateways to enable (a listed gateway missing its credentials is skipped).

| Variable | Default | Meaning |
|---|---|---|
| `TELESRV_PAYMENT_PROVIDERS` | every known id | Gateways to enable |
| `TELESRV_PAYMENT_PROVIDER_ORDER` | `cryptobot,heleket,platega,stripe` | Preference order |
| `TELESRV_STARS_TOPUP_TIERS` | `1000:99,2500:199,5000:399` | Stars catalog, USD minor units |
| `TELESRV_PAYMENT_USD_RUB_RATE` | `90` | USD->RUB conversion |
| `TELESRV_PAYMENT_INTENT_TTL` | `15m` | Checkout intent lifetime |
| `TELESRV_PAYMENT_RECONCILE_INTERVAL` | `1m` | Reconciler sweep; `0` disables |

Per-gateway fields (see `.env.example` for the full list):

- **cryptobot**: `API_TOKEN`, `BASE_URL`, `TESTNET`, `ASSETS`, `EXPIRES_HOURS`
- **heleket**: `MERCHANT_ID`, `API_KEY`, `BASE_URL`, `DEFAULT_CURRENCY`, `NETWORK`, `LIFETIME_SECONDS`
- **platega**: `MERCHANT_ID`, `SECRET`, `BASE_URL`, `API_VERSION`, `CURRENCY`, `METHODS`
- **stripe**: `SECRET_KEY`, `WEBHOOK_SECRET`, `BASE_URL`, `CURRENCY`
- **yookassa**: `SHOP_ID`, `SECRET_KEY`, `BASE_URL`, `RETURN_URL`
- **tribute**: `DONATE_LINK`, `API_KEY`
- **mulenpay**: `API_KEY`, `SHOP_ID`, `SECRET_KEY`, `BASE_URL`
- **pal24**: `API_TOKEN`, `SHOP_ID`, `BASE_URL`, `SIGNATURE_TOKEN`
- **wata**: `ACCESS_TOKEN`, `PUBLIC_KEY` (PEM), `BASE_URL`
- **cloudpayments**: `PUBLIC_ID`, `API_SECRET`, `BASE_URL`, `CURRENCY`
- **freekassa** / **kassa_ai**: `SHOP_ID`, `API_KEY`, `SECRET_WORD_2`, `BASE_URL`, `CURRENCY`, `PAYMENT_SYSTEM_ID`, (`EMAIL`, `IP`)
- **riopay**: `API_TOKEN`, `WEBHOOK_SECRET`, `BASE_URL`
- **severpay**: `MID`, `TOKEN`, `BASE_URL`, `CURRENCY`
- **rollypay**: `API_KEY`, `SECRET_KEY`, `BASE_URL`
- **overpay**: `USERNAME`, `PASSWORD`, `PROJECT_ID`, `BASE_URL`, `CURRENCY`
- **aurapay**: `API_KEY`, `SHOP_ID`, `SECRET_KEY`, `BASE_URL`
- **etoplatezhi**: `PROJECT_ID`, `SECRET_KEY`, `BASE_URL`, `CURRENCY`
- **antilopay**: `PROJECT_ID`, `SECRET_ID`, `PRIVATE_KEY`, `PUBLIC_KEY`, `BASE_URL`, `CURRENCY`, `PRODUCT_NAME`, `PRODUCT_TYPE`
- **jupiter**: `TOKEN`, `SECRET`, `BASE_URL`, `CURRENCY`, `METHOD_ID`, `FALLBACK_EMAIL`, `FALLBACK_PHONE`, `FALLBACK_NAME`
- **cispay**: `SHOP_ID`, `API_KEY`, `BASE_URL`
- **tabpay**: `API_KEY`, `WEBHOOK_SECRET`, `BASE_URL`
- **anore**: `API_KEY`, `SECRET_KEY`, `SHOP_ID`, `API_URL`
- **payhot**: `API_KEY`, `WEBHOOK_SECRET`, `PREVIOUS_WEBHOOK_SECRET`, `BASE_URL`, `METHOD`
- **paritypay**: `SHOP_ID`, `SECRET_KEY`, `CALLBACK_SECRET`, `BASE_URL`
- **donut**: `TOKEN`, `SECRET`, `BASE_URL`, `CURRENCY`, `METHOD_ID`
- **lava**: `SHOP_ID`, `SECRET_KEY`, `WEBHOOK_SECRET`, `BASE_URL`, `CURRENCY`
- **cashera**: `API_KEY`, `API_SECRET`, `BASE_URL`
- **apple_iap**: `BUNDLE_ID`, `ROOT_CERT_PATHS` (Apple root PEM files), `ALLOW_UNVERIFIED`

## Operational notes

- The checkout page and webhooks live on the public-link listener, so
  `TELESRV_PUBLIC_LINK_WEB_ADDR` and `TELESRV_PUBLIC_BASE_URL` must be reachable
  by both the client and the gateway. Configure each gateway to call
  `https://<TELESRV_PUBLIC_BASE_URL>/payments/webhook/<provider>`.
- Payment intents are stored in `payment_intents` (migration
  `20261129040000_payment_providers`).
- A paid intent settles during `payments.sendPaymentForm`. If the client
  disappears after paying, the reconciler rebuilds the persisted form and
  settles with no origin session; settlement is idempotent.
- Overpay expects mTLS; terminate the client certificate at the operator's
  reverse proxy and point `TELESRV_PAYMENT_OVERPAY_BASE_URL` at it.

## Admin panel

The **Economy > Payment providers** tab (`/payments`, right `payments.manage`)
lists the configured providers and recent checkout intents and offers a
**Reconcile now** button. The browser talks to the panel server, which proxies
reads and the sweep to the internal Admin API (`GET /v1/payments/providers`,
`GET /v1/payments/intents`, `POST /v1/payments/reconcile`). No route exposes a
provider credential.
