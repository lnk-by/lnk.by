import { useState } from "react";
import { useEscape } from "../lib/useEscape";
import type { Channel } from "../api/types";

// The contact-channel types a visit card supports. Each maps to a URI scheme in visit-card.gohtml,
// so what you enter here is the id (number / username / email), except slack/teams/website which take
// a full link. The same phone number can be reused for Call and WhatsApp — just add two rows.
export const CHANNEL_TYPES: { value: string; label: string; icon: string; placeholder: string; hint?: string }[] = [
  { value: "phone", label: "Call", icon: "☎", placeholder: "+1 555 123 4567" },
  { value: "whatsapp", label: "WhatsApp", icon: "💬", placeholder: "15551234567", hint: "digits only, incl. country code" },
  { value: "sms", label: "SMS", icon: "✉", placeholder: "+1 555 123 4567" },
  { value: "email", label: "Email", icon: "✉", placeholder: "you@example.com" },
  { value: "telegram", label: "Telegram", icon: "✈", placeholder: "username", hint: "without the @" },
  { value: "linkedin", label: "LinkedIn", icon: "in", placeholder: "username", hint: "the part after /in/" },
  // Slack is intentionally omitted until it works cleanly (needs a workspace team-ID setting) — see
  // backlog. visit-card.gohtml still renders a "slack" channel if one exists, so nothing breaks.
  { value: "teams", label: "Teams", icon: "T", placeholder: "you@example.com", hint: "your email — opens a Teams chat" },
  { value: "website", label: "Website / link", icon: "🔗", placeholder: "https://…" },
];

const typeInfo = (t: string) => CHANNEL_TYPES.find((c) => c.value === t) ?? CHANNEL_TYPES[0];

export function ChannelsEditor({ initial, onApply, onClose }: { initial: Channel[]; onApply: (ch: Channel[]) => void; onClose: () => void }) {
  useEscape(onClose);
  const [rows, setRows] = useState<Channel[]>(initial.length ? initial : [{ type: "phone", value: "", enabled: true }]);

  const setRow = (i: number, patch: Partial<Channel>) => setRows((rs) => rs.map((r, j) => (j === i ? { ...r, ...patch } : r)));
  const add = () => setRows((rs) => [...rs, { type: "phone", value: "", enabled: true }]);
  const remove = (i: number) => setRows((rs) => rs.filter((_, j) => j !== i));
  const move = (i: number, d: number) =>
    setRows((rs) => {
      const j = i + d;
      if (j < 0 || j >= rs.length) return rs;
      const copy = [...rs];
      [copy[i], copy[j]] = [copy[j], copy[i]];
      return copy;
    });

  const done = () => {
    onApply(rows.filter((r) => r.value.trim()).map((r) => ({ ...r, value: r.value.trim() })));
    onClose();
  };

  return (
    <div className="modal-overlay" onClick={onClose}>
      <div className="modal links-modal" onClick={(e) => e.stopPropagation()}>
        <div className="modal-head">
          <div>
            <h2>Contact channels</h2>
            <div className="sub">Each becomes a tappable button. Untick to hide one without losing it; the same number works for Call and WhatsApp.</div>
          </div>
          <button className="iconbtn" onClick={onClose} aria-label="Close">✕</button>
        </div>

        <div className="links-body">
          {rows.length === 0 && <div className="empty">No channels yet — add your first below.</div>}
          {rows.map((row, i) => {
            const info = typeInfo(row.type);
            return (
              <div className="branch" key={i}>
                <div className="link-row">
                  <div className="link-reorder">
                    <button className="iconbtn icon" onClick={() => move(i, -1)} disabled={i === 0} aria-label="Move up">▲</button>
                    <button className="iconbtn icon" onClick={() => move(i, 1)} disabled={i === rows.length - 1} aria-label="Move down">▼</button>
                  </div>
                  <input
                    type="checkbox"
                    className="ch-on"
                    checked={row.enabled}
                    title={row.enabled ? "Shown — untick to hide" : "Hidden"}
                    onChange={(e) => setRow(i, { enabled: e.target.checked })}
                  />
                  <select className="fld-input ch-type" value={row.type} onChange={(e) => setRow(i, { type: e.target.value })}>
                    {CHANNEL_TYPES.map((c) => (
                      <option key={c.value} value={c.value}>{c.icon} {c.label}</option>
                    ))}
                  </select>
                  <input
                    className="fld-input"
                    placeholder={info.placeholder}
                    value={row.value}
                    onChange={(e) => setRow(i, { value: e.target.value })}
                  />
                  <button className="iconbtn icon danger" onClick={() => remove(i)} aria-label="Remove">✕</button>
                </div>
                {info.hint && <div className="ch-hint">{info.hint}</div>}
              </div>
            );
          })}
          <button className="btn btn-ghost btn-sm" onClick={add}>+ Add channel</button>
        </div>

        <div className="links-foot">
          <button className="btn btn-ghost" onClick={onClose}>Cancel</button>
          <button className="btn btn-primary" onClick={done}>Apply</button>
        </div>
      </div>
    </div>
  );
}
