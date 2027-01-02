import { useEffect, useRef, useState } from "react";
import { NavLink, Outlet, useLocation, useNavigate } from "react-router-dom";
import { api, ApiError } from "../api/client";
import { claimSettled, clearReferral, pendingClaim } from "../lib/referral";
import { session } from "../lib/session";
import { useSession } from "../lib/useSession";
import { useTheme } from "../lib/useTheme";
import { setTheme, themes, type ThemeChoice } from "../lib/theme";
import { t } from "../lib/i18n";
import { UserMenu } from "./UserMenu";
import { InboxBell } from "./InboxBell";
import { LanguageSelect } from "./LanguageSelect";
import { PastDueBanner } from "./PastDueBanner";
import type { AssistantAllowance, Me, Organization } from "../api/types";
import { BONUS_ICON } from "../lib/bonus";
import { POLL_MS, badgeText } from "../lib/inbox";
import { REQUESTS_CHANGED } from "../lib/requests";
import { HelpPanel } from "./HelpPanel";
import { AssistantPanel } from "./AssistantPanel";
import { OPEN_ASSISTANT, OPEN_HELP } from "../lib/helpBus";
import { helpFor } from "../lib/help";
import { TIP_EVENT, type Tip } from "../lib/struggle";

// The account a pending referral claim was last tried for: once per session (per page load and account).
let claimTriedFor: string | null = null;

// After sign-up (or any sign-in), link the account to the invitation or referral link the visitor came
// through (/join stored it). Forgotten once settled; kept on a network error or while the program is off.
function claimPendingReferral(email: string) {
  if (claimTriedFor === email) return;
  const p = pendingClaim();
  if (!p) return;
  claimTriedFor = email;
  api.claimReferral(p).then(
    () => clearReferral(),
    (e) => {
      if (claimSettled(e instanceof ApiError ? e.status : undefined)) clearReferral();
    },
  );
}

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
      aria-label={t("Active organization")}
      title={t("Active organization")}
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
  const list = themes();
  const label = list.find((x) => x.value === theme)?.label ?? t("Theme");
  const tip =
    theme === "system"
      ? t("Theme: System — follows your device’s light/dark setting")
      : t("Theme: {name}", { name: label });
  return (
    <label className="theme-switch" title={tip}>
      <span className="theme-ico" aria-hidden="true">🎨</span>
      <select
        className="theme-select"
        aria-label={t("Theme")}
        value={theme}
        onChange={(e) => setTheme(e.target.value as ThemeChoice)}
      >
        {list.map((x) => (
          <option key={x.value} value={x.value}>{x.label}</option>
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
    <NavLink to="/plan" className="plan-badge" title={t("Manage plan")}>
      ● {t("{name} plan", { name: name ?? t("Free") })}
    </NavLink>
  );
}

// The words of a struggle tip (lib/struggle.ts).
function tipText(tip: Tip): string {
  switch (tip.kind) {
    case "form-error": return t("Having trouble with this form? The help panel has short how-tos for this screen.");
    case "limit": return t("You've reached a limit of your plan. The help panel explains your options.");
    case "analytics-empty": return t("Analytics fills up once you have links. Want a quick how-to?");
    case "router-empty-save": return t("A router needs at least one destination. Want to see how?");
  }
}

function TipToast({ tip, onOpen, onClose }: { tip: Tip; onOpen: () => void; onClose: () => void }) {
  return (
    <div className="tip-toast" role="status">
      <span>💡 {tipText(tip)}</span>
      <button className="btn btn-primary btn-sm" onClick={onOpen}>{t("Open help")}</button>
      <button className="iconbtn" onClick={onClose} aria-label={t("Dismiss")}>✕</button>
    </div>
  );
}

export default function AppShell() {
  const { isLoggedIn, email } = useSession();
  const navigate = useNavigate();
  const [me, setMe] = useState<Me | null>(null);
  const [referrals, setReferrals] = useState(false); // the Referral bonus is on (menu entry)
  const [toast, setToast] = useState<string | null>(null);
  const [collapsed, setCollapsed] = useState(() => localStorage.getItem("lnkby.navCollapsed") === "1");
  // Full-window mode: let the app fill the browser window's width instead of the centered max-width.
  const [wide, setWide] = useState(() => localStorage.getItem("lnkby.fullWidth") === "1");
  const isAdmin = me?.superadmin ?? false;
  const location = useLocation();
  const [helpOpen, setHelpOpen] = useState(false);
  const [askOpen, setAskOpen] = useState(false);
  const [allowance, setAllowance] = useState<AssistantAllowance | null>(null);
  const [tip, setTip] = useState<Tip | null>(null);
  const hasHelp = helpFor(location.pathname) !== null;

  useEffect(() => {
    const help = () => { setAskOpen(false); setHelpOpen(true); };
    const ask = () => { setHelpOpen(false); setAskOpen(true); };
    const onTip = (e: Event) => setTip((e as CustomEvent<Tip>).detail);
    window.addEventListener(OPEN_HELP, help);
    window.addEventListener(OPEN_ASSISTANT, ask);
    window.addEventListener(TIP_EVENT, onTip);
    return () => {
      window.removeEventListener(OPEN_HELP, help);
      window.removeEventListener(OPEN_ASSISTANT, ask);
      window.removeEventListener(TIP_EVENT, onTip);
    };
  }, []);

  function toggleCollapsed() {
    setCollapsed((c) => {
      const n = !c;
      localStorage.setItem("lnkby.navCollapsed", n ? "1" : "0");
      return n;
    });
  }

  function toggleWide() {
    setWide((w) => {
      const n = !w;
      localStorage.setItem("lnkby.fullWidth", n ? "1" : "0");
      return n;
    });
  }

  // `message` is a whole translated sentence, e.g. t("Custom domains are coming soon.").
  function comingSoon(message: string) {
    setToast(message);
    window.setTimeout(() => setToast((cur) => (cur === message ? null : cur)), 3000);
  }

  // Publish the topbar's real height as --topbar-h so the sticky sidebar sits right under it and fills
  // the rest of the viewport, even when the bar wraps to two lines (long email, narrow window, etc.).
  const appRef = useRef<HTMLDivElement>(null);
  const topbarRef = useRef<HTMLElement>(null);
  useEffect(() => {
    const app = appRef.current;
    const bar = topbarRef.current;
    if (!app || !bar || typeof ResizeObserver === "undefined") return;
    const apply = () => app.style.setProperty("--topbar-h", `${bar.offsetHeight}px`);
    apply();
    const ro = new ResizeObserver(apply);
    ro.observe(bar);
    return () => ro.disconnect();
  }, []);

  useEffect(() => {
    if (!isLoggedIn) {
      setMe(null);
      return;
    }
    api.me().then(setMe).catch(() => setMe(null));
    api.referralTerms().then((r) => setReferrals(r.enabled), () => setReferrals(false));
    if (session.orgId) api.assistantUsage().then(setAllowance, () => setAllowance(null));
  }, [isLoggedIn]);

  useEffect(() => {
    if (isLoggedIn && email) claimPendingReferral(email);
  }, [isLoggedIn, email]);

  return (
    <div ref={appRef} className={"app" + (wide ? " app-wide" : "")}>
      <header ref={topbarRef} className="topbar">
        <span className="brand">
          lnk<span className="dot">.</span>by
        </span>
        <div className="right">
          <button className={"iconbtn wide-toggle" + (wide ? " on" : "")} onClick={toggleWide} title={wide ? t("Fit to centered width") : t("Fill the window width")} aria-label={t("Toggle full window width")}>
            <svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" style={{ display: "block" }}>
              {wide ? (
                <path d="M9 3v4a2 2 0 0 1-2 2H3M21 9h-4a2 2 0 0 1-2-2V3M3 15h4a2 2 0 0 1 2 2v4M15 21v-4a2 2 0 0 1 2-2h4" />
              ) : (
                <path d="M8 3H5a2 2 0 0 0-2 2v3M16 3h3a2 2 0 0 1 2 2v3M8 21H5a2 2 0 0 1-2-2v-3M16 21h3a2 2 0 0 0 2-2v-3" />
              )}
            </svg>
          </button>
          <LanguageSelect />
          <ThemeSelect />
          {hasHelp && (
            <button className="iconbtn help-btn" data-tour="help-button" onClick={() => { setAskOpen(false); setHelpOpen(true); }} title={t("Help for this screen")} aria-label={t("Help")}>?</button>
          )}
          {isLoggedIn && allowance?.available && (
            <button className="btn btn-ghost btn-sm" onClick={() => { setHelpOpen(false); setAskOpen(true); }} title={t("Ask the AI assistant")}>✨ {t("Ask lnk.by")}</button>
          )}
          {isLoggedIn ? (
            <>
              <OrgSwitcher />
              <PlanBadge />
              <InboxBell />
              {me ? (
                <UserMenu me={me} referrals={referrals} onSignOut={() => { session.signOut(); navigate("/"); }} />
              ) : (
                // /me not loaded (still loading, or the API is unreachable): never strand the user
                // without a way out, so keep Sign out next to the email.
                <>
                  <span className="muted" style={{ fontSize: 13 }} title={email ?? ""} dir="ltr">{email}</span>
                  <button className="btn btn-ghost btn-sm" onClick={() => { session.signOut(); navigate("/"); }}>{t("Sign out")}</button>
                </>
              )}
            </>
          ) : (
            <>
              <span className="plan-badge">● {t("Guest")}</span>
              {/* One entry point: the sign-in page offers "Create one now" for new users. */}
              <button className="btn btn-primary btn-sm" onClick={() => navigate("/login")}>{t("Sign in")}</button>
            </>
          )}
        </div>
      </header>

      <div className={"shell" + (collapsed ? " nav-collapsed" : "")}>
        <aside className="side">
          <button className="side-toggle" onClick={toggleCollapsed} title={collapsed ? t("Expand menu") : t("Collapse menu")} aria-label={t("Toggle menu")}>
            <span dir="ltr" className="flip-rtl" style={{ display: "inline-block" }}>{collapsed ? "»" : "«"}</span>
          </button>
          <nav>
            <SideLink to="/" icon="🔗" label={t("Links")} end />
            <SideLink to="/analytics" icon="📊" label={t("Analytics")} />
            <SideLink to="/pages" icon="📄" label={t("Pages")} />
            <SideLink to="/organizations" icon="🏢" label={t("Organization")} />
            <SideLink to="/plan" icon="⭐" label={t("Plan")} />
            <SideLink to="/api-tokens" icon="🔑" label={t("API tokens")} />
            <SideLink to="/settings/notifications" icon="🔔" label={t("Notifications")} />
            {isLoggedIn && <RequestsLink />}
            {isLoggedIn && <SideLink to="/audit" icon="📜" label={t("Audit log")} />}
            <span className="navlabel">{t("Grow")}</span>
            <SideLink to="/campaigns" icon="🎯" label={t("Campaigns")} />
            <SideLink to="/protections" icon="🛡️" label={t("Brand protection")} />
            <SideLink to="/monitoring" icon="🩺" label={t("Link monitoring")} />
            <SideStub icon="🏷️" label={t("Custom domain")} onClick={() => comingSoon(t("Custom domains are coming soon."))} />
            <SideStub icon="🖥️" label={t("Private server")} onClick={() => comingSoon(t("Private servers are coming soon: your own lnk.by, separate from everyone else's."))} />
            <SideLink to="/settings" icon="⚙️" label={t("Settings")} end />
            {isAdmin && (
              <>
                <span className="navlabel">{t("Administration")}</span>
                <SideLink to="/admin/plans" icon="🛠️" label={t("Plan catalog")} />
                <SideLink to="/admin/payments" icon="💳" label={t("Payments")} />
                <SideLink to="/admin/referrals" icon={BONUS_ICON} label={t("Referral bonus")} />
                <SideLink to="/admin/users" icon="⚖️" label={t("Moderation")} />
                <SideLink to="/admin/safety" icon="🚦" label={t("Safety review")} />
                <SideLink to="/admin/settings" icon="⚙️" label={t("System settings")} />
                <SideLink to="/admin/audit" icon="🗂️" label={t("Platform audit log")} />
              </>
            )}
          </nav>
        </aside>
        <main className="main">
          {isLoggedIn && <PastDueBanner />}
          <Outlet />
        </main>
      </div>

      {toast && <div className="toast" role="status">{toast}</div>}
      {tip && !helpOpen && <TipToast tip={tip} onOpen={() => { setTip(null); setHelpOpen(true); }} onClose={() => setTip(null)} />}
      {helpOpen && <HelpPanel allowance={isLoggedIn ? allowance : null} onClose={() => setHelpOpen(false)} onAsk={() => { setHelpOpen(false); setAskOpen(true); }} />}
      {askOpen && isLoggedIn && allowance?.available && (
        <AssistantPanel allowance={allowance} onClose={() => setAskOpen(false)} onUsage={setAllowance} />
      )}
    </div>
  );
}

function SideLink({ to, icon, label, end, badge, badgeLabel }: { to: string; icon: string; label: string; end?: boolean; badge?: string; badgeLabel?: string }) {
  return (
    <NavLink to={to} end={end} title={badgeLabel ?? label} className={({ isActive }) => (isActive ? "on" : undefined)}>
      <span className="g">{icon}</span> <span className="navtext">{label}</span>
      {badge && <span className="side-badge" aria-label={badgeLabel}>{badge}</span>}
    </NavLink>
  );
}

// Requests (docs/REQUESTS.md), with the number of pending requests waiting for the caller's decision.
function RequestsLink() {
  const [n, setN] = useState(0);
  useEffect(() => {
    const refresh = () => {
      if (document.visibilityState === "visible") api.requestSummary().then((s) => setN(s.toDecide), () => {});
    };
    refresh();
    const timer = window.setInterval(refresh, POLL_MS);
    window.addEventListener(REQUESTS_CHANGED, refresh);
    document.addEventListener("visibilitychange", refresh);
    return () => {
      window.clearInterval(timer);
      window.removeEventListener(REQUESTS_CHANGED, refresh);
      document.removeEventListener("visibilitychange", refresh);
    };
  }, []);
  const label = t("Requests");
  return (
    <SideLink to="/requests" icon="📨" label={label} badge={badgeText(n)}
      badgeLabel={n ? t("Requests: {n} waiting for your decision", { n }) : undefined} />
  );
}

// A not-yet-built nav item. Clicking it surfaces a "coming soon" note (via onClick).
function SideStub({ icon, label, onClick }: { icon: string; label: string; onClick: () => void }) {
  return (
    <a onClick={onClick} title={t("{feature} — coming soon", { feature: label })} style={{ cursor: "pointer" }}>
      <span className="g">{icon}</span> <span className="navtext">{label} <span className="soon">{t("soon")}</span></span>
    </a>
  );
}
