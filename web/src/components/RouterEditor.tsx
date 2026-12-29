import { useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { api } from "../api/client";
import { ConditionEditor } from "./ConditionEditor";
import { ScheduleEditor } from "./ScheduleEditor";
import { emptySchedule, isBranchUI, isSchedule, scheduleSummary, scheduleToCEL, type Schedule } from "../lib/schedule";
import { splitConditions, splitTotals } from "../lib/split";
import { useEscape } from "../lib/useEscape";
import type { ShortURL } from "../api/types";
import { t } from "../lib/i18n";
import { maybeStartTour } from "../lib/tours";
import { report } from "../lib/struggle";
import { session } from "../lib/session";
import { UsageMeter } from "./UsageMeter";
import { LimitNudge } from "./LimitNudge";
import { useUsage } from "../lib/useUsage";

interface Row {
  label: string;
  targetKey: string;
  conditionCel: string;
  schedule: Schedule | null; // when set, this branch's condition is authored via the ScheduleEditor
  split: number | null; // auto mode: this rule's share of a random traffic split, in percent
}

// splitGroup keys the rules that split together: those with the same other conditions.
const splitGroup = (r: Row) => `${r.conditionCel.trim()}|${r.schedule ? JSON.stringify(r.schedule) : ""}`;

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
  useEffect(() => (loading ? undefined : maybeStartTour("router", 300)), [loading]);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const meters = useUsage();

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
              return { label: b.label ?? "", targetKey: b.targetKey ?? "", conditionCel: ui.attrCel ?? "", schedule: ui.schedule ?? null, split: ui.split ?? null };
            }
            if (isSchedule(ui)) {
              return { label: b.label ?? "", targetKey: b.targetKey ?? "", conditionCel: "", schedule: ui, split: null };
            }
            return { label: b.label ?? "", targetKey: b.targetKey ?? "", conditionCel: b.conditionCel ?? "", schedule: null, split: null };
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
  const splitting = mode === "auto" && rows.some((r) => r.split != null);
  const addRow = () => setRows((rs) => [...rs, { label: "", targetKey: "", conditionCel: "", schedule: null, split: splitting ? 0 : null }]);
  // Turning the split on gives every rule an even share (editable); turning it off drops the shares.
  const toggleSplit = () =>
    setRows((rs) => {
      if (rs.some((r) => r.split != null)) return rs.map((r) => ({ ...r, split: null }));
      const share = Math.floor(100 / Math.max(rs.length + 1, 2)); // leave a share for the fallback
      return rs.map((r) => ({ ...r, split: share }));
    });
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
    if (clean.length === 0) report(session.email ?? "", { kind: "router-empty-save", screen: window.location.pathname });
    if (mode === "pick" && clean.some((r) => !r.label.trim())) {
      setError(t("Give every button a label."));
      return;
    }
    const splitRows = clean.map((r) => ({ split: mode === "auto" ? r.split : null, group: splitGroup(r) }));
    if (splitTotals(splitRows).some((g) => g.total > 100)) {
      setError(t("The traffic shares add up to more than 100%."));
      return;
    }
    const splitCels = splitConditions(splitRows);
    setSaving(true);
    setError(null);
    try {
      const body = {
        name: name || (mode === "auto" ? t("Smart route") : t("Links")),
        mode,
        // No separate "otherwise": an auto route falls back to the entry link's own target.
        defaultTargetKey: null,
        branches: clean.map((r, i) => {
          // A branch ANDs its attribute condition, its schedule and its traffic share (any may be empty).
          // Each part is parenthesised before the AND so a top-level `||` in one can't bind across another.
          const attrCel = r.conditionCel.trim();
          const schedCel = r.schedule ? scheduleToCEL(r.schedule) : "";
          const parts = [attrCel, schedCel, splitCels[i] ?? ""].filter(Boolean);
          const cel = parts.length > 1 ? parts.map((p) => `(${p})`).join(" && ") : parts[0] ?? "";
          // condition_ui carries the structured schedule / share only when present (an attribute-only
          // branch round-trips from its CEL); it keeps attrCel so the parts separate again on reopen.
          const split = splitCels[i] ? r.split : null;
          const conditionUi = r.schedule || split != null
            ? { kind: "branch" as const, v: 1 as const, attrCel, schedule: r.schedule, split }
            : undefined;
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
          {!routerId && <UsageMeter field="maxRouters" state={meters} />}
          {error && <div className="err">{error}</div>}
          <LimitNudge error={error} />
          {loading ? (
            <div className="empty"><span className="spinner" /> {t("Loading…")}</div>
          ) : (
            <>
              <div data-tour="router-rows">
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
                    {splitting && (
                      <label className="split-share" title={t("Share of this link's visitors sent here at random")}>
                        <input
                          className="fld-input"
                          type="number"
                          min={0}
                          max={100}
                          step={1}
                          dir="ltr"
                          value={row.split ?? ""}
                          placeholder="—"
                          onChange={(e) => setRow(i, { split: e.target.value === "" ? null : Math.max(0, Math.min(100, Math.round(Number(e.target.value)))) })}
                          aria-label={t("Traffic share, %")}
                        />
                        <span>%</span>
                      </label>
                    )}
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
              </div>
              <div style={{ display: "flex", gap: 8, flexWrap: "wrap" }} data-tour="router-add">
                <button className="btn btn-ghost btn-sm" onClick={addRow}>{mode === "auto" ? t("+ Add rule") : t("+ Add link")}</button>
                {mode === "auto" && (
                  <button className="btn btn-ghost btn-sm" onClick={toggleSplit} aria-pressed={splitting}>
                    {splitting ? t("Stop splitting traffic") : t("⚖ Split traffic (A/B)")}
                  </button>
                )}
              </div>
              {splitting && <SplitSummary rows={rows} />}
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
          {routerId && mode === "auto" && (
            <Link className="btn btn-ghost" to={`/analytics/flows/router/${routerId}`} style={{ marginInlineEnd: "auto" }}>
              {t("Flow statistics →")}
            </Link>
          )}
          <button className="btn btn-ghost" onClick={onClose}>{t("Cancel")}</button>
          <button className="btn btn-primary" onClick={() => void save()} disabled={saving || loading} data-tour="router-save">
            {saving ? <span className="spinner" /> : t("Save")}
          </button>
        </div>
      </div>
    </div>
  );
}

// SplitSummary explains the split: each group's shares, and where the rest of the traffic goes.
function SplitSummary({ rows }: { rows: Row[] }) {
  const groups = splitTotals(rows.filter((r) => r.targetKey).map((r) => ({ split: r.split, group: splitGroup(r) })));
  return (
    <div className="cond-any split-summary">
      <div>{t("Each visitor gets one random number per route, kept between visits, so the shares are exact: a rule with a share takes that part of the matching visitors, in order.")}</div>
      {groups.map((g, i) => (
        <div key={i} className={g.total > 100 ? "err" : undefined}>
          {(groups.length > 1 ? `${g.group.split("|")[0] || t("Any visitor")}: ` : "") +
            (g.total > 100
              ? t("the shares add up to {total}% — more than 100%.", { total: g.total })
              : t("{total}% split; the remaining {rest}% go to the next rules or the fallback.", { total: g.total, rest: 100 - g.total }))}
        </div>
      ))}
    </div>
  );
}
