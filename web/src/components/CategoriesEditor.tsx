import { useState, type KeyboardEvent } from "react";
import { useConfirm } from "./Confirm";
import { fmtNum, t } from "../lib/i18n";
import {
  addCategory,
  addGroup,
  deleteCategory,
  deleteGroup,
  groupsOf,
  itemCats,
  moveGroup,
  nameIn,
  renameCat,
  setItemCat,
  usage,
  type Category,
  type CategoryGroup,
} from "../lib/menuCats";
import type { PageConfig } from "../api/types";

const str = (v: unknown) => (typeof v === "string" ? v : "");

// Asks before deleting a category or group that dishes use, then deletes it (and unassigns it).
export function useDeleteCategory() {
  const confirm = useConfirm();
  return async (config: PageConfig, id: string, isGroup: boolean): Promise<PageConfig | null> => {
    const g = groupsOf(config).find((x) => x.id === id);
    const c = groupsOf(config).flatMap((x) => x.categories).find((x) => x.id === id);
    const name = (g ?? c)?.name ?? "";
    const n = usage(config, id);
    const ok = await confirm({
      title: isGroup ? t("Delete the group “{name}”?", { name }) : t("Delete the category “{name}”?", { name }),
      body: n ? t("{count} dishes lose it.", { count: n }) : undefined,
      confirmLabel: t("Delete"),
      danger: true,
    });
    if (!ok) return null;
    return isGroup ? deleteGroup(config, id) : deleteCategory(config, id);
  };
}

// An input that adds a name on Enter and clears itself.
function AddInput({ placeholder, onAdd }: { placeholder: string; onAdd: (name: string) => void }) {
  const [v, setV] = useState("");
  const onKey = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key === "Enter" && v.trim()) {
      e.preventDefault();
      onAdd(v.trim());
      setV("");
    }
  };
  return <input className="fld-input cat-add" dir="auto" placeholder={placeholder} value={v} onChange={(e) => setV(e.target.value)} onKeyDown={onKey} />;
}

// The menu's category groups in the side panel: add, rename, reorder and delete groups and their
// categories. With lang (a translation) only the names are edited, as "name@<lang>".
export function CategoriesEditor({ config, lang, suggested, onChange }: { config: PageConfig; lang?: string; suggested?: unknown; onChange: (next: PageConfig) => void }) {
  const groups = groupsOf(config);
  const del = useDeleteCategory();
  const remove = async (id: string, isGroup: boolean) => {
    const next = await del(config, id, isGroup);
    if (next) onChange(next);
  };
  const nameInput = (obj: CategoryGroup | Category, cls: string, label: string) => (
    <input
      className={"fld-input " + cls}
      dir="auto"
      aria-label={label}
      value={lang ? str(obj[`name@${lang}`]) : obj.name}
      placeholder={lang ? obj.name : label}
      onChange={(e) => onChange(renameCat(config, obj.id, e.target.value, lang))}
    />
  );

  return (
    <div className="cats">
      <div className="muted cats-hint">
        {t("Visitors filter the dishes by these: any of the chosen categories of a group, all chosen groups at once. Only categories some dish has are shown.")}
      </div>
      {groups.length === 0 && (
        <div className="cats-empty">
          <div className="muted">{t("No categories yet.")}</div>
          {!lang && Array.isArray(suggested) && (
            <button type="button" className="btn btn-ghost btn-sm" onClick={() => onChange({ ...config, categoryGroups: JSON.parse(JSON.stringify(suggested)) })}>
              {t("Add the suggested categories")}
            </button>
          )}
        </div>
      )}
      {groups.map((g, gi) => (
        <div className="cat-group" key={g.id}>
          <div className="cat-group-head">
            {nameInput(g, "cat-group-name", t("Group name"))}
            {!lang && (
              <span className="pitem-ops">
                <button type="button" className="iconbtn icon" onClick={() => onChange(moveGroup(config, g.id, -1))} disabled={gi === 0} aria-label={t("Move up")} title={t("Move up")}>↑</button>
                <button type="button" className="iconbtn icon" onClick={() => onChange(moveGroup(config, g.id, 1))} disabled={gi === groups.length - 1} aria-label={t("Move down")} title={t("Move down")}>↓</button>
                <button type="button" className="iconbtn icon danger" onClick={() => void remove(g.id, true)} aria-label={t("Delete group")} title={t("Delete group")}>✕</button>
              </span>
            )}
          </div>
          {g.categories.map((c) => {
            const n = usage(config, c.id);
            return (
              <div className="cat-row" key={c.id}>
                {nameInput(c, "cat-name", t("Category name"))}
                <span className="cat-count muted" title={t("Dishes in this category")}>{fmtNum(n)}</span>
                {!lang && (
                  <button type="button" className="iconbtn icon danger" onClick={() => void remove(c.id, false)} aria-label={t("Delete category")} title={t("Delete category")}>✕</button>
                )}
              </div>
            );
          })}
          {!lang && <AddInput placeholder={t("+ New category (Enter)")} onAdd={(name) => onChange(addCategory(config, g.id, name).config)} />}
        </div>
      ))}
      {!lang && <AddInput placeholder={t("+ New group (Enter), e.g. Diet")} onAdd={(name) => onChange(addGroup(config, name).config)} />}
    </div>
  );
}

// A dish's categories: a drop-down of the groups' categories to tick, with an input per group to add a
// new category (put on this dish at once and offered for every other dish).
export function CategoryPicker({ config, index, onChange, id }: { config: PageConfig; index: number; onChange: (next: PageConfig) => void; id?: string }) {
  const [open, setOpen] = useState(false);
  const groups = groupsOf(config);
  const dish = Array.isArray(config.items) ? (config.items as Record<string, unknown>[])[index] : undefined;
  const mine = itemCats(dish);
  const names = groups.flatMap((g) => g.categories).filter((c) => mine.includes(c.id)).map((c) => nameIn(c));
  return (
    <div className="cat-picker">
      <button type="button" id={id} className="fld-input cat-picker-btn" aria-expanded={open} onClick={() => setOpen(!open)}>
        <span dir="auto">{names.length ? names.join(" · ") : <span className="muted">{t("No categories")}</span>}</span>
        <span aria-hidden="true">▾</span>
      </button>
      {open && (
        <div className="cat-picker-pop">
          {groups.length === 0 && <div className="muted">{t("Add category groups in the Categories section below.")}</div>}
          {groups.map((g) => (
            <div key={g.id} className="cat-picker-group" role="group" aria-label={g.name}>
              <div className="cat-picker-h" dir="auto">{g.name}</div>
              {g.categories.map((c) => (
                <label key={c.id} className="cat-picker-opt">
                  <input type="checkbox" checked={mine.includes(c.id)} onChange={(e) => onChange(setItemCat(config, index, c.id, e.target.checked))} />
                  <span dir="auto">{c.name}</span>
                </label>
              ))}
              <AddInput placeholder={t("+ New category (Enter)")} onAdd={(name) => onChange(addCategory(config, g.id, name, index).config)} />
            </div>
          ))}
        </div>
      )}
    </div>
  );
}
