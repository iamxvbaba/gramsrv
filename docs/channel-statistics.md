# Channel statistics compatibility

> Status: operation.
> Scope: MTProto channel statistics (`stats.*`) compatibility and operations.

`gramsrv` implements the canonical channel statistics methods:

- `stats.getBroadcastStats`
- `stats.getMegagroupStats`
- `stats.getMessageStats`
- `stats.getMessagePublicForwards`
- `stats.getStoryStats`
- `stats.getStoryPublicForwards`
- `stats.getPollStats`
- `stats.loadAsyncGraph`

Access is restricted to the channel creator/admin for channel, megagroup, and
message statistics. Story statistics require the story-service viewer check.
Poll statistics require the private poll creator/message sender or a channel
creator/admin, and async graph reloads re-run the same authorization check
before serving a cache hit. Published responses contain only aggregates; no
per-user language, source, or mute list is exposed.

## Periods and time buckets

- Channel stats use a fixed 7-day half-open UTC window and an equal-length
  previous period, matching the official `stats.getBroadcastStats` /
  `stats.getMegagroupStats` contract.
- The domain enforces a 31-day maximum period horizon independently of client
  input.
- Daily series are bucketed by UTC day. Reactions use their reaction event date,
  story reactions use the separated `reaction_date`, story views keep their
  view date, and writes/views/joins use durable event ledgers where available.
- `stats.loadAsyncGraph` accepts signed, expiring zoom tokens. A zoom `x`
  resolves to the bounded UTC day containing that timestamp; invalid, expired,
  foreign, tampered, or out-of-range loads return `StatsGraphError`.

## Event-time and historical data

- Membership current/previous and daily graphs come from
  `channel_member_events` (join, leave, kick, ban, rejoin). Legacy rows are
  backfilled from the best stored evidence; un-attributable history remains
  honestly `unknown` or absent. PostgreSQL replays a scalar baseline count plus
  only the bounded period events (and tracks active bitsets for users with
  notification events), instead of materializing full active-member ID arrays
  per day.
- Join-source graphs use recorded attribution: search, invite link, join
  request, admin add, import, other, or unknown. `TopInviters` uses the same
  join ledger (admin adds, invite-link creators, join-request creators; self
  joins excluded).
- View-source graphs use persisted first-view `source_kind`; requests without a
  derivable navigation source record `unknown`.
- Languages use normalized persisted user language code and report `unknown`
  for never-observed/invalid languages.
- `MuteGraph` replays `notify_setting_events` at day-end boundaries and returns
  `GRAPH_NOT_AVAILABLE` when the period predates legacy notification history.
- `EnabledNotifications` replays effective peer/category mute state at the
  period-end boundary when history covers the period. Periods predating history
  keep the documented current-settings fallback.
- Poll `VotesGraph` uses durable `poll_vote_events`: each accepted vote or
  re-vote counts on its event day, retractions are stored but not counted, and
  legacy rows backfill from the stored `vote_date`. Identical resubmitted votes
  do not add duplicate events; deleting an open answer records a vote event for
  multi-choice votes that keep another selection and a retract event when the
  last selection is removed.
- PostgreSQL message-kind daily buckets are classified from the stored JSONB
  action/media payloads in SQL and grouped by day/kind, avoiding per-message
  transfer and JSON decoding in Go.

## Rollups, graph cache, and retention

- Complete UTC-day snapshots are written to `channel_stats_daily` by a
  lease-protected worker; `RefreshChannelStatsRollups` provides explicit
  historical backfill. Memory and PostgreSQL stores share the same idempotent
  upsert and overlay semantics.
- Fully covered day-aligned PostgreSQL reads skip direct day-bucket queries and
  serve day series, `TopHours`, and `Weekdays` from rollups. When current and
  previous aligned periods are fully covered, additive period aggregates
  (`Members`, `Messages`, `ReactionsPerPost`) and the notification snapshot are
  served from rollups, together with bounded per-day `TopAdmins`/`TopInviters`
  actor counters (SQL `LIMIT`, capped at 100 actors per rollup day; a day whose
  actor query exceeds the cap is marked `ActorListsComplete=false` so period
  reads fall back to exact actor queries instead of aggregating truncated
  lists); reaction-total, notification-history metadata,
  notification-state, actor-list, and (when complete) membership-replay queries
  are skipped. Languages are then aggregated directly from the active
  membership ledger in SQL.
- Async graph reloads use the shared bounded-TTL `stats_graph_cache`, keyed by
  the signed token claim and still revalidating ownership/channel access before
  a cache hit. Set the same `TELESRV_STATS_TOKEN_SECRET` on every instance so
  tokens validate cluster-wide; empty uses a per-process key.
- `TELESRV_STATS_RETENTION` (`62d..365d`, default 90 days) bounds stats-only
  history retention. All stats-retention cutoffs are floored to a UTC day so
  event ledgers, poll vote events, and daily rollups expire on the same
  boundary and a surviving rollup day never lacks its source events. The
  retention worker prunes old `channel_stats_daily` rollups, expired
  `channel_stats_rollup_leases`, and old `poll_vote_events`, and compacts the
  stats-only `channel_member_events` and `notify_setting_events` ledgers by
  retaining the newest pre-cutoff event per channel/user and per owner/scope
  respectively (so membership and mute baselines remain exact within the
  supported horizon). Rollup workers use a lease TTL longer than their refresh
  interval, renew an acquired lease between day writes during a multi-day
  backfill, and release a lease when a refresh fails after acquiring it.
  Product source tables remain under their owning feature retention rules.
- Prometheus metrics cover `stats.*` RPC outcomes/durations/database work via
  the generic method labels, plus `telesrv_stats_graph_cache_lookups_total` /
  `_stores_total` and `telesrv_stats_rollup_refresh_total` /
  `_cycles_total` / `_channels_*` / `_days_written_total` worker counters.

## Deliberate limitations

- `IvInteractionsGraph` returns `GRAPH_NOT_AVAILABLE`: the server does not
  implement Instant View telemetry, so zero-valued data is not fabricated.
- Remaining distinct/cohort period metrics, top posters, and recent lists use
  bounded direct queries; they are not all materialized in daily rollups
  because distinct-across-days identities and live interaction/cohort counters
  cannot be snapshotted exactly without per-user sets or stale counters.
- Historical dimensions that were never recorded (pre-ledger membership churn,
  overwritten poll re-votes/retractions, legacy view/invite sources, and
  notification state before history start) are not guessed.
