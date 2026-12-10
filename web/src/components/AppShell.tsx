import { NavLink, Outlet, useNavigate } from "react-router-dom";
import { session } from "../lib/session";
import { useSession } from "../lib/useSession";

export default function AppShell() {
  const { isLoggedIn, email } = useSession();
  const navigate = useNavigate();

  return (
    <>
      <header className="topbar">
        <span className="brand">
          lnk<span className="dot">.</span>by
        </span>
        <div className="right">
          {isLoggedIn ? (
            <>
              <span className="plan-badge">● Free plan</span>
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
            <span className="navlabel">Grow</span>
            <SideStub icon="🎯" label="Campaigns" />
            <SideStub icon="🌐" label="Custom domain" />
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

function SideStub({ icon, label }: { icon: string; label: string }) {
  return (
    <a aria-disabled="true" style={{ cursor: "default" }}>
      <span className="g">{icon}</span> {label} <span className="lk">🔒</span>
    </a>
  );
}
