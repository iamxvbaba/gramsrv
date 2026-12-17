# Unimplemented and partial areas

Snapshot date: 2026-12-16
Branch: `feat/mtproto-parity-channel-stats-review-fixes`
Updated: current re-inventory after Stage 0/1 and the implementable Stage 2 work

This document inventories unimplemented or partially implemented areas in the
repository and proposes a staged implementation plan. It is a point-in-time
snapshot; counts and line numbers will drift as code changes. The remaining
product-dependent areas are documented here for future area-by-area PRs and are
not blocking current work.

## How this was produced

- Searched `internal/` and `cmd/` for `notImplementedErr`, `NOT_IMPLEMENTED`,
  `METHOD_NOT_FOUND`, `METHOD_INVALID`, `UNSUPPORTED`, `UNAVAILABLE`, TODO/FIXME
  comments, and explicit compatibility stubs.
- Compared every canonical semantic method in
  `github.com/iamxvbaba/td/tlprofile` (`ProfileCanonical`) against the semantic
  methods referenced by `registerRPC` in non-test `internal/rpc` files.
- Read the HTTP Bot API route table in `internal/botapi/server.go` and the
  supported-method list in `docs/bot-api.en.md`.
- Cross-checked feature-level "not implemented / deliberate non-goal" sections
  in `docs/`.

Headline results (current tree):

- **74 canonical MTProto methods have no registered handler** and fall through
  to `500 NOT_IMPLEMENTED` via `Router.fallback` (down from 127 at the original
  snapshot).
- Registered handlers still contain explicit compatibility stubs, validation-only
  no-ops, or empty-result placeholders where the underlying product or external
  integration does not exist (section 1.2).
- The HTTP Bot API now includes profile photos, reactions, and inline-message
  edits in addition to the original surface; remaining gaps are games, business
  methods, extra update kinds, and other product-dependent helper families.
- Remaining channel statistics work is the product-gated `IvInteractionsGraph`
  and optional rollup optimization for distinct/cohort/top-poster/recent period
  metrics; the stats compatibility semantics are documented in
  `docs/channel-statistics.md`.

## Progress update (2026-12-16)

Implemented after this snapshot; the inventory below is kept as the original
point-in-time baseline, and the method-gap guard test in
`internal/rpc/method_gap_test.go` tracks any new unregistered canonical methods.

- **Stage 0**: stale docs corrected; method-gap guard and intentional-stub
  contract tests added.
- **Stage 1**: default bot admin rights wiring; channel rich messages; search
  calendar/positions; attached stickers; poll open answers/add/delete answers;
  emoji URL/search/document-by-hash; screenshot notification, transcript rating,
  split ranges, featured sticker read state; contact/help helpers; auto-download
  and authorization TTL persistence; group-call recording state; group-call
  join-as preference; `messages.deletePhoneCallHistory` batched
  deletion/revocation of stored call history; `phone.saveDefaultSendAs`
  persistence through the channel default send-as store;
  `phone.getGroupCallStars` truthful empty donor response (no group-call Stars
  donation ledger exists); advisory `invokeWithMessagesRange` wrapper support
  on generated admission and legacy dispatch (decodes/validates the
  `messageRange`, then executes the inner query normally).
- **Stage 2 slices**: story albums CRUD/ordering/membership, inline story music,
  and persistent `toggleAllStoriesHidden`; markup-only `messages.editMessage`;
  email/phone automatic entity detection; global `messages.searchGlobal`
  shared-media filters (photo, video, photo/video, document, URL, GIF, voice,
  round video/voice, poll) across private chats and joined channels; Bot API
  `getUserProfilePhotos`,
  `inline_message_id` for `editMessageMedia`/live-location edits; account
  ringtone upload/save/list and wallpaper upload/save/install/reset persistence;
  poll quiz `solution_media` and unread-vote read boundaries
  (`messages.getUnreadPollVotes` / `messages.readPollVotes`); channel chat-photo
  search; native APNs HTTP/2 sender with `.p8` token auth; Bot API
  `setMessageReaction` over the shared private/channel reaction path; account
  media autosave settings (`get/saveAutoSaveSettings` and
  `deleteAutoSaveExceptions`); `phone.saveCallLog` acknowledgement;
  `help.setBotUpdatesStatus` bot status logging; truthful empty
  `payments.getSavedInfo` / `payments.clearSavedInfo` for the XTR-only model;
  crypto-donation watcher reorg/orphan handling (pending and confirmed
  non-canonical transfers transition to `orphaned` and are never credited);
  scoped and localized bot command persistence (`bots.setBotCommands`/
  `resetBotCommands`/`getBotCommands` and Bot API `setMyCommands`/
  `deleteMyCommands`/`getMyCommands` for default/private/group/admin/peer scopes
  with `language_code`) and per-user bot menu button overrides
  (`bots.setBotMenuButton`/`getBotMenuButton` and Bot API
  `setChatMenuButton`/`getChatMenuButton`, with viewer-specific `botInfo` and
  menu-webview resolution; migration `20261203040020`); `messages.searchSentMedia`
  (author-filtered sent media across private chats and joined
  channels/supergroups with shared-media filters, no pagination, max 100);
  `messages.getPersonalChannelHistory` (bounded history of a user's visible
  profile personal channel); `messages.getChatInviteImporters` now supports
  combined invite-link and query filtering across memory and PostgreSQL instead
  of rejecting `link`+`q` with `SEARCH_WITH_LINK_NOT_SUPPORTED`;
  `stickers.changeSticker` (emoji, keywords, mask
  coordinates), `stickers.replaceSticker` (in-place document replacement
  preserving position with document-state persistence), and
  `stickers.setStickerSetThumb` (normal document thumbnails and custom-emoji
  selection) with persisted `documentAttributeSticker.mask_coords` fields and
  set/update document round-trips; rich-message AI helpers
  `messages.composeRichMessageWithAI`, `messages.summarizeText`, and
  `messages.translateRichMessage` over the existing AI compose/translation
  services (blocks/HTML/Markdown flatten to plain text for the provider, and
  results return a plain paragraph `richMessage` or `textWithEntities`; message
  IDs are resolved for private chats and channels); `payments.getStarsTransactionsByID`
  (ordered exact-ID lookups across personal Stars/TON, channel Stars/TON and
  the bot wallet, with strict `TRANSACTION_ID_INVALID` handling for missing,
  malformed or unmodelled linked-refund ids); `account.getPaidMessagesRevenue`
  (direct private paid-message credits and monoforum parent-channel revenue
  computed from the per-message creator share actually credited, accepting
  either the parent channel or the monoforum peer); user-level paid-message
  exemptions via `account.toggleNoPaidMessagesException` (toggles the target in
  the `PrivacyKeyNoPaidMessages` allow-list, removing conflicting explicit
  disallow entries; monoforum `parent_peer`/`require_payment` transitions and
  linked Star refunds fail explicitly with `UNSUPPORTED`) and durable hashed
  exemption tokens via `contacts.exportNoPaidMessagesToken` /
  `contacts.importNoPaidMessagesToken` (memory/PostgreSQL store parity,
  migration `20261203040024_no_paid_messages_tokens`, temporary expiry and
  revoke support); `help.getCdnConfig` (empty CDN key list), `help.getRecentMeUrls`
  (empty referral lists), `help.getPassportConfig` (empty Passport countries/langs
  map), `help.acceptTermsOfService` (validated idempotent ack because no TOS
  update is published) and `help.hidePromoData` (peer-validated idempotent ack
  because `getPromoData` answers empty).
- **Stage 2 Stats-A**: channel statistics existing-data and graph
  infrastructure: graph emitter supports line/bar/stacked-bar/pie with
  light/dark palettes and signed bounded zoom tokens (`stats.loadAsyncGraph`
  round-trip/zoom/ownership/expiry checks); channel reaction days use
  `reaction_date`; shared positive/negative/other reaction mapping for
  channel/message/story graphs; broadcast story metrics and
  interactions/reaction-emotion/recent-story counters, `EnabledNotifications`
  from peer/category notification defaults, `TopHoursGraph`, full
  `InteractionsGraph`; megagroup stacked message-kind `MessagesGraph`,
  `ActionsGraph`, `TopAdmins`/`TopInviters` from admin log (new
  `channel_admin_log_events_stats_period_idx` migration
  `20261203040019`), `TopHoursGraph`/`WeekdaysGraph`, all referenced users
  hydrated; message emotion buckets; story stats event-time best effort; poll
  vote series from `poll_votes.vote_date` with documented overwrite/re-vote
  semantics (superseded by the durable `poll_vote_events` ledger below).
  Source/mute-history/IV graphs remain explicit `GRAPH_NOT_AVAILABLE` and are
  Stats-B/C.
- **Stage 2 Stats-B slices**: persisted normalized aggregate language code on
  users (migration `20261203040021_user_language_stats`) observed from
  `initConnection`/auth-key metadata with per-user write suppression; empty or
  invalid metadata never clears a previously observed language. Broadcast and
  megagroup `LanguagesGraph` now aggregate active members' languages with an
  honest `unknown` bucket for never-observed members. Story view and reaction
  event dates are separated (`story_views.reaction_date`, migration
  `20261203040022_story_reaction_dates`): `SetReaction` preserves the original
  view date and updates only the reaction date, existing reacted rows are
  backfilled from the shared date as the only available evidence, and
  story/channel statistics bucket reactions by reaction date while reaction
  lists expose the reaction date. Join-source attribution is recorded in the
  durable `channel_member_events` join ledger (migration
  `20261203040023_channel_member_join_sources`) across channel creation,
  admin add, public/search join, invite-link import and join-request approval;
  legacy member rows are backfilled into the honest `unknown` bucket.
  Broadcast `NewFollowersBySourceGraph` and megagroup
  `NewMembersBySourceGraph` now render event-time stacked bar graphs from that
  ledger. Membership history now also records leave/kick/ban exits and
  admin-promotion reactivations (migration
  `20261203040025_channel_member_exit_events`), backfilling the final inactive
  interval of existing rows from `left_at` where available; stats replay the
  ledger from a baseline active snapshot plus period events in deterministic
  `(event_date, id)` order so `Members` current/previous counts, daily
  `GrowthGraph`/`MembersGraph` absolute member counts and daily new-member/source
  buckets no longer rely on overwritten `channel_members` intervals. Memory and
  PostgreSQL share the replay logic. Historical churn lost before this ledger
  existed cannot be reconstructed and stays absent. Notification/mute history
  is recorded in `notify_setting_events` (migration
  `20261203040026_notify_setting_events`) on dated `updateNotifySettings` /
  `resetNotifySettings` calls with `SaveNotifySettingsAt` /
  `ResetNotifySettingsAt` memory/PostgreSQL store parity; existing
  `notify_settings` rows are snapshotted at migration time with a recorded
  `history_start`, while a fresh deployment has complete history from the
  start. Broadcast `MuteGraph` now renders daily muted active-member counts
  replayed from peer/category mute events at the same day-end boundary as the
  membership snapshot, and returns `GRAPH_NOT_AVAILABLE` when a requested
  period predates legacy history. View source attribution is recorded on
  first-time view rows (`channel_message_viewers.source_kind`, migration
  `20261203040027_channel_message_view_sources`; existing rows backfill to
  `unknown`, and the MTProto `messages.getMessagesViews` path currently records
  the honest `unknown` bucket because the protocol request carries no
  navigation source). Broadcast `ViewsBySourceGraph` now renders an event-time
  stacked bar of recorded views by source. Poll vote history is recorded in
  `poll_vote_events` (migration `20261203040028_poll_vote_events`) on every
  accepted vote submission (including re-votes) and retraction; existing
  `poll_votes` rows backfill one vote event at their stored `vote_date`, while
  earlier overwritten re-votes and retractions cannot be reconstructed.
  `stats.getPollStats` now counts `vote` events per UTC day (retractions are
  recorded honestly but are not counted as votes). Async stats graph reloads
  share a bounded-TTL cache (`stats_graph_cache`, migration
  `20261203040029_stats_graph_cache`) keyed by the signed zoom-token claim;
  ownership/channel checks still run before a cache hit, expired rows are
  reclaimed by the retention worker, and `TELESRV_STATS_TOKEN_SECRET` can be
  shared across instances so tokens validate cluster-wide. Daily rollups are
  materialized in `channel_stats_daily` with lease rows in
  `channel_stats_rollup_leases` (migration
  `20261203040030_channel_stats_rollups`): a lease-protected worker refreshes
  recent complete UTC days for a bounded channel page, `RefreshChannelStatsRollups`
  supports explicit historical backfill, and memory/PostgreSQL share the same
  idempotent `(channel_id, day)` upsert and rollup-overlay semantics
  (`domain.ApplyChannelStatsRollups`). Complete UTC-day buckets are overlaid
  from rollups; when an aligned period is fully covered (24-slot histograms
  included), PostgreSQL skips the direct day-bucket queries and serves day
  series, `TopHours`, and `Weekdays` from rollups. When both the current and
  previous aligned periods are fully covered, memory/PostgreSQL also serve
  additive period aggregates (`Members`, `Messages`, `ReactionsPerPost`) and
  the rollup `EnabledNotifications`/mute-history snapshot
  (`domain.AggregateChannelStatsRollupPeriod`), and PostgreSQL skips the
  reaction-total, notification-history metadata, notification-state, and
  membership-replay queries when the rollup notification snapshot and mute
  history are complete; languages are then aggregated directly from the active
  membership ledger in SQL instead of materializing every member ID. Direct
  PostgreSQL membership replay likewise keeps a scalar baseline plus bounded
  period events and notification-event active bitsets (no per-day active-user
  ID arrays), groups message kinds from JSONB in SQL, and memory computes daily
  poster sets in its single message pass. Rollup
  days also snapshot complete per-day `TopAdmins`/`TopInviters` actor counters
  (bounded by channel admin/inviter sets; days whose PostgreSQL actor query
  truncates at `MaxChannelStatsRollupActors` are marked incomplete and keep the
  exact period actor query), so aligned periods aggregate those top lists from
  rollups and skip the direct actor queries too. Distinct/cohort
  period metrics, top-poster/recent lists, partial boundary days, and
  unavailable rollup days still use bounded direct queries.
  Stats-only history retention is bounded by `TELESRV_STATS_RETENTION`
  (`62d..365d`, default 90 days): the retention worker prunes old
  `channel_stats_daily` rollups, expired `channel_stats_rollup_leases`, and old
  `poll_vote_events`, and compacts the stats-only `channel_member_events` and
  `notify_setting_events` ledgers (migration
  `20261203040035_stats_ledger_compaction` adds retention/cascade indexes)
  while retaining the newest pre-cutoff event per channel/user and per
  owner/scope so baselines remain exact. Product source tables are left under
  their owning feature retention rules. When notification history covers
  the period, `EnabledNotifications` is replayed from `notify_setting_events`
  at the period-end boundary (and rollup days snapshot that historical state)
  instead of reading current settings; periods predating history retain the
  explicit current-state fallback. Remaining Stats-B/C dimensions are the
  remaining cohort/distinct/top/recent period-level metrics. `TopInviters` is
  now derived from the durable membership join ledger (admin adds, invite-link
  creators, and join-request creators) in both stores rather than only
  admin-log invite rows. Migration `20261203040031_channel_stats_event_indexes`
  adds event-date indexes for channel reaction scans, story/view/reaction scans,
  and `poll_vote_events` retention cleanup. A PostgreSQL query-budget regression
  test verifies direct channel stats query count stays constant as message
  volume grows (no per-message N+1 scans). Prometheus counters expose async
  graph cache lookups/stores and stats rollup refresh outcomes/cycle
  throughput next to the generic per-method RPC database metrics.
  Client-facing compatibility and operational semantics are documented in
  `docs/channel-statistics.md`.
- **Still open (documented for future area-by-area PRs, no decision required
  now)**: story live/startLive; poll subscribers-only/country vote restrictions;
  `ton_proof` stock-wallet digest compatibility; TON NFT owner/auction indexers
  and generic write signers; donations `/deposit` QR, Chainlink feeds, operator
  sweep and separate “Support the project” flow; Lottie native packaging; bot
  webview custom-method/star-ref/app-bot gaps; **remaining channel statistics
  distinct/cohort/top-poster/recent rollup optimization and product-gated IV
  telemetry (Stats-B/C, see section 2)**; and the large Stage 3 product areas
  (games, business accounts, payments/Passport/takeout/history import,
  group-call messaging, CDN files, serverless pooling, `.ton` minting). Section
  1.5 groups all current findings by likely PR area and records the product or
  infrastructure decision each one needs when revisited.

---

## 1. Inventory

### 1.1 MTProto methods with no handler (74)

These methods exist in the canonical profile but are absent from
`internal/rpc` registration. Calls hit `internal/rpc/router.go` and
`internal/rpc/layer_dispatch.go` (`500 NOT_IMPLEMENTED`, plus a compatibility
trace warning). This is the current list after Stage 0/1 and the implementable
Stage 2 slices; the original snapshot had 127.

#### account (13)

`account.acceptAuthorization`, `account.confirmBotConnection`,
`account.deleteSecureValue`, `account.finishTakeoutSession`,
`account.getAllSecureValues`, `account.getAuthorizationForm`,
`account.getSecureValue`, `account.initTakeoutSession`,
`account.invalidateSignInCodes`, `account.saveSecureValue`,
`account.sendVerifyPhoneCode`, `account.toggleSponsoredMessages`,
`account.verifyPhone`

#### auth (7)

`auth.cancelWebTokenAuthorization`, `auth.checkPaidAuth`,
`auth.finishFirebasePnvLogin`, `auth.firebasePnvSignUp`,
`auth.importWebTokenAuthorization`, `auth.initFirebasePnvLogin`,
`auth.requestFirebaseSms`

#### bots (3)

`bots.addUsername`, `bots.removeUsername`, `bots.setJoinChatResults`

#### messages (11)

`messages.checkHistoryImport`, `messages.checkHistoryImportPeer`,
`messages.clickSponsoredMessage`, `messages.getShareThemeBackdrops`,
`messages.initHistoryImport`, `messages.requestChatJoinWebView`,
`messages.setBotGuestChatResult`, `messages.setShareTheme`,
`messages.startHistoryImport`, `messages.uploadImportedMedia`,
`messages.viewSponsoredMessage`

#### payments (18)

`payments.applyGiftCode`, `payments.assignAppStoreTransaction`,
`payments.botCancelStarsSubscription`, `payments.changeStarsSubscription`,
`payments.checkGiftCode`, `payments.connectStarRefBot`,
`payments.depositStarGift`, `payments.displayStarGift`,
`payments.editConnectedStarRefBot`, `payments.exportInvoice`,
`payments.fulfillStarsSubscription`, `payments.getConnectedStarRefBot`,
`payments.getConnectedStarRefBots`, `payments.getPaymentReceipt`,
`payments.getSuggestedStarRefBots`, `payments.launchPrepaidGiveaway`,
`payments.refundStarsCharge`, `payments.withdrawStarGift`

#### phone (4)

`phone.deleteGroupCallMessages`,
`phone.deleteGroupCallParticipantMessages`,
`phone.sendGroupCallEncryptedMessage`, `phone.sendGroupCallMessage`

#### smsjobs (7)

`smsjobs.finishJob`, `smsjobs.getSmsJob`, `smsjobs.getStatus`,
`smsjobs.isEligibleToJoin`, `smsjobs.join`, `smsjobs.leave`,
`smsjobs.updateSettings`

#### test (2)

`test.useConfigSimple`, `test.useError`

#### upload (3)

`upload.getCdnFile`, `upload.getCdnFileHashes`, `upload.reuploadCdnFile`

#### users (1)

`users.setSecureValueErrors`

#### Unsupported TL wrapper methods (4)

Rejected by `validateLayerRPCWrappers` in
`internal/rpc/layer_dispatch.go`:

`invokeWithBusinessConnection`, `invokeWithGooglePlayIntegrity`,
`invokeWithReCaptcha`, `invokeWithTakeout`

`invokeWithMessagesRange` is accepted as advisory message-batch metadata on
both generated layer admission and legacy dispatch; its `messageRange` is
decoded and validated, then the inner query executes normally.
`invokeWithApnsSecret` is likewise accepted as advisory metadata on both
dispatch paths: its `nonce` and `secret` fields are decoded and validated, then
the inner query executes normally.

---

### 1.2 Registered MTProto methods that are stubbed or partial (current)

These remain as explicit findings after Stage 0/1 and the implementable
Stage 2 slices. They are kept as honest stubs or documented limits rather than
fabricated success.

#### Stories (`internal/rpc/stories.go`)

- `stories.startLive` validates request, privacy rules and peer, then always
  returns `METHOD_INVALID`; there is no live-story session/stream model.
- Story albums, inline story music, persistent hidden-all, and view/watch/pin/
  reaction functionality are implemented.

#### Polls

- Poll creation rejects `subscribers_only` and `countries_iso2` with
  `MEDIA_INVALID` (`internal/rpc/convert_polls.go`); no subscriber/country
  eligibility is stored or enforced on the vote path.
- Quiz `solution_media`, open answers, unread votes, and poll vote-event stats
  are implemented. Open-answer metadata (text, entities, option, author) is
  persisted in `polls.answer_metadata` (migration
  `20261203040032_poll_answer_metadata`) and merged into every viewer's reload;
  add/delete requires the poll creator, answer author, or channel admin,
  respects `close_date`, and records vote/retract events when an option is
  removed from existing multi-choice votes. Unread poll votes honor the
  forum-topic `top_msg_id` scope.

#### Games (`internal/rpc/messages_games.go`)

- `messages.getEmojiGameInfo` always returns `messages.emojiGameUnavailable`.
- `messages.getGameHighScores`, `messages.getInlineGameHighScores`,
  `messages.setGameScore`, and `messages.setInlineGameScore` validate input and
  then return `MESSAGE_ID_INVALID`; there is no game/score persistence and no
  Bot API games surface.

#### Bots and bot web apps

- `bots.invokeWebViewCustomMethod` validates JSON and persists a pending query
  through `PutWebViewCustomMethodQuery`, then always returns `METHOD_INVALID`;
  no handler consumes or answers those pending queries.
- `bots.sendCustomRequest` returns `METHOD_INVALID`;
  `bots.answerWebhookJSONQuery` returns `QUERY_ID_INVALID`.
- `bots.updateStarRefProgram` returns `BOT_INVALID`; the Star-ref family is
  unregistered (section 1.1).
- `bots.getBotRecommendations` and `bots.getPopularAppBots` return empty user
  catalogs.
- Scoped/localized bot commands and per-user menu buttons are implemented;
  user-targeted command scopes and menu-button overrides require an established
  bot/user relationship (owner, explicit allow-send grant, dialog state, or
  message history), channel peer scopes require the bot to be an active channel
  member and channel `PeerUser` scopes require the target user to be an active
  member of that channel,
  menu-button overrides validate an existing non-deleted target user, are
  bounded per bot (`MaxBotMenuButtonOverridesPerBot`), and have a users FK with
  cascading cleanup (migration `20261203040036_bot_menu_button_overrides_user_fk`);
  Bot API `getChatMenuButton` rejects an unknown `chat_id` with
  `CHAT_ID_INVALID`. Localized scoped command updates skip `updateBotCommands`
  pushes because that update has no language field (clients re-fetch via the
  bumped version). Bot username management, join webviews, guest chat results,
  and approval-webview join flows are unregistered.

#### Account and settings

- Web-browser bot settings are static/no-op: `account.getWebBrowserSettings`
  returns empty settings and the update/delete/toggle handlers do nothing;
  there is no web-browser-bot feature.
- Auto-download, auto-save, authorization TTL/settings, ringtones, wallpapers
  (bounded saved/custom lists), passkeys, and paid-message
  revenue/exceptions/tokens are implemented. Authorization session settings
  persist `encrypted_requests_disabled`, `call_requests_disabled`,
  `unconfirmed`, and per-session TTL (`SessionTTLDays`); expired sessions are
  rejected/pruned, disabled encrypted-chat sessions skip invitations and cannot
  accept secret chats, and disabled call sessions are excluded from incoming
  ring pushes and cannot receive/accept calls. `help.editUserInfo` is
  support-only and persists to `help_support_info` (migration
  `20261203040037_help_support_info`) so `help.getUserInfo` is consistent across
  instances.

#### Messages, search, markup, channels

- `messages.getReplies` implements the channel branch; the non-channel branch
  returns an empty message list.
- `messages.getExtendedMedia` returns empty updates.
- `messages.unpinAllMessages` does not implement Saved Messages `saved_peer_id`
  pin state or forum-topic pin clearing in several branches; those branches
  return a no-op affected history.
- `channels.toggleForum` with `enabled=true, sidebar=true` returns
  `NOT_IMPLEMENTED`; `channel.forum_sidebar` is never emitted. List/tabs forum
  layouts work.
- Monoforum/channel linkage still has explicit `CHANNEL_MONOFORUM_UNSUPPORTED`
  paths.
- Markup parsing remains limited to supported button constructors; game/
  request-peer variants are not parsed.
- Search calendar/positions, chat-photo and global media search, attached
  stickers, rich-message channel read path, email/phone auto-entities, and
  markup-only edits are implemented.

#### Calls and group calls

- `phone.saveDefaultGroupCallJoinAs`, `phone.saveDefaultSendAs`,
  `phone.toggleGroupCallRecord`, `phone.saveCallLog`, `phone.getGroupCallStars`
  (truthful empty donor response), and `messages.deletePhoneCallHistory` are
  implemented. Group-call titles default to the channel title on create and are
  validated to at most 128 runes on create/edit; the optional recording
  `title` and `video_portrait` fields on `phone.toggleGroupCallRecord` are
  validated client hints because canonical `groupCall` has no fields to
  persist or project them.
- `phone.setCallRating` returns empty updates and `phone.saveCallDebug`
  discards the debug JSON by design.
- Starting a scheduled group call fans out online updates and the service
  message but does not deliver a push notification to offline subscribers.
- Group-call messages, encrypted messages, and message deletion are
  unregistered (section 1.1).

#### Payments, Star Gifts, Premium

- `payments.canPurchaseStore` returns false;
  `payments.assignPlayMarketTransaction` returns `STORE_PAYMENT_UNAVAILABLE`;
  Apple IAP is absent and Google Play/App Store receipt verification is not
  implemented.
- `payments.getCurrencyRates` returns only a fixed USD reference rate;
  `payments.getStarsRevenueAdsAccountURL` returns a generic public link; the
  personal-user revenue stats response remains the bounded compatibility stub.
  Channel/bot Stars revenue and exact transaction-by-ID lookups are real.
- `payments.getSavedInfo` / `payments.clearSavedInfo` are truthful empty
  responses for the XTR-only model.
- Channel-side `payments.deleteStarGift` rejects with `STARGIFT_OWNER_INVALID`;
  channel Craft execution is not implemented and `can_craft_at` is advertised
  only for user-owned gifts.
- On-chain marketplace methods fail closed with `STARGIFT_ONCHAIN_UNAVAILABLE`
  unless a `GiftMarket` backend is configured.
- Premium giveaways, multi-user gift codes, `boost_peer`, fiat/store purchases,
  recurring renewal, and external payment providers are not implemented (see
  `docs/premium-stars.md`).
- Gift codes, Stars subscriptions/refunds, Star-ref bots, receipts, refund
  charges, prepaid giveaways, and `withdrawStarGift` are unregistered (section
  1.1).
- Collectible gaps: `.ton` username minting, hosted Fragment UI,
  `fragment_listed_*` / `last_sale_on_fragment` fields, and TON-to-Stars price
  conversion for `sort_by_value` (`docs/collectible-gifts.md`).

#### Wallet and TON

- Local-ledger and on-chain wallet flows, staking, backup/export, TON Connect
  sessions, and onramp are wired as documented.
- `wallet.getExistingWaltBalance` always reports `has_balance=false`;
  `wallet.getGaslessInfo` reports no gasless rail because no fee relayer runs.
- Live-chain NFT owner enumeration needs an indexer
  (`ErrNFTEnumerationUnsupported`); generic `MintNFT`/`TransferNFT` return
  `ErrUnavailable` without a collection-specific signer; live auction
  bid-ladder enumeration needs an indexer.
- TON Connect OAuth `ton_proof` verifies the wallet's session-challenge Ed25519
  signature, not the stock domain-separated `ton-proof-item-v2` digest.
- Paid-message privacy rules are not applied to the custom internal Gram
  transfer path.
- TON widget signing and `.ton` minting/hosted Fragment UI remain
  unimplemented.
- `internal/lottierender` default builds return `ErrUnavailable`; real
  rendering requires `-tags=rlottie`, cgo, and native `librlottie`.

#### Donations, serverless, push, demos, storage

- Donations: `/deposit` returns the raw address (no QR image); the "Support the
  project" flow is not started; native-currency pricing uses
  `manual_usd_rate_micros` (the Chainlink feed column is not read); the manual
  operator-triggered sweep is not implemented (`Wallet.PrivateKeyHex` is unused).
  Reorg/orphan handling is implemented.
- Serverless: isolate pooling is not implemented (one Node process per
  invocation today); default `TELESRV_SERVERLESS_ENGINE=stub` executes no
  JavaScript while `node` engine exists.
- Native APNs sender is implemented; FCM, web push, Bark, and ntfy senders also
  exist.
- Admin storage stats cannot certify unreferenced objects safe to delete because
  the complete media-reference graph is unavailable.
- Wallet Mini App demo `POST /api/payment-intent` returns
  `501 PAYMENTS_BLOCKED`; it is a demo placeholder, not the core Bot API
  invoice implementation.

### 1.3 HTTP Bot API gaps

Supported surface is documented in `docs/bot-api.en.md`. `getUserProfilePhotos`,
`setMessageReaction`, and `inline_message_id` for `editMessageMedia` /
live-location edits are now implemented. Remaining documented gaps:

- **Games**: `sendGame`, `getGameHighScores`, `setGameScore`, etc. (MTProto game
  methods are also stubs).
- **Business-account methods** and `business_connection_id` surfaces (for
  example `sendChatAction` explicitly ignores `business_connection_id`).
- `answerShippingQuery` returns `501 METHOD_NOT_FOUND` by design (XTR-only
  settlement, no shipping flow).
- Only `message`, `edited_message`, and `callback_query` update kinds are
  produced; `allowed_updates` accepts names but only those three ever match
  (`docs/bot-api.en.md`).
- Maximum upload is 25 MiB (Telegram is 50 MB).
- Every other official Bot API method returns `404 METHOD_NOT_FOUND` from the
  route switch (`internal/botapi/server.go`).
- Remaining inline media/file helpers around `getFile` and other official
  families besides the implemented route table are still 404.

---

### 1.4 Optional wiring, deliberate limits, and compatibility responses

Not every `NOT_IMPLEMENTED`/`501` path is a missing feature:

- Many `notImplementedErr()` returns in `internal/rpc` are guarded by
  `r.deps.X == nil` checks and are test/embedding fallbacks. Production wiring
  in `cmd/telesrv/main.go` supplies those dependencies.
- `internal/adminapi` `501 "... not configured"` responses are optional-interface
  assertions; `internal/admin.ReadStore/Service` implements the production
  surface.
- Accounting helpers such as `help.getCdnConfig`, `help.getPassportConfig`,
  `help.getRecentMeUrls`, `help.getPromoData`, and `help.acceptTermsOfService`
  are truthful empty/idempotent responses because no CDN, Passport, referral, or
  TOS update product exists. They are not stubs hiding missing storage.
- `MuteGraph` returns `GRAPH_NOT_AVAILABLE` only when the requested period
  predates recorded notification history; periods covered by history render from
  `notify_setting_events`.
- On-chain gift marketplace methods fail closed only when no `GiftMarket`
  backend is configured; with a configured backend they use the configured
  chain.
- Wallet capabilities are broader than some older docs claim: backup/export,
  TON Connect sessions, and chain sending when `TELESRV_TON_ENABLE` is set are
  implemented; gasless and stock-wallet NFT enumeration remain separate gaps.
- `internal/serverless/doc.go` correctly notes isolate pooling is not
  implemented while `NodeEngine` JavaScript execution exists.

---

### 1.5 Remaining work grouped for future area PRs

No decision is required now. When an area is revisited, the likely PR boundary
and the mechanism/product question to settle first are recorded here.

| Area / candidate PR | Mechanism / finding | Question to settle when revisited |
|---|---|---|
| **Instant View stats** | Instant View would render article pages and emit interaction events (post/context/date/source) for `IvInteractionsGraph`; no IV renderer or telemetry exists, so the graph stays `GRAPH_NOT_AVAILABLE`. | Ship Instant View + telemetry, or keep graph explicitly unavailable? |
| **Live stories** | `stories.startLive` validates then returns `METHOD_INVALID`; live stories need a session tied to RTMP/livestream/group-call and viewer lifecycle/projection. | Attach to existing RTMP/group-call, build a dedicated live-story model, or keep unsupported? |
| **Poll restrictions** | Poll construction rejects `subscribers_only`/`countries_iso2`; enforcement needs subscriber and country eligibility checks on every vote. | Is this a commercial product, and what defines subscriber/country eligibility and privacy? |
| **Games** | Game messages hold game state; bot score writes/read requests need a durable score store and updates; MTProto score methods return `MESSAGE_ID_INVALID` and Bot API has no `sendGame`. | Are games a product goal with a score ledger, update fan-out, and Bot API surface? |
| **Business accounts** | A business connection binds a bot to a user's business account; `business_connection_id` routes bot actions and updates through that connection with ownership/lease rules; partial services exist, methods missing. | Build full connection/lease/revocation and Bot API business methods? |
| **Payments families** | Gift codes redeem ledger value; subscriptions renew idempotently on a worker; Star-ref pays partner commissions; receipts derive from payments; refunds reverse charges; prepaid giveaways reserve Stars; gift withdrawal/display/deposit move ownership. Most methods are unregistered. | Which families to productize, and what pricing/renewal/refund/payout/compliance rules apply? |
| **Passport / secure values / takeout** | Clients encrypt values; server stores opaque encrypted blobs by type and reports verification errors. Takeout grants temporary chunked account export; `invokeWithTakeout` carries the session. | Implement storage/export with what key management, archive format, retention, and legal rules? |
| **History import** | Client initializes import, uploads media, maps old IDs into target chat, and checks progress; server needs durable job lifecycle, dedupe, media validation, abuse limits. | Is import wanted, and with what origins, limits, dedupe, and moderation rules? |
| **Group-call rich messaging** | Call messages target active call participants; encrypted messages carry opaque payloads; delete is call/participant scoped with moderation/retention. Send/delete methods are unregistered. | Support call/encrypted messages with what moderation, retention, and encryption policy? |
| **TON collectible extras & indexers** | Generic NFT writes need collection signers/contracts; lite-server API cannot enumerate owner NFTs or auction bid ladders without an indexer; `.ton` minting needs operator keys/contracts + hosted Fragment UI; OAuth `ton_proof` verifies a session challenge rather than stock-wallet domain-separated digest. | Which signers/contracts/indexers will be operated, and should stock-wallet `ton-proof-item-v2` proofs be accepted? |
| **Donations** | `/deposit` returns a raw address (QR could be bot media); native pricing uses a manual USD rate until Chainlink aggregator reads; sweep signs from per-user deposit wallets to treasury with operator audit; "Support the project" is a separate operator-wallet flow. Reorg handling is done. | Add QR/Chainlink/operator sweep/support flow with what custody and audit policy? |
| **CDN files** | CDN upload methods fetch redirects, bytes/hashes, and re-upload against a `help.getCdnConfig` key list; only meaningful with a CDN storage/serving topology. | Introduce a CDN deployment or keep methods explicitly unsupported? |
| **Serverless pooling** | Node engine runs one Node process per invocation; pooling reuses V8 workers/isolates at the cost of lifecycle/isolation/resource complexity. | Is serverless scale important enough to build a persistent pool with defined isolation/resource limits? |
| **Lottie packaging** | `internal/lottierender` renders only with `-tags=rlottie` + cgo + native `librlottie`; default builds return `ErrUnavailable` for gift posters/craft previews. | Ship native librlottie in deploy builds, add a pure-Go/CI fallback, or keep graceful unavailable? |
| **Bot platform gaps** | `bots.invokeWebViewCustomMethod` stores pending queries but no bot-side answer/update delivery exists; join webviews, guest chat results, bot usernames, and app-bot catalogs need contracts; handlers currently reject or return empty catalogs. | Define bot-side custom-method delivery and which webview/username/app-bot surfaces are in scope. |
| **Auth families** | Phone verification, Firebase PNV, web-token auth, and authorization/QR forms change login/phone-link state and need SMS/Firebase/payment credentials and anti-abuse controls; methods are unregistered. | Support any of these login flows, and with which providers and paid-auth/security UX rules? |
| **Ads / sponsored messages** | Sponsored messages insert into chats with view/click telemetry; ads account URL/personal revenue require an ads backend. Methods are unregistered or compatibility stubs. | Build ads/sponsored product and revenue accounting, or keep explicit stubs? |
| **Stats rollup optimization** | Daily rollups serve complete aligned periods for additive metrics/notifications/languages/actors; distinct-across-days, cohort, top-poster, and recent lists need per-user identity sets/live cohort counters and still use bounded direct queries. | Are large-channel scale requirements enough to add per-user/event rollup tables? |
| **Explicit non-goals (Stage 4)** | `test.*` is test-server-only; shipping assumes a shipping flow absent from XTR-only settlement; Play/App Store/Apple IAP need verifiable receipts/client purchase flow; SMS jobs are a separate marketplace/legal surface; web-browser bot settings and ads revenue have no product; generic TON writes lack collection signers. | Confirm these stay explicit non-goals unless a specific product design is approved. |

---

## 2. Channel statistics parity plan

Scope: bring the Telegram channel/supergroup statistics surface to full parity,
covering all fields of `stats.broadcastStats`, `stats.megagroupStats`,
`stats.messageStats`, `stats.storyStats`, `stats.pollStats`, public-forwards
pagination, graph rendering, dark theme, and `stats.loadAsyncGraph` zoom/async
tokens.

### 2.1 Original implementation snapshot (superseded by progress update and matrix)

The RPC surface is registered in `internal/rpc/stats.go` (`registerStats`):
`stats.getBroadcastStats`, `stats.getMegagroupStats`,
`stats.getMessageStats`, `stats.getMessagePublicForwards`,
`stats.loadAsyncGraph`, `stats.getStoryStats`, `stats.getStoryPublicForwards`,
and `stats.getPollStats`. Public-forwards pagination is implemented in both
stores. The baseline below is kept for historical context; current status is
recorded in the progress update and section 2.2 status notes. Remaining gap:
`IvInteractionsGraph` is `GRAPH_NOT_AVAILABLE` pending Instant View telemetry,
and distinct/cohort/top-poster/recent period metrics intentionally use bounded
direct queries rather than exhaustive rollups.

- **Fixed period / ignored flags**: `statsPeriod()` always returns the last
  7 days; `domain.MaxChannelStatsDays` is 31. The TL requests only carry
  `dark`, `channel`/`peer`, and message/story IDs; period/zoom semantics are
  driven by graph tokens in official clients. `dark` is ignored entirely.
- **Graphs**: `statsGraph` only emits a `{columns, types: line, names, colors}`
  line chart. There is no bar/stacked-bar/pie support, no dark palette, no
  `StatsGraph.zoom_token`, and `stats.loadAsyncGraph` always returns
  `StatsGraphError{"GRAPH_INVALID_RELOAD"}` (`stats.go:154-159`), ignoring the
  token and optional `X` zoom value.
- **Broadcast channel gaps** (`tgBroadcastStats`, `stats.go:260-327`):
  - Present: `Period`, `Followers`, `ViewsPerPost`, `SharesPerPost`,
    `ReactionsPerPost`, `GrowthGraph` (line), `FollowersGraph` (line),
    `InteractionsGraph` (views + shares line), `ReactionsByEmotionGraph`
    (actually per-emoji series), `RecentPostsInteractions` (messages only).
  - Hard-coded zero: `ViewsPerStory`, `SharesPerStory`, `ReactionsPerStory`,
    `EnabledNotifications`.
  - `GRAPH_NOT_AVAILABLE`: `MuteGraph`, `TopHoursGraph`,
    `IvInteractionsGraph`, `ViewsBySourceGraph`, `NewFollowersBySourceGraph`,
    `LanguagesGraph`, `StoryInteractionsGraph`,
    `StoryReactionsByEmotionGraph`.
  - `RecentPostsInteractions` never includes `PostInteractionCountersStory`.
- **Megagroup gaps** (`tgMegagroupStats`, `stats.go:365-405`):
  - Present: `Period`, `Members`, `Messages`, `Viewers`, `Posters`,
    `GrowthGraph`, `MembersGraph`, `MessagesGraph` (single line, not stacked
    by message type), `TopPosters`, `Users` (hydrated for top posters only).
  - Empty lists: `TopAdmins`, `TopInviters`.
  - `GRAPH_NOT_AVAILABLE`: `NewMembersBySourceGraph`, `LanguagesGraph`,
    `ActionsGraph`, `TopHoursGraph`, `WeekdaysGraph`.
- **Message/story/poll stats**:
  - `getMessageStats` builds an event-time views graph from
    `channel_message_viewers.viewed_at` and a reaction graph from
    `reaction_date`, but reactions are grouped by individual emoji/custom
    emoji rather than the client's emotion buckets.
  - `getStoryStats` returns two-point snapshot graphs built from current
    `story.Views`; `ViewsGraph` has no shares series, and reactions are current
    totals rather than event-time history.
  - `getPollStats` returns a two-point snapshot of current total voters; it does
    not use `poll_votes.vote_date`.
- **Existing store/model issues**
  (`internal/domain/stats.go`, `internal/store/postgres/channel_stats.go`,
  `internal/store/memory/channel_stats.go`):
  - Channel-level reaction days group reactions by `channel_messages.message_date`
    instead of `channel_message_reactions.reaction_date`, so the graph is
    attributed to post dates rather than reaction event dates.
  - Members are read from the current `channel_members` row (joined/left
    scanned in Go in Postgres) and membership history is lost when a member
    leaves/rejoins because `joined_at`/`left_at` are overwritten; there is no
    join source attribution.
  - `channel_message_viewers` stores one row per
    `(channel, message, viewer)` (first-time view only); `views_count` increments
    only on first-time insert. There is no view source (`views by source`
    impossible today) and no repeated-view event history.
  - `channel_members` has `inviter_user_id` for current members only; there is
    no source/invite-link attribution and no historical inviter ledger.
  - No per-user language is persisted (`initConnection`/client-session
    `LangCode` exists only in context/auth metadata); there is no language
    aggregation.
  - `notify_settings` persists peer/category/global notification settings but
    has no history or batch aggregate query for muted/enabled notification
    percentages.
  - `stories` / `story_views` have view `date` and `reaction`, but
    `StoryStore.SetReaction` overwrites `story_views.date` on a reaction change,
    so original view dates and reaction dates are conflated; there is no
    per-story stats query.
  - `poll_votes` has `vote_date` and is indexed by `(poll_id, user_id)` only;
    there is no stats query and no vote-event history (re-votes overwrite the
    row/date).
  - `channel_admin_log_events` already records joins/leaves/invites/bans/kicks,
    message edits/deletes, and actor/event dates, which can supply historical
    membership, top-admins, actions graph, and top-inviters data; indexes and
    retention coverage for the stats horizon must be verified/added.
  - Queries are ad-hoc scans/correlated subqueries; there is no daily rollup
    table/worker for bounded long-range or zoom queries.

### 2.2 Field-by-field parity matrix

Stage labels map to the slices in section 2.4: **A** = Stats-A (existing data
and graph infrastructure), **B** = Stats-B (attribution, schema, rollups),
**C** = Stats-C (product-dependent/polish).

> **Stats-A status (2026-12-16)**: Stage-A rows below are implemented from the
> existing tables, with memory and PostgreSQL store parity and focused tests:
> graph shapes/dark palettes/golden JSON, signed zoom tokens +
> `stats.loadAsyncGraph`, event-time reaction/share/view buckets, emotion
> mapping, broadcast story fields and notifications, megagroup admin-log
> actions/top admins/inviters/hours/weekdays/stacked message kinds and user
> hydration, message emotion buckets, story event-time buckets, and poll
> vote-date series. Values noted as "best effort" still use existing rows
> (`poll_votes` overwrites on re-vote; `EnabledNotifications` is current state
> without history; memory notification overrides need
> `AttachNotifySettingsStore` for explicit mute resolution). Stats-B slices
> (2026-12-16) persist normalized aggregate user language (`users.language_code`,
> migration `20261203040021`) and populate `LanguagesGraph` for
> broadcast/megagroup from active members (unknown bucket for never-observed
> languages), and separate story reaction dates from original view dates
> (`story_views.reaction_date`, migration `20261203040022`; legacy reacted rows
> backfilled from the shared date), and record join sources in
> `channel_member_events` (migration `20261203040023`) so broadcast
> `NewFollowersBySourceGraph` and megagroup `NewMembersBySourceGraph` render
> event-time stacked bars (legacy rows stay in the honest `unknown` bucket).
> Membership leave/kick/ban exits and admin-promotion joins are now recorded in
> the same ledger (migration `20261203040025_channel_member_exit_events`;
> existing rows with `left_at` backfill only their final inactive interval), and
> stats replay the ledger for exact member snapshots and daily new-member
> buckets instead of overwritten `channel_members` intervals. Notification mute
> events are recorded in `notify_setting_events` (migration
> `20261203040026_notify_setting_events`) with a legacy snapshot/history-start
> marker, and broadcast `MuteGraph` renders daily muted active-member counts
> (returning `GRAPH_NOT_AVAILABLE` for periods predating legacy history).
> View rows now record `source_kind` (migration `20261203040027`; legacy rows and
> protocol requests without a derivable source stay in the honest `unknown`
> bucket), and broadcast `ViewsBySourceGraph` renders event-time stacked bars
> from those rows. Poll vote actions are recorded in `poll_vote_events`
> (migration `20261203040028`; existing rows backfill the latest stored
> `vote_date`), so `stats.getPollStats` shows event-day vote activity instead
> of only the current vote snapshot. Async graph reloads now use a shared
> bounded-TTL cache (`stats_graph_cache`, migration `20261203040029`) with
> ownership revalidation before hits and retention-worker cleanup, and the
> signing secret is configurable via `TELESRV_STATS_TOKEN_SECRET` for
> multi-instance token validation. Daily rollups (`channel_stats_daily`,
> migration `20261203040030`) are written by a lease-protected worker/backfill
> path and overlaid for complete UTC-day buckets in both stores; fully-covered
> day-aligned PostgreSQL reads skip direct day-bucket queries, and fully-covered
> current+previous aligned periods also serve additive period aggregates,
> notification snapshots, and complete `TopAdmins`/`TopInviters` actor counters
> from rollups while skipping reaction-total, notification-history/state, and
> actor-list queries. Stats-only retention is bounded by
> `TELESRV_STATS_RETENTION` (default 90 days) for old rollups, expired rollup
> leases, and poll vote events; product source tables are intentionally left to
> their owning feature retention rules. `EnabledNotifications` now replays
> notification-change events at the period-end boundary when history covers the
> period, with historical rollup snapshots and a current-state fallback only for
> periods predating history. `TopInviters` is derived from the durable join
> ledger. Migration `20261203040031_channel_stats_event_indexes` adds the
> remaining event-date indexes for bounded reaction/story scans and poll
> vote-event retention. Remaining Stage-B/C rows stay open: product-gated IV
> telemetry and remaining cohort/distinct/top/recent period queries.

#### `stats.broadcastStats`

| TL field | Current | Required for parity | Stage |
|---|---|---|---|
| `Period` | Fixed 7-day half-open UTC window with equal-length previous period and bounded 31-day domain horizon; zoomed reloads resolve to a bounded day | Client-compatible period/zoom semantics with bounded max horizon; previous period equal length | A (implemented 2026-12-16) |
| `Followers` | Current/previous active snapshots replayed from `channel_member_events` (legacy rows backfill final interval; earlier pre-ledger churn unknown); additive Members period values are rollup-backed when aligned coverage exists | Exact boundary snapshots from join/leave event history | B (implemented 2026-12-16) |
| `ViewsPerPost` / `SharesPerPost` / `ReactionsPerPost` | Present from event-time/cohort definitions (reactions event-dated, public-channel share forwards, equal previous period); ReactionsPerPost is also served from aligned rollups when covered | Correct event-time/cohort definitions, public shares, previous period | A (implemented 2026-12-16) |
| `ViewsPerStory` / `SharesPerStory` / `ReactionsPerStory` | Current/previous averages from channel stories, views/reactions on story cohorts, public repost stories, and public message story forwards | Aggregate channel stories over current/previous period from `stories`, `story_views`, story shares/reposts | A/B (implemented 2026-12-16) |
| `EnabledNotifications` | Present from active-member snapshots; when notification history covers the period, active members' effective peer/category mute state is replayed at the period-end boundary (historical rollup days snapshot it); periods predating history fall back to current-state notify settings | Active members with effective notifications enabled (resolve peer/category/global notify defaults) | A/B (historical event replay + rollup snapshot implemented 2026-12-16; pre-history fallback documented) |
| `GrowthGraph` / `FollowersGraph` | Line graphs from event-replayed daily active member counts and daily join events | Joins/leaves per day, correct relative follower growth | B (implemented 2026-12-16) |
| `MuteGraph` | Line graph of daily muted active-member counts replayed from `notify_setting_events` at day-end boundaries; unavailable when the period predates legacy notification history | Muted share/count per day from notification-state snapshots/events | B (implemented 2026-12-16) |
| `TopHoursGraph` | Bar graph of UTC hourly activity (view hours for broadcast channels, message hours for megagroups), rollup-backed for covered aligned periods | Activity distribution by hour (defined activity metric) | A (implemented 2026-12-16) |
| `InteractionsGraph` | Line series for views, shares, and reactions | Full interactions series (views, shares, reactions; client graph shape) | A (implemented 2026-12-16) |
| `IvInteractionsGraph` | `GRAPH_NOT_AVAILABLE` | Requires Instant View telemetry; instrument if IV product exists, otherwise keep explicit unavailable (do not fabricate) | C / product decision |
| `ViewsBySourceGraph` | Event-time stacked bar of daily first-time views by persisted `channel_message_viewers.source_kind` (RPC requests without a derivable source record the honest `unknown` bucket; legacy rows backfilled to unknown) | View source attribution plus per-day/source counts | B (implemented 2026-12-16) |
| `NewFollowersBySourceGraph` | Event-time stacked bar from `channel_member_events` join sources (search, invite link, join request, admin add, other/unknown; legacy rows backfilled as unknown) | Join source attribution (search, invite link, join request, admin add/import, other/unknown) | B (implemented 2026-12-16) |
| `LanguagesGraph` | Active-member language pie from persisted normalized `users.language_code`, with `unknown` for never-observed/invalid languages | Persisted normalized user language, aggregated over active members | B (implemented 2026-12-16) |
| `ReactionsByEmotionGraph` | Stacked bar positive/negative/other emotion buckets over event dates | Official emotion buckets (positive/negative/other mapping) over event dates | A (implemented 2026-12-16) |
| `StoryInteractionsGraph` | Line series for event-time story views and shares (public reposts + public message story forwards) | Story views + shares per day | A/B (implemented 2026-12-16) |
| `StoryReactionsByEmotionGraph` | Stacked emotion buckets from separated story reaction dates | Story reactions grouped by emotion, event-time | A/B (implemented 2026-12-16) |
| `RecentPostsInteractions` | Merged recent message and story interaction counters sorted by date | Include `PostInteractionCountersStory` for recent stories plus messages | A (implemented 2026-12-16) |

#### `stats.megagroupStats`

| TL field | Current | Required for parity | Stage |
|---|---|---|---|
| `Members` / `Messages` / `Viewers` / `Posters` | Members current/previous snapshots replayed from `channel_member_events`; messages/viewers/posters from event rows | Exact current/previous-period snapshots, event-time counts | B (implemented 2026-12-16) |
| `GrowthGraph` / `MembersGraph` | Line graphs from event-replayed daily active member counts and daily join events | Joins/leaves per day with correct relative/absolute values | B (implemented 2026-12-16) |
| `NewMembersBySourceGraph` | Event-time stacked bar from `channel_member_events` join sources (legacy rows in unknown) | Join source attribution/event ledger | B (implemented 2026-12-16) |
| `LanguagesGraph` | Active-member language pie from persisted normalized `users.language_code`, with `unknown` for never-observed/invalid languages | Persisted language aggregation | B (implemented 2026-12-16) |
| `MessagesGraph` | Stacked bar by message type (text, media categories, poll/story/sticker, service/action) | Stacked bar by message type (text, media category, service/action; existing `channel_message_media`/media JSON) | A (implemented 2026-12-16) |
| `ActionsGraph` | Stacked bar of daily deleted/edited messages and blocked/kicked users from `channel_admin_log_events` (indexed by channel/date/actor/type) | Deleted/edited messages and blocked/kicked users per day from admin log or stats events | A/B (implemented 2026-12-16) |
| `TopHoursGraph` / `WeekdaysGraph` | Bar graphs of UTC message activity by hour and weekday, rollup-backed for covered aligned periods | Activity by hour and weekday (defined event metric) | A (implemented 2026-12-16) |
| `TopPosters` | Bounded top N by messages with UTF-8 character average | Keep; ensure UTF-8 char average and bounded top N | A (implemented 2026-12-16) |
| `TopAdmins` | Deleted/kicked/banned counts per admin over period from indexed admin-log actor/events; complete per-day actor counters are also materialized in rollups and aggregated for covered aligned periods | Deleted/kicked/banned counts per admin over period from admin-log actor/events | A/B (implemented 2026-12-16) |
| `TopInviters` | Invitations per inviter over period from durable `channel_member_events` join ledger (admin adds, invite-link creators, join-request creators; self-joins excluded); complete per-day counters are rollup-backed for covered aligned periods | Invitations per inviter over period from join/invite event history | A/B (implemented 2026-12-16) |
| `Users` | Hydrated for all referenced posters, admins, and inviters | Hydrate all referenced users (posters, admins, inviters) | A (implemented 2026-12-16) |

#### Message, story, poll stats

| Method/field | Current | Required for parity | Stage |
|---|---|---|---|
| `stats.getMessageStats` `ViewsGraph` | Event-time viewer rows (unique first-time viewers) with bounded day buckets | Defined view metric with event-time day buckets and per-message semantics | A (implemented 2026-12-16) |
| `stats.getMessageStats` `ReactionsByEmotionGraph` | Stacked emotion-bucketed event-time series from event-dated reactions | Emotion-bucketed event-time series | A (implemented 2026-12-16) |
| `stats.getStoryStats` `ViewsGraph` | Event-time view days from the preserved `story_views.date` plus story/message shares (two-point fallback only when a lightweight story store has no view rows) | Event-time views and shares per day | A/B (view dates preserved 2026-12-16) |
| `stats.getStoryStats` `ReactionsByEmotionGraph` | Event-time reactions from separated `story_views.reaction_date`, emotion-bucketed per day (fallback snapshot only without view rows) | Event-time reactions grouped by emotion; preserve reaction event date | B (implemented 2026-12-16) |
| `stats.getPollStats` `VotesGraph` | Event-time daily series from durable `poll_vote_events`; every accepted vote submission (including re-votes) counts on its UTC event day, retractions are recorded but not counted; legacy rows backfilled from latest stored `vote_date` | Votes over time from durable vote-event history | B (implemented 2026-12-16) |
| `stats.getMessagePublicForwards` | Implemented with `cmf1` cursor | Keep; verify parity edge cases | done |
| `stats.getStoryPublicForwards` | Implemented (story/message forwards merged with stable cursors) | Keep; ensure story forward counts/series align | A (implemented 2026-12-16) |

#### Graph/model infrastructure

| Item | Current | Required | Stage |
|---|---|---|---|
| Graph JSON emitter | Line, bar, stacked bar, and pie/percentage-area shapes matching official client expectations; deterministic golden fixtures | Line, bar, stacked bar, pie shapes matching official client expectations; deterministic golden fixtures | A (implemented 2026-12-16) |
| Dark theme | Light/dark palette selection based on the `dark` flag and signed token bit | Palette selection based on `dark` flag | A (implemented 2026-12-16) |
| `loadAsyncGraph` / `zoom_token` | Signed/bounded token encoding query parameters + zoom `X`, ownership/channel checks on every load, and a shared bounded-TTL `stats_graph_cache` result cache (`TELESRV_STATS_TOKEN_SECRET` enables cross-instance token validation; expired entries reclaimed by retention) | Signed/bounded token, validated ownership, DB-backed bounded cache; `statsGraphAsync` only if generation becomes asynchronous | B (implemented 2026-12-16) |
| Period/zoom bounds | Official fixed 7-day window with equal previous period; max 31-day domain horizon; signed/expiring zoom tokens bound reloads to one UTC day and reject out-of-range/tampered/foreign/expired loads | Client-compatible period/zoom with bounded horizon and query budgets | A/B (implemented 2026-12-16) |
| Large-channel scaling | Complete UTC-day buckets are served from `channel_stats_daily` rollups written by a lease-protected worker/explicit backfill; fully-covered day-aligned PostgreSQL periods skip direct day-bucket queries, and fully-covered current+previous aligned periods serve additive period aggregates (`Members`, `Messages`, `ReactionsPerPost`), the rollup notification snapshot, and complete `TopAdmins`/`TopInviters` actor counters from both stores while skipping reaction-total, notification-history metadata, notification-state, actor-list, and (when snapshot+mute metadata are complete) membership-replay queries, with languages aggregated from the active ledger in SQL (verified by query-count delta). Distinct/cohort period metrics, top-poster/recent lists, and partial boundary days still run bounded direct queries | Remaining cohort/distinct/top-poster/recent period-level metrics and broader large-channel load/query budgets | B (day + additive/actor-period fast path implemented 2026-12-16; partial) |
| Retention/backfill | Explicit `RefreshChannelStatsRollups` backfill + worker refresh of recent days; async graph cache cleanup wired; `TELESRV_STATS_RETENTION` (`62d..365d`, default 90 days) drives bounded retention-worker cleanup of old `channel_stats_daily` rollups, expired `channel_stats_rollup_leases`, and old `poll_vote_events`; product source tables remain under owning feature retention rules | Stats-only horizon and safe bounded pruning (backfill API and cleanup implemented 2026-12-16) | B/C (implemented 2026-12-16) |

### 2.3 Required data model and telemetry changes (Stats-B)

Proposed additive schema (choose exact names at implementation; do not reuse
migration 0123; current working-tree migrations reach
`20261203040018_*`, so pick the next available sequence after rebasing):

1. **User language**
   - Persist normalized language on users (`users.language_code` plus
     `language_updated_at`, or a small `user_language` table).
   - Populate from `initConnection`/client-session metadata (`lang_code`, fallback
     `system_lang_code`) on authenticated RPC/session observation; normalize
     (`en`, `ru`, ...), keep `unknown` when absent.
   - Aggregate only; never expose individual language/mute attribution.

2. **Membership and join-source event ledger**
   - Add `channel_member_events` (or equivalent) with `(channel_id, user_id,
     event_type, event_date, source_kind, invite_hash, inviter_user_id)`,
     indexed by `(channel_id, event_date, event_type)`,
     `(channel_id, source_kind, event_date)`, and
     `(channel_id, inviter_user_id, event_date)`.
   - Record join/leave/kick/ban/rejoin events with source classification at all
     join paths: public/search join, invite-link export/import, join-request
     approval, admin invite/add, membership import, and other/unknown.
   - Backfill as far as possible from `channel_members` and
     `channel_admin_log_events`; mark un-attributed historical rows `unknown`
     (do not infer wrong sources). `channel_members.inviter_user_id` remains
     useful for current state but is insufficient after leave/rejoin.

3. **View source attribution and view event semantics**
   - Decide and document the view metric (the current implementation records
     unique first-time viewers per message and increments `views_count` only
     once per viewer/message). Preserve compatibility with existing
     `messages.getMessagesViews` counters.
   - Add source classification to view records: either extend
     `channel_message_viewers` with `source`/`viewed_at` plus a bounded daily
     rollup, or add `channel_message_view_events` keyed by
     `(channel_id, message_id, viewer_user_id, source, day)` / event row with
     retention.
   - Carry a protocol-neutral source through
     `domain.ChannelMessageViewsRequest` from `messages.getMessagesViews` call
     sites (channel history, feed/search, public preview, forwarded message,
     story forward, etc.); default `other`/`unknown` when not derivable.
   - Only attribute the first/recorded view if maintaining unique-view
     semantics; if full views-by-source needs repeat views, record repeated-view
     events with explicit bounds.

4. **Notification/mute state history**
   - Current `notify_settings` resolution gives enabled-notification state for
     active members; add a batch store query that joins active members with
     peer/category/global defaults and counts muted vs enabled.
   - For `MuteGraph` time series, add either daily snapshot rollups per channel
     or notification-change events from `account.updateNotifySettings`
     (including category/global scope changes affecting many channels) and
     replay them into day buckets. Define whether `EnabledNotifications` uses
     active members with `MuteUntil` in the future or silent settings.
   - Status (2026-12-16): notification history is recorded in
     `notify_setting_events`; `MuteGraph` and `EnabledNotifications` replay
     event-time mute state at day/period boundaries (`MuteUntil` expiry), and
     rollup days carry the resolved mute-history flag plus historical
     `EnabledNotifications` snapshot. Periods before history coverage remain
     explicitly marked incomplete for mute history and use the documented
     current-state fallback for `EnabledNotifications`.

5. **Story event dates and shares**
   - Separate view date from reaction date: stop overwriting
     `story_views.date` on `SetReaction`; add `reaction_date` (or a
     `story_reaction_events` table) and preserve `view_date`/`date` for views.
   - Add story stats store queries over `stories` + `story_views` by owner/date
     and reaction emotion; index `(owner_peer_type, owner_peer_id, date)` and
     reaction date.
   - Count story shares/reposts from public repost stories (`fwd_from` story
     source) and public message forwards; reuse the existing public-forwards
     predicates and add a date index.

6. **Poll stats**
   - Add `(poll_id, vote_date)` index on `poll_votes`.
   - Implement a stats query in `PollStore` (or channel/message store) that
     aggregates votes per day and exposes current/previous totals.
   - Decide re-vote semantics: if `poll_votes` overwrite semantics are
     acceptable, use the current row's latest `vote_date`; for true vote-event
     history add `poll_vote_events` or a vote counter table. Document the choice
     and implement the TL `VotesGraph` accordingly.

7. **Admin-log based actions and top admins**
   - Verify `channel_admin_log_events` retention covers the stats horizon.
   - Add index `(channel_id, event_date, actor_user_id, event_type)`.
   - Derive `ActionsGraph` from delete/edit/ban/kick event types and
     `TopAdmins` from actor counts; derive `TopInviters` from invite/join events
     where actor is inviter, with the member-event ledger preferred for exact
     source/inviter history.
   - Keep a stats-events fallback if admin-log retention can be pruned.

8. **Daily rollups and worker**
   - Add `channel_stats_daily` (per channel/day: active members, joins, leaves,
     muted count, messages, viewers, posters, views, shares, reactions,
     story views/shares/reactions, etc.) plus dimension tables/rows for
     source/language/reaction-emotion/message-type/hour/weekday/actions.
     Status (2026-12-16): `channel_stats_daily` stores the full
     `ChannelStatsDay` JSON snapshot (including source/kind/reaction-emotion
     arrays) plus the 24-slot activity histogram; lease rows live in
     `channel_stats_rollup_leases`.
   - Populate incrementally by a bounded stats worker and lazily/backfill for
     existing channels; idempotent upserts keyed by `(channel_id, day, ...)`.
     Status: worker refreshes recent complete days for a bounded channel page;
     `RefreshChannelStatsRollups` provides explicit historical backfill.
   - Use distributed locking/lease protection for multiple instances; cache
     graph responses/tokens with bounded TTL.
     Status: lease protection and shared `stats_graph_cache` are implemented;
     retention-worker cleanup bounds old rollups, expired leases, and poll vote
     events via `TELESRV_STATS_RETENTION` while source product tables stay under
     their owning retention rules.
   - Make queries read rollups for ranges beyond the ad-hoc bounded window;
     retain direct queries for small windows/tests to compare parity.
     Status: complete UTC-day buckets overlay from rollups; fully-covered
     day-aligned PostgreSQL periods skip day-bucket queries, and fully-covered
     current+previous aligned periods serve additive period aggregates and the
     notification snapshot from rollups while skipping reaction-total and
     notification-history/state queries. Distinct/cohort period metrics, top
     and recent lists, and partial boundary days remain direct.

9. **Graph/Zoom infrastructure**
   - Move graph building out of ad hoc RPC helpers into a typed emitter
     (line/bar/stacked/pie) with dark palette and deterministic keys/colors.
   - Implement `StatsGraph.zoom_token` and `stats.loadAsyncGraph` with signed
     bounded tokens carrying channel/params/period/zoom; validate channel
     access again on load and return `statsGraphError` for invalid/expired/
     foreign tokens.
   - Add golden JSON tests against the exact shapes consumed by
     TDesktop/Android (do not assume the current `columns/types/names/colors`
     line shape is sufficient).

### 2.4 Staged delivery slices

#### Stats-A - Existing-data parity and graph infrastructure (Stage 2 early; ~1-2 weeks)

**Status**: implemented (2026-12-16); see progress update and section 2.2.

Can implement? **Yes. Should implement? Yes** - high user visibility on real
clients, mostly derivable from existing tables, low policy risk.

- Graph emitter: line/bar/stacked/pie, dark palette, golden JSON fixtures;
  bounded zoom token + `loadAsyncGraph` over current on-demand queries.
- Fix channel-level stats correctness: use `reaction_date` for reaction days;
  fix period previous-range boundaries and view/unique semantics; create
  reaction-emotion mapping used by message/channel/story graphs.
- Broadcast existing-data fields: `EnabledNotifications` from notify settings,
  `TopHoursGraph`, `InteractionsGraph` series, story per-post metrics and
  story interactions/reactions from existing `stories`/`story_views`,
  `RecentPostsInteractions` including stories.
- Megagroup existing-data fields: `MessagesGraph` stacked by media/action type,
  `ActionsGraph` and `TopAdmins`/`TopInviters` from `channel_admin_log_events`
  (+ new index), `TopHoursGraph`/`WeekdaysGraph`, hydrate all referenced users.
- Message stats emotion grouping; poll stats from existing `poll_votes.vote_date`;
  story stats event-time best effort from existing rows (full story reaction
  date correctness in Stats-B).
- Add memory+Postgres store methods, integration tests, query-count bounds, and
  update the parity matrix/progress note.
- Leave explicitly `GRAPH_NOT_AVAILABLE` (not fake zeros): source attribution
  graphs, language, mute history, IV if IV not implemented; document in tests.

**Acceptance**: fixture tests for broadcast/megagroup/message/story/poll cover
all Stage-A fields; `loadAsyncGraph` token round-trip/zoom/denial tests pass;
no incorrect attribution of reactions to post dates; queries bounded by
`dbtrace` tests.

#### Stats-B - Attribution, schema, historical truth, rollups (Stage 2 late / Stage 3 early; ~2-4 weeks)

Can implement? **Yes, with schema + write-path work. Should implement? Yes for
"full parity"** - required for source, language, mute, exact membership history,
story event-time, and large-range zoom.

- Add migrations/domain/store changes from section 2.3: user language,
  member join/leave/source event ledger, view source/event semantics,
  notification/mute history, story view/reaction date separation, poll index/
  semantics, admin-log index/retention verification.
- Wire all write paths and backfill/unknown handling; no fabricated
  attribution for historical data.
- Implement `ViewsBySourceGraph`, `NewFollowersBySourceGraph`,
  `NewMembersBySourceGraph`, `LanguagesGraph`, `MuteGraph`, exact
  `Followers`/`Members` history, exact `TopInviters`/actions when admin log is
  insufficient.
- Add daily rollup tables + stats worker/backfill/cache and distributed
  locking; route long-range/zoom queries through rollups.
- Privacy review: aggregated dimensions only, admin-only stats access,
  no per-user source/language reporting.

**Acceptance**: migration up/down tests; Postgres integration tests for
attribution and rollups plus memory parity; historical backfill leaves unknown
buckets honest; rollup worker idempotent/restart-safe and query budgets stable;
all previously unavailable graphs have real data when inputs exist.

#### Stats-C - Product-dependent and polish parity (Stage 3; ~1-2 weeks + product decision)

Can implement? **Yes, with scope decisions. Should implement? Implement
infrastructure always; IV only if Instant View product exists.**

- `IvInteractionsGraph`: define/instrument Instant View interaction telemetry
  (channel/post context, event date, source) if IV exists; otherwise keep
  documented `GRAPH_NOT_AVAILABLE`/explicit empty contract and do not claim
  parity for a feature the server does not offer.
- Full period/zoom behavior verified against current TDesktop/Android clients;
  async graph caching across instances (shared bounded-TTL cache implemented
  2026-12-16; `statsGraphAsync` still unused because generation is synchronous);
  dark/light JSON fixtures; chart interaction/zoom edge cases.
- Story/poll edge cases (public story repost counts, reaction changes,
  revote history if required), rollup retention/cleanup, multi-instance
  backfills, large-channel load tests.
- Update client-facing compatibility docs/new stats doc and metrics.

### 2.5 Risks and semantic decisions to lock before coding

- **View semantics**: current `channel_message_viewers` + `views_count`
  represent unique first-time viewers, not repeat views. Decide whether
  parity expects Telegram's view-count semantics and whether to preserve
  existing counters or introduce an event ledger; document migration impact.
- **Reaction emotion mapping**: define the exact emoji/custom-emoji -> emotion
  bucket table used by official clients (positive/negative/other) and test
  `ReactionsByEmotionGraph` for channels, messages, and stories.
- **Period/zoom/timezone**: define default period, max horizon, UTC day
  buckets, previous-period boundaries, and what `loadAsyncGraph X` means; keep
  bounds and query budgets independent of client-supplied values.
- **Honesty for historical unknown data**: source/language/mute before
  telemetry is collected must be reported as `unknown`/unavailable, not zeros
  disguised as facts. Once rollups exist, backfill only where evidence exists.
- **Admin log completeness**: `channel_admin_log_events` may omit events from
  older data or future retention pruning; verify all join/leave/ban/kick/edit/
  delete paths write events and either retain logs for the stats horizon or
  mirror needed counters into stats event/rollup tables.
- **Privacy**: language, mute, source, and inviter dimensions are aggregates
  and must remain admin/owner-only; do not expose per-user fact lists through
  stats responses.
- **Performance**: avoid O(members) work in RPC handlers and unbounded
  correlated scans; require indexes, day/dimension rollups, query-count tests,
  and async/cached graph generation for large channels.
- **Client JSON contract**: current graph JSON shape is unverified against
  official clients beyond line charts; build golden fixtures for each graph
  type and test decode/rendering expectations before shipping.

### 2.6 Definition of done for full parity

- Every field in `StatsBroadcastStats` and `StatsMegagroupStats` is populated
  from real event/rollup data; `GRAPH_NOT_AVAILABLE` remains only for a
  deliberately documented product-gated dimension (currently IV if no Instant
  View product).
- `getMessageStats`, `getStoryStats`, and `getPollStats` return event-time
  series (views, shares, reactions, votes) with emotion bucketing and correct
  UTC periods.
- `getMessagePublicForwards` and `getStoryPublicForwards` remain correct and
  paginate stably; story/message counts are reflected in interaction counters.
- `dark` changes graph colors; zoom tokens + `loadAsyncGraph` work for
  valid/expired/foreign tokens and are multi-instance safe.
- Memory and PostgreSQL stores match on fixtures; integration tests cover
  joins/leaves/rejoins, sources, views/sources, reactions by date/emotion,
  languages, notify/mute states, stories/shares, polls/revotes, actions/top
  admins/inviters, and period boundaries; query budgets and retention cleanup
  are tested.

---

## 3. Feasibility and value assessment

### 3.1 Criteria

| Factor | Meaning |
|---|---|
| User value | Does a real Telegram Desktop/Android/iOS client or bot use it in a normal flow? |
| Protocol value | Does it remove noisy `NOT_IMPLEMENTED` traces or fill a coherent TL family? |
| Dependency readiness | Are data models, stores, migrations, and service interfaces already present? |
| Risk | Money movement, auth/crypto, abuse potential, client compatibility, schema churn |
| Effort | S: under 1 day, M: 2-5 days, L: 1-3 weeks, XL: more than 3 weeks (rough order) |

### 3.2 Recommendations summary

- **Can and should be done early**: unwired handlers with existing services,
  small persistence gaps, documented client-visible stubs, and Bot API helper
  methods with existing gateway primitives.
- **Can be done with medium work**: story albums, poll collaboration/quiz media,
  search calendar/positions, account settings persistence, Bot API inline
  media/profile photos/reactions, wallet/TON proof and indexer work, donations
  QR/reorg handling.
- **Large product/compliance areas**: games, business accounts, gift codes and
  Stars subscriptions, Passport/takeout, history import, group-call messaging,
  APNs, serverless pooling, native Lottie packaging.
- **Should stay unimplemented or be explicit non-goals**: `test.*`, shipping
  query in the XTR-only model, fake Apple/Google store receipt acceptance,
  SMS-jobs marketplace by default, generic TON NFT mint/transfer without a
  deployment signer, `.ton` username minting unless product decides, ads
  account URL / personal revenue stubs until the underlying products exist,
  web-browser-bot settings unless that feature is productized.

---

## 4. Staged implementation plan

> **Status note (2026-12-16):** Stage 0, Stage 1, and the implementable Stage 2
> slices are implemented. The remaining items in the tables below are documented
> in section 1.5 as future area-by-area PR candidates; they are not active work
> and require no decision until their area is picked up.

### Stage 0 - Guardrails and documentation truth (1-2 days)

Goal: make this inventory maintainable and stop stale docs from misleading
implementers.

1. **Fix stale documentation** listed in section 1.4:
   `docs/bot-api.en.md` (inline edit sections, stale media/edit paragraph),
   `docs/configuration.en.md` wallet paragraph, `docs/verification.md`
   third-party verification section, `internal/serverless/doc.go`.
2. **Add a method-gap report tool/test**: a small script or test that
   enumerates canonical semantic methods, compares them to `registerRPC`
   references, and fails (or reports) when the unregistered list changes without
   updating an allowlist in this document. This makes the 127-method list
   reviewable and prevents accidental unregistration.
3. **Pin intentional stubs**: keep explicit contract tests for stubs such as
   `TEST_...`, `answerShippingQuery`, and `canPurchaseStore=false` so behavior
   does not drift silently.

Effort: S. Risk: low. No protocol behavior change.

---

### Stage 1 - High-value wiring and small fixes (1-2 weeks)

Best first feature work: items with existing data models or narrow handlers.

| Item | Can implement? | Effort | Why / notes |
|---|---|---|---|
| Wire MTProto `bots.setBotBroadcastDefaultAdminRights` and `bots.setBotGroupDefaultAdminRights` to existing `Bots.SetBotDefaultAdminRights` | Yes | S | Store and app service already exist for the HTTP Bot API; only handler + update/cache behavior and tests are needed. |
| `messages.getRichMessage` channel branch | Yes, with channel rich-text wiring check | M | Comment says `channel_message` rich-text column is prepared but not wired; inspect schema/store and fill projection/tests. |
| `messages.getSearchResultsCalendar` and `messages.getSearchResultsPositions` | Yes | M | Need a bounded store query for media/date buckets; existing history/search and media counts can be reused. |
| `messages.getAttachedStickers` | Yes | M | Resolve sticker/custom-emoji sets attached to a document/media from catalog data instead of returning empty. |
| `messages.getUnreadPollVotes` / `readPollVotes` | Yes, with poll store fields | M | Poll store already exists; add per-user unread-vote boundary and history update. |
| `messages.addPollAnswer` / `deletePollAnswer` + stop stripping `open_answers` | Yes | M | Implement against polls store; add permission/vote semantics and client-shape tests. Also update `convert_polls.go` comment. |
| `phone.saveDefaultGroupCallJoinAs` persistence | Yes, with group-call/peer setting store | M | Persist and project join-as preference; remove no-op stub. |
| `phone.toggleGroupCallRecord` state | Yes, with group-call store fields | M | Persist record state and fan out update where clients expect it. |
| `account.saveAutoDownloadSettings` persistence | Yes, with account settings store fields | M | Currently static defaults; wire settings store + cache invalidation. |
| `account.setAuthorizationTTL` / `changeAuthorizationSettings` persistence | Yes, with authorization store extension | M | Authorization rows exist; add TTL/hidden flag handling and tests. |
| `help.getEmojiKeywordsLanguages` / `messages.getEmojiStatusGroups` etc. static returns | Yes for catalog-backed lists; no for unsupported theme features | S-M | Return actual catalog languages/status sets where data exists; leave deliberate compat stubs documented. |
| `messages.getEmojiURL` / `messages.getDocumentByHash` / `messages.searchCustomEmoji` | Yes | S-M | Built on existing document/file/custom-emoji catalogs. |
| `messages.rateTranscribedAudio` | Yes | S | Transcription store exists; add rating field/endpoint or accept and persist where schema supports. |
| `messages.sendScreenshotNotification` | Yes | S-M | Send normal service message using existing message pipeline. |
| `users.suggestBirthday` | Yes | S | Persist/validate against existing birthday field/privacy if present; otherwise small store addition. |
| `messages.getSplitRanges` / `messages.readFeaturedStickers` | Yes | S-M | Check client expectations; likely static/range or simple read-state persistence. |
| `help.getSupport`, `help.getSupportName`, `help.getUserInfo`, `help.editUserInfo` | Yes | M | Need support user/config decision; reuse seeded system users/identity. |

**Acceptance for Stage 1**: each resolved stub either returns real persisted
state or fails with a specific documented error; add RPC-level tests analogous
to the existing `*_rpc_test.go` fixtures; run `go test ./internal/rpc -count=1`
and `go test ./... -count=1`.

---

### Stage 2 - Core feature completion (3-6 weeks)

Coherent client-visible feature families with moderate schema/UI work.

| Area | Work | Effort | Dependencies / risks |
|---|---|---|---|
| Story albums + music + hidden-all | Add `story_album` store/migration and CRUD; wire `getAlbums`, `create/update/reorder/deleteAlbum`, `getAlbumStories`; persist `toggleAllStoriesHidden`; support story music/albums in send/edit | M-L | New schema + migrations and reply/projection tests; watch client Layer 237 album shapes. |
| Story live (`stories.startLive`) | Implement live story session model or explicitly connect to livestream service; otherwise remain `METHOD_INVALID` and document | L | Requires product decision on live stories vs video chats/RTMP. Do not fake successful live state. |
| Polls complete | Quiz `solution_media` (polls authoritative table extension), subscribers-only/country restrictions policy decision, unread votes, open answers | M-L | Schema + poll engine tests; commercial restrictions need product policy. |
| Search media completeness | Chat-photo search, global media search (`searchGlobal` media filters), search calendar/positions storage | M | Store query support and performance bounds; avoid unbounded scans. |
| Rich messages / markup | Channel rich-message read path, markup-only edits, remaining button constructors where protocol supports them, email/phone auto-entity detection decision | M | Check TL support and client tests; auto-entity false positives need strict regex/limits. |
| Account settings | Auto-download, auth TTL/settings, ringtones, wallpaper persistence, saved ringtone upload hookup | M | Schema and cache invalidation; ringtone document validation. |
| Bots/web apps | Answer path for `bots.invokeWebViewCustomMethod` pending queries; star-ref program; popular app bots from app registry; scoped bot commands/menu persistence | M-L | Need define bot-side API/update delivery for custom methods; star-ref ledger/business rules. |
| Bot API helpers | `inline_message_id` for `editMessageMedia`/live location, `getUserProfilePhotos`, reactions, remaining sticker/profile helpers | M-L | Reuses gateway surfaces; reactions require reaction gateway methods and update projection; games/business excluded. |
| Channel statistics parity (Stats-A) | Graph infrastructure (line/bar/stacked/pie, dark palette, zoom/async tokens), event-time fixes, existing-data broadcast/megagroup/message/story/poll fields (see section 2) | L | Bounded queries/indexes, reaction-emotion mapping, admin-log queries; leave source/language/mute/IV for Stats-B/C. |
| Account/Passport-adjacent lightweight | Paid-message revenue / `toggleNoPaidMessagesException`, `toggleSponsoredMessages` if models exist; contacts top peers/saved/token helpers | M-L | Decide if these product features exist; some are tied to paid messages or contact discovery policy. |
| Calls/group calls | Call rating/debug persistence or explicit discard documentation; join-as/record state; group-call messages/stars group | M-L | Messaging in group calls may need new schema and moderation rules; split from Stage 1 basic state. |
| Wallet/TON | `wallet.getExistingWaltBalance` import hookup; `ton_proof` domain-separated verification; NFT owner indexer abstraction; NFT mint/transfer collection-signer interfaces; auction bid indexer | M-L | Crypto correctness and external lite-server/indexer contracts; use offline chain tests first. |
| Lottie renderer | Decide packaging: build with `-tags=rlottie` in deploy, or add a pure-Go/CI-tested fallback; surface graceful 503 if unavailable | M | Native dependency/packaging; must not break default `go build`/CI. |
| Donations | `/deposit` QR image, reorg/orphaned status transition, Chainlink price feed adapter, manual operator sweep with explicit audit/confirm | S-M each | Money movement and audit/security review; sweep must stay operator-triggered. |
| APNs push | Add sender behind existing `PushSender` interface, config, tests with stub HTTP/2 server | M | Apple credentials unavailable in CI; keep optional and document client rebuild requirement. |

---

### Stage 3 - Large platform areas (multi-week, product-dependent)

Only start after product owner confirms need; these are large, riskier, or need
external contracts.

| Area | Scope | Effort | Main blockers / notes |
|---|---|---|---|
| Games | MTProto `messages.getEmojiGameInfo`/high-scores/set-score + Bot API `sendGame`/scores + game message/media persistence | L-XL | New domain/store/migrations, client game bot UX; likely low usage unless games are a product goal. |
| Business accounts / Bot API business | `business_connection_id`, business message methods, `account_business` gaps, Bot API business methods | L-XL | Existing business automation services are partial; requires coherent connection/lease model and many Bot API methods. |
| Payments - gift codes, subscriptions, Star ref | Implement unregistered `payments.*` gift-code, Stars subscription, Star-ref, receipts, saved info, refund charge families | L-XL | Money movement, idempotency, ledger invariants, subscription renewal jobs, compliance. Split into slices per family. |
| Passport / secure values / takeout | `account.*SecureValue*`, `users.setSecureValueErrors`, `account.*Takeout*`, `invokeWithTakeout` | L-XL | Encryption at rest, key management, export archive format, privacy/legal. |
| History import | `messages.initHistoryImport`, `startHistoryImport`, `checkHistoryImport`, `uploadImportedMedia`, wrappers | L-XL | Import job lifecycle, media validation, dedupe/idempotency, abuse limits. |
| Phone group-call rich features | `phone.sendGroupCallMessage`, encrypted messages, delete messages, `getGroupCallStars`, call logs/default send-as | L | Needs group-call message schema, fan-out, moderation/retention; split messaging from stars. |
| TON collectible extras | `.ton` username minting + hosted Fragment UI, TON widget signing, real NFT writes on deployment collections, auction indexer | L-XL | Operator signing keys, TON contracts/compliance, indexer infrastructure, client support. |
| Serverless scale | Isolate pooling / persistent V8 worker pool | M-L | Security/isolation and resource limits; document single-instance limits until done. |
| Donations "Support the project" | Separate operator-wallet donation flow across site/admin | L | Product/UI work and separate wallet custody path. |
| APNs (if not done in Stage 2) | Native APNs HTTP/2 sender and token auth | M-L | Apple developer credentials and iOS client rebuild. |
| CDN files | `upload.getCdnFile`, `getCdnFileHashes`, `reuploadCdnFile`, `help.getCdnConfig` | M-L | Only meaningful if a CDN storage/serving topology is introduced; otherwise document unsupported. |
| Channel statistics parity (Stats-B/Stats-C) | Attribution schema/telemetry (join source, view source, user language, mute history, story reaction dates), daily rollups/worker, views-by-source/languages/mute graphs, async zoom polish, IV telemetry if Instant View exists | L-XL | Additive migrations, privacy aggregation review, backfill/unknown handling, rollup worker locking; see section 2.3-2.4. |

---

### Stage 4 - Do not fake; keep unsupported unless a product decision changes

| Item | Recommendation | Rationale |
|---|---|---|
| `test.*` methods | Never implement in production | Test-only RPCs; returning errors is safer than emulating test server. |
| Shipping query (`answerShippingQuery`, `messages.setBotShippingResults`) | Keep blocked | Server settles XTR only; no shipping/requested-info flow. Do not accept unpayable shipping quotes. |
| Google Play / App Store transactions (`assignPlayMarketTransaction`, `assignAppStoreTransaction`, `canPurchaseStore=false`) | Keep unavailable until a client-side receipt/StoreKit/Play flow and server verification design exist | Accepting unverifiable receipts would mint Stars/Premium for free. |
| Apple IAP | Deliberately absent (per `docs/payment-providers.md`) | Needs intent token delivery to client, appAccountToken, product/price verification. |
| SMS jobs (`smsjobs.*`) | Keep unimplemented by default | Marketplace/abuse/liability surface unrelated to chat server goals; only add with explicit product/legal scope. |
| Web-browser bot settings | Keep static empty unless a web-bot feature is built | Server has no web-browser integration to persist. |
| Ads revenue account URL / personal revenue stub | Keep compatibility stub until an ads/revenue product exists | Returning a fake account URL as real would mislead clients. |
| Generic TON `MintNFT`/`TransferNFT` | Keep `ErrUnavailable` on generic client | Requires collection-specific signer/contract; implement only as layer for configured collections. |
| `.ton` username minting / hosted Fragment UI | Product decision; keep withdraw-only | Operator contract/deployment/compliance work, explicitly listed as not implemented. |
| Deprecated or low-traffic compatibility stubs | Keep explicit errors/empty answers with tests | Better than partial emulation; document in compatibility matrix/this file. |

---

## 5. Suggested sequencing and parallelization

1. **Sprint 0 (days)**: docs fixes + method-gap guard + stub contract tests.
2. **Sprint 1 (1-2 weeks)**: all Stage 1 items; prioritize
   `bots.*DefaultAdminRights`, search calendar/positions, polls add/delete +
   unread votes, rich-message channel, small account/call persistence.
   Can run in parallel:
   - track A: messages/polls/search;
   - track B: bots/account/help/calls;
   - track C: Bot API helper methods.
3. **Sprint 2-4 (3-6 weeks)**: Stage 2 slices. Keep each slice independently
   shippable and tested; do not start games/business/passport until product
   confirms. Story albums, search media completeness, Bot API inline media, and
   channel statistics Stats-A are the highest-value Stage 2 slices. Stats-A can
   run as a dedicated track parallel to messages/polls/Bot API work; it should
   not start Stats-B migrations until Stats-A fixture tests and graph JSON
   shapes are pinned.
4. **Later**: Stage 3 areas split by product value:
   payments/Star features and TON work have income/security impact and need
   separate design reviews; channel statistics Stats-B (attribution + rollups)
   is the main follow-up to Stats-A and Stats-C (IV/zoom polish) remains
   product-dependent; games/business/SMS are lowest priority unless demanded.
5. **Never fake**: Stage 4 items stay explicit and documented, with tests
   pinning their intentional error answers.

## 6. Test and validation expectations per stage

- After each protocol slice: add or extend RPC tests under `internal/rpc`
  (memory stores), store tests where schema changes, and Postgres integration
  tests under `internal/store/postgres` guarded by
  `TELESRV_TEST_POSTGRES_DSN` if applicable.
- Run `go vet ./...` and `go test ./... -count=1`; for focused iteration use
  `go test ./internal/rpc -run <TestName> -count=1`.
- For migrations: add `NNNN_name.up.sql` and `.down.sql` under
  `deploy/migrations`, keep sqlc generated code in sync if queries/schema
  change (`sqlc generate`), and respect the deliberate gap at migration 0123.
- For Bot API changes: update `docs/bot-api.en.md` and
  `docs/bot-api.ru.md` consistently and add route/handler tests in
  `internal/botapi`.
- For admin/API changes: update admin panel `nav.ts`/permissions docs if routes
  change and run `scripts/gen_admin_panel_doc_tables.py --write` (or `--check`
  in CI).

## 7. Re-checking this inventory

The categories can be re-derived with:

- Grep for `notImplementedErr`, `METHOD_NOT_FOUND`, `METHOD_INVALID`,
  `UNSUPPORTED`, `UNAVAILABLE`, and TODO comments in `internal/` and `cmd/`.
- Compare `tlprofile.SemanticMethod*` constants for canonical `"function"`
  methods (metadata in `tlprofile/tl_profile_metadata_gen.go`) against constants
  referenced in `internal/rpc/*.go` non-test files.
- Check `internal/botapi/server.go` route switch and the "Not implemented"
  section of `docs/bot-api.en.md`.
- Re-read the "Not implemented" / "Not yet built" / "Deliberate non-goals"
  sections of docs: `bot-api.en.md`, `collectible-gifts.md`,
  `custom-fragment.md`, `donations.md`, `payment-providers.md`,
  `premium-stars.md`, `push-notifications.md`, `serverless.md`,
  `ton-network.md`, and `bot-widgets.md`.
- For channel statistics parity, audit `internal/rpc/stats.go` against the TL
  constructors (`tg.StatsBroadcastStats`, `tg.StatsMegagroupStats`,
  `tg.StatsMessageStats`, `tg.StatsStoryStats`, `tg.StatsPollStats`), check
  `statsGraphUnavailable()` call sites, and verify the store methods in
  `internal/domain/stats.go`, `internal/store/postgres/channel_stats.go`, and
  `internal/store/memory/channel_stats.go` as slices from section 2 land.
