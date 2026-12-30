// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";
import type { Passthrough } from "../lib/utm";
import { UtmBuilder } from "./UtmBuilder";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement | null = null;
let root: Root | null = null;
afterEach(() => { act(() => root?.unmount()); host?.remove(); host = null; root = null; });

function render(p: { target: string; passthrough?: Passthrough; orgDefault?: boolean | null; editTarget?: boolean; usedTargets?: string[] }) {
  const onTarget = vi.fn();
  const onPassthrough = vi.fn();
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
  act(() => root!.render(
    <UtmBuilder target={p.target} onTarget={onTarget} passthrough={p.passthrough ?? "inherit"} onPassthrough={onPassthrough}
      orgDefault={p.orgDefault === undefined ? null : p.orgDefault} editTarget={p.editTarget ?? true} shortLink="https://s.example/k" usedTargets={p.usedTargets} />,
  ));
  return { onTarget, onPassthrough };
}

const inputs = () => [...host!.querySelectorAll("input")] as HTMLInputElement[];
const dest = () => host!.querySelector(".utm-dest")?.textContent;
function type(input: HTMLInputElement, value: string) {
  const set = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!;
  act(() => { set.call(input, value); input.dispatchEvent(new Event("input", { bubbles: true })); });
}

it("reads the UTM fields from the target and writes edits back into it", () => {
  const { onTarget } = render({ target: "https://a.example/p?utm_source=fb&x=1#h" });
  const [url, source, medium] = inputs();
  expect(url.value).toBe("https://a.example/p?utm_source=fb&x=1#h");
  expect(source.value).toBe("fb");
  expect(medium.value).toBe("");
  type(medium, "cpc");
  expect(onTarget).toHaveBeenLastCalledWith("https://a.example/p?utm_source=fb&x=1&utm_medium=cpc#h");
  type(source, "");
  expect(onTarget).toHaveBeenLastCalledWith("https://a.example/p?x=1#h");
  type(url, "https://b.example");
  expect(onTarget).toHaveBeenLastCalledWith("https://b.example");
});

it("disables the fields and explains why for a non-web target", () => {
  render({ target: "mailto:a@b.example" });
  expect(inputs().slice(1).every((i) => i.disabled)).toBe(true);
  expect(host!.textContent).toContain("UTM tags can be added only to an http(s) destination.");
});

it("labels the inherit option by the org default and reports a change", () => {
  const { onPassthrough } = render({ target: "https://a.example", orgDefault: true });
  const sel = host!.querySelector("select")!;
  expect(sel.options[0].textContent).toBe("Organization default (on)");
  act(() => { sel.value = "off"; sel.dispatchEvent(new Event("change", { bubbles: true })); });
  expect(onPassthrough).toHaveBeenCalledWith("off");
});

it("previews the landing URL only when passthrough is effective", () => {
  render({ target: "https://a.example/?utm_medium=email", passthrough: "on" });
  expect(dest()).toBe("https://a.example/?utm_medium=email&utm_source=newsletter");
  act(() => root!.unmount()); host!.remove();
  render({ target: "https://a.example/", passthrough: "inherit", orgDefault: false });
  expect(dest()).toBe("https://a.example/");
  expect(host!.querySelector("select")!.options[0].textContent).toBe("Organization default (off)");
});

it("warns about signed targets", () => {
  render({ target: "https://b.example/k?X-Amz-Signature=1", passthrough: "on" });
  expect(dest()).toBe("https://b.example/k?X-Amz-Signature=1");
  expect(host!.textContent).toContain("signed URL");
});

it("shows only the passthrough setting without editTarget", () => {
  render({ target: "https://a.example", editTarget: false });
  expect(inputs()).toHaveLength(0);
  expect(host!.querySelector("select")!.options[0].textContent).toBe("Organization default");
});

it("suggests values the org already uses", () => {
  render({ target: "https://a.example", usedTargets: ["https://x.example/?utm_source=partnerco"] });
  const source = inputs()[1];
  act(() => { source.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowDown", bubbles: true })); });
  expect(host!.querySelector("li[role=option]")?.textContent).toBe("partnerco");
});
