import { useMemo } from "react";
import { t } from "../lib/i18n";
import { UTM_KEYS, getParam, isWebUrl, looksSigned, previewMerge, setParam, utmSuggestions, type Passthrough, type UtmKey } from "../lib/utm";
import { SuggestInput } from "./SuggestInput";

// The example click shown in the "Visitors will land on…" line.
const EXAMPLE = { utm_source: "newsletter" };

const label = (k: UtmKey): string =>
  ({
    utm_source: t("Source"),
    utm_medium: t("Medium"),
    utm_campaign: t("Campaign"),
    utm_term: t("Term"),
    utm_content: t("Content"),
  })[k];

const PLACEHOLDERS: Record<UtmKey, string> = {
  utm_source: "newsletter",
  utm_medium: "email",
  utm_campaign: "spring_sale",
  utm_term: "running+shoes",
  utm_content: "logolink",
};

/**
 * Link-editor block: the target URL with a UTM builder (fields write into the URL's query and read
 * back from it), the link's UTM passthrough setting, and where an example click would land.
 * With editTarget=false (landing-page or smart links) only the passthrough setting is shown.
 * usedTargets (the org's other links' targets) feed the fields' suggestions.
 */
export function UtmBuilder({
  target,
  onTarget,
  passthrough,
  onPassthrough,
  orgDefault,
  editTarget,
  shortLink,
  usedTargets = [],
}: {
  target: string;
  onTarget: (v: string) => void;
  passthrough: Passthrough;
  onPassthrough: (v: Passthrough) => void;
  orgDefault: boolean | null; // null = unknown (not loaded)
  editTarget: boolean;
  shortLink: string;
  usedTargets?: string[];
}) {
  const web = isWebUrl(target);
  const suggestions = useMemo(
    () => Object.fromEntries(UTM_KEYS.map((k) => [k, utmSuggestions(k, usedTargets)])) as Record<UtmKey, string[]>,
    [usedTargets],
  );
  const effective = passthrough === "on" || (passthrough === "inherit" && orgDefault === true);
  const signed = web && looksSigned(target);
  const landing = effective ? previewMerge(target, EXAMPLE) : target;
  const inheritLabel =
    orgDefault === null
      ? t("Organization default")
      : orgDefault
        ? t("Organization default (on)")
        : t("Organization default (off)");

  const field = (k: UtmKey) => (
    <label key={k} className="sched-field">
      <span>{label(k)} <code className="utm-key">{k}</code></span>
      <SuggestInput
        dir="ltr"
        value={getParam(target, k)}
        suggestions={suggestions[k]}
        placeholder={PLACEHOLDERS[k]}
        disabled={!web}
        onChange={(v) => onTarget(setParam(target, k, v))}
      />
    </label>
  );

  return (
    <div className="utm-builder">
      {editTarget && (
        <>
          <label className="sched-field">
            <span>{t("Destination URL")}</span>
            <input dir="ltr" value={target} onChange={(e) => onTarget(e.target.value)} />
          </label>
          <div className="utm-grid">{UTM_KEYS.map(field)}</div>
          {!web && <div className="sched-hint">{t("UTM tags can be added only to an http(s) destination.")}</div>}
        </>
      )}
      <label className="sched-field">
        <span>{t("Forward UTM parameters from the short link")}</span>
        <select value={passthrough} onChange={(e) => onPassthrough(e.target.value as Passthrough)}>
          <option value="inherit">{inheritLabel}</option>
          <option value="on">{t("On")}</option>
          <option value="off">{t("Off")}</option>
        </select>
      </label>
      <div className="sched-hint">
        {t("When on, utm_* tags on a click (e.g. from a newsletter) are passed on to the destination, and a scan of one of the link’s QR codes adds utm_medium=qr and utm_source=<code ref>. Tags already in the destination win.")}
      </div>
      {editTarget && (
        <div className="utm-result">
          <div className="muted">
            {t("A click on")} <code dir="ltr">{shortLink}?utm_source=newsletter</code>
          </div>
          <div>
            {t("Visitors will land on")} <code dir="ltr" className="utm-dest">{landing}</code>
          </div>
          {effective && signed && <div className="sched-hint">{t("This destination looks like a signed URL, so no parameters are added to it.")}</div>}
        </div>
      )}
    </div>
  );
}
