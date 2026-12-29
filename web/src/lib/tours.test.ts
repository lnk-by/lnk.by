// @vitest-environment jsdom
import { beforeEach, describe, expect, it } from "vitest";
import { markTourSeen, presentSteps, resetTour, tourSeen, tourSteps, type TourId } from "./tours";

describe("tours", () => {
  beforeEach(() => {
    localStorage.clear();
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
});
