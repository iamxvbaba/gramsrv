import { RefreshCw, Repeat } from "lucide-react";
import { useEffect, useState } from "react";
import { api, errorMessage } from "../api";
import { Alert, Badge, EmptyRow, Metric, PageFrame } from "../components/ui";
import { useI18n } from "../i18n";
import { formatUnix } from "../lib/format";
import type { PaymentIntentRow, PaymentProviderInfo } from "../types";

function statusTone(status: string): "good" | "warn" | "danger" | "neutral" {
  if (status === "paid") return "good";
  if (status === "pending") return "warn";
  if (status === "failed" || status === "expired") return "neutral";
  return "neutral";
}

// formatMinor renders an integer minor-unit amount (cents/kopecks).
function formatMinor(minor: number, currency: string): string {
  const value = (minor / 100).toFixed(2);
  return currency ? `${value} ${currency}` : value;
}

// Payment providers: the configured external gateways and the checkout intents
// they front. Providers come from environment configuration, so this page is
// read-only apart from the reconciliation sweep that settles paid checkouts the
// client never finalized.
export function PaymentsPage() {
  const { t } = useI18n();
  const [providers, setProviders] = useState<PaymentProviderInfo[]>([]);
  const [intents, setIntents] = useState<PaymentIntentRow[]>([]);
  const [busy, setBusy] = useState(false);
  const [reconciling, setReconciling] = useState(false);
  const [notice, setNotice] = useState("");
  const [error, setError] = useState("");

  async function load() {
    setBusy(true);
    setError("");
    try {
      const [providersResp, intentsResp] = await Promise.all([api.paymentProviders(), api.paymentIntents()]);
      setProviders(providersResp.providers ?? []);
      setIntents(intentsResp.intents ?? []);
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  }

  useEffect(() => { void load(); }, []);

  async function retryIntent(token: string) {
    setError("");
    try {
      await api.paymentIntentRetry(token);
      await load();
    } catch (err) {
      setError(errorMessage(err));
    }
  }

  async function reconcile() {
    setReconciling(true);
    setError("");
    setNotice("");
    try {
      const result = await api.paymentReconcile();
      setNotice(t("payments.reconciled", { count: result.settled }));
      await load();
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setReconciling(false);
    }
  }

  const paidCount = intents.filter((row) => row.status === "paid").length;

  return (
    <PageFrame
      title={t("payments.title")}
      eyebrow={t("payments.eyebrow")}
      actions={
        <div className="gift-table-actions">
          <button className="btn icon-text" type="button" onClick={() => void reconcile()} disabled={reconciling || busy}>
            <Repeat size={15} className={reconciling ? "spin" : undefined} /> {t("payments.reconcile")}
          </button>
          <button className="btn icon-text" type="button" onClick={() => void load()} disabled={busy}>
            <RefreshCw size={15} className={busy ? "spin" : undefined} /> {t("common.refresh")}
          </button>
        </div>
      }
    >
      {error && <Alert>{error}</Alert>}
      {notice && <Alert>{notice}</Alert>}

      <div className="metric-row">
        <Metric label={t("payments.metricProviders")} value={String(providers.length)} tone={providers.length > 0 ? "good" : "neutral"} />
        <Metric label={t("payments.metricIntents")} value={String(intents.length)} />
        <Metric label={t("payments.metricPaid")} value={String(paidCount)} tone={paidCount > 0 ? "good" : "neutral"} />
      </div>

      <section className="section-block">
        <h2>{t("payments.providers")}</h2>
        <div className="table-wrap">
          <table className="data-table">
            <thead>
              <tr>
                <th>{t("payments.providerID")}</th>
                <th>{t("payments.displayName")}</th>
                <th>{t("payments.kind")}</th>
                <th>{t("payments.currency")}</th>
              </tr>
            </thead>
            <tbody>
              {providers.map((provider) => (
                <tr key={provider.id}>
                  <td className="mono">{provider.id}</td>
                  <td>{provider.display_name}</td>
                  <td><Badge tone="neutral">{provider.kind}</Badge></td>
                  <td className="mono">{provider.currency}</td>
                </tr>
              ))}
              {providers.length === 0 && !busy && <EmptyRow colSpan={4} />}
            </tbody>
          </table>
        </div>
        <p className="muted">{t("payments.note")}</p>
      </section>

      <section className="section-block">
        <h2>{t("payments.intents")}</h2>
        <div className="table-wrap">
          <table className="data-table">
            <thead>
              <tr>
                <th>{t("payments.token")}</th>
                <th>{t("payments.formId")}</th>
                <th>{t("payments.buyer")}</th>
                <th>{t("payments.product")}</th>
                <th>{t("payments.providerID")}</th>
                <th>{t("payments.status")}</th>
                <th>{t("payments.displayAmount")}</th>
                <th>{t("payments.chargeAmount")}</th>
                <th>{t("payments.created")}</th>
                <th>{t("payments.paid")}</th>
                <th>{t("payments.settled")}</th>
              </tr>
            </thead>
            <tbody>
              {intents.map((intent) => (
                <tr key={intent.token}>
                  <td className="mono">{intent.token.slice(0, 10)}…</td>
                  <td className="mono">{intent.form_id}</td>
                  <td className="mono">{intent.buyer_user_id}</td>
                  <td>{intent.product}</td>
                  <td>
                    {intent.provider}
                    {intent.provider_payment_id && <div className="muted mono">{intent.provider_payment_id}</div>}
                  </td>
                  <td>
                    <Badge tone={statusTone(intent.status)}>{intent.status}</Badge>
                    {intent.needs_attention && (
                      <>
                        <Badge tone="danger">{t("payments.needsAttention")}</Badge>
                        <button className="btn icon-text" type="button" onClick={() => void retryIntent(intent.token)}>
                          {t("payments.retry")}
                        </button>
                      </>
                    )}
                  </td>
                  <td className="mono">{formatMinor(intent.display_amount, intent.display_currency)}</td>
                  <td className="mono">{intent.charge_amount} {intent.charge_currency}</td>
                  <td>{formatUnix(intent.created_at) || "—"}</td>
                  <td>{formatUnix(intent.paid_at) || "—"}</td>
                  <td>{formatUnix(intent.settled_at) || "—"}</td>
                </tr>
              ))}
              {intents.length === 0 && !busy && <EmptyRow colSpan={11} />}
            </tbody>
          </table>
        </div>
      </section>
    </PageFrame>
  );
}
