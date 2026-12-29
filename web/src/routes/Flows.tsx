import { useEffect, useMemo, useState, type ReactNode } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import { api } from "../api/client";
import type { Campaign, FlowExit, FlowKind, FlowReport, LandingPage, Router } from "../api/types";
import { SignInPrompt } from "../components/SignInPrompt";
import { RangePicker } from "../components/RangePicker";
import { SeriesChart, type Series } from "../components/svgcharts";
import { useSession } from "../lib/useSession";
import { fmtNum, t } from "../lib/i18n";

// Flows (docs/FLOWS.md): where the visits of a router or a landing page went. Every router and every page
// has one automatically — no funnel to set up. /analytics/flows lists them; /analytics/flows/:kind/:id
// shows one: its entries, each exit with its share, and the visits that took no exit.

const DAY_MS = 86_400_000;
// local calendar dates: the report is read in the viewer's zone
const localISO = (d: Date) => `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
const daysAgo = (n: number) => localISO(new Date(Date.now() - n * DAY_MS));
const localZone = () => {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
  } catch {
    return "UTC";
  }
};

// the dates from..to inclusive
function datesBetween(from: string, to: string): string[] {
  const out: string[] = [];
  const end = new Date(to + "T00:00:00Z").getTime();
  for (let d = new Date(from + "T00:00:00Z").getTime(); d <= end && out.length < 800; d += DAY_MS) {
    out.push(new Date(d).toISOString().slice(0, 10));
  }
  return out;
}

const pct = (n: number, of: number) => (of > 0 ? `${Math.round((n / of) * 1000) / 10}%` : "—");

export default function Flows() {
  const { kind, id } = useParams<{ kind?: string; id?: string }>();
  const { isLoggedIn } = useSession();
  if (!isLoggedIn) {
    return (
      <>
        <div className="page-head"><h1>{t("Flows")}</h1></div>
        <SignInPrompt note={t("See where the visitors of your routes and pages go next.")} />
      </>
    );
  }
  if ((kind === "router" || kind === "page") && id) return <FlowDetail kind={kind} id={id} />;
  return <FlowIndex />;
}

// FlowIndex lists the sources that have a flow: routers, and pages.
function FlowIndex() {
  const navigate = useNavigate();
  const [routers, setRouters] = useState<Router[] | null>(null);
  const [pages, setPages] = useState<LandingPage[] | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    Promise.all([api.listRouters(), api.listPages()])
      .then(([rs, ps]) => {
        setRouters(rs);
        setPages(ps);
      })
      .catch((e) => setError(e instanceof Error ? e.message : t("Couldn't load statistics.")));
  }, []);

  const loading = routers === null || pages === null;
  // a link hub's router (pick mode) has no flow of its own: its buttons are the exits of its page
  const routes = (routers ?? []).filter((r) => r.mode === "auto");
  return (
    <>
      <div className="page-head">
        <div>
          <h1>{t("Flows")}</h1>
          <div className="sub">{t("Where visitors go next from a smart route or a page — counted automatically.")}</div>
        </div>
        <button className="btn btn-ghost btn-sm" onClick={() => navigate("/analytics")}>{t("← Analytics")}</button>
      </div>
      {error && <div className="err">{error}</div>}
      {loading ? (
        <div className="card"><div className="empty"><span className="spinner" /> {t("Loading…")}</div></div>
      ) : (
        <>
          <div className="card" style={{ marginBottom: 16 }}>
            <div className="list-toolbar"><strong>{t("Smart routes")}</strong></div>
            {routes.length === 0 ? (
              <div className="empty">{t("No smart routes yet — add one to a link on the Links page.")}</div>
            ) : (
              <div className="table-wrap">
                <table className="links">
                  <thead><tr><th>{t("Name")}</th><th>{t("Rules")}</th><th /></tr></thead>
                  <tbody>
                    {routes.map((r) => (
                      <tr key={r.id}>
                        <td>{r.name}</td>
                        <td>{fmtNum(r.branches.length)}</td>
                        <td><Link className="iconbtn key" to={`/analytics/flows/router/${r.id}`}>{t("View flow")}</Link></td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </div>
          <div className="card">
            <div className="list-toolbar"><strong>{t("Pages")}</strong><span className="muted" style={{ fontSize: 13 }}>{t("including link hubs")}</span></div>
            {pages!.length === 0 ? (
              <div className="empty">{t("No pages yet.")}</div>
            ) : (
              <div className="table-wrap">
                <table className="links">
                  <thead><tr><th>{t("Name")}</th><th>{t("Type")}</th><th /></tr></thead>
                  <tbody>
                    {pages!.map((p) => (
                      <tr key={p.id}>
                        <td>{p.name}</td>
                        <td className="mono" dir="ltr">{p.template}</td>
                        <td><Link className="iconbtn key" to={`/analytics/flows/page/${p.id}`}>{t("View flow")}</Link></td>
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
  );
}

function exitName(e: FlowExit): string {
  if (e.id === "(other)") return t("Other exits");
  if (e.kind === "link") return e.label ? `${e.label} (${e.id})` : e.id;
  return e.label || e.id.replace(/^id:/, "");
}

function FlowDetail({ kind, id }: { kind: FlowKind; id: string }) {
  const navigate = useNavigate();
  const [from, setFrom] = useState(daysAgo(29));
  const [to, setTo] = useState(daysAgo(0));
  const [rep, setRep] = useState<FlowReport | null>(null);
  const [error, setError] = useState<string | null>(null);
  // a router's flow by campaign of the entry link ("" = all, "none" = links without a campaign)
  const [campaign, setCampaign] = useState("");
  const [campaigns, setCampaigns] = useState<Campaign[]>([]);
  useEffect(() => {
    if (kind === "router") api.listCampaigns().then(setCampaigns, () => setCampaigns([]));
  }, [kind]);

  async function downloadCSV() {
    try {
      const { blob, name } = await api.flowCSV(kind, id, { from, to, tz: localZone(), campaign });
      const url = URL.createObjectURL(blob);
      const a = document.createElement("a");
      a.href = url;
      a.download = name;
      a.click();
      URL.revokeObjectURL(url);
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Export failed."));
    }
  }

  return (
    <>
      <div className="page-head">
        <div>
          <h1>{rep?.name || t("Flow")}</h1>
          <div className="sub">
            {kind === "router" ? t("Smart route — where each visit was sent") : t("Page — where its visitors went next")}
          </div>
        </div>
        <div style={{ display: "flex", gap: 8 }}>
          <button className="btn btn-ghost btn-sm" onClick={() => void downloadCSV()} disabled={!rep}>{t("Export CSV")}</button>
          <button className="btn btn-ghost btn-sm" onClick={() => navigate("/analytics/flows")}>{t("← All flows")}</button>
        </div>
      </div>
      <FlowRange from={from} to={to} setFrom={setFrom} setTo={setTo}>
        {kind === "router" && campaigns.length > 0 && (
          <label className="field-row" style={{ justifyContent: "flex-start", marginTop: 10 }}
            title={t("Only the visits that came in through links of this campaign, and where they were sent")}>
            <span>{t("Campaign")}</span>
            <select value={campaign} onChange={(e) => setCampaign(e.target.value)}>
              <option value="">{t("All campaigns")}</option>
              {campaigns.map((c) => <option key={c.id} value={c.id}>{c.name}</option>)}
              <option value="none">{t("No campaign")}</option>
            </select>
          </label>
        )}
      </FlowRange>
      {error && <div className="err">{error}</div>}
      <FlowPanel kind={kind} id={id} from={from} to={to} campaign={campaign} onReport={setRep} />
    </>
  );
}

// FlowRange is the date range of a flow report (7 / 30 / 90 days, or any range).
export function FlowRange({ from, to, setFrom, setTo, loading, children }: { from: string; to: string; setFrom: (v: string) => void; setTo: (v: string) => void; loading?: boolean; children?: ReactNode }) {
  return (
    <div className="card pad" style={{ marginBottom: 16 }}>
      <RangePicker
        from={from}
        to={to}
        setFrom={setFrom}
        setTo={setTo}
        presets={[
          { label: t("7 days"), from: daysAgo(6), to: daysAgo(0) },
          { label: t("30 days"), from: daysAgo(29), to: daysAgo(0) },
          { label: t("90 days"), from: daysAgo(89), to: daysAgo(0) },
        ]}
      />
      {loading && <span className="spinner" aria-label={t("Loading")} />}
      {children}
    </div>
  );
}

export const flowDefaultRange = () => ({ from: daysAgo(29), to: daysAgo(0) });

// FlowPanel loads and shows one flow report: the tiles, every exit with its share, and the chart. Used by the
// flow page and, embedded, by a link's analytics page (its route and its landing page).
export function FlowPanel({ kind, id, from, to, campaign, onReport }: { kind: FlowKind; id: string; from: string; to: string; campaign?: string; onReport?: (r: FlowReport | null) => void }) {
  const tz = localZone();
  const [rep, setRep] = useState<FlowReport | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let alive = true;
    setLoading(true);
    setError(null);
    api
      .flowReport(kind, id, { from, to, tz, campaign })
      .then((r) => {
        if (!alive) return;
        setRep(r);
        onReport?.(r);
      })
      .catch((e) => alive && setError(e instanceof Error ? e.message : t("Couldn't load statistics.")))
      .finally(() => alive && setLoading(false));
    return () => {
      alive = false;
    };
    // onReport is a callback prop: reloading on its identity would loop
  }, [kind, id, from, to, tz, campaign]);

  const isRouter = kind === "router";
  const noExitLabel = isRouter ? t("No rule matched (the link's own target)") : t("Left without choosing");

  // the chart: entries and the busiest exits per day
  const chart = useMemo(() => {
    if (!rep || !rep.entriesByDay) return null;
    const labels = datesBetween(rep.from, rep.to);
    const top = [...rep.exits].filter((e) => e.clicks > 0).sort((a, b) => b.clicks - a.clicks).slice(0, 4);
    const series: Series[] = [
      { id: "entries", label: t("Entries"), values: labels.map((d) => rep.entriesByDay?.[d] ?? 0), slot: 1 },
      ...top.map((e, i) => ({ id: `${e.kind}:${e.id}`, label: exitName(e), values: labels.map((d) => e.byDay?.[d] ?? 0), slot: i + 2 })),
    ];
    const step = Math.max(1, Math.ceil(labels.length / 8));
    return { labels, ticks: labels.map((d, i) => (i % step === 0 ? d.slice(5) : undefined)), series };
  }, [rep]);

  const base = rep ? Math.max(rep.entries, rep.exited) : 0;
  return (
    <>
      {loading && !rep && <div className="card"><div className="empty"><span className="spinner" /> {t("Loading…")}</div></div>}
      {error && <div className="err">{error}</div>}
      {rep?.historyFrom && <div className="dash-note">{t("Your plan keeps statistics from {date} on; earlier days are not shown.", { date: rep.historyFrom })}</div>}

      {rep && (
        <>
          <div className="tiles">
            <div className="card tile">
              <div className="t-label">{t("Entries")}</div>
              <div className="t-num tnum">{fmtNum(rep.entries)}</div>
              <div className="t-sub">{t("clicks of the links that open it")}</div>
            </div>
            <div className="card tile">
              <div className="t-label">{isRouter ? t("Sent on") : t("Took an exit")}</div>
              <div className="t-num tnum">{fmtNum(rep.exited)}</div>
              <div className="t-sub">{pct(rep.exited, rep.entries)}</div>
            </div>
            <div className="card tile">
              <div className="t-label">{noExitLabel}</div>
              <div className="t-num tnum">{fmtNum(rep.noExit)}</div>
              <div className="t-sub">{pct(rep.noExit, rep.entries)}</div>
            </div>
          </div>
          {rep.entryLinks.length === 0 && (
            <div className="dash-note">{isRouter ? t("No link uses this route yet, so it has no entries.") : t("No short link opens this page yet, so it has no entries.")}</div>
          )}

          <div className="card" style={{ marginBottom: 16 }}>
            <div className="table-wrap">
              <table className="links">
                <thead>
                  <tr><th>{t("Exit")}</th><th className="col-bar">{t("Share of entries")}</th><th>{t("Clicks")}</th><th>%</th></tr>
                </thead>
                <tbody>
                  {rep.exits.map((e) => (
                    <tr key={`${e.kind}:${e.id}`}>
                      <td>
                        <div>{exitName(e)}</div>
                        {e.kind === "link" && e.target && <div className="muted mono" dir="ltr" style={{ fontSize: 12 }}>{e.target}</div>}
                        {e.kind === "url" && e.label && e.id !== "(other)" && <div className="muted mono" dir="ltr" style={{ fontSize: 12 }}>{e.id.replace(/^id:/, "")}</div>}
                      </td>
                      <td className="col-bar">
                        <span className="hbar-track"><span className="hbar-fill" style={{ width: `${base ? Math.round((e.clicks / base) * 100) : 0}%` }} /></span>
                      </td>
                      <td><span className="clicks">{fmtNum(e.clicks)}</span></td>
                      <td className="tnum">{pct(e.clicks, rep.entries)}</td>
                    </tr>
                  ))}
                  <tr>
                    <td><span className="muted">{noExitLabel}</span></td>
                    <td className="col-bar">
                      <span className="hbar-track"><span className="hbar-fill" style={{ width: `${base ? Math.round((rep.noExit / base) * 100) : 0}%`, opacity: 0.5 }} /></span>
                    </td>
                    <td><span className="clicks">{fmtNum(rep.noExit)}</span></td>
                    <td className="tnum">{pct(rep.noExit, rep.entries)}</td>
                  </tr>
                </tbody>
              </table>
            </div>
            {rep.exits.length === 0 && (
              <div className="empty">
                {isRouter ? t("No visits were routed in this period.") : t("No exits yet. A page saved before exit tracking must be saved again to count its exits.")}
              </div>
            )}
          </div>

          {chart && (
            <div className="card pad">
              <SeriesChart labels={chart.labels} ticks={chart.ticks} series={chart.series} emptyText={t("No clicks in this period.")} />
            </div>
          )}
        </>
      )}
    </>
  );
}
