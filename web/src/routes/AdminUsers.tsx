import { useCallback, useEffect, useState } from "react";
import { api } from "../api/client";
import { useConfirm } from "../components/Confirm";
import type { AccountStatus, AdminUser } from "../api/types";

const STATUSES: AccountStatus[] = ["active", "blocked", "cancelled", "deleted"];

function StatusTag({ s }: { s: AccountStatus }) {
  const color = s === "active" ? "#1a7f37" : s === "blocked" ? "#c0392b" : "#8a6d3b";
  return (
    <span className="plan-tag" style={{ position: "static", background: color + "22", color }}>{s}</span>
  );
}

// Superadmin account moderation: block repeat offenders, reactivate, and see each account's running
// flagged-URL-attempt count (which drives the auto-block entitlement).
export default function AdminUsers() {
  const confirm = useConfirm();
  const [users, setUsers] = useState<AdminUser[] | null>(null);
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
      setUsers(await api.listUsers(filter));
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

  async function block(u: AdminUser) {
    const note = window.prompt(`Block ${u.email}? Reason (shown to the user):`, "");
    if (note === null) return;
    await act(() => api.setCustomerStatus(u.id, "blocked", note));
  }
  async function reactivate(u: AdminUser) {
    const ok = await confirm({ title: "Reactivate account?", body: `${u.email} will be able to sign in again.`, confirmLabel: "Reactivate" });
    if (ok) await act(() => api.setCustomerStatus(u.id, "active", ""));
  }

  if (forbidden) {
    return <div className="card"><div className="empty">This page is for platform superadmins only.</div></div>;
  }

  const visible = (users ?? []).filter(
    (u) => !q || u.email.toLowerCase().includes(q.toLowerCase()) || u.name.toLowerCase().includes(q.toLowerCase()),
  );

  return (
    <>
      <div className="page-head">
        <div>
          <h1>Users</h1>
          <div className="sub">Moderate accounts — block repeat offenders, reactivate, review flagged-URL attempts.</div>
        </div>
      </div>

      {error && <div className="err">{error}</div>}

      <div className="card">
        <div className="list-toolbar" style={{ gap: 10 }}>
          <input className="search" type="search" placeholder="Search email / name…" value={q} onChange={(e) => setQ(e.target.value)} />
          <select className="filter-select" value={filter} onChange={(e) => setFilter(e.target.value as "" | AccountStatus)}>
            <option value="">All statuses</option>
            {STATUSES.map((s) => <option key={s} value={s}>{s}</option>)}
          </select>
        </div>
        {users === null ? (
          <div className="empty"><span className="spinner" /> Loading…</div>
        ) : (
          <div className="table-wrap">
            <table className="links">
              <thead>
                <tr><th>User</th><th>Status</th><th>Flagged URLs</th><th>Note</th><th /></tr>
              </thead>
              <tbody>
                {visible.map((u) => (
                  <tr key={u.id}>
                    <td>
                      <strong>{u.name || u.email}</strong>
                      {u.name && <div className="muted" style={{ fontSize: 12.5 }}>{u.email}</div>}
                    </td>
                    <td><StatusTag s={u.status} /></td>
                    <td style={{ textAlign: "right" }}>{u.blockedAttempts || ""}</td>
                    <td><span className="muted" style={{ fontSize: 12.5 }}>{u.statusNote}</span></td>
                    <td style={{ textAlign: "right", whiteSpace: "nowrap" }}>
                      {u.status === "active" ? (
                        <button className="iconbtn danger" onClick={() => void block(u)}>Block</button>
                      ) : (
                        <button className="iconbtn" onClick={() => void reactivate(u)}>Reactivate</button>
                      )}
                    </td>
                  </tr>
                ))}
                {visible.length === 0 && (
                  <tr><td colSpan={5}><div className="empty">No users.</div></td></tr>
                )}
              </tbody>
            </table>
          </div>
        )}
      </div>
    </>
  );
}
