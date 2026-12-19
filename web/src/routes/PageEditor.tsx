import { useCallback, useEffect, useRef, useState, type ChangeEvent } from "react";
import { useNavigate, useParams, useSearchParams } from "react-router-dom";
import { api } from "../api/client";
import { useConfirm } from "../components/Confirm";
import { RouterEditor } from "../components/RouterEditor";
import { LinksEditor, type LinkRow } from "../components/LinksEditor";
import { ChannelsEditor } from "../components/ChannelsEditor";
import { FieldControl, serverLabel } from "../components/FieldControl";
import { ListEditor } from "../components/ListEditor";
import type { Channel } from "../api/types";
import { ensureActiveOrg } from "../lib/org";
import { fmtNum, t } from "../lib/i18n";
import { addLanguage, copyTexts, makeDefault, missingCount, pageLanguages, removeLanguage, setOnlyLanguage, translatable } from "../lib/pageLangs";
import { PageLangOptions, langName } from "../components/PageLangOptions";
import type { LandingPage, PageConfig, PageTemplate, TemplateField } from "../api/types";
import { rich } from "../lib/rich";

// Injected into the preview to make it edit-in-place (WYSIWYG): every element with a data-field
// becomes editable — text elements get contenteditable (keystrokes post the new value back),
// images post a click so the editor opens the file picker. Colours have no data-field element,
// so they stay in the side panel. Edits post up to the parent via postMessage.
// A function (not a constant) so its two tooltips are in the current UI language.
const editorScript = () => `<script>
(function () {
  // Never navigate away inside the editor preview. A click on a link-in-bio button (.lnk) opens
  // the Links editor instead — WYSIWYG, like clicking the avatar opens the uploader.
  document.addEventListener('click', function (e) {
    for (var n = e.target; n; n = n.parentNode) {
      if (n.tagName === 'A') {
        e.preventDefault();
        if (n.classList && n.classList.contains('lnk')) parent.postMessage({ lnkbyLinks: true }, '*');
        break;
      }
    }
  }, true);
  function humanize(k) { return k.replace(/[_-]+/g, ' ').replace(/\\b\\w/g, function (c) { return c.toUpperCase(); }); }
  var style = document.createElement('style');
  style.textContent =
    '[data-field]{outline:1px dashed transparent;outline-offset:3px;transition:outline-color .12s, box-shadow .12s}' +
    '.lnkby-text{cursor:text;min-width:1ch}' +
    '.lnkby-text:hover{outline-color:rgba(27,53,224,.45)}' +
    '.lnkby-text:focus{outline:2px solid #1b35e0;outline-offset:3px}' +
    '.lnkby-text:empty::before{content:attr(data-placeholder);color:rgba(27,53,224,.5);font-style:italic;font-weight:400}' +
    '.lnkby-img{cursor:pointer;min-width:64px;min-height:64px}' +
    '.lnkby-img:hover{outline-color:rgba(27,53,224,.55);box-shadow:0 0 0 4px rgba(27,53,224,.12)}' +
    '.lnkby-img:not([src]),.lnkby-img[src=""]{outline:2px dashed rgba(27,53,224,.45);border-radius:10px}' +
    'a.lnk{cursor:pointer}' +
    'a.lnk:hover{outline:2px dashed rgba(27,53,224,.5);outline-offset:3px}';
  document.head.appendChild(style);
  document.querySelectorAll('a.lnk').forEach(function (el) { el.setAttribute('title', ${JSON.stringify(t("Click to edit links"))}); });
  document.querySelectorAll('[data-field]').forEach(function (el) {
    var key = el.getAttribute('data-field');
    if (el.tagName === 'IMG') {
      el.classList.add('lnkby-img');
      el.setAttribute('title', ${JSON.stringify(t("Click to add or replace the photo"))});
      el.addEventListener('click', function (e) { e.preventDefault(); parent.postMessage({ lnkbyField: key, lnkbyImage: true }, '*'); });
    } else {
      el.setAttribute('contenteditable', 'true');
      el.setAttribute('spellcheck', 'false');
      el.setAttribute('data-placeholder', humanize(key)); // replaced by the real field label when it arrives
      el.classList.add('lnkby-text');
      // keep anchor clicks (tel:/mailto:) from navigating while editing
      el.addEventListener('click', function (e) { e.preventDefault(); }, true);
      el.addEventListener('input', function () {
        if (el.innerText.trim() === '') el.innerHTML = ''; // drop the stray <br> so :empty (and the placeholder) apply
        parent.postMessage({ lnkbyField: key, lnkbyValue: el.innerText }, '*');
      });
    }
  });
  // the parent sends the proper field labels to use as placeholders
  window.addEventListener('message', function (e) {
    var labels = e.data && e.data.lnkbyLabels;
    if (!labels) return;
    document.querySelectorAll('[data-field]').forEach(function (el) {
      var k = el.getAttribute('data-field');
      if (labels[k]) el.setAttribute('data-placeholder', labels[k]);
    });
  });
  parent.postMessage({ lnkbyReady: true }, '*');
})();
</script>`;


// A count next to a "Manage … →" button, or "none".
const fmtCount = (n: number) => (n ? fmtNum(n) : t("none"));

function toHex(v: string): string {
  return /^#[0-9a-fA-F]{6}$/.test(v) ? v : "#1b35e0";
}

export default function PageEditor() {
  const { id } = useParams<{ id: string }>();
  const navigate = useNavigate();
  const confirm = useConfirm();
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
  const [dirty, setDirty] = useState(false);
  const [linksOpen, setLinksOpen] = useState(false);
  const [channelsOpen, setChannelsOpen] = useState<string | null>(null); // the key of the channels field being edited
  const [listOpen, setListOpen] = useState<TemplateField | null>(null); // the list/repeater field being edited
  const [editLang, setEditLang] = useState(""); // the page language being edited ("" = the default)
  const [note, setNote] = useState<string | null>(null); // the outcome of copying texts from another page

  const [previewHtml, setPreviewHtml] = useState("");
  const [previewErr, setPreviewErr] = useState<string | null>(null);

  // Inline text edits already show in the iframe, so skip the next server re-render (which would
  // reload the iframe and lose the caret). Non-text changes (image/colour/side-form) re-render.
  const skipPreview = useRef(false);
  const imgInput = useRef<HTMLInputElement>(null);
  const pendingImgField = useRef<string | null>(null);
  const frameRef = useRef<HTMLIFrameElement>(null);

  // Page languages: the default (first) edits every value; another language edits only the texts,
  // stored as "<key>@<lang>" (see lib/pageLangs).
  const langs = pageLanguages(config);
  const defLang = langs[0];
  const lang = langs.includes(editLang) ? editLang : defLang;
  const translating = lang !== defLang;
  const textFields = new Set((schema?.fields ?? []).filter(translatable).map((f) => f.key));
  const keyOf = (key: string) => (translating && textFields.has(key) ? `${key}@${lang}` : key);
  const keyOfRef = useRef(keyOf);
  keyOfRef.current = keyOf;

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

  // ---- live preview (debounced) ----
  useEffect(() => {
    if (!page) return;
    if (skipPreview.current) {
      skipPreview.current = false; // an inline text edit already reflects in the iframe
      return;
    }
    const handle = setTimeout(async () => {
      try {
        const html = await api.previewPage(page.template, config, lang);
        const injected = html.includes("</body>") ? html.replace("</body>", editorScript() + "</body>") : html + editorScript();
        setPreviewHtml(injected);
        setPreviewErr(null);
      } catch {
        setPreviewErr(t("Preview unavailable — is the server running?"));
      }
    }, 300);
    return () => clearTimeout(handle);
  }, [page, config, lang]);

  // ---- edits coming from the preview (inline text, image click, field focus) ----
  useEffect(() => {
    function onMessage(e: MessageEvent) {
      const d = e.data as { lnkbyField?: string; lnkbyValue?: string; lnkbyImage?: boolean; lnkbyReady?: boolean; lnkbyLinks?: boolean } | null;
      if (!d) return;
      if (d.lnkbyLinks) { // a link button in the preview was clicked → open the Links editor
        setLinksOpen(true);
        return;
      }
      if (d.lnkbyReady) {
        // the preview loaded (or reloaded) — hand it the field labels to use as placeholders
        const labels: Record<string, string> = {};
        (schema?.fields ?? []).forEach((f) => { labels[f.key] = serverLabel(f.label); });
        frameRef.current?.contentWindow?.postMessage({ lnkbyLabels: labels }, "*");
        return;
      }
      if (typeof d.lnkbyField !== "string") return;
      const key = d.lnkbyField;

      if (d.lnkbyImage) {
        pendingImgField.current = key; // open the file picker for this image field
        imgInput.current?.click();
        return;
      }
      if (typeof d.lnkbyValue === "string") {
        skipPreview.current = true; // the iframe already shows the typed text; don't reload it
        const k = keyOfRef.current(key); // a translation when editing another language
        setConfig((c) => ({ ...c, [k]: d.lnkbyValue! }));
        setDirty(true);
        return;
      }
      // a bare field focus/click — reveal the matching side-panel control
      const el = document.getElementById(`fld-${key}`);
      el?.scrollIntoView({ block: "center", behavior: "smooth" });
      (el as HTMLElement | null)?.focus?.();
    }
    window.addEventListener("message", onMessage);
    return () => window.removeEventListener("message", onMessage);
  }, [schema]);

  // upload picked for an image field clicked in the preview
  async function onImagePicked(e: ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    const key = pendingImgField.current;
    e.target.value = ""; // allow re-selecting the same file
    pendingImgField.current = null;
    if (!file || !key) return;
    try {
      const { path } = await api.uploadImage(file);
      setField(key, path); // re-renders the preview with the new image
    } catch (ex) {
      setError(ex instanceof Error ? ex.message : t("Image upload failed."));
    }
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

  // link-in-bio buttons <-> the link1..5 Label/Url config keys, edited via the Links modal.
  function currentLinks(): LinkRow[] {
    const rows: LinkRow[] = [];
    for (let i = 1; i <= 5; i++) {
      const text = (config[`link${i}Label`] as string) ?? "";
      const url = (config[`link${i}Url`] as string) ?? "";
      if (text || url) rows.push({ text, url });
    }
    return rows;
  }
  function applyLinks(rows: LinkRow[]) {
    setConfig((c) => {
      const next = { ...c };
      for (let i = 0; i < 5; i++) {
        next[`link${i + 1}Label`] = rows[i] ? rows[i].text : "";
        next[`link${i + 1}Url`] = rows[i] ? rows[i].url : "";
      }
      return next;
    });
    setDirty(true);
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

  const colorFields = schema?.fields.filter((f) => f.type === "color") ?? [];

  return (
    <div className="editor">
      <header className="editor-top">
        <button className="iconbtn" onClick={() => navigate(from ? `/?focus=${encodeURIComponent(from)}` : "/pages")}>{from ? t("← Back to link") : t("← Pages")}</button>
        <input className="editor-name" value={name} onChange={(e) => { setName(e.target.value); setDirty(true); }} aria-label={t("Page name")} />
        <span className="pill mono" dir="ltr">{page.template}</span>
        <div className="editor-top-right">
          {page.url && <a className="iconbtn" href={page.url} target="_blank" rel="noopener">{t("Open ↗")}</a>}
          {from && <button className="iconbtn" onClick={() => void detach()} title={t("Detach from {key}", { key: from })}>{t("Detach")}</button>}
          <button className="iconbtn danger" onClick={() => void removePage()} title={t("Delete this page")}>{t("Delete")}</button>
          <button className="btn btn-primary btn-sm" onClick={() => void save()} disabled={saving || !dirty}>
            {saving ? <span className="spinner" /> : dirty ? t("Save") : t("Saved")}
          </button>
        </div>
      </header>

      {error && <div className="err" style={{ margin: "10px 16px 0" }}>{error}</div>}

      <div className="editor-body">
        <div className="editor-canvas">
          <div className="hint-pill">✏️ {t("Click any text to edit · the photo to replace · a swatch below to recolor")}</div>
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
        </div>

        <aside className="editor-panel">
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
          {!translating && (page.template === "linkhub" || page.template === "links") && (
            <div className="fld">
              <label>{t("Links")} <span className="cls mono" dir="ltr">buttons</span></label>
              <button className="btn btn-ghost btn-sm" onClick={() => setLinksOpen(true)}>
                {page.template === "linkhub" && !page.routerId ? t("+ Add links") : t("Manage links →")}
              </button>
            </div>
          )}
          {!schema ? (
            <div className="empty">{t("No field schema for template “{template}”.", { template: page.template })}</div>
          ) : (
            // For the link-in-bio template the link* fields are edited in the Links modal (grouped
            // text+URL rows), so hide them from the flat field list. In another language only the texts
            // show (a link's label only if it has one), and lists open in translation mode.
            schema.fields
              .filter((f) =>
                translating
                  ? (translatable(f) && (page.template !== "links" || !/^link\d/.test(f.key) || !!(config[f.key] as string)?.trim())) ||
                    (f.type === "list" && (f.item ?? []).some(translatable) && ((config[f.key] as unknown[]) ?? []).length > 0)
                  : page.template !== "links" || !/^link\d/.test(f.key),
              )
              .map((f) =>
                f.type === "channels" ? (
                  <div className="fld" key={f.key}>
                    <label>{serverLabel(f.label)} <span className="cls mono" dir="ltr">{f.key}</span></label>
                    <button className="btn btn-ghost btn-sm" onClick={() => setChannelsOpen(f.key)}>
                      {t("Manage channels →")} <span className="muted">{fmtCount(((config[f.key] as Channel[]) ?? []).filter((c) => c.value && c.enabled).length)}</span>
                    </button>
                  </div>
                ) : f.type === "list" ? (
                  <div className="fld" key={f.key}>
                    <label>{serverLabel(f.label)} <span className="cls mono" dir="ltr">{f.key}</span></label>
                    <button className="btn btn-ghost btn-sm" onClick={() => setListOpen(f)}>
                      {t("Manage {list} →", { list: serverLabel(f.label).toLowerCase() })} <span className="muted">{fmtCount(((config[f.key] as unknown[]) ?? []).length)}</span>
                    </button>
                  </div>
                ) : (
                  <div className="fld" key={f.key}>
                    <label htmlFor={`fld-${f.key}`}>{serverLabel(f.label)} <span className="cls mono" dir="ltr">{f.key}</span></label>
                    <FieldControl
                      field={f}
                      value={(config[keyOf(f.key)] as string) ?? ""}
                      placeholder={translating ? ((config[f.key] as string) ?? "") : undefined}
                      onChange={(v) => setField(keyOf(f.key), v)}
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
          onSaved={(rid) => setPage((p) => (p ? { ...p, routerId: rid } : p))}
        />
      )}
      {linksOpen && page.template === "links" && (
        <LinksEditor initial={currentLinks()} onApply={applyLinks} onClose={() => setLinksOpen(false)} />
      )}
      {channelsOpen && (
        <ChannelsEditor
          initial={(config[channelsOpen] as Channel[]) ?? []}
          onApply={(channels) => { setConfig((c) => ({ ...c, [channelsOpen]: channels })); setDirty(true); }}
          onClose={() => setChannelsOpen(null)}
        />
      )}
      {listOpen && (
        <ListEditor
          title={serverLabel(listOpen.label)}
          subtitle={t("Add as many as you like — they appear in this order.")}
          fields={listOpen.item ?? []}
          initial={(config[listOpen.key] as Record<string, string>[]) ?? []}
          onApply={(items) => { setConfig((c) => ({ ...c, [listOpen.key]: items })); setDirty(true); }}
          onClose={() => setListOpen(null)}
          lang={translating ? lang : undefined}
        />
      )}
    </div>
  );
}

