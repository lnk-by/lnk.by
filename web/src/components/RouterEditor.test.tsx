// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeAll, beforeEach, expect, it, vi } from "vitest";

const api = {
  listShortURLs: vi.fn(),
  getRouter: vi.fn(),
  createRouter: vi.fn(),
  updateRouter: vi.fn(),
};
vi.mock("../api/client", () => ({ api }));
vi.mock("../lib/tours", () => ({ maybeStartTour: () => undefined }));
vi.mock("../lib/struggle", () => ({ report: vi.fn() }));
vi.mock("../lib/useUsage", () => ({ useUsage: () => null }));
vi.mock("./UsageMeter", () => ({ UsageMeter: () => null }));
vi.mock("./LimitNudge", () => ({ LimitNudge: () => null }));

const { RouterEditor } = await import("./RouterEditor");

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
beforeAll(() => { Element.prototype.scrollIntoView ??= function () {}; });

let host: HTMLDivElement | null = null;
let root: Root | null = null;
beforeEach(() => {
  Object.values(api).forEach((f) => f.mockReset());
  api.listShortURLs.mockResolvedValue([{ key: "a", target: "https://a.example" }, { key: "b", target: "https://b.example" }]);
  api.createRouter.mockResolvedValue({ id: "r-new" });
  api.updateRouter.mockResolvedValue({});
});
afterEach(() => { act(() => root?.unmount()); host?.remove(); host = null; root = null; });

async function render(mode: "pick" | "auto", routerId: string | null = null) {
  const attach = vi.fn().mockResolvedValue(undefined);
  const onClose = vi.fn();
  const onSaved = vi.fn();
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
  await act(async () => {
    root!.render(
      <MemoryRouter future={{ v7_startTransition: true, v7_relativeSplatPath: true }}>
        <RouterEditor title="T" subtitle="S" name="" mode={mode} routerId={routerId} entryTarget="https://own.example" attach={attach} onClose={onClose} onSaved={onSaved} />
      </MemoryRouter>,
    );
  });
  return { attach, onClose, onSaved };
}

const btn = (text: string) => [...host!.querySelectorAll("button")].find((b) => b.textContent === text)!;
const branches = () => [...host!.querySelectorAll(".branch")];
function setValue(el: HTMLInputElement | HTMLSelectElement, value: string) {
  Object.getOwnPropertyDescriptor(Object.getPrototypeOf(el), "value")!.set!.call(el, value);
  act(() => { el.dispatchEvent(new Event(el instanceof HTMLSelectElement ? "change" : "input", { bubbles: true })); });
}
const targetSel = (i: number) => branches()[i].querySelector(".link-row select") as HTMLSelectElement;
const save = () => act(async () => { btn("Save").click(); });

it("creates a link-hub router, attaches it and requires labels", async () => {
  const { attach, onSaved, onClose } = await render("pick");
  expect(host!.textContent).toContain("No links yet");
  act(() => btn("+ Add link").click());
  setValue(targetSel(0), "a");
  await save();
  expect(host!.querySelector(".err")!.textContent).toBe("Give every button a label.");
  expect(api.createRouter).not.toHaveBeenCalled();
  setValue(branches()[0].querySelector("input")!, "  Shop ");
  act(() => btn("+ Add link").click()); // an empty row is dropped on save
  await save();
  expect(api.createRouter).toHaveBeenCalledWith({
    name: "Links", mode: "pick", defaultTargetKey: null,
    branches: [{ label: "Shop", targetKey: "a", conditionCel: null, conditionUi: undefined }],
  });
  expect(attach).toHaveBeenCalledWith("r-new");
  expect(onSaved).toHaveBeenCalledWith("r-new");
  expect(onClose).toHaveBeenCalled();
});

it("loads an existing router's branches, reorders and removes rows, and updates it", async () => {
  api.getRouter.mockResolvedValue({
    id: "r1",
    branches: [
      { label: "", targetKey: "a", conditionCel: 'os == "ios"' },
      { label: "", targetKey: "b", conditionCel: "x", conditionUi: { kind: "branch", v: 1, attrCel: 'device == "mobile"', schedule: null, split: null } },
      { label: "", targetKey: "a", conditionCel: "y", conditionUi: { kind: "schedule", v: 1, zone: null, visitorZone: false, days: [1], time: null, months: null, dates: null } },
    ],
  });
  await render("auto", "r1");
  expect(branches()).toHaveLength(3);
  expect(host!.textContent).toContain("https://own.example");
  expect(host!.querySelector("a")!.getAttribute("href")).toBe("/analytics/flows/router/r1");
  act(() => (branches()[1].querySelector("button[aria-label='Move up']") as HTMLButtonElement).click());
  act(() => (branches()[2].querySelector("button[aria-label='Remove']") as HTMLButtonElement).click());
  await save();
  expect(api.updateRouter).toHaveBeenCalledTimes(1);
  const [id, body] = api.updateRouter.mock.calls[0];
  expect(id).toBe("r1");
  expect(body.name).toBe("Smart route");
  expect(body.branches).toEqual([
    { label: "", targetKey: "b", conditionCel: 'device == "mobile"', conditionUi: undefined },
    { label: "", targetKey: "a", conditionCel: 'os == "ios"', conditionUi: undefined },
  ]);
});

it("ANDs a schedule with the attribute condition, each part parenthesised", async () => {
  api.getRouter.mockResolvedValue({ id: "r1", branches: [{ label: "", targetKey: "a", conditionCel: 'os == "ios" || os == "android"' }] });
  await render("auto", "r1");
  act(() => btn("+ Add schedule (time limit)").click());
  const day = branches()[0].querySelectorAll("button.sched-day")[1] as HTMLButtonElement;
  act(() => day.click());
  const zone = branches()[0].querySelector(".sched select") as HTMLSelectElement;
  setValue(zone, "UTC");
  await save();
  const b = api.updateRouter.mock.calls[0][1].branches[0];
  expect(b.conditionCel).toBe('(os == "ios" || os == "android") && (now.getDayOfWeek("UTC") in [1])');
  expect(b.conditionUi).toMatchObject({ kind: "branch", attrCel: 'os == "ios" || os == "android"', schedule: { days: [1], zone: "UTC" }, split: null });
});

it("splits traffic: even shares, cumulative rnd conditions, and a >100% guard", async () => {
  await render("auto");
  act(() => btn("+ Add rule").click());
  act(() => btn("+ Add rule").click());
  setValue(targetSel(0), "a");
  setValue(targetSel(1), "b");
  act(() => btn("⚖ Split traffic (A/B)").click());
  const shares = () => [...host!.querySelectorAll("input[type=number]")] as HTMLInputElement[];
  expect(shares().map((s) => s.value)).toEqual(["33", "33"]);
  expect(host!.querySelector(".split-summary")!.textContent).toContain("66% split; the remaining 34%");
  setValue(shares()[0], "80");
  expect(host!.querySelector(".split-summary .err")!.textContent).toContain("more than 100%");
  await save();
  expect(host!.querySelector(".links-body > .err")!.textContent).toBe("The traffic shares add up to more than 100%.");
  setValue(shares()[0], "30");
  setValue(shares()[1], "150"); // clamped to 100
  expect(shares()[1].value).toBe("100");
  setValue(shares()[1], "20");
  await save();
  const branchesSent = api.createRouter.mock.calls[0][0].branches;
  expect(branchesSent.map((b: { conditionCel: string }) => b.conditionCel)).toEqual(["rnd < 0.3", "rnd < 0.5"]);
  expect(branchesSent[0].conditionUi).toMatchObject({ kind: "branch", split: 30, schedule: null });
});

it("stops splitting and drops the shares", async () => {
  await render("auto");
  act(() => btn("+ Add rule").click());
  act(() => btn("⚖ Split traffic (A/B)").click());
  expect(host!.querySelectorAll("input[type=number]")).toHaveLength(1);
  act(() => btn("Stop splitting traffic").click());
  expect(host!.querySelectorAll("input[type=number]")).toHaveLength(0);
});

it("shows load and save errors, and closes on Escape or Cancel", async () => {
  api.listShortURLs.mockRejectedValue(new Error("offline"));
  const { onClose } = await render("pick");
  expect(host!.querySelector(".err")!.textContent).toBe("offline");
  act(() => { window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" })); });
  expect(onClose).toHaveBeenCalledTimes(1);
  act(() => btn("Cancel").click());
  expect(onClose).toHaveBeenCalledTimes(2);
});

it("keeps the dialog open with the error when saving fails", async () => {
  api.createRouter.mockRejectedValue(new Error("limit reached"));
  const { onClose } = await render("auto");
  await save();
  expect(host!.querySelector(".err")!.textContent).toBe("limit reached");
  expect(onClose).not.toHaveBeenCalled();
});
