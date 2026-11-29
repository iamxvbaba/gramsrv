import { ExternalLink, Loader2, RefreshCw, Search } from "lucide-react";
import { useEffect, useState } from "react";
import { api, errorMessage } from "../api";
import { Alert, EmptyRow, Metric, PageFrame, QueryPanel } from "../components/ui";
import { useI18n } from "../i18n";
import { formatBytes, formatDate, formatQuantity } from "../lib/format";
import type { Navigate } from "../routing";
import type { StorageObjectRow, StorageStatsResponse } from "../types";

// The storage page is read-only by design. The totals come from StorageStats;
// the object list below is a deduplicated, filterable inventory of the SAME
// content-addressed objects, never a claim that an unreferenced-looking object
// is safe to delete -- physical reclamation is a separate, gated operation.
export function StoragePage({ navigate }: { navigate: Navigate }) {
  const { t } = useI18n();
  const [stats, setStats] = useState<StorageStatsResponse | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  async function refresh() {
    setBusy(true);
    setError("");
    try {
      setStats(await api.storageStats());
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  }

  useEffect(() => {
    void refresh();
  }, []);

  const saved = stats
    ? (BigInt(stats.LogicalBytes || "0") - BigInt(stats.PhysicalBytes || "0")).toString()
    : "0";

  return (
    <PageFrame
      title={t("storage.title")}
      eyebrow={t("storage.eyebrow")}
      actions={
        <button className="btn icon-text" type="button" onClick={() => void refresh()} disabled={busy}>
          <RefreshCw size={15} className={busy ? "spin" : ""} /> {t("common.refresh")}
        </button>
      }
    >
      {error && <Alert>{error}</Alert>}
      <div className="metric-row">
        <Metric label={t("storage.physical")} value={stats ? formatBytes(stats.PhysicalBytes) : "-"} />
        <Metric label={t("storage.logical")} value={stats ? formatBytes(stats.LogicalBytes) : "-"} />
        <Metric label={t("storage.dedupSaved")} value={formatBytes(saved)} tone={BigInt(saved) > 0n ? "good" : "neutral"} />
        <Metric label={t("storage.objects")} value={stats ? formatQuantity(stats.ObjectCount) : "-"} />
      </div>
      <div className="metric-row">
        <Metric label={t("storage.references")} value={stats ? formatQuantity(stats.ReferenceCount) : "-"} />
        <Metric label={t("storage.documents")} value={stats ? formatQuantity(stats.DocumentCount) : "-"} />
        <Metric label={t("storage.photos")} value={stats ? formatQuantity(stats.PhotoCount) : "-"} />
      </div>
      <Alert>{t("storage.retentionBlocked")}</Alert>
      <div className="table-wrap">
        <table className="data-table">
          <thead>
            <tr>
              <th>{t("storage.backend")}</th>
              <th>{t("storage.physical")}</th>
              <th>{t("storage.logical")}</th>
              <th>{t("storage.objects")}</th>
              <th>{t("storage.references")}</th>
            </tr>
          </thead>
          <tbody>
            {(stats?.Backends ?? []).map((row) => (
              <tr key={row.Backend}>
                <td className="mono">{row.Backend}</td>
                <td className="mono">{formatBytes(row.PhysicalBytes)}</td>
                <td className="mono">{formatBytes(row.LogicalBytes)}</td>
                <td className="mono">{formatQuantity(row.ObjectCount)}</td>
                <td className="mono">{formatQuantity(row.ReferenceCount)}</td>
              </tr>
            ))}
            {(stats?.Backends ?? []).length === 0 && <EmptyRow colSpan={5} />}
          </tbody>
        </table>
      </div>

      <ObjectBrowser />
    </PageFrame>
  );
}

// ObjectBrowser is the read-only file list: one row per content-addressed
// object, filterable and sortable, paged by offset. The preview column reuses
// the live-media endpoint through a representative location key, so the panel
// never trusts the stored MIME -- the server sniffs the bytes.
function ObjectBrowser() {
  const { t } = useI18n();
  const [rows, setRows] = useState<StorageObjectRow[]>([]);
  const [hasMore, setHasMore] = useState(false);
  const [offset, setOffset] = useState(0);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [backend, setBackend] = useState("");
  const [mime, setMime] = useState("");
  const [query, setQuery] = useState("");
  const [sort, setSort] = useState("size");
  const [order, setOrder] = useState("desc");

  async function load(next = false) {
    setBusy(true);
    setError("");
    const at = next ? offset : 0;
    const params = new URLSearchParams({ limit: "50", offset: String(at), sort, order });
    if (backend.trim()) params.set("backend", backend.trim());
    if (mime.trim()) params.set("mime", mime.trim());
    if (query.trim()) params.set("query", query.trim());
    try {
      const result = await api.storageObjects(params);
      const page = result.rows ?? [];
      setRows((current) => (next ? [...current, ...page] : page));
      setOffset(result.next_offset);
      setHasMore(Boolean(result.has_more));
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  }

  useEffect(() => {
    void load(false);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // reset pagination whenever the filter or sort changes
  function apply() {
    void load(false);
  }

  return (
    <section className="section-block">
      <QueryPanel>
        <div className="toolbar filter-toolbar">
          <label className="form-field">
            <span>{t("storage.filterBackend")}</span>
            <input type="text" value={backend} spellCheck={false} onChange={(event) => setBackend(event.target.value)} />
          </label>
          <label className="form-field">
            <span>{t("storage.filterMime")}</span>
            <input type="text" value={mime} spellCheck={false} onChange={(event) => setMime(event.target.value)} />
          </label>
          <label className="form-field">
            <span>{t("storage.filterQuery")}</span>
            <input type="text" value={query} spellCheck={false} onChange={(event) => setQuery(event.target.value)} />
          </label>
          <label className="form-field">
            <span>{t("storage.sortLabel")}</span>
            <select value={sort} onChange={(event) => setSort(event.target.value)}>
              <option value="size">{t("storage.sortSize")}</option>
              <option value="created">{t("storage.sortCreated")}</option>
              <option value="references">{t("storage.sortReferences")}</option>
              <option value="type">{t("storage.sortType")}</option>
              <option value="key">{t("storage.sortKey")}</option>
            </select>
          </label>
          <label className="form-field">
            <span>{t("storage.orderLabel")}</span>
            <select value={order} onChange={(event) => setOrder(event.target.value)}>
              <option value="desc">{t("storage.orderDesc")}</option>
              <option value="asc">{t("storage.orderAsc")}</option>
            </select>
          </label>
          <button className="btn primary icon-text" type="button" onClick={() => apply()} disabled={busy}>
            <Search size={15} /> {t("common.search")}
          </button>
        </div>
      </QueryPanel>

      {error && <Alert>{error}</Alert>}

      <div className="table-wrap">
        <table className="data-table">
          <thead>
            <tr>
              <th>{t("storage.objectKey")}</th>
              <th>{t("storage.backend")}</th>
              <th>{t("storage.objectSize")}</th>
              <th>{t("storage.objectType")}</th>
              <th>{t("storage.objectReferences")}</th>
              <th>{t("storage.objectCreated")}</th>
              <th></th>
            </tr>
          </thead>
          <tbody>
            {rows.map((row) => (
              <tr key={`${row.Backend}|${row.ObjectKey}`}>
                <td className="mono truncate" title={row.ObjectKey}>{row.ObjectKey}</td>
                <td className="mono">{row.Backend}</td>
                <td className="mono">{formatBytes(row.SizeBytes)}</td>
                <td className="mono">{row.MimeType || "-"}</td>
                <td className="mono">{formatQuantity(row.ReferenceCount)}</td>
                <td>{formatDate(row.CreatedAt)}</td>
                <td>
                  {row.PreviewLocationKey ? (
                    <a className="row-link" href={api.mediaURL(row.PreviewLocationKey)} target="_blank" rel="noreferrer">
                      {t("storage.preview")} <ExternalLink size={14} />
                    </a>
                  ) : (
                    <span className="muted">{t("storage.noPreview")}</span>
                  )}
                </td>
              </tr>
            ))}
            {rows.length === 0 && !busy && <EmptyRow colSpan={7} />}
          </tbody>
        </table>
      </div>

      {hasMore && (
        <div className="toolbar">
          <button className="btn icon-text" type="button" onClick={() => load(true)} disabled={busy}>
            {busy ? <Loader2 size={15} className="spin" /> : <Search size={15} />} {t("storage.loadMore")}
          </button>
        </div>
      )}
    </section>
  );
}
