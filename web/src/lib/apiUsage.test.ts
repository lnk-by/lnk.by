import { describe, expect, it } from "vitest";
import {
  apiFiltersFromSearch, apiFiltersKey, decodeApiFilters, encodeApiFilters, failureRate, hasApiFilter, isScriptClient,
  logFiltersFor, rankedRows, toggleApiFilter, withApiFilters,
} from "./apiUsage";

describe("apiUsage filters", () => {
  it("round-trips through the URL, keeping other parameters (and the click analytics' f=)", () => {
    const f = { kind: ["api_token"], route: ["PUT /shorturls/:id", "POST /shorturls"] };
    const q = withApiFilters(new URLSearchParams("view=usage&f=os:ios&af=result:failure"), f);
    expect(q.get("view")).toBe("usage");
    expect(q.getAll("f")).toEqual(["os:ios"]);
    expect(q.getAll("af")).toEqual(["kind:api_token", "route:PUT /shorturls/:id", "route:POST /shorturls"]);
    expect(apiFiltersFromSearch(new URLSearchParams(q.toString()))).toEqual(f);
  });

  it("keeps colons in values and drops what the server would refuse", () => {
    expect(decodeApiFilters(["route:PUT /shorturls/:id"])).toEqual({ route: ["PUT /shorturls/:id"] });
    expect(decodeApiFilters(["nope:x", "kind", ":x", "kind:", "kind:user", "kind:user", "org:Acme"])).toEqual({ kind: ["user"] });
    expect(decodeApiFilters(["org:Acme"], true)).toEqual({ org: ["Acme"] });
    expect(encodeApiFilters(decodeApiFilters(Array.from({ length: 30 }, (_, i) => `token:t${i}`)))).toHaveLength(20);
  });

  it("toggles values and has a stable key", () => {
    let f = toggleApiFilter({}, "status", "404");
    f = toggleApiFilter(f, "status", "500");
    expect(hasApiFilter(f, "status", "500")).toBe(true);
    f = toggleApiFilter(toggleApiFilter(f, "status", "404"), "status", "500");
    expect(f).toEqual({});
    expect(apiFiltersKey({ result: ["failure"], kind: ["user"] })).toBe(apiFiltersKey({ kind: ["user"], result: ["failure"] }));
  });
});

describe("apiUsage helpers", () => {
  it("computes the failure rate", () => {
    expect(failureRate(0, 0)).toBe(0);
    expect(failureRate(8, 2)).toBe(0.25);
  });

  it("tells scripts from browsers", () => {
    expect(isScriptClient("curl")).toBe(true);
    expect(isScriptClient("chrome")).toBe(false);
  });

  it("maps drill-down filters to the audit log's filters when it can show the same entries", () => {
    const r = { from: "2026-12-01", to: "2026-12-28" };
    expect(logFiltersFor(r, {})).toEqual(r);
    expect(logFiltersFor(r, { token: ["CI bot"], result: ["failure"] })).toEqual({ ...r, actor: "CI bot", actorKind: "api_token", result: "failure" });
    expect(logFiltersFor(r, { kind: ["user"], action: ["link.updated"], org: ["Acme"] })).toEqual({ ...r, actorKind: "user", action: "link.updated", org: "Acme" });
    // the log has no route filter, takes one value per column, and can't search support staff
    expect(logFiltersFor(r, { route: ["POST /shorturls"] })).toBeNull();
    expect(logFiltersFor(r, { kind: ["user", "api_token"] })).toBeNull();
    expect(logFiltersFor(r, { actor: ["(support)"] })).toBeNull();
    expect(logFiltersFor(r, { kind: ["user"], token: ["CI bot"] })).toBeNull();
  });

  it("ranks rows with the previous period", () => {
    expect(rankedRows({ a: 2 }, { b: 1 })).toEqual([{ key: "a", value: 2, prev: 0 }, { key: "b", value: 0, prev: 1 }]);
    expect(rankedRows({ a: 2, z: 0 })).toEqual([{ key: "a", value: 2, prev: undefined }]);
  });
});
