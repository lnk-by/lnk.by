import { useCallback, useEffect, useState } from "react";
import { api } from "../api/client";
import { useConfirm, usePrompt } from "../components/Confirm";
import type { AccountStatus, AdminOrg, AdminUser } from "../api/types";

const STATUSES: AccountStatus[] = ["active", "blocked", "cancelled", "deleted"];

function StatusTag({ s }: { s: AccountStatus }) {
  const color = s === "active" ? "#1a7f37" : s === "blocked" ? "#c0392b" : "#8a6d3b";
  return <span className="plan-tag" style={{ position: "static", background: color + "22", color }}>{s}</span>;
}

// Inline editor for an org's geo hint (ISO-3166 alpha-2). Uncontrolled + save-on-blur so typing is
// smooth; only writes when the (upper-cased) value actually changed. Empty clears the hint.
function GeoHint({ value, onSave }: { value: string; onSave: (code: string) => Promise<void> }) {
  return (
    <input
      className="fld-input"
      defaultValue={value}
      maxLength={2}
      placeholder="—"
      title="Fallback country (ISO-2) when a click's geo is unknown; blank to clear"
      style={{ width: 52, textAlign: "center", textTransform: "uppercase", padding: "2px 6px" }}
      onBlur={(e) => {
        const code = e.target.value.trim().toUpperCase();
        e.target.value = code;
        if (code !== (value || "")) void onSave(code);
      }}
    />
  );
}

function Stat({ label, value, warn }: { label: string; value: number; warn?: boolean }) {
  return (
    <div className="card pad" style={{ flex: "1 1 120px", textAlign: "center" }}>
      <div style={{ fontSize: 26, fontWeight: 700, color: warn && value > 0 ? "#c0392b" : "var(--ink)" }}>{value}</div>
      <div className="muted" style={{ fontSize: 12.5 }}>{label}</div>
    </div>
  );
}

// Superadmin moderation + abuse analytics: block/reactivate accounts and organizations, and surface
// who's accumulating flagged-URL attempts (the signal that drives auto-block).
export default function AdminUsers() {
  const confirm = useConfirm();
  const prompt = usePrompt();
  const [tab, setTab] = useState<"users" | "orgs">("users");
  const [users, setUsers] = useState<AdminUser[] | null>(null);
  const [orgs, setOrgs] = useState<AdminOrg[] | null>(null);
  const [forbidden, setForbidden] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [filter, setFilter] = useState<"" | AccountStatus>("");
  const [q, setQ] = useState("");

  const load = useCallback(async () => {
    setError(null);
    try {
      const me = await api.me();
      if (!me.superadmin) {
        setForbidden(true);
        return;
      }
      const [u, o] = await Promise.all([api.listUsers(filter), api.listAdminOrgs(filter)]);
      setUsers(u);
      setOrgs(o);
    } catch (e) {
      setError(e instanceof Error ? e.message : "Failed to load.");
    }
  }, [filter]);
  useEffect(() => {
    void load();
  }, [load]);

  async function act(fn: () => Promise<unknown>) {
    setError(null);
    try {
      await fn();
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Action failed.");
    }
  }
  const blockUser = async (u: AdminUser) => {
    const note = await prompt({ title: `Block ${u.email}`, body: "The reason is shown to the user on the blocked screen.", label: "Reason", placeholder: "e.g. phishing", confirmLabel: "Block", danger: true });
    if (note !== null) await act(() => api.setCustomerStatus(u.id, "blocked", note));
  };
  const reactivateUser = async (u: AdminUser) => {
    if (await confirm({ title: "Reactivate account?", body: `${u.email} will be able to sign in again.`, confirmLabel: "Reactivate" }))
      await act(() => api.setCustomerStatus(u.id, "active", ""));
  };
  const blockOrg = async (o: AdminOrg) => {
    const note = await prompt({ title: `Block organization "${o.name}"`, body: "Blocking disables the organization for all its members.", label: "Reason", placeholder: "e.g. spam", confirmLabel: "Block", danger: true });
    if (note !== null) await act(() => api.setOrgStatus(o.id, "blocked", note));
  };
  const reactivateOrg = async (o: AdminOrg) => {
    if (await confirm({ title: "Reactivate organization?", body: `“${o.name}” will be usable again.`, confirmLabel: "Reactivate" }))
      await act(() => api.setOrgStatus(o.id, "active", ""));
  };
  const saveExpectedCountry = async (o: AdminOrg, code: string) => {
    setError(null);
    try {
      await api.setOrgExpectedCountry(o.id, code);
      setOrgs((prev) => (prev ?? []).map((x) => (x.id === o.id ? { ...x, expectedCountry: code } : x)));
    } catch (e) {
      setError(e instanceof Error ? e.message : "Couldn't set geo hint.");
    }
  };

  if (forbidden) {
    return <div className="card"><div className="empty">This page is for platform superadmins only.</div></div>;
  }

  // Analytics summary across BOTH users and orgs (unaffected by the status filter when it's "All").
  const u = users ?? [];
  const o = orgs ?? [];
  const totalFlagged = u.reduce((s, x) => s + x.blockedAttempts, 0);
  const blockedAccounts = u.filter((x) => x.status === "blocked").length + o.filter((x) => x.status === "blocked").length;
  const flaggedAccounts = u.filter((x) => x.blockedAttempts > 0).length;

  // Sort offenders to the top (the analytics view), then newest.
  const byFlagged = <T extends { blockedAttempts: number }>(a: T, b: T) => b.blockedAttempts - a.blockedAttempts;
  const matchesU = (x: AdminUser) => !q || x.email.toLowerCase().includes(q.toLowerCase()) || x.name.toLowerCase().includes(q.toLowerCase());
  const matchesO = (x: AdminOrg) => !q || x.name.toLowerCase().includes(q.toLowerCase());
  const visibleUsers = [...u].filter(matchesU).sort(byFlagged);
  const visibleOrgs = [...o].filter(matchesO).sort(byFlagged);

  return (
    <>
      <div className="page-head">
        <div>
          <h1>Moderation</h1>
          <div className="sub">Block / reactivate accounts and organizations, and watch flagged-URL attempts.</div>
        </div>
      </div>

      {error && <div className="err">{error}</div>}

      <div style={{ display: "flex", gap: 12, flexWrap: "wrap", marginBottom: 16 }}>
        <Stat label="Blocked accounts" value={blockedAccounts} warn />
        <Stat label="Accounts with flags" value={flaggedAccounts} warn />
        <Stat label="Total flagged attempts" value={totalFlagged} warn />
      </div>

      <div className="card">
        <div className="list-toolbar" style={{ gap: 10 }}>
          <div className="filters" style={{ gap: 6 }}>
            <button className={`btn btn-sm ${tab === "users" ? "btn-primary" : "btn-ghost"}`} onClick={() => setTab("users")}>Users</button>
            <button className={`btn btn-sm ${tab === "orgs" ? "btn-primary" : "btn-ghost"}`} onClick={() => setTab("orgs")}>Organizations</button>
          </div>
          <input className="search" type="search" placeholder="Search…" value={q} onChange={(e) => setQ(e.target.value)} />
          <select className="filter-select" value={filter} onChange={(e) => setFilter(e.target.value as "" | AccountStatus)}>
            <option value="">All statuses</option>
            {STATUSES.map((s) => <option key={s} value={s}>{s}</option>)}
          </select>
        </div>
        {users === null || orgs === null ? (
          <div className="empty"><span className="spinner" /> Loading…</div>
        ) : tab === "users" ? (
          <div className="table-wrap">
            <table className="links">
              <thead><tr><th>User</th><th>Status</th><th>Flagged URLs</th><th>Note</th><th /></tr></thead>
              <tbody>
                {visibleUsers.map((x) => (
                  <tr key={x.id}>
                    <td><strong>{x.name || x.email}</strong>{x.name && <div className="muted" style={{ fontSize: 12.5 }}>{x.email}</div>}</td>
                    <td><StatusTag s={x.status} /></td>
                    <td style={{ textAlign: "right", color: x.blockedAttempts ? "#c0392b" : undefined }}>{x.blockedAttempts || ""}</td>
                    <td><span className="muted" style={{ fontSize: 12.5 }}>{x.statusNote}</span></td>
                    <td style={{ textAlign: "right", whiteSpace: "nowrap" }}>
                      {x.status === "active"
                        ? <button className="iconbtn danger" onClick={() => void blockUser(x)}>Block</button>
                        : <button className="iconbtn" onClick={() => void reactivateUser(x)}>Reactivate</button>}
                    </td>
                  </tr>
                ))}
                {visibleUsers.length === 0 && <tr><td colSpan={5}><div className="empty">No users.</div></td></tr>}
              </tbody>
            </table>
          </div>
        ) : (
          <div className="table-wrap">
            <table className="links">
              <thead><tr><th>Organization</th><th>Status</th><th>Flagged URLs</th><th>Geo hint</th><th>Note</th><th /></tr></thead>
              <tbody>
                {visibleOrgs.map((x) => (
                  <tr key={x.id}>
                    <td><strong>{x.name}</strong><div className="muted" style={{ fontSize: 12.5 }}>plan {x.plan}</div></td>
                    <td><StatusTag s={x.status} /></td>
                    <td style={{ textAlign: "right", color: x.blockedAttempts ? "#c0392b" : undefined }}>{x.blockedAttempts || ""}</td>
                    <td><GeoHint value={x.expectedCountry} onSave={(code) => saveExpectedCountry(x, code)} /></td>
                    <td><span className="muted" style={{ fontSize: 12.5 }}>{x.statusNote}</span></td>
                    <td style={{ textAlign: "right", whiteSpace: "nowrap" }}>
                      {x.status === "active"
                        ? <button className="iconbtn danger" onClick={() => void blockOrg(x)}>Block</button>
                        : <button className="iconbtn" onClick={() => void reactivateOrg(x)}>Reactivate</button>}
                    </td>
                  </tr>
                ))}
                {visibleOrgs.length === 0 && <tr><td colSpan={6}><div className="empty">No organizations.</div></td></tr>}
              </tbody>
            </table>
          </div>
        )}
      </div>
    </>
  );
}
