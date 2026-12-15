import { useEffect, useState } from "react";
import { NavLink, Outlet, useNavigate } from "react-router-dom";
import { api } from "../api/client";
import { session } from "../lib/session";
import { useSession } from "../lib/useSession";
import { useTheme } from "../lib/useTheme";
import { setTheme, THEMES, type ThemeChoice } from "../lib/theme";
import { UserMenu } from "./UserMenu";
import type { Me, Organization } from "../api/types";

function switchActiveOrg(id: string) {
  if (id === session.orgId) return;
  session.setActiveOrg(id);
  window.location.reload(); // re-scope every view to the newly selected org
}

// Active-organization switcher. Lists the caller's orgs; changing it re-scopes the app.
function OrgSwitcher() {
  const [orgs, setOrgs] = useState<Organization[]>([]);
  useEffect(() => {
    api.listOrganizations().then(setOrgs).catch(() => {});
  }, []);
  if (orgs.length === 0) return null;
  return (
    <select
      className="org-switch"
      aria-label="Active organization"
      title="Active organization"
      value={session.orgId ?? orgs[0]?.id ?? ""}
      onChange={(e) => switchActiveOrg(e.target.value)}
    >
      {orgs.map((o) => (
        <option key={o.id} value={o.id}>{o.name}</option>
      ))}
    </select>
  );
}

// Theme switcher: System (follows the OS) + four concrete themes. Available signed-in or out.
function ThemeSelect() {
  const theme = useTheme();
  const label = THEMES.find((t) => t.value === theme)?.label ?? "Theme";
  const tip =
    theme === "system"
      ? "Theme: System — follows your device’s light/dark setting"
      : `Theme: ${label}`;
  return (
    <label className="theme-switch" title={tip}>
      <span className="theme-ico" aria-hidden="true">🎨</span>
      <select
        className="theme-select"
        aria-label="Theme"
        value={theme}
        onChange={(e) => setTheme(e.target.value as ThemeChoice)}
      >
        {THEMES.map((t) => (
          <option key={t.value} value={t.value}>{t.label}</option>
        ))}
      </select>
    </label>
  );
}

// The plan badge links to the Plan screen and shows the org's current tier name
// (best-effort — falls back to "Free" before an org/entitlements are known).
function PlanBadge() {
  const [name, setName] = useState<string | null>(null);
  useEffect(() => {
    const orgId = session.orgId;
    if (!orgId) return;
    api
      .entitlements(orgId)
      .then((e) => setName(e.name))
      .catch(() => {});
  }, []);
  return (
    <NavLink to="/plan" className="plan-badge" title="Manage plan">
      ● {name ?? "Free"} plan
    </NavLink>
  );
}

export default function AppShell() {
  const { isLoggedIn, email } = useSession();
  const navigate = useNavigate();
  const [me, setMe] = useState<Me | null>(null);
  const [toast, setToast] = useState<string | null>(null);
  const [collapsed, setCollapsed] = useState(() => localStorage.getItem("lnkby.navCollapsed") === "1");
  const [wide, setWide] = useState(false);
  const isAdmin = me?.superadmin ?? false;

  function toggleCollapsed() {
    setCollapsed((c) => {
      const n = !c;
      localStorage.setItem("lnkby.navCollapsed", n ? "1" : "0");
      return n;
    });
  }

  // Wide mode hides the chrome (topbar + sidebar) and also asks for real full-window where allowed.
  function toggleWide() {
    const next = !wide;
    setWide(next);
    try {
      if (next) void document.documentElement.requestFullscreen?.();
      else if (document.fullscreenElement) void document.exitFullscreen?.();
    } catch {
      /* fullscreen may be blocked — the CSS wide mode still applies */
    }
  }

  // Keep state in sync when the user leaves full screen with Esc.
  useEffect(() => {
    const onFs = () => { if (!document.fullscreenElement) setWide(false); };
    document.addEventListener("fullscreenchange", onFs);
    return () => document.removeEventListener("fullscreenchange", onFs);
  }, []);

  function comingSoon(label: string) {
    setToast(`${label} is coming soon.`);
    window.setTimeout(() => setToast((t) => (t === `${label} is coming soon.` ? null : t)), 3000);
  }

  useEffect(() => {
    if (!isLoggedIn) {
      setMe(null);
      return;
    }
    api.me().then(setMe).catch(() => setMe(null));
  }, [isLoggedIn]);

  return (
    <div className={"app" + (wide ? " app-wide" : "")}>
      <header className="topbar">
        <span className="brand">
          lnk<span className="dot">.</span>by
        </span>
        <div className="right">
          <button className="iconbtn wide-toggle" onClick={toggleWide} title="Full screen" aria-label="Full screen">⛶</button>
          <ThemeSelect />
          {isLoggedIn ? (
            <>
              <OrgSwitcher />
              <PlanBadge />
              {me ? (
                <UserMenu me={me} onSignOut={() => { session.signOut(); navigate("/"); }} />
              ) : (
                <span className="muted" style={{ fontSize: 13 }} title={email ?? ""}>{email}</span>
              )}
            </>
          ) : (
            <>
              <span className="plan-badge">● Guest</span>
              <button className="btn btn-primary btn-sm" onClick={() => navigate("/login")}>
                Sign in
              </button>
            </>
          )}
        </div>
      </header>

      <div className={"shell" + (collapsed ? " nav-collapsed" : "")}>
        <aside className="side">
          <button className="side-toggle" onClick={toggleCollapsed} title={collapsed ? "Expand menu" : "Collapse menu"} aria-label="Toggle menu">
            {collapsed ? "»" : "«"}
          </button>
          <nav>
            <SideLink to="/" icon="🔗" label="Links" end />
            <SideLink to="/analytics" icon="📊" label="Analytics" />
            <SideLink to="/pages" icon="📄" label="Pages" />
            <SideLink to="/organizations" icon="🏢" label="Organization" />
            <SideLink to="/plan" icon="⭐" label="Plan" />
            <span className="navlabel">Grow</span>
            <SideLink to="/campaigns" icon="🎯" label="Campaigns" />
            <SideLink to="/protections" icon="🛡️" label="Brand protection" />
            <SideStub icon="🌐" label="Custom domain" onClick={() => comingSoon("Custom domains")} />
            <SideLink to="/settings" icon="⚙️" label="Settings" />
            {isAdmin && (
              <>
                <span className="navlabel">Admin</span>
                <SideLink to="/admin/plans" icon="🛠️" label="Plan catalog" />
                <SideLink to="/admin/safety" icon="🚦" label="Safety review" />
                <SideLink to="/admin/settings" icon="⚙️" label="System settings" />
              </>
            )}
          </nav>
        </aside>
        <main className="main">
          <Outlet />
        </main>
      </div>

      {wide && (
        <button className="wide-exit" onClick={toggleWide} title="Exit full screen (Esc)">⤢ Exit full screen</button>
      )}
      {toast && <div className="toast" role="status">{toast}</div>}
    </div>
  );
}

function SideLink({ to, icon, label, end }: { to: string; icon: string; label: string; end?: boolean }) {
  return (
    <NavLink to={to} end={end} title={label} className={({ isActive }) => (isActive ? "on" : undefined)}>
      <span className="g">{icon}</span> <span className="navtext">{label}</span>
    </NavLink>
  );
}

// A not-yet-built nav item. Clicking it surfaces a "coming soon" note (via onClick).
function SideStub({ icon, label, onClick }: { icon: string; label: string; onClick: () => void }) {
  return (
    <a onClick={onClick} title={`${label} — coming soon`} style={{ cursor: "pointer" }}>
      <span className="g">{icon}</span> <span className="navtext">{label} <span className="soon">soon</span></span>
    </a>
  );
}
