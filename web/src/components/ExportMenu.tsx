import { useEffect, useRef, useState } from "react";
import { api } from "../api/client";
import type { ExportTable, SummaryParams } from "../api/types";
import { t } from "../lib/i18n";

// The dashboard's Export menu: the scope and period on screen as granular rows (GET /stats/export).
// One table as CSV, or every table the plan allows as a ZIP of CSVs or as JSON. Tables above the plan's
// statistics level are shown disabled. A function, not a constant: the labels are in the current UI language.
const tables = (): { table: ExportTable; level: number; label: string; hint: string }[] => [
  { table: "links", level: 1, label: t("Links"), hint: t("Each link with its target, campaign and clicks in the period") },
  { table: "daily", level: 2, label: t("Clicks per day"), hint: t("One row per day and link") },
  { table: "hourly", level: 3, label: t("Clicks per hour"), hint: t("One row per hour and link, with QR scans, in the chosen time zone") },
  { table: "breakdowns", level: 3, label: t("Breakdowns"), hint: t("Referrers, countries, devices, QR codes and tags per day and link") },
];

function save(blob: Blob, name: string) {
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = name;
  a.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

export function ExportMenu({ params, level }: { params: SummaryParams; level: number }) {
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const ref = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!open) return;
    const close = (e: MouseEvent) => {
      if (!ref.current?.contains(e.target as Node)) setOpen(false);
    };
    const esc = (e: KeyboardEvent) => e.key === "Escape" && setOpen(false);
    document.addEventListener("mousedown", close);
    document.addEventListener("keydown", esc);
    return () => {
      document.removeEventListener("mousedown", close);
      document.removeEventListener("keydown", esc);
    };
  }, [open]);

  async function run(format: "csv" | "json" | "zip", table?: ExportTable) {
    setOpen(false);
    setBusy(true);
    setError(null);
    try {
      const { blob, name } = await api.statsExport(params, format, table);
      save(blob, name);
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Export failed."));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="ctl export-menu" ref={ref}>
      <span>&nbsp;</span>
      <button type="button" className="iconbtn" aria-haspopup="menu" aria-expanded={open} disabled={busy} onClick={() => setOpen((o) => !o)}
        title={error ?? t("Download this period's statistics")}>
        {busy ? <span className="spinner" /> : <>{t("Export")} ▾</>}
      </button>
      {error && <span className="export-err" role="alert">{error}</span>}
      {open && (
        <div className="menu" role="menu">
          <div className="menu-label">{t("CSV — one table")}</div>
          {tables().map((x) => (
            <button key={x.table} type="button" role="menuitem" className="menu-item" disabled={x.level > level} title={x.level > level ? t("Not included in your plan") : x.hint}
              onClick={() => void run("csv", x.table)}>
              {x.label}
            </button>
          ))}
          <div className="menu-sep" />
          <button type="button" role="menuitem" className="menu-item" onClick={() => void run("zip")} title={t("A CSV file per table, in one ZIP")}>
            {t("All tables (ZIP of CSV)")}
          </button>
          <button type="button" role="menuitem" className="menu-item" onClick={() => void run("json")} title={t("Every table in one JSON file")}>
            {t("All tables (JSON)")}
          </button>
        </div>
      )}
    </div>
  );
}
