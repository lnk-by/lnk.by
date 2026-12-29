// The referral contests card of the Referral bonus page (docs/REFERRAL_CONTESTS.md, "UI"): the
// organization's live rank this month / year (overall and in its country, the gap to the next place, days
// left), its prizes, and the announcement question ("May we announce you as …?") with the opt-in nickname.
import { useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { api } from "../api/client";
import type { ContestAnnounce, MyContest } from "../api/types";
import { daysLeft, rankLine, prizeLine, periodLabel, fmtMultiplier } from "../lib/contestText";
import { countryName } from "../lib/countries";
import { t } from "../lib/i18n";
import { ContestIcon } from "./BonusIcon";

const errText = (e: unknown) => (e instanceof Error ? e.message : String(e));

export default function ContestCard({ orgId, orgName }: { orgId: string; orgName: string }) {
  const [data, setData] = useState<MyContest | null>(null);
  const [editing, setEditing] = useState(false);
  const [choice, setChoice] = useState<Exclude<ContestAnnounce, "">>("anonymous");
  const [nick, setNick] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let alive = true;
    setData(null);
    api.myContest(orgId).then((d) => {
      if (!alive) return;
      setData(d);
      setChoice(d.consent.announce || "anonymous");
      setNick(d.consent.displayName);
    }, () => alive && setData(null));
    return () => {
      alive = false;
    };
  }, [orgId]);

  if (!data || (!data.enabled && data.prizes.length === 0)) return null;

  async function save() {
    setBusy(true);
    setError(null);
    try {
      const d = await api.setContestConsent(orgId, { announce: choice, displayName: nick.trim() });
      setData(d);
      setEditing(false);
    } catch (e) {
      setError(errText(e));
    } finally {
      setBusy(false);
    }
  }

  const running = data.prizes.filter((p) => p.status === "active" || p.status === "pending");
  const asking = data.consent.ask || editing;
  const won = running[0];
  return (
    <div className="card pad" style={{ marginBottom: 16, display: "grid", gap: 10 }}>
      <div className="chart-head" style={{ display: "flex", gap: 10, alignItems: "baseline", flexWrap: "wrap" }}>
        <h2><ContestIcon /> {t("Contests")}</h2>
        <Link to="/referrals/contest-rules" style={{ fontSize: 13 }}>{t("Rules and leaderboard")}</Link>
      </div>
      {running.map((p) => (
        <div key={p.contestId} className="ok-note" style={{ margin: 0 }}>{prizeLine(p)}</div>
      ))}
      {data.multiplier > 1 && (
        <div style={{ fontSize: 13 }}>{t("Your Referral bonus is multiplied by {multiplier} now.", { multiplier: fmtMultiplier(data.multiplier) })}</div>
      )}
      {data.enabled && data.periods.map((ps) => (
        <div key={ps.period} style={{ fontSize: 14 }}>
          <strong>{rankLine(ps)}</strong>
          <span className="muted"> · {t("{count} days left", { count: daysLeft(ps.endsAt) })}</span>
        </div>
      ))}
      {data.enabled && data.periods.length > 0 && (
        <div className="muted" style={{ fontSize: 12.5 }}>{t("A friend counts in the month their first paid days after the hold complete; only paying friends count, not sign-ups.")}</div>
      )}

      {asking ? (
        <div style={{ display: "grid", gap: 6, borderTop: "1px solid var(--line)", paddingTop: 10 }}>
          <div style={{ fontWeight: 600 }}>
            {won
              ? t("You won {period}! May we announce you as:", { period: periodLabel(won.period, won.startsAt) })
              : t("If you win, may we announce you as:")}
          </div>
          <label className="af-check" style={{ display: "flex", gap: 8, alignItems: "center" }}>
            <input type="radio" name="announce" checked={choice === "person"} onChange={() => setChoice("person")} />
            {data.consent.personName ? t("{name} (a person's name)", { name: data.consent.personName }) : t("your name (from your profile)")}
          </label>
          <label className="af-check" style={{ display: "flex", gap: 8, alignItems: "center" }}>
            <input type="radio" name="announce" checked={choice === "organization"} onChange={() => setChoice("organization")} />
            {t("{name} (the organization)", { name: orgName })}
          </label>
          <label className="af-check" style={{ display: "flex", gap: 8, alignItems: "center", flexWrap: "wrap" }}>
            <input type="radio" name="announce" checked={choice === "nickname"} onChange={() => setChoice("nickname")} />
            {t("a nickname")}
            <input className="fld-input" style={{ width: 200 }} maxLength={40} value={nick} placeholder={t("e.g. Link Wizards")}
              onChange={(e) => setNick(e.target.value)} aria-label={t("Public nickname")} />
          </label>
          <label className="af-check" style={{ display: "flex", gap: 8, alignItems: "center" }}>
            <input type="radio" name="announce" checked={choice === "anonymous"} onChange={() => setChoice("anonymous")} />
            {data.consent.country ? t("anonymously (\"an organization from {country}\")", { country: countryName(data.consent.country) }) : t("anonymously (\"an organization\")")}
          </label>
          <div className="muted" style={{ fontSize: 12.5 }}>{t("We remember the answer for later wins; change it here any time. Never emails or amounts.")}</div>
          {error && <div className="err" style={{ margin: 0 }}>{error}</div>}
          <div style={{ display: "flex", gap: 8 }}>
            <button className="btn btn-primary btn-sm" disabled={busy || (choice === "nickname" && !nick.trim())} onClick={() => void save()}>
              {busy ? <span className="spinner" /> : t("Save")}
            </button>
            {editing && <button className="btn btn-ghost btn-sm" onClick={() => setEditing(false)}>{t("Cancel")}</button>}
          </div>
        </div>
      ) : (
        <div className="muted" style={{ fontSize: 13 }}>
          {data.consent.publicName ? t("Shown publicly as {name}.", { name: data.consent.publicName }) : t("Shown publicly anonymously.")}{" "}
          <button className="link-btn" onClick={() => setEditing(true)}>{t("Change")}</button>
        </div>
      )}
    </div>
  );
}
