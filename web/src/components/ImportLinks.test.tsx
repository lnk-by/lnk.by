// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const api = { importShortURLs: vi.fn(), importTemplateUrl: () => "/api/shorturls/import/template" };
vi.mock("../api/client", () => ({ api }));
const { ImportLinks } = await import("./ImportLinks");

let host: HTMLDivElement | null = null;
const flush = () => act(async () => { await new Promise((r) => setTimeout(r, 0)); });
const click = (el: Element | null | undefined) => act(() => { (el as HTMLElement).click(); });
const btn = (text: string) => [...host!.querySelectorAll("button")].find((b) => b.textContent === text)!;
function type(el: Element, value: string) {
  act(() => {
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(el, value);
    el.dispatchEvent(new Event("input", { bubbles: true }));
  });
}
// jsdom's File has no text(): pass a file-like object with one.
const fileLike = (name: string, content: string, size = content.length) => ({ name, size, text: async () => content }) as unknown as File;
async function pick(file: File) {
  const input = host!.querySelector<HTMLInputElement>("input[type=file]")!;
  Object.defineProperty(input, "files", { configurable: true, value: [file] });
  await act(async () => { input.dispatchEvent(new Event("change", { bubbles: true })); });
  await flush();
}

const row = (over: object) => ({ row: 2, status: "ok", target: "https://a.example", ...over });
const report = (dryRun: boolean, rows: object[], over: object = {}) => ({
  dryRun, total: rows.length, ok: 0, created: 0, exists: 0, failed: 0, warnings: [], rows, ...over,
});

function open(props: Partial<React.ComponentProps<typeof ImportLinks>> = {}) {
  host = document.createElement("div");
  document.body.appendChild(host);
  act(() => createRoot(host!).render(
    <ImportLinks campaignId="c1" campaignName="Spring" onClose={() => {}} onImported={() => {}} {...props} />,
  ));
}

beforeEach(() => api.importShortURLs.mockReset());
afterEach(() => { host?.remove(); host = null; vi.restoreAllMocks(); });

describe("ImportLinks", () => {
  it("checks pasted rows, then imports the ready ones into the campaign", async () => {
    const onImported = vi.fn();
    api.importShortURLs
      .mockResolvedValueOnce(report(true, [row({}), row({ row: 3, status: "error", code: "key_taken", reason: "key x exists", key: "x" }), row({ row: 4, status: "exists" })], { ok: 1, exists: 1, failed: 1, warnings: ["column foo ignored"] }))
      .mockResolvedValueOnce(report(false, [row({ status: "created", shortUrl: "https://s.example/ab" })], { created: 1 }));
    open({ onImported });
    expect(host!.textContent).toContain("Rows without a campaign join “Spring”.");
    expect(btn("Check rows").disabled).toBe(true);
    type(host!.querySelector("textarea")!, "target\nhttps://a.example\n");
    click(btn("Check rows"));
    await flush();
    expect(api.importShortURLs).toHaveBeenLastCalledWith("target\nhttps://a.example\n", { dryRun: true, campaignId: "c1" });
    expect(host!.querySelector(".import-summary")?.textContent).toBe("1 ready, 1 already exist, 1 with errors");
    expect(host!.querySelector(".import-warning")?.textContent).toBe("⚠ column foo ignored");
    expect([...host!.querySelectorAll(".import-status")].map((s) => s.textContent)).toEqual(["Ready", "Code already taken", "Already exists"]);
    expect(host!.querySelector(".import-reason")?.textContent).toBe("key x exists");
    expect(host!.textContent).toContain("(generated)");
    click(btn("Import 1 links"));
    await flush();
    expect(api.importShortURLs).toHaveBeenLastCalledWith(expect.any(String), { dryRun: false, campaignId: "c1" });
    expect(onImported).toHaveBeenCalledOnce();
    expect(host!.querySelector(".import-summary")?.textContent).toBe("1 created, 0 already existed, 0 failed");
    expect(host!.querySelector("a[href='https://s.example/ab']")).not.toBeNull();
  });

  it("goes back to edit the rows, and disables Import with nothing ready", async () => {
    api.importShortURLs.mockResolvedValue(report(true, [row({ status: "error", code: "invalid_url" })], { failed: 1 }));
    open();
    type(host!.querySelector("textarea")!, "x");
    click(btn("Check rows"));
    await flush();
    expect(host!.querySelector(".import-status")?.textContent).toBe("Invalid URL");
    expect(btn("Import 0 links").disabled).toBe(true);
    click(btn("Edit rows"));
    expect((host!.querySelector("textarea") as HTMLTextAreaElement).value).toBe("x");
  });

  it("downloads the results as CSV, guarding against formulas", async () => {
    api.importShortURLs.mockResolvedValue(report(false, [
      row({ status: "created", target: "=HYPERLINK(\"x\")", key: "k,1", shortUrl: "https://s.example/k" }),
      row({ row: 3, status: "error", code: "blocked", reason: "+bad", target: "https://b.example" }),
    ], { created: 1, failed: 1 }));
    let blob: Blob | null = null;
    Object.assign(URL, { createObjectURL: (b: Blob) => { blob = b; return "blob:x"; }, revokeObjectURL: () => {} });
    vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => {});
    open({ campaignId: null });
    expect(host!.textContent).not.toContain("Rows without a campaign");
    type(host!.querySelector("textarea")!, "x");
    click(btn("Check rows"));
    await flush();
    expect(host!.textContent).toContain("Link previews are fetched in the background");
    click(btn("Download results"));
    // jsdom's Blob has no text(): read it the old way (its UTF-8 decoding drops the BOM)
    const text = await new Promise<string>((res) => { const r = new FileReader(); r.onload = () => res(r.result as string); r.readAsText(blob!); });
    expect(text.replace(/^\ufeff/, "").split("\r\n")).toEqual([
      "row,status,code,reason,target,key,shortUrl",
      `2,created,,,"'=HYPERLINK(""x"")","k,1",https://s.example/k`,
      "3,error,blocked,'+bad,https://b.example,,",
      "",
    ]);
  });

  it("reads a picked file, refuses one over 1 MiB, and shows a failed check", async () => {
    api.importShortURLs.mockRejectedValue(new Error("bad CSV header"));
    open();
    await pick(fileLike("links.csv", "target\nhttps://c.example\n"));
    expect((host!.querySelector("textarea") as HTMLTextAreaElement).value).toBe("target\nhttps://c.example\n");
    expect(host!.querySelector(".import-filename")?.textContent).toBe("links.csv");
    await pick(fileLike("big.csv", "x", (1 << 20) + 1));
    expect(host!.querySelector(".err")?.textContent).toBe("The file is larger than 1 MiB.");
    await pick({ name: "bad.csv", size: 1, text: () => Promise.reject(new Error("io")) } as unknown as File);
    expect(host!.querySelector(".err")?.textContent).toBe("Couldn't read the file.");
    click(btn("Check rows"));
    await flush();
    expect(host!.querySelector(".err")?.textContent).toBe("bad CSV header");
  });

  it("closes on Escape, the ✕ and the backdrop", () => {
    const onClose = vi.fn();
    open({ onClose });
    act(() => { document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true })); });
    click(host!.querySelector("[aria-label=Close]"));
    click(host!.querySelector(".modal-overlay"));
    expect(onClose.mock.calls.length).toBeGreaterThanOrEqual(2);
  });
});
