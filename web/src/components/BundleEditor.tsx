import { useEffect, useState } from "react";
import { useEscape } from "../lib/useEscape";
import { useOverlayClose } from "../lib/useOverlayClose";
import type { EntitlementBundle, Entitlements } from "../api/types";
import { t } from "../lib/i18n";
import { BONUS_ICON, flagFromBonus, limitParts, limitText } from "../lib/bonus";

// One editable capability. A row is tri-state: inherit (value null) vs override (a set value); a
// boolean override is Allowed/Denied, a numeric one may be "Unlimited" (its sentinel: -1, or 0 for TTL).
type Field = {
  key:
    | "maxShortURLs" | "customKeys" | "maxCampaigns" | "maxUrlsPerCampaign" | "maxTtlSeconds" | "statsLevel" | "smartRouting"
    | "maxSeats" | "maxOwnedOrganizations" | "maxLandingPages" | "maxRouters" | "maxBrandProtections" | "customQR" | "formRelay" | "brandProtection" | "maxBlockedAttempts"
    | "maxQRCodesPerLink" | "statsHistoryDays" | "customQRRefs" | "maxApiTokens" | "apiTokenTtls" | "qrStats" | "previewRefreshMinDays" | "linkPasswords" | "maxNotificationSubscriptions" | "auditDays" | "maxVisitorPeriodDays" | "maxUploadMb" | "storageMb" | "assistantQuestionsMonthly" | "cityStats" | "conversionsMonthly" | "maxMonitoredHosts" | "healthCheckMinutes";
  label: string;
  kind: "int" | "bool" | "text";
  unlimited?: number;
  help?: string;
};

// A function, not a module constant: the labels are translated in the current UI language.
const fields = (): Field[] => [
  { key: "maxShortURLs", label: t("Max short URLs"), kind: "int", unlimited: -1 },
  { key: "customKeys", label: t("Custom short codes"), kind: "bool" },
  { key: "maxCampaigns", label: t("Max campaigns"), kind: "int", unlimited: -1 },
  { key: "maxUrlsPerCampaign", label: t("Max URLs per campaign"), kind: "int", unlimited: -1 },
  { key: "maxTtlSeconds", label: t("Max link lifetime, seconds"), kind: "int", unlimited: 0, help: t("0 = unlimited") },
  { key: "statsLevel", label: t("Stats depth (0–3)"), kind: "int" },
  { key: "smartRouting", label: t("Smart routing"), kind: "bool" },
  { key: "maxSeats", label: t("Max members per organization"), kind: "int", unlimited: -1 },
  { key: "maxOwnedOrganizations", label: t("Max organizations per user"), kind: "int", unlimited: -1 },
  { key: "maxLandingPages", label: t("Max landing pages"), kind: "int", unlimited: -1 },
  { key: "maxRouters", label: t("Max routers"), kind: "int", unlimited: -1 },
  { key: "maxBrandProtections", label: t("Max brand protections"), kind: "int", unlimited: -1 },
  { key: "maxBlockedAttempts", label: t("Max flagged URL attempts before auto-block"), kind: "int", unlimited: -1 },
  { key: "maxQRCodesPerLink", label: t("Max QR codes per short link"), kind: "int", unlimited: -1 },
  { key: "statsHistoryDays", label: t("Stats history, days"), kind: "int", unlimited: -1 },
  { key: "maxApiTokens", label: t("Max API tokens"), kind: "int", unlimited: -1, help: t("0 = no API access") },
  { key: "auditDays", label: t("Audit log, days"), kind: "int", unlimited: -1, help: t("0 = no audit log view") },
  { key: "maxVisitorPeriodDays", label: t("Longest visitor counting period, days"), kind: "int", help: t("1 = a day, 7 = a week, 31 = a month, 92 = 3 months, 366 = a year") },
  { key: "maxUploadMb", label: t("Largest upload, MB"), kind: "int", help: t("1–100 MB per file") },
  { key: "storageMb", label: t("Storage, MB"), kind: "int", unlimited: -1, help: t("Total size of the organization's uploads; 1024 = 1 GB") },
  { key: "assistantQuestionsMonthly", label: t("AI assistant questions a month"), kind: "int", unlimited: -1, help: t("Ask lnk.by; 0 = not available") },
  { key: "conversionsMonthly", label: t("Conversions a month"), kind: "int", unlimited: -1, help: t("Leads, sales and refunds tracked; 0 = no conversion tracking") },
  { key: "maxMonitoredHosts", label: t("Monitored hosts"), kind: "int", unlimited: -1, help: t("Hosts whose links are health-checked; 0 = none") },
  { key: "healthCheckMinutes", label: t("Health check interval, minutes"), kind: "int", help: t("≥ 1; lower = more often") },
  { key: "apiTokenTtls", label: t("API token lifetimes"), kind: "text", help: t("e.g. 24h,72h or 30d,90d,never; the first is the default") },
  { key: "maxNotificationSubscriptions", label: t("Max notification subscriptions"), kind: "int", unlimited: -1, help: t("Webhooks and chat notifications; 0 = none") },
  { key: "customQR", label: t("Branded QR (logo)"), kind: "bool" },
  { key: "formRelay", label: t("Form relay"), kind: "bool" },
  { key: "brandProtection", label: t("Brand protection"), kind: "bool" },
  { key: "customQRRefs", label: t("Custom QR refs"), kind: "bool" },
  { key: "qrStats", label: t("QR statistics"), kind: "bool", help: t("QR scans vs link clicks and per QR code, on any stats level") },
  { key: "cityStats", label: t("City statistics"), kind: "bool", help: t("The Cities breakdown (approximate), on any stats level") },
  { key: "previewRefreshMinDays", label: t("Fastest link-preview refresh, days"), kind: "int", help: t("≥ 1; lower = more often") },
  { key: "linkPasswords", label: t("Password-protected links"), kind: "bool" },
];

function fmtEffective(v: number | boolean | string | undefined, f: Field, effective?: Entitlements | null): string {
  if (v === undefined) return "";
  if (f.kind === "text") return String(v);
  if (f.kind === "bool") return v ? (effective && flagFromBonus(effective, f.key) ? `${BONUS_ICON} ${t("allowed (bonus)")}` : t("allowed")) : t("denied");
  // a grant (Referral bonus, comp) on top of the plan: "1,000 + 300 bonus"
  if (effective && limitParts(effective, f.key).bonus > 0) return `${BONUS_ICON} ${limitText(effective, f.key)}`;
  if (f.unlimited !== undefined && v === f.unlimited) return t("unlimited");
  return String(v);
}

// BundleEditor edits a sparse capability override bundle. Each row either inherits (null) or pins a
// value; the effective (resolved) value is shown beside an inherited row so the consequence is clear.
export function BundleEditor({
  title,
  subtitle,
  effective,
  load,
  save,
  onClose,
  onSaved,
}: {
  title: string;
  subtitle?: string;
  effective?: Entitlements | null;
  load: () => Promise<EntitlementBundle>;
  save: (b: EntitlementBundle) => Promise<unknown>;
  onClose: () => void;
  onSaved?: (result: unknown) => void;
}) {
  useEscape(onClose);
  const overlay = useOverlayClose(onClose);
  const [bundle, setBundle] = useState<EntitlementBundle | null>(null);
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    load()
      .then(setBundle)
      .catch((e) => setErr(e?.message ?? String(e)));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const setVal = (key: Field["key"], v: number | boolean | string | null) =>
    setBundle((b) => (b ? { ...b, [key]: v } : b));

  const apply = async () => {
    if (!bundle) return;
    setBusy(true);
    setErr("");
    try {
      const r = await save(bundle);
      onSaved?.(r);
      onClose();
    } catch (e) {
      setErr((e as Error)?.message ?? String(e));
      setBusy(false);
    }
  };

  return (
    <div className="modal-overlay" {...overlay}>
      <div className="modal" onClick={(e) => e.stopPropagation()}>
        <div className="modal-head">
          <div>
            <h2>{title}</h2>
            {subtitle && <div className="sub">{subtitle}</div>}
          </div>
          <button className="iconbtn" onClick={onClose} aria-label={t("Close")}>✕</button>
        </div>

        {!bundle ? (
          <div className="empty">{err || t("Loading…")}</div>
        ) : (
          <div className="bundle-grid">
            {fields().map((f) => {
              const raw = bundle[f.key] as number | boolean | string | null | undefined;
              const overriding = raw !== null && raw !== undefined;
              const effVal = effective ? (effective[f.key] as number | boolean | string) : undefined;
              return (
                <div className="bundle-row" key={f.key}>
                  <label className="bundle-name">
                    <input
                      type="checkbox"
                      checked={overriding}
                      onChange={(e) =>
                        setVal(
                          f.key,
                          !e.target.checked ? null
                            : f.kind === "bool" ? true
                            : f.kind === "text" ? (typeof effVal === "string" ? effVal : "")
                            : typeof effVal === "number" ? effVal : 0,
                        )
                      }
                    />
                    <span>{f.label}</span>
                  </label>
                  <div className="bundle-ctl">
                    {!overriding ? (
                      <span className="bundle-inherit">
                        {effVal !== undefined ? t("inherits · now {value}", { value: fmtEffective(effVal, f, effective) }) : t("inherits")}
                      </span>
                    ) : f.kind === "text" ? (
                      <input className="fld-input" type="text" dir="ltr" value={String(raw)} title={f.help} onChange={(e) => setVal(f.key, e.target.value)} />
                    ) : f.kind === "bool" ? (
                      <select className="fld-input" value={raw ? "yes" : "no"} onChange={(e) => setVal(f.key, e.target.value === "yes")}>
                        <option value="yes">{t("Allowed")}</option>
                        <option value="no">{t("Denied")}</option>
                      </select>
                    ) : (
                      <div className="bundle-int">
                        <input
                          className="fld-input"
                          type="number"
                          value={Number(raw)}
                          onChange={(e) => setVal(f.key, Number(e.target.value))}
                        />
                        {f.unlimited !== undefined && (
                          <label className="bundle-unl" title={t("{value} = unlimited", { value: String(f.unlimited) })}>
                            <input
                              type="checkbox"
                              checked={Number(raw) === f.unlimited}
                              onChange={(e) => setVal(f.key, e.target.checked ? (f.unlimited as number) : (typeof effVal === "number" && effVal !== f.unlimited ? effVal : 0))}
                            />
                            ∞
                          </label>
                        )}
                      </div>
                    )}
                  </div>
                </div>
              );
            })}
          </div>
        )}

        {err && bundle && <div className="form-error">{err}</div>}
        <div className="links-foot">
          <button className="btn btn-ghost" onClick={onClose}>{t("Cancel")}</button>
          <button className="btn btn-primary" onClick={apply} disabled={!bundle || busy}>
            {busy ? t("Saving…") : t("Apply")}
          </button>
        </div>
      </div>
    </div>
  );
}
