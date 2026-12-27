import { useCallback, useEffect, useMemo, useState } from "react";
import { api } from "../api/client";
import type { FormSubmission, LandingPage } from "../api/types";
import { fmtDateTime, t } from "../lib/i18n";
import { useOverlayClose } from "../lib/useOverlayClose";
import { useEscape } from "../lib/useEscape";
import { useConfirm } from "./Confirm";

const msg = (e: unknown, fallback: string) => (e instanceof Error ? e.message : fallback);

const cell = (v: string | string[] | undefined) => (Array.isArray(v) ? v.join("; ") : v ?? "");

// The relay to the page's Submit URL, when it has one.
function RelayPill({ r }: { r: NonNullable<FormSubmission["relay"]> }) {
  const label = { pending: t("Sending…"), succeeded: t("Sent"), failed: t("Not sent"), cancelled: t("Cancelled") }[r.status];
  const cls = r.status === "succeeded" ? "pill-approved" : r.status === "pending" ? "pill-pending" : "pill-rejected";
  const tip = [r.lastError, r.statusCode ? `HTTP ${r.statusCode}` : "", r.attempts ? t("{count} attempts", { count: r.attempts }) : ""].filter(Boolean).join(" · ");
  return <span className={"pill " + cls} title={tip || undefined}>{label}</span>;
}

// SubmissionsDialog lists a form page's stored answers: a table (a column per field), CSV export, delete.
export function SubmissionsDialog({ page, onClose }: { page: LandingPage; onClose: () => void }) {
  const confirm = useConfirm();
  const overlay = useOverlayClose(onClose);
  useEscape(onClose);
  const [rows, setRows] = useState<FormSubmission[]>([]);
  const [total, setTotal] = useState(0);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [selected, setSelected] = useState<Set<string>>(new Set());

  const load = useCallback(async (before?: string) => {
    setLoading(true);
    setError(null);
    try {
      const r = await api.pageSubmissions(page.id, before);
      setRows((prev) => (before ? [...prev, ...r.submissions] : r.submissions));
      setTotal(r.total);
    } catch (e) {
      setError(msg(e, t("Failed to load submissions.")));
    } finally {
      setLoading(false);
    }
  }, [page.id]);

  useEffect(() => { void load(); }, [load]);

  const columns = useMemo(() => {
    const set = new Set<string>();
    rows.forEach((r) => Object.keys(r.fields).forEach((k) => set.add(k)));
    return [...set].sort();
  }, [rows]);
  const hasRelay = rows.some((r) => r.relay);

  async function exportCSV() {
    setError(null);
    try {
      const { blob, name } = await api.pageSubmissionsCSV(page.id);
      const url = URL.createObjectURL(blob);
      const a = document.createElement("a");
      a.href = url;
      a.download = name;
      a.click();
      URL.revokeObjectURL(url);
    } catch (e) {
      setError(msg(e, t("Export failed.")));
    }
  }

  async function remove(ids?: string[]) {
    const ok = await confirm({
      title: ids ? t("Delete {count} submissions?", { count: ids.length }) : t("Delete all {count} submissions?", { count: total }),
      body: t("The answers are deleted for good."),
      confirmLabel: t("Delete"),
      danger: true,
    });
    if (!ok) return;
    setError(null);
    try {
      await api.deletePageSubmissions(page.id, ids);
      setSelected(new Set());
      await load();
    } catch (e) {
      setError(msg(e, t("Couldn't delete the submissions.")));
    }
  }

  const toggle = (id: string) => setSelected((s) => {
    const n = new Set(s);
    if (n.has(id)) n.delete(id); else n.add(id);
    return n;
  });

  return (
    <div className="modal-overlay" {...overlay}>
      <div className="modal wide-modal" role="dialog" aria-label={t("Submissions")}>
        <div className="modal-head">
          <div>
            <h2>{t("Submissions: {name}", { name: page.name })}</h2>
            <div className="sub">{t("{count} answers", { count: total })}</div>
          </div>
          <button className="iconbtn" onClick={onClose} aria-label={t("Close")}>✕</button>
        </div>
        <div className="modal-body">
          {error && <div className="err">{error}</div>}
          <div className="toolbar-row">
            <button className="btn btn-ghost btn-sm" disabled={total === 0} onClick={() => void exportCSV()}>{t("Export CSV")}</button>
            {selected.size > 0 && <button className="btn btn-danger btn-sm" onClick={() => void remove([...selected])}>{t("Delete {count} selected", { count: selected.size })}</button>}
            {total > 0 && <button className="btn btn-ghost btn-sm" onClick={() => void remove()}>{t("Delete all")}</button>}
          </div>
          {rows.length === 0 ? (
            <div className="empty">{loading ? <><span className="spinner" /> {t("Loading…")}</> : t("No submissions yet.")}</div>
          ) : (
            <div className="table-wrap">
              <table className="links">
                <thead>
                  <tr>
                    <th />
                    <th>{t("Submitted")}</th>
                    {columns.map((c) => <th key={c}>{c}</th>)}
                    {hasRelay && <th>{t("Submit URL")}</th>}
                  </tr>
                </thead>
                <tbody>
                  {rows.map((r) => (
                    <tr key={r.id}>
                      <td><input type="checkbox" checked={selected.has(r.id)} onChange={() => toggle(r.id)} aria-label={t("Select")} /></td>
                      <td><span className="muted">{fmtDateTime(r.createdAt)}</span></td>
                      {columns.map((c) => <td key={c} className="cell-wrap">{cell(r.fields[c])}</td>)}
                      {hasRelay && <td>{r.relay && <RelayPill r={r.relay} />}</td>}
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
          {rows.length > 0 && rows.length < total && (
            <button className="btn btn-ghost btn-sm" disabled={loading} onClick={() => void load(rows[rows.length - 1].createdAt)}>{t("Load more")}</button>
          )}
        </div>
      </div>
    </div>
  );
}
