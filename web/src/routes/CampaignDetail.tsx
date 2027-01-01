import { useEffect, useState } from "react";
import { useNavigate, useParams } from "react-router-dom";
import { api } from "../api/client";
import { session } from "../lib/session";
import { ensureActiveOrg } from "../lib/org";
import { getShortUrlBase, shortUrl } from "../lib/config";
import { useStatsAccess } from "../lib/useStatsAccess";
import { StatsDashboard } from "../components/StatsDashboard";
import type { ShortURL, StatsSummary } from "../api/types";
import { fmtNum, t } from "../lib/i18n";
import { UsageMeter } from "../components/UsageMeter";
import { useUsage } from "../lib/useUsage";

// Per-campaign analytics (id "none": the links without a campaign), plus the links that make it up
// with their clicks in the chosen period. A superadmin may open any org's campaign, so they read it
// platform-wide.
export default function CampaignDetail() {
  const { id } = useParams<{ id: string }>();
  const navigate = useNavigate();
  const access = useStatsAccess();
  const ungrouped = id === "none";
  const [name, setName] = useState("");
  const [links, setLinks] = useState<ShortURL[] | null>(null);
  const [clicks, setClicks] = useState<Record<string, number>>({});
  const [shortBase, setShortBase] = useState("");
  const [error, setError] = useState<string | null>(null);
  const usage = useUsage(id && !ungrouped ? id : undefined);

  useEffect(() => {
    let alive = true;
    (async () => {
      if (!id) return;
      try {
        setShortBase(await getShortUrlBase().catch(() => ""));
        await ensureActiveOrg();
        const campaign = ungrouped ? null : await api.getCampaign(id);
        // a superadmin may open another organization's campaign (from the all-organizations list): its links
        // are only in the every-organization list
        const otherOrg = !!campaign?.organizationId && campaign.organizationId !== session.orgId;
        const all = await api.listShortURLs(otherOrg);
        if (!alive) return;
        setName(ungrouped ? t("No campaign") : (campaign?.name ?? ""));
        setLinks(all.filter((l) => (ungrouped ? !l.campaignId : l.campaignId === id)));
      } catch (e) {
        if (alive) setError(e instanceof Error ? e.message : t("Couldn't load the campaign."));
      }
    })();
    return () => {
      alive = false;
    };
  }, [id, ungrouped]);

  const onSummary = (s: StatsSummary | null) => setClicks(Object.fromEntries((s?.links ?? []).map((l) => [l.key, l.clicks])));

  if (!id) return null;
  const rows = (links ?? []).map((l) => ({ ...l, clicks: clicks[l.key] ?? 0 })).sort((a, b) => b.clicks - a.clicks);

  return (
    <>
      <div className="page-head">
        <div>
          <h1>{ungrouped ? t("Analytics of ungrouped links") : t("Analytics of campaign “{name}”", { name })}</h1>
          <div className="sub">{links ? t("{count} links", { count: links.length }) : "…"}</div>
        </div>
        <div className="right">
          <button className="iconbtn" onClick={() => navigate("/campaigns")}>{t("← Campaigns")}</button>
        </div>
      </div>

      {error && <div className="err">{error}</div>}
      {!ungrouped && <UsageMeter field="maxUrlsPerCampaign" state={usage} />}

      {!access.ready ? (
        <div className="card"><div className="empty"><span className="spinner" /> {t("Loading…")}</div></div>
      ) : (
        <StatsDashboard scope={{ campaign: id, platform: access.superadmin }} level={access.level} cityStats={access.cityStats} onSummary={onSummary} />
      )}

      {links && links.length === 0 && (
        <div className="card"><div className="empty">{ungrouped ? t("No ungrouped links — every link belongs to a campaign.") : t("No links in this campaign yet — assign one on the Links page.")}</div></div>
      )}
      {rows.length > 0 && (
        <div className="card" style={{ marginTop: 16 }}>
          <div className="list-toolbar"><h2 style={{ margin: 0, fontSize: 15 }}>{t("Links in this campaign")}</h2><span className="muted" style={{ fontSize: 13 }}>{t("clicks in the selected period")}</span></div>
          <div className="table-wrap">
            <table className="links">
              <thead>
                <tr><th>{t("Link")}</th><th>{t("Points to")}</th><th>{t("Clicks")}</th><th /></tr>
              </thead>
              <tbody>
                {rows.map((r) => {
                  const full = shortBase ? shortUrl(shortBase, r.key) : r.key;
                  return (
                    <tr key={r.key}>
                      <td dir="ltr"><a className="lk-short" href={full} target="_blank" rel="noreferrer" title={full}>{full}</a></td>
                      <td dir="ltr"><div className="lk-target" title={r.target}>{r.target}</div></td>
                      <td><span className="clicks">{fmtNum(r.clicks)}</span></td>
                      <td><button className="iconbtn key" onClick={() => navigate(`/analytics/${r.key}`)}>{t("View stats →")}</button></td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        </div>
      )}
    </>
  );
}
