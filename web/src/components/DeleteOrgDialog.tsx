import { useEffect, useState } from "react";
import { api } from "../api/client";
import type { OrgDeleteImpact } from "../api/types";
import { fmtNum, t } from "../lib/i18n";

type MoveChoice = "" | "__new__" | string; // "" = none, "__new__" = create new, else target org id

// DeleteOrgDialog is the "delete workspace" flow: it shows the blast radius (members + content),
// offers a one-click way to preserve content by moving it into another org (existing or newly
// created), and only enables the destructive cascade-delete after an explicit confirmation.
export function DeleteOrgDialog({
  org,
  otherOrgs,
  onClose,
  onDone,
}: {
  org: { id: string; name: string };
  otherOrgs: { id: string; name: string }[];
  onClose: () => void;
  onDone: (result: { newOrgId: string | null }) => void;
}) {
  const [impact, setImpact] = useState<OrgDeleteImpact | null>(null);
  const [err, setErr] = useState<string | null>(null);
  const [busy, setBusy] = useState<null | "move" | "delete">(null);
  const [choice, setChoice] = useState<MoveChoice>("");
  const [newName, setNewName] = useState("");
  const [understood, setUnderstood] = useState(false);

  async function loadImpact() {
    try {
      setImpact(await api.orgDeleteImpact(org.id));
    } catch (e) {
      setErr(e instanceof Error ? e.message : t("Couldn't load the impact."));
    }
  }
  useEffect(() => {
    void loadImpact();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [org.id]);

  const content = impact?.content;
  const totalContent = content ? content.shortURLs + content.campaigns + content.landingPages + content.routers : 0;
  const stranded = impact?.members.filter((m) => m.stranded) ?? [];
  const canMove = choice === "__new__" ? newName.trim().length > 0 : choice !== "";

  async function move() {
    setErr(null);
    setBusy("move");
    try {
      await api.moveOrgContent(org.id, choice === "__new__" ? { newOrgName: newName.trim() } : { targetOrgId: choice });
      setChoice("");
      setNewName("");
      await loadImpact(); // content counts now drop to zero
    } catch (e) {
      setErr(e instanceof Error ? e.message : t("Move failed."));
    } finally {
      setBusy(null);
    }
  }

  async function doDelete() {
    setErr(null);
    setBusy("delete");
    try {
      const res = await api.deleteOrganization(org.id);
      onDone({ newOrgId: res.newOrgId });
    } catch (e) {
      setErr(e instanceof Error ? e.message : t("Delete failed."));
      setBusy(null);
    }
  }

  return (
    <div className="modal-overlay" onClick={busy ? undefined : onClose}>
      <div className="modal" role="alertdialog" aria-modal="true" aria-label={t("Delete {name}", { name: org.name })} style={{ maxWidth: 560 }} onClick={(e) => e.stopPropagation()}>
        <div className="confirm-body">
          <h2>{t("Delete “{name}”", { name: org.name })}</h2>

          {impact === null ? (
            <div className="empty"><span className="spinner" /> {t("Checking what this affects…")}</div>
          ) : (
            <>
              <div className="confirm-text" style={{ marginBottom: 12 }}>
                {t("This permanently deletes the organization and everything in it. This can’t be undone.")}
              </div>

              {/* Blast radius */}
              <div className="card pad" style={{ marginBottom: 12, display: "grid", gap: 8 }}>
                <ImpactRow label={`🔗 ${t("Short links")}`} n={content!.shortURLs} />
                <ImpactRow label={`🗂 ${t("Campaigns")}`} n={content!.campaigns} />
                <ImpactRow label={`📄 ${t("Landing pages")}`} n={content!.landingPages} />
                <ImpactRow label={`🧭 ${t("Routers")}`} n={content!.routers} />
                <div style={{ borderTop: "1px solid var(--line)", margin: "4px 0" }} />
                <div>
                  <strong>👥 {t("{count} members will lose access:", { count: impact.members.length })}</strong>
                  <div className="muted" style={{ fontSize: 12.5, marginTop: 4 }}>
                    {impact.members.map((m) => (
                      <span key={m.customerId} style={{ display: "inline-block", marginInlineEnd: 10 }}>
                        {m.name || m.email}{m.stranded ? " ⚠️" : ""}
                      </span>
                    ))}
                  </div>
                  {stranded.length > 0 && (
                    <div className="muted" style={{ fontSize: 12.5, marginTop: 6 }}>
                      ⚠️ {t("{count} of them have no other organization and will each get a fresh empty one.", { count: stranded.length })}
                    </div>
                  )}
                </div>
              </div>

              {/* Escape hatch: move content instead of losing it */}
              {totalContent > 0 && (
                <div className="card pad" style={{ marginBottom: 12 }}>
                  <strong style={{ fontSize: 14 }}>{t("Keep the content instead?")}</strong>
                  <div className="muted" style={{ fontSize: 12.5, margin: "4px 0 8px" }}>
                    {t("Move its {count} items to another organization — its short links keep working.", { count: totalContent })}
                  </div>
                  <div style={{ display: "flex", gap: 8, flexWrap: "wrap", alignItems: "center" }}>
                    <select className="filter-select" value={choice} onChange={(e) => setChoice(e.target.value)} disabled={busy !== null}>
                      <option value="">{t("Move to…")}</option>
                      {otherOrgs.map((o) => <option key={o.id} value={o.id}>{o.name}</option>)}
                      <option value="__new__">➕ {t("Create new organization…")}</option>
                    </select>
                    {choice === "__new__" && (
                      <input className="fld-input" placeholder={t("New organization name")} value={newName} maxLength={255} onChange={(e) => setNewName(e.target.value)} disabled={busy !== null} style={{ flex: "1 1 160px" }} />
                    )}
                    <button className="btn btn-ghost btn-sm" disabled={!canMove || busy !== null} onClick={() => void move()}>
                      {busy === "move" ? <span className="spinner" /> : t("Move content")}
                    </button>
                  </div>
                </div>
              )}

              {err && <div className="err">{err}</div>}

              <label style={{ display: "flex", gap: 8, alignItems: "flex-start", fontSize: 13.5, marginTop: 4 }}>
                <input type="checkbox" checked={understood} onChange={(e) => setUnderstood(e.target.checked)} style={{ marginTop: 2 }} />
                <span>
                  {totalContent > 0
                    ? t("I understand this permanently deletes the organization with all the content listed above and removes {count} members.", { count: impact.members.length })
                    : t("I understand this permanently deletes the organization and removes {count} members.", { count: impact.members.length })}
                </span>
              </label>
            </>
          )}
        </div>

        <div className="confirm-actions">
          <button className="btn btn-ghost" onClick={onClose} disabled={busy !== null}>{t("Cancel")}</button>
          <button className="btn btn-danger" disabled={impact === null || !understood || busy !== null} onClick={() => void doDelete()}>
            {busy === "delete" ? <span className="spinner" /> : t("Delete everything")}
          </button>
        </div>
      </div>
    </div>
  );
}

function ImpactRow({ label, n }: { label: string; n: number }) {
  return (
    <div style={{ display: "flex", justifyContent: "space-between" }}>
      <span>{label}</span>
      <strong style={{ color: n > 0 ? "var(--ink)" : "var(--muted)" }}>{fmtNum(n)}</strong>
    </div>
  );
}
