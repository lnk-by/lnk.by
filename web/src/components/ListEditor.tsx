import { useState, type DragEvent, type ReactNode } from "react";
import { FieldControl, serverLabel } from "./FieldControl";
import { fmtNum, t } from "../lib/i18n";
import { translatable } from "../lib/pageLangs";
import type { Item, ListOp } from "../lib/pageLists";
import type { PreviewTarget } from "../lib/previewEditor";
import type { TemplateField } from "../api/types";

// The page editor's side panel shows each list of a page (menu dishes, form questions, languages,
// contacts, links) as an expandable section next to the preview, never over it. Edits apply at once;
// the same items are edited in place in the preview.

export function PanelSection({ id, title, count, open, onToggle, children }: { id: string; title: string; count?: number; open: boolean; onToggle: () => void; children: ReactNode }) {
  return (
    <div className={"psec" + (open ? " open" : "")} id={`sec-${id}`}>
      <button type="button" className="psec-head" aria-expanded={open} onClick={onToggle}>
        <span className="psec-caret" aria-hidden="true">▸</span>
        <span className="psec-title">{title}</span>
        {count !== undefined && <span className="psec-count">{count ? fmtNum(count) : t("none")}</span>}
      </button>
      {open && <div className="psec-body">{children}</div>}
    </div>
  );
}

// Move / duplicate / remove buttons of one item. pos is its position when that differs from its index
// (a link-in-bio button's index is its slot).
export function ItemOps({ index, count, onOp, max, pos = index }: { index: number; count: number; onOp: (op: ListOp, index: number) => void; max?: number; pos?: number }) {
  return (
    <span className="pitem-ops">
      <button type="button" className="iconbtn icon" onClick={() => onOp("up", index)} disabled={pos === 0} aria-label={t("Move up")} title={t("Move up")}>↑</button>
      <button type="button" className="iconbtn icon" onClick={() => onOp("down", index)} disabled={pos >= count - 1} aria-label={t("Move down")} title={t("Move down")}>↓</button>
      <button type="button" className="iconbtn icon" onClick={() => onOp("dup", index)} disabled={!!max && count >= max} aria-label={t("Duplicate")} title={t("Duplicate")}>⧉</button>
      <button type="button" className="iconbtn icon danger" onClick={() => onOp("remove", index)} aria-label={t("Remove")} title={t("Remove")}>✕</button>
    </span>
  );
}

// Drag and drop between the cards of one list: what is being dragged (list, index for the op, position).
let dragging: { list: string; index: number; pos: number } | null = null;

// The drag-and-drop part of a card: its list, its index (what ops address: a link-in-bio button's slot),
// its position, and what to do when a card of the same list is dropped on it (index, final position).
export interface CardDnd {
  list: string;
  index: number;
  pos: number;
  onMove: (index: number, to: number) => void;
}

// One collapsible item card: a head with a drag handle (with dnd), its number and summary (click to
// expand) and the ops.
export function ItemCard({ id, n, summary, open, onToggle, ops, children, onFocus, dnd }: { id: string; n: number; summary: ReactNode; open: boolean; onToggle: () => void; ops?: ReactNode; children: ReactNode; onFocus?: () => void; dnd?: CardDnd }) {
  const [drop, setDrop] = useState<"" | "before" | "after">("");
  const [self, setSelf] = useState(false);
  const accepts = () => !!dnd && !!dragging && dragging.list === dnd.list && dragging.pos !== dnd.pos;
  const side = (e: DragEvent<HTMLDivElement>) => {
    const r = e.currentTarget.getBoundingClientRect();
    return e.clientY < r.top + r.height / 2 ? "before" : "after";
  };
  return (
    <div
      className={"pitem" + (open ? " open" : "") + (drop ? ` drop-${drop}` : "") + (self ? " dragging" : "")}
      id={id}
      onFocusCapture={onFocus}
      onDragOver={(e) => {
        if (!accepts()) return;
        e.preventDefault();
        e.dataTransfer.dropEffect = "move";
        setDrop(side(e));
      }}
      onDragLeave={(e) => {
        if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setDrop("");
      }}
      onDrop={(e) => {
        const from = dragging;
        setDrop("");
        if (!dnd || !from || !accepts()) return;
        e.preventDefault();
        let to = side(e) === "before" ? dnd.pos : dnd.pos + 1;
        if (to > from.pos) to--;
        if (to !== from.pos) dnd.onMove(from.index, to);
      }}
    >
      <div className="pitem-head">
        {dnd && (
          <span
            className="pitem-grip"
            draggable
            title={t("Drag to move")}
            aria-hidden="true"
            onDragStart={(e) => {
              dragging = { list: dnd.list, index: dnd.index, pos: dnd.pos };
              e.dataTransfer.effectAllowed = "move";
              e.dataTransfer.setData("text/plain", "");
              const card = e.currentTarget.closest(".pitem");
              if (card) e.dataTransfer.setDragImage(card, 16, 16);
              setSelf(true);
            }}
            onDragEnd={() => {
              dragging = null;
              setSelf(false);
            }}
          >
            ⠿
          </span>
        )}
        <button type="button" className="pitem-toggle" aria-expanded={open} onClick={onToggle}>
          <span className="pitem-n">{fmtNum(n)}</span>
          <span className="pitem-sum" dir="auto">{summary}</span>
        </button>
        {ops}
      </div>
      {open && <div className="pitem-body">{children}</div>}
    </div>
  );
}

const str = (v: unknown) => (typeof v === "string" ? v : "");

// A generic repeater for a template's "list" field (each item described by the same sub-fields).
// With lang (a page's non-default language) it translates: only the items' texts are shown, each stored
// as "<key>@<lang>" with the default text as placeholder; items are added, moved and removed in the
// default language only. renderField may render a sub-field itself (e.g. a dish's categories).
export function ListEditor({
  list,
  fields,
  items,
  lang,
  openItem,
  setOpenItem,
  onField,
  onOp,
  onHighlight,
  addLabel,
  summary,
  renderField,
}: {
  list: string;
  fields: TemplateField[];
  items: Item[];
  lang?: string;
  openItem: number | null;
  setOpenItem: (i: number | null) => void;
  onField: (index: number, key: string, value: string) => void;
  onOp: (op: ListOp, index: number, to?: number) => void;
  onHighlight: (target: PreviewTarget) => void;
  addLabel: string;
  summary: (item: Item, lang?: string) => string;
  renderField?: (f: TemplateField, index: number) => ReactNode | undefined;
}) {
  const shown = lang ? fields.filter(translatable) : fields;
  return (
    <div className="pitems">
      {!lang && <div className="muted pitems-hint">{t("Add as many as you like — they appear in this order.")}</div>}
      {items.length === 0 && <div className="muted pitems-empty">{t("Nothing yet — add your first below.")}</div>}
      {items.map((it, i) => (
        <ItemCard
          key={i}
          id={`li-${list}-${i}`}
          n={i + 1}
          summary={summary(it, lang) || <span className="muted">{t("(empty)")}</span>}
          open={openItem === i}
          onToggle={() => {
            setOpenItem(openItem === i ? null : i);
            onHighlight({ list, index: i });
          }}
          ops={!lang && <ItemOps index={i} count={items.length} onOp={onOp} />}
          dnd={lang ? undefined : { list, index: i, pos: i, onMove: (index, to) => onOp("move", index, to) }}
        >
          {shown.map((f) => {
            const key = lang ? `${f.key}@${lang}` : f.key;
            const custom = renderField?.(f, i);
            return (
              <div className="fld" key={f.key} onFocusCapture={() => onHighlight({ list, index: i, field: f.key })}>
                <label htmlFor={`fld-${list}${i}-${f.key}`}>{serverLabel(f.label)}</label>
                {custom ?? (
                  <FieldControl
                    field={f}
                    value={str(it[key])}
                    placeholder={lang ? str(it[f.key]) : undefined}
                    onChange={(v) => onField(i, key, v)}
                    idPrefix={`${list}${i}`}
                  />
                )}
              </div>
            );
          })}
        </ItemCard>
      ))}
      {!lang && (
        <button type="button" className="btn btn-ghost btn-sm" onClick={() => onOp("add", items.length)}>
          {addLabel}
        </button>
      )}
    </div>
  );
}
