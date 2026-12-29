import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

// i18n keeps the language as module state: each test starts from a fresh module and storage.
async function fresh(saved?: string, browser: string[] = ["en-US"]) {
  localStorage.clear();
  if (saved) localStorage.setItem("lnkby.lang", saved);
  vi.spyOn(navigator, "languages", "get").mockReturnValue(browser);
  vi.resetModules();
  const m = await import("./i18n");
  await m.initI18n();
  return m;
}

beforeEach(() => localStorage.clear());
afterEach(() => vi.restoreAllMocks());

describe("start-up language", () => {
  it("prefers the saved choice, then the browser, then English", async () => {
    expect((await fresh("ru")).language()).toBe("ru");
    expect((await fresh(undefined, ["fr-FR", "iw-IL"])).language()).toBe("he");
    expect((await fresh("xx", ["fr"])).language()).toBe("en");
  });

  it("lists supported system languages once, best first", async () => {
    const m = await fresh(undefined, ["ru-RU", "ru", "de", "en-GB"]);
    expect(m.systemLanguages()).toEqual(["ru", "en"]);
  });

  it("sets <html lang dir>", async () => {
    const m = await fresh("he");
    expect(document.documentElement.lang).toBe("he");
    expect(document.documentElement.dir).toBe("rtl");
    expect(m.dir()).toBe("rtl");
    expect(m.languageInfo("zz").code).toBe("en");
  });
});

describe("setLanguage", () => {
  it("loads the catalog, saves the choice and notifies; ignores unknown or unchanged", async () => {
    const m = await fresh();
    const l = vi.fn();
    const off = m.subscribe(l);
    await m.setLanguage("ru");
    expect(m.t("Today")).toBe("Сегодня");
    expect(localStorage.getItem("lnkby.lang")).toBe("ru");
    expect(l).toHaveBeenCalledOnce();
    await m.setLanguage("ru");
    await m.setLanguage("xx");
    expect(l).toHaveBeenCalledOnce();
    await m.setLanguage("en");
    expect(m.t("Today")).toBe("Today");
    off();
    await m.setLanguage("he");
    expect(l).toHaveBeenCalledTimes(2);
  });
});

describe("t", () => {
  it("fills placeholders, formats numbers and leaves unknown ones", async () => {
    const m = await fresh();
    expect(m.t("{a} and {b}", { a: "x", b: 12345 })).toBe("x and 12,345");
    expect(m.t("Hello {name}")).toBe("Hello {name}");
    expect(m.t("Hello {name}", {})).toBe("Hello {name}");
  });

  it("picks English plural forms", async () => {
    const m = await fresh();
    expect(m.t("At least {count} characters", { count: 1 })).toBe("At least 1 character");
    expect(m.t("At least {count} characters", { count: 8 })).toBe("At least 8 characters");
  });

  it("picks the language's CLDR plural forms", async () => {
    const m = await fresh("ru");
    expect(m.t("At least {count} characters", { count: 1 })).toBe("Не менее 1 символа");
    expect(m.t("At least {count} characters", { count: 5 })).toBe("Не менее 5 символов");
    // a plain string translation of a plural key is used as is
    expect(m.t("+{count} bonus", { count: 2 })).toBe("+2 бонус");
  });

  it("falls back to English plural forms when the language lacks the text", async () => {
    const ru = await fresh("ru"); // "{count} active" has English plural forms and no Russian text
    expect(ru.t("{count} active", { count: 7 })).toBe("7 active");
    expect(ru.t("Not translated at all")).toBe("Not translated at all");
  });

  it("isolates inserted values in a right-to-left language", async () => {
    const m = await fresh("he");
    expect(m.t("x {v} y", { v: "a@b.example" })).toBe("x \u2068a@b.example\u2069 y");
  });
});

describe("formatting", () => {
  it("formats numbers, dates and relative times in the UI language", async () => {
    const m = await fresh();
    expect(m.fmtNum(1234.5)).toBe("1,234.5");
    expect(m.fmtDate("2026-03-04T12:00:00Z", { timeZone: "UTC" })).toBe("3/4/2026");
    expect(m.fmtDateTime(Date.UTC(2026, 2, 4, 15, 0), { timeZone: "UTC", hour: "numeric", day: "numeric", month: "numeric", year: "numeric" }).replace(/\u202f/g, " ")).toBe("3/4/2026, 3 PM");
    const now = Date.UTC(2026, 0, 10);
    expect(m.fmtRelative(now + 3 * 86400e3, now)).toBe("in 3 days");
    expect(m.fmtRelative(new Date(now - 2 * 3600e3), now)).toBe("2 hours ago");
    expect(m.fmtRelative(now + 65 * 86400e3, now)).toBe("in 2 months");
    expect(m.fmtRelative(now + 10e3, now)).toBe("this minute");
  });

  it("names regions and languages, undefined for invalid codes", async () => {
    const m = await fresh();
    expect(m.displayName("region", "IL")).toBe("Israel");
    expect(m.displayName("language", "fr")).toBe("French");
    expect(m.displayName("region", "!!")).toBeUndefined();
  });
});
