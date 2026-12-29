// Superadmin → Referral bonus → Contests (docs/REFERRAL_CONTESTS.md, "UI"): the running period's live
// standings, closed contests with their ranking, Approve / Reject of proposed results, revoking a prize, and
// "close period now" for testing with the fake payment provider.
import { useCallback, useEffect, useState } from "react";
import { api } from "../api/client";
import type { AdminContest, AdminContestEntry, AdminContestStandings, ContestPeriod } from "../api/types";
import { countryName } from "../lib/countries";
import { fmtMultiplier, periodLabel } from "../lib/contestText";
import { fmtDate, fmtNum, t } from "../lib/i18n";
import { formatMoney } from "../lib/money";
import { useConfirm } from "./Confirm";

const errText = (e: unknown) => (e instanceof Error ? e.message : String(e));

function statusPill(s: string): string {
  switch (s) {
    case "approved":
    case "active": return "pill-approved";
    case "proposed":
    case "pending": return "pill-pending";
    case "rejected":
    case "revoked": return "pill-rejected";
    default: return "";
  }
}

function statusName(s: string): string {
  switch (s) {
    case "proposed": return t("Waiting for review");
    case "approved": return t("Approved");
    case "rejected": return t("Rejected");
    case "pending": return t("Prize after approval");
    case "active": return t("Prize running");
    case "revoked": return t("Prize revoked");
    default: return s;
  }
}

function flagText(f: string): string {
  return f === "friends_elsewhere" ? t("friends pay from other countries") : f;
}

function EntriesTable({ entries, currency, onRevoke }: { entries: AdminContestEntry[]; currency: string; onRevoke?: (e: AdminContestEntry) => void }) {
  if (entries.length === 0) return <div className="empty">{t("No confirmed paying friends in this period.")}</div>;
  return (
    <div className="table-wrap">
      <table className="links">
        <thead>
          <tr>
            <th>#</th>
            <th>{t("Organization")}</th>
            <th>{t("Shown publicly as")}</th>
            <th>{t("Country")}</th>
            <th>{t("Paying friends")}</th>
            <th>{t("They pay a month")}</th>
            <th>{t("Prize")}</th>
            <th />
          </tr>
        </thead>
        <tbody>
          {entries.map((e) => (
            <tr key={e.orgId}>
              <td>{e.rank}</td>
              <td>{e.orgName}{(e.flags ?? []).map((f) => <span key={f} className="pill pill-rejected" style={{ marginInlineStart: 6, textTransform: "none" }}>{flagText(f)}</span>)}</td>
              <td>{e.publicName || <span className="muted">{t("anonymous")}</span>}</td>
              <td>{e.country ? countryName(e.country) : "—"}</td>
              <td>{fmtNum(e.qualified)}</td>
              <td style={{ whiteSpace: "nowrap" }}>{formatMoney(e.amountMinor, currency)}{e.mixed ? " " + t("+ other currencies") : ""}</td>
              <td>
                {e.prizeStatus && (
                  <span className={"pill " + statusPill(e.prizeStatus)} style={{ textTransform: "none" }}>
                    {e.prizeMultiplier ? fmtMultiplier(e.prizeMultiplier) + " · " : ""}{statusName(e.prizeStatus)}
                    {e.prizeStatus === "active" && e.prizeUntil ? " · " + t("until {date}", { date: fmtDate(e.prizeUntil) }) : ""}
                  </span>
                )}
              </td>
              <td style={{ textAlign: "end" }}>
                {onRevoke && (e.prizeStatus === "active" || e.prizeStatus === "pending") && (
                  <button className="iconbtn danger" onClick={() => onRevoke(e)}>{t("Revoke prize")}</button>
                )}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

export default function ReferralContestsAdmin() {
  const confirm = useConfirm();
  const [period, setPeriod] = useState<ContestPeriod>("month");
  const [standings, setStandings] = useState<AdminContestStandings | null>(null);
  const [contests, setContests] = useState<AdminContest[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const load = useCallback(async () => {
    try {
      const [s, list] = await Promise.all([api.adminContestStandings(period), api.adminContests()]);
      setStandings(s);
      setContests(list ?? []);
    } catch (e) {
      setError(errText(e));
    }
  }, [period]);
  useEffect(() => {
    void load();
  }, [load]);

  async function act(f: () => Promise<unknown>, done: string) {
    setBusy(true);
    setError(null);
    setNotice(null);
    try {
      await f();
      setNotice(done);
      await load();
    } catch (e) {
      setError(errText(e));
    } finally {
      setBusy(false);
    }
  }

  async function closeNow() {
    const ok = await confirm({
      title: t("Close the running period now?"),
      body: t("For testing with the fake payment provider: the friends confirmed so far are ranked and the results wait for review; the period then won't close again at its end."),
      confirmLabel: t("Close now"),
      cancelLabel: t("Cancel"),
    });
    if (ok) await act(() => api.closeContestNow(period), t("Closed. The results are below."));
  }

  async function revoke(k: AdminContest, e: AdminContestEntry) {
    const ok = await confirm({
      title: t("Revoke the prize of {org}?", { org: e.orgName }),
      body: t("Its extra Referral bonus ends now."),
      confirmLabel: t("Revoke prize"),
      cancelLabel: t("Cancel"),
      danger: true,
    });
    if (ok) await act(() => api.revokeContestPrize(k.id, e.orgId), t("Prize revoked."));
  }

  return (
    <div style={{ display: "grid", gap: 16 }}>
      {error && <div className="err" style={{ margin: 0 }}>{error}</div>}
      {notice && <div className="ok-note" style={{ margin: 0 }}>{notice}</div>}
      <div className="card pad">
        <div className="chart-head" style={{ display: "flex", gap: 10, alignItems: "center", flexWrap: "wrap" }}>
          <h2>{standings ? t("Standings — {period}", { period: periodLabel(standings.period, standings.startsAt) }) : t("Standings")}</h2>
          <select value={period} onChange={(e) => setPeriod(e.target.value as ContestPeriod)} aria-label={t("Period")}>
            <option value="month">{t("This month")}</option>
            <option value="year">{t("This year")}</option>
          </select>
          <button className="btn btn-ghost btn-sm" disabled={busy} onClick={() => void closeNow()} title={t("Only with the fake payment provider")}>
            {t("Close period now (test)")}
          </button>
        </div>
        {standings && (
          <div className="muted" style={{ fontSize: 13, marginBottom: 8 }}>
            {standings.rules.winners > 0
              ? t("{count} places, at least {min} paying friends; live, not final.", { count: standings.rules.winners, min: standings.rules.minQualified })
              : t("No contest in this period (places = 0).")}
          </div>
        )}
        {!standings ? <div className="empty"><span className="spinner" /></div> : <EntriesTable entries={standings.entries} currency={standings.currency} />}
      </div>

      <div style={{ display: "grid", gap: 10 }}>
        <h2 style={{ fontSize: 18, margin: 0 }}>{t("Results")}</h2>
        {contests === null && <div className="card"><div className="empty"><span className="spinner" /></div></div>}
        {contests?.length === 0 && <div className="card"><div className="empty">{t("No closed contests yet.")}</div></div>}
        {contests?.map((k) => (
          <div key={k.id} className="card pad">
            <div style={{ display: "flex", gap: 10, alignItems: "center", flexWrap: "wrap", marginBottom: 8 }}>
              <strong>{periodLabel(k.period, k.startsAt)}</strong>
              <span>{k.scope === "country" ? countryName(k.country) : t("Overall")}</span>
              <span className={"pill " + statusPill(k.status)} style={{ textTransform: "none" }}>{statusName(k.status)}</span>
              {k.test && <span className="pill" style={{ textTransform: "none" }}>{t("test close")}</span>}
              <span className="muted" style={{ fontSize: 13 }}>{t("Closed {date}", { date: fmtDate(k.closedAt) })}</span>
              {k.status === "proposed" && (
                <span style={{ marginInlineStart: "auto", display: "flex", gap: 8 }}>
                  <button className="btn btn-primary btn-sm" disabled={busy} onClick={() => void act(() => api.approveContest(k.id), t("Approved: the prizes started."))}>{t("Approve")}</button>
                  <button className="btn btn-ghost btn-sm" disabled={busy} onClick={() => void act(() => api.rejectContest(k.id), t("Rejected: nobody wins this contest."))}>{t("Reject")}</button>
                </span>
              )}
            </div>
            {(k.vacantPlaces ?? []).length > 0 && (
              <div className="warn-note" style={{ marginBottom: 8 }}>
                {t("Vacant: {places} — a winner lost the prize to a revoked referral and nobody else got it.", { places: (k.vacantPlaces ?? []).map((p) => "#" + p).join(", ") })}
              </div>
            )}
            <EntriesTable entries={k.entries} currency={k.currency} onRevoke={(e) => void revoke(k, e)} />
          </div>
        ))}
      </div>
    </div>
  );
}
