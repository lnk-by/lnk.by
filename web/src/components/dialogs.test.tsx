// @vitest-environment jsdom
// Confirm/prompt dialogs, the refund dialog, the export menu and the share row, with the API mocked.
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { AdminPayment } from "../api/types";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const api = { adminRefund: vi.fn(), statsExport: vi.fn() };
vi.mock("../api/client", () => ({ api }));

const { ConfirmProvider, useConfirm, usePrompt } = await import("./Confirm");
const RefundDialog = (await import("./RefundDialog")).default;
const { ExportMenu } = await import("./ExportMenu");
const { ShareButtons } = await import("./ShareButtons");

let host: HTMLDivElement | null = null;
function render(node: React.ReactNode) {
  host = document.createElement("div");
  document.body.appendChild(host);
  act(() => createRoot(host!).render(node));
  return host;
}
const flush = () => act(async () => { await new Promise((r) => setTimeout(r, 0)); });
const click = (el: Element | null | undefined) => act(() => { (el as HTMLElement).click(); });
const btn = (text: string) => [...host!.querySelectorAll("button")].find((b) => b.textContent === text);
const key = (k: string) => act(() => { window.dispatchEvent(new KeyboardEvent("keydown", { key: k })); });
// Sets a controlled input's value the way React notices.
function type(el: Element, value: string) {
  const proto = el instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
  act(() => {
    Object.getOwnPropertyDescriptor(proto, "value")!.set!.call(el, value);
    el.dispatchEvent(new Event("input", { bubbles: true }));
  });
}

beforeEach(() => Object.values(api).forEach((f) => f.mockReset()));
afterEach(() => { host?.remove(); host = null; vi.unstubAllGlobals(); });

describe("ConfirmProvider", () => {
  let confirm: ReturnType<typeof useConfirm>;
  let prompt: ReturnType<typeof usePrompt>;
  function Grab() {
    confirm = useConfirm();
    prompt = usePrompt();
    return null;
  }
  const mount = () => render(<ConfirmProvider><Grab /></ConfirmProvider>);

  it("resolves true on confirm, false on cancel, Escape or the backdrop; Enter confirms", async () => {
    mount();
    const outcomes: boolean[] = [];
    for (const how of ["ok", "cancel", "esc", "enter", "backdrop"]) {
      let p!: Promise<boolean>;
      act(() => { p = confirm({ title: "Delete?", body: "Gone for good", confirmLabel: "Delete", danger: true }); });
      expect(host!.querySelector("[role=alertdialog]")?.getAttribute("aria-label")).toBe("Delete?");
      expect(btn("Delete")?.className).toContain("btn-danger");
      if (how === "ok") click(btn("Delete"));
      if (how === "cancel") click(btn("Cancel"));
      if (how === "esc") key("Escape");
      if (how === "enter") key("Enter");
      if (how === "backdrop") click(host!.querySelector(".modal-overlay"));
      outcomes.push(await p);
      expect(host!.querySelector("[role=alertdialog]")).toBeNull();
    }
    expect(outcomes).toEqual([true, false, false, true, false]);
  });

  it("prompt returns the trimmed text, needs it when required, and null on cancel", async () => {
    mount();
    let p!: Promise<string | null>;
    act(() => { p = prompt({ title: "Reason", required: true, confirmLabel: "Block", defaultValue: "" }); });
    expect(btn("Block")?.hasAttribute("disabled")).toBe(true);
    type(host!.querySelector("textarea")!, "  spam  ");
    expect(btn("Block")?.hasAttribute("disabled")).toBe(false);
    click(btn("Block"));
    expect(await p).toBe("spam");

    act(() => { p = prompt({ title: "Note" }); });
    key("Escape");
    expect(await p).toBeNull();
    act(() => { p = prompt({ title: "Note", defaultValue: "x" }); });
    click(btn("Cancel"));
    expect(await p).toBeNull();
  });

  it("defaults to no-ops outside a provider", async () => {
    let c!: ReturnType<typeof useConfirm>;
    let pr!: ReturnType<typeof usePrompt>;
    function Bare() { c = useConfirm(); pr = usePrompt(); return null; }
    render(<Bare />);
    expect(await c({ title: "x" })).toBe(false);
    expect(await pr({ title: "x" })).toBeNull();
  });
});

describe("RefundDialog", () => {
  const payment = (over: Partial<AdminPayment> = {}) => ({
    id: "p1", kind: "renewal", planName: "Pro", org: { id: "o", name: "Acme" }, currency: "USD", minorDigits: 2,
    amountMinor: 2000, refundedMinor: 500, refundableMinor: 1500, ...over,
  }) as unknown as AdminPayment;

  it("refunds the rest with a reason, and sends one idempotency key per attempt", async () => {
    const onDone = vi.fn();
    api.adminRefund.mockRejectedValueOnce(new Error("provider down")).mockResolvedValueOnce({ ok: true });
    render(<RefundDialog payment={payment()} onDone={onDone} onClose={() => {}} />);
    expect(host!.textContent).toContain("already refunded: $5.00");
    expect(host!.textContent).toContain("The rest: $15.00");
    const submit = () => [...host!.querySelectorAll("button")].find((b) => b.textContent?.startsWith("Refund "))!;
    expect(submit().hasAttribute("disabled")).toBe(true); // no reason yet
    type(host!.querySelector("textarea")!, " duplicate charge ");
    click(submit());
    await flush();
    expect(host!.querySelector(".err")?.textContent).toBe("provider down");
    click(submit());
    await flush();
    const [a, b] = api.adminRefund.mock.calls;
    expect(a[0]).toBe("p1");
    expect(a[1]).toMatchObject({ amount: undefined, reason: "duplicate charge", cancel: false });
    expect(a[1].idempotencyKey).not.toBe(b[1].idempotencyKey);
    expect(onDone).toHaveBeenCalledWith({ ok: true });
  });

  it("validates a partial amount and offers cancelling the subscription", async () => {
    api.adminRefund.mockResolvedValue({});
    render(<RefundDialog payment={payment({ refundedMinor: 0, refundableMinor: 2000 })} onDone={() => {}} onClose={() => {}} />);
    expect(host!.textContent).toContain("Full refund: $20.00");
    click(host!.querySelectorAll("input[type=radio]")[1]);
    const amount = host!.querySelector("input.fld-input")!;
    type(amount, "abc");
    expect(host!.textContent).toContain("Enter an amount like 5.00.");
    type(amount, "25");
    expect(host!.textContent).toContain("At most $20.00 can be refunded.");
    type(amount, "7,5");
    type(host!.querySelector("textarea")!, "goodwill");
    click(host!.querySelector("input[type=checkbox]"));
    expect(host!.textContent).toContain("Acme moves to the Free plan now");
    const submit = btn("Refund $7.50 and cancel")!;
    click(submit);
    await flush();
    expect(api.adminRefund.mock.calls[0][1]).toMatchObject({ amount: 750, cancel: true, reason: "goodwill" });
  });
});

describe("ExportMenu", () => {
  const params = { from: "2026-01-01", to: "2026-01-31", tz: "UTC" };

  it("disables tables above the plan and downloads the chosen one", async () => {
    const createObjectURL = vi.fn(() => "blob:x");
    vi.stubGlobal("URL", Object.assign(URL, { createObjectURL, revokeObjectURL: vi.fn() }));
    const clicked = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => {});
    api.statsExport.mockResolvedValue({ blob: new Blob(["a"]), name: "daily.csv" });
    render(<ExportMenu params={params} level={2} />);
    click(host!.querySelector("button[aria-haspopup]"));
    const items = [...host!.querySelectorAll<HTMLButtonElement>("[role=menuitem]")];
    expect(items.map((b) => [b.textContent, b.disabled])).toEqual([
      ["Links", false], ["Clicks per day", false], ["Clicks per hour", true], ["Breakdowns", true],
      ["All tables (ZIP of CSV)", false], ["All tables (JSON)", false],
    ]);
    click(items[1]);
    await flush();
    expect(api.statsExport).toHaveBeenCalledWith(params, "csv", "daily");
    expect(clicked).toHaveBeenCalled();
    expect(host!.querySelector("[role=menu]")).toBeNull();
    clicked.mockRestore();
  });

  it("shows a failed export and closes on Escape or an outside click", async () => {
    api.statsExport.mockRejectedValue(new Error("Not included in your plan"));
    render(<ExportMenu params={params} level={3} />);
    const toggle = host!.querySelector("button[aria-haspopup]")!;
    click(toggle);
    act(() => { document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" })); });
    expect(host!.querySelector("[role=menu]")).toBeNull();
    click(toggle);
    act(() => { document.body.dispatchEvent(new MouseEvent("mousedown", { bubbles: true })); });
    expect(host!.querySelector("[role=menu]")).toBeNull();
    click(toggle);
    click(btn("All tables (JSON)"));
    await flush();
    expect(host!.querySelector("[role=alert]")?.textContent).toBe("Not included in your plan");
  });
});

describe("ShareButtons", () => {
  const content = { url: "https://s.example/k", subject: "Look", body: "See https://s.example/k" };
  const byLabel = (l: string) => host!.querySelector<HTMLElement>(`[aria-label="${l}"]`);

  it("opens each channel in a new tab and hides X for private shares", () => {
    const open = vi.fn();
    vi.stubGlobal("open", open);
    render(<ShareButtons content={content} social={false} />);
    expect(byLabel("Share on X")).toBeNull();
    expect(byLabel("More share options")).toBeNull();
    click(byLabel("Share via Telegram"));
    expect(open).toHaveBeenCalledWith("https://t.me/share/url?url=https%3A%2F%2Fs.example%2Fk&text=Look", "_blank", "noopener,noreferrer");
    click(byLabel("Share via Gmail"));
    click(byLabel("Share via Outlook"));
    click(byLabel("Share via WhatsApp"));
    expect(open).toHaveBeenCalledTimes(4);
    expect(byLabel("Share via email")?.getAttribute("href")).toMatch(/^mailto:\?subject=Look/);
  });

  it("copies the link and confirms", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal("navigator", Object.assign(Object.create(navigator), { clipboard: { writeText } }));
    render(<ShareButtons content={content} />);
    click(byLabel("Copy link"));
    await flush();
    expect(writeText).toHaveBeenCalledWith("https://s.example/k");
    expect(byLabel("Copy link")?.textContent).toBe("✓");
  });

  it("sends through the server and shows success or failure", async () => {
    const send = vi.fn().mockResolvedValueOnce(undefined).mockRejectedValueOnce(new Error("x"));
    render(<ShareButtons content={content} serverSend={send} />);
    const b = byLabel("Send email from the server")!;
    click(b);
    await flush();
    expect(b.textContent).toBe("✓");
    click(b);
    await flush();
    expect(b.textContent).toBe("!");
    expect(b.getAttribute("title")).toBe("Couldn't send — try again");
  });
});
