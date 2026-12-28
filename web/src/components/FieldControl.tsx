import { useState, type ChangeEvent, type FocusEvent } from "react";
import { api } from "../api/client";
import type { TemplateField } from "../api/types";
import { t } from "../lib/i18n";
import { PageLangOptions } from "./PageLangOptions";

// Template field labels, select options and page-type labels come from the server
// (shared/service/landingpage/templates.go) in English; translate them at render time. The indirection
// keeps t() calls literal-only for the extraction script — the keys are registered in serverLabels().
export function serverLabel(s: string): string {
  const tr = t;
  return tr(s);
}

// Never called at runtime: it exists so scripts/i18n-check.mjs sees every server-provided label and
// option as a t("…") key. Keep in sync with shared/service/landingpage/templates.go.
export function serverLabels(): string[] {
  return [
    // page types
    t("Landing page"), t("Visit card"), t("Link in bio"), t("Event"), t("Link hub (router)"),
    t("Splash / redirect"), t("Menu / list"), t("Form / survey"), t("Language chooser"), t("Password page"),
    // fields
    t("Headline"), t("Sub-text"), t("Button label"), t("Button link (blank = inherit the short link's target)"),
    t("Auto-redirect after (seconds, 0 = let visitor click)"), t("Footer"), t("Background"), t("Text color"),
    t("Button color"), t("Button text color"), t("Name"), t("Job title"), t("Company"), t("Tagline"), t("Photo"),
    t("Contact channels"), t("Accent"), t("Avatar"), t("Bio"),
    t("Link 1 text"), t("Link 1 URL"), t("Link 2 text"), t("Link 2 URL"), t("Link 3 text"), t("Link 3 URL"),
    t("Link 4 text"), t("Link 4 URL"), t("Link 5 text"), t("Link 5 URL"),
    t("Event title"), t("Date & time"), t("Location"), t("Description"),
    t("Message"), t("Logo"), t("Card color"), t("Fallback link text"), t("Destination (blank = inherit the short link's target)"),
    t("Auto-redirect after (seconds)"), t("Title"), t("Items"), t("Picture"), t("Price / note"), t("Link (optional)"),
    t("Intro text"), t("Questions"), t("Question"), t("Answer type"), t("Choices (one per line, for radio/checkbox)"),
    t("Submit button"), t("Send answers to (URL — blank = only stored)"), t("HTTP method"),
    t("Request headers (one per line, Key: Value — e.g. Authorization: Bearer …)"),
    t("Languages"), t("Language"), t("Opens (your short link or any URL)"),
    t("Categories"), t("Brochure (PDF)"), t("PDF"), t("Download button (blank = no download)"), t("Let visitors download the PDF (uses more storage)"),
    // select options (the stored value stays English; only the shown text is translated)
    t("text"), t("textarea"), t("radio"), t("checkbox"),
  ];
}

// Field types whose value is a URL, e-mail, number or code — kept left-to-right in RTL layouts.
const LTR_TYPES = new Set(["url", "email", "tel", "number"]);

// FieldControl renders the right input for a template field's type. Shared by the page editor's field
// panel and the list/repeater editor (so an item's sub-fields get the same controls, incl. uploads).
// selectDefault: the value is still the template's example text, so select it on focus → the first
// keystroke replaces it (no manual delete). The rAF defers past the click's mouseup so it sticks.
// placeholder: shown in an empty text field (a translation shows the default language's text).
// idPrefix: makes the input id unique when the SAME field schema is repeated (list/repeater items),
// so a <label htmlFor> / file <input id> pair can't collide across items (which would route an upload
// to the wrong item).
// keepPdf: for a "document" field, whether an upload keeps the PDF itself (the brochure's "pdfDownload").
export function FieldControl({ field, value, onChange, selectDefault, idPrefix, placeholder, keepPdf }: { field: TemplateField; value: string; onChange: (v: string) => void; selectDefault?: boolean; idPrefix?: string; placeholder?: string; keepPdf?: boolean }) {
  const id = `fld-${idPrefix ? idPrefix + "-" : ""}${field.key}`;
  const onFocus = selectDefault
    ? (e: FocusEvent<HTMLInputElement | HTMLTextAreaElement>) => { const el = e.currentTarget; requestAnimationFrame(() => el.select()); }
    : undefined;
  switch (field.type) {
    case "textarea":
      return <textarea id={id} className="fld-input" dir={field.key === "headers" ? "ltr" : "auto"} value={value} placeholder={placeholder} onChange={(e) => onChange(e.target.value)} onFocus={onFocus} rows={3} />;
    case "color":
      return (
        <div className="color-row">
          <input id={id} type="color" value={/^#[0-9a-fA-F]{6}$/.test(value) ? value : "#1b35e0"} onChange={(e) => onChange(e.target.value)} />
          <input className="fld-input mono" dir="ltr" value={value} placeholder="#rrggbb" onChange={(e) => onChange(e.target.value)} />
        </div>
      );
    case "image":
      return <ImageField id={id} value={value} onChange={onChange} />;
    case "document":
      return <DocumentField id={id} value={value} onChange={onChange} inherited={placeholder} keepPdf={!!keepPdf} />;
    case "checkbox":
      // stored as "on" / "off"; anything else (no value yet) is off
      return <input id={id} type="checkbox" checked={value === "on"} onChange={(e) => onChange(e.target.checked ? "on" : "off")} />;
    case "select":
      return (
        <select id={id} className="fld-input" value={value} onChange={(e) => onChange(e.target.value)}>
          {!(field.options ?? []).includes(value) && <option value="">—</option>}
          {(field.options ?? []).map((o) => (
            <option key={o} value={o}>{serverLabel(o)}</option>
          ))}
        </select>
      );
    case "language":
      return (
        <select id={id} className="fld-input" value={value} onChange={(e) => onChange(e.target.value)}>
          {!value && <option value="">—</option>}
          <PageLangOptions current={value || undefined} />
        </select>
      );
    case "number":
      return <input id={id} type="number" min={0} className="fld-input" dir="ltr" value={value} onChange={(e) => onChange(e.target.value)} />;
    default:
      return <input id={id} type={field.type} className="fld-input" dir={LTR_TYPES.has(field.type) ? "ltr" : "auto"} value={value} placeholder={placeholder} onChange={(e) => onChange(e.target.value)} onFocus={onFocus} />;
  }
}

function ImageField({ id, value, onChange }: { id: string; value: string; onChange: (v: string) => void }) {
  const [busy, setBusy] = useState(false);
  const [progress, setProgress] = useState<number | null>(null);
  const [err, setErr] = useState<string | null>(null);

  async function pick(e: ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    if (!file) return;
    setBusy(true);
    setProgress(null);
    setErr(null);
    try {
      const { path } = await api.uploadImage(file, setProgress);
      onChange(path);
    } catch (ex) {
      setErr(ex instanceof Error ? ex.message : t("Upload failed."));
    } finally {
      setBusy(false);
      setProgress(null);
    }
  }

  return (
    <div className="image-field">
      {value && <img className="image-preview" src={value} alt="" />}
      <label className="btn btn-ghost btn-sm" htmlFor={id} style={{ cursor: "pointer" }}>
        {busy ? (progress !== null && progress < 1 ? <span dir="ltr">{Math.round(progress * 100)}%</span> : <span className="spinner" />) : value ? t("Replace image") : t("Upload image")}
      </label>
      <input id={id} type="file" accept="image/*" hidden onChange={(e) => void pick(e)} />
      {err && <div className="err" style={{ fontSize: 12 }}>{err}</div>}
    </div>
  );
}

// A brochure's document as the page config keeps it (shared/service/landingpage/document.go).
interface DocInfo { base: string; name: string; bytes: number; noDownload?: boolean; widths: number[]; pages: { w: number; h: number }[] }

function parseDoc(v: string | undefined): DocInfo | null {
  if (!v) return null;
  try {
    const d = JSON.parse(v) as DocInfo;
    return d && typeof d.base === "string" && Array.isArray(d.pages) && Array.isArray(d.widths) && d.pages.length ? d : null;
  } catch {
    return null;
  }
}

// DocumentField uploads a brochure's PDF: the server renders its pages, which takes a few seconds.
// inherited: in another language, the default language's document (shown when this one has none).
// keepPdf: the upload keeps the PDF for visitors to download; otherwise only its page images are stored.
function DocumentField({ id, value, onChange, inherited, keepPdf }: { id: string; value: string; onChange: (v: string) => void; inherited?: string; keepPdf: boolean }) {
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const [progress, setProgress] = useState<number | null>(null);
  const doc = parseDoc(value);
  const fallback = doc ? null : parseDoc(inherited);

  async function pick(e: ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    e.target.value = "";
    if (!file) return;
    setBusy(true);
    setErr(null);
    setProgress(null);
    try {
      const { document } = await api.uploadDocument(file, keepPdf, setProgress);
      onChange(document);
    } catch (ex) {
      setErr(ex instanceof Error ? ex.message : t("Upload failed."));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="image-field">
      {doc && (
        <div style={{ display: "flex", gap: 10, alignItems: "center" }}>
          <img className="image-preview" style={{ maxHeight: 90 }} src={doc.base + `p1-${doc.widths[0]}.jpg`} alt="" />
          <div style={{ fontSize: 13 }}>
            <div dir="auto" style={{ fontWeight: 600, wordBreak: "break-all" }}>{doc.name}</div>
            <div className="muted">{t("{n} pages", { n: doc.pages.length })} · {Math.max(1, Math.round(doc.bytes / 1024))} KB</div>
          </div>
        </div>
      )}
      {doc?.noDownload && keepPdf && <div className="muted" style={{ fontSize: 12 }}>{t("This PDF was uploaded without a downloadable copy. Upload it again to let visitors download it.")}</div>}
      {fallback && <div className="muted" style={{ fontSize: 12 }}>{t("Shows the default language's PDF ({name}) until you upload one for this language.", { name: fallback.name })}</div>}
      <div style={{ display: "flex", gap: 8, alignItems: "center" }}>
        <label className="btn btn-ghost btn-sm" htmlFor={id} style={{ cursor: busy ? "wait" : "pointer" }}>
          {busy ? (progress !== null && progress < 1 ? <span dir="ltr">{Math.round(progress * 100)}%</span> : <><span className="spinner" /> {t("Rendering pages…")}</>) : doc ? t("Replace PDF") : t("Upload PDF")}
        </label>
        {doc && !busy && <button type="button" className="btn btn-ghost btn-sm" onClick={() => onChange("")}>{t("Remove")}</button>}
      </div>
      <input id={id} type="file" accept="application/pdf,.pdf" hidden disabled={busy} onChange={(e) => void pick(e)} />
      {err && <div className="err" style={{ fontSize: 12 }}>{err}</div>}
    </div>
  );
}
