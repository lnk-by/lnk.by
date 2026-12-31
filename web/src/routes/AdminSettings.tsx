import { useCallback, useEffect, useState, type FormEvent } from "react";
import { useNavigate } from "react-router-dom";
import { api } from "../api/client";
import { useConfirm } from "../components/Confirm";
import { ShareButtons } from "../components/ShareButtons";
import { BundleEditor } from "../components/BundleEditor";
import { ProviderRulesEditor } from "../components/ProviderRulesEditor";
import { getAuthConfig } from "../lib/config";
import { fmtDate, fmtDateTime, t } from "../lib/i18n";
import { visitorPeriodLabel, type VisitorPeriod } from "../lib/visitors";
import type { AssistantPlatformUsage, Customer, Entitlements, Organization, PendingSuperadminInvite, Setting, Superadmin } from "../api/types";

function msg(e: unknown, fallback: string): string {
  return e instanceof Error ? e.message : fallback;
}

function normBool(v: string): string {
  return ["on", "true", "1", "yes"].includes(v.trim().toLowerCase()) ? "on" : "off";
}

// Superadmin-invite delivery (no server email needed) — web composers + mailto + copy.
type Link = { email: string; url: string };
const inviteSubject = () => t("You're invited as an admin on lnk.by");
function inviteBody(l: Link): string {
  return t("You've been invited to become an administrator on lnk.by.\n\nSign in (or create an account with {email}), then open this link to accept:\n{url}", { email: l.email, url: l.url });
}

// The label of a choice setting's value (visitor counting periods are the only choices so far).
function choiceLabel(v: string): string {
  return visitorPeriodLabel(v as VisitorPeriod);
}

// One editable configuration row.
function SettingRow({ s, onSaved, onError }: { s: Setting; onSaved: (key: string, value: string) => void; onError: (e: unknown) => void }) {
  const initial = s.kind === "bool" ? normBool(s.value) : s.value;
  const [value, setValue] = useState(initial);
  const [busy, setBusy] = useState(false);
  const dirty = value !== initial;

  async function save() {
    setBusy(true);
    try {
      await api.setSetting(s.key, value);
      onSaved(s.key, value);
    } catch (e) {
      onError(e);
    } finally {
      setBusy(false);
    }
  }

  return (
    <tr>
      <td>
        <strong>{s.label}</strong>
        {s.help && <div className="muted" style={{ fontSize: 12, marginTop: 2 }}>{s.help}</div>}
      </td>
      <td>
        {s.kind === "bool" ? (
          <select className="filter-select" value={value} onChange={(e) => setValue(e.target.value)}>
            <option value="on">{t("On")}</option>
            <option value="off">{t("Off")}</option>
          </select>
        ) : s.kind === "choice" ? (
          <select className="filter-select" value={value} onChange={(e) => setValue(e.target.value)}>
            {(s.options ?? []).map((o) => <option key={o} value={o}>{choiceLabel(o)}</option>)}
          </select>
        ) : (
          <input className="fld-input" style={{ maxWidth: 240 }} value={value} placeholder={s.default} onChange={(e) => setValue(e.target.value)} />
        )}
      </td>
      <td><span className="pill" title={t("Where the current value comes from")}>{s.source}</span></td>
      <td style={{ textAlign: "end" }}>
        <button className="iconbtn key" disabled={!dirty || busy} onClick={() => void save()}>{busy ? "…" : t("Save")}</button>
      </td>
    </tr>
  );
}

// Platform-level configuration + superadmin management. Superadmin only.
export default function AdminSettings() {
  const navigate = useNavigate();
  const confirm = useConfirm();
  const [allowed, setAllowed] = useState<boolean | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);

  const [settings, setSettings] = useState<Setting[]>([]);
  const [admins, setAdmins] = useState<Superadmin[]>([]);
  const [invites, setInvites] = useState<PendingSuperadminInvite[]>([]);
  const [meId, setMeId] = useState<string | null>(null);

  const [addEmail, setAddEmail] = useState("");
  const [inviteLink, setInviteLink] = useState<Link | null>(null);
  const [mailEnabled, setMailEnabled] = useState(false);

  // Comp-a-user: pick an org-less account by email and edit their personal override.
  const [customers, setCustomers] = useState<Customer[]>([]);
  const [compEmail, setCompEmail] = useState("");
  const [compOpen, setCompOpen] = useState(false);
  const compUser = customers.find((c) => c.email.toLowerCase() === compEmail.trim().toLowerCase()) ?? null;

  // Override any organization's limits (superadmin can comp any org, not just the active one).
  const [orgs, setOrgs] = useState<Organization[]>([]);
  const [orgPick, setOrgPick] = useState("");
  const [orgLimitsOpen, setOrgLimitsOpen] = useState(false);
  const [orgEff, setOrgEff] = useState<Entitlements | null>(null);
  const pickedOrg = orgs.find((o) => o.id === orgPick) ?? null;
  const openOrgLimits = async () => {
    setOrgLimitsOpen(true);
    setOrgEff(null);
    if (orgPick) setOrgEff(await api.entitlements(orgPick).catch(() => null));
  };

  const loadAdmins = useCallback(async () => {
    const [a, i] = await Promise.all([api.listSuperadmins(), api.listSuperadminInvites()]);
    setAdmins(a);
    setInvites(i);
  }, []);

  useEffect(() => { getAuthConfig().then((c) => setMailEnabled(c.mailEnabled)).catch(() => {}); }, []);

  useEffect(() => {
    (async () => {
      let ok = false;
      try {
        const me = await api.me();
        ok = me.superadmin;
        setAllowed(ok);
        setMeId(me.userId);
      } catch (e) {
        setError(msg(e, t("Failed to load.")));
        setAllowed(false);
        return;
      }
      if (!ok) return;
      // A data-load failure (e.g. an unapplied migration) must NOT masquerade as "not a
      // superadmin" — keep access and surface the real error.
      try {
        const [s] = await Promise.all([api.listSettings(), loadAdmins()]);
        setSettings(s);
      } catch (e) {
        setError(msg(e, t("Failed to load settings — is the platform_setting migration applied?")));
      }
      setCustomers(await api.listCustomers().catch(() => []));
      setOrgs(await api.listOrganizations().catch(() => []));
    })();
  }, [loadAdmins]);

  async function act(fn: () => Promise<unknown>, reload?: () => Promise<void>) {
    setError(null);
    try {
      await fn();
      if (reload) await reload();
    } catch (e) {
      setError(msg(e, t("Action failed.")));
    }
  }

  if (allowed === null) {
    return <div className="card"><div className="empty"><span className="spinner" /> {t("Loading…")}</div></div>;
  }
  if (!allowed) {
    return (
      <>
        <div className="page-head"><h1>{t("System settings")}</h1></div>
        <div className="card"><div className="empty">{t("This page is for platform superadmins only.")}</div></div>
      </>
    );
  }

  async function add(e: FormEvent) {
    e.preventDefault();
    const email = addEmail.trim();
    if (!email) return;
    await act(async () => {
      const res = await api.addSuperadmin(email);
      setAddEmail("");
      if (res.status === "invited" && res.token) {
        setNotice(null);
        setInviteLink({ email, url: `${window.location.origin}/superadmin-invite/${res.token}` });
      } else {
        setInviteLink(null);
        setNotice(
          res.status === "already"
            ? t("{email} is already a superadmin.", { email })
            : t("{email} already has an account — granted superadmin.", { email }),
        );
      }
    }, loadAdmins);
  }

  return (
    <>
      <div className="page-head">
        <div>
          <h1>{t("System settings")}</h1>
          <div className="sub">{t("Platform configuration and superadmin management.")}</div>
        </div>
      </div>

      {error && <div className="err">{error}</div>}
      {notice && <div className="banner" style={{ background: "var(--primary-wash)" }}><div>{notice}</div></div>}

      {/* --- Organization limits (any org) --- */}
      <div className="card" style={{ marginBottom: 16 }}>
        <div className="list-toolbar"><h2 style={{ margin: 0, fontSize: 15 }}>{t("Organization limits")}</h2></div>
        <div className="sub" style={{ padding: "0 4px 10px" }}>
          {t("Grant any organization capabilities above its plan — for any organization, not just the one you are currently viewing.")}
        </div>
        <div style={{ display: "flex", gap: 8, alignItems: "center", flexWrap: "wrap", padding: "0 4px" }}>
          <select className="fld-input" value={orgPick} onChange={(e) => setOrgPick(e.target.value)} style={{ minWidth: 260 }}>
            <option value="">{t("Select an organization…")}</option>
            {orgs.map((o) => (
              <option key={o.id} value={o.id}>{o.name}</option>
            ))}
          </select>
          <button className="btn btn-ghost btn-sm" disabled={!pickedOrg} onClick={() => void openOrgLimits()}>{t("Edit limits")}</button>
        </div>
      </div>

      {/* --- Individual user limits --- */}
      <div className="card" style={{ marginBottom: 16 }}>
        <div className="list-toolbar"><h2 style={{ margin: 0, fontSize: 15 }}>{t("Individual user limits")}</h2></div>
        <div className="sub" style={{ padding: "0 4px 10px" }}>
          {t("Grant an individual user capabilities above their personal plan (beta testers, friends, the CEO’s kid). Members are also adjustable from the organization’s Members screen.")}
        </div>
        <div style={{ display: "flex", gap: 8, alignItems: "center", flexWrap: "wrap", padding: "0 4px" }}>
          <input
            className="fld-input"
            list="comp-users"
            dir="ltr"
            placeholder={t("user email")}
            value={compEmail}
            onChange={(e) => setCompEmail(e.target.value)}
            style={{ minWidth: 240 }}
          />
          <datalist id="comp-users">
            {customers.map((c) => (
              <option key={c.id} value={c.email} />
            ))}
          </datalist>
          <button className="btn btn-ghost btn-sm" disabled={!compUser} onClick={() => setCompOpen(true)}>{t("Edit limits")}</button>
          {compEmail.trim() && !compUser && <span className="muted" style={{ fontSize: 12 }}>{t("No account with that email.")}</span>}
        </div>
      </div>

      {/* --- Superadmins --- */}
      <div className="card" style={{ marginBottom: 16 }}>
        <div className="list-toolbar"><h2 style={{ margin: 0, fontSize: 15 }}>{t("Superadmins")}</h2></div>
        <div className="table-wrap">
          <table className="links">
            <thead><tr><th>{t("Email")}</th><th>{t("Name")}</th><th /></tr></thead>
            <tbody>
              {admins.map((a) => (
                <tr key={a.customerId}>
                  <td><strong dir="ltr">{a.email}</strong>{a.customerId === meId && <span className="muted"> · {t("you")}</span>}</td>
                  <td><span className="muted">{a.name}</span></td>
                  <td style={{ textAlign: "end" }}>
                    <button
                      className="iconbtn danger"
                      disabled={a.customerId === meId}
                      title={a.customerId === meId ? t("You can't revoke your own superadmin role — ask another superadmin") : undefined}
                      onClick={async () => {
                        const ok = await confirm({
                          title: t("Revoke superadmin?"),
                          body: t("{email} will lose superadmin access.", { email: a.email }),
                          confirmLabel: t("Revoke"),
                          danger: true,
                        });
                        if (!ok) return;
                        void act(() => api.revokeSuperadmin(a.customerId), loadAdmins);
                      }}
                    >
                      {t("Revoke")}
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>

        <form className="pad" onSubmit={add} style={{ borderTop: "1px solid var(--line)" }}>
          <div className="muted" style={{ fontSize: 12.5, marginBottom: 6 }}>
            {t("Add a superadmin by email. If they already have an account they're granted immediately; otherwise they get an invitation to accept.")}
          </div>
          <div style={{ display: "flex", gap: 8, flexWrap: "wrap" }}>
            <input className="fld-input" type="email" dir="ltr" placeholder="user@company.com" value={addEmail} onChange={(e) => setAddEmail(e.target.value)} style={{ flex: "1 1 280px" }} />
            <button className="btn btn-primary btn-sm">{t("Add")}</button>
          </div>
        </form>

        {inviteLink && (
          <div className="invite-result" style={{ margin: "0 16px 16px" }}>
            <div style={{ marginBottom: 8 }}>
              {t("{email} doesn't have an account yet — send them this link to sign up and accept:", { email: inviteLink.email })}
            </div>
            <div className="mono invite-link" dir="ltr" title={inviteLink.url} style={{ marginBottom: 10 }}>{inviteLink.url}</div>
            <div className="invite-actions">
              <ShareButtons
                social={false}
                content={{ url: inviteLink.url, subject: inviteSubject(), body: inviteBody(inviteLink), email: inviteLink.email }}
                serverSend={mailEnabled ? () => api.sendSuperadminInvite(inviteLink.url.split("/").pop() ?? "").then(() => {}) : undefined}
              />
            </div>
          </div>
        )}

        {invites.length > 0 && (
          <div className="table-wrap">
            <table className="links">
              <thead><tr><th>{t("Pending invite")}</th><th>{t("Invited by")}</th><th>{t("Expires")}</th><th /></tr></thead>
              <tbody>
                {invites.map((i) => (
                  <tr key={i.token}>
                    <td><strong dir="ltr">{i.email}</strong></td>
                    <td><span className="muted">{i.invitedBy || "—"}</span></td>
                    <td><span className="muted" title={fmtDateTime(i.validUntil)}>{fmtDate(i.validUntil)}</span></td>
                    <td style={{ textAlign: "end" }}>
                      <button className="iconbtn danger" onClick={() => void act(() => api.cancelSuperadminInvite(i.token), loadAdmins)}>{t("Cancel")}</button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>

      {/* --- Configuration --- */}
      <div className="card" style={{ marginBottom: 16 }}>
        <div className="list-toolbar"><h2 style={{ margin: 0, fontSize: 15 }}>{t("Configuration")}</h2></div>
        <div className="table-wrap">
          <table className="links">
            <thead><tr><th>{t("Setting")}</th><th>{t("Value")}</th><th>{t("Source")}</th><th /></tr></thead>
            <tbody>
              {settings.map((s) => (
                <SettingRow
                  key={s.key}
                  s={s}
                  onSaved={(key, value) => {
                    setSettings((prev) => prev.map((x) => (x.key === key ? { ...x, value, source: "db" } : x)));
                    setNotice(t("Setting saved."));
                    setError(null);
                  }}
                  onError={(e) => setError(msg(e, t("Couldn't save the setting.")))}
                />
              ))}
            </tbody>
          </table>
        </div>
      </div>

      {/* --- Payment providers: geo rules --- */}
      <ProviderRulesEditor />

      {/* --- Integrations / shortcuts --- */}
      <div className="settings-grid">
        <div className="card pad">
          <div className="chart-head"><h2>{t("Threat screening key")}</h2></div>
          <div className="muted" style={{ fontSize: 13 }}>
            {t("The Google Web Risk API key is managed via an environment variable:")} <span className="mono" dir="ltr">GOOGLE_WEB_RISK_API_KEY</span>.{" "}
            {t("Editing secrets from the UI (encrypted at rest) is planned.")}
          </div>
        </div>
        <div className="card pad">
          <div className="chart-head"><h2>{t("Safety review")}</h2></div>
          <div className="muted" style={{ fontSize: 13, marginBottom: 12 }}>{t("Approve brand/short-code protections and review auto-blocked links.")}</div>
          <button className="btn btn-ghost btn-sm" onClick={() => navigate("/admin/safety")}>{t("Open Safety review →")}</button>
        </div>
        <AssistantUsageCard />
        <div className="card pad">
          <div className="chart-head"><h2>{t("Plan catalog")}</h2></div>
          <div className="muted" style={{ fontSize: 13, marginBottom: 12 }}>{t("Define the plan tiers and their entitlements.")}</div>
          <button className="btn btn-ghost btn-sm" onClick={() => navigate("/admin/plans")}>{t("Open Plan catalog →")}</button>
        </div>
      </div>

      {orgLimitsOpen && pickedOrg && (
        <BundleEditor
          title={t("Organization limits · {name}", { name: pickedOrg.name })}
          subtitle={t("Override this organization's capabilities, above its plan. Unchecked = inherit from the plan.")}
          effective={orgEff}
          load={() => api.orgOverride(pickedOrg.id)}
          save={(b) => api.setOrgOverride(pickedOrg.id, b)}
          onClose={() => setOrgLimitsOpen(false)}
        />
      )}

      {compOpen && compUser && (
        <BundleEditor
          title={t("Individual user limits · {email}", { email: compUser.email })}
          subtitle={t("Override this user's personal capabilities, above their plan. Unchecked = inherit from their plan.")}
          load={() => api.customerOverride(compUser.id)}
          save={(b) => api.setCustomerOverride(compUser.id, b)}
          onClose={() => setCompOpen(false)}
        />
      )}
    </>
  );
}

// "Ask lnk.by" this month: configured or not, the model, questions and the busiest organizations.
function AssistantUsageCard() {
  const [u, setU] = useState<AssistantPlatformUsage | null>(null);
  useEffect(() => {
    api.adminAssistantUsage().then(setU, () => setU(null));
  }, []);
  return (
    <div className="card pad">
      <div className="chart-head"><h2>{t("AI assistant")}</h2></div>
      {!u ? (
        <div className="muted" style={{ fontSize: 13 }}>{t("Loading…")}</div>
      ) : (
        <div style={{ fontSize: 13 }}>
          {u.configured ? (
            <div className="muted" style={{ marginBottom: 8 }}>{t("Model:")} <span className="mono" dir="ltr">{u.model}</span></div>
          ) : (
            <div className="muted" style={{ marginBottom: 8 }}>
              {t("Not configured: set the environment variable")} <span className="mono" dir="ltr">ANTHROPIC_API_KEY</span>.
            </div>
          )}
          <div>{t("This month ({month}): questions {questions}, organizations {orgs}", { questions: u.questions, month: u.month, orgs: u.organizations })}</div>
          {u.top.length > 0 && (
            <ul style={{ margin: "8px 0 0", paddingInlineStart: 18 }}>
              {u.top.map((o) => <li key={o.orgId}>{o.name}: {o.questions}</li>)}
            </ul>
          )}
        </div>
      )}
    </div>
  );
}
