import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

// theme.ts reads localStorage at import time, so each test imports a fresh copy.
async function load(dark = false) {
  const listeners: (() => void)[] = [];
  let isDark = dark;
  vi.stubGlobal("matchMedia", (q: string) => ({
    get matches() { return q.includes("dark") && isDark; },
    addEventListener: (_: string, l: () => void) => listeners.push(l),
  }));
  vi.resetModules();
  const m = await import("./theme");
  return { m, flip: (d: boolean) => { isDark = d; listeners.forEach((l) => l()); } };
}

beforeEach(() => localStorage.clear());
afterEach(() => vi.unstubAllGlobals());

const painted = () => document.documentElement.getAttribute("data-theme");

describe("theme", () => {
  it("defaults to system and follows the OS while in system mode", async () => {
    const { m, flip } = await load(true);
    expect(m.getThemeSnapshot()).toBe("system");
    m.initTheme();
    expect(painted()).toBe("dark");
    flip(false);
    expect(painted()).toBe("light");
    m.setTheme("slate");
    flip(true);
    expect(painted()).toBe("slate");
  });

  it("persists a choice, notifies, and ignores junk in storage", async () => {
    localStorage.setItem("lnkby.theme", "neon");
    const { m } = await load();
    expect(m.getThemeSnapshot()).toBe("system");
    const l = vi.fn();
    const off = m.subscribeTheme(l);
    m.setTheme("midnight");
    expect(localStorage.getItem("lnkby.theme")).toBe("midnight");
    expect(m.getThemeSnapshot()).toBe("midnight");
    expect(painted()).toBe("midnight");
    expect(l).toHaveBeenCalledOnce();
    off();
    m.setTheme("light");
    expect(l).toHaveBeenCalledOnce();
  });

  it("reads a saved choice on start and labels every choice", async () => {
    localStorage.setItem("lnkby.theme", "dark");
    const { m } = await load();
    expect(m.getThemeSnapshot()).toBe("dark");
    expect(m.themes().map((x) => x.value)).toEqual(m.THEME_CHOICES);
    expect(m.themes()[0].label).toBe("System (auto)");
  });
});
