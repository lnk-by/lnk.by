import { useEffect, useState } from "react";
import { useNavigate } from "react-router-dom";
import { api } from "../api/client";
import { SignInPrompt } from "../components/SignInPrompt";
import { session } from "../lib/session";
import { useSession } from "../lib/useSession";
import { useTheme } from "../lib/useTheme";
import { setTheme, THEMES, type ThemeChoice } from "../lib/theme";
import { avatarColor, initials } from "../lib/avatar";
import type { Me, Organization } from "../api/types";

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
      Promise.all([api.listMembers(oid), api.getOrgExpectedCountry(oid)])
        .then(([members, geo]) => {
          if (!active) return;
          const mine = members.find((m) => m.customerId === meData?.userId);
          if (meData?.superadmin || mine?.role === "admin") {
            const org = orgList.find((o) => o.id === oid);
            setOrgGeo({ orgId: oid, name: org?.name ?? "this organization", code: geo.expectedCountry });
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

  if (!isLoggedIn) {
    return (
      <>
        <div className="page-head"><h1>Settings</h1></div>
        <SignInPrompt note="Manage your profile, appearance, plan and organizations." />
      </>
    );
  }

  const name = me?.name || me?.email || "";
  const email = me?.email || "";

  return (
    <>
      <div className="page-head">
        <div>
          <h1>Settings</h1>
          <div className="sub">Your profile, appearance, plan and organizations.</div>
        </div>
      </div>

      <div className="settings-grid">
        <div className="card pad">
          <div className="chart-head"><h2>Profile</h2></div>
          <div className="profile-row">
            <span className="avatar xl" style={{ background: avatarColor(email || name) }}>{initials(name || email)}</span>
            <div>
              <div className="profile-name">{name}</div>
              <div className="muted">{email}</div>
            </div>
          </div>
        </div>

        <div className="card pad">
          <div className="chart-head"><h2>Appearance</h2></div>
          <label className="field-row">
            <span>Theme</span>
            <select value={theme} onChange={(e) => setTheme(e.target.value as ThemeChoice)}>
              {THEMES.map((t) => <option key={t.value} value={t.value}>{t.label}</option>)}
            </select>
          </label>
          <div className="muted" style={{ fontSize: 12.5, marginTop: 8 }}>System follows your device’s light/dark setting.</div>
        </div>

        <div className="card pad">
          <div className="chart-head"><h2>Plan</h2></div>
          <div className="muted" style={{ marginBottom: 12 }}>Current: <strong style={{ color: "var(--ink)" }}>{planName ?? "Free"}</strong></div>
          <button className="btn btn-ghost btn-sm" onClick={() => navigate("/plan")}>Manage plan →</button>
        </div>

        <div className="card pad">
          <div className="chart-head"><h2>Organizations</h2></div>
          <div className="muted" style={{ marginBottom: 12 }}>{orgs.length} organization{orgs.length === 1 ? "" : "s"}</div>
          <button className="btn btn-ghost btn-sm" onClick={() => navigate("/organizations")}>Manage organizations →</button>
        </div>

        {orgGeo && (
          <div className="card pad">
            <div className="chart-head"><h2>Audience region</h2></div>
            <div className="muted" style={{ marginBottom: 12 }}>
              A fallback country for <strong style={{ color: "var(--ink)" }}>{orgGeo.name}</strong>’s click analytics, used only when a visitor’s country can’t be determined from their network (e.g. mobile carriers). Leave blank to keep those clicks “Unknown”.
            </div>
            <label className="field-row">
              <span>Country code</span>
              <input
                className="fld-input"
                defaultValue={orgGeo.code}
                maxLength={2}
                placeholder="— e.g. IL"
                style={{ width: 90, textTransform: "uppercase" }}
                onBlur={(e) => {
                  const code = e.target.value.trim().toUpperCase();
                  e.target.value = code;
                  void saveOrgGeo(code);
                }}
              />
            </label>
            <div className="muted" style={{ fontSize: 12.5, marginTop: 8, minHeight: 16 }}>
              {geoSaved ? "Saved." : "ISO-3166 alpha-2 (two letters)."}
            </div>
          </div>
        )}
      </div>
    </>
  );
}
