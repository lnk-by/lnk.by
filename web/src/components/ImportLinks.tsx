import { useState, type ChangeEvent } from "react";
import { api } from "../api/client";
import type { ImportErrorCode, ImportReport, ImportRow } from "../api/types";
import { fmtNum, t } from "../lib/i18n";
import { useEscape } from "../lib/useEscape";

// Bulk import of links from CSV (see docs/CSV_IMPORT.md): upload or paste → a dry run that checks
// every row → "Import N links" → the results, downloadable as CSV. Rows without a campaign join the
// campaign selected on the Links view.

const MAX_ROWS = 1000; // mirrors shorturl.MaxImportRows
const MAX_BYTES = 1 << 20; // mirrors shorturl.MaxImportBytes

// Localized short labels for the server's error codes; the server's English reason is the tooltip.
function codeLabel(code: ImportErrorCode | undefined): string {
  switch (code) {
    case "invalid_url": return t("Invalid URL");
    case "key_taken": return t("Code already taken");
    case "key_duplicate": return t("Code repeated in this file");
    case "blocked": return t("Blocked by link safety screening");
    case "plan_limit": return t("Plan limit reached");
    case "forbidden": return t("Not allowed on your plan");
    case "not_found": return t("Campaign not found");
    case "invalid": return t("Invalid value");
    default: return t("Failed");
  }
}

function statusLabel(r: ImportRow): string {
  switch (r.status) {
    case "ok": return t("Ready");
    case "created": return t("Created");
    case "exists": return t("Already exists");
    default: return codeLabel(r.code);
  }
}

// Spreadsheet formula injection guard for echoed cells (same rule as the server's CSV).
const safe = (s: string) => (/^[=+\-@\t\r]/.test(s) ? "'" + s : s);
const cell = (s: string) => (/[",\n\r]/.test(s) ? `"${s.replace(/"/g, '""')}"` : s);

// The results as CSV — the same columns as the API's ?format=csv.
function resultsCSV(rows: ImportRow[]): string {
  const head = "row,status,code,reason,target,key,shortUrl";
  const lines = rows.map((r) =>
    [String(r.row), r.status, r.code ?? "", safe(r.reason ?? ""), safe(r.target), safe(r.key ?? ""), r.shortUrl ?? ""].map(cell).join(","),
  );
  return [head, ...lines].join("\r\n") + "\r\n";
}

function download(text: string, name: string) {
  const url = URL.createObjectURL(new Blob(["\ufeff" + text], { type: "text/csv;charset=utf-8" }));
  const a = document.createElement("a");
  a.href = url;
  a.download = name;
  a.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

export function ImportLinks({
  campaignId,
  campaignName,
  onClose,
  onImported,
}: {
  campaignId: string | null;
  campaignName: string;
  onClose: () => void;
  onImported: () => void;
}) {
  const [csv, setCsv] = useState("");
  const [fileName, setFileName] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [report, setReport] = useState<ImportReport | null>(null); // the dry run, then the real import
  useEscape(onClose, true);

  async function pickFile(e: ChangeEvent<HTMLInputElement>) {
    const f = e.target.files?.[0];
    e.target.value = "";
    if (!f) return;
    if (f.size > MAX_BYTES) {
      setError(t("The file is larger than {size}.", { size: "1 MiB" }));
      return;
    }
    try {
      setCsv(await f.text());
      setFileName(f.name);
      setError(null);
      setReport(null);
    } catch {
      setError(t("Couldn't read the file."));
    }
  }

  async function run(dryRun: boolean) {
    setBusy(true);
    setError(null);
    try {
      const r = await api.importShortURLs(csv, { dryRun, campaignId });
      setReport(r);
      if (!dryRun && r.created > 0) onImported();
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Import failed."));
    } finally {
      setBusy(false);
    }
  }

  const done = report && !report.dryRun;
  const ready = report?.dryRun ? report.ok : 0;

  return (
    <div className="modal-overlay" onClick={onClose}>
      <div className="modal import-modal" onClick={(e) => e.stopPropagation()}>
        <div className="modal-head">
          <div>
            <h2>{t("Import links from CSV")}</h2>
            <div className="sub">
              {t("Up to {rows} rows and {size} per import.", { rows: fmtNum(MAX_ROWS), size: "1 MiB" })}{" "}
              <a className="import-template" href={api.importTemplateUrl()} download>⬇ {t("Download the template")}</a>
            </div>
          </div>
          <button className="iconbtn" onClick={onClose} aria-label={t("Close")}>✕</button>
        </div>

        <div className="import-body">
          {!report && (
            <>
              <p className="muted import-help">
                {t("The first line names the columns: target (required), key, campaign, validFrom, validUntil, totalLimit, dailyLimit, hourlyLimit. Comma, semicolon or tab separated. Put a URL that contains commas in double quotes.")}
              </p>
              <label className="btn btn-ghost import-file">
                {t("Choose a CSV file…")}
                <input type="file" accept=".csv,.tsv,.txt" onChange={(e) => void pickFile(e)} hidden />
              </label>
              {fileName && <span className="muted import-filename" dir="ltr">{fileName}</span>}
              <textarea
                className="fld-input import-paste"
                dir="ltr"
                rows={8}
                placeholder={t("…or paste rows here, e.g.\ntarget,key\nhttps://example.com/spring,spring")}
                value={csv}
                onChange={(e) => { setCsv(e.target.value); setFileName(""); }}
              />
              {campaignId && (
                <div className="create-campaign-hint">{t("Rows without a campaign join “{campaign}”.", { campaign: campaignName })}</div>
              )}
            </>
          )}

          {report && (
            <>
              <div className="import-summary">
                {report.dryRun
                  ? t("{ok} ready, {exists} already exist, {failed} with errors", { ok: report.ok, exists: report.exists, failed: report.failed })
                  : t("{created} created, {exists} already existed, {failed} failed", { created: report.created, exists: report.exists, failed: report.failed })}
              </div>
              {done && report.created > 0 && <div className="muted import-help">{t("Link previews are fetched in the background and appear shortly.")}</div>}
              {report.warnings.map((w) => (
                <div key={w} className="import-warning">⚠ {w}</div>
              ))}
              <div className="table-wrap import-table">
                <table className="links">
                  <thead>
                    <tr>
                      <th>{t("Line")}</th>
                      <th>{t("Destination")}</th>
                      <th>{done ? t("Short link") : t("Custom code")}</th>
                      <th>{t("Status")}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {report.rows.map((r) => (
                      <tr key={r.row} className={r.status === "error" ? "import-row-error" : undefined}>
                        <td className="mono">{r.row}</td>
                        <td className="mono import-target" dir="ltr" title={r.target}>{r.target}</td>
                        <td className="mono" dir="ltr">
                          {r.shortUrl ? <a href={r.shortUrl} target="_blank" rel="noreferrer">{r.shortUrl}</a> : r.key || <span className="muted">{t("(generated)")}</span>}
                        </td>
                        <td title={r.reason}>
                          <span className={"import-status import-" + r.status}>{statusLabel(r)}</span>
                          {r.status === "error" && r.reason && <div className="muted import-reason">{r.reason}</div>}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </>
          )}
          {error && <div className="err">{error}</div>}
        </div>

        <div className="links-foot">
          {!report && (
            <>
              <button className="btn btn-ghost" onClick={onClose}>{t("Cancel")}</button>
              <button className="btn btn-primary" disabled={busy || !csv.trim()} onClick={() => void run(true)}>
                {busy ? <span className="spinner" /> : t("Check rows")}
              </button>
            </>
          )}
          {report?.dryRun && (
            <>
              <button className="btn btn-ghost" onClick={() => setReport(null)}>{t("Edit rows")}</button>
              <button className="btn btn-primary" disabled={busy || ready === 0} onClick={() => void run(false)}>
                {busy ? <span className="spinner" /> : t("Import {count} links", { count: ready })}
              </button>
            </>
          )}
          {done && (
            <>
              <button className="btn btn-ghost" onClick={() => download(resultsCSV(report.rows), "links-import-results.csv")}>{t("Download results")}</button>
              <button className="btn btn-primary" onClick={onClose}>{t("Done")}</button>
            </>
          )}
        </div>
      </div>
    </div>
  );
}
