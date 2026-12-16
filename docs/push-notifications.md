# Push notifications (FCM / APNs)

Status: **FCM, native APNs, web push, Bark and ntfy implemented, pending
upstream validation**; APNs requires operator-supplied Apple credentials and an
iOS client rebuilt against the operator's bundle id. Tracking issue:
[#98](https://github.com/iamxvbaba/gramsrv/issues/98). This document is the
scoped design the issue owner asked for before a PR, kept in sync with the
implementation.

Implementation map:

- Token store: `internal/domain/push_token.go`, `internal/store/push_token.go`,
  `internal/store/memory/push_token.go`,
  `internal/store/postgres/push_token.go`, migration
  `deploy/migrations/*_device_push_tokens.up.sql`.
- RPC: `internal/rpc/account.go` (`onAccountRegisterDevice` /
  `onAccountUnregisterDevice`), `internal/rpc/deps.go` (`Deps.PushTokens`).
- Cipher: `internal/push/cipher.go` (MTProto-v2 push encryption).
- FCM sender: `internal/push/fcm.go` (HTTP v1 + service-account OAuth2).
- APNs sender: `internal/push/apns.go` (HTTP/2 + `.p8` ES256 provider JWT).
- Web push sender: `internal/push/webpush.go` (RFC 8291/8188 aes128gcm +
  RFC 8292 VAPID).
- Bark sender: `internal/push/bark.go`; ntfy sender: `internal/push/ntfy.go`.
- Payload/service: `internal/push/service.go` (dispatches by token type).
- Offline trigger + mute/badge: `internal/rpc/offline_push.go`,
  `internal/rpc/offline_push_payload.go`, and the `WithOfflinePusher` hook in
  `internal/rpc/outbox_dispatcher.go`.
- Wiring/config: `cmd/telesrv/main.go`, `internal/config/config.go`.

## 1. Summary

Today `telesrv` accepts `account.registerDevice` and returns `true` without
storing anything, and it sends no pushes: a backgrounded client only receives
updates while it keeps an MTProto connection open. This plan adds optional,
**off-by-default** server-side push delivery:

- `account.registerDevice` / `account.unregisterDevice` actually persist device
  tokens and recognise `TOKEN_WAS_INVALIDATED`.
- An optional `TELESRV_PUSH_FCM_*` config block turns on an FCM HTTP v1 sender.
- The durable outbox dispatcher — which already knows whether any live session
  was reached — triggers a push when a user has **no live session**.
- The push payload is the encrypted `p` blob the official clients expect.

With the feature disabled (the default) behaviour is byte-for-byte what it is
now: the RPC still returns `true`, no table is read, no network call is made.

The one unavoidable constraint, stated up front: **the client must be rebuilt
against the operator's own Firebase project** (`google-services.json` on
Android, `GoogleService-Info.plist` + an APNs key on iOS). The server cannot
push to a client that is registered with Telegram's Firebase project.

## 2. Scope

In scope (this plan):

- Android FCM push, token storage, encrypted payload, offline trigger.
- `account.registerDevice` / `unregisterDevice` semantics.
- Config, docs, tests, and a fork-first validation rollout.

Out of scope for the original plan (now implemented separately where noted):

- APNs sender is implemented in `internal/push/apns.go` and enabled by the
  `TELESRV_PUSH_APNS_*` settings below; it still needs an Apple key and an iOS
  rebuild against the operator's bundle id.
- Web push is implemented; WebSocket push (`updateWebBrowserSettings` area) is
  not.
- iOS VoIP / `account.registerDevice` VoIP pushes are not.

## 3. What exists in the code today

| Piece | Location | Note |
|---|---|---|
| `account.registerDevice` returns `true` | `internal/rpc/account.go:37` | no-op |
| `account.unregisterDevice` returns `true` | `internal/rpc/account.go:40` | no-op |
| Durable outbox dispatcher | `internal/rpc/outbox_dispatcher.go` | pushes updates to **online** sessions |
| `pushOutboxUpdate` returns `sent` | `internal/rpc/outbox_dispatcher.go:527` | `sent == 0` ⇒ no live session |
| Session binder | `internal/rpc/deps.go:72` (`SessionBinder`) | online session lookup |
| `IsUserOnline(userID)` | `internal/rpc/deps.go:249` (`OnlineUserProvider`), impl `internal/mtprotoedge/session_manager.go:2103` | raw live-connection index; the canonical "is the device live?" gate |
| Welcome/ephemeral push precedent | `internal/rpc/welcome_delivery_dispatcher.go:98`, `internal/rpc/ephemeral_push.go:62` | "check online, then send" shape |
| Notify settings / mute | `internal/rpc/account_notify.go` | `mute_until` per peer |
| Config type | `internal/config/config.go` | `Enabled bool` + fields, env-parsed |
| Migration naming | `deploy/migrations/<timestamp>_name.{up,down}.sql` | latest `20261117010000_*` |
| `rpc.Deps` injection | `internal/rpc/deps.go` + `deps_validation_test.go` | every field validated |
| Behaviour table | `docs/telegram-differences.md:17` | the push row updates on merge |

### Why the outbox dispatcher, not "enqueue time"

The issue proposes sending "at outbox enqueue time". Enqueue happens inside the
message-write transaction, which has no session state and must stay fast and
side-effect free. The outbox dispatcher is a better hook: it is a separate
worker, it already calls `pushOutboxUpdate` and gets the number of sessions the
update reached, and marking a row delivered with `sent == 0` is exactly the
signal "the user was offline for this event". Triggering there keeps online
delivery untouched and adds no work to the send path.

## 4. Data model and storage

New durable table `device_push_tokens`, keyed by
`(user_id, token_type, token)`, so a re-registration is an upsert and a token
moved between accounts is reassigned. Columns: `user_id`, `token_type` (int,
TL `token_type`), `token` (text), `secret` (bytea, nullable — FCM/APNs VoIP),
`app_sandbox` (bool), `no_muted` (bool), `other_uids` (bigint[]), `created_at`,
`updated_at`, `last_error`/`invalidated_at` for `TOKEN_WAS_INVALIDATED`.

Domain type and store interface follow the passkey/bot-widgets pattern:

```go
// internal/domain/push_token.go
type PushToken struct {
    UserID     int64
    TokenType  int
    Token      string
    Secret     []byte
    AppSandbox bool
    NoMuted    bool
    OtherUIDs  []int64
    UpdatedAt  time.Time
}

// internal/store/push_token.go
type PushTokenStore interface {
    UpsertPushToken(ctx context.Context, token domain.PushToken) error
    DeletePushToken(ctx context.Context, userID int64, tokenType int, token string) (bool, error)
    ListPushTokensForUser(ctx context.Context, userID int64) ([]domain.PushToken, error)
    DeletePushTokenByValue(ctx context.Context, tokenType int, token string) (bool, error) // TOKEN_WAS_INVALIDATED / unregister-other-uid
    ListPushTokensForUsers(ctx context.Context, userIDs []int64) (map[int64][]domain.PushToken, error)
}
```

- **memory** backend in `internal/store/memory` (fast RPC tests).
- **postgres** backend in `internal/store/postgres/push_token.go` with a small
  `queries/push_tokens.sql` + sqlc regeneration.
- Migration `deploy/migrations/<timestamp>_device_push_tokens.up.sql` + `.down.sql`.
- Injected as `rpc.Deps.PushTokens`; `deps_validation_test.go` updated.

## 5. RPC behaviour

`internal/rpc/account.go`:

- `registerDevice`: reject an empty token with `TOKEN_EMPTY`; when
  `deps.PushTokens == nil` (feature off) return `true` exactly as today.
  Otherwise upsert keyed by `(token_type, token)`, reassigning the token to the
  caller so it is never pushed for a previous account.
- `unregisterDevice`: delete the `(user, token_type, token)` row; no-op when
  the store is absent. Idempotent.
- `other_uids` are not device rows; they are informational and only stored.

`token_type` handling is table-driven so an unknown type is stored but never
pushed, since layers differ. Invalidation is provider-driven: an FCM
`UNREGISTERED` rejection deletes the row rather than storing a separate
`TOKEN_WAS_INVALIDATED` state (a later `registerDevice` simply re-adds it).

## 6. Configuration

Off by default. `TELESRV_PUSH_ENABLED` is the master switch (gates token
storage); the FCM sender is configured by the `TELESRV_PUSH_FCM_*` settings and
runs only when both are set. Mirrors the `TELESRV_*` table style in
`docs/configuration.en.md` §9 and `.env.example`:

| Setting | Default | Meaning |
|---|---|---|
| `TELESRV_PUSH_ENABLED` | `false` | Master switch. Off: `registerDevice` stays a no-op and no token is stored. |
| `TELESRV_PUSH_ALWAYS` | `false` | Push every new message even when the recipient has a live session (an online client then gets both the in-app update and a push). |
| `TELESRV_PUSH_HIDE_TEXT` | `false` | Drop the message body (keep the sender/chat title) from the plaintext Bark/ntfy relays. |
| `TELESRV_PUSH_FCM_SERVICE_ACCOUNT_FILE` | `` | Path to the Firebase service-account JSON (file-backed secret, like the Telegram Login key files — never in `.env`). |
| `TELESRV_PUSH_FCM_PROJECT_ID` | `` | Firebase project id (falls back to the JSON's `project_id`). |
| `TELESRV_PUSH_FCM_TOKEN_URL` | `https://oauth2.googleapis.com/token` | Override for tests/proxies. |
| `TELESRV_PUSH_FCM_SCOPE` | `https://www.googleapis.com/auth/firebase.messaging` | OAuth2 scope. |
| `TELESRV_PUSH_DEBOUNCE` | `30s` | Per-user coalescing window. |
| `TELESRV_PUSH_SEND_TIMEOUT` | `5s` | Per-request HTTP timeout. |
| `TELESRV_PUSH_WEBPUSH_VAPID_PUBLIC_KEY` / `_PRIVATE_KEY` | `` | Web push VAPID keypair (base64url). |
| `TELESRV_PUSH_BARK_SERVER` | `` | Bark server base URL; empty disables Bark. |
| `TELESRV_PUSH_BARK_SOUND` / `_GROUP` | `` | Default Bark sound/group. |
| `TELESRV_PUSH_NTFY_SERVER` | `` | ntfy base URL; empty disables ntfy. |
| `TELESRV_PUSH_NTFY_TOKEN` | `` | Optional ntfy bearer token. |

Every new key is also in `.env.example`: `internal/config/drift.go` (and its
`TestEnvDrift`) warns on unknown/missing keys. Startup fails with a clear error
if `TELESRV_PUSH_FCM_SERVICE_ACCOUNT_FILE` is set but unreadable or malformed;
push enabled without the file stores tokens but sends nothing.

No new dependency: the OAuth2 service-account JWT (RS256) and the access-token
exchange are implemented with `crypto/rsa`, `encoding/json`, `net/http` and
base64url, following the pattern the wallet/login code already uses for
file-backed keys. (If reviewers prefer `golang.org/x/oauth2/google`, that is a
one-line swap — flagged as an open question.)

## 7. FCM and web push senders and payload

`internal/push`:

- `Sender` — delivers `{"p": <sealed>}` as FCM `data` to one device token.
- `Service.Send(ctx, domain.PushToken, Notification)` — seals one notification
  for one token and hands it to the sender. A token without a ≥128-byte secret
  is skipped (`errSecretTooShort`): the Android client reads only the `p` field,
  so an FCM push without a secret cannot be rendered.

**FCM HTTP v1**: `POST {base}/v1/projects/{project}/messages:send` with an
OAuth2 bearer token (`android.priority=high`), `data`-only so the client
decrypts and renders its own notification.

**Encrypted `p` payload** — matches the official client decryption (verified
against DrKLO Android `PushListenerController.processRemoteMessage` and the
`MessageKeyData` derivation):

```text
blob       = SHA1(secret)[len-8:] || msg_key(16) || AES-IGE(padded_plaintext)
msg_key    = SHA256(secret[96:128] || padded_plaintext)[8:24]
aes key/iv = MTProto-v2 MessageKeyData(secret, msg_key, incoming=true) (x=8)
padded     = int32LE(len(json)) || json || random padding to a 16-byte block
p          = base64url(blob)   (padded, URL-safe)
```

`internal/push/cipher_test.go` decrypts with an independent implementation of the
client algorithm, so the round-trip is the golden check.

- **Invalidation**: FCM `UNREGISTERED` / `NOT_FOUND` / a token-scoped
  `INVALID_ARGUMENT` deletes the row (`ErrTokenUnregistered`) so it is not
  retried forever.

### Web push (token_type 10)

Telegram Web K registers a `PushSubscription` JSON as the token and, when the
client holds no passcode key (the common case), renders a plain
`PushNotificationObject` — no MTProto `p`. `internal/push/webpush.go` therefore
encrypts the notification JSON with RFC 8291 (aes128gcm, RFC 8188) using the
subscription's `p256dh`/`auth`, and signs a VAPID (RFC 8292) ES256 JWT in the
`Authorization` header. The sender is validated against the **RFC 8291 section 5
test vector** in `webpush_test.go`.

Config: `TELESRV_PUSH_WEBPUSH_VAPID_PUBLIC_KEY` (must equal the web build's
`VITE_PUSH_SERVER_KEY`) and `..._VAPID_PRIVATE_KEY` (base64url), plus optional
`..._SUBJECT` and `..._TTL`. The private key is required server-side and cannot be
derived from the public one; a client built with a different public key will
reject the push. Web push is also encrypted end-to-end to the browser, so the
push service only sees ciphertext.

### Bark and ntfy (token_type 14/15)

For iOS **without** an operator Apple certificate, `telesrv` can relay through
two self-hosted HTTP push services, each shown by its own app (whose APNs
entitlement already exists):

- **Bark** (`internal/push/bark.go`, `TELESRV_PUSH_BARK_SERVER`): `POST
  {server}/push` with `{device_key,title,body,level,sound,group,url}`. The token
  is the Bark device key, optionally `{"key","sound","group","url"}`.
- **ntfy** (`internal/push/ntfy.go`, `TELESRV_PUSH_NTFY_SERVER`): `POST
  {server}/` with `{topic,title,message,priority,click,tags}` and an optional
  `Authorization: Bearer`. The token is the topic, optionally
  `{"topic","token","click"}`.

Both reuse the same `Title`/`Description` as web push; a `MESSAGE_MUTED` refresh
is delivered passive/low-priority so it never buzzes. Both token types are
telesrv extensions: the patched client registers the Bark key / ntfy topic under
the matching type. An empty server URL disables the provider.

The server address comes **only** from the operator config (a client token cannot
choose it) and the provider clients refuse redirects, so a registered token is not
an SSRF primitive. Bark and ntfy are **plaintext relays** (see §10): the title and
message body are not sealed, so set `TELESRV_PUSH_HIDE_TEXT=true` to send only the
sender/chat title with a generic body.

## 8. Offline trigger and coalescing

In `OutboxDispatcher` / `OfflinePushBridge`:

- Only `UpdateEventNewMessage` (covers private messages and channel/megagroup
  posts) is a push candidate; `read`, `typing`, `presence`, `edit` and `noop`
  are not. `UpdateEventChannelState` (membership changes) is a future addition.
- The payload builder skips outgoing, silent and self-chat (Saved Messages)
  messages, and skips notifications for the sender's own account.
- Trigger exactly when `pushOutboxUpdate` returns `sent == 0` and no error, or
  unconditionally when `TELESRV_PUSH_ALWAYS` is set. The bridge is invoked from
  the outbox worker and only enqueues; the FCM round-trip happens on a small
  worker pool so it never blocks the outbox.
- Coalesce per user with a `TELESRV_PUSH_DEBOUNCE` window (default `30s`) so a
  burst of outbox rows produces one push.
- **Mute / badge refresh**: the bridge reads the peer's `mute_until` (per-peer
  scope plus the users/chats/broadcasts category default) via the notify-settings
  store. A muted peer yields a `MESSAGE_MUTED` badge refresh instead of a visible
  notification, throttled by the same per-user window; a device whose token has
  `no_muted` is skipped for that refresh.
- A push failure never blocks, fails, or retries the update row (delivery
  correctness stays with the durable outbox + `getDifference`).

## 9. APNs and the iOS alternatives

Native APNs (token_type 1) is implemented in `internal/push/apns.go`: it signs
an ES256 provider JWT from the operator's `.p8` key (`TELESRV_PUSH_APNS_KEY_FILE`,
`_KEY_ID`, `_TEAM_ID`), posts over HTTP/2 to `api.push.apple.com` (or
`api.sandbox.push.apple.com` when the registered token has `app_sandbox=true`)
with `apns-topic` set to `TELESRV_PUSH_APNS_TOPIC`, and sends a
`mutable-content` payload carrying the same MTProto-v2 encrypted `p` blob plus
a generic localized `aps` alert key (never message text or chat names).
Silent/muted refreshes use `apns-push-type: background` and priority 5.
`registerDevice` validates APNs/VoIP tokens before storage, and the sender
rejects unsafe tokens and path-escapes the device path. Only `410` and
`BadDeviceToken`/`Unregistered` responses map to `ErrTokenUnregistered` so the
token row is removed; `DeviceTokenNotForTopic` is treated as a normal send
failure because it usually indicates a topic/bundle-id configuration mismatch.
A `403 ExpiredProviderToken`/`InvalidProviderToken` response invalidates the
cached JWT and retries once with a freshly signed provider token. It still
requires an Apple key and an iOS rebuild against the operator's bundle id.

iOS is also covered **without an Apple certificate** by the Bark and ntfy
senders (§7): the notification is shown by the Bark/ntfy app (which already
holds its own APNs entitlement), and its tap `url` can deep-link back into the
patched client. Choose whichever app the operator prefers; all three are
configured independently.

## 10. Security and privacy

- The service-account JSON is file-backed and never echoed or logged.
- **FCM, APNs and web push** carry no plaintext server-side: the notification JSON is
  sealed with the device `secret` (MTProto v2) or RFC 8291-encrypted, and only
  the client decrypts it.
- **Bark and ntfy are plaintext relays.** Their payload carries the notification
  title and body in clear text, and the body is the message text
  (`pushDescription`). The relay (and the APNs/ntfy infrastructure behind it)
  therefore sees the conversation. This is an explicit, opt-in trade-off; set
  `TELESRV_PUSH_HIDE_TEXT=true` to send only the sender/chat title with a generic
  body. There is no cross-user leak (`OtherUIDs` is informational and delivery is
  keyed by `user_id`).
- The relay `endpoint` is **operator-configured only** (`TELESRV_PUSH_BARK_SERVER`
  / `TELESRV_PUSH_NTFY_SERVER`); a client token cannot choose the target address,
  and the provider clients refuse redirects, so a registered token is not an SSRF
  primitive.
- A provider `401`/`403`/`404`/`410` (or a Bark "unknown device token") deletes the
  token instead of retrying it forever.
- Tokens are per-account credentials: `last_error`/status is logged, never the
  token value; the admin panel only ever shows counts.
- `docs/telegram-differences.md` push row is updated to describe the new
  opt-in behaviour (and that a default build still sends nothing).

## 11. Testing

- Store: memory + postgres (`*_integration_test.go`, skips without the DSN).
- RPC: `registerDevice`/`unregisterDevice` upsert/delete/off-path tests against
  the in-memory store; `deps_validation_test.go`.
- FCM sender: `httptest` server for the token endpoint and the send endpoint;
  token-refresh reuse; `UNREGISTERED` invalidation.
- Encryptor: golden vectors from the clients (the gate for merging §7).
- Outbox: a fake `Sender` proves "push only when `sent == 0`", debounce,
  mute/`no_muted`, and that a disabled sender adds no work.
- Config: parse/validate tests alongside `config_test.go`.

## 12. Rollout

The feature is validated **whole in a fork against a real production
environment** first. Only after it is confirmed there does it become **one PR to
`main`, squashed into maintainable logical commits** — not a series of feature
PRs. The development order below is therefore an internal implementation
staging, not a merge plan:

1. **Storage slice (no behaviour change).** Domain, store interfaces,
   migration, memory/postgres backends, `rpc.Deps` wiring, RPC handlers that
   persist when a store is present but still send nothing, tests. Default
   deployments see no change.
2. **Sender slice behind the flag.** `internal/push`, FCM sender, outbox
   trigger, cipher with golden vectors, config block, docs, `.env.example`,
   `docs/configuration.en.md` §9, `docs/telegram-differences.md`.
3. **Fork/production validation.** Run the built image with
   `TELESRV_PUSH_FCM_ENABLED=true` against a real deployment and a self-built
   client; confirm tokens persist, pushes arrive when offline, and online
   delivery is unchanged.
4. **Single squash to `main`.** Rebase the fork work into a small set of
   logical commits (storage / sender / config+docs) and open one PR.

## 13. Open questions

1. Does the maintainer want the sender **in-tree** (proposed) or as an optional
   sidecar/plugin consuming a webhook like `otpdelivery`? The store + RPC half
   is useful either way.
2. `golang.org/x/oauth2/google` vs. stdlib JWT — reviewer preference.
3. Exact payload field set per client/`token_type`; confirm against the pinned
   Android/iOS sources during the §7 spike.
4. Whether to gate the FCM sender behind an admin-panel toggle in addition to
   the env flag (out of scope unless asked).
