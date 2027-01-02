import { useCallback, useEffect, useRef, useState } from "react";
import { useLocation, useNavigate } from "react-router-dom";
import { api } from "../api/client";
import { useSession } from "../lib/useSession";
import { useStatsAccess } from "../lib/useStatsAccess";
import { getShortUrlBase, shortUrl } from "../lib/config";
import { StatsDashboard, type CompareItem, type Scope } from "../components/StatsDashboard";
import { SignInPrompt } from "../components/SignInPrompt";
import { ConversionsPanel } from "../components/ConversionsPanel";
import { TrendChart } from "../components/TrendChart";
import type { FraudDay } from "../lib/fraudTrend";
import { localZone } from "../lib/period";
import type { Campaign, ShortURL, StatsSummary } from "../api/types";
import { fmtNum, t } from "../lib/i18n";
import { maybeStartTour } from "../lib/tours";
import { report } from "../lib/struggle";
import { session } from "../lib/session";

// A tri-state checkbox (checked / unchecked / indeterminate) — React can't set indeterminate
// via a prop, so it goes through a ref.
function TriCheck({ checked, indeterminate, onChange, label }: { checked: boolean; indeterminate?: boolean; onChange: () => void; label: string }) {
  return (
    <input
      type="checkbox"
      aria-label={label}
      checked={checked}
      ref={(el) => { if (el) el.indeterminate = !checked && !!indeterminate; }}
      onChange={onChange}
    />
  );
}

const MAX_KEYS = 200; // GET /stats/summary ?keys= limit
const MAX_ITEMS = 5; // series in "compare side by side"

export default function Analytics() {
  const { isLoggedIn } = useSession();
  const access = useStatsAccess(true); // + whether the API usage link is shown
  // superadmin: every org; ?scope=all opens it so (the platform audit page's link back)
  const [platform, setPlatform] = useState(() => new URLSearchParams(window.location.search).get("scope") === "all");
  useEffect(() => {
    if (access.ready && !access.superadmin && platform) setPlatform(false);
  }, [access.ready, access.superadmin, platform]);
  const [links, setLinks] = useState<ShortURL[]>([]);
  const [campaigns, setCampaigns] = useState<Campaign[]>([]);
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [separately, setSeparately] = useState(false);
  const [shortBase, setShortBase] = useState("");
  const [loading, setLoading] = useState(true);
  const [ready, setReady] = useState(false); // links loaded at least once (the tour and the empty tip wait)
  useEffect(() => {
    if (!loading) setReady(true);
  }, [loading]);
  const [error, setError] = useState<string | null>(null);
  const [query, setQuery] = useState("");
  // clicks per link / campaign in the dashboard's period, for the whole scope (not just the selection)
  const [table, setTable] = useState<StatsSummary | null>(null);
  // Superadmin-only: the platform-wide flagged-URL (fraud) trend, shown above the click analytics.
  const [fraud, setFraud] = useState<FraudDay[] | null>(null);
  const fraudTZ = localZone(); // the viewer's days, as the other analytics

  useEffect(() => {
    if (access.superadmin) api.fraudTrend(365, fraudTZ).then(setFraud).catch(() => {});
  }, [access.superadmin, fraudTZ]);

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      setShortBase(await getShortUrlBase().catch(() => ""));
      const [list, camps] = await Promise.all([api.listShortURLs(), api.listCampaigns().catch(() => [])]);
      // the active org's (a superadmin's too: the lists are the active org's unless asked for every org's)
      setLinks(list);
      setCampaigns(camps);
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Failed to load analytics."));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    if (!isLoggedIn) setLoading(false);
    else if (access.ready) void load();
  }, [isLoggedIn, access.ready, load]);

  // Arriving from the Links "Analytics" bulk action: pre-select the links passed via nav state, once
  // per navigation (location.key) and once the link list is loaded so we can drop any stale keys.
  const location = useLocation();
  const navigate = useNavigate();
  const cameFromLinks = !!(location.state as { selectKeys?: string[] } | null)?.selectKeys;
  const lastApplied = useRef("");
  useEffect(() => {
    const keys = (location.state as { selectKeys?: string[] } | null)?.selectKeys;
    if (!keys?.length || links.length === 0 || lastApplied.current === location.key) return;
    const valid = new Set(links.map((l) => l.key));
    setSelected(new Set(keys.filter((k) => valid.has(k))));
    lastApplied.current = location.key;
  }, [location.key, location.state, links]);

  // The dashboard reports each summary of its scope. The tables need the whole scope's per-link and
  // per-campaign clicks for the same period, so with a selection they are fetched separately.
  const selKey = [...selected].sort().join(",");
  const onSummary = useCallback(
    (s: StatsSummary | null) => {
      if (!s || platform || selected.size === 0) {
        setTable(s);
        return;
      }
      api.statsSummary({ from: s.from, to: s.to, tz: s.tz, top: 1000 }).then(setTable).catch(() => setTable(null));
    },
    [platform, selKey], // selKey stands for the selection's contents
  );

  const empty = ready && !platform && links.length === 0;
  useEffect(() => {
    if (!isLoggedIn || !ready || !access.ready) return;
    if (empty) {
      report(session.email ?? "", { kind: "analytics-empty", screen: "/analytics" });
      return;
    }
    return maybeStartTour("analytics");
  }, [isLoggedIn, ready, empty, access.ready]);

  if (!isLoggedIn) {
    return (
      <>
        <div className="page-head"><h1>{t("Analytics")}</h1></div>
        <SignInPrompt note={t("See clicks, campaigns and per-link analytics for your account.")} />
      </>
    );
  }

  const clicksOf = new Map((table?.links ?? []).map((l) => [l.key, l.clicks]));
  const tot = (key: string) => clicksOf.get(key) ?? 0;
  const campaignName = new Map(campaigns.map((c) => [c.id, c.name]));
  const campClicks = new Map((table?.campaigns ?? []).map((c) => [c.id ?? "", c.clicks]));
  const noCampaignClicks = campClicks.get("") ?? 0;
  const campRows = campaigns
    .map((c) => ({ id: c.id, name: c.name, clicks: campClicks.get(c.id) ?? 0 }))
    .sort((a, b) => b.clicks - a.clicks);
  const maxCampClicks = Math.max(1, noCampaignClicks, ...campRows.map((c) => c.clicks));

  // --- selection (keyed by link key; a campaign toggles its links) ---
  const campaignKeys = (cid: string) => links.filter((l) => l.campaignId === cid).map((l) => l.key);
  const noCampaignKeys = links.filter((l) => !(l.campaignId && campaignName.has(l.campaignId))).map((l) => l.key);
  const groupState = (keys: string[]) => {
    const sel = keys.filter((k) => selected.has(k)).length;
    return { checked: keys.length > 0 && sel === keys.length, indeterminate: sel > 0 && sel < keys.length };
  };
  const setMany = (keys: string[], on: boolean) =>
    setSelected((prev) => {
      const n = new Set(prev);
      keys.forEach((k) => (on ? n.add(k) : n.delete(k)));
      return n;
    });
  const toggleKey = (key: string) => setMany([key], !selected.has(key));
  const toggleGroup = (keys: string[]) => setMany(keys, !groupState(keys).checked);
  const clearSel = () => setSelected(new Set());
  const allState = groupState(links.map((l) => l.key));

  // The selection as groups: whole campaigns that are fully ticked, then leftover single links.
  const groups: CompareItem[] = [];
  if (selected.size > 0) {
    const remaining = new Set(selected);
    for (const c of campaigns) {
      const keys = campaignKeys(c.id);
      if (keys.length && keys.every((k) => remaining.has(k))) {
        groups.push({ id: `c:${c.id}`, label: c.name, scope: { campaign: c.id } });
        keys.forEach((k) => remaining.delete(k));
      }
    }
    if (noCampaignKeys.length && noCampaignKeys.every((k) => remaining.has(k))) {
      groups.push({ id: "c:none", label: t("No campaign"), scope: { campaign: "none" } });
      noCampaignKeys.forEach((k) => remaining.delete(k));
    }
    for (const k of remaining) groups.push({ id: `k:${k}`, label: k, scope: { keys: [k] } });
  }
  const canSeparate = groups.length >= 2 && groups.length <= MAX_ITEMS;
  const tooMany = selected.size > MAX_KEYS;

  const scope: Scope = platform ? { platform: true } : selected.size > 0 && !tooMany ? { keys: [...selected].sort() } : {};
  const items = !platform && separately && canSeparate ? groups : undefined;
  const selTitle = groups.map((g) => g.label).join(", ");
  const subtitle =
    platform
      ? t("Clicks across every organization.")
      : selected.size === 0
        ? t("Clicks across all links of this organization.")
        : t("Clicks across {selection}.", { selection: selTitle.length <= 48 ? selTitle : t("{count} selected", { count: groups.length }) });

  const q = query.trim().toLowerCase();
  const visible = links
    .filter((l) => !q || l.key.toLowerCase().includes(q) || l.target.toLowerCase().includes(q))
    .sort((a, b) => tot(b.key) - tot(a.key));

  return (
    <>
      <div className="page-head">
        <div>
          <h1>{t("Analytics")}</h1>
          <div className="sub" title={selTitle || undefined}>{subtitle}</div>
        </div>
        <div style={{ display: "flex", gap: 10, alignItems: "center" }}>
          {access.superadmin && (
            <div className="seg" role="group" aria-label={t("Scope")}>
              <button type="button" aria-pressed={!platform} onClick={() => setPlatform(false)}>{t("This organization")}</button>
              <button type="button" aria-pressed={platform} onClick={() => setPlatform(true)}>{t("All organizations")}</button>
            </div>
          )}
          {access.apiUsage && (
            <button className="btn btn-ghost btn-sm" onClick={() => navigate(platform ? "/admin/audit?view=usage" : "/audit?view=usage")}
              title={t("Calls to the API and the app that changed something: who, which endpoints, failures, over time.")}>{t("API usage")}</button>
          )}
          {!platform && <button className="btn btn-ghost btn-sm" onClick={() => navigate("/analytics/flows")} title={t("Where visitors go next from a smart route or a page — counted automatically.")}>{t("Flows")}</button>}
          {cameFromLinks && <button className="btn btn-ghost btn-sm" onClick={() => navigate(-1)}>{t("← Back to links")}</button>}
        </div>
      </div>

      {error && <div className="err">{error}</div>}

      {fraud && platform && <div style={{ marginBottom: 16 }}><TrendChart data={fraud} tz={fraudTZ} /></div>}

      {!platform && selected.size > 0 && (
        <div className="card pad sel-bar" style={{ marginBottom: 16, display: "flex", gap: 12, alignItems: "center", flexWrap: "wrap" }}>
          <strong style={{ fontSize: 13.5 }}>{t("{count} links selected", { count: selected.size })}</strong>
          <span className="muted" style={{ fontSize: 13 }}>{tooMany ? t("Select at most {count} links to narrow the statistics.", { count: MAX_KEYS }) : selTitle.length > 80 ? `${selTitle.slice(0, 80)}…` : selTitle}</span>
          <label style={{ display: "inline-flex", gap: 6, alignItems: "center", fontSize: 13, marginInlineStart: "auto" }}
            title={canSeparate ? t("One line per campaign or link") : t("Pick 2 to {max} campaigns or links", { max: MAX_ITEMS })}>
            <input type="checkbox" checked={separately && canSeparate} disabled={!canSeparate} onChange={(e) => setSeparately(e.target.checked)} />
            {t("Compare side by side")}
          </label>
          <button className="iconbtn" onClick={clearSel}>{t("Clear")}</button>
        </div>
      )}

      {!access.ready || loading ? (
        <div className="card"><div className="empty"><span className="spinner" /> {t("Loading…")}</div></div>
      ) : !platform && links.length === 0 ? (
        <div className="card"><div className="empty">{t("No links yet — make one on the Links page first.")}</div></div>
      ) : (
        <>
          <div data-tour="analytics-dashboard">
            <StatsDashboard scope={scope} items={items} level={access.level} cityStats={access.cityStats} onSummary={onSummary} />
            {!platform && <ConversionsPanel keys={scope.keys} campaigns={Object.fromEntries(campaigns.map((c) => [c.id, c.name]))} />}
          </div>

          {platform ? (
            <div className="card">
              <div className="list-toolbar">
                <h2 style={{ margin: 0, fontSize: 15 }}>{t("Busiest links")}</h2>
                <span className="muted" style={{ fontSize: 13 }}>{table ? t("{count} links clicked in this period", { count: table.linkCount }) : ""}</span>
              </div>
              <div className="table-wrap">
                <table className="links">
                  <thead><tr><th>{t("Link")}</th><th>{t("Clicks")}</th><th /></tr></thead>
                  <tbody>
                    {(table?.links ?? []).slice(0, 50).map((l) => {
                      const full = shortBase ? shortUrl(shortBase, l.key) : l.key;
                      return (
                        <tr key={l.key}>
                          <td dir="ltr"><a className="lk-short" href={full} target="_blank" rel="noreferrer">{full}</a></td>
                          <td><span className="clicks">{fmtNum(l.clicks)}</span></td>
                          <td><a className="iconbtn key" href={`/analytics/${l.key}`} target="_blank" rel="noreferrer">{t("View stats ↗")}</a></td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
              {table && table.links.length === 0 && <div className="empty">{t("No clicks in this period.")}</div>}
            </div>
          ) : (
            <>
              {campaigns.length > 0 && (
                <div className="card" style={{ marginBottom: 16 }}>
                  <div className="list-toolbar">
                    <h2 style={{ margin: 0, fontSize: 15 }}>{t("By campaign")}</h2>
                    <span className="muted" style={{ fontSize: 13 }}>{t("tick to narrow or compare · clicks in the selected period")}</span>
                  </div>
                  <div className="table-wrap">
                    <table className="links">
                      <thead>
                        <tr>
                          <th className="col-check"><TriCheck checked={allState.checked} indeterminate={allState.indeterminate} onChange={() => toggleGroup(links.map((l) => l.key))} label={t("Select all campaigns")} /></th>
                          <th>{t("Campaign")}</th><th className="col-bar">{t("Share of clicks")}</th><th>{t("Clicks")}</th><th />
                        </tr>
                      </thead>
                      <tbody>
                        {campRows.map((c) => {
                          const keys = campaignKeys(c.id);
                          const st = groupState(keys);
                          return (
                            <tr key={c.id} className={st.checked ? "row-sel" : undefined}>
                              <td className="col-check"><TriCheck checked={st.checked} indeterminate={st.indeterminate} onChange={() => toggleGroup(keys)} label={t("Select {name}", { name: c.name })} /></td>
                              <td><strong>{c.name}</strong></td>
                              <td className="col-bar">
                                <span className="hbar-track">
                                  <span className="hbar-fill" style={{ width: `${Math.round((c.clicks / maxCampClicks) * 100)}%` }} />
                                </span>
                              </td>
                              <td><span className="clicks">{fmtNum(c.clicks)}</span></td>
                              <td><a className="iconbtn key" href={`/campaigns/${c.id}`} target="_blank" rel="noreferrer" title={t("Opens in a new tab")}>{t("View stats ↗")}</a></td>
                            </tr>
                          );
                        })}
                        {noCampaignKeys.length > 0 && (() => {
                          const st = groupState(noCampaignKeys);
                          return (
                            <tr className={st.checked ? "row-sel" : undefined}>
                              <td className="col-check"><TriCheck checked={st.checked} indeterminate={st.indeterminate} onChange={() => toggleGroup(noCampaignKeys)} label={t("Select un-grouped links")} /></td>
                              <td><span className="muted">{t("No campaign")}</span></td>
                              <td className="col-bar">
                                <span className="hbar-track">
                                  <span className="hbar-fill" style={{ width: `${Math.round((noCampaignClicks / maxCampClicks) * 100)}%` }} />
                                </span>
                              </td>
                              <td><span className="clicks">{fmtNum(noCampaignClicks)}</span></td>
                              <td><a className="iconbtn key" href="/campaigns/none" target="_blank" rel="noreferrer" title={t("Opens in a new tab")}>{t("View stats ↗")}</a></td>
                            </tr>
                          );
                        })()}
                      </tbody>
                    </table>
                  </div>
                </div>
              )}

              <div className="card" data-tour="analytics-links">
                <div className="list-toolbar">
                  <h2 style={{ margin: 0, fontSize: 15 }}>{t("By link")}</h2>
                  <input className="search" type="search" placeholder={t("Search short or long URL…")} value={query} onChange={(e) => setQuery(e.target.value)} />
                </div>
                <div className="table-wrap">
                  <table className="links">
                    <thead>
                      <tr>
                        <th className="col-check"><TriCheck checked={allState.checked} indeterminate={allState.indeterminate} onChange={() => toggleGroup(links.map((l) => l.key))} label={t("Select all links")} /></th>
                        <th>{t("Link")}</th><th>{t("Points to")}</th><th>{t("Clicks")}</th><th />
                      </tr>
                    </thead>
                    <tbody>
                      {visible.map((l) => {
                        const full = shortBase ? shortUrl(shortBase, l.key) : l.key;
                        const sel = selected.has(l.key);
                        return (
                          <tr key={l.key} className={sel ? "row-sel" : undefined}>
                            <td className="col-check"><TriCheck checked={sel} onChange={() => toggleKey(l.key)} label={t("Select {name}", { name: l.key })} /></td>
                            <td dir="ltr"><a className="lk-short" href={full} target="_blank" rel="noreferrer" title={full}>{full}</a></td>
                            <td dir="ltr"><div className="lk-target" title={l.target}>{l.target}</div></td>
                            <td>{table ? <span className="clicks">{fmtNum(tot(l.key))}</span> : <span className="pending">…</span>}</td>
                            <td><a className="iconbtn key" href={`/analytics/${l.key}`} target="_blank" rel="noreferrer" title={t("Opens in a new tab")}>{t("View stats ↗")}</a></td>
                          </tr>
                        );
                      })}
                    </tbody>
                  </table>
                </div>
                {visible.length === 0 && <div className="empty">{t("No links match “{query}”.", { query })}</div>}
              </div>
            </>
          )}
        </>
      )}
    </>
  );
}
