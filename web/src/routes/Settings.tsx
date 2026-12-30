import { useEffect, useState } from "react";
import { useNavigate } from "react-router-dom";
import { api } from "../api/client";
import { SignInPrompt } from "../components/SignInPrompt";
import { CountrySelect } from "../components/CountrySelect";
import { ConnectedAccounts } from "../components/ConnectedAccounts";
import { useConfirm } from "../components/Confirm";
import { session } from "../lib/session";
import { useSession } from "../lib/useSession";
import { useTheme } from "../lib/useTheme";
import { setTheme, themes, type ThemeChoice } from "../lib/theme";
import { fmtDate, t } from "../lib/i18n";
import { avatarColor, initials } from "../lib/avatar";
import type { Entitlements, Me, Organization, PreviewSettings, StorageUsage, VisitorSettings } from "../api/types";
import { formatBytes, formatQuotaMb } from "../lib/storage";
import { VISITOR_PERIODS, VISITOR_PERIOD_DAYS, visitorPeriodLabel, type VisitorPeriod } from "../lib/visitors";
import { rich } from "../lib/rich";
import { BonusNote } from "../components/BonusNote";
import { setTipsEnabled, tipsEnabled } from "../lib/struggle";

// User-level settings: profile, appearance (theme), plan and organizations. Admin/platform
// configuration lives separately under System settings.
export default function Settings() {
  const { isLoggedIn } = useSession();
  const navigate = useNavigate();
  const confirm = useConfirm();
  const theme = useTheme();
  const [me, setMe] = useState<Me | null>(null);
  const [orgs, setOrgs] = useState<Organization[]>([]);
  const [planName, setPlanName] = useState<string | null>(null);
  const [ent, setEnt] = useState<Entitlements | null>(null);
  const [storage, setStorage] = useState<StorageUsage | null>(null);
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
  // The active org's visitor counting period, same edit-rights gate.
  const [orgVisitors, setOrgVisitors] = useState<VisitorSettings | null>(null);
  const [visitorsSaved, setVisitorsSaved] = useState(false);
  const [visitorsError, setVisitorsError] = useState<string | null>(null);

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
      api.entitlements(oid).then((e) => {
        if (!active) return;
        setPlanName(e.name);
        setEnt(e);
      }).catch(() => {});
      api.storageUsage(oid).then((s) => active && setStorage(s)).catch(() => {});
      // Gate the geo-hint card on edit rights: a superadmin, or an 'admin' member of the active org.
      Promise.all([
        api.listMembers(oid),
        api.getOrgExpectedCountry(oid),
        api.getOrgLinkSettings(oid).catch(() => null),
        api.getOrgPreviewSettings(oid).catch(() => null),
        api.getOrgVisitorSettings(oid).catch(() => null),
      ])
        .then(([members, geo, links, previews, visitors]) => {
          if (!active) return;
          const mine = members.find((m) => m.customerId === meData?.userId);
          if (meData?.superadmin || mine?.role === "admin") {
            const org = orgList.find((o) => o.id === oid);
            setOrgGeo({ orgId: oid, name: org?.name ?? t("this organization"), code: geo.expectedCountry });
            if (links) setOrgUtm(links.utmPassthrough);
            if (previews) setOrgPreview(previews);
            if (visitors) setOrgVisitors(visitors);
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

  async function saveOrgVisitors(period: VisitorPeriod | null) {
    if (!orgGeo || !orgVisitors) return;
    const next = period ?? orgVisitors.platformDefault;
    const changes = Math.min(VISITOR_PERIOD_DAYS[next], VISITOR_PERIOD_DAYS[orgVisitors.planMax]) !== VISITOR_PERIOD_DAYS[orgVisitors.effective];
    if (changes && !(await confirm({
      title: t("Change the visitor counting period?"),
      body: t("A new key starts now, so visitors from before and after the change are counted separately."),
      confirmLabel: t("Change"),
    }))) return;
    setVisitorsError(null);
    try {
      setOrgVisitors(await api.setOrgVisitorSettings(orgGeo.orgId, period));
      setVisitorsSaved(true);
      setTimeout(() => setVisitorsSaved(false), 1500);
    } catch (e) {
      setVisitorsError(e instanceof Error ? e.message : t("Couldn't save."));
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
          <HelpTipsToggle />
        </div>

        <div className="card pad">
          <div className="chart-head"><h2>{t("Plan")}</h2></div>
          <div className="muted" style={{ marginBottom: 12 }}>{rich(t("Current: {plan}"), { plan: <strong style={{ color: "var(--ink)" }}>{planName ?? t("Free")}</strong> })}</div>
          <BonusNote ent={ent} />
          {storage && (
            <div className="muted" style={{ marginBottom: 12, fontSize: 13 }}>
              {storage.storageMb < 0
                ? t("Storage: {used} used", { used: formatBytes(storage.usedBytes) })
                : t("Storage: {used} of {total}", { used: formatBytes(storage.usedBytes), total: formatQuotaMb(storage.storageMb) })}
              {" · "}
              {t("up to {size} per file", { size: formatQuotaMb(storage.maxUploadMb) })}
            </div>
          )}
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

        <div className="card pad">
          <div className="chart-head"><h2>{t("Conversion tracking")}</h2></div>
          <div className="muted" style={{ marginBottom: 12 }}>{t("Sign-ups and sales your site reports, credited to the link click that brought the visitor.")}</div>
          <button className="btn btn-ghost btn-sm" onClick={() => navigate("/settings/conversions")}>{t("Manage conversion tracking →")}</button>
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

        {orgGeo && orgVisitors && (
          <div className="card pad">
            <div className="chart-head"><h2>{t("Visitor counting period")}</h2></div>
            <div className="muted" style={{ marginBottom: 12 }}>
              <p style={{ margin: "0 0 8px" }}>
                {rich(t("To count unique visitors of {organization} without storing IP addresses, each click gets an anonymous visitor code made from the IP address and browser with a secret key. The key is replaced every period and the old one is destroyed, after which nobody can link a code back to a visitor, including us."), {
                  organization: <strong style={{ color: "var(--ink)" }}>{orgGeo.name}</strong>,
                })}
              </p>
              <p style={{ margin: 0 }}>
                {t("A longer period counts unique and returning visitors over longer ranges (for example, a whole month). A shorter period links less together: visitors can only be told apart within it. With a day, nobody is counted as returning.")}
              </p>
            </div>
            <label className="field-row">
              <span>{t("Count visitors per")}</span>
              <select value={orgVisitors.period ?? ""} onChange={(e) => void saveOrgVisitors(e.target.value === "" ? null : (e.target.value as VisitorPeriod))}>
                <option value="">{t("Platform default ({period})", { period: visitorPeriodLabel(orgVisitors.platformDefault).toLowerCase() })}</option>
                {VISITOR_PERIODS.map((p) => (
                  <option key={p} value={p} disabled={VISITOR_PERIOD_DAYS[p] > VISITOR_PERIOD_DAYS[orgVisitors.planMax]}>{visitorPeriodLabel(p)}</option>
                ))}
              </select>
            </label>
            <div className="muted" style={{ fontSize: 12.5, marginTop: 8, minHeight: 16 }}>
              {visitorsError ? (
                <span className="err">{visitorsError}</span>
              ) : visitorsSaved ? (
                t("Saved.")
              ) : (
                <>
                  {orgVisitors.effective !== (orgVisitors.period ?? orgVisitors.platformDefault)
                    ? t("Your plan allows at most {period}, so that applies.", { period: visitorPeriodLabel(orgVisitors.planMax).toLowerCase() })
                    : t("Changing the period starts a new key now, so visitors from before and after the change are counted separately.")}
                  {orgVisitors.currentTo && <> {t("The current key is destroyed on {date}.", { date: fmtDate(orgVisitors.currentTo, { dateStyle: "medium" }) })}</>}
                </>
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

// The global switch for struggle tips (lib/struggle.ts); stored in this browser.
function HelpTipsToggle() {
  const [on, setOn] = useState(tipsEnabled);
  return (
    <label className="field-row" style={{ marginTop: 12 }}>
      <span>{t("Show help tips")}</span>
      <input type="checkbox" checked={on} onChange={(e) => { setTipsEnabled(e.target.checked); setOn(e.target.checked); }} />
    </label>
  );
}
