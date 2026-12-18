import { useEffect, useState } from "react";
import { useEscape } from "../lib/useEscape";
import { useOverlayClose } from "../lib/useOverlayClose";
import type { EntitlementBundle, Entitlements } from "../api/types";

// One editable capability. A row is tri-state: inherit (value null) vs override (a set value); a
// boolean override is Allowed/Denied, a numeric one may be "Unlimited" (its sentinel: -1, or 0 for TTL).
type Field = {
  key:
    | "maxShortURLs" | "customKeys" | "maxCampaigns" | "maxUrlsPerCampaign" | "maxTtlSeconds" | "statsLevel" | "smartRouting"
    | "maxSeats" | "maxOwnedOrganizations" | "maxLandingPages" | "maxRouters" | "maxBrandProtections" | "customQR" | "formRelay" | "brandProtection" | "maxBlockedAttempts"
    | "maxQRCodesPerLink" | "statsHistoryDays";
  label: string;
  kind: "int" | "bool";
  unlimited?: number;
  help?: string;
};

const FIELDS: Field[] = [
  { key: "maxShortURLs", label: "Max short URLs", kind: "int", unlimited: -1 },
  { key: "customKeys", label: "Custom short codes", kind: "bool" },
  { key: "maxCampaigns", label: "Max campaigns", kind: "int", unlimited: -1 },
  { key: "maxUrlsPerCampaign", label: "Max URLs per campaign", kind: "int", unlimited: -1 },
  { key: "maxTtlSeconds", label: "Max link lifetime, seconds", kind: "int", unlimited: 0, help: "0 = unlimited" },
  { key: "statsLevel", label: "Stats depth (0–3)", kind: "int" },
  { key: "smartRouting", label: "Smart routing", kind: "bool" },
  { key: "maxSeats", label: "Max members per organization", kind: "int", unlimited: -1 },
  { key: "maxOwnedOrganizations", label: "Max organizations per user", kind: "int", unlimited: -1 },
  { key: "maxLandingPages", label: "Max landing pages", kind: "int", unlimited: -1 },
  { key: "maxRouters", label: "Max routers", kind: "int", unlimited: -1 },
  { key: "maxBrandProtections", label: "Max brand protections", kind: "int", unlimited: -1 },
  { key: "maxBlockedAttempts", label: "Max flagged URL attempts before auto-block", kind: "int", unlimited: -1 },
  { key: "maxQRCodesPerLink", label: "Max QR codes per short link", kind: "int", unlimited: -1 },
  { key: "statsHistoryDays", label: "Stats history, days", kind: "int", unlimited: -1 },
  { key: "customQR", label: "Branded QR (logo)", kind: "bool" },
  { key: "formRelay", label: "Form relay", kind: "bool" },
  { key: "brandProtection", label: "Brand protection", kind: "bool" },
];

function fmtEffective(v: number | boolean | undefined, f: Field): string {
  if (v === undefined) return "";
  if (f.kind === "bool") return v ? "allowed" : "denied";
  if (f.unlimited !== undefined && v === f.unlimited) return "unlimited";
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

  const setVal = (key: Field["key"], v: number | boolean | null) =>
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
          <button className="iconbtn" onClick={onClose} aria-label="Close">✕</button>
        </div>

        {!bundle ? (
          <div className="empty">{err || "Loading…"}</div>
        ) : (
          <div className="bundle-grid">
            {FIELDS.map((f) => {
              const raw = bundle[f.key] as number | boolean | null | undefined;
              const overriding = raw !== null && raw !== undefined;
              const effVal = effective ? (effective[f.key] as number | boolean) : undefined;
              return (
                <div className="bundle-row" key={f.key}>
                  <label className="bundle-name">
                    <input
                      type="checkbox"
                      checked={overriding}
                      onChange={(e) => setVal(f.key, e.target.checked ? (f.kind === "bool" ? true : (typeof effVal === "number" ? effVal : 0)) : null)}
                    />
                    <span>{f.label}</span>
                  </label>
                  <div className="bundle-ctl">
                    {!overriding ? (
                      <span className="bundle-inherit">
                        inherits{effVal !== undefined ? ` · now ${fmtEffective(effVal, f)}` : ""}
                      </span>
                    ) : f.kind === "bool" ? (
                      <select className="fld-input" value={raw ? "yes" : "no"} onChange={(e) => setVal(f.key, e.target.value === "yes")}>
                        <option value="yes">Allowed</option>
                        <option value="no">Denied</option>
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
                          <label className="bundle-unl" title={`${f.unlimited} = unlimited`}>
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
          <button className="btn btn-ghost" onClick={onClose}>Cancel</button>
          <button className="btn btn-primary" onClick={apply} disabled={!bundle || busy}>
            {busy ? "Saving…" : "Apply"}
          </button>
        </div>
      </div>
    </div>
  );
}
