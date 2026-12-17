import { useEffect, useState } from "react";
import { api } from "../api/client";
import type { OrgDeleteImpact } from "../api/types";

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
      setErr(e instanceof Error ? e.message : "Couldn't load the impact.");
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
      setErr(e instanceof Error ? e.message : "Move failed.");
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
      setErr(e instanceof Error ? e.message : "Delete failed.");
      setBusy(null);
    }
  }

  return (
    <div className="modal-overlay" onClick={busy ? undefined : onClose}>
      <div className="modal" role="alertdialog" aria-modal="true" aria-label={`Delete ${org.name}`} style={{ maxWidth: 560 }} onClick={(e) => e.stopPropagation()}>
        <div className="confirm-body">
          <h2>Delete “{org.name}”</h2>

          {impact === null ? (
            <div className="empty"><span className="spinner" /> Checking what this affects…</div>
          ) : (
            <>
              <div className="confirm-text" style={{ marginBottom: 12 }}>
                This permanently deletes the organization and everything in it. This can’t be undone.
              </div>

              {/* Blast radius */}
              <div className="card pad" style={{ marginBottom: 12, display: "grid", gap: 8 }}>
                <ImpactRow label="🔗 Short links" n={content!.shortURLs} />
                <ImpactRow label="🗂 Campaigns" n={content!.campaigns} />
                <ImpactRow label="📄 Landing pages" n={content!.landingPages} />
                <ImpactRow label="🧭 Routers" n={content!.routers} />
                <div style={{ borderTop: "1px solid var(--line)", margin: "4px 0" }} />
                <div>
                  <strong>👥 {impact.members.length} member{impact.members.length === 1 ? "" : "s"}</strong> will lose access:
                  <div className="muted" style={{ fontSize: 12.5, marginTop: 4 }}>
                    {impact.members.map((m) => (
                      <span key={m.customerId} style={{ display: "inline-block", marginRight: 10 }}>
                        {m.name || m.email}{m.stranded ? " ⚠️" : ""}
                      </span>
                    ))}
                  </div>
                  {stranded.length > 0 && (
                    <div className="muted" style={{ fontSize: 12.5, marginTop: 6 }}>
                      ⚠️ {stranded.length} of them have no other organization and will each get a fresh empty one.
                    </div>
                  )}
                </div>
              </div>

              {/* Escape hatch: move content instead of losing it */}
              {totalContent > 0 && (
                <div className="card pad" style={{ marginBottom: 12 }}>
                  <strong style={{ fontSize: 14 }}>Keep the content instead?</strong>
                  <div className="muted" style={{ fontSize: 12.5, margin: "4px 0 8px" }}>
                    Move its {totalContent} item{totalContent === 1 ? "" : "s"} to another organization — its short links keep working.
                  </div>
                  <div style={{ display: "flex", gap: 8, flexWrap: "wrap", alignItems: "center" }}>
                    <select className="filter-select" value={choice} onChange={(e) => setChoice(e.target.value)} disabled={busy !== null}>
                      <option value="">Move to…</option>
                      {otherOrgs.map((o) => <option key={o.id} value={o.id}>{o.name}</option>)}
                      <option value="__new__">➕ Create new organization…</option>
                    </select>
                    {choice === "__new__" && (
                      <input className="fld-input" placeholder="New organization name" value={newName} maxLength={255} onChange={(e) => setNewName(e.target.value)} disabled={busy !== null} style={{ flex: "1 1 160px" }} />
                    )}
                    <button className="btn btn-ghost btn-sm" disabled={!canMove || busy !== null} onClick={() => void move()}>
                      {busy === "move" ? <span className="spinner" /> : "Move content"}
                    </button>
                  </div>
                </div>
              )}

              {err && <div className="err">{err}</div>}

              <label style={{ display: "flex", gap: 8, alignItems: "flex-start", fontSize: 13.5, marginTop: 4 }}>
                <input type="checkbox" checked={understood} onChange={(e) => setUnderstood(e.target.checked)} style={{ marginTop: 2 }} />
                <span>
                  I understand this permanently deletes{" "}
                  {totalContent > 0 ? <strong>{content!.shortURLs} links, {content!.campaigns} campaigns, {content!.landingPages} pages, {content!.routers} routers</strong> : "the organization"}
                  {" "}and removes {impact.members.length} member{impact.members.length === 1 ? "" : "s"}.
                </span>
              </label>
            </>
          )}
        </div>

        <div className="confirm-actions">
          <button className="btn btn-ghost" onClick={onClose} disabled={busy !== null}>Cancel</button>
          <button className="btn btn-danger" disabled={impact === null || !understood || busy !== null} onClick={() => void doDelete()}>
            {busy === "delete" ? <span className="spinner" /> : "Delete everything"}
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
      <strong style={{ color: n > 0 ? "var(--ink)" : "var(--muted)" }}>{n}</strong>
    </div>
  );
}
