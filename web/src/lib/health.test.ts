import { describe, expect, it } from "vitest";
import type { CoverageInfo, MonitoringQuota } from "../api/types";
import { backupError, badgeMap, badgeTitle, causeText, cleanBackups, coverageLabel, intervalText, isBroken, monitorChoice, quotaText, stateIcon, stateLabel } from "./health";

const quota = (over: Partial<MonitoringQuota> = {}): MonitoringQuota => ({ limit: 3, plan: 3, bonus: 0, used: 1, intervalMinutes: 15, slotFree: true, ...over });
const cov = (over: Partial<CoverageInfo> = {}): CoverageInfo => ({ host: "shop.test", monitorable: true, coverage: "", quota: quota(), entitled: true, ...over });

describe("health helpers", () => {
  it("words causes and states", () => {
    expect(causeText("gone", 404)).toBe("The page no longer exists (HTTP 404)");
    expect(causeText("failing")).toBe("The site answers with a server error");
    expect(causeText("failing", 503)).toContain("HTTP 503");
    expect(causeText("unreachable")).toBe("The site can't be reached");
    expect(causeText("unverifiable")).toContain("refuses automated checks");
    expect(causeText("")).toBe("");
    expect(stateLabel("up")).toBe("Working");
    expect(stateLabel("down")).toBe("Broken");
    expect(stateLabel("unverifiable")).toBe("Can't verify");
    expect(stateLabel("unknown")).toBe("Checking…");
    expect(["up", "down", "unverifiable", "unknown"].map((s) => stateIcon(s as never))).toEqual(["✅", "🛑", "⚠️", "⏳"]);
  });

  it("labels coverage, with the gift for free monitoring", () => {
    expect(coverageLabel("own")).toBe("Monitored");
    expect(coverageLabel("gift")).toBe("🎁 Monitored for free — on us");
    expect(coverageLabel("house")).toBe("🎁 Monitored for free — on us");
    expect(coverageLabel("")).toBe("");
  });

  it("formats intervals and the quota", () => {
    expect(intervalText(15)).toBe("every 15 min");
    expect(intervalText(60)).toBe("every hour");
    expect(intervalText(120)).toBe("every 2 hours");
    expect(intervalText(90)).toBe("every 90 min");
    expect(quotaText(quota())).toBe("1 of 3 monitored hosts");
    expect(quotaText(quota({ limit: 4, bonus: 1 }))).toBe("1 of 4 monitored hosts (🎁 1 bonus)");
    expect(quotaText(quota({ limit: -1, used: 2 }))).toBe("2 monitored hosts · unlimited");
  });

  it("picks what the monitoring checkbox may do", () => {
    expect(monitorChoice(null)).toEqual({ kind: "none" });
    expect(monitorChoice(cov({ monitorable: false }))).toEqual({ kind: "none" });
    expect(monitorChoice(cov({ coverage: "gift" }))).toEqual({ kind: "covered", coverage: "gift" });
    expect(monitorChoice(cov())).toEqual({ kind: "slot" });
    expect(monitorChoice(cov({ quota: quota({ slotFree: false }) }))).toEqual({ kind: "full" });
    expect(monitorChoice(cov({ entitled: false, quota: quota({ limit: 0, slotFree: false }) }))).toEqual({ kind: "full" });
    expect(monitorChoice(cov({ overQuota: true }))).toEqual({ kind: "overQuota" });
  });

  it("cleans and checks backups", () => {
    expect(cleanBackups([" https://b.test/ ", "", "https://b.test/", "https://t.test/x", "https://c.test/"], "https://t.test/x")).toEqual(["https://b.test/", "https://c.test/"]);
    expect(backupError("")).toBe("");
    expect(backupError("https://ok.test/a")).toBe("");
    expect(backupError("ftp://files.test/")).toContain("web address");
    expect(backupError("not a url")).toBe("Not a valid URL");
  });

  it("maps badges and the broken filter", () => {
    const m = badgeMap([{ key: "a", status: "down", cause: "gone", coverage: "own", failover: true }, { key: "b", status: "up", coverage: "gift" }, { key: "c", status: "unverifiable", cause: "unverifiable", coverage: "own" }]);
    expect(isBroken(m.a)).toBe(true);
    expect(isBroken(m.b)).toBe(false);
    expect(isBroken(m.c)).toBe(true);
    expect(isBroken(undefined)).toBe(false);
    expect(badgeTitle(m.a)).toBe("Broken · The page no longer exists · Visitors are sent to a backup or see a “temporarily unavailable” page");
    expect(badgeTitle(m.b)).toBe("Working · Monitored for free — on us");
  });
});
