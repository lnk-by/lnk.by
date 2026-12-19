import { useState } from "react";
import { useEscape } from "../lib/useEscape";
import { useOverlayClose } from "../lib/useOverlayClose";
import { FieldControl, serverLabel } from "./FieldControl";
import { t } from "../lib/i18n";
import { translatable } from "../lib/pageLangs";
import type { TemplateField } from "../api/types";

type Item = Record<string, string>;

// A generic repeater: edits a variable-length list of items, each described by the same sub-field
// schema (fields). Powers the restaurant-menu items and the form's questions — any template with a
// "list" field. Reuses FieldControl so item sub-fields get the same inputs (incl. image upload).
// With lang (a page's non-default language) it translates: only the items' texts are shown, each stored
// as "<key>@<lang>" with the default text as placeholder; the items themselves are edited in the default.
export function ListEditor({
  title,
  subtitle,
  fields,
  initial,
  onApply,
  onClose,
  addLabel,
  lang,
}: {
  title: string;
  subtitle?: string;
  fields: TemplateField[];
  initial: Item[];
  onApply: (items: Item[]) => void;
  onClose: () => void;
  addLabel?: string;
  lang?: string;
}) {
  useEscape(onClose);
  const overlay = useOverlayClose(onClose);
  const blank = (): Item => Object.fromEntries(fields.map((f) => [f.key, ""]));
  const [items, setItems] = useState<Item[]>(initial.length || lang ? initial : [blank()]);
  const shown = lang ? fields.filter(translatable) : fields;

  const setItem = (i: number, key: string, v: string) => setItems((its) => its.map((it, j) => (j === i ? { ...it, [key]: v } : it)));
  const add = () => setItems((its) => [...its, blank()]);
  const remove = (i: number) => setItems((its) => its.filter((_, j) => j !== i));
  const move = (i: number, d: number) =>
    setItems((its) => {
      const j = i + d;
      if (j < 0 || j >= its.length) return its;
      const copy = [...its];
      [copy[i], copy[j]] = [copy[j], copy[i]];
      return copy;
    });

  const done = () => {
    // Drop entirely-blank items so an accidental empty card doesn't render.
    onApply(items.filter((it) => fields.some((f) => (it[f.key] ?? "").trim())));
    onClose();
  };

  return (
    <div className="modal-overlay" {...overlay}>
      <div className="modal links-modal" onClick={(e) => e.stopPropagation()}>
        <div className="modal-head">
          <div>
            <h2>{title}</h2>
            {subtitle && <div className="sub">{subtitle}</div>}
          </div>
          <button className="iconbtn" onClick={onClose} aria-label={t("Close")}>✕</button>
        </div>

        <div className="links-body">
          {items.length === 0 && <div className="empty">{t("Nothing yet — add your first below.")}</div>}
          {items.map((it, i) => (
            <div className="branch list-item" key={i}>
              <div className="list-item-head">
                <span className="list-item-n">#{i + 1}</span>
                {!lang && <><div className="link-reorder">
                  <button className="iconbtn icon" onClick={() => move(i, -1)} disabled={i === 0} aria-label={t("Move up")}>▲</button>
                  <button className="iconbtn icon" onClick={() => move(i, 1)} disabled={i === items.length - 1} aria-label={t("Move down")}>▼</button>
                </div>
                <button className="iconbtn icon danger" onClick={() => remove(i)} aria-label={t("Remove")}>✕</button></>}
              </div>
              {shown.map((f) => {
                const key = lang ? `${f.key}@${lang}` : f.key;
                return (
                  <div className="fld" key={f.key}>
                    <label>{serverLabel(f.label)}</label>
                    <FieldControl field={f} value={it[key] ?? ""} placeholder={lang ? it[f.key] : undefined} onChange={(v) => setItem(i, key, v)} idPrefix={`item${i}`} />
                  </div>
                );
              })}
            </div>
          ))}
          {!lang && <button className="btn btn-ghost btn-sm" onClick={add}>{addLabel ?? t("+ Add item")}</button>}
        </div>

        <div className="links-foot">
          <button className="btn btn-ghost" onClick={onClose}>{t("Cancel")}</button>
          <button className="btn btn-primary" onClick={done}>{t("Apply")}</button>
        </div>
      </div>
    </div>
  );
}
