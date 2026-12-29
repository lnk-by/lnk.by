import { afterEach, describe, expect, it, vi } from "vitest";

const config = vi.fn();
vi.mock("../api/client", () => ({ api: { config: () => config() } }));

afterEach(() => {
  config.mockReset();
  vi.resetModules();
});

const fresh = () => import("./config");

describe("config", () => {
  it("fetches the short URL base once and caches it", async () => {
    config.mockResolvedValue({ shortUrlBase: "https://s.example", linkPasswordRememberSeconds: 60 });
    const m = await fresh();
    expect(await m.getShortUrlBase()).toBe("https://s.example");
    expect(await m.getShortUrlBase()).toBe("https://s.example");
    expect(await m.getLinkPasswordRemember()).toBe(60);
    expect(config).toHaveBeenCalledTimes(2); // once per cached value
  });

  it("falls back when /config fails", async () => {
    config.mockRejectedValue(new Error("down"));
    const m = await fresh();
    expect(await m.getShortUrlBase()).toBe(window.location.origin);
    expect(await m.getLinkPasswordRemember()).toBe(43200);
    expect(await m.getAuthConfig()).toEqual({ authMode: "", oauthProviders: [], passwordMinLength: 10, passwordRequireMixed: true, mailEnabled: false });
  });

  it("fills auth defaults for missing fields", async () => {
    config.mockResolvedValue({ authMode: "local", oauthProviders: ["google"], passwordRequireMixed: false });
    const m = await fresh();
    expect(await m.getAuthConfig()).toEqual({ authMode: "local", oauthProviders: ["google"], passwordMinLength: 10, passwordRequireMixed: false, mailEnabled: false });
    expect(await m.getLinkPasswordRemember()).toBe(43200);
  });

  it("joins base and key with one slash and describes the password rule", async () => {
    const m = await fresh();
    expect(m.shortUrl("https://s.example/", "abc")).toBe("https://s.example/abc");
    expect(m.shortUrl("http://localhost:8080/go", "abc")).toBe("http://localhost:8080/go/abc");
    expect(m.passwordHint()).toBe("At least 10 characters, with a digit or symbol");
    expect(m.passwordHint({ passwordMinLength: 8, passwordRequireMixed: false })).toBe("At least 8 characters");
  });
});
