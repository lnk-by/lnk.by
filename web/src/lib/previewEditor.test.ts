// The in-place page editor (previewEditor) runs inside the preview iframe; here it runs against a jsdom
// document. jsdom has no layout, no pointer events and no contentEditable, so the test stubs what the
// editor relies on: PointerEvent, (set|release)PointerCapture, contentEditable / isContentEditable /
// innerText, getBoundingClientRect (a fixed column of items + the bin), scrollTo / scrollBy.
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { previewEditor, previewEditorScript, type PreviewCfg } from "./previewEditor";

// ---- jsdom stubs ----

type Rect = { left: number; top: number; width: number; height: number };
const rect = ({ left, top, width, height }: Rect): DOMRect =>
  ({ left, top, width, height, right: left + width, bottom: top + height, x: left, y: top, toJSON: () => ({}) }) as DOMRect;

// Items are a column: item i spans y = 100+60i … 140+60i, x = 0 … 300. The bin sits at 100…300 × 600…640.
const ITEM_TOP = 100;
const ITEM_STEP = 60;
const ITEM_H = 40;
const BIN = { left: 100, top: 600, width: 200, height: 40 };
const itemY = (i: number) => ITEM_TOP + ITEM_STEP * i + ITEM_H / 2; // an item's middle

const saved: Record<string, PropertyDescriptor | undefined> = {};
const proto = HTMLElement.prototype as unknown as Record<string, unknown>;
function stub(name: string, d: PropertyDescriptor) {
  saved[name] = Object.getOwnPropertyDescriptor(HTMLElement.prototype, name);
  Object.defineProperty(HTMLElement.prototype, name, { configurable: true, ...d });
}

class FakePointerEvent extends MouseEvent {
  pointerId: number;
  constructor(type: string, init: MouseEventInit & { pointerId?: number } = {}) {
    super(type, init);
    this.pointerId = init.pointerId ?? 1;
  }
}

beforeAll(() => {
  stub("contentEditable", {
    get(this: HTMLElement) {
      return this.getAttribute("contenteditable") ?? "inherit";
    },
    set(this: HTMLElement, v: string) {
      this.setAttribute("contenteditable", v);
    },
  });
  stub("isContentEditable", {
    get(this: HTMLElement) {
      return !!this.closest("[contenteditable]") && this.closest("[contenteditable]")!.getAttribute("contenteditable") === "true";
    },
  });
  stub("innerText", {
    get(this: HTMLElement) {
      return this.textContent ?? "";
    },
    set(this: HTMLElement, v: string) {
      this.textContent = v;
    },
  });
  stub("getBoundingClientRect", {
    value(this: HTMLElement) {
      if (this.classList.contains("lnkby-bin")) return rect(BIN);
      if (this.hasAttribute("data-list") && this.hasAttribute("data-index")) {
        const i = Number(this.getAttribute("data-index"));
        return rect({ left: 0, top: ITEM_TOP + ITEM_STEP * i, width: 300, height: ITEM_H });
      }
      return rect({ left: 0, top: 0, width: 0, height: 0 });
    },
  });
  stub("setPointerCapture", { value: vi.fn() });
  stub("releasePointerCapture", { value: vi.fn() });
  (globalThis as unknown as { PointerEvent: unknown }).PointerEvent = FakePointerEvent;
  window.scrollTo = vi.fn() as unknown as typeof window.scrollTo;
  window.scrollBy = vi.fn() as unknown as typeof window.scrollBy;
  // the editor calls them unqualified
  (globalThis as unknown as { scrollTo: unknown }).scrollTo = window.scrollTo;
  (globalThis as unknown as { scrollBy: unknown }).scrollBy = window.scrollBy;
});

afterAll(() => {
  for (const [name, d] of Object.entries(saved)) {
    if (d) Object.defineProperty(HTMLElement.prototype, name, d);
    else delete proto[name];
  }
});

// ---- per-test page + editor ----

// The editor adds listeners on document; remove them after each test so instances don't pile up.
let added: [string, EventListenerOrEventListenerObject, boolean | AddEventListenerOptions | undefined][] = [];
let messages: Record<string, unknown>[] = [];

const cfg = (over: Partial<PreviewCfg> = {}): PreviewCfg => ({
  translating: false,
  uiDir: "ltr",
  scrollY: 0,
  bottomInset: 0,
  focus: null,
  labels: {},
  multiline: [],
  lists: { links: { labels: { label: "Label" }, multiline: [], add: "+ Add link" } },
  types: [],
  urls: {},
  cats: null,
  str: {
    photo: "Photo", picture: "Picture", link: "Link", answerType: "Answer type", categories: "Categories",
    moveUp: "Up", moveDown: "Down", duplicate: "Duplicate", remove: "Remove", ok: "OK", choice: "Choice",
    newCategory: "New", rename: "Rename", delete: "Delete", noGroups: "None", addLink: "Add link",
    linkTitle: "Links", drag: "Drag", dropRemove: "Drop to remove", pdf: "Upload a PDF", dropPdf: "Drop the PDF",
  },
  ...over,
});

// Three items in a list; item 1 also carries a survey question's sample answer fields.
const PAGE = `
  <h1 data-field="title">Title</h1>
  <div data-list-box="links">
    <div data-list="links" data-index="0"><span data-item-field="label">A</span></div>
    <div data-list="links" data-index="1"><span data-item-field="label">B</span>
      <input class="sample" readonly><textarea class="sample" readonly></textarea><input class="sample" disabled>
      <input class="live">
    </div>
    <div data-list="links" data-index="2"><span data-item-field="label">C</span></div>
  </div>`;

function mount(over: Partial<PreviewCfg> = {}) {
  document.head.innerHTML = "";
  document.body.innerHTML = PAGE;
  previewEditor(cfg(over));
  messages = [];
}

const item = (i: number) => document.querySelector<HTMLElement>(`[data-list="links"][data-index="${i}"]`)!;
const ops = () => messages.filter((m) => m.type === "op");

function pointer(target: EventTarget, type: string, x: number, y: number, button = 0) {
  const e = new FakePointerEvent(type, { bubbles: true, cancelable: true, clientX: x, clientY: y, button, pointerId: 7 });
  target.dispatchEvent(e);
  return e;
}
const click = (target: Element) => target.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true }));
const key = (target: EventTarget, k: string) => target.dispatchEvent(new KeyboardEvent("keydown", { key: k, bubbles: true, cancelable: true }));

beforeEach(() => {
  added = [];
  const orig = document.addEventListener.bind(document);
  vi.spyOn(document, "addEventListener").mockImplementation((type: string, l: EventListenerOrEventListenerObject, o?: boolean | AddEventListenerOptions) => {
    added.push([type, l, o]);
    orig(type, l, o);
  });
  vi.spyOn(window, "postMessage").mockImplementation((m: unknown) => {
    messages.push((m as { lnkby: Record<string, unknown> }).lnkby);
  });
});

afterEach(() => {
  vi.restoreAllMocks();
  for (const [type, l, o] of added) document.removeEventListener(type, l, o);
  document.documentElement.className = "";
});

// ---- tests ----

describe("drag to reorder (item itself)", () => {
  it("treats a press that moves under 6px as a click, not a drag", () => {
    mount();
    pointer(item(0), "pointerdown", 50, itemY(0));
    pointer(document, "pointermove", 53, itemY(0) + 2); // 3+2 = 5 < 6
    expect(document.querySelector(".lnkby-bin")).toBeNull();
    expect(item(0).classList.contains("lnkby-dragging")).toBe(false);
    pointer(document, "pointerup", 53, itemY(0) + 2);
    click(item(0));
    expect(ops()).toEqual([]);
    expect(item(0).classList.contains("lnkby-sel")).toBe(true); // the click selected it
    expect(messages).toContainEqual({ type: "focus", list: "links", index: 0 });
  });

  it("starts a drag past 6px and moves the item where it is dropped", () => {
    mount();
    pointer(item(0), "pointerdown", 50, itemY(0));
    pointer(document, "pointermove", 50, itemY(0) + 10);
    expect(item(0).classList.contains("lnkby-dragging")).toBe(true);
    expect(document.documentElement.classList.contains("lnkby-grabbing")).toBe(true);
    expect(document.querySelector(".lnkby-bin")?.textContent).toBe("🗑 Drop to remove");
    // over the lower half of the last item: after it
    pointer(document, "pointermove", 50, itemY(2) + 10);
    const line = document.querySelector<HTMLElement>(".lnkby-drop")!;
    expect(line.style.display).toBe("block");
    pointer(document, "pointerup", 50, itemY(2) + 10);
    expect(ops()).toEqual([{ type: "op", op: "move", list: "links", index: 0, to: 2 }]);
    // cleaned up
    expect(document.querySelector(".lnkby-bin")).toBeNull();
    expect(document.querySelector(".lnkby-drop")).toBeNull();
    expect(item(0).classList.contains("lnkby-dragging")).toBe(false);
    expect(document.documentElement.classList.contains("lnkby-grabbing")).toBe(false);
  });

  it("moves an item up when dropped over the upper half of an earlier item", () => {
    mount();
    pointer(item(2), "pointerdown", 50, itemY(2));
    pointer(document, "pointermove", 50, itemY(0) - 10);
    pointer(document, "pointerup", 50, itemY(0) - 10);
    expect(ops()).toEqual([{ type: "op", op: "move", list: "links", index: 2, to: 0 }]);
  });

  it("does nothing when dropped back where it was", () => {
    mount();
    pointer(item(1), "pointerdown", 50, itemY(1));
    pointer(document, "pointermove", 50, itemY(1) - 15); // its own upper half
    expect(document.querySelector<HTMLElement>(".lnkby-drop")!.style.display).toBe("none");
    pointer(document, "pointermove", 50, itemY(0) + 15); // lower half of the one above = same spot
    pointer(document, "pointerup", 50, itemY(0) + 15);
    expect(ops()).toEqual([]);
  });

  it("removes the item when dropped on the bin", () => {
    mount();
    pointer(item(1), "pointerdown", 50, itemY(1));
    pointer(document, "pointermove", 50, itemY(1) + 20);
    pointer(document, "pointermove", BIN.left + 10, BIN.top + 10);
    expect(document.querySelector(".lnkby-bin")!.classList.contains("over")).toBe(true);
    pointer(document, "pointerup", BIN.left + 10, BIN.top + 10);
    expect(ops()).toEqual([{ type: "op", op: "remove", list: "links", index: 1 }]);
  });

  it("swallows the click that follows a drop (justDragged), then clicks work again", async () => {
    mount();
    pointer(item(0), "pointerdown", 50, itemY(0));
    pointer(document, "pointermove", 50, itemY(2) + 10);
    pointer(document, "pointerup", 50, itemY(2) + 10);
    messages = [];
    click(item(0));
    expect(messages).toEqual([]);
    expect(item(0).classList.contains("lnkby-sel")).toBe(false);
    await new Promise((r) => setTimeout(r, 0));
    click(item(0));
    expect(item(0).classList.contains("lnkby-sel")).toBe(true);
  });

  it("cancels on Escape without sending anything", () => {
    mount();
    pointer(item(0), "pointerdown", 50, itemY(0));
    pointer(document, "pointermove", 50, itemY(2) + 10);
    key(document, "Escape");
    expect(document.querySelector(".lnkby-bin")).toBeNull();
    pointer(document, "pointerup", 50, itemY(2) + 10);
    expect(ops()).toEqual([]);
  });

  it("does not start a drag from a text, a control, or with a non-primary button", () => {
    mount();
    const text = item(0).querySelector<HTMLElement>("[data-item-field]")!;
    pointer(text, "pointerdown", 50, itemY(0));
    pointer(document, "pointermove", 50, itemY(2));
    expect(document.querySelector(".lnkby-bin")).toBeNull();
    pointer(document, "pointerup", 50, itemY(2));

    pointer(item(1).querySelector(".live")!, "pointerdown", 50, itemY(1));
    pointer(document, "pointermove", 50, itemY(2));
    expect(document.querySelector(".lnkby-bin")).toBeNull();
    pointer(document, "pointerup", 50, itemY(2));

    pointer(item(0), "pointerdown", 50, itemY(0), 2);
    pointer(document, "pointermove", 50, itemY(2));
    expect(document.querySelector(".lnkby-bin")).toBeNull();
  });

  it("does not drag (or select) while translating", () => {
    mount({ translating: true });
    expect(document.querySelector(".lnkby-grip")).toBeNull(); // no toolbar either
    pointer(item(0), "pointerdown", 50, itemY(0));
    pointer(document, "pointermove", 50, itemY(2));
    expect(document.querySelector(".lnkby-bin")).toBeNull();
    pointer(document, "pointerup", 50, itemY(2));
    click(item(0));
    expect(item(0).classList.contains("lnkby-sel")).toBe(false);
  });
});

describe("drag by the grip", () => {
  it("starts at once on the grip and captures the pointer", () => {
    mount();
    const grip = item(0).querySelector<HTMLElement>(".lnkby-grip")!;
    pointer(grip, "pointerdown", 290, itemY(0));
    expect(document.querySelector(".lnkby-bin")).not.toBeNull();
    expect(grip.setPointerCapture).toHaveBeenCalledWith(7);
    pointer(document, "pointermove", 290, itemY(1) + 10);
    pointer(document, "pointerup", 290, itemY(1) + 10);
    expect(ops()).toEqual([{ type: "op", op: "move", list: "links", index: 0, to: 1 }]);
    expect(grip.releasePointerCapture).toHaveBeenCalledWith(7);
  });

  it("pointercancel ends the drag without a move", () => {
    mount();
    pointer(item(0).querySelector(".lnkby-grip")!, "pointerdown", 290, itemY(0));
    pointer(document, "pointermove", 290, itemY(2) + 10);
    pointer(document, "pointercancel", 290, itemY(2) + 10);
    expect(document.querySelector(".lnkby-bin")).toBeNull();
    pointer(document, "pointerup", 290, itemY(2) + 10);
    expect(ops()).toEqual([]);
  });
});

describe("readonly / disabled sample inputs", () => {
  it("are click-through (pointer-events:none) so a press on them lands on the item; live inputs are not", () => {
    mount();
    const [ro, roArea, dis] = Array.from(item(1).querySelectorAll<HTMLElement>(".sample"));
    expect(getComputedStyle(ro).pointerEvents).toBe("none");
    expect(getComputedStyle(roArea).pointerEvents).toBe("none");
    expect(getComputedStyle(dis).pointerEvents).toBe("none");
    expect(getComputedStyle(item(1).querySelector(".live")!).pointerEvents).not.toBe("none");
  });

  it("a press routed to the item (as the browser does through them) drags it", () => {
    mount();
    pointer(item(1), "pointerdown", 50, itemY(1));
    pointer(document, "pointermove", 50, itemY(1) + 10);
    pointer(document, "pointermove", 50, itemY(2) + 10);
    pointer(document, "pointerup", 50, itemY(2) + 10);
    expect(ops()).toEqual([{ type: "op", op: "move", list: "links", index: 1, to: 2 }]);
  });
});

describe("select an item and press Delete", () => {
  it("removes the selected item on Delete, once", () => {
    mount();
    click(item(1));
    expect(item(1).classList.contains("lnkby-sel")).toBe(true);
    key(document.body, "Delete");
    expect(ops()).toEqual([{ type: "op", op: "remove", list: "links", index: 1 }]);
    expect(item(1).classList.contains("lnkby-sel")).toBe(false);
    key(document.body, "Delete");
    expect(ops()).toHaveLength(1);
  });

  it("Backspace works too", () => {
    mount();
    click(item(2));
    key(document.body, "Backspace");
    expect(ops()).toEqual([{ type: "op", op: "remove", list: "links", index: 2 }]);
  });

  it("selecting another item moves the selection", () => {
    mount();
    click(item(0));
    click(item(2));
    expect(item(0).classList.contains("lnkby-sel")).toBe(false);
    key(document.body, "Delete");
    expect(ops()).toEqual([{ type: "op", op: "remove", list: "links", index: 2 }]);
  });

  it("a click on an item's text does not select it", () => {
    mount();
    click(item(0).querySelector("[data-item-field]")!);
    expect(item(0).classList.contains("lnkby-sel")).toBe(false);
  });

  it("does not remove while typing in a text or an input", () => {
    mount();
    click(item(1));
    const text = item(0).querySelector<HTMLElement>("[data-item-field]")!;
    text.tabIndex = 0; // jsdom only focuses elements it knows are focusable
    text.focus();
    expect(document.activeElement).toBe(text);
    key(text, "Delete");
    const live = item(1).querySelector<HTMLInputElement>(".live")!;
    live.focus();
    key(live, "Backspace");
    expect(ops()).toEqual([]);
  });

  it("Escape and a press outside the list unselect", () => {
    mount();
    click(item(0));
    key(document.body, "Escape");
    expect(item(0).classList.contains("lnkby-sel")).toBe(false);
    click(item(0));
    document.querySelector("h1")!.dispatchEvent(new MouseEvent("mousedown", { bubbles: true }));
    expect(item(0).classList.contains("lnkby-sel")).toBe(false);
    key(document.body, "Delete");
    expect(ops()).toEqual([]);
  });
});

describe("toolbar", () => {
  it("disables ↑ on the first item and ↓ on the last; buttons send ops", () => {
    mount();
    const btn = (i: number, label: string) =>
      Array.from(item(i).querySelectorAll<HTMLButtonElement>(".lnkby-tools button")).find((b) => b.textContent === label)!;
    expect(btn(0, "↑").disabled).toBe(true);
    expect(btn(0, "↓").disabled).toBe(false);
    expect(btn(2, "↓").disabled).toBe(true);
    click(btn(1, "↓"));
    click(btn(1, "⧉"));
    click(btn(1, "✕"));
    expect(ops()).toEqual([
      { type: "op", op: "down", list: "links", index: 1 },
      { type: "op", op: "dup", list: "links", index: 1 },
      { type: "op", op: "remove", list: "links", index: 1 },
    ]);
  });

  it("adds a '+ Add' button after the list that sends an add op", () => {
    mount();
    const add = document.querySelector<HTMLButtonElement>(".lnkby-add")!;
    expect(add.textContent).toBe("+ Add link");
    expect(item(2).nextElementSibling).toBe(add);
    click(add);
    expect(ops()).toEqual([{ type: "op", op: "add", list: "links" }]);
  });
});

describe("texts", () => {
  it("sends field and item edits", () => {
    mount();
    const title = document.querySelector<HTMLElement>("[data-field=title]")!;
    expect(title.getAttribute("contenteditable")).toBe("true");
    title.textContent = "New title";
    title.dispatchEvent(new Event("input"));
    const label = item(0).querySelector<HTMLElement>("[data-item-field]")!;
    label.textContent = "x\ny";
    label.dispatchEvent(new Event("input"));
    expect(messages).toEqual([
      { type: "field", key: "title", value: "New title" },
      { type: "item", list: "links", index: 0, field: "label", value: "x y" }, // single-line: newlines folded
    ]);
  });
});

describe("previewEditorScript", () => {
  it("wraps the editor in a script that cannot be closed early by the config", () => {
    const s = previewEditorScript(cfg({ labels: { title: "</script><!--" } }));
    expect(s.startsWith("<script>(function previewEditor")).toBe(true);
    expect(s.endsWith("</script>")).toBe(true);
    expect(s.slice(8, -9)).not.toMatch(/<\/script|<!--/i);
  });
});

describe("explanations (data-editor-tip)", () => {
  const TIP = "The password is set on each link.";
  function mountTip(tips?: Record<string, string>) {
    document.head.innerHTML = "";
    document.body.innerHTML = `<form><div class="pw-field" data-editor-tip="password"><input readonly><button title="Hold">eye</button></div></form><p id="out">x</p>`;
    previewEditor(cfg({ tips }));
  }
  const field = () => document.querySelector<HTMLElement>("[data-editor-tip]")!;

  it("adds the tip (shown on hover by CSS) and drops the inner native titles", () => {
    mountTip({ password: TIP });
    expect(field().querySelector(".lnkby-tip")?.textContent).toBe(TIP);
    expect(field().querySelector("[title]")).toBeNull();
  });

  it("a click or tap toggles it, a click elsewhere closes it", () => {
    mountTip({ password: TIP });
    click(field().querySelector("input")!);
    expect(field().classList.contains("lnkby-tip-open")).toBe(true);
    click(field());
    expect(field().classList.contains("lnkby-tip-open")).toBe(false);
    click(field());
    click(document.getElementById("out")!);
    expect(field().classList.contains("lnkby-tip-open")).toBe(false);
  });

  it("does nothing without a text for it", () => {
    mountTip();
    expect(field().querySelector(".lnkby-tip")).toBeNull();
  });
});

// A brochure's document area (data-doc-field): its empty placeholder asks the editor for a PDF on click,
// and a file dropped anywhere on it goes to the editor.
describe("brochure PDF: click and drop", () => {
  const drag = (target: EventTarget, type: string, files: File[] = []) => {
    const e = new Event(type, { bubbles: true, cancelable: true });
    Object.defineProperty(e, "dataTransfer", { value: { types: ["Files"], files, dropEffect: "none" } });
    target.dispatchEvent(e);
    return e;
  };
  const zone = () => document.querySelector<HTMLElement>(".lnkby-dropzone");
  const mountDoc = (inner: string) => {
    document.head.innerHTML = "";
    document.body.innerHTML = `<header><h1>Title</h1></header><main class="doc" data-doc-field="document">${inner}</main>`;
    previewEditor(cfg());
    messages = [];
    return document.querySelector<HTMLElement>("main")!;
  };
  // the editor listens on window; drop the listeners each test adds
  let winAdded: [string, EventListenerOrEventListenerObject][] = [];
  beforeEach(() => {
    winAdded = [];
    const orig = window.addEventListener.bind(window);
    vi.spyOn(window, "addEventListener").mockImplementation((type: string, l: EventListenerOrEventListenerObject, o?: boolean | AddEventListenerOptions) => {
      winAdded.push([type, l]);
      orig(type, l, o);
    });
  });
  afterEach(() => {
    for (const [type, l] of winAdded) window.removeEventListener(type, l);
    zone()?.remove();
  });

  it("asks for a PDF when the empty placeholder is clicked", () => {
    const box = mountDoc(`<div class="empty">Click to upload</div>`);
    const empty = box.querySelector<HTMLElement>(".empty")!;
    expect(empty.title).toBe("Upload a PDF");
    click(empty);
    expect(messages).toEqual([{ type: "doc", key: "document" }]);
  });

  it("covers the whole page while a file is dragged, and sends the bytes of a file dropped anywhere", async () => {
    mountDoc(`<figure class="page"><img src="/p1.jpg"></figure>`);
    const title = document.querySelector("h1")!; // outside the document area
    expect(drag(title, "dragenter").defaultPrevented).toBe(true);
    expect(zone()?.textContent).toBe("Drop the PDF");
    expect(drag(title, "dragover").defaultPrevented).toBe(true);
    const file = new File(["%PDF-1.4"], "guide.pdf", { type: "application/pdf" });
    expect(drag(title, "drop", [file]).defaultPrevented).toBe(true);
    expect(zone()).toBeNull();
    // the frame reads the file and sends its bytes (the editor can't read a file dropped in the frame)
    await vi.waitFor(() => expect(messages).toHaveLength(1));
    const m = messages[0] as { type: string; key: string; name: string; mime: string; data: ArrayBuffer };
    expect([m.type, m.key, m.name, m.mime]).toEqual(["docFile", "document", "guide.pdf", "application/pdf"]);
    expect(new TextDecoder().decode(m.data)).toBe("%PDF-1.4");
  });

  it("hides the overlay when the drag leaves, and ignores drops while busy", () => {
    const box = mountDoc(`<div class="empty">x</div>`);
    drag(box, "dragenter");
    drag(box, "dragleave");
    expect(zone()).toBeNull();
    window.dispatchEvent(new MessageEvent("message", { data: { lnkbyDocBusy: "Rendering pages…" }, source: window }));
    expect(zone()?.textContent).toBe("Rendering pages…");
    drag(box, "drop", [new File(["x"], "a.pdf")]);
    click(box.querySelector(".empty")!);
    expect(messages).toEqual([]);
    window.dispatchEvent(new MessageEvent("message", { data: { lnkbyDocBusy: null }, source: window }));
    expect(zone()).toBeNull();
  });

  it("still stops a dropped file from opening on a page without a document", () => {
    document.head.innerHTML = "";
    document.body.innerHTML = `<h1 data-field="title">T</h1>`;
    previewEditor(cfg());
    expect(drag(document.body, "drop", [new File(["x"], "a.pdf")]).defaultPrevented).toBe(true);
    expect(zone()).toBeNull();
  });
});
