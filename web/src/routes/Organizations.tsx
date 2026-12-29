import { useCallback, useEffect, useState, type FormEvent } from "react";
import { Link, useNavigate } from "react-router-dom";
import { api } from "../api/client";
import { SignInPrompt } from "../components/SignInPrompt";
import { useConfirm, usePrompt } from "../components/Confirm";
import { session } from "../lib/session";
import { ensureActiveOrg } from "../lib/org";
import { getAuthConfig } from "../lib/config";
import { useSession } from "../lib/useSession";
import { inviteMessage, inviteUrl } from "../lib/share";
import { ShareButtons } from "../components/ShareButtons";
import { BundleEditor } from "../components/BundleEditor";
import { CountrySelect } from "../components/CountrySelect";
import { DeleteOrgDialog } from "../components/DeleteOrgDialog";
import { GrantsDialog } from "../components/GrantsDialog";
import type { Entitlements, Member, Organization, OrgRole, PendingInvitation } from "../api/types";
import { fmtDate, fmtDateTime, t } from "../lib/i18n";
import { rich } from "../lib/rich";
import { BonusIcon } from "../components/BonusIcon";
import { FullActions, UsageMeter, meterFull } from "../components/UsageMeter";
import { LimitNudge } from "../components/LimitNudge";
import { useUsage } from "../lib/useUsage";

// Display names for API enum values (the values themselves are sent to the API untranslated).
function roleLabel(role: string): string {
  switch (role) {
    case "admin": return t("Admin");
    case "member": return t("Member");
    default: return role;
  }
}
function orgStatusLabel(status: string): string {
  switch (status) {
    case "active": return t("active");
    case "blocked": return t("blocked");
    default: return status;
  }
}

function switchOrg(id: string) {
  session.setActiveOrg(id);
  window.location.reload(); // simplest reliable way to re-scope every view to the new org
}

export default function Organizations() {
  const { isLoggedIn } = useSession();
  const navigate = useNavigate();
  const confirm = useConfirm();
  const prompt = usePrompt();

  const [orgs, setOrgs] = useState<Organization[]>([]);
  const [myId, setMyId] = useState<string | null>(null);
  const [superadmin, setSuperadmin] = useState(false);
  const [members, setMembers] = useState<Member[]>([]);
  const [myRole, setMyRole] = useState<OrgRole | null>(null);
  // Per-org geo hint (ISO-3166 alpha-2), loaded alongside the org list so admins can set it here.
  const [geoByOrg, setGeoByOrg] = useState<Record<string, string>>({});

  // Capability-override editor: a member's limits, or the whole org's (superadmin comp). `eff` holds
  // the current effective entitlements so inherited rows can show the live value.
  const [limitMember, setLimitMember] = useState<Member | null>(null);
  const [limitOrgId, setLimitOrgId] = useState<string | null>(null); // org whose limits are open (any org, superadmin)
  const [delTarget, setDelTarget] = useState<Organization | null>(null); // org whose delete dialog is open
  const [grantsOrg, setGrantsOrg] = useState<Organization | null>(null); // org whose grants are open (superadmin)
  const [eff, setEff] = useState<Entitlements | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  const [orgQuery, setOrgQuery] = useState("");
  const [newOrgName, setNewOrgName] = useState("");
  const [editingId, setEditingId] = useState<string | null>(null);
  const [editName, setEditName] = useState("");

  const [inviteEmail, setInviteEmail] = useState("");
  const [inviteRole, setInviteRole] = useState<OrgRole>("member");
  const [invite, setInvite] = useState<{ token: string; email: string } | null>(null);
  const [invites, setInvites] = useState<PendingInvitation[]>([]);
  const [referrals, setReferrals] = useState(false); // the Referral bonus is on: point friends there
  const [mailEnabled, setMailEnabled] = useState(false);
  const meters = useUsage();
  const reloadMeters = meters.reload;
  const seatsCount = invites.length + members.length;
  useEffect(() => {
    reloadMeters();
  }, [seatsCount, reloadMeters]);

  const activeId = session.orgId;
  const activeOrg = orgs.find((o) => o.id === activeId) ?? null;
  // A superadmin may manage any org they're viewing (the backend already allows it), so they get the
  // admin UI even without being a member.
  const isAdmin = myRole === "admin" || superadmin;

  const openMemberLimits = async (m: Member) => {
    setLimitMember(m);
    setEff(null);
    if (activeId) setEff(await api.memberEntitlements(activeId, m.customerId).catch(() => null));
  };
  const openOrgLimits = async (orgId: string) => {
    setLimitOrgId(orgId);
    setEff(null);
    setEff(await api.entitlements(orgId).catch(() => null));
  };

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      await ensureActiveOrg();
      const [me, list] = await Promise.all([api.me(), api.listOrganizations()]);
      setMyId(me.userId);
      setSuperadmin(me.superadmin);
      setOrgs(list);
      // Geo hint per org (any member may read it); failures default to "no hint".
      Promise.all(list.map((o) => api.getOrgExpectedCountry(o.id).then((r) => [o.id, r.expectedCountry] as const).catch(() => [o.id, ""] as const)))
        .then((pairs) => setGeoByOrg(Object.fromEntries(pairs)))
        .catch(() => {});
      if (session.orgId) {
        const mem = await api.listMembers(session.orgId).catch(() => [] as Member[]);
        setMembers(mem);
        setMyRole(mem.find((m) => m.customerId === me.userId)?.role ?? null);
        setInvites(await api.listInvitations().catch(() => [])); // admin-only; 403 → []
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Failed to load organizations."));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    if (isLoggedIn) void load();
    else setLoading(false);
  }, [isLoggedIn, load]);

  useEffect(() => { getAuthConfig().then((c) => setMailEnabled(c.mailEnabled)).catch(() => {}); }, []);

  async function createOrg(e: FormEvent) {
    e.preventDefault();
    const name = newOrgName.trim();
    if (!name) return;
    setError(null);
    try {
      const o = await api.createOrganization(name);
      setOrgs((prev) => [...prev, o]);
      setNewOrgName("");
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Couldn't create the organization."));
    }
  }

  async function saveRename(o: Organization) {
    const name = editName.trim();
    if (!name || name === o.name) {
      setEditingId(null);
      return;
    }
    setError(null);
    try {
      const u = await api.updateOrganization(o.id, { name, status: o.status });
      setOrgs((prev) => prev.map((x) => (x.id === u.id ? u : x)));
      setEditingId(null);
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Rename failed."));
    }
  }

  // Org deletion opens the full "delete workspace" dialog (impact + move-content escape hatch +
  // explicit confirm). onDone handles the aftermath: if we deleted the active org, switch to the
  // caller's re-homed org (or clear it) and reload so every view re-scopes.
  function onDeleted(deletedId: string, newOrgId: string | null) {
    setDelTarget(null);
    if (deletedId === activeId) {
      session.setActiveOrg(newOrgId);
      window.location.reload();
      return;
    }
    setOrgs((prev) => prev.filter((x) => x.id !== deletedId));
  }

  useEffect(() => {
    if (!isLoggedIn) return;
    let alive = true;
    api.referralTerms().then((r) => alive && setReferrals(r.enabled), () => {});
    return () => { alive = false; };
  }, [isLoggedIn]);

  async function sendInvite(e: FormEvent) {
    e.preventDefault();
    const email = inviteEmail.trim();
    if (!email || !activeId) return;
    setError(null);
    setInvite(null);
    try {
      const res = await api.createInvitation(email, inviteRole);
      setInvite({ token: res.token, email });
      setInviteEmail("");
      setInvites(await api.listInvitations().catch(() => []));
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Couldn't create the invitation."));
    }
  }

  // Resend re-surfaces the invite link (+ share buttons) so you can send it again. The app doesn't
  // send email itself, so "resend" = share the link again. An expired invite is re-minted (fresh
  // token + expiry) and the stale one dropped.
  async function resendInvite(i: PendingInvitation) {
    setError(null);
    if (new Date(i.validUntil).getTime() > Date.now()) {
      setInvite({ token: i.token, email: i.email });
      return;
    }
    try {
      const res = await api.createInvitation(i.email, i.role);
      await api.cancelInvitation(i.token).catch(() => {});
      setInvite({ token: res.token, email: i.email });
      setInvites(await api.listInvitations().catch(() => []));
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Couldn't resend the invitation."));
    }
  }

  // Set an org's geo hint (ISO-3166 alpha-2; "" clears). Org admins may set their own org; superadmin any.
  async function saveOrgGeo(o: Organization, code: string) {
    if (code === (geoByOrg[o.id] ?? "")) return;
    setError(null);
    try {
      await api.setOrgExpectedCountry(o.id, code);
      setGeoByOrg((prev) => ({ ...prev, [o.id]: code }));
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Couldn't set the audience region."));
    }
  }

  // Block / unblock an organization (superadmin). Blocking disables it for all its members.
  async function setOrgBlocked(o: Organization, block: boolean) {
    let note = "";
    if (block) {
      const r = await prompt({ title: t("Block organization “{name}”", { name: o.name }), body: t("Blocking disables the organization for all its members."), label: t("Reason"), placeholder: t("e.g. spam"), confirmLabel: t("Block"), danger: true });
      if (r === null) return;
      note = r;
    }
    setError(null);
    try {
      await api.setOrgStatus(o.id, block ? "blocked" : "active", note);
      setOrgs((prev) => prev.map((x) => (x.id === o.id ? { ...x, status: (block ? "blocked" : "active") as Organization["status"] } : x)));
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Couldn't change the organization status."));
    }
  }

  async function cancelInvite(token: string) {
    setError(null);
    try {
      await api.cancelInvitation(token);
      setInvites((prev) => prev.filter((i) => i.token !== token));
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Couldn't cancel the invitation."));
    }
  }

  async function setRole(m: Member, role: OrgRole) {
    if (!activeId || role === m.role) return;
    setError(null);
    try {
      await api.changeMemberRole(activeId, m.customerId, role);
      setMembers((prev) => prev.map((x) => (x.customerId === m.customerId ? { ...x, role } : x)));
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Couldn't change the role."));
    }
  }

  async function removeMember(m: Member) {
    if (!activeId) return;
    const self = m.customerId === myId;
    const ok = await confirm(
      self
        ? { title: t("Leave organization?"), body: t("You'll lose access to this organization's links and campaigns."), confirmLabel: t("Leave"), danger: true }
        : { title: t("Remove member?"), body: t("{email} will lose access to this organization.", { email: m.email }), confirmLabel: t("Remove"), danger: true },
    );
    if (!ok) return;
    setError(null);
    try {
      await api.removeMember(activeId, m.customerId);
      if (self) {
        session.setActiveOrg(null);
        window.location.reload();
        return;
      }
      setMembers((prev) => prev.filter((x) => x.customerId !== m.customerId));
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Couldn't remove the member."));
    }
  }

  if (!isLoggedIn) {
    return (
      <>
        <div className="page-head"><h1>{t("Organization")}</h1></div>
        <SignInPrompt note={t("Manage your organizations, members and invitations.")} />
      </>
    );
  }

  const q = orgQuery.trim().toLowerCase();
  const visibleOrgs = orgs.filter((o) => !q || o.name.toLowerCase().includes(q));
  const url = invite ? inviteUrl(invite.token) : "";
  const orgName = activeOrg?.name ?? t("the organization");

  return (
    <>
      <div className="page-head">
        <div>
          <h1>{t("Organization")}</h1>
          <div className="sub">{t("Switch between organizations, manage the active one, and invite teammates.")}</div>
        </div>
      </div>

      {error && <div className="err">{error}</div>}
      <LimitNudge error={error} />

      {/* --- your organizations --- */}
      <form className="card create" onSubmit={createOrg}>
        <div className="create-row">
          <label className="field" aria-label={t("New organization name")}>
            <span className="glyph">🏢</span>
            <input type="text" placeholder={t("New organization name…")} value={newOrgName} onChange={(e) => setNewOrgName(e.target.value)} />
          </label>
          <button className="btn btn-primary">{t("Create")}</button>
        </div>
      </form>

      <div className="card" style={{ marginBottom: 20 }}>
        <div className="list-toolbar">
          <h2 style={{ margin: 0, fontSize: 15 }}>{t("Your organizations")}</h2>
          {orgs.length > 4 && (
            <input className="search" type="search" placeholder={t("Search…")} value={orgQuery} onChange={(e) => setOrgQuery(e.target.value)} />
          )}
        </div>
        {loading ? (
          <div className="empty"><span className="spinner" /> {t("Loading…")}</div>
        ) : (
          <div className="table-wrap">
            <table className="links">
              <tbody>
                {visibleOrgs.map((o) => {
                  const active = o.id === activeId;
                  // The UI only knows your role in the ACTIVE org, so for others only a superadmin
                  // (admin-equivalent everywhere, which the backend enforces) may rename/delete.
                  const canManage = superadmin || (active && isAdmin);
                  return (
                    <tr key={o.id}>
                      <td>
                        {editingId === o.id ? (
                          <input
                            className="inline-edit"
                            autoFocus
                            value={editName}
                            onChange={(e) => setEditName(e.target.value)}
                            onKeyDown={(e) => e.key === "Enter" && void saveRename(o)}
                          />
                        ) : (
                          <strong>{o.name}</strong>
                        )}
                        {active && <span className="plan-tag" style={{ position: "static", marginInlineStart: 8 }}>{t("Active")}</span>}
                        {o.status !== "active" && <span className="plan-tag" style={{ position: "static", marginInlineStart: 8, background: "#c0392b22", color: "#c0392b" }}>{orgStatusLabel(o.status)}</span>}
                      </td>
                      <td style={{ textAlign: "end" }}>
                        <div style={{ display: "flex", gap: 6, justifyContent: "flex-end", alignItems: "center" }}>
                          {canManage && (
                            <CountrySelect
                              value={geoByOrg[o.id] ?? ""}
                              onChange={(code) => void saveOrgGeo(o, code)}
                              emptyLabel={`🌍 ${t("Region…")}`}
                              style={{ maxWidth: 170 }}
                            />
                          )}
                          {superadmin && <button className="iconbtn" title={t("Override this organization's limits")} onClick={() => void openOrgLimits(o.id)}>⚡ {t("Limits")}</button>}
                          {superadmin && <button className="iconbtn" title={t("Capacity added on top of the plan: Referral bonus and comps")} onClick={() => setGrantsOrg(o)}><BonusIcon /> {t("Grants")}</button>}
                          {superadmin && <button className="iconbtn" title={t("This organization's subscription and payments")} onClick={() => navigate(`/admin/payments?org=${o.id}`)}>💳 {t("Payments")}</button>}
                          {superadmin && (o.status === "active"
                            ? <button className="iconbtn danger" title={t("Block this organization")} onClick={() => void setOrgBlocked(o, true)}>{t("Block")}</button>
                            : <button className="iconbtn" title={t("Unblock this organization")} onClick={() => void setOrgBlocked(o, false)}>{t("Unblock")}</button>)}
                          {!active
                            ? <button className="iconbtn key" onClick={() => switchOrg(o.id)}>{t("Switch")}</button>
                            : <button className="iconbtn" aria-hidden="true" tabIndex={-1} disabled style={{ visibility: "hidden" }}>{t("Switch")}</button>}
                          {canManage && editingId === o.id && (
                            <>
                              <button className="iconbtn" onClick={() => void saveRename(o)}>{t("Save")}</button>
                              <button className="iconbtn" onClick={() => setEditingId(null)}>{t("Cancel")}</button>
                            </>
                          )}
                          {canManage && editingId !== o.id && (
                            <>
                              <button className="iconbtn" onClick={() => { setEditingId(o.id); setEditName(o.name); }}>{t("Rename")}</button>
                              <button className="iconbtn danger" onClick={() => setDelTarget(o)}>{t("Delete")}</button>
                            </>
                          )}
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </div>

      {/* --- members & invitations (active org) --- */}
      {activeOrg && (
        <>
          <div className="page-head">
            <div><h2 style={{ fontSize: 18 }}>{t("Members of {name}", { name: activeOrg.name })}</h2></div>
            {superadmin && (
              <button className="btn btn-ghost btn-sm" onClick={() => activeId && void openOrgLimits(activeId)} title={t("Grant this organization capabilities above its plan")}>
                ⚡ {t("Organization limits")}
              </button>
            )}
          </div>
          <UsageMeter field="maxSeats" state={meters} />

          {isAdmin && (
            <form className="card create" onSubmit={sendInvite}>
              <div className="create-row">
                <label className="field" aria-label={t("Invite email")}>
                  <span className="glyph">✉️</span>
                  <input type="email" dir="ltr" placeholder="teammate@email.com" value={inviteEmail} onChange={(e) => setInviteEmail(e.target.value)} />
                </label>
                <select className="filter-select" value={inviteRole} onChange={(e) => setInviteRole(e.target.value as OrgRole)}>
                  <option value="member">{roleLabel("member")}</option>
                  <option value="admin">{roleLabel("admin")}</option>
                </select>
                {meterFull(meters, "maxSeats") ? <FullActions field="maxSeats" state={meters} /> : <button className="btn btn-primary">{t("Invite")}</button>}
              </div>
              <div className="sched-hint">
                {rich(t("Adds a teammate to {org}: they see and edit its links, and its plan covers them."), { org: <strong>{orgName}</strong> })}
                {referrals && <> {rich(t("To invite a friend to their own lnk.by account and earn a bonus, use {page}."),
                  { page: <Link to="/referrals"><BonusIcon /> {t("Referral bonus")}</Link> })}</>}
              </div>
              {invite && (
                <div className="invite-result">
                  <div className="mono invite-link" dir="ltr" title={url}>{url}</div>
                  <div className="invite-actions">
                    <ShareButtons
                      social={false}
                      content={{ url, subject: t("Join {org} on lnk.by", { org: orgName }), body: inviteMessage(orgName, url), email: invite.email }}
                      serverSend={mailEnabled ? () => api.sendInvitation(invite.token).then(() => {}) : undefined}
                    />
                  </div>
                  <div className="sched-hint">{t("Invite created for {email}. Send it however you like — they accept by opening the link and signing in.", { email: invite.email })}</div>
                </div>
              )}
            </form>
          )}

          {isAdmin && invites.length > 0 && (
            <div className="card" style={{ marginBottom: 16 }}>
              <div className="list-toolbar"><h2 style={{ margin: 0, fontSize: 15 }}>{t("Pending invitations")}</h2></div>
              <div className="table-wrap">
                <table className="links">
                  <thead>
                    <tr><th>{t("Email")}</th><th>{t("Role")}</th><th>{t("Expires")}</th><th /></tr>
                  </thead>
                  <tbody>
                    {invites.map((i) => (
                      <tr key={i.token}>
                        <td>
                          <strong dir="ltr">{i.email}</strong>
                          {i.invitedBy && <div className="muted" style={{ fontSize: 12 }}>{t("invited by {name}", { name: i.invitedBy })}</div>}
                        </td>
                        <td><span className="muted">{roleLabel(i.role)}</span></td>
                        <td><span className="muted" title={fmtDateTime(i.validUntil)}>{fmtDate(i.validUntil)}</span></td>
                        <td style={{ textAlign: "end", whiteSpace: "nowrap" }}>
                          <button className="iconbtn" onClick={() => void resendInvite(i)} title={t("Show the invite link again to resend it")}>{t("Resend")}</button>
                          <button className="iconbtn danger" onClick={() => void cancelInvite(i.token)}>{t("Cancel")}</button>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </div>
          )}

          <div className="card">
            <div className="table-wrap">
              <table className="links">
                <thead>
                  <tr><th>{t("Member")}</th><th>{t("Role")}</th><th /></tr>
                </thead>
                <tbody>
                  {members.map((m) => (
                    <tr key={m.customerId}>
                      <td>
                        <strong>{m.name || m.email}</strong>
                        {m.name && <div className="muted" dir="ltr" style={{ fontSize: 12.5 }}>{m.email}</div>}
                        {m.customerId === myId && <span className="muted"> {t("(you)")}</span>}
                      </td>
                      <td>
                        {isAdmin ? (
                          <select
                            className="filter-select"
                            value={m.role}
                            disabled={m.customerId === myId}
                            title={m.customerId === myId ? t("You can't change your own role — ask another admin") : undefined}
                            onChange={(e) => void setRole(m, e.target.value as OrgRole)}
                          >
                            <option value="member">{roleLabel("member")}</option>
                            <option value="admin">{roleLabel("admin")}</option>
                          </select>
                        ) : (
                          <span className="muted">{roleLabel(m.role)}</span>
                        )}
                      </td>
                      <td style={{ textAlign: "end", whiteSpace: "nowrap" }}>
                        {isAdmin && (
                          <button className="iconbtn" title={t("Capability limits for this member")} onClick={() => void openMemberLimits(m)}>
                            ⚡ {t("Limits")}
                          </button>
                        )}
                        {(isAdmin || m.customerId === myId) && (
                          <button className="iconbtn danger" onClick={() => void removeMember(m)}>
                            {m.customerId === myId ? t("Leave") : t("Remove")}
                          </button>
                        )}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </div>
        </>
      )}

      <div style={{ marginTop: 16 }}>
        <button className="btn btn-ghost btn-sm" onClick={() => navigate("/")}>{t("← Back to links")}</button>
      </div>

      {limitMember && activeId && (
        <BundleEditor
          title={t("Limits · {name}", { name: limitMember.name || limitMember.email })}
          subtitle={t("Override this member's capabilities within the org. Unchecked = inherit from the org. You can't grant above what the org has.")}
          effective={eff}
          load={() => api.memberOverride(activeId, limitMember.customerId)}
          save={(b) => api.setMemberOverride(activeId, limitMember.customerId, b)}
          onClose={() => { setLimitMember(null); setEff(null); }}
        />
      )}
      {limitOrgId && (
        <BundleEditor
          title={t("Organization limits · {name}", { name: orgs.find((o) => o.id === limitOrgId)?.name ?? "" })}
          subtitle={t("Grant this organization capabilities above its plan (superadmin comp). Unchecked = inherit from the plan.")}
          effective={eff}
          load={() => api.orgOverride(limitOrgId)}
          save={(b) => api.setOrgOverride(limitOrgId, b)}
          onClose={() => { setLimitOrgId(null); setEff(null); }}
        />
      )}
      {grantsOrg && <GrantsDialog orgId={grantsOrg.id} orgName={grantsOrg.name} onClose={() => setGrantsOrg(null)} />}
      {delTarget && (
        <DeleteOrgDialog
          org={{ id: delTarget.id, name: delTarget.name }}
          otherOrgs={orgs.filter((o) => o.id !== delTarget.id).map((o) => ({ id: o.id, name: o.name }))}
          onClose={() => setDelTarget(null)}
          onDone={({ newOrgId }) => onDeleted(delTarget.id, newOrgId)}
        />
      )}
    </>
  );
}
