import { useCallback, useEffect, useRef, useState } from "react";
import { useLocation, useNavigate } from "react-router-dom";
import { api } from "../api/client";
import { ensureActiveOrg } from "../lib/org";
import { useSession } from "../lib/useSession";
import { loadEntitlements } from "../lib/entitlements";
import { getShortUrlBase, shortUrl } from "../lib/config";
import { mergeStats } from "../lib/statsview";
import { StatsView } from "../components/StatsView";
import { SignInPrompt } from "../components/SignInPrompt";
import { TrendChart } from "../components/TrendChart";
import type { Campaign, ShortURL, Stats } from "../api/types";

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

export default function Analytics() {
  const { isLoggedIn } = useSession();
  const [links, setLinks] = useState<ShortURL[]>([]);
  const [campaigns, setCampaigns] = useState<Campaign[]>([]);
  const [statsByKey, setStatsByKey] = useState<Record<string, Stats>>({});
  const [statsLevel, setStatsLevel] = useState(3); // fail open until the plan is known
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [shortBase, setShortBase] = useState("");
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [query, setQuery] = useState("");
  // Superadmin-only: the platform-wide flagged-URL (fraud) trend, shown above the click analytics.
  const [fraud, setFraud] = useState<{ date: string; count: number }[] | null>(null);

  useEffect(() => {
    if (!isLoggedIn) return;
    api.me().then((me) => { if (me.superadmin) api.fraudTrend(365).then(setFraud).catch(() => {}); }).catch(() => {});
  }, [isLoggedIn]);

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      setShortBase(await getShortUrlBase().catch(() => ""));
      await ensureActiveOrg();
      const [list, camps] = await Promise.all([api.listShortURLs(), api.listCampaigns().catch(() => [])]);
      setLinks(list);
      setCampaigns(camps);
      loadEntitlements().then((e) => setStatsLevel(e?.statsLevel ?? 3)).catch(() => {});
      setLoading(false);

      // full per-link stats (powers the figures AND the combined/merged view)
      const results = await Promise.allSettled(list.map((s) => api.stats(s.key)));
      const byKey: Record<string, Stats> = {};
      list.forEach((s, i) => {
        const r = results[i];
        if (r.status === "fulfilled") byKey[s.key] = r.value;
      });
      setStatsByKey(byKey);
    } catch (e) {
      setError(e instanceof Error ? e.message : "Failed to load analytics.");
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    if (isLoggedIn) void load();
    else setLoading(false);
  }, [isLoggedIn, load]);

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

  if (!isLoggedIn) {
    return (
      <>
        <div className="page-head"><h1>Analytics</h1></div>
        <SignInPrompt note="See clicks, campaigns and per-link analytics for your account." />
      </>
    );
  }

  const tot = (key: string) => statsByKey[key]?.total ?? 0;
  const totalClicks = links.reduce((a, l) => a + tot(l.key), 0);
  const campaignName = new Map(campaigns.map((c) => [c.id, c.name]));

  // Per-campaign click totals keyed by id, so each row can link through to its stats view.
  // Links whose campaign is missing/unknown fall into an un-linkable "No campaign" bucket.
  const campClicks = new Map<string, number>();
  let noCampaignClicks = 0;
  for (const l of links) {
    const clicks = tot(l.key);
    if (l.campaignId && campaignName.has(l.campaignId)) {
      campClicks.set(l.campaignId, (campClicks.get(l.campaignId) ?? 0) + clicks);
    } else {
      noCampaignClicks += clicks;
    }
  }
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

  // The combined panel shows the selection, or ALL links when nothing is ticked, so the screen
  // lands on a full dashboard rather than an empty prompt.
  const allStats = links.map((l) => statsByKey[l.key]).filter(Boolean) as Stats[];
  const selectedLinks = links.filter((l) => selected.has(l.key));
  const selectedStats = selectedLinks.map((l) => statsByKey[l.key]).filter(Boolean) as Stats[];
  // The selected short URLs as a hover list for the subtitle (capped so the tooltip stays readable).
  const selectedList =
    selectedLinks.slice(0, 25).map((l) => (shortBase ? shortUrl(shortBase, l.key) : l.key)).join("\n") +
    (selectedLinks.length > 25 ? `\n…and ${selectedLinks.length - 25} more` : "");
  const activeStats = selected.size > 0 ? selectedStats : allStats;
  const merged = activeStats.length ? mergeStats(activeStats) : null;
  const statsReady = allStats.length > 0;
  const allState = groupState(links.map((l) => l.key));

  // Human description of the selection for the combined-stats subtitle: name whole campaigns
  // that are fully ticked, then any leftover individual links. Long lists collapse to a count,
  // with the full list kept in the tooltip.
  let selLabel = "all links — tick rows below to compare a subset";
  let selTitle = "";
  if (selected.size > 0) {
    if (selected.size === links.length) {
      selLabel = "all links";
    } else {
      const remaining = new Set(selected);
      const parts: string[] = [];
      for (const c of campaigns) {
        const keys = campaignKeys(c.id);
        if (keys.length && keys.every((k) => remaining.has(k))) {
          parts.push(c.name);
          keys.forEach((k) => remaining.delete(k));
        }
      }
      if (noCampaignKeys.length && noCampaignKeys.every((k) => remaining.has(k))) {
        parts.push("No campaign");
        noCampaignKeys.forEach((k) => remaining.delete(k));
      }
      for (const k of remaining) parts.push(k);
      selTitle = parts.join(", ");
      selLabel = parts.length <= 3 && selTitle.length <= 48 ? selTitle : `${parts.length} selected`;
    }
  }

  const q = query.trim().toLowerCase();
  const visible = links
    .filter((l) => !q || l.key.toLowerCase().includes(q) || l.target.toLowerCase().includes(q))
    .sort((a, b) => tot(b.key) - tot(a.key));

  return (
    <>
      <div className="page-head">
        <div>
          <h1>Analytics</h1>
          <div className="sub">
            {selectedLinks.length > 0 ? (
              <>
                Clicks across your{" "}
                <span className="sub-hover" title={selectedList}>
                  {selectedLinks.length} selected {selectedLinks.length > 1 ? "links" : "link"}
                </span>
              </>
            ) : (
              "Clicks across all your links, by campaign, and per link."
            )}
          </div>
        </div>
        {cameFromLinks && (
          <button className="btn btn-ghost btn-sm" onClick={() => navigate(-1)}>← Back to links</button>
        )}
      </div>

      {error && <div className="err">{error}</div>}

      {fraud && <div style={{ marginBottom: 16 }}><TrendChart data={fraud} /></div>}

      {loading ? (
        <div className="card"><div className="empty"><span className="spinner" /> Loading…</div></div>
      ) : links.length === 0 ? (
        <div className="card"><div className="empty">No links yet — make one on the Links page first.</div></div>
      ) : (
        <>
          <div className="tiles">
            <div className="card tile">
              <div className="t-label">Total clicks</div>
              <div className="t-num tnum">{totalClicks.toLocaleString()}</div>
            </div>
            <div className="card tile">
              <div className="t-label">Links</div>
              <div className="t-num tnum">{links.length.toLocaleString()}</div>
            </div>
            <div className="card tile">
              <div className="t-label">Campaigns</div>
              <div className="t-num tnum">{campaigns.length.toLocaleString()}</div>
            </div>
          </div>

          {/* combined statistics — all links by default, or just the ticked selection */}
          <div className="card pad" style={{ marginBottom: 16 }}>
            <div className="list-toolbar">
              <h2 style={{ margin: 0, fontSize: 15 }}>Combined statistics</h2>
              <div style={{ display: "flex", gap: 10, alignItems: "center" }}>
                <span className="muted sel-label" style={{ fontSize: 13 }} title={selTitle || undefined}>{selLabel}</span>
                {selected.size > 0 && <button className="iconbtn" onClick={clearSel}>Clear</button>}
              </div>
            </div>
            {selected.size > 0 && (
              <div className="sel-chips">
                {selectedLinks.slice(0, 12).map((l) => (
                  <button
                    key={l.key}
                    type="button"
                    className="sel-chip"
                    title={shortBase ? shortUrl(shortBase, l.key) : l.key}
                    onClick={() => navigate(`/analytics/${l.key}`)}
                  >
                    {l.key}
                  </button>
                ))}
                {selected.size > 12 && <span className="sel-chip-more">+{selected.size - 12} more…</span>}
              </div>
            )}
            {!statsReady ? (
              <div className="empty"><span className="spinner" /> Loading…</div>
            ) : merged ? (
              <StatsView stats={merged} level={statsLevel} />
            ) : (
              <div className="empty">No clicks yet.</div>
            )}
          </div>

          {campaigns.length > 0 && (
            <div className="card" style={{ marginBottom: 16 }}>
              <div className="list-toolbar">
                <h2 style={{ margin: 0, fontSize: 15 }}>By campaign</h2>
              </div>
              <div className="table-wrap">
                <table className="links">
                  <thead>
                    <tr>
                      <th className="col-check"><TriCheck checked={allState.checked} indeterminate={allState.indeterminate} onChange={() => toggleGroup(links.map((l) => l.key))} label="Select all campaigns" /></th>
                      <th>Campaign</th><th className="col-bar">Share</th><th>Clicks</th><th />
                    </tr>
                  </thead>
                  <tbody>
                    {campRows.map((c) => {
                      const keys = campaignKeys(c.id);
                      const st = groupState(keys);
                      return (
                        <tr key={c.id} className={st.checked ? "row-sel" : undefined}>
                          <td className="col-check"><TriCheck checked={st.checked} indeterminate={st.indeterminate} onChange={() => toggleGroup(keys)} label={`Select ${c.name}`} /></td>
                          <td><strong>{c.name}</strong></td>
                          <td className="col-bar">
                            <span className="hbar-track">
                              <span className="hbar-fill" style={{ width: `${Math.round((c.clicks / maxCampClicks) * 100)}%` }} />
                            </span>
                          </td>
                          <td><span className="clicks">{c.clicks.toLocaleString()}</span></td>
                          <td>
                            <a className="iconbtn key" href={`/campaigns/${c.id}`} target="_blank" rel="noreferrer" title="Opens in a new tab">View stats ↗</a>
                          </td>
                        </tr>
                      );
                    })}
                    {noCampaignClicks > 0 && (() => {
                      const st = groupState(noCampaignKeys);
                      return (
                        <tr className={st.checked ? "row-sel" : undefined}>
                          <td className="col-check"><TriCheck checked={st.checked} indeterminate={st.indeterminate} onChange={() => toggleGroup(noCampaignKeys)} label="Select un-grouped links" /></td>
                          <td><span className="muted">No campaign</span></td>
                          <td className="col-bar">
                            <span className="hbar-track">
                              <span className="hbar-fill" style={{ width: `${Math.round((noCampaignClicks / maxCampClicks) * 100)}%` }} />
                            </span>
                          </td>
                          <td><span className="clicks">{noCampaignClicks.toLocaleString()}</span></td>
                          <td>
                            <a className="iconbtn key" href="/campaigns/none" target="_blank" rel="noreferrer" title="Opens in a new tab">View stats ↗</a>
                          </td>
                        </tr>
                      );
                    })()}
                  </tbody>
                </table>
              </div>
            </div>
          )}

          <div className="card">
            <div className="list-toolbar">
              <h2 style={{ margin: 0, fontSize: 15 }}>By link</h2>
              <input
                className="search"
                type="search"
                placeholder="Search short or long URL…"
                value={query}
                onChange={(e) => setQuery(e.target.value)}
              />
            </div>
            <div className="table-wrap">
              <table className="links">
                <thead>
                  <tr>
                    <th className="col-check"><TriCheck checked={allState.checked} indeterminate={allState.indeterminate} onChange={() => toggleGroup(links.map((l) => l.key))} label="Select all links" /></th>
                    <th>Link</th><th>Points to</th><th>Clicks</th><th />
                  </tr>
                </thead>
                <tbody>
                  {visible.map((l) => {
                    const full = shortBase ? shortUrl(shortBase, l.key) : l.key;
                    const sel = selected.has(l.key);
                    return (
                      <tr key={l.key} className={sel ? "row-sel" : undefined}>
                        <td className="col-check"><TriCheck checked={sel} onChange={() => toggleKey(l.key)} label={`Select ${l.key}`} /></td>
                        <td>
                          <a className="lk-short" href={full} target="_blank" rel="noreferrer" title={full}>
                            {full}
                          </a>
                        </td>
                        <td><div className="lk-target" title={l.target}>{l.target}</div></td>
                        <td>
                          {l.key in statsByKey ? (
                            <span className="clicks">{tot(l.key).toLocaleString()}</span>
                          ) : (
                            <span className="pending">…</span>
                          )}
                        </td>
                        <td>
                          <a className="iconbtn key" href={`/analytics/${l.key}`} target="_blank" rel="noreferrer" title="Opens in a new tab">View stats ↗</a>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
            {visible.length === 0 && <div className="empty">No links match “{query}”.</div>}
          </div>
        </>
      )}
    </>
  );
}
