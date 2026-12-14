import { useEffect, useState } from "react";
import { api } from "../api/client";
import type { ShortURL } from "../api/types";

interface Row {
  label: string;
  targetKey: string;
}

// RouterEditor manages the links (router branches) a link-hub page renders as buttons. For P2 the
// router is created/attached behind the scenes (mode "pick"); the user just edits a list of links.
export function RouterEditor({
  pageId,
  pageName,
  routerId,
  onClose,
  onSaved,
}: {
  pageId: string;
  pageName: string;
  routerId: string | null;
  onClose: () => void;
  onSaved: (routerId: string) => void;
}) {
  const [rows, setRows] = useState<Row[]>([]);
  const [links, setLinks] = useState<ShortURL[]>([]);
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let alive = true;
    (async () => {
      try {
        const [ls, router] = await Promise.all([
          api.listShortURLs(),
          routerId ? api.getRouter(routerId) : Promise.resolve(null),
        ]);
        if (!alive) return;
        setLinks(ls);
        if (router) setRows(router.branches.map((b) => ({ label: b.label ?? "", targetKey: b.targetKey ?? "" })));
      } catch (e) {
        if (alive) setError(e instanceof Error ? e.message : "Couldn't load your links.");
      } finally {
        if (alive) setLoading(false);
      }
    })();
    return () => {
      alive = false;
    };
  }, [routerId]);

  const setRow = (i: number, patch: Partial<Row>) =>
    setRows((rs) => rs.map((r, j) => (j === i ? { ...r, ...patch } : r)));
  const addRow = () => setRows((rs) => [...rs, { label: "", targetKey: "" }]);
  const removeRow = (i: number) => setRows((rs) => rs.filter((_, j) => j !== i));
  const move = (i: number, d: number) =>
    setRows((rs) => {
      const j = i + d;
      if (j < 0 || j >= rs.length) return rs;
      const copy = [...rs];
      [copy[i], copy[j]] = [copy[j], copy[i]];
      return copy;
    });

  async function save() {
    const clean = rows.filter((r) => r.targetKey);
    if (clean.some((r) => !r.label.trim())) {
      setError("Give every link a label.");
      return;
    }
    setSaving(true);
    setError(null);
    try {
      const body = {
        name: pageName ? `${pageName} links` : "Page links",
        mode: "pick",
        branches: clean.map((r) => ({ label: r.label.trim(), targetKey: r.targetKey })),
      };
      let rid = routerId;
      if (rid) {
        await api.updateRouter(rid, body);
      } else {
        const created = await api.createRouter(body);
        rid = created.id;
        await api.attachPageRouter(pageId, rid);
      }
      onSaved(rid);
      onClose();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Couldn't save your links.");
      setSaving(false);
    }
  }

  return (
    <div className="modal-overlay" onClick={onClose}>
      <div className="modal links-modal" onClick={(e) => e.stopPropagation()}>
        <div className="modal-head">
          <div>
            <h2>Links</h2>
            <div className="sub">Each button on the page points at one of your short links.</div>
          </div>
          <button className="iconbtn" onClick={onClose} aria-label="Close">✕</button>
        </div>

        <div className="links-body">
          {error && <div className="err">{error}</div>}
          {loading ? (
            <div className="empty"><span className="spinner" /> Loading…</div>
          ) : (
            <>
              {rows.length === 0 && <div className="empty">No links yet — add your first below.</div>}
              {rows.map((row, i) => (
                <div className="link-row" key={i}>
                  <div className="link-reorder">
                    <button className="iconbtn icon" onClick={() => move(i, -1)} disabled={i === 0} aria-label="Move up">▲</button>
                    <button className="iconbtn icon" onClick={() => move(i, 1)} disabled={i === rows.length - 1} aria-label="Move down">▼</button>
                  </div>
                  <input
                    className="fld-input"
                    placeholder="Button label"
                    value={row.label}
                    onChange={(e) => setRow(i, { label: e.target.value })}
                  />
                  <select className="fld-input" value={row.targetKey} onChange={(e) => setRow(i, { targetKey: e.target.value })}>
                    <option value="">Choose a short link…</option>
                    {links.map((l) => (
                      <option key={l.key} value={l.key}>{l.key} → {l.target}</option>
                    ))}
                  </select>
                  <button className="iconbtn icon danger" onClick={() => removeRow(i)} aria-label="Remove">✕</button>
                </div>
              ))}
              <button className="btn btn-ghost btn-sm" onClick={addRow}>+ Add link</button>
              {links.length === 0 && <div className="qr-tip">You have no short links yet — create one on the Links page first.</div>}
            </>
          )}
        </div>

        <div className="links-foot">
          <button className="btn btn-ghost" onClick={onClose}>Cancel</button>
          <button className="btn btn-primary" onClick={() => void save()} disabled={saving || loading}>
            {saving ? <span className="spinner" /> : "Save links"}
          </button>
        </div>
      </div>
    </div>
  );
}
