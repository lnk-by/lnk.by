import { useEffect, useState } from "react";
import { NavLink, Outlet, useNavigate } from "react-router-dom";
import { api } from "../api/client";
import { session } from "../lib/session";
import { useSession } from "../lib/useSession";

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
  const [isAdmin, setIsAdmin] = useState(false);

  useEffect(() => {
    if (!isLoggedIn) {
      setIsAdmin(false);
      return;
    }
    api
      .me()
      .then((m) => setIsAdmin(m.superadmin))
      .catch(() => setIsAdmin(false));
  }, [isLoggedIn]);

  return (
    <>
      <header className="topbar">
        <span className="brand">
          lnk<span className="dot">.</span>by
        </span>
        <div className="right">
          {isLoggedIn ? (
            <>
              <PlanBadge />
              <span className="muted" style={{ fontSize: 13 }} title={email ?? ""}>
                {email}
              </span>
              <button
                className="btn btn-ghost btn-sm"
                onClick={() => {
                  session.signOut();
                  navigate("/");
                }}
              >
                Sign out
              </button>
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

      <div className="shell">
        <aside className="side">
          <nav>
            <SideLink to="/" icon="🔗" label="Links" end />
            <SideLink to="/analytics" icon="📊" label="Analytics" />
            <SideLink to="/pages" icon="📄" label="Pages" />
            <SideLink to="/plan" icon="⭐" label="Plan" />
            <span className="navlabel">Grow</span>
            <SideLink to="/campaigns" icon="🎯" label="Campaigns" />
            <SideStub icon="🌐" label="Custom domain" />
            {isAdmin && (
              <>
                <span className="navlabel">Admin</span>
                <SideLink to="/admin/plans" icon="🛠️" label="Plan catalog" />
              </>
            )}
          </nav>
        </aside>
        <main className="main">
          <Outlet />
        </main>
      </div>
    </>
  );
}

function SideLink({ to, icon, label, end }: { to: string; icon: string; label: string; end?: boolean }) {
  return (
    <NavLink to={to} end={end} className={({ isActive }) => (isActive ? "on" : undefined)}>
      <span className="g">{icon}</span> {label}
    </NavLink>
  );
}

// A locked nav item: not available on the current plan. Clicking it (or its lock) takes
// the user to the plan screen, where the Upgrade buttons live — one consistent destination.
function SideStub({ icon, label }: { icon: string; label: string }) {
  const navigate = useNavigate();
  return (
    <a
      onClick={() => navigate("/plan")}
      title={`${label} is available on a higher plan — click to upgrade.`}
      style={{ cursor: "pointer" }}
    >
      <span className="g">{icon}</span> {label} <span className="lk">🔒</span>
    </a>
  );
}
