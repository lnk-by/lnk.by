// First-run guided tours (docs/HELP_ASSISTANT.md) with driver.js (MIT), loaded only when a tour runs. A
// signed-in user sees a tour once (a localStorage mark per email). A guest sees it on every visit (a
// sessionStorage mark, so not again on each navigation in the same tab) until they press "Don't show
// again". Every tour can be skipped and restarted from the help panel. Steps point at data-tour="…"
// attributes; a step whose element is not on the screen is skipped.
import { t } from "./i18n";
import { session } from "./session";

export type TourId = "links" | "analytics" | "router";

export interface TourStep {
  element: string; // a data-tour value
  title: string;
  description: string;
}

export function tourSteps(id: TourId): TourStep[] {
  switch (id) {
    case "links":
      return [
        { element: "create-url", title: t("Shorten a link"), description: t("Paste a long URL here and press Shorten. You get a short link and a QR code.") },
        { element: "create-options", title: t("Options"), description: t("Choose a custom code, a start and an expiry time, or a campaign for the new link.") },
        { element: "links-list", title: t("Your links"), description: t("All your links. Open a link's menu for its QR code, analytics, smart routing, password and more.") },
        { element: "help-button", title: t("Help is here"), description: t("Press ? on any screen for short how-tos, and to replay this tour.") },
      ];
    case "analytics":
      return [
        { element: "analytics-dashboard", title: t("Your clicks"), description: t("Clicks over time, countries, devices and referrers for all your links, or for the ones you select.") },
        { element: "analytics-links", title: t("Pick links"), description: t("Tick links or whole campaigns to narrow the charts, or compare them side by side. Click a link for its own page.") },
        { element: "help-button", title: t("Help is here"), description: t("Press ? on any screen for short how-tos, and to replay this tour.") },
      ];
    case "router":
      return [
        { element: "router-rows", title: t("Destinations"), description: t("Each row sends visitors to one of your short links. In a smart link a row can have conditions: country, device, language or time.") },
        { element: "router-add", title: t("Add a destination"), description: t("Add a row for every destination. A smart link can also split traffic at random for A/B tests.") },
        { element: "router-save", title: t("Save"), description: t("Save to apply. Visitors no row matches go to the link's own target.") },
      ];
  }
}

// A signed-in user's mark lasts (localStorage); a guest's lasts for the visit (sessionStorage), and only
// "Don't show again" (offKey) stops the tour for good.
const seenStore = () => (session.email ? localStorage : sessionStorage);
const seenKey = (id: TourId) => `lnkby.tour.${id}.${session.email ?? "guest"}`;
const offKey = (id: TourId) => `lnkby.tour.${id}.guest.off`;

export const tourOff = (id: TourId) => !session.email && localStorage.getItem(offKey(id)) === "1";
export const tourSeen = (id: TourId) => tourOff(id) || seenStore().getItem(seenKey(id)) === "1";
export const markTourSeen = (id: TourId) => seenStore().setItem(seenKey(id), "1");
/** Clears the mark so the tour runs again the next time (not a guest's "Don't show again"). */
export const resetTour = (id: TourId) => seenStore().removeItem(seenKey(id));
/** A guest's "Don't show again". A signed-in user never sees a tour twice anyway. */
export const turnTourOff = (id: TourId) => {
  if (session.email) markTourSeen(id);
  else localStorage.setItem(offKey(id), "1");
};

const selector = (el: string) => `[data-tour="${el}"]`;

/** The steps whose element is on the screen now. */
export function presentSteps(id: TourId, doc: Document = document): TourStep[] {
  return tourSteps(id).filter((s) => doc.querySelector(selector(s.element)));
}

let running = false;

function tourButton(label: string, className: string, onClick: () => void): HTMLButtonElement {
  const b = document.createElement("button");
  b.type = "button";
  b.className = className;
  b.textContent = label;
  b.addEventListener("click", onClick);
  return b;
}

/** Runs a tour now if its elements are on the screen; false when they aren't (it then runs next time). */
export async function startTour(id: TourId): Promise<boolean> {
  const steps = presentSteps(id);
  if (steps.length === 0 || running) {
    resetTour(id);
    return false;
  }
  running = true;
  markTourSeen(id);
  try {
    const [{ driver }] = await Promise.all([import("driver.js"), import("driver.js/dist/driver.css")]);
    const d = driver({
      showProgress: steps.length > 1,
      progressText: t("{current} of {total}", { current: "{{current}}", total: "{{total}}" }),
      nextBtnText: t("Next"),
      prevBtnText: t("Back"),
      doneBtnText: t("Done"),
      popoverClass: "lnkby-tour",
      onDestroyed: () => { running = false; },
      onPopoverRender: (popover, { state }) => {
        const last = state.activeIndex === steps.length - 1;
        if (!last) {
          const skip = tourButton(t("Skip tour"), "lnkby-tour-skip", () => d.destroy());
          popover.footerButtons.prepend(skip);
        }
        if (!session.email) {
          const off = tourButton(t("Don't show again"), "lnkby-tour-off", () => { turnTourOff(id); d.destroy(); });
          const row = document.createElement("div");
          row.className = "lnkby-tour-extra";
          row.append(off);
          popover.wrapper.append(row);
        }
      },
      steps: steps.map((s) => ({ element: selector(s.element), popover: { title: s.title, description: s.description } })),
    });
    d.drive();
    return true;
  } catch {
    running = false;
    return false;
  }
}

/** Runs a tour when the screen's elements render: once for a signed-in user, each visit for a guest. */
export function maybeStartTour(id: TourId, delayMs = 600): () => void {
  if (tourSeen(id)) return () => {};
  const timer = window.setTimeout(() => {
    if (!tourSeen(id) && presentSteps(id).length > 0) void startTour(id);
  }, delayMs);
  return () => window.clearTimeout(timer);
}
