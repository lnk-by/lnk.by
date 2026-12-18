import { useEffect, useState } from "react";
import { useNavigate, useParams } from "react-router-dom";
import { api } from "../api/client";
import { getShortUrlBase, shortUrl } from "../lib/config";
import { useStatsAccess } from "../lib/useStatsAccess";
import { StatsDashboard } from "../components/StatsDashboard";
import type { StatsSummary } from "../api/types";
import { t } from "../lib/i18n";

function download(name: string, text: string, type: string) {
  const url = URL.createObjectURL(new Blob([text], { type }));
  const a = document.createElement("a");
  a.href = url;
  a.download = name;
  a.click();
  URL.revokeObjectURL(url);
}

// One link's analytics. A superadmin may open a link of any org, so they read it platform-wide.
export default function AnalyticsDetail() {
  const { key } = useParams<{ key: string }>();
  const navigate = useNavigate();
  const access = useStatsAccess();
  const [shortBase, setShortBase] = useState("");
  const [summary, setSummary] = useState<StatsSummary | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    getShortUrlBase().then(setShortBase).catch(() => {});
  }, []);

  async function exportCSV() {
    if (!key) return;
    try {
      download(`${key}-stats.csv`, await api.statsCSV(key), "text/csv");
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Export failed."));
    }
  }

  if (!key) return null;
  return (
    <>
      <div className="page-head">
        <div>
          <h1>{t("Analytics")}</h1>
          <div className="sub">
            {t("Single link")} · <span className="mono" dir="ltr" style={{ color: "var(--primary)" }}>{shortBase ? shortUrl(shortBase, key) : key}</span>
          </div>
        </div>
        <div className="right" style={{ display: "flex", gap: 8 }}>
          <button className="btn btn-ghost btn-sm" onClick={() => navigate(-1)}>{t("← Back")}</button>
          <button className="iconbtn" title={t("All-time counters, as CSV")} onClick={() => void exportCSV()}>{t("Export CSV")}</button>
          <button className="iconbtn" disabled={!summary} title={t("This period, as shown")}
            onClick={() => summary && download(`${key}-${summary.from}-${summary.to}.json`, JSON.stringify(summary, null, 2), "application/json")}>
            JSON
          </button>
        </div>
      </div>

      {error && <div className="err">{error}</div>}

      {access.ready ? (
        <StatsDashboard scope={{ keys: [key], platform: access.superadmin }} level={access.level} onSummary={setSummary} />
      ) : (
        <div className="card"><div className="empty"><span className="spinner" /> {t("Loading…")}</div></div>
      )}
    </>
  );
}
