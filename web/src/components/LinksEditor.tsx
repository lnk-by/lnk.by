import { useState } from "react";
import { useEscape } from "../lib/useEscape";
import { useOverlayClose } from "../lib/useOverlayClose";

export interface LinkRow {
  text: string;
  url: string;
}

const MAX = 5;

// LinksEditor edits a link-in-bio page's buttons as rows — each a Text (🔤) and a URL (🔗) field
// together — so the destination can't be confused with the label. Writes back to the page config.
export function LinksEditor({
  initial,
  onApply,
  onClose,
}: {
  initial: LinkRow[];
  onApply: (rows: LinkRow[]) => void;
  onClose: () => void;
}) {
  useEscape(onClose);
  const overlay = useOverlayClose(onClose);
  const [rows, setRows] = useState<LinkRow[]>(initial.length ? initial : [{ text: "", url: "" }]);

  const setRow = (i: number, patch: Partial<LinkRow>) => setRows((rs) => rs.map((r, j) => (j === i ? { ...r, ...patch } : r)));
  const addRow = () => setRows((rs) => (rs.length < MAX ? [...rs, { text: "", url: "" }] : rs));
  const removeRow = (i: number) => setRows((rs) => rs.filter((_, j) => j !== i));
  const move = (i: number, d: number) =>
    setRows((rs) => {
      const j = i + d;
      if (j < 0 || j >= rs.length) return rs;
      const copy = [...rs];
      [copy[i], copy[j]] = [copy[j], copy[i]];
      return copy;
    });

  function done() {
    onApply(rows.filter((r) => r.url.trim() || r.text.trim()));
    onClose();
  }

  return (
    <div className="modal-overlay" {...overlay}>
      <div className="modal links-modal" onClick={(e) => e.stopPropagation()}>
        <div className="modal-head">
          <div>
            <h2>Links</h2>
            <div className="sub">Each button has a text (what visitors see) and a URL (where it goes).</div>
          </div>
          <button className="iconbtn" onClick={onClose} aria-label="Close">✕</button>
        </div>

        <div className="links-body">
          {rows.map((row, i) => (
            <div className="link-card" key={i}>
              <div className="link-card-head">
                <span className="link-num">Link {i + 1}</span>
                <div className="link-reorder">
                  <button className="iconbtn icon" onClick={() => move(i, -1)} disabled={i === 0} aria-label="Move up">▲</button>
                  <button className="iconbtn icon" onClick={() => move(i, 1)} disabled={i === rows.length - 1} aria-label="Move down">▼</button>
                </div>
                <button className="iconbtn icon danger" onClick={() => removeRow(i)} aria-label="Remove link">✕</button>
              </div>
              <div className="link-field">
                <span className="link-field-ico" title="Button text" aria-hidden="true">🔤</span>
                <input
                  className="link-field-input"
                  placeholder="Button text (e.g. My website)"
                  value={row.text}
                  onChange={(e) => setRow(i, { text: e.target.value })}
                />
              </div>
              <div className="link-field">
                <span className="link-field-ico" title="Destination URL" aria-hidden="true">🔗</span>
                <input
                  className="link-field-input"
                  type="url"
                  placeholder="https://example.com"
                  value={row.url}
                  onChange={(e) => setRow(i, { url: e.target.value })}
                />
              </div>
            </div>
          ))}
          {rows.length < MAX && <button className="btn btn-ghost btn-sm" onClick={addRow}>+ Add link</button>}
        </div>

        <div className="links-foot">
          <button className="btn btn-ghost" onClick={onClose}>Cancel</button>
          <button className="btn btn-primary" onClick={done}>Done</button>
        </div>
      </div>
    </div>
  );
}
