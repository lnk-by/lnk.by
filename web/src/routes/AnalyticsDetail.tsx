import { useEffect, useState } from "react";
import { useNavigate, useParams } from "react-router-dom";
import { getShortUrlBase, shortUrl } from "../lib/config";
import { useStatsAccess } from "../lib/useStatsAccess";
import { StatsDashboard } from "../components/StatsDashboard";
import { t } from "../lib/i18n";

// One link's analytics. A superadmin may open a link of any org, so they read it platform-wide.
export default function AnalyticsDetail() {
  const { key } = useParams<{ key: string }>();
  const navigate = useNavigate();
  const access = useStatsAccess();
  const [shortBase, setShortBase] = useState("");

  useEffect(() => {
    getShortUrlBase().then(setShortBase).catch(() => {});
  }, []);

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
        </div>
      </div>

      {access.ready ? (
        <StatsDashboard scope={{ keys: [key], platform: access.superadmin }} level={access.level} />
      ) : (
        <div className="card"><div className="empty"><span className="spinner" /> {t("Loading…")}</div></div>
      )}
    </>
  );
}
