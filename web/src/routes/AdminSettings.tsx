import { useCallback, useEffect, useState, type FormEvent } from "react";
import { useNavigate } from "react-router-dom";
import { api } from "../api/client";
import { useConfirm } from "../components/Confirm";
import { canWebShare } from "../lib/share";
import type { PendingSuperadminInvite, Setting, Superadmin } from "../api/types";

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
function gmailUrl(l: Link): string {
  return `https://mail.google.com/mail/?view=cm&fs=1&to=${encodeURIComponent(l.email)}&su=${encodeURIComponent(INVITE_SUBJECT)}&body=${encodeURIComponent(inviteBody(l))}`;
}
function outlookUrl(l: Link): string {
  return `https://outlook.office.com/mail/deeplink/compose?to=${encodeURIComponent(l.email)}&subject=${encodeURIComponent(INVITE_SUBJECT)}&body=${encodeURIComponent(inviteBody(l))}`;
}
function mailtoUrl(l: Link): string {
  return `mailto:${l.email}?subject=${encodeURIComponent(INVITE_SUBJECT)}&body=${encodeURIComponent(inviteBody(l))}`;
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
  const [copied, setCopied] = useState(false);

  const loadAdmins = useCallback(async () => {
    const [a, i] = await Promise.all([api.listSuperadmins(), api.listSuperadminInvites()]);
    setAdmins(a);
    setInvites(i);
  }, []);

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
              {canWebShare() && (
                <button
                  type="button"
                  className="btn btn-primary btn-sm"
                  onClick={() => { void navigator.share({ title: "Admin invitation", text: inviteBody(inviteLink), url: inviteLink.url }).catch(() => {}); }}
                >
                  📤 Share…
                </button>
              )}
              <a className="btn btn-ghost btn-sm" href={gmailUrl(inviteLink)} target="_blank" rel="noreferrer">Gmail</a>
              <a className="btn btn-ghost btn-sm" href={outlookUrl(inviteLink)} target="_blank" rel="noreferrer">Outlook</a>
              <a className="btn btn-ghost btn-sm" href={mailtoUrl(inviteLink)}>✉️ Email</a>
              <button
                type="button"
                className="btn btn-ghost btn-sm"
                onClick={() => { void navigator.clipboard?.writeText(inviteLink.url); setCopied(true); window.setTimeout(() => setCopied(false), 1500); }}
              >
                {copied ? "✓ Copied" : "🔗 Copy link"}
              </button>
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
    </>
  );
}
