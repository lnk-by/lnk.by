import { useCallback, useEffect, useState } from "react";
import { useNavigate } from "react-router-dom";
import { api } from "../api/client";
import { ensureActiveOrg } from "../lib/org";
import { useSession } from "../lib/useSession";
import { getShortUrlBase, shortUrl } from "../lib/config";
import { RankedBars, ranked } from "../components/charts";
import type { Campaign, ShortURL } from "../api/types";

export default function Analytics() {
  const { isLoggedIn } = useSession();
  const navigate = useNavigate();
  const [links, setLinks] = useState<ShortURL[]>([]);
  const [campaigns, setCampaigns] = useState<Campaign[]>([]);
  const [totals, setTotals] = useState<Record<string, number>>({});
  const [shortBase, setShortBase] = useState("");
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [query, setQuery] = useState("");

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      setShortBase(await getShortUrlBase().catch(() => ""));
      await ensureActiveOrg();
      const [list, camps] = await Promise.all([api.listShortURLs(), api.listCampaigns().catch(() => [])]);
      setLinks(list);
      setCampaigns(camps);
      setLoading(false);

      // click totals per link (for the overall / by-campaign / by-link figures)
      const results = await Promise.allSettled(list.map((s) => api.stats(s.key)));
      const t: Record<string, number> = {};
      list.forEach((s, i) => {
        const r = results[i];
        t[s.key] = r.status === "fulfilled" ? r.value.total : 0;
      });
      setTotals(t);
    } catch (e) {
      setError(e instanceof Error ? e.message : "Failed to load analytics.");
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    if (isLoggedIn) void load();
    else setLoading(false);
  }, [isLoggedIn, load]);

  if (!isLoggedIn) {
    return (
      <>
        <div className="page-head"><h1>Analytics</h1></div>
        <div className="card"><div className="empty">Sign in to see link analytics.</div></div>
      </>
    );
  }

  const totalClicks = Object.values(totals).reduce((a, b) => a + b, 0);
  const campaignName = new Map(campaigns.map((c) => [c.id, c.name]));
  const byCampaign: Record<string, number> = {};
  for (const l of links) {
    const name = l.campaignId ? campaignName.get(l.campaignId) ?? "Unknown campaign" : "No campaign";
    byCampaign[name] = (byCampaign[name] ?? 0) + (totals[l.key] ?? 0);
  }
  const campaignData = ranked(byCampaign);

  const q = query.trim().toLowerCase();
  const visible = links
    .filter((l) => !q || l.key.toLowerCase().includes(q) || l.target.toLowerCase().includes(q))
    .sort((a, b) => (totals[b.key] ?? 0) - (totals[a.key] ?? 0));

  return (
    <>
      <div className="page-head">
        <div>
          <h1>Analytics</h1>
          <div className="sub">Clicks across all your links, by campaign, and per link.</div>
        </div>
      </div>

      {error && <div className="err">{error}</div>}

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

          <div className="card pad" style={{ marginBottom: 16 }}>
            <div className="chart-head"><h2>Clicks by campaign</h2></div>
            <RankedBars data={campaignData} emptyText="No clicks yet" />
          </div>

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
                  <tr><th>Link</th><th>Points to</th><th>Clicks</th><th /></tr>
                </thead>
                <tbody>
                  {visible.map((l) => {
                    const full = shortBase ? shortUrl(shortBase, l.key) : l.key;
                    return (
                      <tr key={l.key}>
                        <td>
                          <a className="lk-short" href={full} target="_blank" rel="noreferrer" title={full}>
                            {full}
                          </a>
                        </td>
                        <td><div className="lk-target" title={l.target}>{l.target}</div></td>
                        <td>
                          {l.key in totals ? (
                            <span className="clicks">{totals[l.key].toLocaleString()}</span>
                          ) : (
                            <span className="pending">…</span>
                          )}
                        </td>
                        <td>
                          <button className="iconbtn key" onClick={() => navigate(`/analytics/${l.key}`)}>View stats →</button>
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
