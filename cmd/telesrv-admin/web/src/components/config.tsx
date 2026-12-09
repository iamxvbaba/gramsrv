import { ChevronRight, CircleAlert, KeyRound, Loader2, RotateCcw, Search, ShieldAlert, Trash2, X } from "lucide-react";
import { useCallback, useEffect, useMemo, useState } from "react";
import { createPortal } from "react-dom";
import { api, errorMessage } from "../api";
import { usePermissions, permissionServerSecretsWrite } from "../permissions";
import { ActionButton } from "./ActionButton";
import { Alert, Badge, LoadingSurface, SectionHead } from "./ui";
import { useI18n } from "../i18n";
import type {
  CommandResult,
  ConfigFeature,
  ConfigFeatureDetail,
  ConfigField,
  ConfigReload,
  ConfigRevision,
  ConfigSecretMeta
} from "../types";

// Configuration Center front end (docs/configuration-center.md). The Features
// section is the primary surface: one card per FeatureSpec, staged edits kept
// client-side until a single audited apply, and a prerequisite gate that blocks
// enabling a feature whose dependencies or required secrets are unmet.

type Staged = Record<string, string | null>;

function humanize(slug: string): string {
  return slug
    .split(/[-_]/)
    .filter(Boolean)
    .map((word) => word.charAt(0).toUpperCase() + word.slice(1))
    .join(" ");
}

// tLabel uses the i18n key when a translation exists and otherwise falls back to
// a humanized slug, so a feature added on the server renders sensibly before its
// strings are translated.
function tLabel(t: (key: string) => string, key: string, slug: string): string {
  const translated = t(key);
  return translated === key ? humanize(slug) : translated;
}

const categoryOrder = ["Core", "Messaging", "Economy", "Integrations", "Media", "Security", "Developer"];

function statusTone(status: string): "good" | "warn" | "neutral" {
  if (status === "enabled") return "good";
  if (status === "needs_setup" || status === "restart_pending") return "warn";
  return "neutral";
}

function reloadTone(reload: ConfigReload): "good" | "warn" | "neutral" {
  if (reload === "restart") return "warn";
  if (reload === "rebuild") return "warn";
  return "good";
}

export function ConfigFeatures({ search }: { search?: URLSearchParams }) {
  const { t } = useI18n();
  const [version, setVersion] = useState(0);
  const [fields, setFields] = useState<ConfigField[]>([]);
  const [features, setFeatures] = useState<ConfigFeature[]>([]);
  const [staged, setStaged] = useState<Staged>({});
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);
  const [needle, setNeedle] = useState("");
  const [filter, setFilter] = useState("all");
  const [changedOnly, setChangedOnly] = useState(false);
  const [openId, setOpenId] = useState<string>(search?.get("feature") ?? "");
  const [wizardId, setWizardId] = useState("");

  const load = useCallback(async () => {
    setLoading(true);
    setError("");
    try {
      const [config, featureList] = await Promise.all([api.serverConfig(), api.serverFeatures()]);
      setVersion(config.version);
      setFields(config.fields);
      setFeatures(featureList.features);
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const stagedCount = Object.keys(staged).length;

  const fieldByKey = useMemo(() => {
    const map: Record<string, ConfigField> = {};
    for (const field of fields) map[field.key] = field;
    return map;
  }, [fields]);

  const featureById = useMemo(() => {
    const map: Record<string, ConfigFeature> = {};
    for (const feature of features) map[feature.id] = feature;
    return map;
  }, [features]);

  const q = needle.trim().toLowerCase();
  const visible = useMemo(() => {
    return features.filter((feature) => {
      if (changedOnly && feature.changed_count === 0 && !featureChangedByStaged(feature, staged)) return false;
      if (filter === "enabled" && !feature.enabled) return false;
      if (filter === "disabled" && feature.enabled) return false;
      if (filter === "needs_setup" && feature.status !== "needs_setup") return false;
      if (filter === "restart" && !feature.restart_pending) return false;
      if (filter === "secrets" && feature.secret_count === 0) return false;
      if (filter === "dangerous" && feature.danger === "normal") return false;
      if (!q) return true;
      if (feature.title.toLowerCase().includes(q) || feature.id.includes(q) || feature.description.toLowerCase().includes(q)) return true;
      return (feature.keys ?? []).some((key) => key.toLowerCase().includes(q));
    });
  }, [features, filter, changedOnly, q, staged]);

  const grouped = useMemo(() => {
    const map: Record<string, ConfigFeature[]> = {};
    for (const feature of visible) {
      (map[feature.category] ??= []).push(feature);
    }
    const categories = Object.keys(map).sort((a, b) => {
      const ia = categoryOrder.indexOf(a);
      const ib = categoryOrder.indexOf(b);
      return (ia === -1 ? 99 : ia) - (ib === -1 ? 99 : ib);
    });
    return categories.map((category) => ({ category, items: map[category] }));
  }, [visible]);

  const open = openId ? featureById[openId] : undefined;

  if (open) {
    return (
      <ConfigFeatureDetailView
        feature={open}
        fields={fields.filter((field) => field.feature === open.id)}
        fieldByKey={fieldByKey}
        featureById={featureById}
        staged={staged}
        setStaged={setStaged}
        version={version}
        onBack={() => setOpenId("")}
        onRefresh={load}
      />
    );
  }

  return (
    <>
      <section className="section-block settings-panel">
        <SectionHead
          title={t("config.featuresTitle")}
          text={t("config.featuresHint")}
          action={
            <div className="config-toolbar">
              <label className="searchbox settings-search">
                <Search size={15} />
                <input value={needle} onChange={(event) => setNeedle(event.target.value)} placeholder={t("config.searchFeatures")} />
              </label>
              <select className="config-select" value={filter} onChange={(event) => setFilter(event.target.value)} aria-label={t("config.filter")}>
                <option value="all">{t("config.filterAll")}</option>
                <option value="enabled">{t("config.filterEnabled")}</option>
                <option value="disabled">{t("config.filterDisabled")}</option>
                <option value="needs_setup">{t("config.filterNeedsSetup")}</option>
                <option value="restart">{t("config.filterRestart")}</option>
                <option value="secrets">{t("config.filterSecrets")}</option>
                <option value="dangerous">{t("config.filterDangerous")}</option>
              </select>
              <label className="gift-switch">
                <input type="checkbox" checked={changedOnly} onChange={(event) => setChangedOnly(event.target.checked)} />
                <span className="gift-switch-track" aria-hidden="true"><span /></span>
                <span>{t("config.changedOnly")}</span>
              </label>
            </div>
          }
        />
        {error && <Alert>{error}</Alert>}
        {loading ? (
          <LoadingSurface label={t("common.loading")} />
        ) : (
          grouped.map((group) => (
            <div key={group.category} className="config-category">
              <div className="settings-nav-label">{tLabel(t, `featureCategory.${group.category}`, group.category)}</div>
              <div className="config-card-grid">
                {group.items.map((feature) => (
                  <FeatureCard
                    key={feature.id}
                    feature={feature}
                    staged={staged}
                    onOpen={() => setOpenId(feature.id)}
                    onToggle={(next) => {
                      if (next) {
                        const gate = enableGate(feature, featureById);
                        if (gate) {
                          setWizardId(feature.id);
                          return;
                        }
                      }
                      if (feature.enabled_key) {
                        setStaged((prev) => ({ ...prev, [feature.enabled_key!]: next ? "true" : "false" }));
                      }
                    }}
                  />
                ))}
              </div>
            </div>
          ))
        )}
      </section>

      {stagedCount > 0 && (
        <div className="config-staged-bar" role="status">
          <span>{t("config.stagedCount", { count: stagedCount })}</span>
          <button className="btn compact-btn" type="button" onClick={() => setStaged({})}>
            {t("config.discard")}
          </button>
          <ActionButton
            tone="primary"
            label={t("config.apply")}
            path="/api/actions/apply-server-config"
            payload={() => ({ expected_version: version, changes: staged })}
            onDone={() => {
              setStaged({});
              void load();
            }}
          />
        </div>
      )}

      {wizardId && featureById[wizardId] && (
        <FeatureWizard
          feature={featureById[wizardId]}
          featureById={featureById}
          onClose={() => setWizardId("")}
        />
      )}
    </>
  );
}

// featureChangedByStaged reports whether a pending edit touches this feature.
function featureChangedByStaged(feature: ConfigFeature, staged: Staged): boolean {
  return (feature.keys ?? []).some((key) => key in staged) || (feature.enabled_key ? feature.enabled_key in staged : false);
}

// enableGate returns a reason string when a feature cannot be enabled yet, or
// "" when it may. It encodes CFG-046 (unmet Requires) and CFG-047 (a required
// secret is not configured).
function enableGate(feature: ConfigFeature, featureById: Record<string, ConfigFeature>): string {
  for (const dep of feature.requires ?? []) {
    const required = featureById[dep];
    if (required && !required.enabled) {
      return `requires ${required.id}`;
    }
  }
  if (feature.secret_count > 0) {
    return "requires secrets to be configured";
  }
  return "";
}

function FeatureCard({
  feature,
  staged,
  onOpen,
  onToggle
}: {
  feature: ConfigFeature;
  staged: Staged;
  onOpen: () => void;
  onToggle: (next: boolean) => void;
}) {
  const { t } = useI18n();
  const stagedEnabled = feature.enabled_key && feature.enabled_key in staged
    ? staged[feature.enabled_key] === "true"
    : feature.enabled;
  const changed = featureChangedByStaged(feature, staged);
  return (
    <article className={`config-card${changed ? " changed" : ""}`}>
      <div className="config-card-head">
        <div>
          <h3>{tLabel(t, feature.title, feature.id)}</h3>
          <p>{tLabel(t, feature.description, feature.id)}</p>
        </div>
        <Badge tone={statusTone(feature.status)}>{t(`config.status.${feature.status}`)}</Badge>
      </div>
      <div className="config-card-meta">
        <span>{t("config.keyCount", { count: feature.key_count })}</span>
        {feature.changed_count > 0 && <span>{t("config.changedCount", { count: feature.changed_count })}</span>}
        {feature.secret_count > 0 && <span>{t("config.secretCount", { count: feature.secret_count })}</span>}
        {feature.danger !== "normal" && (
          <span className="config-danger"><ShieldAlert size={13} /> {t(`config.danger.${feature.danger}`)}</span>
        )}
      </div>
      {(feature.requires?.length ?? 0) > 0 && (
        <div className="config-card-deps">
          {t("config.requires")}: {feature.requires!.map((id) => tLabel(t, `feature.${id}.title`, id)).join(", ")}
        </div>
      )}
      <div className="config-card-actions">
        {feature.always_on ? (
          <span className="badge">{t("config.alwaysOn")}</span>
        ) : (
          <label className="gift-switch">
            <input type="checkbox" checked={stagedEnabled} onChange={(event) => onToggle(event.target.checked)} />
            <span className="gift-switch-track" aria-hidden="true"><span /></span>
            <span>{stagedEnabled ? t("common.enabled") : t("common.disabled")}</span>
          </label>
        )}
        <button className="btn compact-btn icon-text" type="button" onClick={onOpen}>
          {t("config.open")} <ChevronRight size={14} />
        </button>
      </div>
    </article>
  );
}

function ConfigFeatureDetailView({
  feature,
  fields,
  fieldByKey,
  featureById,
  staged,
  setStaged,
  version,
  onBack,
  onRefresh
}: {
  feature: ConfigFeature;
  fields: ConfigField[];
  fieldByKey: Record<string, ConfigField>;
  featureById: Record<string, ConfigFeature>;
  staged: Staged;
  setStaged: React.Dispatch<React.SetStateAction<Staged>>;
  version: number;
  onBack: () => void;
  onRefresh: () => Promise<void>;
}) {
  const { t } = useI18n();
  const [detail, setDetail] = useState<ConfigFeatureDetail | null>(null);
  const [error, setError] = useState("");

  useEffect(() => {
    let cancelled = false;
    api
      .serverFeature(feature.id)
      .then((value) => {
        if (!cancelled) setDetail(value);
      })
      .catch((err) => {
        if (!cancelled) setError(errorMessage(err));
      });
    return () => {
      cancelled = true;
    };
  }, [feature.id]);

  const stagedCount = Object.keys(staged).length;

  return (
    <section className="section-block settings-panel">
      <SectionHead
        title={tLabel(t, feature.title, feature.id)}
        text={tLabel(t, feature.description, feature.id)}
        action={
          <button className="btn compact-btn" type="button" onClick={onBack}>
            {t("config.backToFeatures")}
          </button>
        }
      />
      {error && <Alert>{error}</Alert>}
      <div className="config-detail-meta">
        <Badge tone={statusTone(feature.status)}>{t(`config.status.${feature.status}`)}</Badge>
        <span>{t("config.owner")}: <code className="mono">{feature.owner}</code></span>
        {feature.docs && <span>{t("config.docs")}: <code className="mono">{feature.docs}</code></span>}
        <span>{t("config.disableMode")}: {t(`config.disable.${feature.disable_mode}`)}</span>
      </div>

      {(feature.requires?.length ?? 0) > 0 && (
        <div className="config-detail-block">
          <h4>{t("config.prerequisites")}</h4>
          <ul className="config-list">
            {feature.requires!.map((id) => {
              const dep = featureById[id];
              return (
                <li key={id}>
                  {tLabel(t, `feature.${id}.title`, id)} —{" "}
                  {dep?.enabled ? <Badge tone="good">{t("config.status.enabled")}</Badge> : <Badge tone="warn">{t("config.status.disabled")}</Badge>}
                </li>
              );
            })}
          </ul>
        </div>
      )}

      <div className="config-detail-block">
        <h4>{t("config.settings")}</h4>
        {fields.length === 0 ? (
          <p className="muted-lead">{t("config.noKeys")}</p>
        ) : (
          fields.map((field) => (
            <ConfigFieldRow
              key={field.key}
              field={field}
              stagedValue={field.key in staged ? staged[field.key] : undefined}
              onChange={(value) => setStaged((prev) => ({ ...prev, [field.key]: value }))}
              onReset={() => setStaged((prev) => ({ ...prev, [field.key]: null }))}
            />
          ))
        )}
      </div>

      {detail && detail.secrets.length > 0 && (
        <div className="config-detail-block">
          <h4>{t("config.secretsTitle")}</h4>
          <SecretList
            secrets={detail.secrets}
            onChanged={() => {
              api.serverFeature(feature.id).then(setDetail).catch((err) => setError(errorMessage(err)));
            }}
          />
        </div>
      )}

      {detail && (
        <div className="config-detail-block">
          <h4>{t("config.featureHistory")}</h4>
          {(detail.history ?? []).length === 0 ? (
            <p className="muted-lead">{t("config.noHistory")}</p>
          ) : (
            <ul className="config-list">
              {(detail.history ?? []).map((revision) => (
                <li key={revision} className="mono">v{revision}</li>
              ))}
            </ul>
          )}
        </div>
      )}

      {stagedCount > 0 && (
        <div className="config-staged-bar" role="status">
          <span>{t("config.stagedCount", { count: stagedCount })}</span>
          <button className="btn compact-btn" type="button" onClick={() => setStaged({})}>
            {t("config.discard")}
          </button>
          <ActionButton
            tone="primary"
            label={t("config.apply")}
            path="/api/actions/apply-server-config"
            payload={() => ({ expected_version: version, changes: staged })}
            onDone={() => {
              setStaged({});
              void onRefresh();
            }}
          />
        </div>
      )}
    </section>
  );
}

function ConfigFieldRow({
  field,
  stagedValue,
  onChange,
  onReset
}: {
  field: ConfigField;
  stagedValue: string | null | undefined;
  onChange: (value: string) => void;
  onReset: () => void;
}) {
  const { t } = useI18n();
  const current = stagedValue === undefined || stagedValue === null ? field.value : stagedValue;
  const differs = stagedValue !== undefined ? stagedValue !== field.default : field.changed;
  const booleanValue = current === "true" || current === "1";
  const envPinned = field.source === "environment";

  return (
    <div className="form-field env-field config-field">
      <span className="config-field-head">
        <span className="mono">{field.key}</span>
        <span className="config-field-badges">
          <Badge tone={field.source === "ui" ? "good" : envPinned ? "warn" : "neutral"}>{t(`config.source.${field.source}`)}</Badge>
          <Badge tone={reloadTone(field.reload)}>{t(`config.reload.${field.reload}`)}</Badge>
        </span>
      </span>
      {field.description && <span className="env-field-desc">{field.description}</span>}
      {envPinned ? (
        <>
          <input value={current} readOnly disabled />
          <span className="field-warning">{t("config.envPinned")}</span>
        </>
      ) : (
        renderFieldEditor(field, current, booleanValue, onChange)
      )}
      <span className="config-field-foot">
        <span className="env-field-desc">{t("config.default")}: <code className="mono">{field.default || "—"}</code></span>
        {differs && !envPinned && (
          <button className="btn compact-btn icon-text" type="button" onClick={onReset}>
            <RotateCcw size={13} /> {t("config.resetToDefault")}
          </button>
        )}
      </span>
    </div>
  );
}

function renderFieldEditor(field: ConfigField, current: string, booleanValue: boolean, onChange: (value: string) => void) {
  if (field.type === "bool") {
    return (
      <label className="gift-switch">
        <input type="checkbox" checked={booleanValue} onChange={(event) => onChange(event.target.checked ? "true" : "false")} />
        <span className="gift-switch-track" aria-hidden="true"><span /></span>
        <span>{booleanValue ? "true" : "false"}</span>
      </label>
    );
  }
  if (field.type === "enum") {
    return (
      <select className="config-select" value={current} onChange={(event) => onChange(event.target.value)}>
        {(field.enum ?? []).map((option) => (
          <option key={option} value={option}>{option}</option>
        ))}
      </select>
    );
  }
  if (field.type === "int" || field.type === "int64") {
    return <input type="number" value={current} onChange={(event) => onChange(event.target.value)} />;
  }
  if (field.type === "json" || field.description.length > 120) {
    return <textarea rows={4} value={current} onChange={(event) => onChange(event.target.value)} />;
  }
  return (
    <input
      type={field.secret ? "password" : "text"}
      value={field.secret ? "" : current}
      placeholder={field.secret ? "••••••" : undefined}
      onChange={(event) => onChange(event.target.value)}
    />
  );
}

function SecretList({
  secrets,
  onChanged
}: {
  secrets: ConfigSecretMeta[];
  onChanged?: () => void;
}) {
  const { t } = useI18n();
  const { can } = usePermissions();
  const canWrite = can(permissionServerSecretsWrite);
  const [editor, setEditor] = useState<{ secret: ConfigSecretMeta; mode: SecretMode } | null>(null);
  return (
    <>
      <div className="table-wrap">
        <table className="data-table">
          <thead>
            <tr>
              <th>{t("config.secretKey")}</th>
              <th>{t("config.secretConfigured")}</th>
              <th>{t("config.secretVersion")}</th>
              {canWrite && <th>{t("config.secretActions")}</th>}
            </tr>
          </thead>
          <tbody>
            {secrets.map((secret) => (
              <tr key={secret.key}>
                <td className="mono">{secret.key}</td>
                <td>{secret.configured ? <Badge tone="good">{t("common.yes")}</Badge> : <Badge>{t("common.no")}</Badge>}</td>
                <td>{secret.version || "—"}</td>
                {canWrite && (
                  <td>
                    <div className="gift-table-actions">
                      <button className="btn compact-btn icon-text" type="button" onClick={() => setEditor({ secret, mode: "write" })}>
                        <KeyRound size={13} /> {t("config.secretWrite")}
                      </button>
                      <button className="btn compact-btn" type="button" onClick={() => setEditor({ secret, mode: "rotate" })} disabled={!secret.configured}>
                        {t("config.secretRotate")}
                      </button>
                      <button className="btn danger compact-btn icon-text" type="button" onClick={() => setEditor({ secret, mode: "delete" })} disabled={!secret.configured}>
                        <Trash2 size={13} /> {t("config.secretDelete")}
                      </button>
                    </div>
                  </td>
                )}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {editor && (
        <SecretEditorModal
          secret={editor.secret}
          mode={editor.mode}
          onClose={() => setEditor(null)}
          onDone={() => {
            setEditor(null);
            onChanged?.();
          }}
        />
      )}
    </>
  );
}

type SecretMode = "write" | "rotate" | "delete";

// SecretEditorModal writes, rotates or deletes one secret. It follows the same
// dry-run then confirm flow as every audited action, and includes the step-up
// password the backend requires for secret changes (CFG-022). The value field is
// always empty and never prefilled (CFG §8.5).
function SecretEditorModal({
  secret,
  mode,
  onClose,
  onDone
}: {
  secret: ConfigSecretMeta;
  mode: SecretMode;
  onClose: () => void;
  onDone: () => void;
}) {
  const { t } = useI18n();
  const [value, setValue] = useState("");
  const [reason, setReason] = useState("");
  const [password, setPassword] = useState("");
  const [confirmKey, setConfirmKey] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [result, setResult] = useState<CommandResult | null>(null);

  const path =
    mode === "write"
      ? "/api/actions/write-server-secret"
      : mode === "rotate"
        ? "/api/actions/rotate-server-secret"
        : "/api/actions/delete-server-secret";

  function payload(confirm: boolean): Record<string, unknown> {
    const base: Record<string, unknown> = {
      key: secret.key,
      expected_version: secret.version,
      reason: reason.trim(),
      password,
      confirm
    };
    if (mode === "write") {
      base.value = value;
    }
    if (mode === "delete") {
      base.confirm_key = confirmKey.trim();
    }
    return base;
  }

  async function run(confirm: boolean) {
    if (!reason.trim()) {
      setError(t("action.reasonRequired"));
      return;
    }
    setBusy(true);
    setError("");
    try {
      const response = await api.action(path, payload(confirm));
      setResult(response);
      if (confirm) {
        onDone();
      }
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  }

  const canConfirm = !!result?.dry_run && !result.error;
  const title = mode === "write" ? t("config.secretWrite") : mode === "rotate" ? t("config.secretRotate") : t("config.secretDelete");

  return createPortal(
    <div className="modal-backdrop" role="presentation">
      <section className="modal command-modal" role="dialog" aria-modal="true" aria-label={title}>
        <div className="modal-head">
          <div>
            <div className="eyebrow">{t("config.secretsTitle")}</div>
            <h2>{title}</h2>
            <div className="mono muted-lead">{secret.key}</div>
          </div>
          <button className="icon-btn" type="button" onClick={onClose} aria-label={t("common.close")}>
            <X size={15} />
          </button>
        </div>
        <div className="command-body">
          {mode === "write" && (
            <label className="form-field">
              <span>{t("config.secretValue")}</span>
              <input type="password" autoComplete="new-password" value={value} onChange={(event) => setValue(event.target.value)} />
            </label>
          )}
          {mode === "delete" && (
            <>
              <Alert>{t("config.secretDeleteHint")}</Alert>
              <label className="form-field">
                <span>{t("config.secretConfirmKey", { key: secret.key })}</span>
                <input value={confirmKey} onChange={(event) => setConfirmKey(event.target.value)} />
              </label>
            </>
          )}
          <label className="form-field">
            <span>{t("action.reason")}</span>
            <textarea rows={2} value={reason} onChange={(event) => setReason(event.target.value)} />
          </label>
          <label className="form-field">
            <span>{t("config.secretStepUp")}</span>
            <input type="password" autoComplete="current-password" value={password} onChange={(event) => setPassword(event.target.value)} />
            <span className="env-field-desc">{t("config.secretStepUpHint")}</span>
          </label>
          {error && <Alert>{error}</Alert>}
          {result && (
            <div className="result-box">
              <div className="result-title">
                {result.error ? <CircleAlert size={16} /> : <Badge tone="good">{t("action.status")}</Badge>}
                <strong>{result.message || result.error || t("action.result")}</strong>
              </div>
            </div>
          )}
        </div>
        <div className="modal-actions">
          <button className="btn" type="button" onClick={onClose} disabled={busy}>
            {t("common.close")}
          </button>
          <button className="btn icon-text" type="button" onClick={() => void run(false)} disabled={busy}>
            {busy ? <Loader2 size={15} className="spin" /> : null}
            {t("action.runDry")}
          </button>
          <button className={`btn ${mode === "delete" ? "danger" : "primary"} icon-text`} type="button" onClick={() => void run(true)} disabled={busy || !canConfirm}>
            {mode === "delete" ? <Trash2 size={15} /> : <KeyRound size={15} />}
            {t("action.confirm")}
          </button>
        </div>
      </section>
    </div>,
    document.body
  );
}

// FeatureWizard is the setup gate shown when an operator enables a feature
// whose prerequisites (CFG-046) or required secrets (CFG-047) are unmet. It
// states what is missing and blocks apply until they are satisfied.
function FeatureWizard({
  feature,
  featureById,
  onClose
}: {
  feature: ConfigFeature;
  featureById: Record<string, ConfigFeature>;
  onClose: () => void;
}) {
  const { t } = useI18n();
  const missingDeps = (feature.requires ?? []).filter((id) => !featureById[id]?.enabled);
  const needsSecrets = feature.secret_count > 0;
  return createPortal(
    <div className="modal-backdrop" role="presentation">
      <section className="modal command-modal" role="dialog" aria-modal="true" aria-label={t("config.wizardTitle")}>
        <div className="modal-head">
          <div>
            <div className="eyebrow">{t("config.wizardEyebrow")}</div>
            <h2>{tLabel(t, feature.title, feature.id)}</h2>
          </div>
          <button className="icon-btn" type="button" onClick={onClose} aria-label={t("common.close")}>
            <X size={15} />
          </button>
        </div>
        <div className="command-body">
          <ol className="config-wizard-steps">
            <li>{t("config.wizardPrereq")}</li>
            <li>{t("config.wizardSecrets")}</li>
            <li>{t("config.wizardReview")}</li>
          </ol>
          <Alert>
            <CircleAlert size={14} /> {t("config.wizardBlocked")}
          </Alert>
          {missingDeps.length > 0 && (
            <div>
              <strong>{t("config.prerequisites")}</strong>
              <ul className="config-list">
                {missingDeps.map((id) => (
                  <li key={id}>{tLabel(t, `feature.${id}.title`, id)}</li>
                ))}
              </ul>
            </div>
          )}
          {needsSecrets && (
            <p className="muted-lead">{t("config.wizardNeedsSecrets", { count: feature.secret_count })}</p>
          )}
        </div>
        <div className="modal-actions">
          <button className="btn" type="button" onClick={onClose}>
            {t("common.close")}
          </button>
          <button className="btn primary" type="button" disabled>
            {t("config.apply")}
          </button>
        </div>
      </section>
    </div>,
    document.body
  );
}

export function ConfigSecrets() {
  const { t } = useI18n();
  const [secrets, setSecrets] = useState<ConfigSecretMeta[]>([]);
  const [vaultAvailable, setVaultAvailable] = useState(false);
  const [vaultHint, setVaultHint] = useState("");
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);

  const load = useCallback(() => {
    setLoading(true);
    api
      .serverSecrets()
      .then((response) => {
        setSecrets(response.secrets);
        setVaultAvailable(response.vault_available);
        setVaultHint(response.vault_hint ?? "");
      })
      .catch((err) => setError(errorMessage(err)))
      .finally(() => setLoading(false));
  }, []);

  useEffect(() => {
    load();
  }, [load]);

  return (
    <section className="section-block settings-panel">
      <SectionHead title={t("config.secretsTitle")} text={t("config.secretsHint")} />
      {error && <Alert>{error}</Alert>}
      {!vaultAvailable && <Alert>{t("config.vaultUnavailable")}{vaultHint ? ` — ${vaultHint}` : ""}</Alert>}
      {loading ? <LoadingSurface label={t("common.loading")} /> : <SecretList secrets={secrets} onChanged={load} />}
    </section>
  );
}

export function ConfigHistory() {
  const { t } = useI18n();
  const [revisions, setRevisions] = useState<ConfigRevision[]>([]);
  const [currentVersion, setCurrentVersion] = useState(0);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);

  const load = useCallback(async () => {
    setLoading(true);
    setError("");
    try {
      const [config, history] = await Promise.all([
        api.serverConfig(),
        api.serverConfigHistory(new URLSearchParams({ limit: "50" }))
      ]);
      setCurrentVersion(config.version);
      setRevisions(history.revisions);
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  return (
    <section className="section-block settings-panel">
      <SectionHead title={t("config.historyTitle")} text={t("config.historyHint")} />
      {error && <Alert>{error}</Alert>}
      {loading ? (
        <LoadingSurface label={t("common.loading")} />
      ) : revisions.length === 0 ? (
        <p className="muted-lead">{t("config.noHistory")}</p>
      ) : (
        revisions.map((revision) => (
          <div key={revision.version} className="config-revision">
            <div className="config-revision-head">
              <strong>{t("config.revisionVersion", { version: revision.version })}</strong>
              <span>{revision.actor}</span>
              <span className="muted-lead">{revision.reason}</span>
              <span className="muted-lead">{revision.created_at}</span>
              {revision.version !== currentVersion && (
                <ActionButton
                  tone="warn"
                  compact
                  label={t("config.rollback")}
                  path="/api/actions/rollback-server-config"
                  payload={() => ({ expected_version: currentVersion, target_version: revision.version })}
                  onDone={() => void load()}
                />
              )}
            </div>
            <ul className="config-list">
              {(revision.changes ?? []).map((change) => (
                <li key={change.key} className="mono">
                  {change.key}
                  {" — "}
                  {change.action === "delete" ? t("config.changeDelete") : t("config.changeSet")}
                  {change.restart_required && <Badge tone="warn">{t("config.reload.restart")}</Badge>}
                  {change.secret && <Badge>{t("config.secretMasked")}</Badge>}
                </li>
              ))}
            </ul>
          </div>
        ))
      )}
    </section>
  );
}
