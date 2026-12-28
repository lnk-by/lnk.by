// The page editor's in-place editing, injected into the preview iframe (a sandboxed srcdoc rendered by
// the server in editing mode — see GenerateEditing in shared/service/landingpage). The layouts mark what
// is editable: data-field (a page field), data-list / data-index (a list item) with data-item-field
// (its texts), data-item-image, data-url-field (its address), data-choices (a form question's choices),
// data-type-field (its answer type) and data-cats-field (a dish's categories); data-list-box is the
// list's container. Everything is reported to the editor by postMessage({ lnkby: { type, … } }); the
// editor keeps the config. Texts update the config without reloading the preview (keeps the caret);
// structural changes reload it, and the preview comes back at the same scroll position.
//
// previewEditor runs INSIDE the iframe: it is serialized with Function.prototype.toString, so it must
// not use anything from outside its own body (imports, module variables) — all it needs comes in cfg.

export interface PreviewTarget {
  key?: string; // a page field
  list?: string; // or a list item…
  index?: number;
  field?: string; // …and one of its fields
}

export interface PreviewList {
  labels: Record<string, string>; // item field → placeholder
  multiline: string[]; // item fields that keep line breaks
  add: string; // the "+ Add …" button text
  kinds?: { value: string; label: string }[]; // offered when adding (e.g. contact types)
}

export interface PreviewCats {
  id: string;
  name: string;
  cats: { id: string; name: string }[];
}

export interface PreviewCfg {
  translating: boolean;
  uiDir: "ltr" | "rtl";
  scrollY: number;
  bottomInset: number; // px of the preview's bottom covered by the editor (its colour bar)
  focus: (PreviewTarget & { select?: boolean; url?: boolean }) | null; // url: open the item's address field
  labels: Record<string, string>; // page field → placeholder
  multiline: string[]; // page fields that keep line breaks
  lists: Record<string, PreviewList>;
  types: { value: string; label: string }[]; // a form question's answer types
  // The address field by item kind ("" = default). prefix: the fixed start the page builds the address
  // from (shown before the box; a pasted whole address is cut down to what follows it). strip: a
  // leading character to drop (Telegram's "@").
  urls: Record<string, { title?: string; ph: string; prefix?: string; hint?: string; strip?: string }>;
  cats: PreviewCats[] | null; // a menu's category groups (null: not a menu)
  // Explanations by data-editor-tip, shown over the marked element on hover and on a click or tap (touch
  // screens have no hover), e.g. "password": the password page's field.
  tips?: Record<string, string>;
  str: Record<
    | "photo" | "picture" | "link" | "answerType" | "categories" | "moveUp" | "moveDown" | "duplicate" | "remove"
    | "ok" | "choice" | "newCategory" | "rename" | "delete" | "noGroups" | "addLink" | "linkTitle" | "drag" | "dropRemove"
    | "pdf" | "dropPdf",
    string
  >;
}

export function previewEditor(cfg: PreviewCfg): void {
  const doc = document;
  const send = (m: Record<string, unknown>) => parent.postMessage({ lnkby: m }, "*");
  const make = <K extends keyof HTMLElementTagNameMap>(tag: K, cls?: string): HTMLElementTagNameMap[K] => {
    const n = doc.createElement(tag);
    if (cls) n.className = cls;
    return n;
  };
  const esc = (s: string) => (window.CSS && CSS.escape ? CSS.escape(s) : s.replace(/["\\]/g, "\\$&"));
  const pageRtl = getComputedStyle(doc.body).direction === "rtl";

  const style = make("style");
  style.textContent = [
    "[data-field],[data-item-field],[data-choice]{outline:1px dashed transparent;outline-offset:3px;transition:outline-color .12s, box-shadow .12s}",
    ".lnkby-text{cursor:text;min-width:1ch}",
    ".lnkby-text:hover{outline-color:rgba(27,53,224,.45)}",
    ".lnkby-text:focus{outline:2px solid #1b35e0;outline-offset:3px;text-transform:none}",
    ".lnkby-text:empty::before{content:attr(data-placeholder);color:inherit;opacity:.45;font-style:italic;font-weight:400}",
    ".lnkby-img{cursor:pointer;min-width:64px;min-height:64px}",
    ".lnkby-img:hover{outline:1px dashed rgba(27,53,224,.55);box-shadow:0 0 0 4px rgba(27,53,224,.12)}",
    ".lnkby-img:not([src]),.lnkby-img[src='']{outline:2px dashed rgba(27,53,224,.45);border-radius:10px;background:rgba(27,53,224,.06)}",
    // a brochure: click the empty placeholder, or drop a PDF anywhere (a full-page overlay while dragging)
    ".lnkby-docpick{cursor:pointer}",
    ".lnkby-docpick:hover{border-color:rgba(27,53,224,.7);background:rgba(27,53,224,.06);opacity:1}",
    ".lnkby-dropzone{position:fixed;inset:8px;z-index:2147483000;display:flex;align-items:center;justify-content:center;text-align:center;padding:24px;border:3px dashed rgba(27,53,224,.8);border-radius:16px;background:rgba(255,255,255,.9);color:#1b35e0;font:600 18px system-ui,sans-serif;pointer-events:none}",
    "a.link-btn{cursor:pointer}",
    "a.link-btn:hover{outline:2px dashed rgba(27,53,224,.5);outline-offset:3px}",
    "[data-list]{position:relative}",
    "[data-list]:hover{outline:1px dashed rgba(27,53,224,.35);outline-offset:4px}",
    "[data-list]:not(:hover):not(:focus-within) [data-optional]:empty{display:none}",
    ".lnkby-tools{position:absolute;top:-14px;inset-inline-end:6px;z-index:20;display:none;align-items:center;gap:1px;padding:2px;background:#fff;color:#1b2030;border:1px solid #cfd5e2;border-radius:8px;box-shadow:0 2px 8px rgba(0,0,0,.16);font:12px/1 system-ui,sans-serif;white-space:nowrap}",
    "[data-list]:hover>.lnkby-tools,[data-list]:focus-within>.lnkby-tools,.lnkby-tools.open{display:inline-flex}",
    ".lnkby-tools button{all:unset;cursor:pointer;padding:4px 6px;border-radius:6px;font-size:12px;line-height:1;color:#1b2030}",
    ".lnkby-tools button:hover:not([disabled]){background:#eef1fb}",
    ".lnkby-tools button[disabled]{opacity:.3;cursor:default}",
    ".lnkby-tools button:focus-visible{outline:2px solid #1b35e0}",
    ".lnkby-tools select{font:12px system-ui,sans-serif;border:1px solid #cfd5e2;border-radius:6px;padding:2px 4px;background:#fff;color:#1b2030;margin-inline:2px}",
    ".lnkby-add{all:unset;box-sizing:border-box;display:block;width:100%;text-align:center;cursor:pointer;padding:10px 14px;border:1.5px dashed currentColor;border-radius:12px;opacity:.5;font:600 14px system-ui,sans-serif;color:inherit}",
    ".lnkby-add:hover,.lnkby-add:focus-visible{opacity:.9}",
    ".lnkby-hl{outline:2px solid #f59e0b !important;outline-offset:4px;box-shadow:0 0 0 6px rgba(245,158,11,.18) !important}",
    ".lnkby-pop{position:absolute;z-index:60;box-sizing:border-box;min-width:230px;max-width:300px;overflow:auto;padding:8px;background:#fff;color:#1b2030;border:1px solid #cfd5e2;border-radius:10px;box-shadow:0 10px 30px rgba(0,0,0,.2);font:13px/1.35 system-ui,sans-serif;text-align:start}",
    ".lnkby-pop *{box-sizing:border-box}",
    ".lnkby-pop-h{font-size:11px;font-weight:700;text-transform:uppercase;letter-spacing:.05em;color:#677189;margin:8px 2px 4px}",
    ".lnkby-pop-h:first-child{margin-top:0}",
    ".lnkby-pop-row{display:flex;align-items:center;gap:4px;padding:2px}",
    ".lnkby-pop-row label{flex:1;display:flex;align-items:center;gap:7px;cursor:pointer;min-width:0}",
    ".lnkby-pop-row button,.lnkby-pop-kind{all:unset;cursor:pointer;padding:3px 6px;border-radius:6px;color:#677189}",
    ".lnkby-pop-row button:hover,.lnkby-pop-kind:hover{background:#eef1fb;color:#1b2030}",
    ".lnkby-pop-kind{display:block;color:#1b2030;padding:6px 8px}",
    ".lnkby-pop input[type=text]{width:100%;font:13px system-ui,sans-serif;padding:6px 8px;border:1px solid #cfd5e2;border-radius:7px;color:#1b2030;background:#fff}",
    ".lnkby-pop input[type=text]:focus{outline:0;border-color:#1b35e0;box-shadow:0 0 0 3px rgba(27,53,224,.15)}",
    ".lnkby-pop-line{display:flex;gap:6px;align-items:center}",
    ".lnkby-pop-prefix{font:13px system-ui,sans-serif;color:#677189;white-space:nowrap;margin-inline-end:-4px}",
    ".lnkby-pop.wide{max-width:min(420px,calc(100vw - 16px))}",
    ".lnkby-tools button.lnkby-grip{cursor:grab;touch-action:none;font-size:14px;padding:2px 5px}",
    ".lnkby-dragging{opacity:.35}",
    "html.lnkby-grabbing,html.lnkby-grabbing *{cursor:grabbing!important;user-select:none!important}",
    ".lnkby-drop{position:absolute;z-index:70;background:#1b35e0;border-radius:2px;pointer-events:none;box-shadow:0 0 0 2px rgba(255,255,255,.7)}",
    ".lnkby-bin{position:fixed;left:50%;transform:translateX(-50%);z-index:80;padding:10px 18px;border-radius:12px;border:2px dashed #c9302c;background:rgba(255,255,255,.95);color:#c9302c;font:600 13px system-ui,sans-serif;box-shadow:0 6px 20px rgba(0,0,0,.2);pointer-events:none;white-space:nowrap}",
    ".lnkby-bin.over{background:#c9302c;color:#fff;border-style:solid}",
    "[data-list].lnkby-sel{outline:2px solid #1b35e0!important;outline-offset:4px}",
    cfg.translating ? "" : "[data-list]{cursor:grab}",
    // a survey question's sample answer fields are only a picture of the form: a press on them is a
    // press on the question (so it can be dragged from there)
    "[data-list] input[readonly],[data-list] textarea[readonly],[data-list] input[disabled]{pointer-events:none}",
    ".lnkby-pop-line input[type=text]{flex:1 1 140px;min-width:140px;box-sizing:border-box}",
    ".lnkby-pop-hint{font:11.5px system-ui,sans-serif;color:#677189;margin:5px 2px 0}",
    ".lnkby-pop-ok{all:unset;cursor:pointer;padding:6px 10px;border-radius:7px;background:#1b35e0;color:#fff;font-weight:600}",
    ".lnkby-tags{display:flex;flex-wrap:wrap;gap:4px;margin-top:6px}",
    ".lnkby-tag{all:unset;cursor:pointer;font:600 11px/1.2 system-ui,sans-serif;padding:3px 8px;border-radius:999px;border:1px solid currentColor;opacity:.6}",
    ".lnkby-tag:hover{opacity:1}",
    "[data-editor-tip]{position:relative;cursor:help}",
    "[data-editor-tip] *{cursor:help}",
    ".lnkby-tip{position:absolute;z-index:65;top:calc(100% + 8px);inset-inline-start:0;width:max-content;max-width:min(300px,calc(100vw - 24px));padding:8px 10px;background:#1b2030;color:#fff;border-radius:8px;box-shadow:0 6px 20px rgba(0,0,0,.25);font:13px/1.4 system-ui,sans-serif;text-align:start;white-space:normal;pointer-events:none;opacity:0;visibility:hidden;transition:opacity .12s,visibility .12s}",
    ".lnkby-tip::before{content:'';position:absolute;bottom:100%;inset-inline-start:16px;border:6px solid transparent;border-bottom-color:#1b2030}",
    "[data-editor-tip]:hover>.lnkby-tip,[data-editor-tip].lnkby-tip-open>.lnkby-tip{opacity:1;visibility:visible}",
  ].join("\n");
  doc.head.appendChild(style);

  // Never navigate inside the editor. A link-hub button opens the editor's Links dialog.
  doc.addEventListener(
    "click",
    (e) => {
      const a = (e.target as Element).closest?.("a");
      if (!a) return;
      e.preventDefault();
      if (a.classList.contains("link-btn")) send({ type: "links" });
    },
    true,
  );

  // ---- explanations (data-editor-tip) ----
  doc.querySelectorAll<HTMLElement>("[data-editor-tip]").forEach((el) => {
    const text = cfg.tips && cfg.tips[el.getAttribute("data-editor-tip") || ""];
    if (!text) return;
    const tip = make("span", "lnkby-tip");
    tip.setAttribute("role", "tooltip");
    tip.textContent = text;
    el.appendChild(tip);
    el.querySelectorAll("[title]").forEach((n) => n.removeAttribute("title")); // one tip at a time
    el.addEventListener("click", (e) => {
      e.preventDefault();
      e.stopPropagation();
      const open = !el.classList.contains("lnkby-tip-open");
      doc.querySelectorAll(".lnkby-tip-open").forEach((n) => n.classList.remove("lnkby-tip-open"));
      if (open) el.classList.add("lnkby-tip-open");
    });
  });
  doc.addEventListener("click", () => doc.querySelectorAll(".lnkby-tip-open").forEach((n) => n.classList.remove("lnkby-tip-open")));

  // ---- texts ----
  function caretEnd(el: HTMLElement, select?: boolean) {
    el.focus();
    const r = doc.createRange();
    r.selectNodeContents(el);
    if (!select) r.collapse(false);
    const s = getSelection();
    s?.removeAllRanges();
    s?.addRange(r);
  }

  function editable(el: HTMLElement, o: { ph: string; multiline: boolean; onValue: (v: string) => void; target: Record<string, unknown>; onKey?: (e: KeyboardEvent) => boolean }) {
    el.contentEditable = "true";
    el.spellcheck = false;
    if (!el.hasAttribute("data-placeholder")) el.setAttribute("data-placeholder", o.ph);
    el.classList.add("lnkby-text");
    el.addEventListener("click", (e) => e.preventDefault(), true); // tel:/mailto: anchors
    el.addEventListener("input", () => {
      if (el.innerText.trim() === "") el.innerHTML = ""; // drop the stray <br> so :empty (and the placeholder) apply
      o.onValue(o.multiline ? el.innerText : el.innerText.replace(/\s*\n\s*/g, " "));
    });
    el.addEventListener("keydown", (e) => {
      if (o.onKey && o.onKey(e)) return;
      if (e.key === "Escape" || (e.key === "Enter" && !o.multiline && !e.isComposing)) {
        e.preventDefault();
        el.blur(); // a single-line text is done on Enter
      }
    });
    el.addEventListener("paste", (e) => {
      e.preventDefault(); // plain text only, never the copied formatting
      let txt = e.clipboardData ? e.clipboardData.getData("text/plain") : "";
      if (!o.multiline) txt = txt.replace(/\s*[\r\n]+\s*/g, " ");
      doc.execCommand("insertText", false, txt);
    });
    el.addEventListener("focus", () => send({ type: "focus", ...o.target }));
  }

  doc.querySelectorAll<HTMLElement>("[data-field]").forEach((el) => {
    const key = el.getAttribute("data-field") || "";
    if (el.tagName === "IMG") {
      el.classList.add("lnkby-img");
      el.title = cfg.str.photo;
      el.addEventListener("click", (e) => {
        e.preventDefault();
        send({ type: "image", key });
      });
      return;
    }
    editable(el, {
      ph: cfg.labels[key] || key,
      multiline: cfg.multiline.indexOf(key) >= 0,
      onValue: (value) => send({ type: "field", key, value }),
      target: { key },
    });
  });

  // ---- a brochure's PDF: click the empty placeholder, or drop a file anywhere on the preview ----
  // The whole page is the drop target (a full-page overlay while dragging), so a PDF dropped anywhere
  // uploads instead of the browser opening it.
  const docBox = doc.querySelector<HTMLElement>("[data-doc-field]");
  const hasFiles = (e: DragEvent) => !!e.dataTransfer && Array.prototype.indexOf.call(e.dataTransfer.types, "Files") >= 0;
  let docBusy = false;
  let dropZone: HTMLElement | null = null;
  const showZone = (label: string | null) => {
    if (!label) {
      if (dropZone) dropZone.remove();
      dropZone = null;
      return;
    }
    if (!dropZone) {
      dropZone = make("div", "lnkby-dropzone");
      doc.body.appendChild(dropZone);
    }
    dropZone.textContent = label;
  };
  if (docBox) {
    const key = docBox.getAttribute("data-doc-field") || "";
    const empty = docBox.querySelector<HTMLElement>(".empty");
    if (empty) {
      empty.classList.add("lnkby-docpick");
      empty.title = cfg.str.pdf;
      empty.addEventListener("click", (e) => {
        e.preventDefault();
        if (!docBusy) send({ type: "doc", key });
      });
    }
    let depth = 0; // dragenter/leave fire for every element crossed
    window.addEventListener("dragenter", (e) => {
      if (!hasFiles(e)) return;
      e.preventDefault();
      depth++;
      if (!docBusy) showZone(cfg.str.dropPdf);
    });
    window.addEventListener("dragleave", () => {
      if (--depth <= 0) {
        depth = 0;
        if (!docBusy) showZone(null);
      }
    });
    window.addEventListener("dragover", (e) => {
      if (!hasFiles(e)) return;
      e.preventDefault();
      if (e.dataTransfer) e.dataTransfer.dropEffect = docBusy ? "none" : "copy";
    });
    window.addEventListener("drop", (e) => {
      if (!hasFiles(e)) return;
      e.preventDefault();
      depth = 0;
      if (docBusy) return;
      showZone(null);
      const file = e.dataTransfer && e.dataTransfer.files[0];
      if (!file) return;
      // Read it here: a file dropped in this (sandboxed, opaque-origin) frame can be read only by this frame,
      // so the editor gets its bytes, not the File (posting the File itself makes its upload fail).
      const reader = new FileReader();
      reader.onload = () => {
        const data = reader.result as ArrayBuffer;
        parent.postMessage({ lnkby: { type: "docFile", key, name: file.name, mime: file.type, data } }, "*", [data]);
      };
      reader.onerror = () => send({ type: "docFile", key, name: file.name, error: true });
      reader.readAsArrayBuffer(file);
    });
  } else {
    // no document on this page: a dropped file must not make the frame open it
    window.addEventListener("dragover", (e) => { if (hasFiles(e)) e.preventDefault(); });
    window.addEventListener("drop", (e) => { if (hasFiles(e)) e.preventDefault(); });
  }

  // ---- list items ----
  const itemsOf = (list: string) => Array.prototype.slice.call(doc.querySelectorAll(`[data-list="${esc(list)}"]`)) as HTMLElement[];

  function choices(item: HTMLElement, list: string, index: number) {
    const box = item.querySelector<HTMLElement>("[data-choices]");
    if (!box) return;
    const field = box.getAttribute("data-choices") || "options";
    const spans = () => Array.prototype.slice.call(box.querySelectorAll("[data-choice]")) as HTMLElement[];
    const sendAll = () =>
      send({
        type: "item", list, index, field,
        value: spans().map((c) => c.innerText.replace(/\s+/g, " ").trim()).filter(Boolean).join("\n"),
      });
    const wire = (span: HTMLElement) =>
      editable(span, {
        ph: cfg.str.choice,
        multiline: false,
        onValue: sendAll,
        target: { list, index, field },
        onKey: (e) => {
          const all = spans();
          const at = all.indexOf(span);
          if (e.key === "Enter" && !e.isComposing) {
            e.preventDefault();
            if (cfg.translating) { // the choices themselves are edited in the default language
              if (all[at + 1]) caretEnd(all[at + 1]);
              else span.blur();
              return true;
            }
            const row = span.parentElement as HTMLElement;
            const copy = row.cloneNode(true) as HTMLElement;
            const s = copy.querySelector<HTMLElement>("[data-choice]");
            if (!s) return true;
            s.textContent = "";
            row.after(copy);
            wire(s);
            caretEnd(s);
            return true;
          }
          if (e.key === "Backspace" && !cfg.translating && span.innerText.trim() === "" && all.length > 1) {
            e.preventDefault();
            (span.parentElement as HTMLElement).remove();
            caretEnd(all[at > 0 ? at - 1 : 1]);
            sendAll();
            return true;
          }
          return false;
        },
      });
    spans().forEach(wire);
  }

  // ---- popovers (address, categories, kinds) ----
  let pop: HTMLElement | null = null;
  let onPopClose: (() => void) | null = null;
  function closePop() {
    if (!pop) return;
    pop.remove();
    pop = null;
    doc.querySelectorAll(".lnkby-tools.open").forEach((t) => t.classList.remove("open"));
    const f = onPopClose;
    onPopClose = null;
    if (f) f();
  }
  // Under the anchor, aligned to its inline end; above it when there's more room there (the editor's
  // colour bar covers the bottom of the preview: cfg.bottomInset).
  function place(p: HTMLElement, anchor: HTMLElement) {
    const r = anchor.getBoundingClientRect();
    const w = p.offsetWidth;
    let left = pageRtl ? r.left : r.right - w;
    left = Math.max(8, Math.min(left, doc.documentElement.clientWidth - w - 8));
    const below = innerHeight - cfg.bottomInset - r.bottom - 12;
    const above = r.top - 12;
    const up = below < p.offsetHeight && above > below;
    p.style.maxHeight = Math.max(160, up ? above : below) + "px";
    p.style.left = left + scrollX + "px";
    p.style.top = (up ? r.top - 6 - p.offsetHeight : r.bottom + 6) + scrollY + "px";
  }
  function openPop(anchor: HTMLElement, fill: (p: HTMLElement) => void, onClose?: () => void) {
    closePop();
    const p = make("div", "lnkby-pop");
    p.dir = cfg.uiDir;
    p.contentEditable = "false";
    doc.body.appendChild(p);
    pop = p;
    onPopClose = onClose || null;
    const tools = anchor.closest(".lnkby-tools");
    if (tools) tools.classList.add("open");
    fill(p);
    place(p, anchor);
  }
  doc.addEventListener(
    "mousedown",
    (e) => {
      const t = e.target as Element;
      if (pop && !pop.contains(t) && !(t.closest && t.closest(".lnkby-tools,.lnkby-tags"))) closePop();
    },
    true,
  );
  doc.addEventListener("keydown", (e) => {
    if (e.key === "Escape" && pop) closePop();
  });

  function urlPopover(anchor: HTMLElement, item: HTMLElement, list: string, index: number) {
    const field = item.getAttribute("data-url-field") || "href";
    const kind = item.getAttribute("data-kind") || "";
    openPop(anchor, (p) => {
      const h = make("div", "lnkby-pop-h");
      const u = cfg.urls[kind] || cfg.urls[""] || { ph: "https://…" };
      h.textContent = u.title || cfg.str.link;
      const line = make("div", "lnkby-pop-line");
      const input = make("input");
      input.type = "text";
      input.dir = "ltr";
      input.value = item.getAttribute("data-url") || "";
      input.placeholder = u.ph;
      const ok = make("button", "lnkby-pop-ok");
      ok.type = "button";
      ok.textContent = cfg.str.ok;
      const commit = () => {
        let v = input.value.trim();
        if (u.prefix) {
          const bare = u.prefix.replace(/^https?:\/\/(www\.)?/i, "").toLowerCase();
          const low = v.replace(/^https?:\/\//i, "").replace(/^www\./i, "");
          if (low.toLowerCase().indexOf(bare) === 0) v = low.slice(bare.length).replace(/\/+$/, "");
        }
        if (u.strip && v.indexOf(u.strip) === 0) v = v.slice(u.strip.length);
        closePop();
        if (v !== (item.getAttribute("data-url") || "")) send({ type: "item", list, index, field, value: v, reload: true });
      };
      input.addEventListener("keydown", (e) => {
        if (e.key === "Enter") {
          e.preventDefault();
          commit();
        }
      });
      ok.addEventListener("click", commit);
      if (u.prefix) {
        p.classList.add("wide");
        const pre = make("span", "lnkby-pop-prefix");
        pre.textContent = u.prefix;
        line.dir = "ltr";
        line.append(pre);
      }
      line.append(input, ok);
      p.append(h, line);
      if (u.hint) {
        const hint = make("div", "lnkby-pop-hint");
        hint.textContent = u.hint;
        p.append(hint);
      }
      setTimeout(() => {
        input.focus();
        input.select();
      }, 0);
    });
  }

  // ---- menu categories ----
  let catsChanged = false;
  const catName = (id: string) => {
    for (const g of cfg.cats || []) for (const c of g.cats) if (c.id === id) return c.name;
    return "";
  };
  const itemCatIds = (item: HTMLElement) => (item.getAttribute("data-cats") || "").split(" ").filter(Boolean);
  function renderTags(item: HTMLElement, index: number) {
    let tags = item.querySelector<HTMLElement>(".lnkby-tags");
    const ids = itemCatIds(item).filter(catName);
    if (!ids.length) {
      if (tags) tags.remove();
      return;
    }
    if (!tags) {
      tags = make("div", "lnkby-tags");
      tags.contentEditable = "false";
      (item.querySelector(".m-body") || item).appendChild(tags);
    }
    tags.textContent = "";
    for (const id of ids) {
      const b = make("button", "lnkby-tag");
      b.type = "button";
      b.textContent = catName(id);
      b.title = cfg.str.categories;
      b.addEventListener("click", (e) => {
        e.preventDefault();
        e.stopPropagation();
        catsPopover(b, item, index);
      });
      tags.appendChild(b);
    }
  }
  let catsOpen: { item: HTMLElement; index: number; anchor: HTMLElement; refocus?: string } | null = null;
  function fillCats(p: HTMLElement) {
    if (!catsOpen) return;
    const { item, index } = catsOpen;
    p.textContent = "";
    const mine = itemCatIds(item);
    const groups = cfg.cats || [];
    if (!groups.length) {
      const none = make("div");
      none.textContent = cfg.str.noGroups;
      p.appendChild(none);
    }
    for (const g of groups) {
      const h = make("div", "lnkby-pop-h");
      h.textContent = g.name || "—";
      p.appendChild(h);
      for (const c of g.cats) {
        const row = make("div", "lnkby-pop-row");
        const lab = make("label");
        const cb = make("input");
        cb.type = "checkbox";
        cb.checked = mine.indexOf(c.id) >= 0;
        cb.addEventListener("change", () => {
          const ids = itemCatIds(item).filter((x) => x !== c.id);
          if (cb.checked) ids.push(c.id);
          item.setAttribute("data-cats", ids.join(" "));
          catsChanged = true;
          renderTags(item, index);
          send({ type: "cat", op: "toggle", index, id: c.id, on: cb.checked });
        });
        const name = make("span");
        name.textContent = c.name;
        name.dir = "auto";
        lab.append(cb, name);
        const ren = make("button");
        ren.type = "button";
        ren.textContent = "✎";
        ren.title = cfg.str.rename;
        ren.setAttribute("aria-label", cfg.str.rename);
        ren.addEventListener("click", () => {
          const input = make("input");
          input.type = "text";
          input.dir = "auto";
          input.value = c.name;
          lab.replaceWith(input);
          input.focus();
          input.select();
          input.addEventListener("keydown", (e) => {
            if (e.key === "Enter" && input.value.trim()) {
              e.preventDefault();
              send({ type: "cat", op: "rename", id: c.id, name: input.value.trim() });
            } else if (e.key === "Escape") {
              e.preventDefault();
              e.stopPropagation();
              fillCats(p);
            }
          });
        });
        const del = make("button");
        del.type = "button";
        del.textContent = "🗑";
        del.title = cfg.str.delete;
        del.setAttribute("aria-label", cfg.str.delete);
        del.addEventListener("click", () => send({ type: "cat", op: "delete", id: c.id }));
        row.append(lab, ren, del);
        p.appendChild(row);
      }
      const add = make("input");
      add.type = "text";
      add.dir = "auto";
      add.placeholder = cfg.str.newCategory;
      add.setAttribute("data-group", g.id);
      add.addEventListener("keydown", (e) => {
        if (e.key === "Enter" && add.value.trim()) {
          e.preventDefault();
          if (catsOpen) catsOpen.refocus = g.id;
          send({ type: "cat", op: "add", groupId: g.id, name: add.value.trim(), index });
        }
      });
      p.appendChild(add);
    }
    if (catsOpen.refocus) {
      const again = p.querySelector<HTMLInputElement>(`input[data-group="${esc(catsOpen.refocus)}"]`);
      if (again) again.focus();
    }
  }
  function catsPopover(anchor: HTMLElement, item: HTMLElement, index: number) {
    catsOpen = { item, index, anchor };
    openPop(anchor, fillCats, () => {
      catsOpen = null;
      if (catsChanged) {
        catsChanged = false;
        send({ type: "reload" }); // the filter chips at the top follow the dishes' categories
      }
    });
  }

  function kindsPopover(anchor: HTMLElement, list: string, kinds: { value: string; label: string }[]) {
    openPop(anchor, (p) => {
      for (const k of kinds) {
        const b = make("button", "lnkby-pop-kind");
        b.type = "button";
        b.textContent = k.label;
        b.addEventListener("click", () => {
          closePop();
          send({ type: "op", op: "add", list, kind: k.value });
        });
        p.appendChild(b);
      }
    });
  }

  // ---- selecting an item (click outside its texts): Delete / Backspace then removes it ----
  let selected: { item: HTMLElement; list: string; index: number } | null = null;
  function select(item: HTMLElement, list: string, index: number) {
    if (cfg.translating) return; // items are added, moved and removed in the default language only
    if (selected) selected.item.classList.remove("lnkby-sel");
    selected = { item, list, index };
    item.classList.add("lnkby-sel");
  }
  function unselect() {
    if (selected) selected.item.classList.remove("lnkby-sel");
    selected = null;
  }
  doc.addEventListener(
    "mousedown",
    (e) => {
      const t = e.target as Element;
      if (selected && !(t.closest && t.closest("[data-list]"))) unselect();
    },
    true,
  );
  doc.addEventListener("keydown", (e) => {
    if (!selected || (e.key !== "Delete" && e.key !== "Backspace")) return;
    const a = doc.activeElement as HTMLElement | null;
    if (a && (a.isContentEditable || a.tagName === "INPUT" || a.tagName === "TEXTAREA" || a.tagName === "SELECT")) return;
    e.preventDefault();
    const s = selected;
    unselect();
    send({ type: "op", op: "remove", list: s.list, index: s.index });
  });
  doc.addEventListener("keydown", (e) => {
    if (e.key === "Escape" && selected && !pop) unselect();
  });

  // ---- drag and drop: the ⠿ grip moves an item within its list; dropping on the bin removes it ----
  interface Drag {
    item: HTMLElement;
    list: string;
    index: number;
    from: number; // the item's position in its list
    sibs: HTMLElement[];
    horiz: boolean; // items flow in a row (wrap) rather than a column
    line: HTMLElement;
    bin: HTMLElement;
    to: number; // the position it would end up at (-1: nowhere new)
    overBin: boolean;
    grip: HTMLElement;
    pid: number;
  }
  let drag: Drag | null = null;
  let justDragged = false; // swallow the click that follows a drag started on the item itself
  function startDrag(e: PointerEvent, item: HTMLElement, list: string, index: number, captureEl: HTMLElement) {
    if (cfg.translating) return;
    e.preventDefault();
    e.stopPropagation();
    closePop();
    unselect();
    const sibs = itemsOf(list);
    const r0 = sibs[0] && sibs[0].getBoundingClientRect();
    const r1 = sibs[1] && sibs[1].getBoundingClientRect();
    const line = make("div", "lnkby-drop");
    line.style.display = "none";
    const bin = make("div", "lnkby-bin");
    bin.textContent = "🗑 " + cfg.str.dropRemove;
    bin.style.bottom = cfg.bottomInset + 14 + "px";
    doc.body.append(line, bin);
    const grip = captureEl;
    try {
      grip.setPointerCapture(e.pointerId);
    } catch {
      /* not capturable: document listeners still work inside the preview */
    }
    item.classList.add("lnkby-dragging");
    doc.documentElement.classList.add("lnkby-grabbing");
    drag = { item, list, index, from: sibs.indexOf(item), sibs, horiz: !!(r0 && r1 && Math.abs(r0.top - r1.top) < 4), line, bin, to: -1, overBin: false, grip, pid: e.pointerId };
    doc.addEventListener("pointermove", dragMove, true);
    doc.addEventListener("pointerup", dragEnd, true);
    doc.addEventListener("pointercancel", dragCancel, true);
    doc.addEventListener("keydown", dragKey, true);
  }
  function dragMove(e: PointerEvent) {
    const d = drag;
    if (!d) return;
    e.preventDefault();
    // keep the pointer's surroundings in view
    const bottom = innerHeight - cfg.bottomInset;
    if (e.clientY < 40) scrollBy(0, -14);
    else if (e.clientY > bottom - 40) scrollBy(0, 14);
    const b = d.bin.getBoundingClientRect();
    d.overBin = e.clientX >= b.left - 8 && e.clientX <= b.right + 8 && e.clientY >= b.top - 8 && e.clientY <= b.bottom + 8;
    d.bin.classList.toggle("over", d.overBin);
    if (d.overBin) {
      d.line.style.display = "none";
      d.to = -1;
      return;
    }
    // the nearest item along the list's direction, and which side of it
    let best = -1;
    let dist = Infinity;
    let before = true;
    d.sibs.forEach((s, i) => {
      const r = s.getBoundingClientRect();
      const inside = d.horiz ? e.clientX >= r.left && e.clientX <= r.right && e.clientY >= r.top && e.clientY <= r.bottom : e.clientY >= r.top && e.clientY <= r.bottom;
      const c = d.horiz ? Math.hypot(e.clientX - (r.left + r.width / 2), e.clientY - (r.top + r.height / 2)) : Math.abs(e.clientY - (r.top + r.height / 2));
      const dd = inside ? -1 : c;
      if (dd < dist) {
        dist = dd;
        best = i;
        before = d.horiz ? (pageRtl ? e.clientX > r.left + r.width / 2 : e.clientX < r.left + r.width / 2) : e.clientY < r.top + r.height / 2;
      }
    });
    if (best < 0) return;
    let to = before ? best : best + 1;
    if (to > d.from) to--;
    if (to === d.from) {
      d.line.style.display = "none";
      d.to = -1;
      return;
    }
    d.to = to;
    const r = d.sibs[best].getBoundingClientRect();
    const ls = d.line.style;
    ls.display = "block";
    if (d.horiz) {
      const atStart = before !== pageRtl; // the line goes on the item's left edge
      ls.width = "3px";
      ls.height = r.height + "px";
      ls.top = r.top + scrollY + "px";
      ls.left = (atStart ? r.left - 5 : r.right + 2) + scrollX + "px";
    } else {
      ls.height = "3px";
      ls.width = r.width + "px";
      ls.left = r.left + scrollX + "px";
      ls.top = (before ? r.top - 5 : r.bottom + 2) + scrollY + "px";
    }
  }
  function stopDrag(): Drag | null {
    const d = drag;
    drag = null;
    doc.removeEventListener("pointermove", dragMove, true);
    doc.removeEventListener("pointerup", dragEnd, true);
    doc.removeEventListener("pointercancel", dragCancel, true);
    doc.removeEventListener("keydown", dragKey, true);
    if (!d) return null;
    try {
      d.grip.releasePointerCapture(d.pid);
    } catch {
      /* already released */
    }
    d.item.classList.remove("lnkby-dragging");
    doc.documentElement.classList.remove("lnkby-grabbing");
    d.line.remove();
    d.bin.remove();
    return d;
  }
  function dragEnd(e: PointerEvent) {
    e.preventDefault();
    const d = stopDrag();
    if (!d) return;
    justDragged = true;
    setTimeout(() => (justDragged = false), 0);
    if (d.overBin) send({ type: "op", op: "remove", list: d.list, index: d.index });
    else if (d.to >= 0) send({ type: "op", op: "move", list: d.list, index: d.index, to: d.to });
  }
  function dragCancel() {
    stopDrag();
  }
  function dragKey(e: KeyboardEvent) {
    if (e.key !== "Escape") return;
    e.preventDefault();
    e.stopPropagation();
    stopDrag();
  }

  // ---- per-item toolbar ----
  function tools(item: HTMLElement, list: string, index: number) {
    const bar = make("div", "lnkby-tools");
    bar.contentEditable = "false";
    const btn = (label: string, title: string, fn: (b: HTMLButtonElement) => void, disabled?: boolean) => {
      const b = make("button");
      b.type = "button";
      b.textContent = label;
      b.title = title;
      b.setAttribute("aria-label", title);
      if (disabled) b.disabled = true;
      b.addEventListener("click", (e) => {
        e.preventDefault();
        e.stopPropagation();
        fn(b);
      });
      bar.appendChild(b);
      return b;
    };
    const grip = make("button", "lnkby-grip");
    grip.type = "button";
    grip.textContent = "⠿";
    grip.title = cfg.str.drag;
    grip.setAttribute("aria-label", cfg.str.drag);
    grip.addEventListener("pointerdown", (e) => {
      if (e.button === 0) startDrag(e, item, list, index, grip);
    });
    grip.addEventListener("click", (e) => {
      e.preventDefault();
      e.stopPropagation();
    });
    bar.appendChild(grip);
    const imageField = item.getAttribute("data-image-field");
    if (imageField) btn("🖼", cfg.str.picture, () => send({ type: "itemImage", list, index, field: imageField }));
    if (item.hasAttribute("data-url-field")) btn("🔗", cfg.str.link, (b) => urlPopover(b, item, list, index));
    const typeField = item.getAttribute("data-type-field");
    if (typeField && cfg.types.length) {
      const sel = make("select");
      sel.title = cfg.str.answerType;
      sel.setAttribute("aria-label", cfg.str.answerType);
      for (const tp of cfg.types) {
        const o = make("option");
        o.value = tp.value;
        o.textContent = tp.label;
        sel.appendChild(o);
      }
      sel.value = item.getAttribute("data-type") || "text";
      if (sel.selectedIndex < 0) sel.value = "text";
      sel.addEventListener("change", () => send({ type: "item", list, index, field: typeField, value: sel.value, reload: true }));
      sel.addEventListener("click", (e) => e.stopPropagation());
      bar.appendChild(sel);
    }
    if (item.hasAttribute("data-cats-field") && cfg.cats) btn("🏷", cfg.str.categories, (b) => catsPopover(b, item, index));
    const siblings = itemsOf(list);
    const pos = siblings.indexOf(item);
    btn("↑", cfg.str.moveUp, () => send({ type: "op", op: "up", list, index }), pos <= 0);
    btn("↓", cfg.str.moveDown, () => send({ type: "op", op: "down", list, index }), pos >= siblings.length - 1);
    const box = item.closest("[data-list-box]");
    const max = Number((box && box.getAttribute("data-list-max")) || 0);
    btn("⧉", cfg.str.duplicate, () => send({ type: "op", op: "dup", list, index }), !!max && siblings.length >= max);
    btn("✕", cfg.str.remove, () => send({ type: "op", op: "remove", list, index }));
    item.appendChild(bar);
  }

  doc.querySelectorAll<HTMLElement>("[data-list][data-index]").forEach((item) => {
    const list = item.getAttribute("data-list") || "";
    const index = Number(item.getAttribute("data-index"));
    const L = cfg.lists[list] || { labels: {}, multiline: [], add: "" };
    item.querySelectorAll<HTMLElement>("[data-item-field]").forEach((el) => {
      const field = el.getAttribute("data-item-field") || "";
      editable(el, {
        ph: L.labels[field] || field,
        multiline: L.multiline.indexOf(field) >= 0,
        onValue: (value) => send({ type: "item", list, index, field, value }),
        target: { list, index, field },
      });
    });
    item.querySelectorAll<HTMLElement>("[data-item-image]").forEach((img) => {
      img.classList.add("lnkby-img");
      img.title = cfg.str.picture;
      img.addEventListener("click", (e) => {
        e.preventDefault();
        e.stopPropagation();
        send({ type: "itemImage", list, index, field: img.getAttribute("data-item-image") });
      });
    });
    choices(item, list, index);
    // a click on the item outside its texts shows it in the side panel; on a contact whose address
    // isn't shown on the card (LinkedIn, Telegram, WhatsApp…) it also opens the address field, so the
    // address isn't typed into the label by mistake
    // the item itself can be dragged too, from anywhere that isn't a text, a picture or a control:
    // past a few pixels of movement a press becomes a drag; a plain click still selects
    item.addEventListener("pointerdown", (e) => {
      if (cfg.translating || e.button !== 0 || drag) return;
      const t = e.target as Element;
      if (t.closest("[contenteditable=true],.lnkby-tools,.lnkby-tags,.lnkby-img,.lnkby-pop,button,input,select,textarea,img")) return;
      const x0 = e.clientX;
      const y0 = e.clientY;
      const off = () => {
        doc.removeEventListener("pointermove", mv, true);
        doc.removeEventListener("pointerup", off, true);
        doc.removeEventListener("pointercancel", off, true);
      };
      const mv = (ev: PointerEvent) => {
        if (Math.abs(ev.clientX - x0) + Math.abs(ev.clientY - y0) < 6) return;
        off();
        startDrag(ev, item, list, index, item);
        dragMove(ev);
      };
      doc.addEventListener("pointermove", mv, true);
      doc.addEventListener("pointerup", off, true);
      doc.addEventListener("pointercancel", off, true);
    });
    item.addEventListener("click", (e) => {
      if (justDragged) return;
      const t = e.target as Element;
      if (t.closest("[contenteditable=true],.lnkby-tools,.lnkby-tags,.lnkby-img")) return;
      select(item, list, index);
      send({ type: "focus", list, index });
      if (!cfg.translating && item.getAttribute("data-url-field") === "value" && !item.querySelector('[data-item-field="value"]')) {
        urlPopover(item, item, list, index);
      }
    });
    if (item.hasAttribute("data-cats-field") && cfg.cats) renderTags(item, index);
    if (!cfg.translating) tools(item, list, index);
  });

  // ---- "+ Add …" after each list ----
  if (!cfg.translating) {
    doc.querySelectorAll<HTMLElement>("[data-list-box]").forEach((box) => {
      const list = box.getAttribute("data-list-box") || "";
      const L = cfg.lists[list];
      if (!L) return;
      const its = itemsOf(list);
      const max = Number(box.getAttribute("data-list-max") || 0);
      if (max && its.length >= max) return;
      const b = make("button", "lnkby-add");
      b.type = "button";
      b.textContent = L.add;
      b.contentEditable = "false";
      b.addEventListener("click", (e) => {
        e.preventDefault();
        e.stopPropagation();
        if (L.kinds && L.kinds.length) kindsPopover(b, list, L.kinds);
        else send({ type: "op", op: "add", list });
      });
      const last = its[its.length - 1];
      if (last) last.after(b);
      else box.prepend(b);
    });
    // the link hub's buttons are short links with conditions: added in the editor's Links dialog
    doc.querySelectorAll<HTMLElement>("[data-lnkby-add]").forEach((box) => {
      const b = make("button", "lnkby-add");
      b.type = "button";
      b.textContent = cfg.str.addLink;
      b.title = cfg.str.linkTitle;
      b.style.maxWidth = "420px";
      b.style.marginTop = "4px";
      b.addEventListener("click", (e) => {
        e.preventDefault();
        send({ type: "links" });
      });
      box.after(b);
    });
  }

  // ---- messages from the editor ----
  function find(t: PreviewTarget): HTMLElement | null {
    if (t.key) return doc.querySelector<HTMLElement>(`[data-field="${esc(t.key)}"]`);
    if (!t.list) return null;
    const item = doc.querySelector<HTMLElement>(`[data-list="${esc(t.list)}"][data-index="${t.index}"]`);
    if (!item || !t.field) return item;
    return item.querySelector<HTMLElement>(`[data-item-field="${esc(t.field)}"],[data-choices="${esc(t.field)}"],[data-item-image="${esc(t.field)}"]`) || item;
  }
  let hlTimer = 0;
  window.addEventListener("message", (e) => {
    if (e.source !== parent) return;
    const d = e.data as { lnkbyHighlight?: PreviewTarget; lnkbyCats?: PreviewCats[]; assign?: { index: number; id: string }; lnkbyDocBusy?: string | null } | null;
    if (!d) return;
    if (d.lnkbyDocBusy !== undefined) {
      // the editor is uploading / rendering a PDF: shown over the whole page
      docBusy = !!d.lnkbyDocBusy;
      showZone(d.lnkbyDocBusy || null);
    }
    if (d.lnkbyHighlight) {
      const el = find(d.lnkbyHighlight);
      doc.querySelectorAll(".lnkby-hl").forEach((n) => n.classList.remove("lnkby-hl"));
      if (!el) return;
      el.classList.add("lnkby-hl");
      el.scrollIntoView({ block: "nearest", behavior: "smooth" });
      clearTimeout(hlTimer);
      hlTimer = window.setTimeout(() => el.classList.remove("lnkby-hl"), 1600);
    }
    if (d.lnkbyCats) {
      cfg.cats = d.lnkbyCats;
      catsChanged = true;
      if (d.assign) {
        const item = doc.querySelector<HTMLElement>(`[data-list="items"][data-index="${d.assign.index}"]`);
        if (item) {
          const ids = itemCatIds(item);
          if (ids.indexOf(d.assign.id) < 0) item.setAttribute("data-cats", ids.concat(d.assign.id).join(" "));
        }
      }
      doc.querySelectorAll<HTMLElement>("[data-cats-field]").forEach((item) => renderTags(item, Number(item.getAttribute("data-index"))));
      if (pop && catsOpen) fillCats(pop);
    }
  });

  // ---- scroll position and focus across reloads ----
  let ticking = false;
  addEventListener("scroll", () => {
    if (ticking) return;
    ticking = true;
    setTimeout(() => {
      ticking = false;
      send({ type: "scroll", y: scrollY });
    }, 120);
  });
  const restore = () => {
    if (cfg.scrollY) scrollTo(0, cfg.scrollY);
  };
  restore();
  addEventListener("load", restore);
  if (cfg.focus) {
    const el = find(cfg.focus);
    if (el && el.isContentEditable) caretEnd(el, cfg.focus.select);
    else if (el) {
      el.scrollIntoView({ block: "nearest" });
      if (cfg.focus.url && el.hasAttribute("data-url-field")) urlPopover(el, el, cfg.focus.list || "", cfg.focus.index || 0);
    }
  }
}

// The <script> to inject into the preview.
export function previewEditorScript(cfg: PreviewCfg): string {
  const code = `(${previewEditor.toString()})(${JSON.stringify(cfg)});`;
  return `<script>${code.replace(/<\/(script)/gi, "<\\/$1").replace(/<!--/g, "<\\!--")}</script>`;
}
