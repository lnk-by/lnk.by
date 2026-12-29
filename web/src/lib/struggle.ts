// Struggle detection (docs/HELP_ASSISTANT.md): small client-side rules that notice when someone seems stuck
// and offer a dismissible tip that opens the help panel. Nothing is sent to the server: the signals and the
// "already shown" marks live in this browser only. Each tip is shown at most once per user per screen, and
// the user can turn all tips off in Settings.

export type Signal =
  | { kind: "form-error"; screen: string; message: string } // a form refused with this error
  | { kind: "limit"; screen: string } // a plan limit refused an action
  | { kind: "analytics-empty"; screen: string } // Analytics opened with no links yet
  | { kind: "router-empty-save"; screen: string }; // a router saved (or tried) with no destinations

export type TipKind = "form-error" | "limit" | "analytics-empty" | "router-empty-save";

export interface Tip {
  kind: TipKind;
  screen: string;
}

/** The thresholds: how many times a signal repeats before its tip. */
export const THRESHOLDS: Record<TipKind, number> = {
  "form-error": 3, // the same error three times
  limit: 1, // the first plan limit
  "analytics-empty": 2, // the second visit with zero links
  "router-empty-save": 2, // the second empty save
};

export interface State {
  counts: Record<string, number>; // signal key -> times seen (this session)
  shown: string[]; // tip keys already shown (kept)
}

export const emptyState = (): State => ({ counts: {}, shown: [] });

const signalKey = (s: Signal) => (s.kind === "form-error" ? `${s.kind}:${s.screen}:${s.message}` : `${s.kind}:${s.screen}`);
export const tipKey = (t: Tip) => `${t.kind}:${t.screen}`;

/** Records a signal; returns the new state and the tip to show, if this signal crosses its threshold. */
export function record(state: State, s: Signal, enabled = true): { state: State; tip: Tip | null } {
  const key = signalKey(s);
  const n = (state.counts[key] ?? 0) + 1;
  const next: State = { counts: { ...state.counts, [key]: n }, shown: state.shown };
  const tip: Tip = { kind: s.kind, screen: s.screen };
  if (!enabled || n < THRESHOLDS[s.kind] || state.shown.includes(tipKey(tip))) return { state: next, tip: null };
  return { state: { ...next, shown: [...state.shown, tipKey(tip)] }, tip };
}

// --- the browser side ------------------------------------------------------------------------------------

const OFF_KEY = "lnkby.tips.off";
const shownKey = (user: string) => `lnkby.tips.shown.${user || "guest"}`;
let counts: Record<string, number> = {}; // this page load only

/** The global "Show help tips" switch (user Settings). */
export function tipsEnabled(): boolean {
  return localStorage.getItem(OFF_KEY) !== "1";
}

export function setTipsEnabled(on: boolean) {
  if (on) localStorage.removeItem(OFF_KEY);
  else localStorage.setItem(OFF_KEY, "1");
}

function loadShown(user: string): string[] {
  try {
    const v = JSON.parse(localStorage.getItem(shownKey(user)) ?? "[]");
    return Array.isArray(v) ? v.filter((x) => typeof x === "string") : [];
  } catch {
    return [];
  }
}

export const TIP_EVENT = "lnkby:tip";

/** Reports a signal for the signed-in user; dispatches TIP_EVENT (detail: Tip) when a tip is due. */
export function report(user: string, s: Signal): Tip | null {
  const res = record({ counts, shown: loadShown(user) }, s, tipsEnabled());
  counts = res.state.counts;
  if (res.tip) {
    localStorage.setItem(shownKey(user), JSON.stringify(res.state.shown));
    window.dispatchEvent(new CustomEvent<Tip>(TIP_EVENT, { detail: res.tip }));
  }
  return res.tip;
}

/** Forgets this page load's counts (tests). */
export function resetCounts() {
  counts = {};
}
