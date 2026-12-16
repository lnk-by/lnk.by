import { useState } from "react";
import { useEscape } from "../lib/useEscape";
import { useOverlayClose } from "../lib/useOverlayClose";
import type { Channel } from "../api/types";

// The contact-channel types a visit card supports. Each maps to a URI scheme in visit-card.gohtml, so
// what you enter is the id (number / username / email), except teams/website which take a full link.
// "phone" is a group: enter the number once and tick the phone-based actions (PHONE_ACTIONS) below.
export const CHANNEL_TYPES: { value: string; label: string; icon: string; placeholder: string; hint?: string }[] = [
  { value: "phone", label: "Phone", icon: "📞", placeholder: "+1 555 123 4567" },
  { value: "email", label: "Email", icon: "📧", placeholder: "you@example.com" },
  { value: "telegram", label: "Telegram", icon: "✈", placeholder: "username", hint: "without the @" },
  { value: "linkedin", label: "LinkedIn", icon: "in", placeholder: "username", hint: "the part after /in/" },
  // Slack is intentionally omitted until it works cleanly (needs a workspace team-ID setting) — see
  // backlog. visit-card.gohtml still renders a "slack" channel if one exists, so nothing breaks.
  { value: "teams", label: "Teams", icon: "T", placeholder: "you@example.com", hint: "your email — opens a Teams chat" },
  { value: "website", label: "Website / link", icon: "🔗", placeholder: "https://…" },
];

// The actions one phone number can drive. tel:/sms: are universal; wa.me/signal.me are https links
// that open the app if installed (else a web fallback); viber needs the app; FaceTime is Apple-only
// (hidden on other devices by a small script in the template).
export const PHONE_ACTIONS: { value: string; label: string; icon: string; note?: string }[] = [
  { value: "call", label: "Call", icon: "📞" },
  { value: "sms", label: "SMS", icon: "💬" },
  { value: "whatsapp", label: "WhatsApp", icon: "🟢" },
  { value: "signal", label: "Signal", icon: "🔵" },
  { value: "viber", label: "Viber", icon: "🟣" },
  { value: "facetime", label: "FaceTime", icon: "🎥", note: "Apple only" },
];
const DEFAULT_PHONE_ACTIONS = ["call", "sms", "whatsapp"];

// Optional qualifier shown next to a channel (e.g. "Mobile", "Work"). A free-type combobox: these are
// suggestions, not a closed list. For a website channel the same field is the link's visible text.
const LABEL_SUGGESTIONS = ["Mobile", "Home", "Office", "Work", "Private"];

const typeInfo = (t: string) => CHANNEL_TYPES.find((c) => c.value === t) ?? CHANNEL_TYPES[0];

export function ChannelsEditor({ initial, onApply, onClose }: { initial: Channel[]; onApply: (ch: Channel[]) => void; onClose: () => void }) {
  useEscape(onClose);
  const overlay = useOverlayClose(onClose);
  const [rows, setRows] = useState<Channel[]>(initial.length ? initial : [{ type: "phone", value: "", enabled: true, actions: DEFAULT_PHONE_ACTIONS }]);

  const setRow = (i: number, patch: Partial<Channel>) => setRows((rs) => rs.map((r, j) => (j === i ? { ...r, ...patch } : r)));
  const add = () => setRows((rs) => [...rs, { type: "phone", value: "", enabled: true, actions: DEFAULT_PHONE_ACTIONS }]);
  const toggleAction = (i: number, action: string) =>
    setRows((rs) => rs.map((r, j) => {
      if (j !== i) return r;
      const cur = r.actions ?? [];
      return { ...r, actions: cur.includes(action) ? cur.filter((a) => a !== action) : [...cur, action] };
    }));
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
    <div className="modal-overlay" {...overlay}>
      <div className="modal links-modal" onClick={(e) => e.stopPropagation()}>
        <div className="modal-head">
          <div>
            <h2>Contact channels</h2>
            <div className="sub">Each becomes a tappable button. Untick to hide one without losing it; the same number works for Call and WhatsApp.</div>
          </div>
          <button className="iconbtn" onClick={onClose} aria-label="Close">✕</button>
        </div>

        <datalist id="ch-label-suggestions">
          {LABEL_SUGGESTIONS.map((s) => (
            <option key={s} value={s} />
          ))}
        </datalist>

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
                  <select
                    className="fld-input ch-type"
                    value={row.type}
                    onChange={(e) => {
                      const type = e.target.value;
                      setRow(i, type === "phone" && !row.actions?.length ? { type, actions: DEFAULT_PHONE_ACTIONS } : { type });
                    }}
                  >
                    {CHANNEL_TYPES.map((c) => (
                      <option key={c.value} value={c.value}>{c.icon} {c.label}</option>
                    ))}
                  </select>
                  <input
                    className="fld-input ch-label"
                    list="ch-label-suggestions"
                    placeholder={row.type === "website" ? "Link text" : "Label"}
                    title={row.type === "website" ? "Link text" : "Optional label, e.g. Mobile / Work"}
                    value={row.label ?? ""}
                    onChange={(e) => setRow(i, { label: e.target.value })}
                  />
                  <input
                    className="fld-input"
                    placeholder={info.placeholder}
                    value={row.value}
                    onChange={(e) => setRow(i, { value: e.target.value })}
                  />
                  <button className="iconbtn icon danger" onClick={() => remove(i)} aria-label="Remove">✕</button>
                </div>
                {row.type === "phone" ? (
                  <div className="ch-acts">
                    {PHONE_ACTIONS.map((a) => (
                      <button
                        type="button"
                        key={a.value}
                        className={"ch-act-chip" + ((row.actions ?? []).includes(a.value) ? " on" : "")}
                        title={a.note ? `${a.label} — ${a.note}` : a.label}
                        onClick={() => toggleAction(i, a.value)}
                      >
                        {a.icon} {a.label}
                      </button>
                    ))}
                  </div>
                ) : info.hint ? (
                  <div className="ch-hint">{info.hint}</div>
                ) : null}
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
