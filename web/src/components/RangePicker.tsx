import { t } from "../lib/i18n";

// A from/to date picker with presets (UTC dates unless the caller passes its own `max` day).

const DAY_MS = 86_400_000;
const iso = (t: number) => new Date(t).toISOString().slice(0, 10);
export const todayUTC = () => iso(Date.now());
export const daysAgoUTC = (n: number) => iso(Date.now() - n * DAY_MS);

export interface Preset {
  label: string;
  title?: string;
  from: string;
  to: string;
  disabled?: boolean;
}

// A from/to date range with optional one-click presets. The active preset is highlighted.
export function RangePicker({
  from,
  to,
  setFrom,
  setTo,
  presets,
  max,
}: {
  from: string;
  to: string;
  setFrom: (s: string) => void;
  setTo: (s: string) => void;
  presets?: Preset[];
  /** the latest selectable day (default: today in UTC) */
  max?: string;
}) {
  const today = max ?? todayUTC();
  return (
    <div className="range-bar">
      <label className="range-field">
        <span>{t("From")}</span>
        <input type="date" value={from} max={to} onChange={(e) => setFrom(e.target.value)} />
      </label>
      <label className="range-field">
        <span>{t("To")}</span>
        <input type="date" value={to} min={from} max={today} onChange={(e) => setTo(e.target.value)} />
      </label>
      {presets && (
        <div className="range-presets">
          {presets.map((p) => (
            <button
              key={p.label}
              className={`iconbtn${p.from === from && p.to === to ? " key" : ""}`}
              title={p.title}
              disabled={p.disabled}
              onClick={() => {
                setFrom(p.from);
                setTo(p.to);
              }}
            >
              {p.label}
            </button>
          ))}
        </div>
      )}
    </div>
  );
}
