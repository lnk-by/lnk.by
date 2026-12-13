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

  useEffect(() => {
    if (!isLoggedIn) return;
    api.me().then(setMe).catch(() => {});
    api.listOrganizations().then(setOrgs).catch(() => {});
    if (session.orgId) api.entitlements(session.orgId).then((e) => setPlanName(e.name)).catch(() => {});
  }, [isLoggedIn]);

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
      </div>
    </>
  );
}
