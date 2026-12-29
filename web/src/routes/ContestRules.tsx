// The public referral contest rules page (/referrals/contest-rules; docs/REFERRAL_CONTESTS.md, "Rules /
// terms page"): the rules generated from the config, the running period's top 10 and the latest winners —
// names only with consent, counts only.
import { useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { api } from "../api/client";
import type { ContestLeaderboard, ContestPeriod, ContestRules as Rules } from "../api/types";
import { ContestIcon } from "../components/BonusIcon";
import { flagEmoji } from "../lib/countries";
import { periodLabel, publicEntryName, rulesSentences } from "../lib/contestText";
import { fmtNum, t } from "../lib/i18n";

export default function ContestRules() {
  const [rules, setRules] = useState<Rules | null>(null);
  const [period, setPeriod] = useState<ContestPeriod>("month");
  const [board, setBoard] = useState<ContestLeaderboard | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    api.contestRules().then((r) => {
      setRules(r);
      if (r.periods.length > 0 && !r.periods.some((p) => p.period === "month")) setPeriod(r.periods[0].period);
    }, (e) => setError(e instanceof Error ? e.message : String(e)));
  }, []);
  useEffect(() => {
    if (!rules?.enabled) return;
    setBoard(null);
    api.contestLeaderboard(period).then(setBoard, () => setBoard(null));
  }, [rules, period]);

  return (
    <>
      <div className="page-head">
        <div>
          <h1><ContestIcon /> {t("Referral contests")}</h1>
          <div className="sub">{t("The organizations that bring the most paying friends in a month or a year win more Referral bonus.")}</div>
          <div className="sub"><Link to="/referrals">{t("Your Referral bonus page")}</Link></div>
        </div>
      </div>
      {error && <div className="err">{error}</div>}
      {!rules && !error && <div className="card"><div className="empty"><span className="spinner" /> {t("Loading…")}</div></div>}
      {rules && !rules.enabled && <div className="card"><div className="empty">{t("There are no referral contests right now.")}</div></div>}
      {rules?.enabled && (
        <>
          <div className="card pad" style={{ marginBottom: 16 }}>
            <div className="chart-head"><h2>{t("Rules")}</h2></div>
            <div style={{ display: "grid", gap: 6, fontSize: 14 }}>
              {rulesSentences(rules).map((s, i) => <p key={i} style={{ margin: 0 }}>{s}</p>)}
            </div>
          </div>
          {rules.periods.length > 1 && (
            <div className="tabs" role="tablist">
              {rules.periods.map((p) => (
                <button key={p.period} role="tab" aria-selected={period === p.period} onClick={() => setPeriod(p.period)}>
                  {p.period === "year" ? t("This year") : t("This month")}
                </button>
              ))}
            </div>
          )}
          <div className="card pad" style={{ marginBottom: 16 }}>
            <div className="chart-head">
              <h2>{board ? t("Top 10 — {period}", { period: periodLabel(board.period, board.startsAt) }) : t("Top 10")}</h2>
            </div>
            {!board && <div className="empty"><span className="spinner" /></div>}
            {board && board.top.length === 0 && <div className="empty">{t("No confirmed paying friends yet in this period.")}</div>}
            {board && board.top.length > 0 && (
              <table className="links">
                <thead>
                  <tr>
                    <th>#</th>
                    <th>{t("Organization")}</th>
                    <th>{t("Paying friends")}</th>
                  </tr>
                </thead>
                <tbody>
                  {board.top.map((e, i) => (
                    <tr key={i}>
                      <td>{e.rank}</td>
                      <td>{e.country && <span aria-hidden="true">{flagEmoji(e.country)} </span>}{publicEntryName(e)}</td>
                      <td>{fmtNum(e.qualified)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </div>
          {board && board.pastWinners.length > 0 && (
            <div className="card pad">
              <div className="chart-head"><h2>{t("Past winners")}</h2></div>
              <table className="links">
                <tbody>
                  {board.pastWinners.map((w, i) => (
                    <tr key={i}>
                      <td style={{ whiteSpace: "nowrap" }}>{periodLabel(w.period, w.startsAt)}</td>
                      <td>#{w.rank}</td>
                      <td>{w.country && <span aria-hidden="true">{flagEmoji(w.country)} </span>}{publicEntryName(w)}</td>
                      <td>{t("{count} paying friends", { count: w.qualified })}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </>
      )}
    </>
  );
}
