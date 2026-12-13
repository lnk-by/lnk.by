import { useCallback, useEffect, useState } from "react";
import { api } from "../api/client";
import type { BlockedAttempt, ProtectedEntry, ProtectionStatus } from "../api/types";

function msg(e: unknown, fallback: string): string {
  return e instanceof Error ? e.message : fallback;
}

function StatusPill({ status }: { status: string }) {
  return <span className={`pill pill-${status}`}>{status}</span>;
}

export default function AdminSafety() {
  const [allowed, setAllowed] = useState<boolean | null>(null); // null = checking
  const [error, setError] = useState<string | null>(null);

  const [protStatus, setProtStatus] = useState<ProtectionStatus | "">("pending");
  const [protections, setProtections] = useState<ProtectedEntry[]>([]);

  const [blockStatus, setBlockStatus] = useState<"blocked" | "allowed" | "">("blocked");
  const [blocked, setBlocked] = useState<BlockedAttempt[]>([]);

  const loadProtections = useCallback(async (status: ProtectionStatus | "") => {
    setProtections(await api.listAllProtections(status || undefined));
  }, []);
  const loadBlocked = useCallback(async (status: "blocked" | "allowed" | "") => {
    setBlocked(await api.listBlocked(status || undefined));
  }, []);

  useEffect(() => {
    (async () => {
      try {
        const me = await api.me();
        if (!me.superadmin) {
          setAllowed(false);
          return;
        }
        setAllowed(true);
        await Promise.all([loadProtections("pending"), loadBlocked("blocked")]);
      } catch (e) {
        setError(msg(e, "Failed to load."));
        setAllowed(false);
      }
    })();
  }, [loadProtections, loadBlocked]);

  async function act(fn: () => Promise<unknown>, reload: () => Promise<void>) {
    setError(null);
    try {
      await fn();
      await reload();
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
        <div className="page-head"><h1>Safety review</h1></div>
        <div className="card"><div className="empty">This page is for platform superadmins only.</div></div>
      </>
    );
  }

  return (
    <>
      <div className="page-head">
        <div>
          <h1>Safety review</h1>
          <div className="sub">Approve brand/short-code protections, and override false-positive blocks.</div>
        </div>
      </div>

      {error && <div className="err">{error}</div>}

      {/* --- protection requests --- */}
      <div className="card" style={{ marginBottom: 20 }}>
        <div className="list-toolbar">
          <h2 style={{ margin: 0, fontSize: 15 }}>Protection requests</h2>
          <select
            className="filter-select"
            value={protStatus}
            onChange={(e) => {
              const s = e.target.value as ProtectionStatus | "";
              setProtStatus(s);
              void loadProtections(s);
            }}
          >
            <option value="pending">Pending</option>
            <option value="approved">Approved</option>
            <option value="rejected">Rejected</option>
            <option value="">All</option>
          </select>
        </div>
        <div className="table-wrap">
          <table className="links">
            <thead>
              <tr><th>Value</th><th>Kind</th><th>Status</th><th>Requested</th><th /></tr>
            </thead>
            <tbody>
              {protections.map((p) => (
                <tr key={p.id}>
                  <td><strong>{p.value}</strong></td>
                  <td><span className="muted">{p.kind}</span></td>
                  <td><StatusPill status={p.status} /></td>
                  <td><span className="muted">{new Date(p.createdAt).toLocaleDateString()}</span></td>
                  <td style={{ textAlign: "right" }}>
                    {p.status === "pending" && (
                      <div style={{ display: "flex", gap: 6, justifyContent: "flex-end" }}>
                        <button className="iconbtn key" onClick={() => void act(() => api.approveProtection(p.id), () => loadProtections(protStatus))}>Approve</button>
                        <button
                          className="iconbtn danger"
                          onClick={() => {
                            const note = window.prompt("Reason for rejection (optional):") ?? "";
                            void act(() => api.rejectProtection(p.id, note), () => loadProtections(protStatus));
                          }}
                        >
                          Reject
                        </button>
                      </div>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        {protections.length === 0 && <div className="empty">Nothing here.</div>}
      </div>

      {/* --- blocked attempts --- */}
      <div className="card">
        <div className="list-toolbar">
          <h2 style={{ margin: 0, fontSize: 15 }}>Blocked attempts</h2>
          <select
            className="filter-select"
            value={blockStatus}
            onChange={(e) => {
              const s = e.target.value as "blocked" | "allowed" | "";
              setBlockStatus(s);
              void loadBlocked(s);
            }}
          >
            <option value="blocked">Blocked</option>
            <option value="allowed">Allowed (overridden)</option>
            <option value="">All</option>
          </select>
        </div>
        <div className="table-wrap">
          <table className="links">
            <thead>
              <tr><th>Value</th><th>Kind</th><th>Reason</th><th>Tries</th><th>Status</th><th /></tr>
            </thead>
            <tbody>
              {blocked.map((b) => (
                <tr key={b.id}>
                  <td><div className="lk-target" title={b.value}>{b.value}</div></td>
                  <td><span className="muted">{b.kind}</span></td>
                  <td><span className="muted" style={{ fontSize: 12.5 }}>{b.reason}</span></td>
                  <td><span className="clicks">{b.attempts}</span></td>
                  <td><StatusPill status={b.status} /></td>
                  <td style={{ textAlign: "right" }}>
                    {b.status === "blocked" ? (
                      <button className="iconbtn key" onClick={() => void act(() => api.allowBlocked(b.id), () => loadBlocked(blockStatus))}>Allow</button>
                    ) : (
                      <button className="iconbtn danger" onClick={() => void act(() => api.reblockBlocked(b.id), () => loadBlocked(blockStatus))}>Re-block</button>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        {blocked.length === 0 && <div className="empty">Nothing here.</div>}
      </div>
    </>
  );
}
