import { useEffect, useState } from "react";
import { useNavigate } from "react-router-dom";
import { api } from "../api/client";
import { SignInPrompt } from "../components/SignInPrompt";
import { CountrySelect } from "../components/CountrySelect";
import { ConnectedAccounts } from "../components/ConnectedAccounts";
import { session } from "../lib/session";
import { useSession } from "../lib/useSession";
import { useTheme } from "../lib/useTheme";
import { setTheme, themes, type ThemeChoice } from "../lib/theme";
import { t } from "../lib/i18n";
import { avatarColor, initials } from "../lib/avatar";
import type { Me, Organization, PreviewSettings } from "../api/types";
import { rich } from "../lib/rich";

// User-level settings: profile, appearance (theme), plan and organizations. Admin/platform
// configuration lives separately under System settings.
export default function Settings() {
  const { isLoggedIn } = useSession();
  const navigate = useNavigate();
  const theme = useTheme();
  const [me, setMe] = useState<Me | null>(null);
  const [orgs, setOrgs] = useState<Organization[]>([]);
  const [planName, setPlanName] = useState<string | null>(null);
  // The active org's geo hint, shown only when the signed-in user may edit it (org admin or
  // superadmin). null = not loaded / not manageable, so the card stays hidden.
  const [orgGeo, setOrgGeo] = useState<{ orgId: string; name: string; code: string } | null>(null);
  const [geoSaved, setGeoSaved] = useState(false);
  // The active org's link defaults (UTM passthrough), same edit-rights gate as the geo hint.
  const [orgUtm, setOrgUtm] = useState<boolean | null>(null);
  const [utmSaved, setUtmSaved] = useState(false);
  // The active org's automatic link-preview refresh policy, same edit-rights gate.
  const [orgPreview, setOrgPreview] = useState<PreviewSettings | null>(null);
  const [previewSaved, setPreviewSaved] = useState(false);
  const [previewError, setPreviewError] = useState<string | null>(null);

  useEffect(() => {
    if (!isLoggedIn) return;
    let active = true;
    (async () => {
      const [meData, orgList] = await Promise.all([
        api.me().catch(() => null),
        api.listOrganizations().catch(() => [] as Organization[]),
      ]);
      if (!active) return;
      if (meData) setMe(meData);
      setOrgs(orgList);

      const oid = session.orgId;
      if (!oid) return;
      api.entitlements(oid).then((e) => active && setPlanName(e.name)).catch(() => {});
      // Gate the geo-hint card on edit rights: a superadmin, or an 'admin' member of the active org.
      Promise.all([
        api.listMembers(oid),
        api.getOrgExpectedCountry(oid),
        api.getOrgLinkSettings(oid).catch(() => null),
        api.getOrgPreviewSettings(oid).catch(() => null),
      ])
        .then(([members, geo, links, previews]) => {
          if (!active) return;
          const mine = members.find((m) => m.customerId === meData?.userId);
          if (meData?.superadmin || mine?.role === "admin") {
            const org = orgList.find((o) => o.id === oid);
            setOrgGeo({ orgId: oid, name: org?.name ?? t("this organization"), code: geo.expectedCountry });
            if (links) setOrgUtm(links.utmPassthrough);
            if (previews) setOrgPreview(previews);
          }
        })
        .catch(() => {});
    })();
    return () => {
      active = false;
    };
  }, [isLoggedIn]);

  async function saveOrgGeo(code: string) {
    if (!orgGeo || code === orgGeo.code) return;
    try {
      await api.setOrgExpectedCountry(orgGeo.orgId, code);
      setOrgGeo({ ...orgGeo, code });
      setGeoSaved(true);
      setTimeout(() => setGeoSaved(false), 1500);
    } catch {
      /* surfaced inline below via a reload-on-next-open; keep the field responsive */
    }
  }

  async function saveOrgUtm(on: boolean) {
    if (!orgGeo) return;
    try {
      const ls = await api.setOrgLinkSettings(orgGeo.orgId, { utmPassthrough: on });
      setOrgUtm(ls.utmPassthrough);
      setUtmSaved(true);
      setTimeout(() => setUtmSaved(false), 1500);
    } catch {
      /* keep the previous value shown */
    }
  }

  async function saveOrgPreview(refreshDays: number | null) {
    if (!orgGeo) return;
    setPreviewError(null);
    try {
      setOrgPreview(await api.setOrgPreviewSettings(orgGeo.orgId, refreshDays));
      setPreviewSaved(true);
      setTimeout(() => setPreviewSaved(false), 1500);
    } catch (e) {
      setPreviewError(e instanceof Error ? e.message : t("Couldn't save."));
    }
  }

  if (!isLoggedIn) {
    return (
      <>
        <div className="page-head"><h1>{t("Settings")}</h1></div>
        <SignInPrompt note={t("Manage your profile, appearance, plan and organizations.")} />
      </>
    );
  }

  const name = me?.name || me?.email || "";
  const email = me?.email || "";

  return (
    <>
      <div className="page-head">
        <div>
          <h1>{t("Settings")}</h1>
          <div className="sub">{t("Your profile, appearance, plan and organizations.")}</div>
        </div>
      </div>

      <div className="settings-grid">
        <div className="card pad">
          <div className="chart-head"><h2>{t("Profile")}</h2></div>
          <div className="profile-row">
            <span className="avatar xl" style={{ background: avatarColor(email || name) }}>{initials(name || email)}</span>
            <div>
              <div className="profile-name">{name}</div>
              <div className="muted" dir="ltr">{email}</div>
            </div>
          </div>
        </div>

        <div className="card pad">
          <div className="chart-head"><h2>{t("Appearance")}</h2></div>
          <label className="field-row">
            <span>{t("Theme")}</span>
            <select value={theme} onChange={(e) => setTheme(e.target.value as ThemeChoice)}>
              {themes().map((x) => <option key={x.value} value={x.value}>{x.label}</option>)}
            </select>
          </label>
          <div className="muted" style={{ fontSize: 12.5, marginTop: 8 }}>{t("System follows your device’s light/dark setting.")}</div>
        </div>

        <div className="card pad">
          <div className="chart-head"><h2>{t("Plan")}</h2></div>
          <div className="muted" style={{ marginBottom: 12 }}>{rich(t("Current: {plan}"), { plan: <strong style={{ color: "var(--ink)" }}>{planName ?? t("Free")}</strong> })}</div>
          <button className="btn btn-ghost btn-sm" onClick={() => navigate("/plan")}>{t("Manage plan →")}</button>
        </div>

        <div className="card pad">
          <div className="chart-head"><h2>{t("Organizations")}</h2></div>
          <div className="muted" style={{ marginBottom: 12 }}>{t("{count} organizations", { count: orgs.length })}</div>
          <button className="btn btn-ghost btn-sm" onClick={() => navigate("/organizations")}>{t("Manage organizations →")}</button>
        </div>

        <div className="card pad">
          <div className="chart-head"><h2>{t("Notifications")}</h2></div>
          <div className="muted" style={{ marginBottom: 12 }}>{t("Slack, Teams, Telegram, Discord or your own webhook, when a form is submitted or a link changes.")}</div>
          <button className="btn btn-ghost btn-sm" onClick={() => navigate("/settings/notifications")}>{t("Manage notifications →")}</button>
        </div>

        <ConnectedAccounts />

        {orgGeo && (
          <div className="card pad">
            <div className="chart-head"><h2>{t("Audience region")}</h2></div>
            <div className="muted" style={{ marginBottom: 12 }}>
              {rich(t("A fallback country for the click analytics of {organization}, used only when a visitor’s country can’t be determined from their network (e.g. mobile carriers). Leave blank to keep those clicks “Unknown”."), {
                organization: <strong style={{ color: "var(--ink)" }}>{orgGeo.name}</strong>,
              })}
            </div>
            <label className="field-row">
              <span>{t("Country")}</span>
              <CountrySelect value={orgGeo.code} onChange={(code) => void saveOrgGeo(code)} emptyLabel={t("— No hint —")} />
            </label>
            <div className="muted" style={{ fontSize: 12.5, marginTop: 8, minHeight: 16 }}>
              {geoSaved ? t("Saved.") : t("Pick a country, or “No hint” to leave those clicks Unknown.")}
            </div>
          </div>
        )}

        {orgGeo && orgUtm !== null && (
          <div className="card pad">
            <div className="chart-head"><h2>{t("Link defaults")}</h2></div>
            <div className="muted" style={{ marginBottom: 12 }}>
              {rich(t("For links of {organization} set to “Organization default”: pass the utm_* tags of a click on to the destination, and turn a QR-code scan into utm_medium=qr and utm_source=<code ref>, so your own analytics see where visitors came from. Links can override this one by one."), {
                organization: <strong style={{ color: "var(--ink)" }}>{orgGeo.name}</strong>,
              })}
            </div>
            <label className="field-row">
              <span>{t("Forward UTM parameters")}</span>
              <select value={orgUtm ? "on" : "off"} onChange={(e) => void saveOrgUtm(e.target.value === "on")}>
                <option value="off">{t("Off")}</option>
                <option value="on">{t("On")}</option>
              </select>
            </label>
            <div className="muted" style={{ fontSize: 12.5, marginTop: 8, minHeight: 16 }}>
              {utmSaved ? t("Saved.") : t("Links that existed before this setting was introduced stay off until you change them.")}
            </div>
          </div>
        )}

        {orgGeo && orgPreview && (
          <div className="card pad">
            <div className="chart-head"><h2>{t("Link previews")}</h2></div>
            <div className="muted" style={{ marginBottom: 12 }}>
              {rich(t("How often the automatic previews (the cards messengers show) of {organization} are fetched again from the sites, for links clicked in the last 30 days. Your custom titles, descriptions and images are never touched."), {
                organization: <strong style={{ color: "var(--ink)" }}>{orgGeo.name}</strong>,
              })}
            </div>
            <label className="field-row">
              <span>{t("Refresh automatically")}</span>
              <PreviewRefreshSelect value={orgPreview} onChange={(v) => void saveOrgPreview(v)} />
            </label>
            <div className="muted" style={{ fontSize: 12.5, marginTop: 8, minHeight: 16 }}>
              {previewError ? (
                <span className="err">{previewError}</span>
              ) : previewSaved ? (
                t("Saved.")
              ) : orgPreview.planMinDays > 1 ? (
                t("Your plan allows at most every {count} days.", { count: orgPreview.planMinDays })
              ) : (
                t("Pages that don't change are checked less often.")
              )}
            </div>
          </div>
        )}
      </div>
    </>
  );
}


// The refresh-interval choices; those faster than the plan allows are disabled. A value set some other
// way (e.g. through the API) is shown as its own option.
function PreviewRefreshSelect({ value, onChange }: { value: PreviewSettings; onChange: (refreshDays: number | null) => void }) {
  const every = (days: number) => t("every {count} days", { count: days });
  const platform = value.platformDefaultDays > 0 ? every(Math.max(value.platformDefaultDays, value.planMinDays)) : t("off");
  const choices: [number, string][] = [
    [1, t("Daily")],
    [3, t("Every 3 days")],
    [7, t("Weekly")],
    [14, t("Every 2 weeks")],
    [30, t("Monthly")],
  ];
  if (value.refreshDays && !choices.some(([d]) => d === value.refreshDays)) {
    choices.push([value.refreshDays, every(value.refreshDays)]);
    choices.sort((a, b) => a[0] - b[0]);
  }
  return (
    <select value={value.refreshDays === null ? "" : String(value.refreshDays)} onChange={(e) => onChange(e.target.value === "" ? null : Number(e.target.value))}>
      <option value="">{t("Platform default ({interval})", { interval: platform })}</option>
      {choices.map(([d, label]) => (
        <option key={d} value={d} disabled={d < value.planMinDays}>{label}</option>
      ))}
      <option value="0">{t("Off")}</option>
    </select>
  );
}
