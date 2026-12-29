// startTour / maybeStartTour with driver.js mocked: which steps run, the marks they leave, and the
// buttons added to the popover.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { session } from "./session";

type Cfg = {
  steps: { element: string }[];
  showProgress: boolean;
  onDestroyed: () => void;
  onPopoverRender: (p: { footerButtons: HTMLElement; wrapper: HTMLElement }, o: { state: { activeIndex: number } }) => void;
};
const made: { cfg: Cfg; drive: ReturnType<typeof vi.fn>; destroy: ReturnType<typeof vi.fn> }[] = [];
vi.mock("driver.js", () => ({
  driver: (cfg: Cfg) => {
    const d = { cfg, drive: vi.fn(), destroy: vi.fn(() => cfg.onDestroyed()) };
    made.push(d);
    return d;
  },
}));
vi.mock("driver.js/dist/driver.css", () => ({}));

const { maybeStartTour, startTour, tourOff, tourSeen } = await import("./tours");

function screen(...els: string[]) {
  document.body.innerHTML = els.map((e) => `<div data-tour="${e}"></div>`).join("");
}
function popover() {
  return { footerButtons: document.createElement("div"), wrapper: document.createElement("div") };
}

beforeEach(() => {
  localStorage.clear();
  sessionStorage.clear();
  session.signOut();
  made.length = 0;
});
afterEach(() => {
  made.forEach((d) => d.cfg.onDestroyed());
  vi.useRealTimers();
});

describe("startTour", () => {
  it("does nothing without the tour's elements and leaves it unseen", async () => {
    screen();
    expect(await startTour("links")).toBe(false);
    expect(made).toHaveLength(0);
    expect(tourSeen("links")).toBe(false);
  });

  it("drives only the present steps and marks a signed-in user's tour seen", async () => {
    session.signIn("t", "a@x.example");
    screen("create-url", "links-list");
    expect(await startTour("links")).toBe(true);
    expect(made).toHaveLength(1);
    expect(made[0].cfg.steps.map((s) => s.element)).toEqual(['[data-tour="create-url"]', '[data-tour="links-list"]']);
    expect(made[0].cfg.showProgress).toBe(true);
    expect(made[0].drive).toHaveBeenCalled();
    expect(tourSeen("links")).toBe(true);
    // a second tour doesn't start while one runs
    expect(await startTour("links")).toBe(false);
  });

  it("adds Skip except on the last step, and Don't show again for a guest", async () => {
    screen("router-rows", "router-add");
    await startTour("router");
    const { cfg, destroy } = made[0];
    const first = popover();
    cfg.onPopoverRender(first, { state: { activeIndex: 0 } });
    const skip = first.footerButtons.querySelector<HTMLButtonElement>(".lnkby-tour-skip")!;
    expect(skip.textContent).toBe("Skip tour");
    skip.click();
    expect(destroy).toHaveBeenCalledOnce();

    const lastP = popover();
    cfg.onPopoverRender(lastP, { state: { activeIndex: 1 } });
    expect(lastP.footerButtons.querySelector(".lnkby-tour-skip")).toBeNull();
    const off = lastP.wrapper.querySelector<HTMLButtonElement>(".lnkby-tour-off")!;
    expect(off.textContent).toBe("Don't show again");
    off.click();
    expect(tourOff("router")).toBe(true);
  });

  it("offers no Don't show again to a signed-in user, and no progress for one step", async () => {
    session.signIn("t", "a@x.example");
    screen("analytics-dashboard");
    await startTour("analytics");
    expect(made[0].cfg.showProgress).toBe(false);
    const p = popover();
    made[0].cfg.onPopoverRender(p, { state: { activeIndex: 0 } });
    expect(p.wrapper.querySelector(".lnkby-tour-off")).toBeNull();
  });
});

describe("maybeStartTour", () => {
  it("starts after the delay when unseen, and can be cancelled", async () => {
    vi.useFakeTimers();
    screen("create-url");
    const cancel = maybeStartTour("links", 100);
    cancel();
    await vi.advanceTimersByTimeAsync(200);
    expect(made).toHaveLength(0);

    maybeStartTour("links", 100);
    await vi.advanceTimersByTimeAsync(200);
    vi.useRealTimers();
    await vi.waitFor(() => expect(made).toHaveLength(1));
  });

  it("does nothing for a seen tour", async () => {
    session.signIn("t", "a@x.example");
    screen("create-url");
    await startTour("links");
    made[0].cfg.onDestroyed();
    made.length = 0;
    vi.useFakeTimers();
    maybeStartTour("links", 10);
    await vi.advanceTimersByTimeAsync(50);
    expect(made).toHaveLength(0);
  });
});
