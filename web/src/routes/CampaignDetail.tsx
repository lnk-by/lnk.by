import { useEffect, useState } from "react";
import { useNavigate, useParams } from "react-router-dom";
import { api } from "../api/client";
import { ensureActiveOrg } from "../lib/org";
import { session } from "../lib/session";
import { getShortUrlBase, shortUrl } from "../lib/config";
import { mergeStats } from "../lib/statsview";
import { StatsView } from "../components/StatsView";
import type { Stats } from "../api/types";

interface LinkRow {
  key: string;
  target: string;
  total: number;
}

// Per-campaign analytics: the campaign's links' stats aggregated into one view (same shape
// as a single link's detail), plus the list of links that make it up.
export default function CampaignDetail() {
  const { id } = useParams<{ id: string }>();
  const navigate = useNavigate();
  const [name, setName] = useState("");
  const [merged, setMerged] = useState<Stats | null>(null);
  const [rows, setRows] = useState<LinkRow[]>([]);
  const [statsLevel, setStatsLevel] = useState(3); // fail open until the plan is known
  const [shortBase, setShortBase] = useState("");
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let alive = true;
    (async () => {
      if (!id) return;
      const ungrouped = id === "none"; // sentinel: aggregate links with no campaign
      try {
        setShortBase(await getShortUrlBase().catch(() => ""));
        await ensureActiveOrg();
        const [campaign, allLinks] = await Promise.all([
          ungrouped ? Promise.resolve(null) : api.getCampaign(id),
          api.listShortURLs(),
        ]);
        const links = allLinks.filter((l) => (ungrouped ? !l.campaignId : l.campaignId === id));

        const results = await Promise.allSettled(links.map((l) => api.stats(l.key)));
        const statsList: Stats[] = [];
        const linkRows: LinkRow[] = links.map((l, i) => {
          const r = results[i];
          const s = r.status === "fulfilled" ? r.value : null;
          if (s) statsList.push(s);
          return { key: l.key, target: l.target, total: s?.total ?? 0 };
        });

        let lvl = 3;
        try {
          if (session.orgId) lvl = (await api.entitlements(session.orgId)).statsLevel;
        } catch {
          /* keep the open default */
        }

        if (alive) {
          setName(ungrouped ? "No campaign" : (campaign?.name ?? ""));
          setMerged(mergeStats(statsList, id));
          setRows(linkRows.sort((a, b) => b.total - a.total));
          setStatsLevel(lvl);
        }
      } catch (e) {
        if (alive) setError(e instanceof Error ? e.message : "Couldn't load campaign analytics.");
      } finally {
        if (alive) setLoading(false);
      }
    })();
    return () => {
      alive = false;
    };
  }, [id]);

  if (loading) {
    return (
      <div className="card">
        <div className="empty"><span className="spinner" /> Loading…</div>
      </div>
    );
  }
  if (error || !merged) {
    return (
      <>
        <div className="err">{error ?? "No analytics for this campaign."}</div>
        <button className="btn btn-ghost" onClick={() => navigate("/campaigns")}>← Back to campaigns</button>
      </>
    );
  }

  return (
    <>
      <div className="page-head">
        <div>
          <h1>{id === "none" ? "Analytics of ungrouped links" : `Analytics of campaign “${name}”`}</h1>
          <div className="sub">{rows.length} link{rows.length === 1 ? "" : "s"}</div>
        </div>
        <div className="right">
          <button className="iconbtn" onClick={() => navigate("/campaigns")}>← Campaigns</button>
        </div>
      </div>

      {rows.length === 0 ? (
        <div className="card"><div className="empty">{id === "none" ? "No ungrouped links — every link belongs to a campaign." : "No links in this campaign yet — assign one on the Links page."}</div></div>
      ) : (
        <>
          <div className="tiles">
            <div className="card tile">
              <div className="t-label">Total clicks</div>
              <div className="t-num tnum">{merged.total.toLocaleString()}</div>
            </div>
            <div className="card tile">
              <div className="t-label">Links</div>
              <div className="t-num tnum">{rows.length.toLocaleString()}</div>
            </div>
          </div>

          <StatsView stats={merged} level={statsLevel} />

          <div className="card" style={{ marginTop: 16 }}>
            <div className="list-toolbar"><h2 style={{ margin: 0, fontSize: 15 }}>Links in this campaign</h2></div>
            <div className="table-wrap">
              <table className="links">
                <thead>
                  <tr><th>Link</th><th>Points to</th><th>Clicks</th><th /></tr>
                </thead>
                <tbody>
                  {rows.map((r) => {
                    const full = shortBase ? shortUrl(shortBase, r.key) : r.key;
                    return (
                      <tr key={r.key}>
                        <td>
                          <a className="lk-short" href={full} target="_blank" rel="noreferrer" title={full}>{full}</a>
                        </td>
                        <td><div className="lk-target" title={r.target}>{r.target}</div></td>
                        <td><span className="clicks">{r.total.toLocaleString()}</span></td>
                        <td>
                          <button className="iconbtn key" onClick={() => navigate(`/analytics/${r.key}`)}>View stats →</button>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          </div>
        </>
      )}
    </>
  );
}
