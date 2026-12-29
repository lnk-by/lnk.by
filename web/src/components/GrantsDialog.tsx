// Superadmin: an organization's additive grants (docs/REFERRALS.md, "The additive grant layer") —
// referral bonuses, milestones and superadmin comps — with adding and ending a comp. A comp adds capacity
// on top of the plan and survives plan changes.
import { useCallback, useEffect, useState, type FormEvent } from "react";
import { api } from "../api/client";
import type { Grant } from "../api/types";
import { useEscape } from "../lib/useEscape";
import { useOverlayClose } from "../lib/useOverlayClose";
import { featureName, GRANT_FEATURES } from "../lib/bonus";
import { fmtDate, fmtNum, t } from "../lib/i18n";
import { useConfirm } from "./Confirm";

function sourceLabel(k: Grant["sourceKind"]): string {
  switch (k) {
    case "referral": return t("Referral");
    case "referral_milestone": return t("Milestone");
    case "referral_step": return t("Per friends");
    case "referral_boost": return t("Step bonus");
    case "superadmin": return t("Superadmin comp");
    default: return k;
  }
}
function grantStatusLabel(s: Grant["status"]): string {
  switch (s) {
    case "active": return t("Active");
    case "suspended": return t("Paused");
    case "ended": return t("Ended");
    case "revoked": return t("Removed");
    default: return s;
  }
}

export function GrantsDialog({ orgId, orgName, onClose }: { orgId: string; orgName: string; onClose: () => void }) {
  useEscape(onClose);
  const overlay = useOverlayClose(onClose);
  const confirm = useConfirm();
  const [grants, setGrants] = useState<Grant[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [feature, setFeature] = useState(GRANT_FEATURES[0].column);
  const [delta, setDelta] = useState("");
  const [until, setUntil] = useState("");
  const [note, setNote] = useState("");
  const [busy, setBusy] = useState(false);
  const isBool = GRANT_FEATURES.find((f) => f.column === feature)?.bool ?? false;

  const load = useCallback(() => {
    api.orgGrants(orgId).then((g) => setGrants(g ?? []), (e) => {
      setGrants([]);
      setError(e instanceof Error ? e.message : String(e));
    });
  }, [orgId]);
  useEffect(load, [load]);

  async function add(e: FormEvent) {
    e.preventDefault();
    const n = Number(delta);
    if (!isBool && !(Number.isInteger(n) && n > 0)) {
      setError(t("The amount must be a whole number above 0."));
      return;
    }
    setBusy(true);
    setError(null);
    try {
      await api.addOrgGrant(orgId, {
        feature,
        ...(isBool ? { flag: true } : { delta: n }),
        ...(until && { validUntil: new Date(`${until}T23:59:59`).toISOString() }),
        ...(note.trim() && { note: note.trim() }),
      });
      setDelta("");
      setUntil("");
      setNote("");
      load();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  async function end(g: Grant) {
    const ok = await confirm({
      title: t("End this grant now?"),
      body: t("The organization loses what it adds at once."),
      confirmLabel: t("End grant"),
      cancelLabel: t("Cancel"),
      danger: true,
    });
    if (!ok) return;
    setError(null);
    try {
      await api.endOrgGrant(orgId, g.id);
      load();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  }

  return (
    <div className="modal-overlay" {...overlay}>
      <div className="modal" style={{ width: 820 }} onClick={(e) => e.stopPropagation()}>
        <div className="modal-head">
          <div>
            <h2>{t("Grants · {name}", { name: orgName })}</h2>
            <div className="sub">{t("Capacity added on top of the plan: Referral bonus, milestones and superadmin comps. Grants survive plan changes.")}</div>
          </div>
          <button className="iconbtn" onClick={onClose} aria-label={t("Close")}>✕</button>
        </div>
        <div className="modal-body" style={{ display: "grid", gap: 14 }}>
          {error && <div className="err" style={{ margin: 0 }}>{error}</div>}
          <div className="table-wrap">
            <table className="links">
              <thead>
                <tr>
                  <th>{t("Source")}</th>
                  <th>{t("Feature")}</th>
                  <th>{t("Adds")}</th>
                  <th>{t("Status")}</th>
                  <th>{t("Valid until")}</th>
                  <th>{t("Note")}</th>
                  <th />
                </tr>
              </thead>
              <tbody>
                {grants === null && <tr><td colSpan={7}><div className="empty"><span className="spinner" /> {t("Loading…")}</div></td></tr>}
                {grants?.length === 0 && <tr><td colSpan={7}><div className="empty">{t("No grants.")}</div></td></tr>}
                {grants?.map((g) => (
                  <tr key={g.id} style={g.status === "active" ? undefined : { opacity: 0.6 }}>
                    <td>{sourceLabel(g.sourceKind)}</td>
                    <td>{featureName(g.field || g.feature)}</td>
                    <td style={{ whiteSpace: "nowrap" }}>{g.delta !== null ? `+${fmtNum(g.delta)}` : g.flag ? t("on") : "—"}</td>
                    <td>{grantStatusLabel(g.status)}</td>
                    <td style={{ whiteSpace: "nowrap" }}>{g.validUntil ? fmtDate(g.validUntil) : "—"}</td>
                    <td className="muted" style={{ fontSize: 12.5 }}>{g.note || ""}</td>
                    <td style={{ textAlign: "end" }}>
                      {g.sourceKind === "superadmin" && g.status === "active" && (
                        <button className="iconbtn danger" onClick={() => void end(g)}>{t("End")}</button>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>

          <form onSubmit={add} style={{ display: "flex", gap: 8, flexWrap: "wrap", alignItems: "flex-end" }}>
            <label style={{ display: "grid", gap: 4, fontSize: 13 }}>
              {t("Feature")}
              <select className="fld-input" value={feature} onChange={(e) => setFeature(e.target.value)}>
                {GRANT_FEATURES.map((f) => <option key={f.column} value={f.column}>{featureName(f.column)}</option>)}
              </select>
            </label>
            {!isBool && (
              <label style={{ display: "grid", gap: 4, fontSize: 13 }}>
                {t("Amount")}
                <input className="fld-input" style={{ width: 100 }} type="number" min={1} step={1} dir="ltr" value={delta} onChange={(e) => setDelta(e.target.value)} required />
              </label>
            )}
            <label style={{ display: "grid", gap: 4, fontSize: 13 }}>
              {t("Valid until (optional)")}
              <input className="fld-input" type="date" value={until} onChange={(e) => setUntil(e.target.value)} />
            </label>
            <label style={{ display: "grid", gap: 4, fontSize: 13, flex: "1 1 160px" }}>
              {t("Note (internal)")}
              <input className="fld-input" value={note} onChange={(e) => setNote(e.target.value)} />
            </label>
            <button className="btn btn-primary btn-sm" disabled={busy}>{busy ? <span className="spinner" /> : t("Add comp")}</button>
          </form>
        </div>
      </div>
    </div>
  );
}
