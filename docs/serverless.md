# Telegram Serverless (tgcloud)

gramsrv can host **Telegram Serverless** projects: JavaScript `handlers/`,
`endpoints/` and `schema.js` deployed by the official
[`@tgcloud/cli`](https://github.com/iamxvbaba/gramsrv) and executed in isolated
V8 workers next to a per-bot SQLite database. The feature is **optional and off
by default**.

## Enabling

```env
TELESRV_SERVERLESS_ENABLE=true
TELESRV_PUBLIC_LINK_WEB_ADDR=127.0.0.1:2401   # required; the API is mounted here
TELESRV_SERVERLESS_BASE_PATH=/serverless       # TF_CLOUD_API_URL suffix
TELESRV_SERVERLESS_ENGINE=node                 # "node" runs JS; "stub" (default) runs nothing
TELESRV_SERVERLESS_RUNTIME_ROOT=/opt/tgcloud   # dir whose node_modules has isolated-vm
TELESRV_SERVERLESS_DATA_DIR=data/serverless    # per-app SQLite files
TELESRV_SERVERLESS_SITE_BASE_PATH=/app         # hosted Mini App sites
TELESRV_SERVERLESS_PUBLIC_BASE_URL=https://example.net
TELESRV_SERVERLESS_STORE=postgres              # "memory" (default) or "postgres"
```

When disabled, nothing is allocated and no route is mounted.

### Runtime prerequisites

The `node` engine spawns a Node.js process (≥ 18) that loads
[`isolated-vm`](https://github.com/laverdet/isolated-vm) for genuine V8 isolates:

```sh
mkdir -p /opt/tgcloud && cd /opt/tgcloud
npm init -y
npm install isolated-vm
```

The worker resolves `isolated-vm` from `TELESRV_SERVERLESS_RUNTIME_ROOT` and is
started with a **minimal environment** (`PATH`, `HOME`, `TMPDIR`, `LANG`,
`TGCLOUD_RUNTIME_ROOT`), so a runtime escape does not leak the server's
`TELESRV_*` secrets. Each isolate is memory-capped and runs under a wall-clock
deadline; a runaway run is killed.

## Using the CLI

Get a CLI access token from **@BotFather → your bot → `/serverless`**, then:

```sh
export TG_CLOUD_API_URL=https://example.net/serverless
export TGCLOUD_TOKEN=app<id>:<secret>       # or: npx tgcloud login
npx tgcloud push
npx tgcloud migrate
npx tgcloud run handlers/message '{ chat: { id: 1 }, text: "hi" }'
```

Deployed bots receive updates through the shared Bot API update queue; a bot that
has an HTTP webhook configured is left to the webhook delivery loop.

## Security model

- **Database isolation.** Each app has its own SQLite file under
  `TELESRV_SERVERLESS_DATA_DIR`. A connection authorizer denies `ATTACH`/`DETACH`
  so one bot cannot open another app's file (app ids are guessable from the
  numeric bot id).
- **Network.** `sdk.fetch` runs through a `safehttp` client (public-address
  pinning, no redirects, 30 MB response cap).
- **Bot API.** `sdk.api` is proxied to the in-process Bot API handler with the
  bot's own token.
- **Bearer token.** The CLI token is a bearer secret; terminate TLS in front of
  the public-link listener (e.g. nginx) so it is never sent in cleartext.

## Persistence and backup

With `TELESRV_SERVERLESS_STORE=postgres`, modules, revisions and static data live
in the `serverless_*` tables (migration `20261203040001_serverless`). Per-app
SQLite files under `TELESRV_SERVERLESS_DATA_DIR` are **not** in Postgres: back up
that directory (and the database) together. With `memory`, project state resets
on restart and is only suitable for evaluation.

## Not yet implemented

- Isolate pooling (one Node process per invocation today).
