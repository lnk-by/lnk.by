import { afterEach, describe, expect, it, vi } from "vitest";
import {
  canWebShare, gmailCompose, gmailShare, inviteMessage, inviteUrl, isTouchDevice, mailtoInvite, mailtoShare, outlookCompose,
  outlookShare, smsInvite, telegramShare, webShare, webShareInvite, whatsappInvite, whatsappShare, xShare,
} from "./share";

const url = "https://lnk.example/invite/tok";
const q = (u: string) => new URL(u).searchParams;

afterEach(() => {
  delete (navigator as { share?: unknown }).share;
  vi.unstubAllGlobals();
});

describe("invites", () => {
  it("builds the invite URL from the origin", () => {
    expect(inviteUrl("abc")).toBe(`${window.location.origin}/invite/abc`);
  });

  it("puts org and url into the message and every composer", () => {
    const msg = inviteMessage("Acme & Co", url);
    expect(msg).toContain("“Acme & Co”");
    expect(msg).toContain(url);

    const m = mailtoInvite("a+b@x.example", "Acme & Co", url);
    expect(m.startsWith("mailto:a+b@x.example?")).toBe(true);
    expect(decodeURIComponent(m.split("subject=")[1].split("&")[0])).toBe("Join Acme & Co on lnk.by");
    expect(decodeURIComponent(m.split("body=")[1])).toBe(msg);

    const g = q(gmailCompose("a+b@x.example", "Acme", url));
    expect(g.get("to")).toBe("a+b@x.example");
    expect(g.get("su")).toBe("Join Acme on lnk.by");
    expect(g.get("body")).toContain(url);

    const o = q(outlookCompose("a@x.example", "Acme", url));
    expect(o.get("to")).toBe("a@x.example");
    expect(o.get("subject")).toBe("Join Acme on lnk.by");

    expect(smsInvite("Acme", url).startsWith("sms:?&body=")).toBe(true);
    expect(decodeURIComponent(smsInvite("Acme", url).slice("sms:?&body=".length))).toBe(inviteMessage("Acme", url));
    expect(q(whatsappInvite("Acme", url)).get("text")).toBe(inviteMessage("Acme", url));
  });
});

describe("generic share links", () => {
  const c = { url: "https://s.example/k", subject: "Look & see", body: "Here: https://s.example/k" };

  it("omits the recipient unless given", () => {
    expect(mailtoShare(c).startsWith("mailto:?subject=Look%20%26%20see")).toBe(true);
    expect(mailtoShare({ ...c, email: "x@y.example" }).startsWith("mailto:x@y.example?")).toBe(true);
    expect(q(gmailShare(c)).has("to")).toBe(false);
    expect(q(gmailShare({ ...c, email: "x@y.example" })).get("to")).toBe("x@y.example");
    expect(q(outlookShare(c)).has("to")).toBe(false);
    expect(q(outlookShare({ ...c, email: "x@y.example" })).get("to")).toBe("x@y.example");
    expect(q(outlookShare(c)).get("subject")).toBe("Look & see");
  });

  it("adds the url to the WhatsApp text only when the body lacks it", () => {
    expect(q(whatsappShare(c)).get("text")).toBe(c.body);
    expect(q(whatsappShare({ ...c, body: "Hi" })).get("text")).toBe("Hi https://s.example/k");
  });

  it("passes url and subject to Telegram and X", () => {
    for (const u of [telegramShare(c), xShare(c)]) {
      expect(q(u).get("url")).toBe(c.url);
      expect(q(u).get("text")).toBe(c.subject);
    }
  });
});

describe("Web Share", () => {
  const c = { url: "https://s.example/k", subject: "S", body: "B" };

  it("reports unsupported", async () => {
    expect(canWebShare()).toBe(false);
    expect(await webShare(c)).toBe(false);
    expect(await webShareInvite("Acme", url)).toBe(false);
  });

  it("shares and reports a cancel as false", async () => {
    const share = vi.fn().mockResolvedValueOnce(undefined).mockRejectedValueOnce(new Error("abort"))
      .mockResolvedValueOnce(undefined).mockRejectedValueOnce(new Error("abort"));
    (navigator as { share?: unknown }).share = share;
    expect(canWebShare()).toBe(true);
    expect(await webShare(c)).toBe(true);
    expect(share).toHaveBeenLastCalledWith({ title: "S", text: "B", url: c.url });
    expect(await webShare(c)).toBe(false);
    expect(await webShareInvite("Acme", url)).toBe(true);
    expect(share.mock.calls[2][0]).toMatchObject({ title: "Join Acme", url });
    expect(await webShareInvite("Acme", url)).toBe(false);
  });
});

describe("isTouchDevice", () => {
  it("follows pointer: coarse", () => {
    vi.stubGlobal("matchMedia", (q: string) => ({ matches: q === "(pointer: coarse)" }));
    expect(isTouchDevice()).toBe(true);
    vi.stubGlobal("matchMedia", () => ({ matches: false }));
    expect(isTouchDevice()).toBe(false);
  });
});
