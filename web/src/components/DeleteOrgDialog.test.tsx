// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const api = { orgDeleteImpact: vi.fn(), moveOrgContent: vi.fn(), deleteOrganization: vi.fn() };
vi.mock("../api/client", () => ({ api }));
const { DeleteOrgDialog } = await import("./DeleteOrgDialog");

let host: HTMLDivElement | null = null;
const flush = () => act(async () => { await new Promise((r) => setTimeout(r, 0)); });
const click = (el: Element | null | undefined) => act(() => { (el as HTMLElement).click(); });
const btn = (text: string) => [...host!.querySelectorAll("button")].find((b) => b.textContent === text)!;
function set(el: Element, value: string) {
  const proto = el instanceof HTMLSelectElement ? HTMLSelectElement.prototype : HTMLInputElement.prototype;
  act(() => {
    Object.getOwnPropertyDescriptor(proto, "value")!.set!.call(el, value);
    el.dispatchEvent(new Event(el instanceof HTMLSelectElement ? "change" : "input", { bubbles: true }));
  });
}

const impact = (n: number) => ({
  content: { shortURLs: n, campaigns: n ? 1 : 0, landingPages: 0, routers: 0 },
  members: [{ customerId: "c1", name: "Ann", email: "a@x", stranded: false }, { customerId: "c2", name: "", email: "b@x", stranded: true }],
});

async function open(props: Partial<React.ComponentProps<typeof DeleteOrgDialog>> = {}) {
  host = document.createElement("div");
  document.body.appendChild(host);
  act(() => createRoot(host!).render(
    <DeleteOrgDialog org={{ id: "o1", name: "Acme" }} otherOrgs={[{ id: "o2", name: "Beta" }]} onClose={() => {}} onDone={() => {}} {...props} />,
  ));
  await flush();
}

beforeEach(() => Object.values(api).forEach((f) => f.mockReset()));
afterEach(() => { host?.remove(); host = null; });

describe("DeleteOrgDialog", () => {
  it("shows the blast radius and stranded members", async () => {
    api.orgDeleteImpact.mockResolvedValue(impact(5));
    await open();
    expect(host!.textContent).toContain("2 members will lose access:");
    expect(host!.textContent).toContain("Ann");
    expect(host!.textContent).toContain("b@x ⚠️");
    expect(host!.textContent).toContain("1 of them have no other organization");
    expect(host!.textContent).toContain("Move its 6 items to another organization");
  });

  it("deletes only after the confirmation box", async () => {
    api.orgDeleteImpact.mockResolvedValue(impact(0));
    api.deleteOrganization.mockResolvedValue({ newOrgId: "fresh" });
    const onDone = vi.fn();
    await open({ onDone });
    expect(host!.textContent).not.toContain("Keep the content instead?");
    expect(btn("Delete everything").disabled).toBe(true);
    click(host!.querySelector("input[type=checkbox]"));
    click(btn("Delete everything"));
    await flush();
    expect(api.deleteOrganization).toHaveBeenCalledWith("o1");
    expect(onDone).toHaveBeenCalledWith({ newOrgId: "fresh" });
  });

  it("moves the content to a new organization, then reloads the counts", async () => {
    api.orgDeleteImpact.mockResolvedValueOnce(impact(5)).mockResolvedValueOnce(impact(0));
    api.moveOrgContent.mockResolvedValue({});
    await open();
    expect(btn("Move content").disabled).toBe(true);
    set(host!.querySelector("select")!, "__new__");
    expect(btn("Move content").disabled).toBe(true); // a name is needed
    set(host!.querySelector("input.fld-input")!, "  Archive ");
    click(btn("Move content"));
    await flush();
    expect(api.moveOrgContent).toHaveBeenCalledWith("o1", { newOrgName: "Archive" });
    expect(api.orgDeleteImpact).toHaveBeenCalledTimes(2);
    expect(host!.textContent).not.toContain("Keep the content instead?");
  });

  it("moves to an existing organization and reports failures", async () => {
    api.orgDeleteImpact.mockResolvedValue(impact(2));
    api.moveOrgContent.mockRejectedValue(new Error("target full"));
    api.deleteOrganization.mockRejectedValue(new Error("forbidden"));
    await open();
    set(host!.querySelector("select")!, "o2");
    click(btn("Move content"));
    await flush();
    expect(api.moveOrgContent).toHaveBeenCalledWith("o1", { targetOrgId: "o2" });
    expect(host!.querySelector(".err")?.textContent).toBe("target full");
    click(host!.querySelector("input[type=checkbox]"));
    click(btn("Delete everything"));
    await flush();
    expect(host!.querySelector(".err")?.textContent).toBe("forbidden");
  });

  // (A failed impact load sets an error that is only rendered once the impact has loaded, so the dialog
  // keeps showing its spinner: reported, not asserted here.)
  it("closes from the backdrop", async () => {
    api.orgDeleteImpact.mockRejectedValue(new Error("boom"));
    const onClose = vi.fn();
    await open({ onClose });
    click(host!.querySelector(".modal-overlay"));
    expect(onClose).toHaveBeenCalled();
  });
});
