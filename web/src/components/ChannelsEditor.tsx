import type { Channel } from "../api/types";
import { t } from "../lib/i18n";
import type { ListOp } from "../lib/pageLists";
import type { PreviewTarget } from "../lib/previewEditor";
import { ItemCard, ItemOps } from "./ListEditor";

// The contact-channel types a visit card supports. Each maps to a URI scheme in visit-card.gohtml, so
// what you enter is the id (number / username / email), except teams/website which take a full link.
// "phone" is a group: enter the number once and tick the phone-based actions (PHONE_ACTIONS) below.
// Functions, not constants: the labels are translated, and the UI language can change at runtime.
// prefix: the fixed start of the address the card builds from what's typed (shown before the box).
export const channelTypes = (): { value: string; label: string; icon: string; placeholder: string; hint?: string; prefix?: string }[] => [
  { value: "phone", label: t("Phone"), icon: "📞", placeholder: "+1 555 123 4567" },
  { value: "email", label: t("Email"), icon: "📧", placeholder: "you@example.com" },
  { value: "telegram", label: "Telegram", icon: "✈", placeholder: t("username"), hint: t("without the @"), prefix: "https://t.me/" },
  { value: "linkedin", label: "LinkedIn", icon: "in", placeholder: t("username"), hint: t("the part after /in/"), prefix: "https://www.linkedin.com/in/" },
  // Slack is intentionally omitted until it works cleanly (needs a workspace team-ID setting) — see
  // backlog. visit-card.gohtml still renders a "slack" channel if one exists, so nothing breaks.
  { value: "teams", label: "Teams", icon: "T", placeholder: "you@example.com", hint: t("your email — opens a Teams chat") },
  { value: "website", label: t("Website / link"), icon: "🔗", placeholder: "https://…" },
];

// channelValue keeps only the part the card needs when a whole address is pasted: the username
// after a known prefix (https://www.linkedin.com/in/…, https://t.me/…), and drops a Telegram "@".
export function channelValue(type: string, v: string): string {
  const prefix = channelTypes().find((c) => c.value === type)?.prefix;
  let out = v;
  if (prefix) {
    const bare = prefix.replace(/^https?:\/\/(www\.)?/i, "").toLowerCase();
    const low = out.trim().replace(/^https?:\/\//i, "").replace(/^www\./i, "");
    if (low.toLowerCase().startsWith(bare)) out = low.slice(bare.length).replace(/\/+$/, "");
  }
  if (type === "telegram") out = out.replace(/^@/, "");
  return out;
}

// The actions one phone number can drive. tel:/sms: are universal; wa.me/signal.me are https links
// that open the app if installed (else a web fallback); viber needs the app; FaceTime is Apple-only
// (hidden on other devices by a small script in the template).
export const phoneActions = (): { value: string; label: string; icon: string; note?: string }[] => [
  { value: "call", label: t("Call"), icon: "📞" },
  { value: "sms", label: t("SMS"), icon: "💬" },
  { value: "whatsapp", label: "WhatsApp", icon: "🟢" },
  { value: "signal", label: "Signal", icon: "🔵" },
  { value: "viber", label: "Viber", icon: "🟣" },
  { value: "facetime", label: "FaceTime", icon: "🎥", note: t("Apple only") },
];
export const DEFAULT_PHONE_ACTIONS = ["call", "sms", "whatsapp"];

// Optional qualifier shown next to a channel (e.g. "Mobile", "Work"). A free-type combobox: these are
// suggestions, not a closed list. For a website channel the same field is the link's visible text.
const labelSuggestions = () => [t("Mobile"), t("Home"), t("Office"), t("Work"), t("Private")];

const typeInfo = (type: string) => {
  const types = channelTypes();
  return types.find((c) => c.value === type) ?? types[0];
};

// A new contact of the given type (a phone number drives the default actions).
export const newChannel = (type = "phone"): Channel => (type === "phone" ? { type, value: "", enabled: true, actions: DEFAULT_PHONE_ACTIONS } : { type, value: "", enabled: true });

// A visit card's contact channels, in the page editor's side panel. Each becomes a tappable button;
// untick one to hide it without losing it. With lang (a translation) only the labels are edited, stored
// as "label@<lang>". Values and labels are also edited in place in the preview.
export function ChannelsEditor({
  list,
  channels,
  lang,
  openItem,
  setOpenItem,
  onPatch,
  onOp,
  onHighlight,
}: {
  list: string;
  channels: Channel[];
  lang?: string;
  openItem: number | null;
  setOpenItem: (i: number | null) => void;
  onPatch: (index: number, patch: Record<string, unknown>) => void;
  onOp: (op: ListOp, index: number, to?: number) => void;
  onHighlight: (target: PreviewTarget) => void;
}) {
  const toggleAction = (i: number, action: string) => {
    const cur = channels[i].actions ?? [];
    onPatch(i, { actions: cur.includes(action) ? cur.filter((a) => a !== action) : [...cur, action] });
  };
  const str = (v: unknown) => (typeof v === "string" ? v : "");

  return (
    <div className="pitems">
      <datalist id="ch-label-suggestions">
        {labelSuggestions().map((s) => (
          <option key={s} value={s} />
        ))}
      </datalist>
      {!lang && <div className="muted pitems-hint">{t("Each becomes a tappable button. Untick to hide one without losing it; the same number works for Call and WhatsApp.")}</div>}
      {channels.length === 0 && <div className="muted pitems-empty">{t("No channels yet — add your first below.")}</div>}
      {channels.map((row, i) => {
        const info = typeInfo(row.type);
        const labelKey = lang ? `label@${lang}` : "label";
        const rec = row as unknown as Record<string, unknown>;
        return (
          <ItemCard
            key={i}
            id={`li-${list}-${i}`}
            n={i + 1}
            summary={
              <span className={row.enabled ? undefined : "muted"}>
                {info.icon} {row.value ? <bdi dir="ltr">{row.value}</bdi> : info.label}
              </span>
            }
            open={openItem === i}
            onToggle={() => {
              setOpenItem(openItem === i ? null : i);
              onHighlight({ list, index: i });
            }}
            ops={!lang && <ItemOps index={i} count={channels.length} onOp={onOp} />}
            dnd={lang ? undefined : { list, index: i, pos: i, onMove: (index, to) => onOp("move", index, to) }}
          >
            {!lang && (
              <>
                <div className="ch-line">
                  <select className="fld-input" aria-label={t("Type")} value={row.type} onChange={(e) => {
                    const type = e.target.value;
                    onPatch(i, type === "phone" && !row.actions?.length ? { type, actions: DEFAULT_PHONE_ACTIONS } : { type });
                  }}>
                    {channelTypes().map((c) => (
                      <option key={c.value} value={c.value}>{c.icon} {c.label}</option>
                    ))}
                  </select>
                  <label className="ch-shown" title={row.enabled ? t("Shown — untick to hide") : t("Hidden")}>
                    <input type="checkbox" checked={row.enabled} onChange={(e) => onPatch(i, { enabled: e.target.checked })} /> {t("Shown")}
                  </label>
                </div>
                <div className="ch-value" dir="ltr">
                  {info.prefix && <span className="ch-prefix">{info.prefix}</span>}
                  <input
                    className="fld-input"
                    dir="ltr"
                    aria-label={info.label}
                    placeholder={info.placeholder}
                    value={row.value}
                    onFocus={() => onHighlight({ list, index: i, field: "value" })}
                    onChange={(e) => onPatch(i, { value: channelValue(row.type, e.target.value) })}
                  />
                </div>
              </>
            )}
            <input
              className="fld-input"
              list="ch-label-suggestions"
              dir="auto"
              aria-label={row.type === "website" ? t("Link text") : t("Label")}
              placeholder={lang ? str(rec.label) || t("Label") : row.type === "website" ? t("Link text") : t("Optional label, e.g. Mobile / Work")}
              value={str(rec[labelKey])}
              onFocus={() => onHighlight({ list, index: i, field: "label" })}
              onChange={(e) => onPatch(i, { [labelKey]: e.target.value })}
            />
            {!lang && (row.type === "phone" ? (
              <div className="ch-acts">
                {phoneActions().map((a) => (
                  <button
                    type="button"
                    key={a.value}
                    className={"ch-act-chip" + ((row.actions ?? []).includes(a.value) ? " on" : "")}
                    aria-pressed={(row.actions ?? []).includes(a.value)}
                    title={a.note ? t("{action} — {note}", { action: a.label, note: a.note }) : a.label}
                    onClick={() => toggleAction(i, a.value)}
                  >
                    {a.icon} {a.label}
                  </button>
                ))}
              </div>
            ) : info.hint ? (
              <div className="ch-hint">{info.hint}</div>
            ) : null)}
          </ItemCard>
        );
      })}
      {!lang && <button type="button" className="btn btn-ghost btn-sm" onClick={() => onOp("add", channels.length)}>{t("+ Add channel")}</button>}
    </div>
  );
}
