import { Link } from "react-router-dom";
import type { ConversionSettingsView } from "../api/types";
import { t } from "../lib/i18n";

export type ConversionTracking = "inherit" | "on" | "off";

// The link editor's conversion-tracking choice (docs/CONVERSIONS.md): "inherit" follows the organization's
// default. org: the organization's settings (null = unknown or not loaded). "On" needs the plan, so it is
// disabled without it (a link already on stays selectable, so it can be turned off).
export function ConversionTrackingControl({ value, onChange, org, landingPage }: {
  value: ConversionTracking;
  onChange: (v: ConversionTracking) => void;
  org: ConversionSettingsView | null;
  landingPage?: boolean;
}) {
  const available = org?.available ?? false;
  const def = org ? (org.enabled ? t("on") : t("off")) : null;
  return (
    <div className="conv-control">
      <label className="sched-field">
        <span>{t("Conversion tracking")}</span>
        <select aria-label={t("Conversion tracking")} value={value} onChange={(e) => onChange(e.target.value as ConversionTracking)}>
          <option value="inherit">{def ? t("Organization default ({value})", { value: def }) : t("Organization default")}</option>
          <option value="on" disabled={!available && value !== "on"}>{t("On")}</option>
          <option value="off">{t("Off")}</option>
        </select>
      </label>
      <div className="sched-hint">
        {landingPage
          ? t("Links that open a landing page don't pass a click id on yet.")
          : !available && org
            ? <>{t("Conversion tracking isn't included in your plan.")} <Link to="/plan">{t("See plans")}</Link></>
            : t("Adds lnk_cid=<click id> to the destination so your site can report sign-ups and sales back to this link.")}
      </div>
    </div>
  );
}
