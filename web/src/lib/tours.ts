// First-run guided tours (docs/HELP_ASSISTANT.md) with driver.js (MIT), loaded only when a tour runs. A
// tour is shown once per user (a localStorage mark) and can be restarted from the help panel. Steps point
// at data-tour="…" attributes; a step whose element is not on the screen is skipped.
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

const seenKey = (id: TourId) => `lnkby.tour.${id}.${session.email ?? "guest"}`;

export const tourSeen = (id: TourId) => localStorage.getItem(seenKey(id)) === "1";
export const markTourSeen = (id: TourId) => localStorage.setItem(seenKey(id), "1");
export const resetTour = (id: TourId) => localStorage.removeItem(seenKey(id));

const selector = (el: string) => `[data-tour="${el}"]`;

/** The steps whose element is on the screen now. */
export function presentSteps(id: TourId, doc: Document = document): TourStep[] {
  return tourSteps(id).filter((s) => doc.querySelector(selector(s.element)));
}

let running = false;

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
      steps: steps.map((s) => ({ element: selector(s.element), popover: { title: s.title, description: s.description } })),
    });
    d.drive();
    return true;
  } catch {
    running = false;
    return false;
  }
}

/** Runs a tour the first time a signed-in user sees the screen (after its elements render). */
export function maybeStartTour(id: TourId, delayMs = 600): () => void {
  if (!session.email || tourSeen(id)) return () => {};
  const timer = window.setTimeout(() => {
    if (!tourSeen(id) && presentSteps(id).length > 0) void startTour(id);
  }, delayMs);
  return () => window.clearTimeout(timer);
}
