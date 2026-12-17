import { useCallback, useEffect, useState, type FormEvent } from "react";
import { useNavigate } from "react-router-dom";
import { api } from "../api/client";
import { useConfirm } from "../components/Confirm";
import { ShareButtons } from "../components/ShareButtons";
import { BundleEditor } from "../components/BundleEditor";
import { getAuthConfig } from "../lib/config";
import type { Customer, Entitlements, Organization, PendingSuperadminInvite, Setting, Superadmin } from "../api/types";

function msg(e: unknown, fallback: string): string {
  return e instanceof Error ? e.message : fallback;
}

function normBool(v: string): string {
  return ["on", "true", "1", "yes"].includes(v.trim().toLowerCase()) ? "on" : "off";
}

// Superadmin-invite delivery (no server email needed) — web composers + mailto + copy.
type Link = { email: string; url: string };
const INVITE_SUBJECT = "You're invited as an admin on lnk.by";
function inviteBody(l: Link): string {
  return `You've been invited to become an administrator on lnk.by.\n\nSign in (or create an account with ${l.email}), then open this link to accept:\n${l.url}`;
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
            <option value="on">On</option>
            <option value="off">Off</option>
          </select>
        ) : (
          <input className="fld-input" style={{ maxWidth: 240 }} value={value} placeholder={s.default} onChange={(e) => setValue(e.target.value)} />
        )}
      </td>
      <td><span className="pill" title="Where the current value comes from">{s.source}</span></td>
      <td style={{ textAlign: "right" }}>
        <button className="iconbtn key" disabled={!dirty || busy} onClick={() => void save()}>{busy ? "…" : "Save"}</button>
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
        setError(msg(e, "Failed to load."));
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
        setError(msg(e, "Failed to load settings — is the platform_setting migration applied?"));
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
      setError(msg(e, "Action failed."));
    }
  }

  if (allowed === null) {
    return <div className="card"><div className="empty"><span className="spinner" /> Loading…</div></div>;
  }
  if (!allowed) {
    return (
      <>
        <div className="page-head"><h1>System settings</h1></div>
        <div className="card"><div className="empty">This page is for platform superadmins only.</div></div>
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
            ? `${email} is already a superadmin.`
            : `${email} already has an account — granted superadmin.`,
        );
      }
    }, loadAdmins);
  }

  return (
    <>
      <div className="page-head">
        <div>
          <h1>System settings</h1>
          <div className="sub">Platform configuration and superadmin management.</div>
        </div>
      </div>

      {error && <div className="err">{error}</div>}
      {notice && <div className="banner" style={{ background: "var(--primary-wash)" }}><div>{notice}</div></div>}

      {/* --- Organization limits (any org) --- */}
      <div className="card" style={{ marginBottom: 16 }}>
        <div className="list-toolbar"><h2 style={{ margin: 0, fontSize: 15 }}>Organization limits</h2></div>
        <div className="sub" style={{ padding: "0 4px 10px" }}>
          Grant any organization capabilities above its plan — for any organization, not just the one you are currently viewing.
        </div>
        <div style={{ display: "flex", gap: 8, alignItems: "center", flexWrap: "wrap", padding: "0 4px" }}>
          <select className="fld-input" value={orgPick} onChange={(e) => setOrgPick(e.target.value)} style={{ minWidth: 260 }}>
            <option value="">Select an organization…</option>
            {orgs.map((o) => (
              <option key={o.id} value={o.id}>{o.name}</option>
            ))}
          </select>
          <button className="btn btn-ghost btn-sm" disabled={!pickedOrg} onClick={() => void openOrgLimits()}>Edit limits</button>
        </div>
      </div>

      {/* --- Individual user limits --- */}
      <div className="card" style={{ marginBottom: 16 }}>
        <div className="list-toolbar"><h2 style={{ margin: 0, fontSize: 15 }}>Individual user limits</h2></div>
        <div className="sub" style={{ padding: "0 4px 10px" }}>
          Grant an individual user capabilities above their personal plan (beta testers, friends, the CEO’s kid). Members are also adjustable from the organization’s Members screen.
        </div>
        <div style={{ display: "flex", gap: 8, alignItems: "center", flexWrap: "wrap", padding: "0 4px" }}>
          <input
            className="fld-input"
            list="comp-users"
            placeholder="user email"
            value={compEmail}
            onChange={(e) => setCompEmail(e.target.value)}
            style={{ minWidth: 240 }}
          />
          <datalist id="comp-users">
            {customers.map((c) => (
              <option key={c.id} value={c.email} />
            ))}
          </datalist>
          <button className="btn btn-ghost btn-sm" disabled={!compUser} onClick={() => setCompOpen(true)}>Edit limits</button>
          {compEmail.trim() && !compUser && <span className="muted" style={{ fontSize: 12 }}>No account with that email.</span>}
        </div>
      </div>

      {/* --- Superadmins --- */}
      <div className="card" style={{ marginBottom: 16 }}>
        <div className="list-toolbar"><h2 style={{ margin: 0, fontSize: 15 }}>Superadmins</h2></div>
        <div className="table-wrap">
          <table className="links">
            <thead><tr><th>Email</th><th>Name</th><th /></tr></thead>
            <tbody>
              {admins.map((a) => (
                <tr key={a.customerId}>
                  <td><strong>{a.email}</strong>{a.customerId === meId && <span className="muted"> · you</span>}</td>
                  <td><span className="muted">{a.name}</span></td>
                  <td style={{ textAlign: "right" }}>
                    <button
                      className="iconbtn danger"
                      disabled={a.customerId === meId}
                      title={a.customerId === meId ? "You can't revoke your own superadmin role — ask another superadmin" : undefined}
                      onClick={async () => {
                        const ok = await confirm({
                          title: "Revoke superadmin?",
                          body: `${a.email} will lose superadmin access.`,
                          confirmLabel: "Revoke",
                          danger: true,
                        });
                        if (!ok) return;
                        void act(() => api.revokeSuperadmin(a.customerId), loadAdmins);
                      }}
                    >
                      Revoke
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>

        <form className="pad" onSubmit={add} style={{ borderTop: "1px solid var(--line)" }}>
          <div className="muted" style={{ fontSize: 12.5, marginBottom: 6 }}>
            Add a superadmin by email. If they already have an account they're granted immediately; otherwise they get an invitation to accept.
          </div>
          <div style={{ display: "flex", gap: 8, flexWrap: "wrap" }}>
            <input className="fld-input" type="email" placeholder="user@company.com" value={addEmail} onChange={(e) => setAddEmail(e.target.value)} style={{ flex: "1 1 280px" }} />
            <button className="btn btn-primary btn-sm">Add</button>
          </div>
        </form>

        {inviteLink && (
          <div className="invite-result" style={{ margin: "0 16px 16px" }}>
            <div style={{ marginBottom: 8 }}>
              <strong>{inviteLink.email}</strong> doesn't have an account yet — send them this link to sign up and accept:
            </div>
            <div className="mono invite-link" title={inviteLink.url} style={{ marginBottom: 10 }}>{inviteLink.url}</div>
            <div className="invite-actions">
              <ShareButtons
                social={false}
                content={{ url: inviteLink.url, subject: INVITE_SUBJECT, body: inviteBody(inviteLink), email: inviteLink.email }}
                serverSend={mailEnabled ? () => api.sendSuperadminInvite(inviteLink.url.split("/").pop() ?? "").then(() => {}) : undefined}
              />
            </div>
          </div>
        )}

        {invites.length > 0 && (
          <div className="table-wrap">
            <table className="links">
              <thead><tr><th>Pending invite</th><th>Invited by</th><th>Expires</th><th /></tr></thead>
              <tbody>
                {invites.map((i) => (
                  <tr key={i.token}>
                    <td><strong>{i.email}</strong></td>
                    <td><span className="muted">{i.invitedBy || "—"}</span></td>
                    <td><span className="muted" title={new Date(i.validUntil).toLocaleString()}>{new Date(i.validUntil).toLocaleDateString()}</span></td>
                    <td style={{ textAlign: "right" }}>
                      <button className="iconbtn danger" onClick={() => void act(() => api.cancelSuperadminInvite(i.token), loadAdmins)}>Cancel</button>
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
        <div className="list-toolbar"><h2 style={{ margin: 0, fontSize: 15 }}>Configuration</h2></div>
        <div className="table-wrap">
          <table className="links">
            <thead><tr><th>Setting</th><th>Value</th><th>Source</th><th /></tr></thead>
            <tbody>
              {settings.map((s) => (
                <SettingRow
                  key={s.key}
                  s={s}
                  onSaved={(key, value) => {
                    setSettings((prev) => prev.map((x) => (x.key === key ? { ...x, value, source: "db" } : x)));
                    setNotice("Setting saved.");
                    setError(null);
                  }}
                  onError={(e) => setError(msg(e, "Couldn't save the setting."))}
                />
              ))}
            </tbody>
          </table>
        </div>
      </div>

      {/* --- Integrations / shortcuts --- */}
      <div className="settings-grid">
        <div className="card pad">
          <div className="chart-head"><h2>Threat screening key</h2></div>
          <div className="muted" style={{ fontSize: 13 }}>
            The Google Web Risk API key is managed via the <span className="mono">GOOGLE_WEB_RISK_API_KEY</span> environment variable. Editing secrets
            from the UI (encrypted at rest) is planned.
          </div>
        </div>
        <div className="card pad">
          <div className="chart-head"><h2>Safety review</h2></div>
          <div className="muted" style={{ fontSize: 13, marginBottom: 12 }}>Approve brand/short-code protections and review auto-blocked links.</div>
          <button className="btn btn-ghost btn-sm" onClick={() => navigate("/admin/safety")}>Open Safety review →</button>
        </div>
        <div className="card pad">
          <div className="chart-head"><h2>Plan catalog</h2></div>
          <div className="muted" style={{ fontSize: 13, marginBottom: 12 }}>Define the plan tiers and their entitlements.</div>
          <button className="btn btn-ghost btn-sm" onClick={() => navigate("/admin/plans")}>Open Plan catalog →</button>
        </div>
      </div>

      {orgLimitsOpen && pickedOrg && (
        <BundleEditor
          title={`Organization limits · ${pickedOrg.name}`}
          subtitle="Override this organization's capabilities, above its plan. Unchecked = inherit from the plan."
          effective={orgEff}
          load={() => api.orgOverride(pickedOrg.id)}
          save={(b) => api.setOrgOverride(pickedOrg.id, b)}
          onClose={() => setOrgLimitsOpen(false)}
        />
      )}

      {compOpen && compUser && (
        <BundleEditor
          title={`Individual user limits · ${compUser.email}`}
          subtitle="Override this user's personal capabilities, above their plan. Unchecked = inherit from their plan."
          load={() => api.customerOverride(compUser.id)}
          save={(b) => api.setCustomerOverride(compUser.id, b)}
          onClose={() => setCompOpen(false)}
        />
      )}
    </>
  );
}
