import { Gavel, Loader2, Plus, RefreshCw } from "lucide-react";
import { useEffect, useState } from "react";
import { api, errorMessage } from "../api";
import { Alert, Badge, EmptyRow, Metric, PageFrame, QueryPanel, SectionHead } from "../components/ui";
import { useI18n } from "../i18n";
import { formatUnix } from "../lib/format";
import type { NameAuctionRow } from "../types";

// Name auctions bind collectible usernames and +888 numbers. They are admin
// bookkeeping today: opening, bidding and settling are driven through the admin
// API, with no on-chain escrow or payment. The name is handed to the winner's
// registry only when an assigner is wired.
export function NameAuctionsPage() {
  const { t } = useI18n();
  const [rows, setRows] = useState<NameAuctionRow[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  // Open form.
  const [kind, setKind] = useState("username");
  const [name, setName] = useState("");
  const [minBid, setMinBid] = useState("");
  const [ownerAddress, setOwnerAddress] = useState("");
  const [duration, setDuration] = useState("3600");

  // Bid form.
  const [bidAuction, setBidAuction] = useState("");
  const [bidder, setBidder] = useState("");
  const [bidAmount, setBidAmount] = useState("");

  async function load() {
    setBusy(true);
    setError("");
    try {
      const result = await api.nameAuctions();
      setRows(result.auctions ?? []);
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  }

  useEffect(() => {
    void load();
  }, []);

  async function open() {
    setBusy(true);
    setError("");
    try {
      await api.openNameAuction({
        kind,
        name: name.trim(),
        min_bid_nanoton: Number(minBid || 0),
        owner_address: ownerAddress.trim(),
        duration_seconds: Number(duration || 0)
      });
      setName("");
      await load();
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  }

  async function bid() {
    setBusy(true);
    setError("");
    try {
      await api.bidNameAuction({
        auction_id: Number(bidAuction || 0),
        bidder_address: bidder.trim(),
        amount_nanoton: Number(bidAmount || 0)
      });
      setBidAmount("");
      await load();
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  }

  async function settle(id: number) {
    setBusy(true);
    setError("");
    try {
      await api.settleNameAuction({ auction_id: id });
      await load();
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  }

  const openCount = rows.filter((row) => !row.settled).length;
  const settledCount = rows.filter((row) => row.settled).length;

  return (
    <PageFrame
      title={t("nameAuctions.title")}
      eyebrow={t("nameAuctions.eyebrow")}
      actions={
        <button className="btn icon-text" type="button" onClick={() => load()} disabled={busy}>
          <RefreshCw size={15} className={busy ? "spin" : ""} /> {t("common.refresh")}
        </button>
      }
    >
      {error && <Alert>{error}</Alert>}
      <div className="metric-row">
        <Metric label={t("nameAuctions.metricTotal")} value={String(rows.length)} />
        <Metric label={t("nameAuctions.metricOpen")} value={String(openCount)} tone="good" />
        <Metric label={t("nameAuctions.metricSettled")} value={String(settledCount)} />
      </div>

      <section className="section-block">
        <SectionHead title={t("nameAuctions.openTitle")} text={t("nameAuctions.openHint")} />
        <div className="bot-create-fields">
          <label className="duration-field">
            <span>{t("nameAuctions.kind")}</span>
            <select value={kind} onChange={(event) => setKind(event.target.value)}>
              <option value="username">{t("nameAuctions.kindUsername")}</option>
              <option value="phone">{t("nameAuctions.kindPhone")}</option>
            </select>
          </label>
          <label className="duration-field">
            <span>{t("nameAuctions.name")}</span>
            <input value={name} onChange={(event) => setName(event.target.value)} placeholder="durov" />
          </label>
          <label className="duration-field">
            <span>{t("nameAuctions.minBid")}</span>
            <input value={minBid} onChange={(event) => setMinBid(event.target.value)} inputMode="numeric" placeholder="0" />
          </label>
          <label className="duration-field">
            <span>{t("nameAuctions.ownerAddress")}</span>
            <input value={ownerAddress} onChange={(event) => setOwnerAddress(event.target.value)} placeholder="0:..." />
          </label>
          <label className="duration-field">
            <span>{t("nameAuctions.duration")}</span>
            <input value={duration} onChange={(event) => setDuration(event.target.value)} inputMode="numeric" placeholder="3600" />
          </label>
        </div>
        <div className="bot-create-actions">
          <span className="bot-create-note">{t("nameAuctions.openHint")}</span>
          <button className="btn primary icon-text" type="button" onClick={() => void open()} disabled={busy || !name.trim()}>
            {busy ? <Loader2 size={15} className="spin" /> : <Plus size={15} />} {t("nameAuctions.open")}
          </button>
        </div>
      </section>

      <section className="section-block">
        <SectionHead title={t("nameAuctions.bidTitle")} text={t("nameAuctions.openHint")} />
        <div className="bot-create-fields">
          <label className="duration-field">
            <span>{t("nameAuctions.auctionId")}</span>
            <input value={bidAuction} onChange={(event) => setBidAuction(event.target.value)} inputMode="numeric" placeholder="1" />
          </label>
          <label className="duration-field">
            <span>{t("nameAuctions.bidder")}</span>
            <input value={bidder} onChange={(event) => setBidder(event.target.value)} placeholder="0:..." />
          </label>
          <label className="duration-field">
            <span>{t("nameAuctions.amount")}</span>
            <input value={bidAmount} onChange={(event) => setBidAmount(event.target.value)} inputMode="numeric" placeholder="1000000000" />
          </label>
        </div>
        <div className="bot-create-actions">
          <button className="btn primary icon-text" type="button" onClick={() => void bid()} disabled={busy || !bidAuction || !bidder.trim()}>
            {busy ? <Loader2 size={15} className="spin" /> : <Gavel size={15} />} {t("nameAuctions.bid")}
          </button>
        </div>
      </section>

      <QueryPanel>
        <span className="bot-create-note">{t("nameAuctions.openHint")}</span>
      </QueryPanel>

      <div className="table-wrap">
        <table className="data-table">
          <thead>
            <tr>
              <th>{t("nameAuctions.colName")}</th>
              <th>{t("nameAuctions.colKind")}</th>
              <th>{t("nameAuctions.colMin")}</th>
              <th>{t("nameAuctions.colHigh")}</th>
              <th>{t("nameAuctions.colBidder")}</th>
              <th>{t("nameAuctions.colEnds")}</th>
              <th>{t("nameAuctions.colStatus")}</th>
              <th></th>
            </tr>
          </thead>
          <tbody>
            {rows.map((row) => (
              <tr key={row.id}>
                <td><strong>{row.name}</strong></td>
                <td>{row.kind === "phone" ? t("nameAuctions.kindPhone") : t("nameAuctions.kindUsername")}</td>
                <td className="mono">{row.min_bid_nanoton}</td>
                <td className="mono">{row.highest_bid_nanoton}</td>
                <td className="mono">{row.highest_bidder || "-"}</td>
                <td>{row.ends_at ? formatUnix(row.ends_at) : "-"}</td>
                <td>{row.settled ? <Badge>{t("nameAuctions.statusSettled")}</Badge> : <Badge tone="good">{t("nameAuctions.statusOpen")}</Badge>}</td>
                <td>
                  <button className="btn compact-btn" type="button" onClick={() => void settle(row.id)} disabled={busy || row.settled}>
                    {t("nameAuctions.settle")}
                  </button>
                </td>
              </tr>
            ))}
            {rows.length === 0 && <EmptyRow colSpan={8} />}
          </tbody>
        </table>
      </div>
    </PageFrame>
  );
}
