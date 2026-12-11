import { useEffect, useState, type ReactNode } from "react";
import { useNavigate, useParams } from "react-router-dom";
import { api } from "../api/client";
import { ensureActiveOrg } from "../lib/org";
import { session } from "../lib/session";
import { getShortUrlBase, shortUrl } from "../lib/config";
import { LockOverlay } from "../components/Upgrade";
import { BarChart, RankedBars, ranked, type Datum } from "../components/charts";
import type { Stats } from "../api/types";

// Gate richer analytics behind the plan's stats level. Stats are always collected; lower
// tiers just see the section blurred with an upgrade nudge (a marketing tease, not a wall).
function Gated({ need, level, children }: { need: number; level: number; children: ReactNode }) {
  if (level >= need) return <>{children}</>;
  return (
    <div className="locked-wrap">
      <div className="locked-content" aria-hidden="true">
        {children}
      </div>
      <LockOverlay note="Available on a higher plan" />
    </div>
  );
}

// prettier labels for the user-agent buckets the API returns (device_desktop, os_windows, …)
function agentLabel(key: string): string {
  const [group, ...rest] = key.split("_");
  const name = rest.join(" ");
  const g = group === "device" ? "" : group === "os" ? "OS: " : group === "browser" ? "" : group + ": ";
  return (g + name).replace(/\b\w/g, (c) => c.toUpperCase());
}

// byDay is a {YYYY-MM-DD -> clicks} map. Render a continuous window of the last `days`
// calendar days (UTC, to match the backend buckets), filling 0 for days with no clicks —
// so a single active day shows as one thin bar in context, not a full-width rectangle.
function dailySeries(byDay: Record<string, number>, days = 30): Datum[] {
  const today = new Date();
  const out: Datum[] = [];
  for (let i = days - 1; i >= 0; i--) {
    const d = new Date(Date.UTC(today.getUTCFullYear(), today.getUTCMonth(), today.getUTCDate() - i));
    const date = d.toISOString().slice(0, 10); // YYYY-MM-DD (UTC)
    const idx = days - 1 - i; // 0 (oldest) → days-1 (today), left→right
    const showTick = idx % 5 === 0 || i === 0; // sparse ticks + always today
    out.push({ label: date, value: byDay[date] ?? 0, tick: showTick ? date.slice(5) : undefined });
  }
  return out;
}

// byHour is a {"00".."23" -> clicks} map; render all 24 hours, filling gaps with 0.
function hourSeries(byHour: Record<string, number>): Datum[] {
  return Array.from({ length: 24 }, (_, h) => {
    const hh = String(h).padStart(2, "0");
    return { label: `${hh}:00`, value: byHour[hh] ?? 0, tick: hh };
  });
}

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
          <div className="sub mono" style={{ color: "var(--primary)" }}>
            {shortBase ? shortUrl(shortBase, stats.key) : stats.key}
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

      <Gated need={2} level={statsLevel}>
        <div className="card pad" style={{ marginBottom: 16 }}>
          <div className="chart-head"><h2>Clicks per day</h2><span className="muted">last 30 days (UTC)</span></div>
          <BarChart data={dailySeries(stats.byDay)} />
        </div>
      </Gated>

      <Gated need={3} level={statsLevel}>
        <div className="card pad" style={{ marginBottom: 16 }}>
          <div className="chart-head"><h2>By hour of day</h2><span className="muted">summed across all days (UTC)</span></div>
          <BarChart data={hourSeries(stats.byHour)} />
        </div>
      </Gated>

      <Gated need={3} level={statsLevel}>
        <div className="breakdown">
          <div className="card pad">
            <div className="chart-head"><h2>Top countries</h2></div>
            <RankedBars data={ranked(stats.byCountry, 8)} />
          </div>
          <div className="card pad">
            <div className="chart-head"><h2>Devices &amp; browsers</h2></div>
            <RankedBars data={ranked(stats.byAgent, 8).map((d) => ({ ...d, label: agentLabel(d.label) }))} />
          </div>
        </div>
      </Gated>

      <div className="footnote">
        <span className="mono">GET /shorturls/{stats.key}/stats</span>
        <span>— every number here comes straight from the API.</span>
      </div>
    </>
  );
}
