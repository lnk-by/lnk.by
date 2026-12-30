import { useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { api, ApiError } from "../api/client";
import type { ConversionDim, ConversionReport } from "../api/types";
import { FlowRange, flowDefaultRange } from "../routes/Flows";
import { localZone } from "../lib/period";
import { displayName, fmtNum, t } from "../lib/i18n";
import { formatMoney } from "../lib/money";
import { fmtRevenue, pct } from "../lib/conversions";

const DIMS: ConversionDim[] = ["link", "campaign", "country", "device", "qr"];

const dimLabel = (d: ConversionDim) => {
  switch (d) {
    case "link": return t("Link");
    case "campaign": return t("Campaign");
    case "country": return t("Country");
    case "device": return t("Device");
    case "qr": return t("QR code");
  }
};

function valueLabel(dim: ConversionDim, v: string, campaigns?: Record<string, string>): string {
  if (v === "(unattributed)") return t("Not from a link");
  if (v === "(none)") return dim === "campaign" ? t("No campaign") : dim === "qr" ? t("Not a QR scan") : t("Unknown");
  if (dim === "country") return displayName("region", v) ?? v;
  if (dim === "campaign") return campaigns?.[v] ?? v;
  return v;
}

function save(blob: Blob, name: string) {
  const u = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = u;
  a.download = name;
  a.click();
  URL.revokeObjectURL(u);
}

// ConversionsPanel shows the conversion funnel (clicks → leads → sales) and revenue per currency of a scope
// (the active org, some links, or one link) with breakdowns and a CSV export (docs/CONVERSIONS.md). Without
// the plan it says so once; it hides itself when the scope has never had a conversion and tracking is off.
export function ConversionsPanel({ keys, campaign, campaigns }: { keys?: string[]; campaign?: string; campaigns?: Record<string, string> }) {
  const [{ from, to }, setRange] = useState(flowDefaultRange);
  const [rep, setRep] = useState<ConversionReport | null>(null);
  const [state, setState] = useState<"loading" | "ok" | "plan" | "error">("loading");
  // One link's panel has no link breakdown (it would be one row), so it starts on campaigns.
  const [dim, setDim] = useState<ConversionDim>(keys?.length === 1 ? "campaign" : "link");
  const [error, setError] = useState<string | null>(null);
  const tz = localZone();
  const keyList = keys?.join(",") ?? "";

  useEffect(() => {
    let alive = true;
    setState("loading");
    api
      .statsConversions({ from, to, tz, keys: keyList ? keyList.split(",") : undefined, campaign })
      .then((r) => {
        if (!alive) return;
        setRep(r);
        setState("ok");
      })
      .catch((e) => {
        if (!alive) return;
        setState(e instanceof ApiError && e.status === 403 ? "plan" : "error");
        setError(e instanceof Error ? e.message : t("Failed to load conversions."));
      });
    return () => {
      alive = false;
    };
  }, [from, to, tz, keyList, campaign]);

  async function exportCSV() {
    setError(null);
    try {
      const { blob, name } = await api.conversionsExport({ from, to, tz, keys: keyList ? keyList.split(",") : undefined, campaign });
      save(blob, name);
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Export failed."));
    }
  }

  const rows = rep?.breakdowns[dim] ?? [];
  return (
    <section style={{ marginTop: 28 }} aria-label={t("Conversions")}>
      <div className="page-head" style={{ marginBottom: 12 }}>
        <div>
          <h2 style={{ margin: 0 }}>{t("Conversions")}</h2>
          <div className="sub">{t("Sign-ups and sales your site reported, credited to the click that brought the visitor.")}</div>
        </div>
        <div className="right" style={{ display: "flex", gap: 8 }}>
          {state === "ok" && <button className="btn btn-ghost btn-sm" type="button" onClick={() => void exportCSV()}>{t("Export CSV")}</button>}
          <Link className="btn btn-ghost btn-sm" to="/settings/conversions">{t("Set up")}</Link>
        </div>
      </div>
      {state === "plan" ? (
        <div className="card"><div className="empty">{t("Conversion tracking isn't included in your plan.")} <Link to="/plan">{t("See plans")}</Link></div></div>
      ) : (
        <>
          <FlowRange from={from} to={to} setFrom={(v) => setRange((r) => ({ ...r, from: v }))} setTo={(v) => setRange((r) => ({ ...r, to: v }))} loading={state === "loading"} />
          {error && <div className="err">{error}</div>}
          {rep && (
            <>
              <div className="tiles" role="list" aria-label={t("Funnel")}>
                <Tile label={t("Clicks")} value={fmtNum(rep.clicks)} />
                <Tile label={t("Leads")} value={fmtNum(rep.leads)} note={t("{rate} of clicks", { rate: pct(rep.leads, rep.clicks) })} />
                <Tile label={t("Sales")} value={fmtNum(rep.sales)} note={t("{rate} of clicks", { rate: pct(rep.sales, rep.clicks) })} />
                <Tile label={t("Revenue")} value={fmtRevenue(rep.revenue)} note={rep.refunds ? t("{count} refunds", { count: rep.refunds }) : undefined} />
              </div>
              {rep.unverified > 0 && (
                <div className="muted" style={{ fontSize: 12.5, margin: "8px 0" }}>{t("{count} of these were reported by browsers (unverified).", { count: rep.unverified })}</div>
              )}
              {rep.currencies.length > 1 && (
                <div className="card pad" style={{ marginTop: 12 }}>
                  <table className="links" aria-label={t("Revenue by currency")}>
                    <thead><tr><th>{t("Currency")}</th><th>{t("Sales")}</th><th>{t("Refunds")}</th><th>{t("Net")}</th></tr></thead>
                    <tbody>
                      {rep.currencies.map((c) => (
                        <tr key={c.currency}><td>{c.currency}</td><td>{formatMoney(c.sales, c.currency)}</td><td>{formatMoney(c.refunds, c.currency)}</td><td><strong>{formatMoney(c.net, c.currency)}</strong></td></tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
              <div className="card pad" style={{ marginTop: 12 }}>
                <div className="seg" role="group" aria-label={t("Break down by")} style={{ marginBottom: 10 }}>
                  {DIMS.filter((d) => d !== "link" || !keys || keys.length !== 1).map((d) => (
                    <button key={d} type="button" aria-pressed={dim === d} onClick={() => setDim(d)}>{dimLabel(d)}</button>
                  ))}
                </div>
                {rows.length === 0 ? (
                  <div className="empty">{t("No conversions in this period.")}</div>
                ) : (
                  <div className="table-wrap">
                    <table className="links" aria-label={t("Conversions by {dimension}", { dimension: dimLabel(dim).toLowerCase() })}>
                      <thead>
                        <tr><th>{dimLabel(dim)}</th><th>{t("Clicks")}</th><th>{t("Leads")}</th><th>{t("Sales")}</th><th>{t("Conversion rate")}</th><th>{t("Revenue")}</th></tr>
                      </thead>
                      <tbody>
                        {rows.map((r) => (
                          <tr key={r.value}>
                            <td dir={dim === "link" ? "ltr" : undefined}>{valueLabel(dim, r.value, campaigns)}</td>
                            <td>{fmtNum(r.clicks)}</td>
                            <td>{fmtNum(r.leads)}</td>
                            <td>{fmtNum(r.sales)}</td>
                            <td>{pct(r.sales, r.clicks)}</td>
                            <td>{fmtRevenue(r.revenue)}</td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                )}
              </div>
            </>
          )}
        </>
      )}
    </section>
  );
}

function Tile({ label, value, note }: { label: string; value: string; note?: string }) {
  return (
    <div className="card tile" role="listitem">
      <div className="t-label">{label}</div>
      <div className="t-num tnum">{value}</div>
      {note && <div className="t-sub">{note}</div>}
    </div>
  );
}
