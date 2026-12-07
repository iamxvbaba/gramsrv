# Configuration Center Specification

> Status: implemented (phases A–G).
> Scope: Web UI configuration, secret management, and runtime reload for telesrv.
> Audience: engineers implementing `internal/config`, `cmd/telesrv`, `cmd/telesrv-admin`, and the admin web UI.

This document is normative. It uses MUST, MUST NOT, SHOULD, and MAY as defined by RFC 2119. It extends the existing configuration contract in [configuration.en.md](configuration.en.md); where the two disagree, this document wins once the feature is enabled.

## 1. Summary

Today telesrv loads configuration once at startup from `.env` plus the process environment, and the admin panel edits `.env` in place. Secrets therefore live in plaintext files, every change needs a restart, and the web UI can read secret values back.

The Configuration Center changes that:

- A compiled-in **Config Registry** becomes the single source of truth for every setting.
- **Non-secret settings** are edited in the admin web UI, stored in Postgres, and applied through an atomic hot-reload snapshot.
- **Secrets** are written through the admin web UI into HashiCorp Vault, are never returned, and are rotated through Vault leases.
- `.env` remains a development-mode compatibility layer and is ignored in production mode.
- Every change is versioned, auditable, dry-runnable, and roll-backable.

## 2. Goals and non-goals

### 2.1 Goals

1. Separate configuration into bootstrap, non-secret settings, secrets, and feature switches.
2. Let an operator configure every non-secret setting from the admin web UI.
3. Prevent any API, log, export, or UI surface from returning a secret value.
4. Apply reloadable settings without a process restart.
5. Keep the last known good configuration when validation, Postgres, or Vault fails.
6. Give each change an actor, reason, version, and rollback path.
7. Preserve the existing development workflow: a developer can still run with only `.env`.
8. Expose every feature module and every registry group in the web UI, including dependencies, setup checks, and safe enable/disable behavior.

### 2.2 Non-goals

- Process supervision, restart, or deployment control. Restart-required settings stay the deployment system's job.
- A general-purpose Vault administration UI. Vault policy remains owned by the platform team.
- Hot-reloading process topology: listen addresses, DC identity, storage backend, and TLS listeners are restart-required.
- Storing secrets in Postgres, Git, logs, crash reports, or the admin UI state.

## 3. Terminology

| Term | Meaning |
|---|---|
| Registry | The compiled-in list of `Spec` entries in `internal/config`. |
| Spec | Metadata for one setting: key, type, group, default, secret flag, reload class, validator. |
| Effective value | The value selected by precedence for a key at a given version. |
| Snapshot | An immutable `config.Config` plus version and source metadata. |
| Reload class | `Hot`, `Rebuild`, or `Restart`. |
| Revision | A numbered, immutable record of an applied non-secret configuration. |
| Secret version | A Vault KV v2 version number for one secret path. |
| Last known good | The most recent validated snapshot; it survives failed reloads. |
| Bootstrap config | The minimal settings needed to reach Vault and Postgres. Never editable in the UI. |
| Feature | One user-visible capability declared by a `FeatureSpec`, such as Stars, Push, or SFU. |
| Feature catalog | The complete set of `FeatureSpec` entries. It MUST cover every `internal/app` package and every `.env.example` group. |
| Setup check | An optional, bounded connectivity or credential probe owned by a feature. It returns a sanitized status, never a secret. |

## 4. Configuration model

### 4.1 Layers and precedence

| Layer | Contents | Source | Editable in UI |
|---|---|---|---|
| L0 Bootstrap | Vault address, auth role, namespace, CA, config mode, Postgres DSN | Deployment environment or mounted file | No |
| L1 Non-secret settings | Limits, templates, feature parameters | Postgres `server_config` | Yes |
| L2 Secrets | Passwords, tokens, private keys, dynamic database credentials | Vault | Write-only |
| L3 Feature switches | Per-module `enabled` booleans | L1 | Yes |
| L4 Defaults | Registry defaults | Binary | Read-only |

Production precedence, highest first:

1. Bootstrap environment values, for bootstrap keys only.
2. Vault secret values, for `Spec.Secret` keys only.
3. Postgres overrides from the latest applied revision.
4. Registry defaults.

Development precedence, highest first:

1. Non-empty process environment value.
2. Non-empty `.env` value.
3. Registry default.

`TELESRV_CONFIG_MODE` selects the mode:

| Value | Behavior |
|---|---|
| `development` (default when unset) | Legacy behavior; `.env` is read; the `.env` editor is available. |
| `production` | `.env` MUST be ignored; secrets MUST come from Vault; the `.env` editor MUST be hidden. |

An invalid or empty value outside these two MUST fail startup.

### 4.2 Registry

`internal/config/registry.go` MUST define:

```go
type Type int

const (
    TypeString Type = iota
    TypeInt
    TypeInt64
    TypeBool
    TypeDuration
    TypeEnum
    TypeJSON
    TypeList
)

type ReloadClass int

const (
    ReloadHot ReloadClass = iota
    ReloadRebuild
    ReloadRestart
)

type Spec struct {
    Key         string
    Group       string
    Feature     string
    Label       string
    Description string
    Type        Type
    Default     any
    Secret      bool
    Reload      ReloadClass
    Required    bool
    Enum        []string
    Validate    func(any) error
}
```

Rules:

- **CFG-001**: Every key read by `internal/config` MUST be registered exactly once.
- **CFG-002**: A duplicate registration MUST fail at package initialization.
- **CFG-003**: An unregistered `TELESRV_*` key MUST fail startup in production mode and MUST emit a WARN in development mode, preserving the current drift advisory.
- **CFG-004**: `Spec.Secret` MUST imply Vault as the only production source and MUST imply redaction in every output path.
- **CFG-005**: Registry defaults MUST reproduce the current code defaults exactly. A parity test MUST compare the registry against the current `Config` loader before the legacy loader is removed.
- **CFG-006**: `.env.example` MUST be generated from the registry by `go generate ./internal/config`. A test MUST fail when the committed file differs from the generated output.
- **CFG-007**: Feature groups MUST map to the owning package (for example `internal/app/stargifts` owns the Stars group). A group MUST NOT mix unrelated features.

### 4.3 Reload classes

| Class | Contract | Examples |
|---|---|---|
| `Hot` | Swap the snapshot atomically; consumers read the new value on their next access. | Rate limits, feature switches, message templates, log level |
| `Rebuild` | Swap the snapshot, then rebuild a resource with new settings; keep the old resource until the new one is healthy. | Postgres pool credentials, Redis client, blob client |
| `Restart` | Persist the value but do not apply it; report that a restart is required. | Listen addresses, DC identity, storage backend, session signing key |

Rules:

- **CFG-008**: A `Restart` setting MUST NOT be silently applied.
- **CFG-009**: A failed `Rebuild` MUST keep the previous resource serving and MUST mark the reload result `degraded`.
- **CFG-010**: A failed validation MUST leave the previous snapshot active.
- **CFG-011**: Reload MUST be idempotent for identical snapshots.

### 4.4 Snapshot manager

`internal/config/manager.go` MUST expose:

```go
type Snapshot struct {
    Version uint64
    Source  Source
    Values  map[string]any
    Config  Config
}

type Subscriber interface {
    ReloadClass() ReloadClass
    Reload(ctx context.Context, next Config) error
}

type Manager interface {
    Current() *Snapshot
    Apply(ctx context.Context, next Snapshot) error
    Subscribe(Subscriber)
}
```

- `Current` MUST be lock-free for readers (`atomic.Pointer[Snapshot]`).
- `Apply` MUST validate the complete candidate before swapping.
- `Apply` MUST invoke subscribers in reload-class order: `Hot`, `Rebuild`, `Restart`.
- Subscriber errors MUST be logged and counted, MUST NOT roll back already-applied `Hot` values, and MUST be reported to the operator in the apply response.

### 4.5 Feature catalog

Every user-visible capability MUST have exactly one `FeatureSpec`. The registry describes values; the feature catalog describes what an operator turns on, what it depends on, and what disabling it means.

```go
type DisableMode int

const (
    DisableStops DisableMode = iota // stop processing and hide client-visible behavior
    DisableReadOnly                // keep existing data readable, reject writes
    DisableHides                   // hide the entry point only
)

type DangerLevel int

const (
    DangerNormal DangerLevel = iota
    DangerElevated
    DangerCritical
)

type FeatureSpec struct {
    ID          string       // stable slug, for example "stars-gifts"
    Title       string       // i18n key
    Description string       // i18n key
    Category    string       // Core, Messaging, Economy, Integrations, Media, Security, Developer
    Owner       string       // Go package that implements the feature
    Docs        string       // docs/<name>.md
    EnabledKey  string       // optional registry key; empty means always on
    DisableMode DisableMode
    Danger      DangerLevel
    Requires    []string     // feature IDs
    Conflicts   []string     // feature IDs
    Keys        []string     // every registry key owned by this feature
    Secrets     []string     // every secret key owned by this feature
    SetupCheck  func(ctx context.Context, cfg Config) error
}
```

Rules:

- **CFG-042**: Every registry key MUST belong to exactly one feature.
- **CFG-043**: Every package under `internal/app` MUST have a FeatureSpec. A package without settings MUST declare an always-on feature with an empty `Keys` slice.
- **CFG-044**: Every feature MUST declare `Owner`, `Docs`, `Category`, and i18n keys for `Title` and `Description`.
- **CFG-045**: `Requires` and `Conflicts` MUST form an acyclic graph. A cycle MUST fail a unit test.
- **CFG-046**: Enabling a feature with unmet `Requires` MUST fail validation with a message naming the missing feature.
- **CFG-047**: Enabling a feature that requires secrets MUST open the setup wizard and MUST NOT apply until every required secret is configured.
- **CFG-048**: A `DangerElevated` or `DangerCritical` feature MUST require typed confirmation and a reason before it can be enabled.
- **CFG-049**: Disabling a feature MUST follow `DisableMode`; the UI MUST state the data effect before applying.
- **CFG-050**: `SetupCheck` MUST be optional, bounded by a 10 second timeout, MUST use the same SSRF-safe HTTP client as the rest of the server, and MUST NOT return secret values.
- **CFG-051**: A feature health result MUST be one of `disabled`, `needs_setup`, `healthy`, `degraded`, or `error`.
- **CFG-052**: The feature catalog MUST cover every key in `.env.example`. The current template has 38 groups; every key MUST belong to exactly one feature, and a template group that mixes concerns (for example Branding also carries Premium plans) MUST be split across the owning features rather than forced into one.
- **CFG-053**: Keys read by `internal/config` but missing from `.env.example` (for example the SFU, TURN, and livestream settings) MUST be registered and exposed by this work. The completeness test, not the old template, is authoritative.

## 5. Persistence

### 5.1 Migrations

Add both files under `deploy/migrations/` using the existing timestamp-prefixed naming convention:

```text
deploy/migrations/<timestamp>_server_config.up.sql
deploy/migrations/<timestamp>_server_config.down.sql
```

Rules from the repository apply:

- The up file is part of the sqlc schema; the down file is not.
- Never reuse migration number `0123`.
- Migrations run on startup through `store/postgres.Migrate`.

### 5.2 Schema

```sql
CREATE TABLE server_config (
    key         text PRIMARY KEY,
    value       text NOT NULL,
    version     bigint NOT NULL,
    updated_by  text NOT NULL,
    updated_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE config_revisions (
    version     bigint PRIMARY KEY,
    snapshot    jsonb NOT NULL,
    actor       text NOT NULL,
    reason      text NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    applied_at  timestamptz
);

CREATE TABLE config_changes (
    id          bigserial PRIMARY KEY,
    version     bigint NOT NULL REFERENCES config_revisions(version) ON DELETE CASCADE,
    feature_id  text NOT NULL,
    config_key  text NOT NULL,
    action      text NOT NULL,
    old_hash    text,
    new_hash    text
);

CREATE SEQUENCE server_config_version_seq;

CREATE INDEX config_changes_version_idx ON config_changes (version);
```

Rules:

- **CFG-012**: `server_config` and `config_revisions.snapshot` MUST NOT contain secret values.
- **CFG-013**: `config_changes` MUST store only SHA-256 hashes for values, never plaintext.
- **CFG-014**: A revision MUST be immutable. Rollback MUST create a new revision.
- **CFG-015**: Applying a revision MUST be transactional: current values, revision, and changes commit together, and every change row MUST carry the owning `feature_id` from the feature catalog.
- **CFG-016**: The API MUST use optimistic concurrency. A request carries the expected version; a mismatch returns HTTP 409.

### 5.3 sqlc

- Add queries in `internal/store/postgres/queries/server_config.sql`.
- Regenerate `sqlcgen` with `sqlc generate` and commit the output.
- Define the store interface in `internal/store/server_config.go`.
- Provide a memory implementation for unit tests, following the existing `internal/store/memory` pattern.
- Postgres tests MUST be named `*_integration_test.go` and MUST skip unless `TELESRV_TEST_POSTGRES_DSN` is set. The DSN database name MUST contain `test`.

## 6. Backend API

All routes are registered in `cmd/telesrv-admin/server.go` and gated by the permission shown below. No route may be wrapped by hand in `PermissionGate` on the frontend.

| Method | Path | Permission | Description |
|---|---|---|---|
| GET | `/api/server/config` | `server.read` | Registry metadata and effective values, secrets redacted |
| PATCH | `/api/server/config` | `server.manage` | Stage non-secret changes |
| POST | `/api/actions/apply-server-config` | `server.manage` | Validate, dry-run, and apply a revision |
| POST | `/api/actions/rollback-server-config` | `server.manage` | Create a new revision from an old snapshot |
| GET | `/api/server/config/history` | `server.read` | Paginated revisions and per-key changes |
| GET | `/api/server/config/export` | `server.read` | Redacted effective configuration |
| GET | `/api/server/secrets` | `server.read` | Secret metadata only: key, configured, version, rotated_at |
| POST | `/api/actions/write-server-secret` | `server.secrets.write` | Write or replace one secret |
| POST | `/api/actions/rotate-server-secret` | `server.secrets.write` | Generate a new value and trigger reload |
| GET | `/api/server/features` | `server.read` | Feature catalog with status, counts, and dependencies |
| GET | `/api/server/features/{id}` | `server.read` | One feature with its keys, secrets, health, and history |
| POST | `/api/actions/test-feature` | `server.manage` | Run one feature's setup check and return a sanitized result |

### 6.1 Request and response rules

- **CFG-017**: Every write MUST include `reason` and follow the existing `dry_run` then `confirm` flow implemented by `ActionButton`.
- **CFG-018**: The dry-run response MUST list affected keys with their reload classes and MUST NOT write Postgres or Vault.
- **CFG-019**: Error responses MUST use the existing `writeAPIError` shape.
- **CFG-020**: Status codes: `400` malformed request, `403` missing permission, `409` version conflict, `422` validation failure, `503` Postgres or Vault unavailable.
- **CFG-021**: Secret write responses MUST contain only `key`, `version`, `created_at`, and `reload_classes`. They MUST NOT echo the value.

### 6.2 Permissions

| Permission | Capability |
|---|---|
| `server.read` | View status, redacted configuration, history, and secret metadata |
| `server.manage` | Edit, apply, and roll back non-secret configuration |
| `server.secrets.write` | Write and rotate secrets; also requires `server.manage` |

Project rules:

- Add constants to `cmd/telesrv-admin/security.go` and `cmd/telesrv-admin/web/src/permissions.tsx`.
- Add labels and hints to `permissionLabels` and a group to `permissionGroups`.
- Add every grantable right to `assignablePermissions()`.
- Keep `server.manage` as the migration right. `server.read` and `server.secrets.write` MUST NOT remove or narrow existing access until the migration phase is complete.

### 6.3 Secret writes and step-up

- **CFG-022**: A secret write MUST require step-up re-authentication of the current operator.
- **CFG-023**: Step-up MUST reuse the existing login credential verification and MUST NOT introduce a second credential store.
- **CFG-024**: Secret writes MUST use Vault KV v2 check-and-set with the version the operator saw; a stale version returns HTTP 409.
- **CFG-025**: Deleting a secret MUST require typing the key name and a reason.

## 7. Vault integration

### 7.1 Bootstrap settings

| Key | Required | Description |
|---|---|---|
| `TELESRV_VAULT_ADDR` | production | Vault base URL |
| `TELESRV_VAULT_ROLE` | production | Kubernetes or AppRole role name |
| `TELESRV_VAULT_NAMESPACE` | no | Vault Enterprise namespace |
| `TELESRV_VAULT_CACERT` | no | CA bundle path |
| `TELESRV_VAULT_AUTH_MOUNT` | no | Default `kubernetes` |
| `TELESRV_CONFIG_MODE` | no | `development` or `production` |

Bootstrap keys MUST NOT be editable in the UI.

### 7.2 Authentication

- Kubernetes deployments MUST use `auth/kubernetes` with the workload ServiceAccount.
- Multi-cluster or zero-trust deployments SHOULD use `auth/jwt` with a SPIFFE JWT-SVID.
- Non-orchestrated deployments MAY use `auth/approle` with response wrapping and a one-time SecretID.
- Long-lived root or admin tokens MUST NOT be configured in the application.

### 7.3 Secret layout

```text
secret/data/telesrv/<environment>/config
database/creds/telesrv-rw
```

- KV v2 path components MUST use `secret/data/...` for reads and writes.
- The application policy MUST grant `read` only on the paths it needs.
- A separate, narrowly scoped policy MAY grant `create`/`update` on the config path to the admin backend.
- Dynamic database credentials MUST use a Vault database role; the Postgres pool MUST rotate connections when the lease changes.

### 7.4 Delivery

- Production Kubernetes SHOULD use the Vault Secrets Operator for static secrets and the Vault SDK for dynamic credentials.
- Non-Kubernetes deployments SHOULD use Vault Agent with file templates.
- Secrets SHOULD be delivered as files on tmpfs with mode `0400`, not as environment variables.
- The admin backend MAY use the Vault SDK directly for write-only secret operations.

### 7.5 Failure behavior

- **CFG-026**: Vault unavailability at startup MUST fail closed in production mode unless a valid cached secret exists.
- **CFG-027**: Vault unavailability after startup MUST keep the last known good secret and MUST alert.
- **CFG-028**: Lease renewal failure MUST be retried with backoff and MUST NOT silently continue with an expired credential.
- **CFG-029**: Secret values MUST never appear in logs, errors, metrics, panic output, or audit rows.

## 8. Admin web UI

### 8.1 Navigation

- Keep one route: `/server-settings`, declared in `cmd/telesrv-admin/web/src/nav.ts`.
- Add sections inside the existing settings layout; do not add a second sidebar row for a sibling concern.
- If a section grows into an independent job, add it as a tab of the Server section and update `nav.ts`, `Routes.tsx`, and the permission table together.

Sections:

```text
Status
Identity
Login Messages
Features
Runtime & Limits
Storage & Media
Integrations
Secrets
Configuration History
Advanced
```

### 8.2 Features overview

The Features section is the primary configuration surface. It MUST render one card per `FeatureSpec`, grouped by `Category` in a stable order.

Each card MUST show:

- title, one-line description, category, and documentation link;
- status chip: `Enabled`, `Disabled`, `Needs setup`, `Degraded`, or `Restart pending`;
- counts: configured keys, changed keys, and configured secrets;
- the enable switch, or an `Always on` label when `EnabledKey` is empty;
- dependency warnings: missing `Requires`, conflicting features, and dependents affected by disabling.

The overview MUST provide:

- search across feature title, registry key, description, and documentation text;
- filters: `All`, `Enabled`, `Disabled`, `Needs setup`, `Changed`, `Restart required`, `Has secrets`, and `Dangerous`;
- a `Changed only` view listing staged changes across all features;
- deep links: `?feature=<id>` opens a feature, `?section=features` focuses the section;
- a sticky change bar: `N changes staged - Review - Apply`.

### 8.3 Feature detail and setup

A feature detail view MUST provide:

1. **Overview**: status, owner, dependencies, documentation, and the data effect of disabling.
2. **Settings**: every registry key owned by the feature, grouped by sub-section and rendered per 8.4.
3. **Secrets**: every secret key owned by the feature, rendered per 8.5. Values are never shown.
4. **Health**: the last setup-check result, timestamp, and sanitized error.
5. **History**: revisions that touched this feature.

The setup wizard MUST open when an operator enables a feature that has `Requires` entries or required secrets:

```text
Prerequisites -> Required secrets -> Settings -> Test -> Review -> Apply
```

Wizard rules:

- A step is complete only after server-side validation passes.
- `Test` is optional when the feature has no `SetupCheck`; otherwise it is recommended and can be skipped only with explicit confirmation.
- `Review` MUST list every changed key, its reload class, and whether a restart is required.
- Closing the wizard with unsaved changes MUST prompt before discarding.

### 8.4 Field rendering

Each field shows:

- key and description;
- current value, or `Configured` for secrets;
- source badge: `Default`, `UI`, `Vault`, or `Env`;
- reload badge: `Applies immediately`, `Rebuilds connection`, or `Restart required`;
- last change actor and timestamp where available;
- inline validation state and the registry default.

Input types MUST follow the registry type:

| Registry type | Editor |
|---|---|
| `TypeBool` | Switch |
| `TypeInt`, `TypeInt64` | Number input with range validation |
| `TypeDuration` | Text input validated with Go duration syntax |
| `TypeEnum` | Select |
| `TypeList` | Token list editor with add/remove |
| `TypeJSON` | Multiline editor with JSON validation |
| `TypeString` | Text input, multiline when the registry marks it |
| Secret | Password input, write-only |

Every field MUST offer `Reset to default` when its value differs from the default.

### 8.5 Secrets section

- Inputs MUST always start empty and MUST use `type="password"`.
- The list shows only key, owning feature, configured state, Vault version, last rotation, and actor.
- There MUST be no reveal, copy, or export action.
- Overwrite and delete MUST open a confirmation dialog with reason and step-up authentication.
- A secret row MUST link to its feature detail view.

### 8.6 History section

- Show revisions with version, actor, reason, timestamp, and per-key changes.
- Secret entries show only `***` plus the Vault version.
- Rollback MUST show a diff and require confirmation.
- A revision that required a restart MUST keep showing `Restart pending` until a later revision records the restart.

### 8.7 Internationalization

- Every user-facing string MUST go through `useI18n()`.
- Add the key to all three language blocks in `cmd/telesrv-admin/web/src/i18n.tsx`: `en`, `zh`, and `ru`.
- Feature titles, descriptions, category names, status labels, wizard steps, and validation messages MUST all be localized.
- Do not add CJK or Cyrillic text to any Go or English-only source file; the translation guard in `internal/translation` enforces this.

### 8.8 Build artifacts

- Run `npm ci && npm run build` in `cmd/telesrv-admin/web`.
- Commit the rebuilt `dist` output and delete superseded hashed assets.
- `cmd/telesrv-admin/server.go` embeds `web/dist`; an unbuilt UI change does not ship.

## 9. Audit

- **CFG-030**: Every applied revision MUST record actor, reason, version, affected keys, and hashes.
- **CFG-031**: Every secret write MUST be recorded in Vault audit logs and in `config_changes` with the key and Vault version only.
- **CFG-032**: The Configuration History UI MUST expose non-secret history to `server.read`.
- **CFG-033**: Export and logs MUST redact every `Spec.Secret` key as `[REDACTED]`.

## 10. Security requirements

- **CFG-034**: No secret may be written to Postgres, disk, or the browser.
- **CFG-035**: The admin session cookie rules and CSRF protections in `cmd/telesrv-admin` MUST apply to every new route.
- **CFG-036**: Secret endpoints MUST be rate-limited.
- **CFG-037**: The Vault token held by the admin backend MUST have the minimum policy needed for write-only secret operations.
- **CFG-038**: Production deployments MUST NOT mount `.env` into containers.
- **CFG-039**: The container hardening requirements in `deploy/docker/compose.yaml` MUST remain unchanged: read-only root filesystem, `cap_drop: ALL`, non-root user, and `pids_limit`.
- **CFG-040**: The entrypoint MUST continue to reject empty or `changeme` secrets.
- **CFG-041**: Break-glass access MUST remain possible through deployment-controlled bootstrap configuration, not through the UI.

## 11. Observability

- Log one line per apply: `config applied version=<n> hot=<n> rebuild=<n> restart=<n> actor=<name>`.
- Never log values for secret keys.
- Expose counters: `config_apply_total{result}`, `config_reload_total{class,result}`, and `config_last_applied_version`.
- Alert on: repeated validation failure, Vault lease renewal failure, revision apply failure, and version divergence between instances.

## 12. Deployment

### 12.1 Production

- Inject bootstrap values through the platform secret mechanism.
- Use Vault Agent or VSO for secrets.
- Do not mount `.env`.
- Keep `deploy/docker/.env` for Compose interpolation only; it is a deployment input, not the application configuration source.

### 12.2 Development

- Keep `.env` and the `.env` editor.
- Keep `TELESRV_CONFIG_MODE=development`.
- Vault is optional; the UI shows secret fields as unavailable.

## 13. Migration plan

| Phase | Deliverable | Exit criteria |
|---|---|---|
| A | Registry and generated `.env.example` | Parity test passes; unknown-key behavior covered |
| B | Postgres store, revisions, and apply/rollback API | Multi-instance convergence test passes |
| C | Admin UI for complete feature configuration | Every feature card, setup wizard, and coverage test passes |
| D | Vault secret write and metadata | No API or log path returns a secret |
| E | Hot reload manager and subscribers | A `Hot` change takes effect without restart |
| F | Permission split, step-up, history UI | RBAC and audit tests pass |
| G | Production mode and `.env` removal | Docker deployment configurable from the UI |

Each phase MUST be independently shippable. Until phase G, `TELESRV_CONFIG_MODE` defaults to `development` and the legacy loader remains authoritative.

## 14. Test plan

### 14.1 Unit tests

- Registry duplicate and invalid default detection.
- Generated `.env.example` equality.
- Feature catalog completeness:
  - every registry key belongs to exactly one feature;
  - every `internal/app` package has a `FeatureSpec`;
  - every `.env.example` group maps to exactly one feature;
  - every `Spec.Secret` key is listed in its feature's `Secrets`;
  - `Requires` and `Conflicts` are acyclic and consistent.
- Precedence in both modes.
- Validation rejects bad values and keeps the old snapshot.
- Enabling a feature with unmet dependencies or missing secrets is rejected.
- Setup checks time out, never return secrets, and never bypass SSRF protection.
- Redaction for every secret key.
- Reload ordering and degraded results.

### 14.2 Postgres integration tests

`internal/store/postgres/server_config_integration_test.go`, skipped unless `TELESRV_TEST_POSTGRES_DSN` is set:

- Transactional revision apply.
- Optimistic concurrency conflict.
- Rollback creates a new revision.
- Snapshot and change rows never contain secret plaintext.

### 14.3 Vault integration tests

Skipped unless `TELESRV_TEST_VAULT_ADDR` is set:

- KV v2 read and CAS write.
- Missing permission returns a clear error.
- Unavailable Vault keeps the last known good value.
- Secret values never appear in returned errors.

### 14.4 Admin UI tests

- Permission matrix renders the correct sections.
- Secret inputs never receive a value.
- All strings exist in `en`, `zh`, and `ru`.
- Apply dialog shows reload classes and restart warnings.
- Feature search, filters, deep links, and the changed-only view work.
- The setup wizard blocks apply when a required secret or dependency is missing.
- Disabling a feature shows its data effect before applying.

### 14.5 Manual acceptance

1. Change a `Hot` setting in the UI and observe the new behavior without restart.
2. Change a `Restart` setting and confirm the UI reports that a restart is required.
3. Write a secret, confirm it is not readable anywhere, rotate it, and confirm the dependent service reconnects.
4. Stop Vault and confirm the running server keeps working with the last known good secret.
5. Roll back a revision and confirm the previous behavior returns.
6. Log in as an operator without `server.secrets.write` and confirm secret writes are rejected.
7. Open every feature card and confirm that every registry key for that feature is reachable from the UI.
8. Enable a feature with a missing dependency and confirm the wizard blocks it with an actionable message.
9. Run a setup check for an integration with bad credentials and confirm the error is sanitized.

## 15. Definition of done

The change is complete only when all of the following pass:

```sh
gofmt -l .                       # must print nothing
go vet ./...
go test ./... -count=1
sqlc generate                    # generated code committed
cd cmd/telesrv-admin/web && npm ci && npm run build
python3 scripts/gen_admin_panel_doc_tables.py --write
```

Additional checks:

- `docs/admin-panel-api.en.md` and `docs/admin-panel-api.ru.md` regenerated.
- `dist` rebuilt and superseded assets removed.
- No CJK or Cyrillic outside the allowed localization paths.
- `docs/configuration.en.md` updated: it currently states that all settings require a restart, which becomes false for `Hot` and `Rebuild` settings.
- The change is described in a new English document; localized versions are optional and, if added, MUST be named `*.zh-CN.md` or `*.ru.md`.

## 16. Acceptance criteria

- [ ] Every configuration key is registered exactly once.
- [ ] Every `internal/app` package has a FeatureSpec, and every `.env.example` group maps to exactly one feature.
- [ ] Every feature exposes all of its registry keys, secrets, dependencies, and disable effect in the UI.
- [ ] The setup wizard blocks enabling a feature with unmet dependencies or missing required secrets.
- [ ] Feature search, filters, deep links, and the changed-only view work.
- [ ] `.env.example` is generated and up to date.
- [ ] No API response, log line, export, or audit row contains a secret value.
- [ ] Invalid configuration never replaces a valid snapshot.
- [ ] Vault and Postgres outages preserve the last known good configuration.
- [ ] `Hot` changes take effect without a restart.
- [ ] `Restart` changes are never applied silently.
- [ ] Every change has an actor, reason, version, and rollback path.
- [ ] RBAC denies secret writes without `server.secrets.write`.
- [ ] Multiple instances converge on the same revision.
- [ ] Development mode still runs with only `.env`.

## 17. Open questions

- Whether the global Audit Log page should union `admin_commands` and `config_changes`, or whether Configuration History remains a separate surface. The default is a separate surface until the audit read model is extended.
- Whether secret rotation should be scheduled by Vault or triggered by the UI. The default is UI-triggered with Vault lease renewal.
- Whether multi-region deployments should keep Postgres as the configuration store or replace it with Consul. The default is Postgres for the monolith and Consul only for multi-region.

## 18. References

- [configuration.en.md](configuration.en.md) - current configuration reference and precedence.
- [admin-panel-api.en.md](admin-panel-api.en.md) - generated admin API route and permission tables.
- [abuse-hardening.md](abuse-hardening.md) - existing security posture.
- `AGENTS.md` - repository module map and contribution rules.
- `internal/config/config.go` - current loader and validation.
- `internal/procctl/env.go` - current `.env` editor implementation.
- `cmd/telesrv-admin/serversettings.go` - current Server Settings handlers.

## Appendix A - Feature coverage baseline

This table is the initial completeness baseline. It is normative for coverage, not for the exact key split: the implementing PR MUST correct an `Owner` that does not match the final package layout and MUST update this table when a feature is split or merged. `Mixed` means the feature contains both `Hot` and `Restart`/`Rebuild` keys. `Secrets` means at least one Vault-backed key; the exact keys are declared by `Spec.Secret`.

| Feature ID | Template group or source | Owner | Secrets | Reload profile | Setup check |
|---|---|---|---|---|---|
| `server-networking` | Server & Network | `cmd/telesrv`, `internal/mtprotoedge` | no | Restart | Listener bind and advertise-IP sanity |
| `logging` | Logging | `internal/observability` | no | Hot | none |
| `websocket` | WebSocket | `internal/mtprotoedge` | no | Mixed | Origin allow-list validation |
| `login-codes` | Phone Login Codes | `internal/app/auth` | yes | Hot | OTP delivery dry check |
| `rpc-budgets` | Advanced: Connection & RPC Budgets | `internal/mtprotoedge` | no | Restart | none |
| `otp-delivery` | SMS / OTP Delivery | `internal/otpdelivery` | yes | Hot | Webhook ping |
| `email-login` | Email Login & Signup | `internal/app/auth` | no | Hot | Requires SMTP |
| `smtp` | SMTP (Outgoing Email) | `internal/otpdelivery/smtp` | yes | Hot | Connect and EHLO |
| `public-links` | Public Links | `internal/links` | no | Restart | URL reachability |
| `branding` | Branding | `internal/branding` | no | Hot | none |
| `premium` | Branding (Premium keys) | `internal/app/premium` | no | Hot | Plan-list validation |
| `client-updates` | Client Updates | `cmd/telesrv-update` | no | Restart | Update URL reachability |
| `app-links` | Public App Links & Notices | `internal/links` | no | Hot | Scheme and URL validation |
| `admin-panel` | Admin Panel | `internal/adminapi`, `cmd/telesrv-admin` | yes | Mixed | Session-key length and listener |
| `database-redis` | Database & Redis | `internal/store/postgres`, `internal/store/redisstore` | yes | Restart | Ping |
| `retention` | Advanced: Retention & GC | `internal/app/ephemeral` | no | Hot | none |
| `serverless` | Telegram Serverless (tgcloud) | `internal/serverless` | yes | Mixed | Management API ping |
| `push` | Push notifications | `internal/push` | yes | Hot | Provider credential check |
| `authkey-cache` | Advanced: Auth Key Cache | `internal/mtprotoedge` | no | Hot | none |
| `maps` | Maps | `internal/app/files` | yes | Hot | Tile fetch |
| `geoip` | GeoIP | `internal/geoip` | yes | Hot | Provider lookup |
| `seed-data` | Seed Directories | `cmd/telesrv` | no | Restart | Directories exist |
| `stars-gifts` | Star Gifts & Economy | `internal/app/stargifts` | no | Hot | none |
| `ton-wallet` | In-App TON Wallet | `internal/app/wallet` | yes | Hot | Key parse |
| `ton-network` | Real TON Network | `internal/app/wallet` | yes | Mixed | RPC chain check |
| `account-rating` | Account Rating | `internal/app/rating` | no | Hot | none |
| `collectible-usernames` | Collectible Usernames | `internal/app/usernames` | no | Hot | none |
| `donations` | Crypto donations | `internal/app/donations` | yes | Rebuild | RPC check |
| `verification` | Verification | `internal/app/verification` | no | Hot | none |
| `bot-verification` | Bot Verification (Third-Party) | `internal/app/botverification` | no | Hot | none |
| `storage-media` | Storage & Media | `internal/app/files` | yes | Mixed | Bucket head |
| `abuse-hardening` | Abuse hardening | `internal/app/moderation` | no | Hot | none |
| `media-seed` | Media Seed Directories | `cmd/telesrv` | no | Restart | Directories exist |
| `public-web` | Public Web Listener | `internal/web` | no | Restart | Listener probe |
| `dev-checkout` | Development Checkout | `internal/app/paymentproviders` | no | Hot | Must be disabled in production |
| `payment-providers` | Payment providers | `internal/app/paymentproviders` | yes | Rebuild | Provider credential check |
| `telegram-login` | Telegram Login (OIDC) | `internal/app/telegramlogin` | yes | Restart | Key parse |
| `ai-translation` | AI & Translation | `internal/app/ai` | yes | Hot | Provider ping |
| `sfu` | Registry only (missing from the template) | `internal/sfu` | no | Restart | UDP bind |
| `turn` | Registry only (missing from the template) | `internal/turnsrv` | yes | Restart | UDP bind |
| `livestream` | Registry only (missing from the template) | `internal/app/livestream` | no | Restart | ffmpeg presence |

## Appendix B - Status derivation

The UI MUST derive a feature status from server data, never from local guesses:

| Status | Condition |
|---|---|
| `Disabled` | `EnabledKey` is false or absent. |
| `Needs setup` | Enabled, but a required secret is missing or a `Requires` feature is disabled. |
| `Restart pending` | An applied revision changed a `Restart` key for this feature. |
| `Error` | The last setup check failed with a credential or configuration error. |
| `Degraded` | The last setup check failed for a non-credential reason, or a `Rebuild` subscriber failed. |
| `Enabled` | Enabled, prerequisites satisfied, and the last setup check is absent or successful. |

The first matching row wins. A feature is never shown as `Enabled` while a higher row matches.
