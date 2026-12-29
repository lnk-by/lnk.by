import { useCallback, useEffect, useRef, useState, type ChangeEvent, type CSSProperties, type PointerEvent as ReactPointerEvent } from "react";
import { useNavigate, useParams, useSearchParams } from "react-router-dom";
import { api } from "../api/client";
import { useConfirm } from "../components/Confirm";
import { RouterEditor } from "../components/RouterEditor";
import { LinksEditor } from "../components/LinksEditor";
import { ChannelsEditor, channelTypes, newChannel } from "../components/ChannelsEditor";
import { FieldControl, serverLabel } from "../components/FieldControl";
import { ListEditor, PanelSection } from "../components/ListEditor";
import { CategoriesEditor, CategoryPicker, useDeleteCategory } from "../components/CategoriesEditor";
import type { Channel } from "../api/types";
import { ensureActiveOrg } from "../lib/org";
import { dir as uiDir, fmtNum, t } from "../lib/i18n";
import { addLanguage, copyTexts, makeDefault, missingCount, pageLanguages, removeLanguage, setOnlyLanguage, translatable } from "../lib/pageLangs";
import { LINKS, applyListOp, hasContent, linkRows, listItems, setItemField, type Item, type ListOp } from "../lib/pageLists";
import { GROUPS, addCategory, catsView, newId, renameCat, setItemCat } from "../lib/menuCats";
import { previewEditorScript, type PreviewCfg, type PreviewTarget } from "../lib/previewEditor";
import { PageLangOptions, langName } from "../components/PageLangOptions";
import type { LandingPage, PageConfig, PageTemplate, TemplateField } from "../api/types";
import { rich } from "../lib/rich";
import { PASSWORD_TEMPLATE } from "../lib/passwordPage";
import { UsageMeter } from "../components/UsageMeter";
import { LimitNudge } from "../components/LimitNudge";
import { useUsage } from "../lib/useUsage";

// A message from the preview's in-place editor (lib/previewEditor).
type PreviewMsg = PreviewTarget & {
  type: "field" | "image" | "item" | "itemImage" | "op" | "focus" | "scroll" | "links" | "cat" | "reload" | "doc" | "docFile";
  // "docFile": a PDF dropped on the preview, as its bytes (the frame alone may read the dropped file)
  data?: ArrayBuffer;
  mime?: string;
  error?: boolean;
  value?: string;
  reload?: boolean;
  op?: string;
  kind?: string;
  y?: number;
  id?: string;
  on?: boolean;
  groupId?: string;
  name?: string;
  to?: number; // "move": the position the item ends up at
};

const str = (v: unknown) => (typeof v === "string" ? v : "");

// The side panel's width: standard, wide, any width dragged to, or collapsed; remembered per browser.
const PANEL_KEY = "lnkby.editor.panel";
const PANEL_STD = 340;
const PANEL_MIN = 260;
const PANEL_COLLAPSED = 46;
function loadPanel(): { w: number; collapsed: boolean } {
  try {
    const v = JSON.parse(localStorage.getItem(PANEL_KEY) || "null") as { w?: unknown; collapsed?: unknown } | null;
    if (v && typeof v.w === "number" && v.w >= PANEL_MIN) return { w: Math.round(v.w), collapsed: !!v.collapsed };
  } catch {
    /* a bad value: use the default */
  }
  return { w: PANEL_STD, collapsed: false };
}

function toHex(v: string): string {
  return /^#[0-9a-fA-F]{6}$/.test(v) ? v : "#1b35e0";
}

export default function PageEditor() {
  const { id } = useParams<{ id: string }>();
  const navigate = useNavigate();
  const confirm = useConfirm();
  const deleteCat = useDeleteCategory();
  const [searchParams] = useSearchParams();
  // When opened from a link's 🪪 button, `from` is that link's key — enables Back-to-link + Detach.
  const from = searchParams.get("from");

  const [page, setPage] = useState<LandingPage | null>(null);
  const [schema, setSchema] = useState<PageTemplate | null>(null);
  const [name, setName] = useState("");
  const [config, setConfig] = useState<PageConfig>({});
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const meters = useUsage(); // upload storage
  const reloadMeters = meters.reload;
  const [dirty, setDirty] = useState(false);
  const [linksOpen, setLinksOpen] = useState(false); // the link hub's Links (router) dialog
  const [editLang, setEditLang] = useState(""); // the page language being edited ("" = the default)
  const [note, setNote] = useState<string | null>(null); // the outcome of copying texts from another page
  // the side panel's expanded list section and item (a click in the preview opens them)
  const [openSec, setOpenSec] = useState<string | null>(null);
  const [openItem, setOpenItem] = useState<{ list: string; index: number } | null>(null);
  const [reveal, setReveal] = useState<{ id: string; n: number } | null>(null);
  const [tick, setTick] = useState(0); // bumped to re-render the preview without a config change

  const [previewHtml, setPreviewHtml] = useState("");
  const [previewErr, setPreviewErr] = useState<string | null>(null);

  // Configs whose change the preview already shows (a text typed in place): no reload for them, which
  // would lose the caret. Anything else (pictures, colours, structure, side-panel edits) re-renders.
  const shown = useRef(new WeakSet<PageConfig>());
  const lastRender = useRef({ lang: "", tick: -1 });
  const scrollY = useRef(0); // the preview's scroll position, restored after a reload
  const pendingFocus = useRef<PreviewCfg["focus"]>(null); // what to focus in the next preview (a new item)
  const catsPush = useRef<{ assign?: { index: number; id: string } } | null>(null);
  const imgInput = useRef<HTMLInputElement>(null);
  const pendingImg = useRef<PreviewTarget | null>(null);
  const docInput = useRef<HTMLInputElement>(null);
  const pendingDoc = useRef<string | null>(null); // the document field a click in the preview picks a PDF for
  const docBusy = useRef(false);
  const frameRef = useRef<HTMLIFrameElement>(null);

  // ---- side panel size ----
  const [panel, setPanel] = useState(loadPanel);
  const [resizing, setResizing] = useState(false);
  const bodyRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    localStorage.setItem(PANEL_KEY, JSON.stringify(panel));
  }, [panel]);
  const bodyW = () => bodyRef.current?.clientWidth ?? window.innerWidth;
  const maxPanel = () => Math.max(PANEL_MIN, bodyW() - 360); // leave the preview room
  const widePanel = () => Math.max(PANEL_STD + 120, Math.min(760, Math.round(bodyW() * 0.5)));
  const panelW = panel.collapsed ? PANEL_COLLAPSED : Math.min(panel.w, maxPanel());
  // Dragging the panel's edge: listen on the whole document until the button is released (the preview
  // stops taking pointer events meanwhile, so the drag isn't lost over it).
  function resizeStart(e: ReactPointerEvent<HTMLDivElement>) {
    if (e.button !== 0) return;
    e.preventDefault();
    setResizing(true);
    const move = (ev: PointerEvent) => {
      if (!bodyRef.current) return;
      const r = bodyRef.current.getBoundingClientRect();
      const w = uiDir() === "rtl" ? ev.clientX - r.left : r.right - ev.clientX; // the panel is on the inline end
      setPanel({ w: Math.round(Math.max(PANEL_MIN, Math.min(maxPanel(), w))), collapsed: false });
    };
    const end = () => {
      document.removeEventListener("pointermove", move);
      document.removeEventListener("pointerup", end);
      document.removeEventListener("pointercancel", end);
      setResizing(false);
    };
    document.addEventListener("pointermove", move);
    document.addEventListener("pointerup", end);
    document.addEventListener("pointercancel", end);
  }
  const configRef = useRef(config);
  configRef.current = config;

  // Page languages: the default (first) edits every value; another language edits only the texts,
  // stored as "<key>@<lang>" (see lib/pageLangs).
  const langs = pageLanguages(config);
  const defLang = langs[0];
  const lang = langs.includes(editLang) ? editLang : defLang;
  const translating = lang !== defLang;
  const fields = schema?.fields ?? [];
  const textFields = new Set(fields.filter(translatable).map((f) => f.key));
  const keyOf = (key: string) => (translating && textFields.has(key) ? `${key}@${lang}` : key);
  const isMenu = page?.template === "menu";

  // The item fields of a list, and whether one of them is a text (translated per language).
  const channelsKey = fields.find((f) => f.type === "channels")?.key;
  const itemFields = (list: string): TemplateField[] => fields.find((f) => f.key === list)?.item ?? [];
  const isItemText = (list: string, field: string) =>
    list === LINKS || list === channelsKey ? field === "label" : itemFields(list).some((f) => f.key === field && translatable(f));
  const itemKey = (list: string, field: string) => (translating && isItemText(list, field) ? `${field}@${lang}` : field);

  // ---- load ----
  useEffect(() => {
    let alive = true;
    (async () => {
      if (!id) return;
      try {
        await ensureActiveOrg();
        const [p, tmpls] = await Promise.all([api.getPage(id), api.pageTemplates()]);
        if (!alive) return;
        setPage(p);
        setName(p.name);
        setConfig(p.configuration ?? {});
        setSchema(tmpls.find((t) => t.name === p.template) ?? null);
      } catch (e) {
        if (alive) setError(e instanceof Error ? e.message : t("Couldn't load the page."));
      } finally {
        if (alive) setLoading(false);
      }
    })();
    return () => {
      alive = false;
    };
  }, [id]);

  // What the preview's in-place editor needs: placeholders, which texts are multi-line, the lists'
  // add buttons, the form's answer types, the menu's categories and the UI's own words.
  function previewCfg(cfg: PageConfig): PreviewCfg {
    const labels: Record<string, string> = {};
    fields.forEach((f) => { labels[f.key] = serverLabel(f.label); });
    const lists: PreviewCfg["lists"] = {};
    for (const f of fields) {
      if (f.type === "list") {
        const ls: Record<string, string> = {};
        (f.item ?? []).forEach((x) => { ls[x.key] = serverLabel(x.label); });
        lists[f.key] = {
          labels: ls,
          multiline: (f.item ?? []).filter((x) => x.type === "textarea" && x.key !== "options").map((x) => x.key),
          add: page?.template === "menu" ? t("+ Add dish") : page?.template === "form" ? t("+ Add question") : page?.template === "languages" ? t("+ Add language") : t("+ Add item"),
        };
      } else if (f.type === "channels") {
        lists[f.key] = {
          labels: { value: t("Phone or e-mail"), label: t("Label") },
          multiline: [],
          add: t("+ Add channel"),
          kinds: channelTypes().map((c) => ({ value: c.value, label: `${c.icon} ${c.label}` })),
        };
      }
    }
    if (page?.template === "links") lists[LINKS] = { labels: { label: t("Button text") }, multiline: [], add: t("+ Add link") };
    const urls: PreviewCfg["urls"] = { "": { ph: "https://…" } };
    channelTypes().forEach((c) => { urls[c.value] = { title: c.label, ph: c.placeholder, prefix: c.prefix, hint: c.hint, strip: c.value === "telegram" ? "@" : undefined }; });
    const focus = pendingFocus.current;
    pendingFocus.current = null;
    return {
      translating,
      uiDir: uiDir(),
      scrollY: scrollY.current,
      bottomInset: fields.some((f) => f.type === "color") ? 64 : 0,
      focus,
      tips: { password: t("This page only sets how the password prompt looks. The password itself is set on each link: Edit link → Password.") },
      labels,
      multiline: fields.filter((f) => f.type === "textarea").map((f) => f.key),
      lists,
      types: (itemFields("questions").find((f) => f.key === "type")?.options ?? []).map((o) => ({ value: o, label: serverLabel(o) })),
      urls,
      cats: isMenu ? catsView(cfg, lang) : null,
      str: {
        photo: t("Click to add or replace the photo"),
        picture: t("Add or replace the picture"),
        link: t("Link address"),
        answerType: t("Answer type"),
        categories: t("Categories"),
        moveUp: t("Move up"),
        moveDown: t("Move down"),
        duplicate: t("Duplicate"),
        remove: t("Remove"),
        ok: t("OK"),
        choice: t("Choice — Enter adds the next"),
        newCategory: t("+ New category (Enter)"),
        rename: t("Rename"),
        delete: t("Delete"),
        noGroups: t("Add category groups in the Categories section of the side panel."),
        addLink: t("+ Add link"),
        linkTitle: t("Each button points at one of your short links."),
        drag: t("Drag to move"),
        dropRemove: t("Drop here to remove"),
        pdf: t("Click to upload a PDF, or drop one here"),
        dropPdf: t("Drop the PDF to upload it"),
      },
    };
  }

  // ---- live preview (debounced) ----
  useEffect(() => {
    if (!page) return;
    const last = lastRender.current;
    if (shown.current.has(config) && last.lang === lang && last.tick === tick) return; // already in the preview
    lastRender.current = { lang, tick };
    const handle = setTimeout(async () => {
      try {
        const html = await api.previewPage(page.template, config, lang, true);
        const script = previewEditorScript(previewCfg(config));
        // a replacer function, so "$&" / "$'" in the (minified) script are inserted literally
        setPreviewHtml(html.includes("</body>") ? html.replace("</body>", () => script + "</body>") : html + script);
        setPreviewErr(null);
      } catch {
        setPreviewErr(t("Preview unavailable — is the server running?"));
      }
    }, 300);
    return () => clearTimeout(handle);
    // previewCfg reads the same state; listing it would re-render on every keystroke elsewhere
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [page, config, lang, tick, schema]);

  // A config change the preview already shows (typed in place, a category ticked there).
  const editShown = (fn: (c: PageConfig) => PageConfig) => {
    setConfig((c) => {
      const next = fn(c);
      shown.current.add(next);
      return next;
    });
    setDirty(true);
  };
  const edit = (fn: (c: PageConfig) => PageConfig) => {
    setConfig(fn);
    setDirty(true);
  };

  // send the preview its updated categories (after adding or renaming one there)
  useEffect(() => {
    const p = catsPush.current;
    if (!p) return;
    catsPush.current = null;
    frameRef.current?.contentWindow?.postMessage({ lnkbyCats: catsView(config, lang), assign: p.assign }, "*");
  }, [config, lang]);

  // ---- side panel ↔ preview ----
  const highlight = (target: PreviewTarget) => frameRef.current?.contentWindow?.postMessage({ lnkbyHighlight: target }, "*");
  const showInPanel = (m: PreviewTarget) => {
    if (m.list !== undefined && m.index !== undefined) {
      setOpenSec(m.list);
      setOpenItem({ list: m.list, index: m.index });
      setReveal({ id: m.field && m.list !== LINKS && m.list !== channelsKey ? `fld-${m.list}${m.index}-${m.field}` : `li-${m.list}-${m.index}`, n: Date.now() });
    } else if (m.key) {
      setReveal({ id: `fw-${m.key}`, n: Date.now() });
    }
  };
  useEffect(() => {
    if (!reveal) return;
    const raf = requestAnimationFrame(() => {
      const el = document.getElementById(reveal.id);
      const box = (el?.closest(".fld, .pitem") as HTMLElement | null) ?? el;
      if (!box) return;
      box.scrollIntoView({ block: "nearest", behavior: "smooth" });
      box.classList.remove("flash");
      void box.offsetWidth; // restart the animation
      box.classList.add("flash");
    });
    return () => cancelAnimationFrame(raf);
  }, [reveal]);

  // ---- list edits (from the preview and the side panel alike) ----
  function newItem(list: string, kind?: string): Item {
    if (list === channelsKey) return newChannel(kind) as unknown as Item;
    if (list === LINKS) return { label: t("New link"), url: "" };
    const it: Item = {};
    for (const f of itemFields(list)) if (f.type !== "image" && f.type !== "categories") it[f.key] = f.type === "select" ? (f.options?.[0] ?? "") : "";
    return it;
  }
  // the text to focus in a new item
  function firstText(list: string, kind?: string): string | undefined {
    if (list === LINKS) return "label";
    if (list === channelsKey) return kind === "phone" || kind === "email" || !kind ? "value" : undefined; // others: the address
    return itemFields(list).find((f) => f.type === "text")?.key;
  }

  async function listOp(list: string, op: ListOp, index: number, kind?: string, to?: number) {
    const cur = configRef.current;
    if (op === "remove") {
      const it = list === LINKS ? linkRows(cur).find((r) => r.slot === index) : listItems(cur, list)[index];
      if (hasContent(it)) {
        const ok = await confirm({ title: t("Remove this item?"), confirmLabel: t("Remove"), danger: true });
        if (!ok) return;
      }
    }
    const res = applyListOp(configRef.current, list, op, index, op === "add" ? newItem(list, kind) : undefined, to);
    if (res.config === configRef.current) return;
    setConfig(res.config);
    setDirty(true);
    if (op === "remove") {
      setOpenItem(null);
      return;
    }
    const field = op === "add" ? firstText(list, kind) : undefined;
    pendingFocus.current = op !== "add" ? null : field ? { list, index: res.focus, field, select: list === LINKS } : { list, index: res.focus, url: true };
    setOpenSec(list);
    setOpenItem({ list, index: res.focus });
  }

  const setItem = (list: string, index: number, key: string, value: unknown) => edit((c) => setItemField(c, list, index, key, value));

  // ---- messages from the preview ----
  const onPreview = useRef<(m: PreviewMsg) => void>(() => {});
  onPreview.current = (m: PreviewMsg) => {
    switch (m.type) {
      case "field": // a text typed in place: already in the preview
        if (m.key) editShown((c) => ({ ...c, [keyOf(m.key!)]: m.value ?? "" }));
        return;
      case "item":
        if (m.list === undefined || m.index === undefined || !m.field) return;
        {
          const k = itemKey(m.list, m.field);
          const fn = (c: PageConfig) => setItemField(c, m.list!, m.index!, k, m.value ?? "");
          if (m.reload) edit(fn);
          else editShown(fn);
        }
        return;
      case "image":
      case "itemImage":
        pendingImg.current = m.type === "image" ? { key: m.key } : { list: m.list, index: m.index, field: m.field };
        imgInput.current?.click();
        return;
      case "doc":
        if (!m.key || docBusy.current) return;
        pendingDoc.current = m.key;
        docInput.current?.click();
        return;
      case "docFile":
        if (!m.key) return;
        if (m.error || !(m.data instanceof ArrayBuffer)) {
          setError(t("Couldn't read the dropped file."));
          return;
        }
        void uploadDoc(m.key, new File([m.data], m.name || "document.pdf", { type: m.mime || "application/pdf" }));
        return;
      case "op":
        if (m.list !== undefined && m.op) void listOp(m.list, m.op as ListOp, m.index ?? 0, m.kind, m.to);
        return;
      case "focus":
        showInPanel(m);
        return;
      case "scroll":
        scrollY.current = m.y ?? 0;
        return;
      case "links":
        setLinksOpen(true);
        return;
      case "reload":
        setTick((n) => n + 1);
        return;
      case "cat":
        void onCategory(m);
        return;
    }
  };
  useEffect(() => {
    function onMessage(e: MessageEvent) {
      if (!frameRef.current || e.source !== frameRef.current.contentWindow) return;
      const m = (e.data as { lnkby?: PreviewMsg } | null)?.lnkby;
      if (m && typeof m.type === "string") onPreview.current(m);
    }
    window.addEventListener("message", onMessage);
    return () => window.removeEventListener("message", onMessage);
  }, []);

  // a dish's categories changed in the preview's category menu
  async function onCategory(m: PreviewMsg) {
    switch (m.op) {
      case "toggle":
        if (m.index !== undefined && m.id) editShown((c) => setItemCat(c, m.index!, m.id!, !!m.on));
        return;
      case "add": {
        if (!m.groupId || !m.name) return;
        const id = newId(configRef.current);
        catsPush.current = { assign: m.index !== undefined ? { index: m.index, id } : undefined };
        editShown((c) => addCategory(c, m.groupId!, m.name!, m.index, id).config);
        return;
      }
      case "rename":
        if (!m.id || !m.name) return;
        catsPush.current = {};
        editShown((c) => renameCat(c, m.id!, m.name!, translating ? lang : undefined));
        return;
      case "delete": {
        if (!m.id) return;
        const next = await deleteCat(configRef.current, m.id, false);
        if (next) updateConfig(next);
        return;
      }
    }
  }

  // upload picked for an image clicked in the preview
  async function onImagePicked(e: ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    const target = pendingImg.current;
    e.target.value = ""; // allow re-selecting the same file
    pendingImg.current = null;
    if (!file || !target) return;
    try {
      const { path } = await api.uploadImage(file);
      reloadMeters();
      if (target.key) setField(target.key, path); // re-renders the preview with the new image
      else if (target.list !== undefined && target.index !== undefined && target.field) setItem(target.list, target.index, target.field, path);
    } catch (ex) {
      setError(ex instanceof Error ? ex.message : t("Image upload failed."));
    }
  }

  // a brochure's PDF picked by clicking the preview's placeholder, or dropped on it: uploaded and rendered
  // (seconds), progress shown over the preview's document area; in a translation, that language's PDF
  async function uploadDoc(key: string, file: File) {
    if (docBusy.current) return;
    if (!/\.pdf$/i.test(file.name) && file.type !== "application/pdf") {
      setError(t("Only PDF files can be shown here."));
      return;
    }
    const frame = () => frameRef.current?.contentWindow;
    const busy = (label: string | null) => frame()?.postMessage({ lnkbyDocBusy: label }, "*");
    docBusy.current = true;
    setError(null);
    busy(t("Rendering pages…"));
    try {
      const { document } = await api.uploadDocument(file, config.pdfDownload === "on", (f) => busy(f < 1 ? t("Uploading… {n}%", { n: Math.round(f * 100) }) : t("Rendering pages…")));
      setField(keyOf(key), document); // re-renders the preview with the pages
      reloadMeters();
    } catch (ex) {
      busy(null);
      setError(ex instanceof Error ? ex.message : t("Upload failed."));
    } finally {
      docBusy.current = false;
    }
  }

  // A brochure: a PDF dropped anywhere on the editor outside the preview (the preview frame takes its own
  // drops) uploads it too, instead of the browser opening the file; except on a file input of the panel.
  const docKey = fields.find((f) => f.type === "document")?.key;
  const uploadDocRef = useRef(uploadDoc);
  uploadDocRef.current = uploadDoc;
  useEffect(() => {
    if (!docKey) return;
    const hasFiles = (e: DragEvent) => !!e.dataTransfer && Array.from(e.dataTransfer.types).includes("Files");
    const onFileInput = (e: DragEvent) => e.target instanceof HTMLInputElement && e.target.type === "file";
    const over = (e: DragEvent) => {
      if (!hasFiles(e) || onFileInput(e)) return;
      e.preventDefault();
      if (e.dataTransfer) e.dataTransfer.dropEffect = docBusy.current ? "none" : "copy";
    };
    const drop = (e: DragEvent) => {
      if (!hasFiles(e) || onFileInput(e)) return;
      e.preventDefault();
      const file = e.dataTransfer?.files[0];
      if (file) void uploadDocRef.current(docKey, file);
    };
    window.addEventListener("dragover", over);
    window.addEventListener("drop", drop);
    return () => {
      window.removeEventListener("dragover", over);
      window.removeEventListener("drop", drop);
    };
  }, [docKey]);

  function onDocPicked(e: ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    const key = pendingDoc.current;
    e.target.value = "";
    pendingDoc.current = null;
    if (file && key) void uploadDoc(key, file);
  }

  const setField = useCallback((key: string, value: string) => {
    setConfig((c) => ({ ...c, [key]: value }));
    setDirty(true);
  }, []);

  const updateConfig = (next: PageConfig) => {
    setConfig(next);
    setDirty(true);
  };

  // Pages of the same type that can give this page their texts as a translation (loaded when a
  // translation tab is first opened).
  const [otherPages, setOtherPages] = useState<LandingPage[] | null>(null);
  useEffect(() => {
    if (!translating || otherPages) return;
    api.listPages().then(setOtherPages, () => setOtherPages([]));
  }, [translating, otherPages]);
  const copySources = (otherPages ?? []).filter((p) => p.id !== page?.id && p.template === page?.template);

  async function copyFrom(src: LandingPage) {
    if (!schema) return;
    const res = copyTexts(config, schema.fields, lang, src.configuration ?? {});
    if (!res.copied) {
      setNote(t("“{page}” has no texts to copy.", { page: src.name }));
      return;
    }
    if (res.replaced) {
      const ok = await confirm({
        title: t("Replace {language} texts?", { language: langName(lang) }),
        body: t("{count} texts you have already translated are replaced by those of “{page}”.", { count: res.replaced, page: src.name }),
        confirmLabel: t("Replace"),
      });
      if (!ok) return;
    }
    updateConfig(res.config);
    setNote(
      res.unmatched
        ? t("Copied {count} texts from “{page}”. It has more list items than this page; add items here and copy again to get them.", { count: res.copied, page: src.name })
        : t("Copied {count} texts from “{page}”.", { count: res.copied, page: src.name }),
    );
  }

  async function dropLanguage(l: string) {
    if (!schema) return;
    const ok = await confirm({
      title: t("Remove {language}?", { language: langName(l) }),
      body: t("Its translations on this page are deleted."),
      confirmLabel: t("Remove"),
      danger: true,
    });
    if (!ok) return;
    updateConfig(removeLanguage(config, schema.fields, l));
    setEditLang("");
  }

  async function save() {
    if (!page) return;
    setSaving(true);
    setError(null);
    try {
      const updated = await api.updatePage(page.id, { name, template: page.template, configuration: config });
      setPage(updated);
      setDirty(false);
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Save failed."));
    } finally {
      setSaving(false);
    }
  }

  async function detach() {
    if (!from) return;
    const ok = await confirm({
      title: t("Detach this page?"),
      body: <>{rich(t("Link {key} will stop showing this page and fall back to its own target. The page itself is kept."), { key: <strong dir="ltr">{from}</strong> })}</>,
      confirmLabel: t("Detach"),
    });
    if (!ok) return;
    try {
      await api.attachLandingPage(from, null);
      navigate(`/?focus=${encodeURIComponent(from)}`);
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Couldn't detach the page."));
    }
  }

  async function removePage() {
    if (!page) return;
    const ok = await confirm({
      title: t("Delete page?"),
      body: <>{rich(t("{name} will be permanently deleted and detached from any links using it."), { name: <strong>{name || page.name}</strong> })}</>,
      confirmLabel: t("Delete"),
      danger: true,
    });
    if (!ok) return;
    try {
      await api.deletePage(page.id);
      navigate(from ? `/?focus=${encodeURIComponent(from)}` : "/pages");
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Couldn't delete the page."));
    }
  }

  if (loading) {
    return <div className="editor-loading"><span className="spinner" /> {t("Loading…")}</div>;
  }
  if (!page) {
    return (
      <div className="editor-loading">
        <p>{error ?? t("Page not found.")}</p>
        <button className="btn btn-ghost" onClick={() => navigate("/pages")}>{t("← Back to Pages")}</button>
      </div>
    );
  }

  const colorFields = fields.filter((f) => f.type === "color");
  const tr = translating ? lang : undefined;
  const sectionProps = (key: string, title: string, count: number) => ({
    id: key,
    title,
    count,
    open: openSec === key,
    onToggle: () => setOpenSec(openSec === key ? null : key),
  });
  const itemOpen = (list: string) => (openItem?.list === list ? openItem.index : null);
  const setItemOpen = (list: string) => (i: number | null) => setOpenItem(i === null ? null : { list, index: i });
  const summary = (list: string) => (it: Item, l?: string) => {
    const pick = (k: string) => (l && str(it[`${k}@${l}`]).trim()) || str(it[k]);
    if (list === "items" && page.template === "languages") return it.lang ? langName(str(it.lang)) : "";
    if (list === "questions") return pick("label");
    return pick("title") || pick("name") || pick("label");
  };

  // The side panel: the page's own fields in schema order, its lists as expandable sections. The
  // link-in-bio link1..5 fields are one "Links" section; in another language only texts show.
  const panelFields = fields.filter((f) => {
    if (page.template === "links" && /^link\d/.test(f.key)) return false;
    if (!translating) return true;
    if (translatable(f)) return true;
    if (f.type === "list") return (f.item ?? []).some(translatable) && listItems(config, f.key).length > 0;
    if (f.type === "channels") return listItems(config, f.key).length > 0;
    if (f.type === "categoryGroups") return listItems(config, f.key).length > 0;
    return false;
  });

  return (
    <div className="editor">
      <header className="editor-top">
        <button className="iconbtn" onClick={() => navigate(from ? `/?focus=${encodeURIComponent(from)}` : "/pages")}>{from ? t("← Back to link") : t("← Pages")}</button>
        <input className="editor-name" value={name} onChange={(e) => { setName(e.target.value); setDirty(true); }} aria-label={t("Page name")} />
        <span className="pill mono" dir="ltr">{page.template}</span>
        <div className="editor-top-right">
          {/* A password page is shown by protected links' password gate, not at its own address. */}
          {page.url && page.template !== PASSWORD_TEMPLATE && <a className="iconbtn" href={page.url} target="_blank" rel="noopener">{t("Open ↗")}</a>}
          {page.template !== PASSWORD_TEMPLATE && <button className="iconbtn" onClick={() => navigate(`/analytics/flows/page/${page.id}`)} title={t("Where this page's visitors went next")}>{t("Flow")}</button>}
          {from && <button className="iconbtn" onClick={() => void detach()} title={t("Detach from {key}", { key: from })}>{t("Detach")}</button>}
          <button className="iconbtn danger" onClick={() => void removePage()} title={t("Delete this page")}>{t("Delete")}</button>
          <button className="btn btn-primary btn-sm" onClick={() => void save()} disabled={saving || !dirty}>
            {saving ? <span className="spinner" /> : dirty ? t("Save") : t("Saved")}
          </button>
        </div>
      </header>

      {error && <div className="err" style={{ margin: "10px 16px 0" }}>{error}</div>}
      {error && <div style={{ margin: "10px 16px 0" }}><LimitNudge error={error} /></div>}
      <div style={{ margin: "6px 16px 0" }}><UsageMeter field="storageMb" state={meters} /></div>
      {page.template === PASSWORD_TEMPLATE && (
        <div className="hint-pill" style={{ margin: "10px 16px 0" }}>
          🔒 {t("Visitors of a password-protected link see this page when you choose it as the link's password page. To use it, open a link's Edit link → Password, set a password and choose this page. Visitors enter the password set on that link, so one page can serve many links with different passwords. The password field, the button and the error message are always there.")}
        </div>
      )}

      <div className={"editor-body" + (resizing ? " resizing" : "")} ref={bodyRef} style={{ "--panel-w": `${panelW}px` } as CSSProperties}>
        <div className="editor-canvas">
          <div className="hint-pill">
            ✏️{" "}
            {!translating && (page.template === "links" || fields.some((f) => f.type === "list" || f.type === "channels"))
              ? t("Click any text to edit · drag an item to move it, or onto the bin to remove it · click an item's edge and press Delete to remove it")
              : t("Click any text to edit · hover an item for its tools · a swatch below to recolor")}
          </div>
          {previewErr ? (
            <div className="empty">{previewErr}</div>
          ) : (
            <div className="preview-stage">
              <iframe ref={frameRef} title={t("Page preview")} className="preview-frame" srcDoc={previewHtml} sandbox="allow-scripts" />
              {colorFields.length > 0 && (
                <div className="color-bar">
                  <span className="color-bar-label">🎨</span>
                  {colorFields.map((f) => (
                    <label key={f.key} className="color-chip" title={serverLabel(f.label)}>
                      <input type="color" value={toHex((config[f.key] as string) ?? "")} onChange={(e) => setField(f.key, e.target.value)} />
                      <span>{serverLabel(f.label)}</span>
                    </label>
                  ))}
                </div>
              )}
            </div>
          )}
          <input ref={imgInput} type="file" accept="image/*" hidden onChange={(e) => void onImagePicked(e)} />
          <input ref={docInput} type="file" accept="application/pdf,.pdf" hidden onChange={onDocPicked} />
        </div>

        {!panel.collapsed && (
          <div
            className="panel-resizer"
            role="separator"
            aria-orientation="vertical"
            aria-label={t("Panel width")}
            title={t("Drag to resize · double-click for standard or wide")}
            onPointerDown={resizeStart}
            onDoubleClick={() => setPanel({ w: panel.w >= widePanel() - 4 ? PANEL_STD : widePanel(), collapsed: false })}
          />
        )}
        <aside className={"editor-panel" + (panel.collapsed ? " collapsed" : "")}>
          <div className="panel-size">
            {panel.collapsed ? (
              <button type="button" className="iconbtn" onClick={() => setPanel({ ...panel, collapsed: false })} title={t("Show the panel")} aria-label={t("Show the panel")}>
                {"«" /* « and » are mirrored in right-to-left text, so they point the right way in both */}
              </button>
            ) : (
              <div className="seg" role="group" aria-label={t("Panel width")}>
                <button type="button" onClick={() => setPanel({ ...panel, collapsed: true })} title={t("Hide the panel")}>» {t("Hide")}</button>
                <button type="button" aria-pressed={panelW === PANEL_STD} onClick={() => setPanel({ w: PANEL_STD, collapsed: false })}>{t("Standard")}</button>
                <button type="button" aria-pressed={panelW === Math.min(widePanel(), maxPanel())} onClick={() => setPanel({ w: widePanel(), collapsed: false })}>{t("Wide")}</button>
              </div>
            )}
          </div>
          {schema && page.template !== "languages" && (
            <div className="fld page-langs">
              <label>{t("Languages")}</label>
              <div className="seg lang-tabs" role="tablist">
                {langs.map((l, i) => {
                  const miss = i ? missingCount(config, schema.fields, l) : 0;
                  return (
                    <button key={l} role="tab" aria-pressed={l === lang} onClick={() => { setEditLang(l); setNote(null); }}>
                      {langName(l)}
                      {i === 0 && langs.length > 1 && <span className="muted"> · {t("default")}</span>}
                      {miss > 0 && <span className="lang-miss" title={t("{count} texts to translate", { count: miss })}>{fmtNum(miss)}</span>}
                    </button>
                  );
                })}
              </div>
              <div className="lang-actions">
                {langs.length === 1 && (
                  <select className="fld-input" aria-label={t("Page language")} value={defLang} onChange={(e) => updateConfig(setOnlyLanguage(config, e.target.value))}>
                    <PageLangOptions current={defLang} />
                  </select>
                )}
                <select className="fld-input" aria-label={t("+ Add a language…")} value="" onChange={(e) => { if (e.target.value) { updateConfig(addLanguage(config, e.target.value)); setEditLang(e.target.value); } }}>
                  <option value="">{t("+ Add a language…")}</option>
                  <PageLangOptions exclude={langs} />
                </select>
                {translating && (
                  <>
                    {copySources.length > 0 && (
                      <select className="fld-input" aria-label={t("Copy texts from another page…")} value="" onChange={(e) => { const src = copySources.find((p) => p.id === e.target.value); if (src) void copyFrom(src); }}>
                        <option value="">{t("Copy texts from another page…")}</option>
                        {copySources.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
                      </select>
                    )}
                    <button className="btn btn-ghost btn-sm" onClick={() => updateConfig(makeDefault(config, schema.fields, lang))}>{t("Make default")}</button>
                    <button className="btn btn-ghost btn-sm danger" onClick={() => void dropLanguage(lang)}>{t("Remove")}</button>
                  </>
                )}
              </div>
              <div className="muted" style={{ fontSize: 12.5, marginTop: 6 }}>
                {translating
                  ? t("Translating to {language}. Empty fields show the {default} text; colors, pictures and links are shared.", { language: langName(lang), default: langName(defLang) })
                  : langs.length > 1
                    ? t("Visitors get the language of their browser and can switch at the top of the page: their own languages as buttons, the others in a list.")
                    : t("Add a language to publish this page in several languages.")}
              </div>
              {note && <div className="muted" role="status" style={{ fontSize: 12.5, marginTop: 6 }}>✓ {note}</div>}
            </div>
          )}
          {!translating && page.template === "linkhub" && (
            <div className="fld">
              <label>{t("Links")} <span className="cls mono" dir="ltr">buttons</span></label>
              <button className="btn btn-ghost btn-sm" onClick={() => setLinksOpen(true)}>
                {!page.routerId ? t("+ Add links") : t("Manage links →")}
              </button>
            </div>
          )}
          {page.template === "links" && (
            <PanelSection {...sectionProps(LINKS, t("Links"), linkRows(config).length)}>
              <LinksEditor
                rows={linkRows(config)}
                lang={tr}
                openItem={itemOpen(LINKS)}
                setOpenItem={setItemOpen(LINKS)}
                onField={(slot, key, v) => setItem(LINKS, slot, key, v)}
                onOp={(op, slot, to) => void listOp(LINKS, op, slot, undefined, to)}
                onHighlight={highlight}
              />
            </PanelSection>
          )}
          {!schema ? (
            <div className="empty">{t("No field schema for template “{template}”.", { template: page.template })}</div>
          ) : (
            panelFields.map((f) =>
              f.type === "channels" ? (
                <PanelSection key={f.key} {...sectionProps(f.key, serverLabel(f.label), ((config[f.key] as Channel[]) ?? []).filter((c) => c.value && c.enabled).length)}>
                  <ChannelsEditor
                    list={f.key}
                    channels={(config[f.key] as Channel[]) ?? []}
                    lang={tr}
                    openItem={itemOpen(f.key)}
                    setOpenItem={setItemOpen(f.key)}
                    onPatch={(i, patch) => edit((c) => ({ ...c, [f.key]: listItems(c, f.key).map((it, j) => (j === i ? { ...it, ...patch } : it)) }))}
                    onOp={(op, i, to) => void listOp(f.key, op, i, undefined, to)}
                    onHighlight={highlight}
                  />
                </PanelSection>
              ) : f.type === "list" ? (
                <PanelSection key={f.key} {...sectionProps(f.key, serverLabel(f.label), listItems(config, f.key).length)}>
                  <ListEditor
                    list={f.key}
                    fields={f.item ?? []}
                    items={listItems(config, f.key)}
                    lang={tr}
                    openItem={itemOpen(f.key)}
                    setOpenItem={setItemOpen(f.key)}
                    onField={(i, key, v) => setItem(f.key, i, key, v)}
                    onOp={(op, i, to) => void listOp(f.key, op, i, undefined, to)}
                    onHighlight={highlight}
                    addLabel={page.template === "menu" ? t("+ Add dish") : page.template === "form" ? t("+ Add question") : page.template === "languages" ? t("+ Add language") : t("+ Add item")}
                    summary={summary(f.key)}
                    renderField={(sub, i) =>
                      sub.type === "categories" ? <CategoryPicker id={`fld-${f.key}${i}-${sub.key}`} config={config} index={i} onChange={updateConfig} /> : undefined
                    }
                  />
                </PanelSection>
              ) : f.type === "categoryGroups" ? (
                <PanelSection key={f.key} {...sectionProps(f.key, serverLabel(f.label), listItems(config, GROUPS).length)}>
                  <CategoriesEditor config={config} lang={tr} suggested={schema.defaults?.[GROUPS]} onChange={updateConfig} />
                </PanelSection>
              ) : (
                <div className="fld" key={f.key} id={`fw-${f.key}`} onFocusCapture={() => highlight({ key: f.key })}>
                  <label htmlFor={`fld-${f.key}`}>{serverLabel(f.label)} <span className="cls mono" dir="ltr">{f.key}</span></label>
                  <FieldControl
                    field={f}
                    value={(config[keyOf(f.key)] as string) ?? ""}
                    placeholder={translating ? ((config[f.key] as string) ?? "") : undefined}
                    onChange={(v) => setField(keyOf(f.key), v)}
                    keepPdf={config.pdfDownload === "on"}
                    selectDefault={!translating && typeof schema?.defaults?.[f.key] === "string" && ((config[f.key] as string) ?? "") === schema.defaults[f.key]}
                  />
                </div>
              ),
            )
          )}
        </aside>
      </div>

      {linksOpen && page.template === "linkhub" && (
        <RouterEditor
          title={t("Links")}
          subtitle={t("Each button points at one of your short links. Add a condition to show it only to some visitors.")}
          name={t("{name} links", { name })}
          mode="pick"
          routerId={page.routerId}
          attach={(rid) => api.attachPageRouter(page.id, rid)}
          onClose={() => setLinksOpen(false)}
          onSaved={(rid) => { setPage((p) => (p ? { ...p, routerId: rid } : p)); setTick((n) => n + 1); }}
        />
      )}
    </div>
  );
}
