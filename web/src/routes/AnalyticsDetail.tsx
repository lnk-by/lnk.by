import { useEffect, useState } from "react";
import { useNavigate, useParams } from "react-router-dom";
import { api } from "../api/client";
import { ensureActiveOrg } from "../lib/org";
import { session } from "../lib/session";
import { getShortUrlBase, shortUrl } from "../lib/config";
import { StatsView } from "../components/StatsView";
import type { Stats } from "../api/types";

function download(name: string, text: string, type: string) {
  const url = URL.createObjectURL(new Blob([text], { type }));
  const a = document.createElement("a");
  a.href = url;
  a.download = name;
  a.click();
  URL.revokeObjectURL(url);
}

export default function AnalyticsDetail() {
  const { key } = useParams<{ key: string }>();
  const navigate = useNavigate();
  const [stats, setStats] = useState<Stats | null>(null);
  const [statsLevel, setStatsLevel] = useState(3); // fail open until the plan is known
  const [shortBase, setShortBase] = useState("");
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let alive = true;
    (async () => {
      if (!key) return;
      try {
        setShortBase(await getShortUrlBase().catch(() => ""));
        await ensureActiveOrg();
        const s = await api.stats(key);
        // the reveal level is a marketing tease, so a failed lookup fails open (show all)
        let lvl = 3;
        try {
          if (session.orgId) lvl = (await api.entitlements(session.orgId)).statsLevel;
        } catch {
          /* keep the open default */
        }
        if (alive) {
          setStats(s);
          setStatsLevel(lvl);
        }
      } catch (e) {
        if (alive) setError(e instanceof Error ? e.message : "Couldn't load stats.");
      } finally {
        if (alive) setLoading(false);
      }
    })();
    return () => {
      alive = false;
    };
  }, [key]);

  async function exportCSV() {
    if (!key) return;
    try {
      download(`${key}-stats.csv`, await api.statsCSV(key), "text/csv");
    } catch (e) {
      setError(e instanceof Error ? e.message : "Export failed.");
    }
  }

  if (loading) {
    return (
      <div className="card">
        <div className="empty"><span className="spinner" /> Loading…</div>
      </div>
    );
  }
  if (!stats) {
    return (
      <>
        <div className="err">{error ?? "No stats for this link."}</div>
        <button className="btn btn-ghost" onClick={() => navigate("/analytics")}>← Back</button>
      </>
    );
  }

  return (
    <>
      <div className="page-head">
        <div>
          <h1>Analytics</h1>
          <div className="sub">
            Single link · <span className="mono" style={{ color: "var(--primary)" }}>{shortBase ? shortUrl(shortBase, stats.key) : stats.key}</span>
          </div>
        </div>
        <div className="right" style={{ display: "flex", gap: 8 }}>
          <button className="iconbtn" onClick={() => void exportCSV()}>Export CSV</button>
          <button className="iconbtn" onClick={() => download(`${stats.key}-stats.json`, JSON.stringify(stats, null, 2), "application/json")}>JSON</button>
        </div>
      </div>

      {error && <div className="err">{error}</div>}

      <div className="tiles">
        <div className="card tile">
          <div className="t-label">Total clicks</div>
          <div className="t-num tnum">{stats.total.toLocaleString()}</div>
        </div>
      </div>

      <StatsView stats={stats} level={statsLevel} />

      <div className="footnote">
        <span className="mono">GET /shorturls/{stats.key}/stats</span>
        <span>— every number here comes straight from the API.</span>
      </div>
    </>
  );
}
