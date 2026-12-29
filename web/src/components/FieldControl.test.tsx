// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { TemplateField } from "../api/types";

const api = { uploadImage: vi.fn(), uploadDocument: vi.fn() };
vi.mock("../api/client", () => ({ api }));
const { FieldControl, serverLabel, serverLabels } = await import("./FieldControl");

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement | null = null;
let root: Root | null = null;
beforeEach(() => Object.values(api).forEach((f) => f.mockReset()));
afterEach(() => { act(() => root?.unmount()); host?.remove(); host = null; root = null; });

function render(field: Partial<TemplateField> & { type: TemplateField["type"] }, value = "", extra: { placeholder?: string; keepPdf?: boolean; idPrefix?: string } = {}) {
  const onChange = vi.fn();
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
  act(() => root!.render(<FieldControl field={{ key: "k", label: "L", ...field }} value={value} onChange={onChange} {...extra} />));
  return { onChange };
}
function setValue(el: HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement, value: string) {
  Object.getOwnPropertyDescriptor(Object.getPrototypeOf(el), "value")!.set!.call(el, value);
  act(() => { el.dispatchEvent(new Event(el instanceof HTMLSelectElement ? "change" : "input", { bubbles: true })); });
}
async function pickFile(input: HTMLInputElement, file: File) {
  Object.defineProperty(input, "files", { value: [file], configurable: true });
  await act(async () => { input.dispatchEvent(new Event("change", { bubbles: true })); });
}

it("renders text-like inputs with their type, direction and id", () => {
  const { onChange } = render({ type: "url" }, "https://a", { idPrefix: "items0" });
  const input = host!.querySelector("input")!;
  expect(input.type).toBe("url");
  expect(input.dir).toBe("ltr");
  expect(input.id).toBe("fld-items0-k");
  setValue(input, "https://b");
  expect(onChange).toHaveBeenCalledWith("https://b");
});

it("keeps request headers left-to-right in a textarea", () => {
  const { onChange } = render({ type: "textarea", key: "headers" }, "A: 1", { placeholder: "p" });
  const ta = host!.querySelector("textarea")!;
  expect(ta.dir).toBe("ltr");
  setValue(ta, "B: 2");
  expect(onChange).toHaveBeenCalledWith("B: 2");
});

it("color: falls back to a default swatch for invalid values; both inputs report", () => {
  const { onChange } = render({ type: "color" }, "red");
  const [swatch, text] = [...host!.querySelectorAll("input")] as HTMLInputElement[];
  expect(swatch.value).toBe("#1b35e0");
  expect(text.value).toBe("red");
  setValue(text, "#00ff00");
  expect(onChange).toHaveBeenCalledWith("#00ff00");
});

it("checkbox stores on/off", () => {
  const { onChange } = render({ type: "checkbox" }, "on");
  const cb = host!.querySelector("input")!;
  expect(cb.checked).toBe(true);
  act(() => cb.click());
  expect(onChange).toHaveBeenCalledWith("off");
});

it("select shows a blank option only for an unknown value and translates labels", () => {
  const { onChange } = render({ type: "select", options: ["text", "radio"] }, "");
  const sel = host!.querySelector("select")!;
  expect([...sel.options].map((o) => o.value)).toEqual(["", "text", "radio"]);
  setValue(sel, "radio");
  expect(onChange).toHaveBeenCalledWith("radio");
  act(() => root!.unmount()); host!.remove();
  render({ type: "select", options: ["text", "radio"] }, "text");
  expect([...host!.querySelector("select")!.options].map((o) => o.value)).toEqual(["text", "radio"]);
});

it("language offers page languages", () => {
  render({ type: "language" }, "");
  const values = [...host!.querySelectorAll("option")].map((o) => o.value);
  expect(values[0]).toBe("");
  expect(values).toContain("he");
});

it("number is a non-negative ltr input", () => {
  render({ type: "number" }, "3");
  const input = host!.querySelector("input")!;
  expect(input.type).toBe("number");
  expect(input.min).toBe("0");
});

it("image: uploads a picked file and reports its path, or shows the error", async () => {
  api.uploadImage.mockResolvedValue({ path: "/img/x.png" });
  const { onChange } = render({ type: "image" }, "");
  expect(host!.textContent).toContain("Upload image");
  const input = host!.querySelector("input[type=file]") as HTMLInputElement;
  const file = new File(["x"], "x.png", { type: "image/png" });
  await pickFile(input, file);
  expect(api.uploadImage).toHaveBeenCalledWith(file, expect.any(Function));
  expect(onChange).toHaveBeenCalledWith("/img/x.png");
  api.uploadImage.mockRejectedValue(new Error("too big"));
  await pickFile(input, file);
  expect(host!.querySelector(".err")!.textContent).toBe("too big");
});

it("image: shows the current picture and offers to replace it", () => {
  render({ type: "image" }, "/img/a.png");
  expect(host!.querySelector("img")!.getAttribute("src")).toBe("/img/a.png");
  expect(host!.textContent).toContain("Replace image");
});

const doc = JSON.stringify({ base: "/docs/d/", name: "brochure.pdf", bytes: 4096, widths: [400], pages: [{ w: 1, h: 1 }, { w: 1, h: 1 }], noDownload: true });

it("document: describes the uploaded PDF, warns about a missing download copy, and removes it", () => {
  const { onChange } = render({ type: "document" }, doc, { keepPdf: true });
  expect(host!.textContent).toContain("brochure.pdf");
  expect(host!.textContent).toContain("2 pages · 4 KB");
  expect(host!.querySelector("img")!.getAttribute("src")).toBe("/docs/d/p1-400.jpg");
  expect(host!.textContent).toContain("uploaded without a downloadable copy");
  act(() => [...host!.querySelectorAll("button")].find((b) => b.textContent === "Remove")!.click());
  expect(onChange).toHaveBeenCalledWith("");
});

it("document: falls back to the default language's PDF and uploads with keepPdf", async () => {
  api.uploadDocument.mockResolvedValue({ document: "{new}", pages: 1 });
  const { onChange } = render({ type: "document" }, "not json", { placeholder: doc, keepPdf: true });
  expect(host!.textContent).toContain("Shows the default language's PDF (brochure.pdf)");
  const file = new File(["%PDF"], "b.pdf", { type: "application/pdf" });
  await pickFile(host!.querySelector("input[type=file]") as HTMLInputElement, file);
  expect(api.uploadDocument).toHaveBeenCalledWith(file, true, expect.any(Function));
  expect(onChange).toHaveBeenCalledWith("{new}");
  api.uploadDocument.mockRejectedValue(new Error("bad pdf"));
  await pickFile(host!.querySelector("input[type=file]") as HTMLInputElement, file);
  expect(host!.querySelector(".err")!.textContent).toBe("bad pdf");
});

it("translates server labels", () => {
  expect(serverLabel("Headline")).toBe("Headline");
  expect(serverLabels()).toContain("Visit card");
});
