import { beforeEach, describe, expect, it, vi } from "vitest";
import { getSessionSnapshot, session, subscribeSession } from "./session";

beforeEach(() => {
  localStorage.clear();
  session.signOut();
});

describe("session", () => {
  it("signs in and out, notifying subscribers with a fresh snapshot", () => {
    const l = vi.fn();
    const off = subscribeSession(l);
    session.signIn("tok", "a@x.example");
    expect(session.token).toBe("tok");
    expect(session.email).toBe("a@x.example");
    expect(session.isLoggedIn).toBe(true);
    expect(getSessionSnapshot()).toEqual({ isLoggedIn: true, email: "a@x.example", orgId: null });
    session.signOut();
    expect(getSessionSnapshot()).toEqual({ isLoggedIn: false, email: null, orgId: null });
    expect(l).toHaveBeenCalledTimes(2);
    off();
    session.signIn("t", "b@x.example");
    expect(l).toHaveBeenCalledTimes(2);
  });

  it("remembers each account's last org, and never hands it to another account", () => {
    session.signIn("t1", "a@x.example");
    session.setActiveOrg("org-a");
    session.signOut();
    session.signIn("t2", "b@x.example");
    expect(session.orgId).toBeNull();
    session.setActiveOrg("org-b");
    session.signOut();
    session.signIn("t3", "a@x.example");
    expect(session.orgId).toBe("org-a");
    expect(getSessionSnapshot().orgId).toBe("org-a");
  });

  it("forgets the org when cleared", () => {
    session.signIn("t", "a@x.example");
    session.setActiveOrg("o1");
    session.setActiveOrg(null);
    expect(session.orgId).toBeNull();
    session.signOut();
    session.signIn("t", "a@x.example");
    expect(session.orgId).toBeNull();
  });

  it("tolerates a corrupt org memory", () => {
    localStorage.setItem("lnkby.orgByEmail", "{oops");
    session.signIn("t", "a@x.example");
    expect(session.orgId).toBeNull();
    session.setActiveOrg("o");
    expect(JSON.parse(localStorage.getItem("lnkby.orgByEmail")!)).toEqual({ "a@x.example": "o" });
  });

  it("does not remember an org without an email", () => {
    session.setActiveOrg("o");
    expect(session.orgId).toBe("o");
    expect(localStorage.getItem("lnkby.orgByEmail")).toBeNull();
  });
});
