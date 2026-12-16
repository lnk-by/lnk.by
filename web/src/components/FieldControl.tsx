import { useState, type ChangeEvent, type FocusEvent } from "react";
import { api } from "../api/client";
import type { TemplateField } from "../api/types";

// FieldControl renders the right input for a template field's type. Shared by the page editor's field
// panel and the list/repeater editor (so an item's sub-fields get the same controls, incl. uploads).
// selectDefault: the value is still the template's example text, so select it on focus → the first
// keystroke replaces it (no manual delete). The rAF defers past the click's mouseup so it sticks.
// idPrefix: makes the input id unique when the SAME field schema is repeated (list/repeater items),
// so a <label htmlFor> / file <input id> pair can't collide across items (which would route an upload
// to the wrong item).
export function FieldControl({ field, value, onChange, selectDefault, idPrefix }: { field: TemplateField; value: string; onChange: (v: string) => void; selectDefault?: boolean; idPrefix?: string }) {
  const id = `fld-${idPrefix ? idPrefix + "-" : ""}${field.key}`;
  const onFocus = selectDefault
    ? (e: FocusEvent<HTMLInputElement | HTMLTextAreaElement>) => { const t = e.currentTarget; requestAnimationFrame(() => t.select()); }
    : undefined;
  switch (field.type) {
    case "textarea":
      return <textarea id={id} className="fld-input" value={value} onChange={(e) => onChange(e.target.value)} onFocus={onFocus} rows={3} />;
    case "color":
      return (
        <div className="color-row">
          <input id={id} type="color" value={/^#[0-9a-fA-F]{6}$/.test(value) ? value : "#1b35e0"} onChange={(e) => onChange(e.target.value)} />
          <input className="fld-input mono" value={value} placeholder="#rrggbb" onChange={(e) => onChange(e.target.value)} />
        </div>
      );
    case "image":
      return <ImageField id={id} value={value} onChange={onChange} />;
    case "select":
      return (
        <select id={id} className="fld-input" value={value} onChange={(e) => onChange(e.target.value)}>
          {!(field.options ?? []).includes(value) && <option value="">—</option>}
          {(field.options ?? []).map((o) => (
            <option key={o} value={o}>{o}</option>
          ))}
        </select>
      );
    case "number":
      return <input id={id} type="number" min={0} className="fld-input" value={value} onChange={(e) => onChange(e.target.value)} />;
    default:
      return <input id={id} type={field.type} className="fld-input" value={value} onChange={(e) => onChange(e.target.value)} onFocus={onFocus} />;
  }
}

function ImageField({ id, value, onChange }: { id: string; value: string; onChange: (v: string) => void }) {
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);

  async function pick(e: ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    if (!file) return;
    setBusy(true);
    setErr(null);
    try {
      const { path } = await api.uploadImage(file);
      onChange(path);
    } catch (ex) {
      setErr(ex instanceof Error ? ex.message : "Upload failed.");
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="image-field">
      {value && <img className="image-preview" src={value} alt="" />}
      <label className="btn btn-ghost btn-sm" htmlFor={id} style={{ cursor: "pointer" }}>
        {busy ? <span className="spinner" /> : value ? "Replace image" : "Upload image"}
      </label>
      <input id={id} type="file" accept="image/*" hidden onChange={(e) => void pick(e)} />
      {err && <div className="err" style={{ fontSize: 12 }}>{err}</div>}
    </div>
  );
}
