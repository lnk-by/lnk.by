// @vitest-environment jsdom
import { beforeEach, describe, expect, it } from "vitest";
import { markTourSeen, presentSteps, resetTour, tourOff, tourSeen, tourSteps, turnTourOff, type TourId } from "./tours";

describe("tours", () => {
  beforeEach(() => {
    localStorage.clear();
    sessionStorage.clear();
    document.body.innerHTML = "";
  });

  it("has a few steps per tour", () => {
    for (const id of ["links", "analytics", "router"] as TourId[]) {
      const steps = tourSteps(id);
      expect(steps.length).toBeGreaterThanOrEqual(3);
      for (const s of steps) expect(s.title && s.description && s.element).toBeTruthy();
    }
  });

  it("skips steps whose element is missing", () => {
    document.body.innerHTML = '<div data-tour="create-url"></div><div data-tour="help-button"></div>';
    expect(presentSteps("links").map((s) => s.element)).toEqual(["create-url", "help-button"]);
    expect(presentSteps("router")).toEqual([]);
  });

  it("remembers a seen tour until reset", () => {
    expect(tourSeen("links")).toBe(false);
    markTourSeen("links");
    expect(tourSeen("links")).toBe(true);
    expect(tourSeen("analytics")).toBe(false);
    resetTour("links");
    expect(tourSeen("links")).toBe(false);
  });

  it("a signed-in user's mark lasts; a guest's lasts for the visit", () => {
    localStorage.setItem("lnkby.email", "a@example.com");
    markTourSeen("links");
    sessionStorage.clear(); // a new visit
    expect(tourSeen("links")).toBe(true);

    localStorage.removeItem("lnkby.email");
    expect(tourSeen("links")).toBe(false); // the guest has their own mark
    markTourSeen("links");
    expect(tourSeen("links")).toBe(true);
    sessionStorage.clear(); // a new visit: the guest sees it again
    expect(tourSeen("links")).toBe(false);
  });

  it("a guest's Don't show again lasts across visits and resets", () => {
    turnTourOff("links");
    expect(tourOff("links")).toBe(true);
    sessionStorage.clear();
    resetTour("links");
    expect(tourSeen("links")).toBe(true);
    expect(tourSeen("analytics")).toBe(false);
    localStorage.setItem("lnkby.email", "a@example.com");
    expect(tourOff("links")).toBe(false); // signed in: the guest choice doesn't apply
  });
});
