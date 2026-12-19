import { useState } from "react";
import type { Schedule } from "../lib/schedule";
import { LOCAL_TZ, monthNames, scheduleToCEL, weekdayNames } from "../lib/schedule";
import { t } from "../lib/i18n";

// ScheduleEditor builds a time-based condition from optional facets (days / time-of-day / months /
// an absolute date window), ANDed together and evaluated in one zone. It is fully controlled: it owns
// no state, it just patches the Schedule its parent holds. The parent stores the Schedule in the
// branch's condition_ui and the generated CEL in condition_cel.

const ZONES = [LOCAL_TZ, "UTC", "America/New_York", "America/Los_Angeles", "America/Sao_Paulo",
  "Europe/London", "Europe/Berlin", "Asia/Jerusalem", "Asia/Dubai", "Asia/Kolkata", "Asia/Shanghai",
  "Asia/Tokyo", "Australia/Sydney"].filter((z, i, a) => a.indexOf(z) === i);

const today = () => new Date().toISOString().slice(0, 10);
// Default the window's end far into the future, not today: a today-to-today default would silently
// stop matching tomorrow and surprise the operator. They narrow it only if they actually want an end.
const FAR_FUTURE = "2050-01-01";

export function ScheduleEditor({ schedule, onChange }: { schedule: Schedule; onChange: (s: Schedule) => void }) {
  const set = (p: Partial<Schedule>) => onChange({ ...schedule, ...p });

  // anchor is the last day clicked; a shift-click then selects the whole run between it and the new
  // day (so "click Mon, shift-click Fri" turns on Mon–Fri), otherwise a plain click toggles one day.
  const [anchor, setAnchor] = useState<number | null>(null);
  const clickDay = (d: number, shift: boolean) => {
    if (shift && anchor !== null) {
      const [lo, hi] = anchor <= d ? [anchor, d] : [d, anchor];
      const range = Array.from({ length: hi - lo + 1 }, (_, k) => lo + k);
      set({ days: [...new Set([...schedule.days, ...range])].sort((a, b) => a - b) });
    } else {
      set({ days: schedule.days.includes(d) ? schedule.days.filter((x) => x !== d) : [...schedule.days, d].sort((a, b) => a - b) });
    }
    setAnchor(d);
  };

  // The zone <select> value is either "visitor" or an IANA name; a concrete zone is kept either way so
  // an absolute date window still has one to anchor to.
  const zoneValue = schedule.visitorZone ? "visitor" : schedule.zone || "UTC";
  const onZone = (v: string) =>
    v === "visitor" ? set({ visitorZone: true }) : set({ visitorZone: false, zone: v });

  const cel = scheduleToCEL(schedule);
  const MONTHS = monthNames();

  return (
    <div className="sched">
      <div className="sched-row">
        <label className="sched-label">{t("Time zone")}</label>
        <select className="fld-input" value={zoneValue} onChange={(e) => onZone(e.target.value)}>
          <option value="visitor">{t("Visitor's zone (approx. from country)")}</option>
          {ZONES.map((z) => (
            <option key={z} value={z}>{z === LOCAL_TZ ? t("{zone} (yours)", { zone: z }) : z}</option>
          ))}
        </select>
      </div>

      <div className="sched-row">
        <label className="sched-label">{t("On days")}</label>
        <div className="sched-days">
          {weekdayNames().map((name, d) => (
            <button
              type="button"
              key={d}
              title={t("Shift-click to select a range")}
              className={"sched-day" + (schedule.days.includes(d) ? " on" : "")}
              onMouseDown={(e) => { if (e.shiftKey) e.preventDefault(); }}
              onClick={(e) => clickDay(d, e.shiftKey)}
            >
              {name}
            </button>
          ))}
          <span className="sched-note">{schedule.days.length === 0 ? t("any day · shift-click for a range") : ""}</span>
        </div>
      </div>

      <div className="sched-row">
        <label className="sched-label">
          <input
            type="checkbox"
            checked={!!schedule.time}
            onChange={(e) => set({ time: e.target.checked ? { from: "09:00", to: "17:00" } : null })}
          />{" "}
          {t("Time of day")}
        </label>
        {schedule.time && (
          <div className="sched-range">
            <input type="time" className="fld-input" value={schedule.time.from}
              onChange={(e) => set({ time: { ...schedule.time!, from: e.target.value } })} />
            <span>→</span>
            <input type="time" className="fld-input" value={schedule.time.to}
              onChange={(e) => set({ time: { ...schedule.time!, to: e.target.value } })} />
            {toMin(schedule.time.to) <= toMin(schedule.time.from) && <span className="sched-note">{t("crosses midnight")}</span>}
          </div>
        )}
      </div>

      <div className="sched-row">
        <label className="sched-label">
          <input
            type="checkbox"
            checked={!!schedule.months}
            onChange={(e) => set({ months: e.target.checked ? { from: 1, to: 12 } : null })}
          />{" "}
          {t("Months")}
        </label>
        {schedule.months && (
          <div className="sched-range">
            <select className="fld-input" value={schedule.months.from}
              onChange={(e) => set({ months: { ...schedule.months!, from: Number(e.target.value) } })}>
              {MONTHS.map((m, i) => <option key={i} value={i + 1}>{m}</option>)}
            </select>
            <span>→</span>
            <select className="fld-input" value={schedule.months.to}
              onChange={(e) => set({ months: { ...schedule.months!, to: Number(e.target.value) } })}>
              {MONTHS.map((m, i) => <option key={i} value={i + 1}>{m}</option>)}
            </select>
            {schedule.months.to < schedule.months.from && <span className="sched-note">{t("wraps over New Year")}</span>}
          </div>
        )}
      </div>

      <div className="sched-row">
        <label className="sched-label">
          <input
            type="checkbox"
            checked={!!schedule.dates}
            onChange={(e) => set({ dates: e.target.checked ? { from: today(), to: FAR_FUTURE } : null })}
          />{" "}
          {t("Only between dates")}
        </label>
        {schedule.dates && (
          <div className="sched-range">
            <input type="date" className="fld-input" value={schedule.dates.from}
              onChange={(e) => set({ dates: { ...schedule.dates!, from: e.target.value } })} />
            <span>→</span>
            <input type="date" className="fld-input" value={schedule.dates.to}
              onChange={(e) => set({ dates: { ...schedule.dates!, to: e.target.value } })} />
          </div>
        )}
      </div>

      <div className="sched-preview">
        <span>{t("Matches:")}</span> {cel ? <code dir="ltr">{cel}</code> : <em>{t("always (no limits set)")}</em>}
      </div>
    </div>
  );
}

const toMin = (hhmm: string) => {
  const [h, m] = hhmm.split(":").map(Number);
  return (h || 0) * 60 + (m || 0);
};
