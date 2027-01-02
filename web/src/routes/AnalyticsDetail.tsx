import { useEffect, useState } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import { api } from "../api/client";
import type { FlowKind, FlowReport } from "../api/types";
import { FlowPanel, FlowRange, flowDefaultRange } from "./Flows";
import { getShortUrlBase, shortUrl } from "../lib/config";
import { useStatsAccess } from "../lib/useStatsAccess";
import { StatsDashboard } from "../components/StatsDashboard";
import { ConversionsPanel } from "../components/ConversionsPanel";
import { t } from "../lib/i18n";

// One link's analytics. A superadmin may open a link of any org, so they read it platform-wide.
export default function AnalyticsDetail() {
  const { key } = useParams<{ key: string }>();
  const navigate = useNavigate();
  const access = useStatsAccess();
  const [shortBase, setShortBase] = useState("");
  // the link's route and landing page, whose flows (where its visitors went next) follow the dashboard
  const [sources, setSources] = useState<{ kind: FlowKind; id: string }[]>([]);

  useEffect(() => {
    getShortUrlBase().then(setShortBase).catch(() => {});
  }, []);
  useEffect(() => {
    if (!key) return;
    let alive = true;
    api
      .getShortURL(key)
      .then((su) => {
        if (!alive) return;
        const out: { kind: FlowKind; id: string }[] = [];
        if (su.routerId) out.push({ kind: "router", id: su.routerId });
        if (su.landingPageId) out.push({ kind: "page", id: su.landingPageId });
        setSources(out);
      })
      .catch(() => {}); // e.g. a superadmin reading another org's link: no flows section
    return () => {
      alive = false;
    };
  }, [key]);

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
        <>
          <StatsDashboard scope={{ keys: [key], platform: access.superadmin }} level={access.level} cityStats={access.cityStats} />
          {!access.superadmin && <ConversionsPanel keys={[key]} />}
          {sources.map((src) => <LinkFlow key={src.kind + src.id} kind={src.kind} id={src.id} />)}
        </>
      ) : (
        <div className="card"><div className="empty"><span className="spinner" /> {t("Loading…")}</div></div>
      )}
    </>
  );
}

// LinkFlow is the flow of the link's route or landing page: where its visitors went next. A route or page
// may be shared by several links; its flow then counts them all, and the note says so.
function LinkFlow({ kind, id }: { kind: FlowKind; id: string }) {
  const [{ from, to }, setRange] = useState(flowDefaultRange);
  const [rep, setRep] = useState<FlowReport | null>(null);
  const shared = (rep?.entryLinks.length ?? 0) > 1;
  return (
    <section style={{ marginTop: 28 }}>
      <div className="page-head" style={{ marginBottom: 12 }}>
        <div>
          <h2 style={{ margin: 0 }}>{kind === "router" ? t("Where the route sent visitors") : t("Where page visitors went next")}</h2>
          <div className="sub">
            {rep?.name}
            {shared && <> · {t("counts all {n} links that open it, not only this one", { n: rep?.entryLinks.length ?? 0 })}</>}
          </div>
        </div>
        <div className="right">
          <Link className="btn btn-ghost btn-sm" to={`/analytics/flows/${kind}/${id}`}>{t("Open flow →")}</Link>
        </div>
      </div>
      <FlowRange from={from} to={to} setFrom={(v) => setRange((r) => ({ ...r, from: v }))} setTo={(v) => setRange((r) => ({ ...r, to: v }))} />
      <FlowPanel kind={kind} id={id} from={from} to={to} onReport={setRep} />
    </section>
  );
}
