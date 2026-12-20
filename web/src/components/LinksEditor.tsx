import { t } from "../lib/i18n";
import { MAX_LINKS, type LinkRow, type ListOp } from "../lib/pageLists";
import type { PreviewTarget } from "../lib/previewEditor";
import { ItemCard, ItemOps } from "./ListEditor";

// A link-in-bio page's buttons in the page editor's side panel: each a text (🔤, what visitors see) and
// a URL (🔗, where it goes), so the two can't be confused. A row's index is its slot (link1 … link5).
// With lang (a translation) only the texts are edited. Also edited in place in the preview.
export function LinksEditor({
  rows,
  lang,
  openItem,
  setOpenItem,
  onField,
  onOp,
  onHighlight,
}: {
  rows: LinkRow[];
  lang?: string;
  openItem: number | null;
  setOpenItem: (slot: number | null) => void;
  onField: (slot: number, key: string, value: string) => void;
  onOp: (op: ListOp, slot: number, to?: number) => void;
  onHighlight: (target: PreviewTarget) => void;
}) {
  const str = (v: unknown) => (typeof v === "string" ? v : "");
  return (
    <div className="pitems">
      {!lang && <div className="muted pitems-hint">{t("Each button has a text (what visitors see) and a URL (where it goes).")}</div>}
      {rows.length === 0 && <div className="muted pitems-empty">{t("Nothing yet — add your first below.")}</div>}
      {rows.map((row, pos) => {
        const labelKey = lang ? `label@${lang}` : "label";
        return (
          <ItemCard
            key={row.slot}
            id={`li-links-${row.slot}`}
            n={pos + 1}
            summary={row.label || <bdi dir="ltr">{row.url}</bdi>}
            open={openItem === row.slot}
            onToggle={() => {
              setOpenItem(openItem === row.slot ? null : row.slot);
              onHighlight({ list: "links", index: row.slot });
            }}
            ops={!lang && <ItemOps index={row.slot} pos={pos} count={rows.length} max={MAX_LINKS} onOp={onOp} />}
            dnd={lang ? undefined : { list: "links", index: row.slot, pos, onMove: (slot, to) => onOp("move", slot, to) }}
          >
            <div className="link-field">
              <span className="link-field-ico" title={t("Button text")} aria-hidden="true">🔤</span>
              <input
                className="link-field-input"
                dir="auto"
                aria-label={t("Button text")}
                placeholder={lang ? row.label : t("Button text (e.g. My website)")}
                value={str(row[labelKey])}
                onFocus={() => onHighlight({ list: "links", index: row.slot, field: "label" })}
                onChange={(e) => onField(row.slot, labelKey, e.target.value)}
              />
            </div>
            {!lang && (
              <div className="link-field">
                <span className="link-field-ico" title={t("Destination URL")} aria-hidden="true">🔗</span>
                <input
                  className="link-field-input"
                  type="url"
                  dir="ltr"
                  aria-label={t("Destination URL")}
                  placeholder="https://example.com"
                  value={row.url}
                  onFocus={() => onHighlight({ list: "links", index: row.slot })}
                  onChange={(e) => onField(row.slot, "url", e.target.value)}
                />
              </div>
            )}
          </ItemCard>
        );
      })}
      {!lang && rows.length < MAX_LINKS && (
        <button type="button" className="btn btn-ghost btn-sm" onClick={() => onOp("add", rows.length)}>{t("+ Add link")}</button>
      )}
    </div>
  );
}
