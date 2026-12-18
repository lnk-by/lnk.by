import { useEffect, useState } from "react";
import { api } from "../api/client";
import { ConditionEditor } from "./ConditionEditor";
import { ScheduleEditor } from "./ScheduleEditor";
import { emptySchedule, isBranchUI, isSchedule, scheduleSummary, scheduleToCEL, type Schedule } from "../lib/schedule";
import { useEscape } from "../lib/useEscape";
import type { ShortURL } from "../api/types";
import { t } from "../lib/i18n";

interface Row {
  label: string;
  targetKey: string;
  conditionCel: string;
  schedule: Schedule | null; // when set, this branch's condition is authored via the ScheduleEditor
}

// RouterEditor edits a router's branches. In "pick" mode (a link-hub page) each branch is a button;
// a condition shows it only to matching visitors. In "auto" mode (a transparent smart link) the
// branches are ordered rules — the first whose condition matches wins, else the default. The router
// is created/attached behind the scenes via the supplied attach callback.
export function RouterEditor({
  title,
  subtitle,
  name,
  mode,
  routerId,
  entryTarget,
  attach,
  onClose,
  onSaved,
}: {
  title: string;
  subtitle: string;
  name: string;
  mode: "pick" | "auto";
  routerId: string | null;
  entryTarget?: string; // the link's own target — the implicit fallback for an auto route
  attach: (routerId: string) => Promise<unknown>;
  onClose: () => void;
  onSaved: (routerId: string) => void;
}) {
  useEscape(onClose);
  const [rows, setRows] = useState<Row[]>([]);
  const [links, setLinks] = useState<ShortURL[]>([]);
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let alive = true;
    (async () => {
      try {
        const [ls, router] = await Promise.all([
          api.listShortURLs(),
          routerId ? api.getRouter(routerId) : Promise.resolve(null),
        ]);
        if (!alive) return;
        setLinks(ls);
        if (router) {
          setRows(router.branches.map((b) => {
            // A unified branch stores {attrCel, schedule} in condition_ui; a legacy schedule-only branch
            // stores the bare Schedule; anything else is attribute/raw CEL with no schedule.
            const ui = b.conditionUi;
            if (isBranchUI(ui)) {
              return { label: b.label ?? "", targetKey: b.targetKey ?? "", conditionCel: ui.attrCel ?? "", schedule: ui.schedule ?? null };
            }
            if (isSchedule(ui)) {
              return { label: b.label ?? "", targetKey: b.targetKey ?? "", conditionCel: "", schedule: ui };
            }
            return { label: b.label ?? "", targetKey: b.targetKey ?? "", conditionCel: b.conditionCel ?? "", schedule: null };
          }));
        }
      } catch (e) {
        if (alive) setError(e instanceof Error ? e.message : t("Couldn't load your links."));
      } finally {
        if (alive) setLoading(false);
      }
    })();
    return () => {
      alive = false;
    };
  }, [routerId]);

  const setRow = (i: number, patch: Partial<Row>) => setRows((rs) => rs.map((r, j) => (j === i ? { ...r, ...patch } : r)));
  const addRow = () => setRows((rs) => [...rs, { label: "", targetKey: "", conditionCel: "", schedule: null }]);
  const removeRow = (i: number) => setRows((rs) => rs.filter((_, j) => j !== i));
  const move = (i: number, d: number) =>
    setRows((rs) => {
      const j = i + d;
      if (j < 0 || j >= rs.length) return rs;
      const copy = [...rs];
      [copy[i], copy[j]] = [copy[j], copy[i]];
      return copy;
    });

  async function save() {
    const clean = rows.filter((r) => r.targetKey);
    if (mode === "pick" && clean.some((r) => !r.label.trim())) {
      setError(t("Give every button a label."));
      return;
    }
    setSaving(true);
    setError(null);
    try {
      const body = {
        name: name || (mode === "auto" ? t("Smart route") : t("Links")),
        mode,
        // No separate "otherwise": an auto route falls back to the entry link's own target.
        defaultTargetKey: null,
        branches: clean.map((r) => {
          // A branch ANDs its attribute condition with its schedule (either may be empty). Each half is
          // parenthesised before the AND so a top-level `||` in one can't bind across the other.
          const attrCel = r.conditionCel.trim();
          const schedCel = r.schedule ? scheduleToCEL(r.schedule) : "";
          const cel = attrCel && schedCel ? `(${attrCel}) && (${schedCel})` : attrCel || schedCel;
          // condition_ui carries the structured schedule only when present (an attribute-only branch
          // round-trips from its CEL); it keeps attrCel so the two halves separate again on reopen.
          const conditionUi = r.schedule ? { kind: "branch" as const, v: 1 as const, attrCel, schedule: r.schedule } : undefined;
          return { label: r.label.trim(), targetKey: r.targetKey, conditionCel: cel || null, conditionUi };
        }),
      };
      let rid = routerId;
      if (rid) {
        await api.updateRouter(rid, body);
      } else {
        const created = await api.createRouter(body);
        rid = created.id;
        await attach(rid);
      }
      onSaved(rid);
      onClose();
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Couldn't save."));
      setSaving(false);
    }
  }

  const linkOptions = links.map((l) => (
    <option key={l.key} value={l.key} dir="ltr">{l.key} → {l.target}</option>
  ));

  return (
    <div className="modal-overlay" onClick={onClose}>
      <div className="modal links-modal" onClick={(e) => e.stopPropagation()}>
        <div className="modal-head">
          <div>
            <h2>{title}</h2>
            <div className="sub">{subtitle}</div>
          </div>
          <button className="iconbtn" onClick={onClose} aria-label={t("Close")}>✕</button>
        </div>

        <div className="links-body">
          {error && <div className="err">{error}</div>}
          {loading ? (
            <div className="empty"><span className="spinner" /> {t("Loading…")}</div>
          ) : (
            <>
              {rows.length === 0 && <div className="empty">{mode === "auto" ? t("No rules yet — add your first below.") : t("No links yet — add your first below.")}</div>}
              {rows.map((row, i) => (
                <div className="branch" key={i}>
                  <div className="link-row">
                    <div className="link-reorder">
                      <button className="iconbtn icon" onClick={() => move(i, -1)} disabled={i === 0} aria-label={t("Move up")}>▲</button>
                      <button className="iconbtn icon" onClick={() => move(i, 1)} disabled={i === rows.length - 1} aria-label={t("Move down")}>▼</button>
                    </div>
                    {mode === "pick" && (
                      <input className="fld-input" placeholder={t("Button label")} value={row.label} onChange={(e) => setRow(i, { label: e.target.value })} />
                    )}
                    <select className="fld-input" value={row.targetKey} onChange={(e) => setRow(i, { targetKey: e.target.value })}>
                      <option value="">{t("Choose a short link…")}</option>
                      {linkOptions}
                    </select>
                    {mode === "pick" && row.schedule && scheduleToCEL(row.schedule) && (
                      <span className="sched-chip" title={t("This button shows only during these times")}>{scheduleSummary(row.schedule)}</span>
                    )}
                    <button className="iconbtn icon danger" onClick={() => removeRow(i)} aria-label={t("Remove")}>✕</button>
                  </div>
                  <ConditionEditor value={row.conditionCel} onChange={(cel) => setRow(i, { conditionCel: cel })} />
                  {row.schedule ? (
                    <div className="sched-wrap">
                      <div className="sched-head">
                        <span>🕒 {t("Schedule")}</span>
                        <button type="button" className="linklike" onClick={() => setRow(i, { schedule: null })}>{t("remove")}</button>
                      </div>
                      <ScheduleEditor schedule={row.schedule} onChange={(s) => setRow(i, { schedule: s })} />
                    </div>
                  ) : (
                    <button type="button" className="linklike sched-addbtn" onClick={() => setRow(i, { schedule: emptySchedule() })}>{t("+ Add schedule (time limit)")}</button>
                  )}
                </div>
              ))}
              <button className="btn btn-ghost btn-sm" onClick={addRow}>{mode === "auto" ? t("+ Add rule") : t("+ Add link")}</button>
              {mode === "auto" && (
                <div className="default-row">
                  <div className="default-head">{t("Otherwise →")} {entryTarget ? <span className="default-fallback" dir="ltr">{entryTarget}</span> : <span className="default-fallback">{t("this link's own target")}</span>}</div>
                  <div className="cond-any">{t("When no rule matches, the link goes to its own target. To change the fallback, edit this link's target on the Links page.")}</div>
                </div>
              )}
              {links.length === 0 && <div className="qr-tip">{t("You have no short links yet — create one on the Links page first.")}</div>}
            </>
          )}
        </div>

        <div className="links-foot">
          <button className="btn btn-ghost" onClick={onClose}>{t("Cancel")}</button>
          <button className="btn btn-primary" onClick={() => void save()} disabled={saving || loading}>
            {saving ? <span className="spinner" /> : t("Save")}
          </button>
        </div>
      </div>
    </div>
  );
}
