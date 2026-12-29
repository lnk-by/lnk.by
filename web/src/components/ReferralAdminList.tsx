// Superadmin: every referral, with filters (status, reason incl. the review queue, email search,
// organization id), paging and the actions — approve a held referral waiting for review, revoke, end a
// hold now (test payment provider only) — plus running the referral job on demand and re-syncing every
// organization with the current formula.
import { useEffect, useMemo, useState } from "react";
import { api, ApiError } from "../api/client";
import type { Referral, ReferralStatus } from "../api/types";
import { useConfirm } from "./Confirm";
import { deltaList } from "../lib/bonus";
import { fmtDate, t } from "../lib/i18n";
import { REFERRAL_REASONS, REFERRAL_STATUSES, referralStatusName, referralStatusPill, referralStatusText, resyncConfirm, resyncResultText } from "../lib/referralText";

const PAGE = 50;
const OVER: ReferralStatus[] = ["ended", "not_eligible", "revoked", "expired", "canceled"];
const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

export default function ReferralAdminList() {
  const confirm = useConfirm();
  const [filters, setFilters] = useState({ status: "", reason: "", q: "", org: "" });
  const [applied, setApplied] = useState(filters);
  const [offset, setOffset] = useState(0);
  const [page, setPage] = useState<{ referrals: Referral[]; total: number } | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [busy, setBusy] = useState<string | null>(null);
  const [reload, setReload] = useState(0);

  useEffect(() => {
    const h = setTimeout(() => {
      setApplied(filters);
      setOffset(0);
    }, 350);
    return () => clearTimeout(h);
  }, [filters]);

  const badOrg = applied.org.trim() !== "" && !UUID.test(applied.org.trim());
  const query = useMemo(
    () => ({ status: applied.status, reason: applied.reason, q: applied.q.trim(), org: badOrg ? "" : applied.org.trim(), limit: PAGE, offset }),
    [applied, offset, badOrg],
  );

  useEffect(() => {
    let stale = false;
    api.adminReferrals(query).then(
      (p) => {
        if (stale) return;
        setPage({ referrals: p.referrals ?? [], total: p.total });
        setError(null);
      },
      (e) => {
        if (stale) return;
        setPage({ referrals: [], total: 0 });
        setError(e instanceof Error ? e.message : String(e));
      },
    );
    return () => {
      stale = true;
    };
  }, [query, reload]);

  async function act(r: Referral, kind: "approve" | "revoke" | "release") {
    if (kind === "revoke") {
      const ok = await confirm({
        title: t("Revoke this referral?"),
        body: t("Its bonus ends now, for good."),
        confirmLabel: t("Revoke"),
        cancelLabel: t("Cancel"),
        danger: true,
      });
      if (!ok) return;
    }
    setBusy(r.id);
    setError(null);
    setNotice(null);
    try {
      const fn = kind === "approve" ? api.approveReferral : kind === "revoke" ? api.revokeReferral : api.releaseReferralHold;
      const updated = await fn(r.id);
      setPage((p) => (p ? { ...p, referrals: p.referrals.map((x) => (x.id === r.id ? { ...x, ...updated } : x)) } : p));
    } catch (e) {
      if (kind === "release" && e instanceof ApiError && e.status === 404) setError(t("Ending a hold early works only with the test payment provider."));
      else setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(null);
    }
  }

  async function runJob() {
    setBusy("job");
    setError(null);
    setNotice(null);
    try {
      const r = await api.runReferralJob();
      setNotice(t("Referral job done: {count} referrals changed.", { count: r.changed }));
      setReload((n) => n + 1);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(null);
    }
  }

  async function resyncAll() {
    if (!(await confirm(resyncConfirm()))) return;
    setBusy("resync");
    setError(null);
    setNotice(null);
    try {
      setNotice(resyncResultText(await api.resyncReferrals()));
      setReload((n) => n + 1);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(null);
    }
  }

  const set = (k: keyof typeof filters, v: string) => setFilters((f) => ({ ...f, [k]: v }));
  const total = page?.total ?? 0;
  const cols = 8;

  return (
    <div className="card">
      <div className="list-toolbar" style={{ gap: 10, flexWrap: "wrap" }}>
        <div className="filters">
          <input className="search" type="search" dir="ltr" placeholder={t("Referrer or invitee email")} value={filters.q} onChange={(e) => set("q", e.target.value)} />
          <select className="filter-select" value={filters.status} onChange={(e) => set("status", e.target.value)} aria-label={t("Status")}>
            <option value="">{t("All statuses")}</option>
            {REFERRAL_STATUSES.map((s) => <option key={s} value={s}>{referralStatusName(s)}</option>)}
          </select>
          <select className="filter-select" value={filters.reason} onChange={(e) => set("reason", e.target.value)} aria-label={t("Reason")}>
            <option value="">{t("All reasons")}</option>
            {REFERRAL_REASONS.map((r) => <option key={r} value={r}>{r === "review" ? t("Waiting for review") : r}</option>)}
          </select>
          <input className="search" type="search" dir="ltr" style={{ maxWidth: 300 }} placeholder={t("Organization id")} value={filters.org} onChange={(e) => set("org", e.target.value)} />
        </div>
        <button className="btn btn-sm btn-ghost" disabled={busy === "job"} onClick={() => void runJob()} title={t("Ends due holds, fills free slots, resumes and expires — what the scheduled job does")}>
          {busy === "job" ? <span className="spinner" /> : "▶"} {t("Run referral job now")}
        </button>
        <button className="btn btn-sm btn-ghost" disabled={busy === "resync"} onClick={() => void resyncAll()} title={t("Applies the current bonus formula to every organization now, instead of at its next referral event")}>
          {busy === "resync" ? <span className="spinner" /> : "↻"} {t("Re-sync all organizations")}
        </button>
      </div>
      {badOrg && <div className="err" style={{ margin: "0 16px 12px" }}>{t("The organization filter needs an organization id.")}</div>}
      {error && <div className="err" style={{ margin: "0 16px 12px" }}>{error}</div>}
      {notice && <div className="ok-note" style={{ margin: "0 16px 12px" }}>{notice}</div>}
      <div className="table-wrap">
        <table className="links">
          <thead>
            <tr>
              <th>{t("Referrer")}</th>
              <th>{t("Invitee")}</th>
              <th>{t("Bonus organization")}</th>
              <th>{t("Status")}</th>
              <th>{t("Bonus")}</th>
              <th>{t("Created")}</th>
              <th>{t("Hold until / active since")}</th>
              <th />
            </tr>
          </thead>
          <tbody>
            {page === null && <tr><td colSpan={cols}><div className="empty"><span className="spinner" /> {t("Loading…")}</div></td></tr>}
            {page?.referrals.length === 0 && !error && <tr><td colSpan={cols}><div className="empty">{t("No referrals match.")}</div></td></tr>}
            {page?.referrals.map((r) => (
              <tr key={r.id}>
                <td dir="ltr">{r.referrerEmail || "—"}</td>
                <td dir="ltr">{r.invitee || "—"}</td>
                <td>{r.bonusOrgName || <span className="muted">—</span>}</td>
                <td>
                  <span className={"pill " + referralStatusPill(r.status)} style={{ textTransform: "none" }}>{referralStatusText(r)}</span>
                  {r.reason && <div className="muted" style={{ fontSize: 12 }} dir="ltr">{r.reason}</div>}
                </td>
                <td>{deltaList(r.bonus) || <span className="muted">—</span>}</td>
                <td style={{ whiteSpace: "nowrap" }}>{fmtDate(r.createdAt)}</td>
                <td style={{ whiteSpace: "nowrap" }}>
                  {r.activatedAt ? fmtDate(r.activatedAt) : r.holdUntil ? fmtDate(r.holdUntil) : "—"}
                </td>
                <td style={{ textAlign: "end" }}>
                  <div style={{ display: "flex", gap: 6, justifyContent: "flex-end", flexWrap: "wrap" }}>
                    {r.status === "on_hold" && r.reason === "review" && (
                      <button className="iconbtn" disabled={busy === r.id} onClick={() => void act(r, "approve")}>{t("Approve")}</button>
                    )}
                    {r.status === "on_hold" && (
                      <button className="iconbtn" disabled={busy === r.id} title={t("Development aid: works with the test payment provider only")} onClick={() => void act(r, "release")}>
                        {t("End hold now (test)")}
                      </button>
                    )}
                    {!OVER.includes(r.status) && (
                      <button className="iconbtn danger" disabled={busy === r.id} onClick={() => void act(r, "revoke")}>{t("Revoke")}</button>
                    )}
                  </div>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {total > 0 && (
        <div style={{ padding: 12, display: "flex", gap: 10, justifyContent: "center", alignItems: "center" }}>
          <button className="btn btn-sm btn-ghost" disabled={offset === 0} onClick={() => setOffset(Math.max(0, offset - PAGE))}>← {t("Previous")}</button>
          <span className="muted" style={{ fontSize: 13 }}>
            {t("{from}–{to} of {total}", { from: offset + 1, to: Math.min(offset + PAGE, total), total })}
          </span>
          <button className="btn btn-sm btn-ghost" disabled={offset + PAGE >= total} onClick={() => setOffset(offset + PAGE)}>{t("Next")} →</button>
        </div>
      )}
    </div>
  );
}
