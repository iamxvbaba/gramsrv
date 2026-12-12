# Layer 237 implementation record

Status: **implemented** on branch `feat/tl-237` (cut from `origin/main` after the
Layer 236 and config-center merges). `td` is pinned to the released **v1.12.0**
(a plain module requirement, no local `replace`); `td` PR #10
(`feat(protocol): upgrade canonical schema to Layer 237`, merge commit
`db69ec55`) is tagged `v1.12.0`.

The schema comes from official Telegram Desktop
`dev@0828b3c121778001ff9402e18473d1d5f9d8d20d` (manifest blob
`ccd931442cfd1e79ec3b2130a189f33163f94dbd`), reviewed in the `td`
`_schema/layers/LAYER237_REVIEW.md`. `tg.Layer == 237`,
`tlprofile.Profile237`/`ProfileCanonical == 237`, exact profiles 225–237.

## 1. Ground truth

- `currentClientLayer` is `tg.Layer` (`internal/rpc/context.go`); `isSupportedLayer`
  accepts a layer only when `tlprofile.ResolveProfile` knows it
  (`internal/rpc/layer_inheritance.go`). Nothing outside tests hardcodes a layer
  number.
- Layer registration is explicit: `registerLayerNNN` per layer, called from
  `Router.init` (`internal/rpc/router.go`). `internal/rpc/layer237.go` is the
  Layer 237 entry point.
- Exact-profile tests keep every prior oracle; the canonical pair assertion moved
  from `layer236_test.go` to `layer237_test.go`, and `layer236_test.go` is now a
  supported-profile oracle. The profile sweeps
  (`for profile := Profile225; profile <= ProfileCanonical; profile++`) and
  `durable_layer_evidence_test.go` (`ProfileCanonical + 1`) extend automatically.

## 2. Schema delta (authoritative, from `td` LAYER237_REVIEW.md)

### Changed definitions

| Definition | Layer 236 | Layer 237 |
|---|---|---|
| `authorization` | `#ad01d61d` | `#ad01d61d` (same ID; adds optional `sim_bind_primary:flags.6?true`) |
| `feed.feedMessagesNotModified` | `#db1a3503` | `#c7a196e2` (adds required `settings:FeedSettings`) |
| `feed.feedMessages` | `#dcf754b9` | `#b5704d14` (adds required `settings:FeedSettings`) |
| `feed.getFeed` | `#7e76d7d3` | `#9be28f71` (adds optional `settings:flags.4?FeedSourcesSettings`) |

### Added definitions

Feed settings / hidden channels / translate: `updateForYouSettings#b61725ae`,
`feedSourcesSettings#13e71cbc`, `feedSettings#721251fe`, `inputFeedPost#86083459`,
`inputFeedPostText#ebbccfce`, `feed.hiddenChannel#b1e5b0c4`,
`feed.hiddenChannels#a5c48fa`, `feed.getSettings#c840bdc7`,
`feed.setSelectedTab#fc22dbd8`, `feed.setExpandedView#d09bf9b7`,
`feed.setForYouSettings#de270467`, `feed.translatePosts#e6d7795e`,
`feed.getHiddenChannels#ed7bf82b`, `feed.setChannelHidden#1e9646f1`.

Account SIM bind: `updateSimBindState#c5adbac5`, `inputSimInfo#aa73cfff`,
`inputSimBindDiagnosticSubscription#24ece61c`,
`inputSimBindDiagnosticEvent#ca57b6f6`, `account.simBindState#ea80490`,
`account.simBindChallenge#7a0a14f5`, `account.requestSimBind#8fc93f87`,
`account.confirmSimBind#6dbb3e3e`, `account.requestSimBindOutbound#e4c9dede`,
`account.confirmSimBindOutbound#f5e5a683`, `account.getSimBindState#4e8a6aad`,
`account.reportSimState#3e968b8`, `account.reportSimBindDiagnostics#12573e2`.

The reviewed policy gains 28 entries (two new updates × twelve historical
profiles, plus four required-field obligations), and no key becomes stale.

## 3. Workstream P — protocol plumbing

- Registry: `internal/rpc/layer237.go` → `registerFeedSettings` + `registerAccountSimBind`,
  called from `router.go`.
- Canonical move: `internal/rpc/layer237_test.go` (canonical pair + registration +
  behavior) and `layer236_test.go` demoted to a supported oracle.
- `docs/layer-237.md` (this file) and `AGENTS.md` updated to 237 / profiles 225–237.

## 4. Workstream F — feed settings, hidden channels, translate

- **Store** (`internal/store/feed.go`, `internal/store/memory/feed.go`,
  `internal/store/postgres/feed.go`, migration `20261203040005_feed_settings`):
  `FeedSettings` + `FeedHiddenChannel` with `Get/SetFeedSettings`,
  `ListFeedHiddenChannels`, `Set/DeleteFeedHiddenChannel`.
- **RPC** (`internal/rpc/feed_settings.go`): `getSettings`, `setSelectedTab`,
  `setExpandedView`, `setForYouSettings`, `getHiddenChannels`, `setChannelHidden`
  and `translatePosts`. `setForYouSettings` only mutates fields whose TL flag is
  set. `getHiddenChannels` resolves channel projections for the query filter and
  the chats vector and paginates with an opaque index offset.
- **`feed.getFeed`** (`internal/rpc/feed.go`): the result now carries the required
  `settings` (in both `feedMessages` and `feedMessagesNotModified`), the response
  hash covers the settings and the effective source set, the optional
  `FeedSourcesSettings.filter_ids` selects the source folders, and hidden channels
  are excluded. The News "Added" feed is served only while the Added tab is
  selected (`settings.OpenAdded`); otherwise the regular joined-channel feed is
  served, so adding a channel to News never collapses it.
- **`feed.translatePosts`** reuses the `TranslationService`: caller text goes
  through `Texts`, `(peer, msg_id)` posts through `Peer`/`IDs`; the batch is
  bounded by `domain.MaxTranslationTexts` (20) and the result is a
  `messages.translateResult`.
- No PTS: like the Layer 235 feed methods, these state changes allocate none.

## 5. Workstream S — account SIM bind

This deployment has no telephony backend, so the family is a complete **local
state machine** rather than a stub:

- **Domain** (`internal/domain/simbind.go`): `SIMBindState`, `SIMBindSentCode`,
  `SIMBindChallenge` and scoped errors.
- **Store** (`internal/store/simbind.go`, `internal/store/memory/simbind.go`,
  `internal/store/postgres/simbind.go`, migration `20261203040006_sim_bind`):
  per-account state + in-flight challenge.
- **App** (`internal/app/simbind/service.go`): `Request`/`Confirm` (code verified
  against the deployment's `DevAuthCode`), `RequestOutbound`/`ConfirmOutbound`
  (token challenge), `GetState`, `ReportState` (a reported SIM change weakens a
  primary binding) and `ReportDiagnostics` (bounded, not persisted).
- **RPC** (`internal/rpc/account_simbind.go`): the seven methods. When no service
  is wired the whole family fails closed with `SIM_BIND_UNAVAILABLE`; a bad code
  yields `PHONE_CODE_INVALID`, a bad/expired token `SIM_BIND_CHALLENGE_INVALID`.
- **`authorization.sim_bind_primary`** (same-ID optional flag) is a projection:
  the auth key that completed the bind is stored on `SIMBindState.PrimaryAuthKey`
  and `account.getAuthorizations` sets the flag on that session only (the schema
  drops it for 225–236).
- Wired in `cmd/telesrv/main.go` (`simbindapp.New(...)`, `Deps.SIMBind`).

## 6. News feed (client gating + server enforcement)

Telegram iOS gates the whole News surface on the app config `news_feed` key; a
missing key turns News off for every account. The mode is an `.env` setting:

- `TELESRV_NEWS_FEED=enabled` (default) — every account.
- `TELESRV_NEWS_FEED=premium` — active Premium subscribers only.
- `TELESRV_NEWS_FEED=disabled` — off for everyone.

An unrecognised value fails startup (`config.Load` rejects it); the serving paths
additionally resolve a non-empty unrecognised value to `disabled` (fail closed) so
a typo can never open the News surface. An unset `TELESRV_NEWS_FEED` is resolved
to the `enabled` default by `config.Load`, but the `domain.ResolveNewsFeedMode`
zero value (a programmatically-built config that never set the mode) is `disabled`,
so an access-policy key that was never set fails closed. The
value is parsed in
`internal/config` (`Config.NewsFeed`, `domain.NewsFeedMode`), published to clients
by `internal/app/help` (`WithNewsFeed` → the `news_feed` app-config key, with the
default app-config hash bumped 37 → 38 and a mode-dependent hash modifier), and
enforced at the RPC boundary by `internal/rpc/news.go`:
`gateFeedHandler` wraps every `feed.*` registration and the `for_news` join, so
`disabled` answers `ACCESS_DENIED` and `premium` answers
`PREMIUM_ACCOUNT_REQUIRED` for a free account.

### News "Added" feed

`channels.joinChannel` with `for_news` (previously `NOT_IMPLEMENTED`) now joins
the channel and records it in the caller's per-user News list
(`feed_news_channels`, `store.FeedStore.AddFeedNewsChannel`). `feed.getFeed`
serves the "Added" page from that list only while the viewer has selected the
Added tab (`feed.setSelectedTab(open_added)`); otherwise it serves the regular
joined-channel feed. `channel.in_news` (`channels.editChannelNews`) remains the
channel-wide "is a news source" flag.

## 7. Verification

- `gofmt`, `go vet ./...`, `go test ./... -count=1` (CI gate).
- Layer tests: canonical pair + registration + SIM-bind fail-closed/round-trip and
  feed settings/hidden/translate in `layer237_test.go`; every prior layer oracle
  retained.
- Store: memory tests always; postgres integration tests opt-in via
  `TELESRV_TEST_POSTGRES_DSN` (DB name must contain "test"). The new migrations
  sort after `20261203040004_config_restart_ack`.
- `internal/app/simbind/service_test.go` covers request/confirm, wrong code,
  unknown/expired challenge, outbound, report state and diagnostics bounds.

## 8. Module pin

`go.mod` pins `github.com/iamxvbaba/td v1.12.0` (Layer 237, tagged at merge
commit `db69ec55`), with no `replace`. The dev-time `replace` used while `td` PR
#10 was open has been removed and `go.sum` updated.

## 9. Layer 235-237 gap audit

Every method added in Layers 235/236/237 (17 + 4 + 14) is registered and served by
a real handler; the layer-scoped registration tests enumerate the exact method
sets. The audit cross-checked the `td` `LAYER235/236/237_REVIEW.md` deltas against
the repo for changed-constructor projections, new-Update emission and client
gating.

Gaps found and fixed:

| Gap | Layer | Fix |
|---|---|---|
| `news_feed` app-config key never published, so the whole News surface was hidden client-side | 235 | `TELESRV_NEWS_FEED` mode + `news_feed` key (`internal/app/help`), enforced on `feed.*`/`for_news` |
| `channels.joinChannel for_news` answered `NOT_IMPLEMENTED`, so the News "Added" list could not be populated | 235 | per-user News list + `feed.getFeed` "Added" assembly |
| `updateForYouSettings` never emitted | 237 | `feed.setForYouSettings` now pushes it to the account's other sessions |
| `feedItemInterestCategories` never produced, so For-You had no inline category prompt | 235 | `feed.getForYou` prepends the prompt while the viewer has no selected categories (not on query-filtered requests) |

Verified as intentional (not gaps):

- `messages.getVoipModels` and `feed.getSponsoredMessages` answer the bounded
  empty vector; this deployment ships no VOIP-model or sponsored-feed documents.
- The wallet staking family fails closed with `STAKING_UNAVAILABLE` until a pool
  contract is configured (`TELESRV_TON_STAKING_POOL`), and the offline simulator
  serves the whole flow; the app/TON backends are implemented.
- SIM-bind `inputSimInfo` and diagnostic-event payloads are accepted and bounded
  but not persisted: there is no telephony backend, and the diagnostics carry no
  server-side state.
- Changed-constructor fields are all projected/received: `dialog.spam` /
  `peerSettings.spam` (`store.PeerSpam`), `starGift.new` (`StarGift.IsNew`),
  `userFull.bot_profile_widget` (`profileWidgetForViewer`),
  `inputMessageReadMetric` recommendation fields, `authorization.sim_bind_primary`,
  and the `feed` settings fields.

Out of reach: the published Telegram API docs (core.telegram.org) lag at Layer
225, so the newest method/constructor pages and the `news_feed` config key are
not documented there; the client-source keys could not be enumerated beyond
`news_feed`, which is now served. The protocol surface was instead verified
against the `td` layer `.tl` files and `LAYER235/236/237_REVIEW.md`.

### PR review follow-ups (changes requested)

- Postgres `SetFeedSettings` and `SetSIMBindChallenge` normalize a nil slice to an
  empty array so the `NOT NULL text[]` columns never receive SQL NULL (the
  incoming `requestSimBind` flow leaves `Numbers` unset; a new user's settings
  leave `for_you_do_not_translate_langs` unset). Covered by
  `tl237_stores_integration_test.go`.
- `feed.getFeed` serves the News "Added" feed only while the Added tab is
  selected (`settings.OpenAdded`), so adding a channel to News no longer collapses
  the regular feed (`TestLayer237FeedNotCollapsedByNewsChannels`).
- The response hash now folds in the effective source filter set, and the read
  watermark's `filter_id` key is documented (multi-source requests read the
  legacy filter_id watermark).
- `authorization.sim_bind_primary` now marks the session that completed the bind
  (`SIMBindState.PrimaryAuthKey`), not whichever session queries.
- The `FeedSourcesSettings.filter_ids` vector is capped at
  `domain.MaxFeedSourceFolders` (8), so one `getFeed` cannot force one dialog
  query per requested folder.
- The SIM-bind challenge hash, code and outbound token are compared with
  `subtle.ConstantTimeCompare`.
- The For-You interest-category prompt reserves a slot before the page fetch, so
  the response never exceeds `domain.MaxForYouItems`.
- An Added tab whose News channels are all unresolvable serves an empty Added page
  (the same cheap existence check decides the content and the read-watermark key,
  so the two cannot disagree).

### Third review follow-ups

- SIM-bind `Confirm`/`ConfirmOutbound` now count failed attempts
  (`domain.MaxSIMBindAttempts`) and invalidate the challenge at the threshold, and
  consume it atomically (`IncrementSIMBindChallengeAttempts` /
  `ConsumeSIMBindChallenge`) so a replay or concurrent confirm cannot both win.
- `ReportState` weakens a bound state with an atomic `MarkSIMBindWeak`
  (`weak = weak OR bound`) and never writes the whole state, so it cannot clobber a
  concurrent bind.
- `for_news` resolves the target channel id from the input (`inputChannelRef`,
  without a member-scoped access check) before joining; the join itself validates
  the access hash, and the News write is the last step.
- `feedHiddenChannelIDs` propagates a store error instead of silently un-hiding
  channels, the hidden set is bounded by `domain.MaxFeedChannels`, and
  `ListFeedHiddenChannels` takes a limit.
- The configured `news_feed` mode is merged into the served app config
  (`ensureNewsFeed`); a stale seed row is still discarded by the constant
  `defaultAppConfigHash` check, and operator configs are otherwise preserved.
- The feed settings handlers return `INPUT_REQUEST_INVALID` on a nil request.

### Fourth review follow-ups

- SIM-bind challenge issuance and confirmation are rate-limited per caller
  (`simbind:request:` 5/h, `simbind:confirm:` 20/h), so re-requesting can no longer
  reset the per-challenge attempt cap into unlimited guessing blocks.
- The News list is bounded like the hidden set: `addFeedNewsChannelBounded` caps at
  `domain.MaxFeedChannels` and `ListFeedNewsChannels` takes a limit.
- Leaving a channel (`onChannelsLeaveChannel`) and deleting one
  (`onChannelsDeleteChannel`, plus its linked monoforum via
  `RemoveFeedNewsChannelForChannel`) drop the channel from the News list.
- `bind` updates only the bind fields (`MarkSIMBindBound`), so it preserves a
  concurrent `MarkSIMBindWeak`.
- `feedNewsCandidateChannels` propagates a store error instead of silently falling
  back to the regular feed.
- The feed settings setters update only the affected columns
  (`SetFeedOpenAdded`/`SetFeedExpandedView`/`SetFeedForYouSettings`), removing the
  read-modify-write.
- `feed.getSponsoredMessages` is now behind the News feed gate.

### Fifth review follow-ups

- `ConsumeSIMBindChallenge` is identity-matched (`SIMBindMatchPhoneCodeHash` /
  `SIMBindMatchToken`), so confirming a stale hash/token cannot consume a
  challenge that was reissued in the meantime.
- `MarkSIMBindBound` only (re)assigns `primary_auth_key` when `primary` is true.
  Both confirm flows pass `ProjectPrimary` as that flag, so without the opt-in a
  bind never records a primary session; with it, the most recent bind's session
  becomes primary.
- `feed_news_channels` gains a `channel_id` index for the channel-deletion delete.
- An already-member `for_news` join now surfaces a News-write failure
  (`LIMIT_INVALID`/`INTERNAL`) instead of reporting a false success.

### Sixth review follow-ups

- `account.getSimBindState` correctly returns `Updates` (the authoritative
  `td` v1.12.0 TL is `account.getSimBindState#4e8a6aad = Updates;`); the review's
  finding that it should return `account.simBindState` is not applicable — that
  constructor is only carried inside `updateSimBindState`.
- `feedNewsCandidateChannels` skips a forbidden (kicked/banned) view, and
  `onChannelsEditBanned` removes a kicked/banned member's News entry.
- `getHiddenChannels` returns `INTERNAL` when the channel store fails instead of
  answering a false empty page.
- The `news_feed` mode is merged into any served app config (`ensureNewsFeed`),
  including an operator row (only that key is touched); the operator-config
  contract and the login e2e (whose seed now carries `news_feed`) still hold.

### Seventh review follow-ups

- The SIM-bind failure/expiry paths are identity-matched too:
  `IncrementSIMBindChallengeAttempts` and `DeleteSIMBindChallenge` take a
  match field/value, and a stale/foreign hash/token no longer burns attempts or
  deletes a reissued challenge.
- The SIM-bind family is wired only when `TELESRV_SIM_BIND_ENABLE` is set (and
  `TELESRV_PHONE_CODE_DELIVERY_PROVIDER` is `development`); otherwise
  `Deps.SIMBind` is nil and the family fails closed with `SIM_BIND_UNAVAILABLE`
  instead of returning an undelivered code. `authorization.sim_bind_primary` is
  projected only with the additional `TELESRV_SIM_BIND_PROJECT_PRIMARY` opt-in.
- A fresh `for_news` join resolves the id from the input without a member-scoped
  check and surfaces the join error before writing the News entry.
- The News-list bound is documented as best-effort under concurrency;
  `feedNewsCandidateChannels` serves at most `MaxFeedChannels`.
- `feed.translatePosts` batches caller text into one provider call and message
  refs into one call per peer, mapping results back in input order.

### Eighth review follow-ups

- `feedCollectPosts` distributes the `MaxFeedChannels` bound per source folder, so
  a multi-folder `FeedSourcesSettings` no longer silently drops later folders.
- `Confirm`/`ConfirmOutbound` persist the bind state before consuming the
  single-use challenge, so a failed state write leaves the verified challenge
  usable for a retry (binding is idempotent).
- Channel deletion clears the channel from every viewer's hidden set too
  (`RemoveFeedHiddenChannelForChannel`), next to the News cleanup.

### Ninth review follow-ups

- The deployment verification code is no longer stored in `sim_bind_challenge`
  (the `code` column is dropped); `Confirm` compares the submitted code against
  the service's configured code. The row is per-user (PK `user_id`) and now holds
  no secret, so an unconsumed row cannot leak the code.
- A `for_news` join resolves the channel id and enforces the News-list bound
  (`ensureFeedNewsCapacity`) *before* joining, so a full list is rejected up front
  and an unresolved channel id is not a silent success.
- A failed attempt-count write is surfaced as an internal error instead of being
  swallowed (the expiry-path cleanup stays best-effort, as expiry itself is
  authoritative).
- `feed.getForYou(limit:1)` skips the per-channel history reads when the prompt
  alone fills the page.
- `feed.getFeed` applies the request's `FeedSourcesSettings.exclude_archive`.

### Tenth review follow-ups

- `Confirm`/`ConfirmOutbound` consume the identity-matched challenge *first* and
  return `SIMBindChallengeInvalid` when the consume finds nothing, so only one
  concurrent confirm (and only a confirm of the current challenge) binds; if the
  subsequent bind write fails, the consumed challenge is restored so the client
  can retry.
- The per-user challenge is partitioned by kind (`(user_id, kind)`), so an
  incoming-code request and an outbound-token request no longer invalidate each
  other.
- `feed.translatePosts` bounds each text's byte length and rejects invalid UTF-8
  (the translation service also bounds the total input).

### Eleventh review follow-ups

- `ensureNewsFeed` treats a stored config body of JSON `null` as an empty object,
  so it cannot panic on a nil map.
- The bind-failure restore uses `RestoreSIMBindChallenge` (`ON CONFLICT DO
  NOTHING`), so it cannot overwrite a concurrently reissued challenge.
- `feed.translatePosts` bounds `to_lang` by byte length (the translation service
  additionally restricts it to the ISO 639-1 set).

### Twelfth review follow-ups

- The read watermark is tab-aware: `feed.getFeed`/`feed.readFeed` key it by
  `(filter_id, open_added)` (the Added tab uses a distinct internal key), so the
  News "Added" tab and the regular feed keep independent read markers.
- `persistBind` writes the bind state without reading it back; a failed state read
  after a successful write no longer looks like a failed bind, so the consumed
  challenge is not resurrected on a successful bind.
- A fresh `for_news` join now surfaces a News-write failure (the join is
  idempotent, so a retry retries the News write) instead of logging and returning a
  false success.

### Thirteenth review follow-ups

- `feed.getFeed` drops hidden channels *before* their history is read (the hidden
  set is threaded into `feedCollectPosts`/`feedCollectChannelPosts`), so hiding up
  to `MaxFeedChannels` channels no longer costs one `GetHistory` per hidden channel
  and hidden channels no longer leak into the returned `chats`.
- `feed.readFeed` validates `filter_id < 0` (matching `getFeed`) and surfaces a
  settings-load failure instead of silently writing the regular-feed watermark the
  Added tab never reads.
- The SIM-bind state returned right after a committed bind is built from the known
  bind values when the post-commit read fails, so a committed bind is not reported
  as `INTERNAL` (the challenge is already consumed and not restored on that path).
- `feed.getFeed` accepts a source selection that canonicalizes to nothing
  (all-negative ids, or archive removed from an archive-only set) by falling back
  to the legacy `filter_id` source instead of serving an empty feed.
- The effective `FeedSourcesSettings` selection is persisted (targeted
  `SetFeedSources` update, only when it changed) and echoed in the response, so
  `feed.getSettings` reports the viewer's source folders instead of always the
  defaults.

### Fourteenth review follow-ups

- `feed_hidden_channels` gains a `(peer_type, peer_id)` index for the
  channel-deletion cleanup (the primary key's leading `user_id` makes it unusable
  as a prefix).
- `channels.joinChannel(for_news)` resolves the target id without the
  member-scoped `ResolveChannel` access check, so a private channel the caller has
  not joined yet is joinable (the join validates the access hash itself).
- `exclude_archive` is applied to the effective source set, including the legacy
  `filter_id` fallback, so the echoed/persisted settings match the content
  actually collected.
- `feed.setForYouSettings` bounds `translate_to_lang` and the
  `do_not_translate_langs` entries with `MaxTranslationLanguageBytes`, matching
  `feed.translatePosts`.

### Fifteenth review follow-ups

- An `exclude_archive` filter that empties the source set (only the archive was
  selected) falls back to the legacy `filter_id` and reports the exclusion as not
  applied, instead of serving an empty feed.
- `feed.getFeed` echoes the effective source selection in the returned settings
  even when the request has no `FeedSourcesSettings` (the legacy `filter_id`, no
  archive exclusion), so the settings always describe the sources that produced
  the page rather than an unrelated persisted selection. *(The fifty-second review
  refined this: the echo is the *logical selection* — archive folder retained —
  with `exclude_archive` as the separate flag; only the fallback branches echo the
  served legacy source.)*

### Sixteenth review follow-ups

- A `FeedSourcesSettings` without `filter_ids` (empty or `exclude_archive`-only)
  keeps the viewer's stored source folders and does not reset them; only an
  explicit `filter_ids` is authoritative and persisted.
- The read watermark is keyed by the tab *actually served*: both `getFeed` and
  `readFeed` derive it from `feedServedAdded`, which is false when the viewer has
  no News channels, so an Added selection with none uses the regular-feed marker.
- The SIM-bind post-commit read fallback merges the last known state, preserving
  `weak`/`required`/`restricted`/`until_date` instead of dropping them.
- A deleted linked monoforum's News/hidden cleanup failures are logged (not
  discarded), matching the parent-channel cleanup.
- A `GetFeedInterestCategories` store failure in `getForYou` is logged rather than
  silently suppressing the interest-category prompt.

### Seventeenth review follow-ups

- The SIM-bind family is off by default: it is wired only when an operator sets
  `TELESRV_SIM_BIND_ENABLE` (and the provider is `development`). A successful
  bind projects `authorization.sim_bind_primary` only with the separate
  `TELESRV_SIM_BIND_PROJECT_PRIMARY` opt-in, since the fixed development code is
  not a real verification channel.
- `channels.joinChannel(for_news)` resolves the already-member projection before
  the News write, so a projection failure cannot report an error after the News
  list changed (the News write is the last step).
- The Added tab is gated on the session's advertised layer
  (`LayerFrom(ctx) >= 237`): a pre-237 session on an account whose other session
  selected Added is served the regular feed and the regular read marker.
- `feed.translatePosts` (and the other translation peer handlers) map an
  unresolvable peer to `PEER_ID_INVALID` but an internal resolution failure to
  `INTERNAL`, logged, instead of mislabelling a transient store error as a
  malformed peer.

### Eighteenth review follow-ups

- `TELESRV_NEWS_FEED` gained a registry parity accessor (and the SIM-bind entries
  were split onto their own source lines), so CFG-005 covers the key.
- A `FeedSourcesSettings` that sets `filter_ids` but omits the `exclude_archive`
  flag keeps the stored archive-exclusion preference instead of clearing it.
- `feed.getForYou` fails the request with `INTERNAL` when the interest-categories
  store read fails, rather than silently dropping the prompt.

### Nineteenth review follow-ups

- An `exclude_archive`-only `FeedSourcesSettings` (flag set, no `filter_ids`) is
  now applied and persisted while keeping the stored folders; previously the
  explicit flag was discarded in that branch.

### Twentieth review follow-ups

- `ConfirmOutbound` now passes `Config.ProjectPrimary` (and the same merge flag),
  so a successful outbound bind records the binding session for
  `authorization.sim_bind_primary` when the option is set, instead of silently
  discarding the auth key.
- The test-only `TELESRV_TEST_POSTGRES_DSN` / `TELESRV_RUN_COMPOSE_INTEGRATION`
  keys are exempt from the CFG-003 unregistered-key check, so
  `go test ./internal/config` is hermetic even when the harness exports them.
- `simBindPrimaryAuthKey` logs a store read failure instead of silently dropping
  the projection.
- An explicit empty/all-invalid `filter_ids` no longer overwrites the viewer's
  saved source folders: the legacy fallback is served and the stored selection is
  left untouched.

### Twenty-first review follow-ups

- `feed.getFeed`'s `SetFeedSources` persistence is best-effort again: a transient
  write failure is logged and the page is still returned, so a read RPC cannot be
  blanked by a bookkeeping write.
- `feed.getForYou` serves the page without the interest-categories prompt when the
  category read fails, rather than failing the whole feed.
- The Docker build image is `golang:1.26.12-alpine`, matching the `go` directive
  so no toolchain download is needed (and `GOTOOLCHAIN=local` images build).
- `checkedTranslationPeer` wraps an internal user-store failure as `INTERNAL` so an
  unwrapped caller cannot leak a raw store error; `CHANNEL_PRIVATE` stays folded
  into `PEER_ID_INVALID`, matching `translationRPCErr`'s existing mapping.

### Twenty-second review follow-ups

- `TELESRV_NEWS_FEED` is parsed strictly: an unset value defaults to `enabled`
  through `config.Load`, but an unrecognised value fails `config.Load` instead of
  fail-opening the News surface (`TestNewsFeedModeStrictParse`). *(The
  `domain.ResolveNewsFeedMode` zero value was later made `disabled` — see the
  fifty-third follow-ups.)*
- The premium News gate surfaces a users-store failure as `INTERNAL` (logged)
  rather than `PREMIUM_ACCOUNT_REQUIRED`, via the new error-returning
  `userHasPremium`.
- `sim_bind_primary` is no longer projected once the binding is `weak` (a reported
  SIM change means the recorded session no longer holds a trusted primary bind);
  a fresh verified bind clears `weak` and restores the projection.

### Twenty-third review follow-ups

- `TELESRV_NEWS_FEED` documentation now matches the code: an unrecognised value
  fails startup (`config.Load`), and the serving paths (`Router.newsFeedMode`,
  `app/help` `WithNewsFeed`/`newsFeedAppConfigFragment`/`ensureNewsFeed`) resolve a
  non-empty unrecognised value to `disabled` via `domain.ResolveNewsFeedMode`, so a
  typo can never open the News surface from any entry point.

### Twenty-fourth review follow-ups

- `feed.getFeed` persists the source selection *before* the `exclude_archive`
  strip, so the archive folder is never lost from storage; the strip only affects
  the in-memory set used for collection/echo, and a later toggle can restore it.
- `feedServedAdded` is now a cheap News-row existence check
  (`ListFeedNewsChannels` with limit 1) instead of resolving the channel
  projections, and both `getFeed` and `readFeed` derive the read-watermark key
  from it, so a read-receipt call no longer pays a channel-projection fetch.

### Twenty-fifth review follow-ups

- `feed.getFeed` uses the same cheap tab check (`feedServedAdded`) for the content
  decision and the read-watermark key, so they can no longer disagree; rows that
  exist but resolve to no readable channel now serve an empty Added page (rather
  than the regular feed under the Added key).
- `feed.setChannelHidden` validates the channel with the caller's access
  (`channelView`: `GetChannel` + access-hash check, rejecting deleted/forbidden
  views) before storing a hidden entry.
- `feed.getHiddenChannels` skips deleted/forbidden channel views when building the
  response, so a guessed or stale id cannot surface channel metadata.

### Twenty-sixth review follow-ups

- The empty/all-invalid `filter_ids` fallback branch now honors a present
  `exclude_archive` flag (it previously fell back to the stored value).
- `feed.getHiddenChannels` filters the entry list to channels that resolve to a
  readable channel *before* computing `count`/pagination/`items`, so the count and
  chats vector stay consistent.
- The Postgres integration test now covers the targeted setters
  (`SetFeedOpenAdded`, `SetFeedExpandedView`, `SetFeedForYouSettings` with nil
  args, `SetFeedSources` with nil/empty `filter_ids`).

### Twenty-seventh review follow-ups

- The archive-only `exclude_archive` fallback now persists the effective
  (fallback) selection, so `feed.getSettings` and the served page cannot disagree
  and a later `getFeed` cannot serve the archive the caller excluded.
- `simBindPrimaryAuthKey`'s comment now states the actual fail-closed behavior:
  a store failure drops the flag for that response (logged), rather than claiming
  it is preserved.
- Corrected the `docs/layer-237.md` Added-tab note: an Added tab whose News
  channels are all unresolvable serves an empty Added page, not the regular feed.

### Twenty-eighth review follow-ups

- `feed.getForYou` now loads the hidden-from-feed set and `feedForYouPosts` skips
  hidden channels before reading their history and before they enter the chats
  vector, so `setChannelHidden` is honored on For-You too.
- For-You caps the returned item list to the requested limit after prepending the
  interest prompt, so the prompt can never push the page over the limit.
- Leaving a channel (and being kicked/banned) now also removes the hidden-from-feed
  row, so an unreadable hidden entry cannot linger and count against
  `MaxFeedChannels`. *(Reversed by the fifty-first review: the preference is kept;
  read paths skip unreadable hidden channels and the row is pruned on channel
  deletion.)*

### Twenty-ninth review follow-ups

- An explicit `exclude_archive` is now persisted even when `filter_ids`
  canonicalizes to empty: the folder list written is the stored one (or the legacy
  fallback), so the exclusion sticks without overwriting the saved folders.

### Thirtieth review follow-ups

- `feed.getFeed` decides the served tab before parsing the source selection, and
  persists the selection only after every fallible read has succeeded. A getFeed
  that fails later no longer mutates stored settings, and serving the Added tab no
  longer rewrites (or echoes) the regular-feed source selection.
- `simbind.New` returns nil when no Store is configured, so a miswired deployment
  fails closed with `SIM_BIND_UNAVAILABLE` instead of panicking on the first call.

### Thirty-first review follow-ups

- A verified `confirmSimBind`/`confirmSimBindOutbound` now clears `weak`
  (`MarkSIMBindBound` sets `weak=false` in both stores), so a fresh bind restores
  the `authorization.sim_bind_primary` projection instead of latching weak forever;
  `mergeBoundState` matches, and `TestRebindClearsWeak` / the rebind assertion in
  `TestLayer237SimBindPrimaryAuthKeyRecorded` cover it.

### Thirty-second review follow-ups

- `exclude_archive` is authoritative whenever a `FeedSourcesSettings` object is
  present: the flag's absence means false, so a client can turn the exclusion off
  (it no longer latches on). Only an absent settings object leaves it untouched.
- A `feed.getFeed` without `FeedSourcesSettings` serves the viewer's stored
  source selection, falling back to the legacy `filter_id` only when none is
  stored. (The response echo changed later, in the forty-sixth follow-ups, to the
  effective archive-stripped selection that produced the page rather than the
  stored one.)

### Thirty-third review follow-ups

- `SetFeedForYouSettings` and `MarkSIMBindBound` cast their parameters explicitly
  (`$2::text`/`$3::text[]`, `$2::boolean`/`$3::text`) so PostgreSQL can resolve the
  `COALESCE`/NullTest types instead of failing parse analysis (42P18) — these
  paths are only covered by the DSN-gated integration test.
- `simBindPrimaryAuthKey` now checks the `ProjectPrimary` opt-in (new
  `SIMBindService.ProjectPrimary`), so turning `TELESRV_SIM_BIND_PROJECT_PRIMARY`
  off stops the `authorization.sim_bind_primary` projection immediately instead of
  continuing to project a stored bind.

### Thirty-fourth review follow-ups

- `simbind.New` also returns nil when the verification code is empty, so a
  deployment misconfigured with an empty `TELESRV_DEV_AUTH_CODE` fails closed with
  `SIM_BIND_UNAVAILABLE` instead of serving a code flow that can never succeed.
- `feedResponseHash` now hashes the For-You translation settings
  (`ForYouTranslateToLang`, `ForYouDoNotTranslateLangs`) that the returned
  `settings` carry, so a change from another session invalidates a cached page.

### Thirty-fifth review follow-ups

- `feed.getFeed` hashes the effective source set only when the regular feed is
  served, so changing the regular source selection does not invalidate a cached
  Added-tab page.
- `feed.getHiddenChannels` projects only the requested page's channels when there
  is no title query (the full set is resolved only for the title-search path).
  *(Corrected by the fifty-seventh review: the code resolves the whole hidden set
  for count/pagination and then compacts to the page; it does not slice before
  projecting.)*
- The hidden-from-feed and News-list caps are enforced in the store (a
  single-statement guard in Postgres, the store lock in memory) and the store
  returns `ErrFeedCapExceeded` when it refuses, surfaced as `LIMIT_INVALID` (the
  guard is best-effort under concurrency). *(The Postgres guard was made atomic per
  user in the sixty-fifth follow-ups.)*

### Thirty-sixth review follow-ups

- `feed.getHiddenChannels` derives `count`/`next_offset`/items from the readable
  set (one batched channel resolution), so stale unreadable rows no longer inflate
  the count or paginate past real entries.
- `SetFeedHiddenChannel`/`AddFeedNewsChannel` return `store.ErrFeedCapExceeded`
  when the cap guard rejects (Postgres checks `RowsAffected`, memory the lock), and
  `feed.setChannelHidden`/`for_news` surface it as `LIMIT_INVALID` instead of a
  false success; the interface doc for `MarkSIMBindBound` now states it clears
  `weak`.

### Thirty-seventh review follow-ups

- `feed.getFeed` skips parsing/validating `FeedSourcesSettings` while the Added tab
  is served, so an oversized `filter_ids` no longer errors on a field the server
  ignores there.
- The first regular `getFeed` adopts the legacy `filter_id` as the stored selection
  (persisted once), so `feed.getFeed`'s echoed settings and `feed.getSettings`
  agree for viewers with no stored settings.
- `feed.setForYouSettings` validates UTF-8 on `translate_to_lang`, matching the
  `do_not_translate_langs` list, so invalid bytes are rejected with `LIMIT_INVALID`
  instead of reaching the store.

### Thirty-eighth review follow-ups

- When `FeedSourcesSettings` is absent, a pre-237 session (below
  `feedAddedMinLayer`) has its legacy `filter_id` honoured and adopted as the
  stored selection, so folder switching keeps working; a 237+ session without
  settings keeps its stored multi-folder selection.
- `ensureNewsFeed` rebuilds a non-object app-config body (empty/`[]`/malformed) as
  a minimal object carrying `news_feed`, so the published mode is never absent and
  cannot diverge from the server-side gate.

### Thirty-ninth review follow-ups

- `account.reportSimState` and `account.reportSimBindDiagnostics` now apply the
  SIM-bind rate limit (`simbind:report:`), so an authenticated session cannot drive
  unbounded state writes/reads with them.
- `feed.translatePosts` validates `to_lang` as UTF-8, matching
  `feed.setForYouSettings`.

### Fortieth review follow-ups

- `auth.acceptLoginToken` now passes `simBindPrimaryAuthKey` to the returned
  authorization, so its `sim_bind_primary` projection matches
  `account.getAuthorizations` for the same session.
- `messages.reportFeedEvents` is no longer wrapped by the News-feed gate (it is a
  Layer 235 `messages.*` telemetry call, not a `feed.*` method), so the gate stays
  scoped to `feed.*` and `channels.joinChannel for_news`.

### Forty-first review follow-ups

- `feed.getForYou` caps the item list first and then narrows `chats`/`users` to the
  channels/senders the retained items reference, so the response no longer carries
  metadata for truncated content.
- `TestFeedGetForYouBounded` asserts the per-request item cap (`<= 2`) again.

### Forty-second review follow-ups

- `checkedTranslationPeer` also maps a plain `domain.ErrChannelPrivate`/
  `domain.ErrChannelInvalid` to `PEER_ID_INVALID` (defensive; the resolver already
  returns the `CHANNEL_PRIVATE`/`CHANNEL_INVALID` tgerr codes), so a forbidden
  channel answers `PEER_ID_INVALID` from `feed.translatePosts` too.
- `feedForYouPosts` falls back to the viewer's own channels after the hidden
  filter, so hiding every recommended channel no longer serves an empty For-You.
- The For-You recommendation id is derived from the retained item channels rather
  than every fetched channel.

### Forty-third review follow-ups

- A pre-237 `getFeed` serves its legacy `filter_id` but no longer persists it when a
  stored multi-folder selection exists (it is adopted only when nothing is stored),
  so an old session refreshing the feed cannot overwrite a 237 session's selection.
- `config.Load` rejects `TELESRV_SIM_BIND_ENABLE=true` unless
  `TELESRV_PHONE_CODE_DELIVERY_PROVIDER=development`, instead of silently degrading
  to `SIM_BIND_UNAVAILABLE`.
- `feedResponseHash` folds in the chats-determining channel ids (the candidate
  channels after the hidden filter, or the Added channels), so hiding/unhiding a
  channel with no page posts invalidates a cached page.

### Forty-fourth review follow-ups

- `account.reportSimState` weakens a bound state only on an explicit `sim_changed`;
  the optional `sim_present` flag is informational (`sim_present:flags.0?true`
  cannot express "absent" distinctly from "unreported"), so omitting it never
  weakens a healthy primary bind.
- Unknown SIM-bind store failures are logged (`account_simbind` `simBindRPCError`)
  before returning INTERNAL, so a backend failure is distinguishable from a client
  error.

### Forty-fifth review follow-ups

- Removed the unreachable `sim_present`-absent weaken branch from
  `simbind.ReportState` (the `sim_present` value and its "reported" bit were the
  same expression); the service/handler now take only `simChanged`.
- `feed.getFeed` rejects an `add_offset` above `MaxFeedLimit`, preventing the
  `limit + add_offset + 1` capacity computation from overflowing.

### Forty-sixth review follow-ups

- A fresh `for_news` join treats a News-write failure as best-effort (logged and
  the join result returned) since the membership is already committed; the
  already-member path still surfaces the News-write error.
- `simbind` restore/cleanup failures (`RestoreSIMBindChallenge`,
  `DeleteSIMBindChallenge`) are logged at Warn via a service logger (wired from
  `main`), so a lost challenge is observable.
- `feed.getFeed` echoes the *effective* source selection (the one that produced the
  page) in the required `settings`, leaving the stored selection untouched;
  previously the all-negative and pre-237 fallbacks echoed a stored selection the
  page was not built from.

### Forty-seventh review follow-ups

- A fresh `for_news` join no longer returns success when the News write fails:
  the idempotent add is retried once, then the error is surfaced, so the client
  re-issues `joinChannel`, lands in the already-member path and retries the News
  write instead of silently leaving the channel out of the "Added" feed.

### Forty-eighth review follow-ups

- `for_news` now keys the News "Added" entry on the channel the join actually
  committed (`onChannelsJoinChannelResolved` returns the store's
  `CreateChannelResult`) rather than the client-supplied wire id, and the
  overstated "the join validates the access hash" comment was corrected: the join
  resolves the channel by id (a bogus id fails with `CHANNEL_INVALID`), while the
  access hash is only enforced for the `InputChannel` form that carries one —
  the same as the plain `channels.joinChannel`, which this path shares.

### Forty-ninth review follow-ups

- `feedResponseHash` now length-prefixes every variable-length vector
  (`settings.FilterIDs`, the source filter set, positions, chats) and every
  string instead of separating groups with in-band `0x5eed`/`0x5eef`/`0x5ef0`
  sentinels, so a client-supplied filter id equal to a sentinel can no longer
  make two different selections hash identically.
- `for_news` treats an over-cap News write as deterministic: it is not retried,
  and on a fresh join (where the membership is already committed) the join result
  is returned rather than failing the RPC; only the already-member caller gets
  `LIMIT_INVALID`. The capacity pre-check uses `ref.ID`, which is the id the
  store commits (it resolves the channel by id).

### Fiftieth review follow-ups

- A settings-less `feed.getFeed` no longer adopts the legacy `filter_id` for a
  237+ session: the `len(storedFilterIDs) == 0` adoption term was removed, so only
  the pre-237 branch (or a settings-bearing request) persists a selection. A 237+
  session using the legacy `filter_id` is served that folder and can switch
  folders on a later call, while a stored multi-folder selection is still not
  overwritten by a settings-less read.
- Corrected the stale "Thirty-second review follow-ups" note: the response echo
  was the effective archive-stripped selection (changed in the forty-sixth
  follow-ups), not the stored folder selection. *(Superseded by the fifty-second
  review: the echo is now the logical selection with `exclude_archive` separate.)*

### Fifty-first review follow-ups

- A fresh `for_news` join now surfaces `LIMIT_INVALID` when the News write is
  refused by the cap, instead of logging and returning the success result: the
  caller knows the only effect it requested did not happen (the membership is
  committed and the join is idempotent, so a re-issue is safe).
- Leaving a channel or being kicked/banned no longer deletes the viewer's
  hidden-from-feed preference (reversing the twenty-eighth follow-up): a
  leave/rejoin or temporary ban must not permanently reset it. Read paths already
  skip unreadable hidden channels and `RemoveFeedHiddenChannelForChannel` prunes
  the row on channel deletion.
- `feed.getFeed` rejects a `filter_id` or a `FeedSourcesSettings.filter_ids` entry
  above `math.MaxInt32` with `LIMIT_INVALID` (defense in depth — the wire vector is
  32-bit — so the store's `integer` cast can never silently truncate a value).

### Fifty-second review follow-ups

- `feed.getFeed` echoes the *logical* source selection (archive folder retained)
  with `exclude_archive` as the separate flag, instead of the archive-stripped
  effective set, so a client that echoes the returned settings back (e.g. to turn
  the exclusion off) cannot permanently drop the stored archive folder. The
  fallback branches set the echoed selection to the legacy source they actually
  served, so the echo never describes a source the page was not built from.
- `ConfirmOutbound` now counts a wrong-token attempt and invalidates the challenge
  at `MaxSIMBindAttempts`, mirroring `Confirm`, so the documented attempt cap
  applies to the outbound flow too (`TestConfirmOutboundLocksAfterMaxAttempts`).
- `feed.readFeed` validates the upper bound of `filter_id` (`> math.MaxInt32`)
  like `feed.getFeed`, so a non-wire caller cannot send a value that fails the
  store's `integer` encoding as INTERNAL.

### Fifty-third review follow-ups

- `domain.ResolveNewsFeedMode` now resolves the empty (zero) value to `disabled`,
  so a programmatically-built `Config`/`Deps` that never set the mode fails closed
  instead of silently enabling the News surface. `config.Load` still resolves an
  unset `TELESRV_NEWS_FEED` to `enabled` explicitly, so a normal deployment is
  unaffected; the rpc fixtures now opt into the mode.
- `addFeedNewsChannel` only retries a possibly-transient failure: a
  cancelled/expired context, the deterministic cap, and `ErrFeedInvalid` are
  terminal and returned immediately (the caller's idempotent re-issue is the
  recovery path).
- `ensureNewsFeed` hashes the merged body (content-derived) instead of
  `cfg.Hash + body`, so the published app-config hash is stable across restarts
  and changes exactly when the served body changes.
- A SIM-bind confirm with no session auth key is recorded as non-primary
  (`persistBind`/`mergeBoundState`), so `Primary` and `PrimaryAuthKey` stay
  consistent and the `sim_bind_primary` projection is never half-set.
- `sim_bind_state.primary_auth_key` gained `CHECK (length(...) <= 16)` so the
  column cannot hold a value the hex encoding never produces.

### Fifty-fourth review follow-ups

- `simbind.randomHex` fills the whole buffer (looping, and erroring on a
  zero-progress read) instead of ignoring the count returned by the injectable
  `Config.Rand`, so a short read cannot leave the challenge buffer partly zeroed
  and yield a low-entropy token/hash (`TestRequestRejectsShortRandomRead`).
- The `rpc.Deps.NewsFeed` comment now states the actual contract: the zero value
  fails closed (disabled), so a `Deps` built without it answers `ACCESS_DENIED`
  for `feed.*` and `for_news` rather than silently opening the surface; it is
  wired from `config.Load`, whose unset-env default is `enabled`.

### Fifty-fifth review follow-ups

- `help.NewService` now defaults `newsFeed` to `disabled` (fail closed), matching
  `rpc.Deps.NewsFeed`'s zero value, so a service built without `WithNewsFeed`
  cannot publish `news_feed:"enabled"` while the RPC gate denies `feed.*`.
  `cmd/telesrv` wires both from `Config.NewsFeed` (unset env → `enabled`), so
  production is unchanged; the login e2e opts into the mode its seeded config
  carries.
- `channels.joinChannel` with `for_news` runs the News-feed policy gate before the
  optional-dependency check, so a disabled/premium deployment answers
  `ACCESS_DENIED`/`PREMIUM_ACCOUNT_REQUIRED` even when the feed store is not wired
  instead of masking it with `NOT_IMPLEMENTED`
  (`TestLayer235ForNewsGatePrecedesMissingFeed`).

### Fifty-sixth review follow-ups

- `feed.readFeed` no longer emits an `updateReadFeed` while the Added tab is
  served: its read marker is stored under a server-internal negative key that is
  not representable as a client `filter_id`, and echoing `req.FilterID` would
  advance the client's regular-feed read state to a position the server never
  recorded for the regular feed (so a later regular `offset_to_max_read` could
  replay a page). The stored marker still backs an Added-tab
  `offset_to_max_read` (`TestLayer237ReadFeedAddedSuppressesUpdate`).
- The stored source selection is re-canonicalized and truncated to
  `MaxFeedSourceFolders` on read before it drives collection, so a malformed or
  directly-written `feed_settings` row cannot turn one `getFeed` into an unbounded
  fan-out of dialog queries (`TestLayer237FeedStoredSourcesBounded`).

### Fifty-seventh review follow-ups

- Corrected the `newsFeedAppConfigFragment` comment to the fail-closed default
  (unset → `disabled`) and removed the unused `defaultAppConfigJSON`/
  `defaultAppConfigHashFor` helpers, which hardcoded `NewsFeedEnabled` and would
  have published `enabled` for a disabled deployment if reused.
- `simbind.ReportState` captures the pre-write state, so a post-write read failure
  after a committed `MarkSIMBindWeak` reports the weakened state instead of
  `INTERNAL` for a write that succeeded (`TestReportStateReadFailureReportsCommittedWeak`).
- For-You collects the users vector's sender ids from the messages actually
  converted into retained items, not from every fetched post of a retained
  channel, so it carries no metadata for content it did not return.
- Corrected the stale "Thirty-fifth review follow-ups" note about
  `feed.getHiddenChannels` projecting only the requested page.

### Fifty-eighth review follow-ups

- The nil-receiver `defaultAppConfig` fallback now publishes
  `news_feed:"disabled"` (fail closed) instead of `enabled`, so a typed-nil
  `*help.Service` cannot advertise a News mode the RPC gate denies. The unused
  `defaultAppConfigHashFor` helper (which hardcoded `NewsFeedEnabled`) was
  removed; `TestAppConfigPremiumKeys` asserts the nil-service config is disabled.

### Fifty-ninth review follow-ups

- `simbind.ReportState`'s post-write read fallback only overlays `weak` when the
  pre-write snapshot was bound: both stores' `MarkSIMBindWeak` is a no-op on an
  unbound account, so the response can no longer claim a weakening the store did
  not apply (`TestReportStateReadFailureUnboundStaysUnweakened`).

### Sixtieth review follow-ups

- `help.ensureNewsFeed` logs at Warn when a stored app-config body is not a JSON
  object (or is `null`) before it is rebuilt as a minimal `news_feed` object, so a
  broken operator row is observable; `help.Service` gained a `WithLogger` option
  (default no-op), wired from `cmd/telesrv` as `logger.Named("help")`.
- `feed.getHiddenChannels` paginates with a stable opaque cursor over the stored
  rows (`hidden_at:peerType:peerID`) instead of an index into the
  readability-filtered set, so an entry that becomes unreadable between pages can
  no longer shift the offset and skip or duplicate an entry
  (`TestLayer237GetHiddenChannelsPaginatesStably`).
- `feed.readFeed`'s Added-tab comment now states that the read position is surfaced
  by `feed.getFeed`'s `read_max_position` (from the same tab-aware marker), so the
  client clears the News unread badge on the next `getFeed`; no `updateReadFeed` is
  emitted for the tab-internal key.

### Sixty-first review follow-ups

- `feed.setChannelHidden` now counts the cap over the hidden rows that still
  resolve to a readable channel, and prunes stale rows (kept across a leave/ban)
  when the raw store is full, so a viewer who left/banned many hidden channels can
  no longer be blocked from hiding a new one by rows they cannot list or remove
  (`TestLayer237SetChannelHiddenPrunesStaleAtCap`).
- The Postgres `SetFeedSettings`/`SetFeedSources` reject a source-folder id outside
  the int32 range with `domain.ErrFeedInvalid` instead of silently wrapping it
  (`feedFilterIDsToInt32`, `TestFeedFilterIDsToInt32RejectsOutOfRange`).

### Sixty-second review follow-ups

- The `feed` settings setters (`setSelectedTab`/`setExpandedView`/`setForYouSettings`)
  capture a pre-write settings snapshot and, if the post-write read fails, report
  the committed change (merged onto the snapshot) instead of `INTERNAL` for a write
  that succeeded; `setForYouSettings` still pushes `updateForYouSettings`
  (`TestLayer237SetSelectedTabReportsCommittedOnReadFailure`,
  `TestLayer237SetForYouReportsCommittedOnReadFailure`).
- Corrected the `rpc.newsFeedMode` comment: the unset/zero value resolves to
  disabled (only `config.Load` applies the enabled default), matching
  `rpc.Deps.NewsFeed`.

### Sixty-third review follow-ups

- `help.ensureNewsFeed` falls back to the full synthesized default config
  (`defaultAppConfigWithPremiumBot`, which already carries the correct
  `news_feed`) when a stored body is not a JSON object or is `null`, instead of
  serving a minimal object that dropped every default/operator key; the corrupt
  row hash is still logged (`TestNewsFeedUnmarshalableBodyGetsKey` now also asserts
  a default key survives).
- `feed.getFeed` no longer rejects an `add_offset` above `MaxFeedLimit` (a
  compatibility regression for paging clients); it clamps the value used for the
  per-channel page size, which is overflow-safe and yields the same bounded page.
- `feedCollectChannelPosts`/`feedForYouPosts` skip hidden ids when adding the
  `history.Channel`/`history.Channels` referenced-channel projections, so a hidden
  channel cannot surface (or enter the response hash) via a linked channel
  (`TestLayer237FeedHiddenLinkedChannelNotSurfaced`).

### Sixty-fourth review follow-ups

- `help.ensureNewsFeed` takes the already-finalized default config as the fallback
  for a malformed/`null` stored body, so the fallback keeps feature injections the
  synthesized helper does not apply (e.g. the internal-wallet-transfer keys), not
  just `news_feed` (`TestCorruptOperatorConfigKeepsInternalTransferKeys`).

### Sixty-fifth review follow-ups

- The Postgres `feed_news_channels`/`feed_hidden_channels` cap guards are now
  atomic per user: `execFeedCapInsert` takes a `pg_advisory_xact_lock` around the
  count-guarded insert, so two concurrent inserts cannot both pass the guard and
  exceed `MaxFeedChannels` (the memory store was already serialized by its lock).
  This supersedes the earlier "best-effort under READ COMMITTED" notes.
- New feed read paths log the underlying store error before mapping it to
  `INTERNAL`: `feedSettings` (`load feed settings failed`), `feedServedAdded`
  (`load feed news channels failed`) and `feedHiddenChannelIDs`
  (`load feed hidden channels failed`).

### Sixty-sixth review follow-ups

- The feed cap advisory lock key is namespaced
  (`pg_advisory_xact_lock(hashtextextended('feed-cap:' || user_id, 0))`) so it no
  longer shares the raw-user-id keyspace used by the message-send/bot-profile
  locks, avoiding coupling and deadlock potential between unrelated paths.
- `TestPushToUserAuthKeyUsesOneDeadlineAndDropsOnlySlowPFSConnections` was a
  timing-sensitive flake under package load; it passes in isolation and in a full
  `internal/mtprotoedge` run, and no session-manager/push code is in the diff.

### Sixty-seventh review follow-ups

- `Confirm`/`ConfirmOutbound` re-check the loaded challenge's `Attempts` against
  `MaxSIMBindAttempts` (and delete it) before the code/token comparison, so a
  locked challenge is unusable even if the threshold delete failed
  (`TestConfirmRejectsLockedChallenge`, `TestConfirmOutboundRejectsLockedChallenge`).
- `feedSettings` now canonicalizes and bounds the stored `filter_ids` (sorted,
  de-duplicated, non-negative, ≤ `MaxFeedSourceFolders`), so `feed.getSettings`/
  `feed.getForYou` serve the same shape `feed.getFeed` accepts and cannot return a
  vector the viewer's own getFeed rejects
  (`TestLayer237GetSettingsCanonicalizesStoredFilters`).
- Rejected: the `updateForYouSettings` push is layer-aware. `pushUserMessage` →
  `pushToUser` prepares the update per target connection with
  `prepareForConn`/`frozen.Encode(profile)` (`internal/mtprotoedge/layer_updates.go`),
  the same tlprofile per-layer codec the dispatch path uses, so a pre-237 session
  never receives the 237-only constructor.

### Sixty-eighth review follow-ups

- `ensureFeedNewsCapacity` now counts the News rows that still resolve: at the cap
  it prunes rows whose channel no longer resolves (kept when a leave/kick cleanup
  was skipped or failed) and re-checks, so a stale row cannot block a `for_news`
  join it can neither be served by nor removed from
  (`TestLayer237ForNewsPrunesStaleAtCap`), mirroring the hidden-set handling.
- The Added-tab response hash excludes the stored regular source selection
  (`feedHashSettings` clears `filter_ids`/`exclude_archive` when the Added tab is
  served), so a change to the regular selection from another session no longer
  invalidates a cached Added page (`TestLayer237FeedHashSettingsDropsRegularSelectionOnAdded`).

### Sixty-ninth review follow-ups

- `for_news` runs `ensureFeedNewsCapacity` *after* the join resolved/validated the
  committed channel, so an invalid/deleted/forbidden request reports its channel
  error (not `LIMIT_INVALID`) and never mutates stored News state, even when the
  check would prune stale rows at the cap
  (`TestLayer237ForNewsInvalidChannelNoCapMutation`,
  `TestLayer237ForNewsInvalidChannelReportsChannelErrorAtCap`).
- Rejected: a typed-nil `*simbind.Service` in `Deps.SIMBind` is already caught at
  construction by `assertNoTypedNilDeps` (`router.go`), which panics with
  `dependency SIMBind is a typed nil *simbind.Service`, so it can never reach a
  handler; added a test documenting that (`TestAssertNoTypedNilDepsRejectsSimBind`).

### Seventieth review follow-ups

- `for_news` validates the channel read-only (`GetJoinableChannel` + the same
  access-hash rule the join uses) *before* the capacity check and the join, so an
  invalid request reports its channel error with no stored-state effect and an
  over-cap request is rejected without committing membership (the join updates are
  no longer dropped on the common News-side error paths).
- `ensureFeedNewsCapacity` propagates a `GetChannels` store failure as an internal
  error (logged) instead of reporting a full News list
  (`TestLayer237ForNewsCapacityStoreFailureIsInternal`).
- `feed.getHiddenChannels`' `visible` gate (and thus the count and page) requires
  `Peer.Type == channel`, so a non-channel stored row whose id collides with a
  readable channel cannot produce an inconsistent Items/Chats/Count triple
  (`TestLayer237GetHiddenChannelsIgnoresNonChannelPeers`).

### Seventy-first review follow-ups

- `feed.setChannelHidden` only resolves/prunes the hidden set when the raw set is
  at the cap (`len(existing) >= MaxFeedChannels`), so a hide below the cap no
  longer does a full batched `GetChannels` read or fails on a channel-store error it
  does not need (`TestLayer237SetChannelHiddenBelowCapSkipsResolution`).
- The same cap bookkeeping gates the lookup on `Peer.Type == channel` and treats
  non-channel rows as prunable, so a non-channel row can neither count as readable
  nor block a hide it can never be listed to remove
  (`TestLayer237SetChannelHiddenPrunesNonChannelAtCap`).

### Seventy-second review follow-ups

- On the Added tab the response `settings` no longer carry the stored regular
  source selection (they are cleared alongside the hash input), so the returned
  body matches the hash and a `feedMessagesNotModified` carries the same settings a
  full page would (`TestLayer237FeedAddedTabSettingsExcludeRegularSelection`).

### Seventy-third review follow-ups

- A pre-237 `getFeed` adopts the legacy `filter_id` into the stored selection only
  when it selects a non-default folder, so a default main-folder read by an old
  session can no longer pin the account to that folder and make a later 237
  session's own `filter_id` be ignored (`TestLayer237FeedDefaultLegacyReadNotAdopted`;
  `TestLayer237FeedFirstReadPersistsLegacySelection` now uses a non-default folder).
- `feedSettings` drops stored `filter_ids` above `math.MaxInt32` (in addition to
  canonicalizing and bounding), so `feed.getSettings` can never serve a vector the
  viewer's own `feed.getFeed` rejects (`TestLayer237GetSettingsCanonicalizesStoredFilters`).
