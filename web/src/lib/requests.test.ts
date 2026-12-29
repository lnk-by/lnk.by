import { beforeAll, describe, expect, it } from "vitest";
import { initI18n } from "./i18n";
import type { InboxItem, Request } from "../api/types";
import { itemText } from "./inbox";
import {
  appealableError, draftError, isRequestMeter, newRequestPath, outcomeText, parsePrefill, requestInboxText, requestSubject, statusPill, subjectOf,
} from "./requests";

beforeAll(async () => {
  await initI18n();
});

const req = (over: Partial<Request>): Request => ({
  id: "r1", type: "more_capacity", decider: "org_admins", status: "pending", title: "More campaigns: +5", payload: { meter: "maxCampaigns", amount: 5 },
  createdAt: "2026-12-29T10:00:00Z", updatedAt: "2026-12-29T10:00:00Z", comments: 0, ...over,
});

const item = (source: string, params: Record<string, unknown>, body = ""): InboxItem => ({
  id: "i1", audience: "user", severity: "info", title: "English title", body, source, params, read: false, resolved: false, createdAt: "2026-12-29T10:00:00Z",
});

describe("requests helpers", () => {
  it("words a subject from the type and payload", () => {
    expect(requestSubject("more_capacity", { meter: "maxCampaigns", amount: 5 })).toBe("Campaigns: +5");
    expect(requestSubject("custom_plan", { orgName: "Acme" })).toBe("Custom plan for Acme");
    expect(requestSubject("custom_plan", {})).toBe("Custom plan");
    expect(requestSubject("blocked_appeal", { kind: "shortcode", value: "cnn" })).toBe("Appeal: blocked short code cnn");
    expect(requestSubject("blocked_appeal", { kind: "account" })).toBe("Appeal: blocked account");
    expect(requestSubject("support", {}, "Server title")).toBe("Server title");
    expect(subjectOf(req({ type: "custom_plan", payload: {}, orgName: "Acme" }))).toBe("Custom plan for Acme");
  });

  it("knows the request meters", () => {
    expect(isRequestMeter("storageMb")).toBe(true);
    expect(isRequestMeter("maxUrlsPerCampaign")).toBe(false);
    expect(isRequestMeter(null)).toBe(false);
  });

  it("renders request inbox items, other items fall through", () => {
    expect(requestInboxText(item("usage.full", {}))).toBeNull();
    expect(requestInboxText(item("request.created", { type: "more_capacity", meter: "maxRouters", amount: 2 }))?.title).toBe("New request: Routers: +2");
    expect(requestInboxText(item("request.decided", { type: "custom_plan", status: "rejected", orgName: "Acme" }, "Not now"))).toEqual({
      title: "Request rejected: Custom plan for Acme", body: "Not now",
    });
    expect(requestInboxText(item("request.decided", { type: "more_capacity", meter: "maxSeats", amount: 1, status: "approved", forwarded: true }))?.title)
      .toBe("lnk.by approved the forwarded request: Members: +1");
    expect(itemText(item("request.commented", { type: "blocked_appeal", kind: "account" })).title).toBe("New comment on: Appeal: blocked account");
  });

  it("says what Approve did", () => {
    expect(outcomeText(req({ status: "pending" }))).toBeNull();
    expect(outcomeText(req({ status: "approved", result: { outcome: "forwarded" } }))).toMatch(/Forwarded/);
    expect(outcomeText(req({ status: "approved", type: "custom_plan", result: { grants: ["g"], plan: 1 } }))).toBe("Applied: extra limits added, plan changed.");
    expect(outcomeText(req({ status: "approved", type: "custom_plan", result: {} }))).toMatch(/by hand/);
    expect(outcomeText(req({ status: "approved", type: "blocked_appeal", result: { allowed: "target" } }))).toMatch(/Allowed/);
    expect(statusPill("withdrawn")).toBe("pill-closed");
  });

  it("finds an appealable refusal", () => {
    expect(appealableError("unsafe URL: we can't shorten this link — looks like phishing. If you believe this is a mistake, email a@b to appeal")).toEqual({ kind: "target" });
    expect(appealableError('forbidden: the short code "cnn" is reserved by its brand owner and can\'t be used')).toEqual({ kind: "shortcode", value: "cnn" });
    expect(appealableError("forbidden: campaign quota of 1 reached for plan 0")).toBeNull();
    expect(appealableError(null)).toBeNull();
  });

  it("round-trips a prefill through the URL", () => {
    const path = newRequestPath({ type: "blocked_appeal", kind: "target", value: "https://x.test/a?b=1" });
    expect(parsePrefill(path.slice(path.indexOf("?")))).toEqual({ type: "blocked_appeal", kind: "target", value: "https://x.test/a?b=1" });
    expect(parsePrefill("?type=evil&meter=maxQR&amount=-3&kind=x")).toEqual({ type: "more_capacity" });
    expect(parsePrefill("?type=more_capacity&meter=maxCampaigns&amount=4")).toEqual({ type: "more_capacity", meter: "maxCampaigns", amount: 4 });
  });

  it("checks a draft before sending", () => {
    expect(draftError("more_capacity", { meter: "maxCampaigns", amount: 3 })).toBeNull();
    expect(draftError("more_capacity", { meter: "nope", amount: 3 })).not.toBeNull();
    expect(draftError("more_capacity", { meter: "maxCampaigns", amount: 0 })).not.toBeNull();
    expect(draftError("custom_plan", { limits: { maxShortURLs: 0 }, message: " " })).not.toBeNull();
    expect(draftError("custom_plan", { limits: { maxShortURLs: 500 } })).toBeNull();
    expect(draftError("blocked_appeal", { kind: "target", value: "", explanation: "x" })).not.toBeNull();
    expect(draftError("blocked_appeal", { kind: "organization", explanation: "please" })).toBeNull();
    expect(draftError("blocked_appeal", { kind: "account", explanation: "x".repeat(2001) })).not.toBeNull();
  });
});
