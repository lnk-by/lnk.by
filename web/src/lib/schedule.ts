// A Schedule is the structured form behind a time-based router condition: a set of optional facets
// (days / time-of-day / months / an absolute date window), ANDed together and evaluated in one zone.
// It is stored verbatim in router_branch.condition_ui so the GUI can reopen it, while scheduleToCEL
// renders the condition_cel the engine actually evaluates. CEL weekday numbers are 0=Sun..6=Sat and
// months are 0=Jan..11=Dec, matching cel-go's timestamp getters.

import { fmtDate, language, t } from "./i18n";

export interface Schedule {
  kind: "schedule"; // marks condition_ui as a schedule (vs the simple-rule form) for round-tripping
  v: 1;
  zone: string | null; // IANA zone the facets evaluate in; null = UTC
  visitorZone: boolean; // evaluate in the visitor's own zone (the `tz` variable) instead of `zone`
  days: number[]; // CEL weekday numbers 0=Sun..6=Sat; empty or all 7 = any day
  time: { from: string; to: string } | null; // "HH:MM"; null = any; to <= from means it crosses midnight
  months: { from: number; to: number } | null; // 1..12 (UI-friendly); null = any; to < from crosses New Year
  dates: { from: string; to: string } | null; // "YYYY-MM-DD" inclusive; null = no absolute bound
}

// The operator's own IANA zone, read client-side — the sensible default zone to evaluate a schedule in.
export const LOCAL_TZ = (() => {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
  } catch {
    return "UTC";
  }
})();

export function emptySchedule(zone: string = LOCAL_TZ): Schedule {
  return { kind: "schedule", v: 1, zone, visitorZone: false, days: [], time: null, months: null, dates: null };
}

export function isSchedule(ui: unknown): ui is Schedule {
  return !!ui && typeof ui === "object" && (ui as { kind?: unknown }).kind === "schedule";
}

// BranchUI is the authoring state stored in router_branch.condition_ui for a unified branch: an
// optional attribute condition (its CEL) AND an optional schedule, so the form can reopen both halves
// even though condition_cel holds only their compiled AND.
export interface BranchUI {
  kind: "branch";
  v: 1;
  attrCel: string; // the visitor-attribute condition (os/device/…), "" = any visitor
  schedule: Schedule | null;
  // the branch's share of a random traffic split, in percent (auto routers; see splitConditions)
  split?: number | null;
}

export function isBranchUI(ui: unknown): ui is BranchUI {
  return !!ui && typeof ui === "object" && (ui as { kind?: unknown }).kind === "branch";
}

// A full-year month range (Jan–Dec) constrains nothing, so it's treated as "no month facet".
const monthsActive = (s: Schedule) => s.months != null && !(s.months.from === 1 && s.months.to === 12);

const toMin = (hhmm: string) => {
  const [h, m] = hhmm.split(":").map(Number);
  return (h || 0) * 60 + (m || 0);
};

// zoneArg renders the argument passed to each now.getX(...) getter: the tz variable, a quoted literal
// zone, or empty (UTC).
function zoneArg(s: Schedule): string {
  if (s.visitorZone) return "tz";
  if (s.zone) return JSON.stringify(s.zone);
  return "";
}

// scheduleToCEL renders the schedule to a boolean CEL expression ("" = always, i.e. no facets set).
export function scheduleToCEL(s: Schedule): string {
  const z = zoneArg(s);
  const g = (method: string) => `now.${method}(${z})`;
  const parts: string[] = [];

  // Days of week — omit when every day (or none) is selected, since that constrains nothing.
  const days = [...new Set(s.days)].filter((d) => d >= 0 && d <= 6).sort((a, b) => a - b);
  if (days.length > 0 && days.length < 7) {
    parts.push(`${g("getDayOfWeek")} in [${days.join(", ")}]`);
  }

  // Time of day — minute-of-day window; a to <= from window wraps past midnight.
  if (s.time) {
    const from = toMin(s.time.from);
    const to = toMin(s.time.to);
    if (from !== to) {
      const mod = `(${g("getHours")} * 60 + ${g("getMinutes")})`;
      parts.push(from < to ? `(${mod} >= ${from} && ${mod} < ${to})` : `(${mod} >= ${from} || ${mod} < ${to})`);
    }
  }

  // Months / season — 1-based UI to 0-based getMonth; a to < from range wraps across New Year. A full
  // year (Jan–Dec) is skipped since it constrains nothing.
  if (monthsActive(s) && s.months) {
    const sm = s.months.from - 1;
    const em = s.months.to - 1;
    const gm = g("getMonth");
    parts.push(sm <= em ? `(${gm} >= ${sm} && ${gm} <= ${em})` : `(${gm} >= ${sm} || ${gm} <= ${em})`);
  }

  // Absolute date window — an absolute span is global, so it always uses a concrete zone (not the
  // per-visitor tz). End date is inclusive, so compare to the start of the following day.
  if (s.dates) {
    const zone = s.zone || "UTC";
    const from = `${s.dates.from}T00:00:00${zoneOffset(s.dates.from, zone)}`;
    const next = addDay(s.dates.to);
    const to = `${next}T00:00:00${zoneOffset(next, zone)}`;
    parts.push(`(now >= timestamp("${from}") && now < timestamp("${to}"))`);
  }

  return parts.join(" && ");
}

// addDay returns the YYYY-MM-DD that follows the given one (UTC-based, calendar only).
function addDay(ymd: string): string {
  const d = new Date(ymd + "T00:00:00Z");
  d.setUTCDate(d.getUTCDate() + 1);
  return d.toISOString().slice(0, 10);
}

// zoneOffset returns the UTC offset ("+02:00") of a zone on a given date, so an absolute window honours
// that date's actual offset (DST-correct for that date). Falls back to +00:00 if the zone is unknown.
export function zoneOffset(ymd: string, zone: string): string {
  try {
    const d = new Date(ymd + "T12:00:00Z");
    const name = new Intl.DateTimeFormat("en-US", { timeZone: zone, timeZoneName: "longOffset" })
      .formatToParts(d)
      .find((p) => p.type === "timeZoneName")?.value;
    const m = name?.match(/GMT([+-]\d{2}):?(\d{2})/);
    if (!m) return "+00:00";
    return `${m[1]}:${m[2]}`;
  } catch {
    return "+00:00";
  }
}

// Weekday labels indexed by CEL number (0=Sun..6=Sat) — the day-of-week facet is just "the rule is
// valid on these days", no weekend/weekday concept (a business may close any days it likes). Short
// names in the UI language, from Intl (2026-01-04 is a Sunday).
export function weekdayNames(): string[] {
  const f = new Intl.DateTimeFormat(language(), { weekday: "short", timeZone: "UTC" });
  return Array.from({ length: 7 }, (_, i) => f.format(new Date(Date.UTC(2026, 0, 4 + i))));
}

// Short month names in the UI language, Jan..Dec.
export function monthNames(): string[] {
  const f = new Intl.DateTimeFormat(language(), { month: "short", timeZone: "UTC" });
  return Array.from({ length: 12 }, (_, i) => f.format(new Date(Date.UTC(2026, i, 1))));
}

// scheduleSummary renders a short, human-readable chip of when a schedule is active, e.g.
// "🕒 Mon–Fri · 9 AM–5 PM" or "🕒 Jun–Aug · 8 AM–8 PM" (names and clock in the UI language). Used to annotate a link-hub button at a glance.
export function scheduleSummary(s: Schedule): string {
  const WEEKDAYS = weekdayNames();
  const MON = monthNames();
  // Times in the UI locale's clock (9 AM / 09:00); minutes only when not on the hour.
  const clock = (hhmm: string) => {
    const [h, m] = hhmm.split(":").map(Number);
    const opts: Intl.DateTimeFormatOptions = m ? { hour: "numeric", minute: "2-digit", timeZone: "UTC" } : { hour: "numeric", timeZone: "UTC" };
    return new Intl.DateTimeFormat(language(), opts).format(new Date(Date.UTC(2026, 0, 1, h || 0, m || 0)));
  };
  const days = (ds: number[]) => {
    const s2 = [...new Set(ds)].filter((d) => d >= 0 && d <= 6).sort((a, b) => a - b);
    const runs: [number, number][] = [];
    for (const d of s2) {
      const last = runs[runs.length - 1];
      if (last && d === last[1] + 1) last[1] = d;
      else runs.push([d, d]);
    }
    return runs.map(([a, b]) => (a === b ? WEEKDAYS[a] : `${WEEKDAYS[a]}–${WEEKDAYS[b]}`)).join(", ");
  };
  const date = (ymd: string) => fmtDate(ymd + "T00:00:00Z", { month: "short", day: "numeric", timeZone: "UTC" });

  const parts: string[] = [];
  const picked = [...new Set(s.days)].filter((d) => d >= 0 && d <= 6);
  if (picked.length > 0 && picked.length < 7) parts.push(days(picked));
  if (s.time && s.time.from !== s.time.to) parts.push(`${clock(s.time.from)}–${clock(s.time.to)}`);
  if (monthsActive(s) && s.months) {
    parts.push(s.months.from === s.months.to ? MON[s.months.from - 1] : `${MON[s.months.from - 1]}–${MON[s.months.to - 1]}`);
  }
  if (s.dates) parts.push(`${date(s.dates.from)}–${date(s.dates.to)}`);

  const text = parts.length ? parts.join(" · ") : t("always");
  return "🕒 " + (s.visitorZone ? t("{schedule} (visitor time)", { schedule: text }) : text);
}
