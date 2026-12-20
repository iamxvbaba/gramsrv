# Payment providers

Real fiat/crypto checkouts for Stars top-ups, Star gifts, giveaways, and
Premium purchases. This replaces the dev-only `/payments/dev-stars` checkout as
the default path while keeping it available for local testing.

## Flow

```
client: payments.getPaymentForm
  -> rpc: persist PaymentIntent (pending) + provider.Create -> payments.paymentForm{URL}
  -> client opens the form URL: the gateway's hosted page, or (for QR-only
       gateways) GET /payments/checkout?token=... which renders the QR payload
       and polls GET /payments/status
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

For gateways whose callback is unsigned, merely a trigger, or needs an
authoritative settlement read (CloudPayments, CoinGate, Mollie, MulenPay, Nano,
OpenNode, Overpay, PayPal, YooKassa), the service re-reads the status/amount
from the gateway (`StatusChecker`) before marking the intent paid, so a forged
callback cannot credit anyone. That re-read only happens after the callback
resolves to a known intent, so an attacker cannot make the server call the
merchant API for random ids; the endpoint is additionally rate-limited.

The settled amount and currency must both be present, comparable to the
invoiced `charge_currency` after normalization, and cover the invoiced
`charge_amount` before the intent is marked paid. The check fails closed:
missing, mismatched, unparsable or non-finite amounts/currencies are rejected,
so a provider whose callback or `StatusChecker` response omits them cannot
settle an intent. This closes the crypto underpayment vector.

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
| CloudPayments | fiat (cards) | RUB | `X-Content-HMAC`/`Content-HMAC`: base64 HMAC-SHA256; re-read via API |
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
| 2328.io | crypto | USD | body `sign`: HMAC-SHA256 hex over `base64(compact JSON with sign removed)` |
| PayPal | fiat (cards/balance) | USD | `PayPal-Transmission-Sig`: RSA PKCS#1 v1.5 + SHA-256 over `<id>\|<time>\|<webhook id>\|<crc32>`; re-read via API |
| Mollie | fiat (iDEAL/cards/SEPA) | EUR | unsigned; webhook carries only the payment id, re-read via API |
| Adyen | fiat + wallets | EUR | `additionalData.hmacSignature`: HMAC-SHA256 base64 over `pspReference:originalReference:merchantAccountCode:merchantReference:value:currency:eventCode:success` |
| Checkout.com | fiat + wallets | EUR | `Cko-Signature`: HMAC-SHA256 hex over the raw body |
| Square | fiat (cards) | USD | `x-square-hmacsha256-signature`: base64 HMAC-SHA256 over `notificationURL + raw body` |
| Cryptomus | crypto | USD | body `sign`: MD5 over `base64(json-with-sign-removed) + api_key` |
| CoinGate | crypto | USD | callback `token` (HMAC-SHA256 of the order id); re-read via API |
| NOWPayments | crypto | USD | `x-nowpayments-sig`: HMAC-SHA512 hex over the keys-sorted body |
| OpenNode | crypto (BTC/Lightning) | USD | body `hashed_order`: HMAC-SHA256 hex over the charge id; re-read via API |
| Nano | crypto (XNO, direct to the operator account) | USD | unsigned node callback is a trigger only; the paid state is re-read from the operator's node |
| Alipay | fiat (QR) | CNY | form `sign`: RSA2 (SHA256withRSA) over the sorted params minus `sign`/`sign_type` |
| WeChat Pay | fiat (QR) | CNY | `Wechatpay-Signature`: RSA-SHA256 over `<timestamp>\n<nonce>\n<body>` + AES-256-GCM resource decrypt |

Only providers whose credentials are set are constructed. The first configured
provider in `TELESRV_PAYMENT_PROVIDER_ORDER` serves the displayed Stars catalog
(and is what the admin panel shows as active); `CreateCheckout` additionally
prefers the gateway that already invoices in the requested currency, so a
USD-priced Premium form is not converted when a USD gateway exists. When two
gateways share the catalog currency, order decides which serves it.

**Apple IAP is not wired.** A correct flow needs the intent token delivered to
the client (the checkout URL is the only channel today), a UUID `appAccountToken`
(StoreKit rejects the 32-char checkout token), and verification of `productId`
and price against the intent — none of which exist yet. Until that client flow
does, an `apple_iap` notification cannot be matched or amount-checked, so it is
deliberately absent from the registry rather than accepting unverifiable
purchases.

## Configuration

Every gateway uses one naming scheme: `TELESRV_PAYMENT_<NAME>_<FIELD>`, with the
lowercase gateway id from the table above. `TELESRV_PAYMENT_PROVIDERS` lists the
gateways to enable (a listed gateway missing its credentials is skipped).

| Variable | Default | Meaning |
|---|---|---|
| `TELESRV_PAYMENT_PROVIDERS` | every known id | Gateways to enable |
| `TELESRV_PAYMENT_PROVIDER_ORDER` | `cryptobot,heleket,platega,stripe` | Preference order |
| `TELESRV_STARS_TOPUP_TIERS` | `1000:99,2500:199,5000:399` | Stars catalog, USD minor units |
| `TELESRV_PAYMENT_INTENT_TTL` | `15m` | Checkout intent lifetime |
| `TELESRV_PAYMENT_RECONCILE_INTERVAL` | `1m` | Reconciler sweep; `0` disables |
| `TELESRV_PAYMENT_RECONCILE_ATTEMPTS` | `5` | Failures before an intent is flagged for attention |
| `TELESRV_PAYMENT_INTENT_RETENTION` | `2160h` (90d) | Retention for expired/failed intents; paid rows are kept |
| `TELESRV_PAYMENT_USD_RUB_RATE` / `_EUR_RATE` / `_CNY_RATE` | `0` | USD<->RUB/EUR/CNY conversion; required (rather than defaulted) when an enabled gateway invoices in that currency |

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
- **2328**: `PROJECT_UUID`, `API_KEY`, `BASE_URL`, `CURRENCY`, `TO_CURRENCY`, `NETWORK`, `TTL_SECONDS`, `USER_AGENT`
- **paypal**: `CLIENT_ID`, `SECRET`, `WEBHOOK_ID`, `BASE_URL`, `CURRENCY`, `BRAND_NAME`
- **mollie**: `API_KEY`, `BASE_URL`, `CURRENCY`
- **adyen**: `API_KEY`, `MERCHANT_ACCOUNT`, `HMAC_KEY`, `BASE_URL`, `CURRENCY`
- **checkoutcom**: `SECRET_KEY`, `SIGNATURE_KEY`, `BASE_URL`, `CURRENCY`
- **square**: `ACCESS_TOKEN`, `LOCATION_ID`, `SIGNATURE_KEY`, `WEBHOOK_URL`, `BASE_URL`, `CURRENCY`
- **cryptomus**: `MERCHANT_ID`, `API_KEY`, `BASE_URL`, `CURRENCY`
- **coingate**: `API_TOKEN`, `WEBHOOK_SECRET`, `BASE_URL`, `CURRENCY`
- **nowpayments**: `API_KEY`, `IPN_SECRET`, `BASE_URL`, `CURRENCY`
- **opennode**: `API_KEY`, `BASE_URL`, `CURRENCY`
- **nano**: `ACCOUNT`, `NODE_URL`, `PRICE`, `CURRENCY`, `HISTORY` (see below)
- **alipay**: `APP_ID`, `SELLER_ID`, `PRIVATE_KEY` (PEM), `ALIPAY_PUBLIC_KEY` (PEM), `GATEWAY_URL`, `CURRENCY`, `SUBJECT`
- **wechatpay**: `MCH_ID`, `APP_ID`, `SERIAL_NO`, `PRIVATE_KEY` (PEM), `API_V3_KEY` (32 bytes), `PLATFORM_CERT` (PEM), `BASE_URL`, `CURRENCY`

## Operational notes

- The checkout page and webhooks live on the public-link listener, so
  `TELESRV_PUBLIC_LINK_WEB_ADDR` and `TELESRV_PUBLIC_BASE_URL` must be reachable
  by both the client and the gateway. Configure each gateway to call
  `https://<TELESRV_PUBLIC_BASE_URL>/payments/webhook/<provider>`.
- Payment intents are stored in `payment_intents` (migration
  `20261129040000_payment_providers`).
- A paid intent settles during `payments.sendPaymentForm`. If the client
  disappears after paying, the reconciler rebuilds the persisted form and
  settles with no origin session; settlement is idempotent. A settlement that
  keeps failing is retried up to `TELESRV_PAYMENT_RECONCILE_ATTEMPTS` times and
  then flagged `needs_attention` so it leaves the sweep and cannot block newer
  paid intents. The admin panel shows the badge with a **Retry** button that
  clears the flag and re-queues the intent.
- **Late callbacks are honoured.** The intent TTL is `max(TELESRV_PAYMENT_INTENT_TTL,
  gateway expiry)`; if a gateway still confirms after our TTL has elapsed (crypto
  invoices are often longer-lived), the pending→expired intent is still moved to
  paid and the reconciler settles it, rather than dropping the money.
- Expired/failed intents are pruned after `TELESRV_PAYMENT_INTENT_RETENTION`;
  paid rows are kept as the purchase audit trail.
- Startup fails if a configured gateway invoices in a currency other than USD,
  RUB, EUR or CNY (those are the only four the catalog conversion understands).
- **QR-only gateways.** Alipay (precreate) and WeChat Pay (Native) return a
  payment string instead of a hosted page: the charge carries a `qr_payload`,
  the client is sent to `/payments/checkout`, and the page renders the payload
  as a scannable QR code. `qr_payload` is stored on `payment_intents`
  (migration `20261129050003_payment_intent_qr`).
- **PayPal** orders are created with `intent: CAPTURE`. PayPal does **not**
  capture on its own, so the webhook must be subscribed to
  `CHECKOUT.ORDER.APPROVED`; that event drives `Check`, which captures the order
  and reads the settled amount back before the intent is marked paid.
- **WeChat Pay** needs the APIv3 key (exactly 32 bytes) **and** the current
  WeChat platform certificate/public key; a notification is rejected unless its
  RSA signature verifies, and its resource is decrypted with AES-256-GCM. The
  `Wechatpay-Serial` header is compared with the configured certificate's serial,
  so a rotated certificate is reported as a serial mismatch. Rotate
  `PLATFORM_CERT` when WeChat rotates its platform certificate.
- **Alipay** signs every request and verifies every notification with RSA2 using
  the app private key and Alipay's public key. After the signature the
  notification's `app_id` (and `seller_id`, when configured) must match, because
  Alipay's global public key verifies notifications for any Alipay app.
  `GATEWAY_URL` defaults to the production gateway; use the sandbox gateway while
  testing.
- **Adyen** live payments need the account's own endpoint prefix: set
  `TELESRV_PAYMENT_ADYEN_BASE_URL` to
  `https://<prefix>-checkout-live.adyenpayments.com/checkout/v71` (the default
  points at the shared test endpoint).
- **Square** signs `notificationURL + body`, so `SQUARE_WEBHOOK_URL` must exactly
  match the webhook URL registered in the Square developer dashboard.
- **Nano** is paid straight to the operator's own `ACCOUNT` (checksum-checked at
  startup); there is no gateway, key or seed on the server. `PRICE` is the price
  of one XNO in `CURRENCY` (USD by default), a fixed rate like the USD->RUB/EUR/CNY
  ones. Each intent is invoiced a distinct raw amount: the converted price,
  rounded up to 0.000001 XNO, plus a random tag below 0.00000000001 XNO. That raw
  amount is the intent's `provider_payment_id`, so the unique
  `(provider, provider_payment_id)` index binds one on-chain amount to one
  intent, and a block that already paid an intent only ever resolves to that
  paid row again. The checkout page renders `nano:<account>?amount=<raw>` as a
  QR code and as an "Open in wallet" link, so a payer on the phone that shows
  the checkout can pay that exact amount without scanning it. If the browser
  does not hand that link to a wallet, the account and the exact amount (XNO
  and raw) are shown below it as copyable text for the payer to enter into a
  wallet. Point the node's HTTP callback (or any notifier that posts the same
  JSON) at `/payments/webhook/nano`; the callback is only a trigger, and `Check`
  marks the intent paid only when `NODE_URL` shows a confirmed send of exactly
  that raw amount to `ACCOUNT` (receivable, or among the last `HISTORY` = 200
  history entries as a receive or the account's opening block; a receive that
  is not yet confirmed itself counts once the send it receives is confirmed,
  since a wallet that receives at once takes the send off the receivable list
  before its receive is confirmed). A send of any
  other amount (short or over) settles nothing and stays in the account for the
  operator to refund. `NODE_URL` is called
  only for callbacks that match a known intent, and redirects are not followed.
  **The node callback is required, not optional:** `Check` runs only from
  `/payments/webhook/nano`, and the reconciler settles only intents that are
  already paid, so a payment whose callback never arrives (callback not set,
  node down, request dropped) is not recognised on its own. Once more than
  `HISTORY` later transactions have reached the account, an already received
  payment also falls out of the window `Check` reads; raise `HISTORY` on a
  busy account. `Check` reads the receivable list in pages of 1000 blocks
  (`count`/`offset`, no `threshold`, since released nodes count `offset`
  before they apply `threshold`) and matches the amount itself. It reads at
  most 20 pages (up to 20,001 receivable blocks) within 8 seconds, so the walk
  ends well inside the 15 s webhook timeout. If the payment is not found and the
  list could not be read to its end (page cap, deadline, or a node that ignores
  `offset`), `Check` returns an error instead of "unpaid": the intent stays
  pending and the webhook answers `503`, so nothing is ever marked paid by guess.
  Receive (pocket) incoming dust and unrelated sends so the receivable list
  stays short. An invoice whose raw amount would not fit in one Nano block
  (at or above 2^128 raw, e.g. a very small `PRICE` with a large basket) is
  refused at checkout rather than stored.
- The webhook answers `429` when rate-limited (gateways retry), `503` when a
  gateway or the Nano node could not be read (retry), and `404` for an unknown
  provider, so a burst or a misconfigured endpoint is not mistaken for a bad
  signature.
- Overpay expects mTLS; terminate the client certificate at the operator's
  reverse proxy and point `TELESRV_PAYMENT_OVERPAY_BASE_URL` at it.

## Admin panel

The **Economy > Payment providers** tab (`/payments`, right `payments.manage`)
lists the configured providers and recent checkout intents and offers a
**Reconcile now** button. The browser talks to the panel server, which proxies
reads and the sweep to the internal Admin API (`GET /v1/payments/providers`,
`GET /v1/payments/intents`, `POST /v1/payments/reconcile`). No route exposes a
provider credential.
