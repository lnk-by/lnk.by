// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from "vitest";
import { emptyState, record, report, resetCounts, setTipsEnabled, TIP_EVENT, tipsEnabled, type Signal, type State } from "./struggle";

function run(signals: Signal[], state: State = emptyState(), enabled = true) {
  const tips = [];
  for (const s of signals) {
    const r = record(state, s, enabled);
    state = r.state;
    if (r.tip) tips.push(r.tip);
  }
  return { state, tips };
}

describe("record", () => {
  it("offers a tip after the same form error three times", () => {
    const e = { kind: "form-error", screen: "/", message: "invalid URL" } as const;
    expect(run([e, e]).tips).toEqual([]);
    expect(run([e, e, e]).tips).toEqual([{ kind: "form-error", screen: "/" }]);
  });

  it("does not mix different errors or screens", () => {
    const a = { kind: "form-error", screen: "/", message: "a" } as const;
    const b = { kind: "form-error", screen: "/", message: "b" } as const;
    const c = { kind: "form-error", screen: "/pages", message: "a" } as const;
    expect(run([a, b, c, a, b, c]).tips).toEqual([]);
  });

  it("offers the limit tip at once, the empty-analytics and empty-router tips the second time", () => {
    expect(run([{ kind: "limit", screen: "/" }]).tips).toHaveLength(1);
    expect(run([{ kind: "analytics-empty", screen: "/analytics" }]).tips).toHaveLength(0);
    expect(run([{ kind: "analytics-empty", screen: "/analytics" }, { kind: "analytics-empty", screen: "/analytics" }]).tips).toHaveLength(1);
    const r = { kind: "router-empty-save", screen: "/" } as const;
    expect(run([r, r]).tips).toEqual([{ kind: "router-empty-save", screen: "/" }]);
  });

  it("shows each tip at most once per screen", () => {
    const l = { kind: "limit", screen: "/" } as const;
    const { tips, state } = run([l, l, l]);
    expect(tips).toHaveLength(1);
    expect(run([l], { counts: {}, shown: state.shown }).tips).toHaveLength(0);
    expect(run([{ kind: "limit", screen: "/pages" }], state).tips).toHaveLength(1);
  });

  it("shows nothing when tips are off, but keeps counting", () => {
    const l = { kind: "limit", screen: "/" } as const;
    const { tips, state } = run([l, l], emptyState(), false);
    expect(tips).toEqual([]);
    expect(state.shown).toEqual([]);
  });
});

describe("report", () => {
  beforeEach(() => {
    localStorage.clear();
    resetCounts();
  });

  it("remembers shown tips per user and dispatches an event", () => {
    const seen = vi.fn();
    window.addEventListener(TIP_EVENT, seen);
    expect(report("a@x.io", { kind: "limit", screen: "/" })).not.toBeNull();
    expect(report("a@x.io", { kind: "limit", screen: "/" })).toBeNull();
    resetCounts(); // a new page load
    expect(report("a@x.io", { kind: "limit", screen: "/" })).toBeNull();
    expect(report("b@x.io", { kind: "limit", screen: "/" })).not.toBeNull();
    expect(seen).toHaveBeenCalledTimes(2);
    window.removeEventListener(TIP_EVENT, seen);
  });

  it("honours the global switch", () => {
    expect(tipsEnabled()).toBe(true);
    setTipsEnabled(false);
    expect(tipsEnabled()).toBe(false);
    expect(report("a@x.io", { kind: "limit", screen: "/" })).toBeNull();
    setTipsEnabled(true);
    expect(report("a@x.io", { kind: "limit", screen: "/" })).not.toBeNull();
  });
});
