// The audit pages' two views: the log itself and the API usage analytics over it (docs/AUDIT.md). The view
// is kept in the page URL (?view=usage), so it survives a reload and can be shared.
import { useState } from "react";
import { useSearchParams } from "react-router-dom";
import AuditLog from "./AuditLog";
import ApiUsage from "./ApiUsage";
import { Seg } from "./StatsDashboard";
import { API_FILTER_PARAM, type LogFilters } from "../lib/apiUsage";
import { t } from "../lib/i18n";

export default function AuditTabs({ orgId }: { orgId: string | null }) {
  const [search, setSearch] = useSearchParams();
  const usage = search.get("view") === "usage";
  // the log's filters when opened from the analytics ("Show these entries in the audit log")
  const [initial, setInitial] = useState<{ n: number; f?: LogFilters }>({ n: 0 });
  const show = (v: "log" | "usage") =>
    setSearch((q) => {
      const out = new URLSearchParams(q);
      if (v === "usage") out.set("view", "usage");
      else {
        out.delete("view");
        out.delete(API_FILTER_PARAM);
      }
      return out;
    }, { replace: true });
  return (
    <>
      <div style={{ marginBottom: 14 }}>
        <Seg label={t("View")} value={usage ? "usage" : "log"} onChange={(v) => {
          if (v === "log" && usage) setInitial((x) => ({ n: x.n + 1 })); // a fresh, unfiltered log
          show(v);
        }} options={[["log", t("Log")], ["usage", t("API usage")]]} />
      </div>
      {usage ? (
        <ApiUsage orgId={orgId} onOpenLog={(f) => {
          setInitial((x) => ({ n: x.n + 1, f }));
          show("log");
        }} />
      ) : (
        <AuditLog key={`${orgId}-${initial.n}`} orgId={orgId} initial={initial.f} />
      )}
    </>
  );
}
