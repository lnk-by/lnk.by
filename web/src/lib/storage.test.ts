import { describe, expect, it } from "vitest";
import { formatBytes, formatQuotaMb } from "./storage";

describe("storage sizes", () => {
  it("formats bytes like the server", () => {
    expect(formatBytes(900)).toBe("900 bytes");
    expect(formatBytes(350 * 1024)).toBe("350 KB");
    expect(formatBytes(1.5 * 1024 * 1024)).toBe("1.5 MB");
    expect(formatBytes(22 * 1024 * 1024)).toBe("22 MB");
    expect(formatBytes(1 << 30)).toBe("1.0 GB");
  });
  it("formats quotas", () => {
    expect(formatQuotaMb(100)).toBe("100 MB");
    expect(formatQuotaMb(1024)).toBe("1 GB");
    expect(formatQuotaMb(1536)).toBe("1.5 GB");
    expect(formatQuotaMb(-1)).toBe("unlimited");
  });
});
