import { describe, expect, it } from "vitest";
import { avatarColor, initials } from "./avatar";

describe("initials", () => {
  it("uses the first and last word of a name", () => {
    expect(initials("ada king lovelace")).toBe("AL");
    expect(initials("  Plato ")).toBe("PL");
    expect(initials("")).toBe("?");
    expect(initials("   ")).toBe("?");
  });
  it("splits an email's local part on separators", () => {
    expect(initials("john.smith@x.example")).toBe("JS");
    expect(initials("jane_doe+tag@x.example")).toBe("JD");
    expect(initials("admin@x.example")).toBe("AD");
  });
});

describe("avatarColor", () => {
  it("is stable per seed and a valid hsl", () => {
    expect(avatarColor("a@x.example")).toBe(avatarColor("a@x.example"));
    expect(avatarColor("a@x.example")).toMatch(/^hsl\(\d{1,3} 52% 42%\)$/);
    expect(avatarColor("")).toBe("hsl(0 52% 42%)");
    const hues = new Set(["a", "b", "c", "d", "e"].map(avatarColor));
    expect(hues.size).toBeGreaterThan(1);
  });
});
