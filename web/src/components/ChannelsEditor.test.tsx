// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";
import type { Channel } from "../api/types";
import { channelValue, ChannelsEditor, DEFAULT_PHONE_ACTIONS, newChannel } from "./ChannelsEditor";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement | null = null;
let root: Root | null = null;
afterEach(() => { act(() => root?.unmount()); host?.remove(); host = null; root = null; });

function render(channels: Channel[], lang?: string, openItem: number | null = 0) {
  const h = { setOpenItem: vi.fn(), onPatch: vi.fn(), onOp: vi.fn(), onHighlight: vi.fn() };
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
  act(() => root!.render(<ChannelsEditor list="channels" channels={channels} lang={lang} openItem={openItem} {...h} />));
  return h;
}
function setValue(el: HTMLInputElement | HTMLSelectElement, value: string) {
  Object.getOwnPropertyDescriptor(Object.getPrototypeOf(el), "value")!.set!.call(el, value);
  act(() => { el.dispatchEvent(new Event(el instanceof HTMLSelectElement ? "change" : "input", { bubbles: true })); });
}

it("strips pasted addresses down to the username", () => {
  expect(channelValue("linkedin", "https://www.linkedin.com/in/jane-doe/")).toBe("jane-doe");
  expect(channelValue("linkedin", "linkedin.com/in/jane")).toBe("jane");
  expect(channelValue("telegram", "https://t.me/jdoe")).toBe("jdoe");
  expect(channelValue("telegram", "@jdoe")).toBe("jdoe");
  expect(channelValue("email", "a@b.example")).toBe("a@b.example");
  expect(channelValue("website", "https://t.me/x")).toBe("https://t.me/x");
});

it("makes new channels, phones with default actions", () => {
  expect(newChannel()).toEqual({ type: "phone", value: "", enabled: true, actions: DEFAULT_PHONE_ACTIONS });
  expect(newChannel("email")).toEqual({ type: "email", value: "", enabled: true });
});

it("toggles phone actions and visibility", () => {
  const h = render([{ type: "phone", value: "+1 555", enabled: true, actions: ["call", "sms"] }]);
  const chips = [...host!.querySelectorAll(".ch-act-chip")] as HTMLButtonElement[];
  expect(chips.filter((c) => c.getAttribute("aria-pressed") === "true").map((c) => c.textContent)).toEqual(["📞 Call", "💬 SMS"]);
  act(() => chips[0].click());
  expect(h.onPatch).toHaveBeenLastCalledWith(0, { actions: ["sms"] });
  act(() => chips[2].click());
  expect(h.onPatch).toHaveBeenLastCalledWith(0, { actions: ["call", "sms", "whatsapp"] });
  act(() => (host!.querySelector("input[type=checkbox]") as HTMLInputElement).click());
  expect(h.onPatch).toHaveBeenLastCalledWith(0, { enabled: false });
});

it("changes the type, giving a phone its default actions", () => {
  const h = render([{ type: "email", value: "", enabled: true }]);
  const sel = host!.querySelector("select")!;
  setValue(sel, "phone");
  expect(h.onPatch).toHaveBeenLastCalledWith(0, { type: "phone", actions: DEFAULT_PHONE_ACTIONS });
  setValue(sel, "telegram");
  expect(h.onPatch).toHaveBeenLastCalledWith(0, { type: "telegram" });
});

it("edits the value through channelValue and shows the prefix and hint", () => {
  const h = render([{ type: "telegram", value: "", enabled: true }]);
  expect(host!.querySelector(".ch-prefix")!.textContent).toBe("https://t.me/");
  expect(host!.querySelector(".ch-hint")!.textContent).toBe("without the @");
  const value = host!.querySelector("input[aria-label='Telegram']") as HTMLInputElement;
  setValue(value, "@me");
  expect(h.onPatch).toHaveBeenLastCalledWith(0, { value: "me" });
  act(() => { value.dispatchEvent(new FocusEvent("focusin", { bubbles: true })); });
  expect(h.onHighlight).toHaveBeenLastCalledWith({ list: "channels", index: 0, field: "value" });
  const label = host!.querySelector("input[aria-label='Label']") as HTMLInputElement;
  setValue(label, "Work");
  expect(h.onPatch).toHaveBeenLastCalledWith(0, { label: "Work" });
});

it("summarizes channels, dimming hidden ones; empty state and add", () => {
  const h = render([{ type: "email", value: "a@b.example", enabled: false }, { type: "website", value: "", enabled: true }], undefined, null);
  const sums = [...host!.querySelectorAll(".pitem-sum")];
  expect(sums[0].textContent).toBe("📧 a@b.example");
  expect(sums[0].querySelector(".muted")).not.toBeNull();
  expect(sums[1].textContent).toBe("🔗 Website / link");
  act(() => [...host!.querySelectorAll("button")].find((b) => b.textContent === "+ Add channel")!.click());
  expect(h.onOp).toHaveBeenCalledWith("add", 2);
  act(() => root!.unmount()); host!.remove();
  render([]);
  expect(host!.textContent).toContain("No channels yet");
});

it("translates only labels into label@lang", () => {
  const h = render([{ type: "website", value: "https://x", enabled: true, label: "Site" } as Channel], "he");
  expect(host!.querySelector("select")).toBeNull();
  const inputs = [...host!.querySelectorAll(".pitem-body input")] as HTMLInputElement[];
  expect(inputs).toHaveLength(1);
  expect(inputs[0].placeholder).toBe("Site");
  setValue(inputs[0], "אתר");
  expect(h.onPatch).toHaveBeenCalledWith(0, { "label@he": "אתר" });
});
