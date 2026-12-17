import { useCallback, useEffect, useState } from "react";
import { api } from "../api/client";
import type { BlockedAttempt, ProtectedEntry, ProtectionStatus } from "../api/types";

function msg(e: unknown, fallback: string): string {
  return e instanceof Error ? e.message : fallback;
}

function StatusPill({ status }: { status: string }) {
  return <span className={`pill pill-${status}`}>{status}</span>;
}

// Distinct {id, name} orgs present in a list, for the org filter dropdown. null id (an
// anonymous attempt) becomes the sentinel "none".
function orgOptions(items: { organizationId: string | null; organizationName?: string }[]) {
  const seen = new Map<string, string>();
  for (const it of items) {
    const id = it.organizationId ?? "none";
    if (!seen.has(id)) seen.set(id, it.organizationName || (id === "none" ? "No organization" : id.slice(0, 8)));
  }
  return [...seen.entries()].map(([id, name]) => ({ id, name }));
}

function matchesOrg(orgFilter: string, orgId: string | null): boolean {
  if (!orgFilter) return true;
  if (orgFilter === "none") return orgId == null;
  return orgId === orgFilter;
}

export default function AdminSafety() {
  const [allowed, setAllowed] = useState<boolean | null>(null);
  const [error, setError] = useState<string | null>(null);

  const [protStatus, setProtStatus] = useState<ProtectionStatus | "">("pending");
  const [protections, setProtections] = useState<ProtectedEntry[]>([]);
  const [protOrg, setProtOrg] = useState("");
  const [protQuery, setProtQuery] = useState("");

  const [blockStatus, setBlockStatus] = useState<"blocked" | "allowed" | "">("blocked");
  const [blocked, setBlocked] = useState<BlockedAttempt[]>([]);
  const [blockOrg, setBlockOrg] = useState("");
  const [blockQuery, setBlockQuery] = useState("");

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

  const pq = protQuery.trim().toLowerCase();
  const visibleProt = protections.filter(
    (p) => matchesOrg(protOrg, p.organizationId) && (!pq || p.value.toLowerCase().includes(pq)),
  );
  const bq = blockQuery.trim().toLowerCase();
  const visibleBlocked = blocked.filter(
    (b) =>
      matchesOrg(blockOrg, b.organizationId) &&
      (!bq || b.value.toLowerCase().includes(bq) || b.reason.toLowerCase().includes(bq)),
  );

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
          <input className="search" type="search" placeholder="Search value…" value={protQuery} onChange={(e) => setProtQuery(e.target.value)} />
        </div>
        <div className="table-wrap">
          <table className="links">
            <thead>
              <tr>
                <th>Value</th>
                <th>Kind</th>
                <th>
                  <select className="th-filter" aria-label="Filter by organization" value={protOrg} onChange={(e) => setProtOrg(e.target.value)}>
                    <option value="">Organization</option>
                    {orgOptions(protections).map((o) => <option key={o.id} value={o.id}>{o.name}</option>)}
                  </select>
                </th>
                <th>
                  <select
                    className="th-filter"
                    aria-label="Filter by status"
                    value={protStatus}
                    onChange={(e) => { const s = e.target.value as ProtectionStatus | ""; setProtStatus(s); void loadProtections(s); }}
                  >
                    <option value="">Status (all)</option>
                    <option value="pending">Pending</option>
                    <option value="approved">Approved</option>
                    <option value="rejected">Rejected</option>
                  </select>
                </th>
                <th />
              </tr>
            </thead>
            <tbody>
              {visibleProt.map((p) => (
                <tr key={p.id}>
                  <td><strong>{p.value}</strong></td>
                  <td><span className="muted">{p.kind}</span></td>
                  <td><span className="muted">{p.organizationName || "—"}</span></td>
                  <td><StatusPill status={p.status} /></td>
                  <td style={{ textAlign: "right" }}>
                    {p.status === "pending" && (
                      <div style={{ display: "flex", gap: 6, justifyContent: "flex-end" }}>
                        <button className="iconbtn key" onClick={() => void act(() => api.approveProtection(p.id), () => loadProtections(protStatus))}>Approve</button>
                        <button
                          className="iconbtn danger"
                          onClick={() => {
                            const note = window.prompt("Reason for rejection (optional):");
                            if (note === null) return;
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
        {visibleProt.length === 0 && <div className="empty">Nothing here.</div>}
      </div>

      {/* --- blocked attempts --- */}
      <div className="card">
        <div className="list-toolbar">
          <h2 style={{ margin: 0, fontSize: 15 }}>Blocked attempts</h2>
          <input className="search" type="search" placeholder="Search URL / reason…" value={blockQuery} onChange={(e) => setBlockQuery(e.target.value)} />
        </div>
        <div className="table-wrap">
          <table className="links">
            <thead>
              <tr>
                <th>Value</th>
                <th>Reason</th>
                <th>
                  <select className="th-filter" aria-label="Filter by organization" value={blockOrg} onChange={(e) => setBlockOrg(e.target.value)}>
                    <option value="">Org</option>
                    {orgOptions(blocked).map((o) => <option key={o.id} value={o.id}>{o.name}</option>)}
                  </select>
                </th>
                <th>Submitter</th>
                <th>Tries</th>
                <th>
                  <select
                    className="th-filter"
                    aria-label="Filter by status"
                    value={blockStatus}
                    onChange={(e) => { const s = e.target.value as "blocked" | "allowed" | ""; setBlockStatus(s); void loadBlocked(s); }}
                  >
                    <option value="blocked">Blocked</option>
                    <option value="allowed">Allowed</option>
                    <option value="">Status (all)</option>
                  </select>
                </th>
                <th>Reviewer</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {visibleBlocked.map((b) => (
                <tr key={b.id}>
                  <td>
                    <div className={b.status === "blocked" ? "flagged-value" : "lk-target"} title={b.value}>{b.value}</div>
                  </td>
                  <td><span className="muted" style={{ fontSize: 12.5 }}>{b.reason}</span></td>
                  <td><span className="muted">{b.organizationName || "—"}</span></td>
                  <td><span className="muted" style={{ fontSize: 12.5 }} title={b.submitterEmail || "anonymous"}>{b.submitterEmail || "—"}</span></td>
                  <td><span className="clicks">{b.attempts}</span></td>
                  <td><StatusPill status={b.status} /></td>
                  <td>
                    {b.status === "allowed" && (
                      <span className="muted" style={{ fontSize: 12 }} title={b.reviewNote || ""}>
                        {b.reviewedBy || "—"}{b.reviewNote ? ` · ${b.reviewNote}` : ""}
                      </span>
                    )}
                  </td>
                  <td style={{ textAlign: "right" }}>
                    {b.status === "blocked" ? (
                      <button
                        className="iconbtn key"
                        onClick={() => {
                          const note = window.prompt("Reason for allowing this (optional):");
                          if (note === null) return;
                          void act(() => api.allowBlocked(b.id, note), () => loadBlocked(blockStatus));
                        }}
                      >
                        Allow
                      </button>
                    ) : (
                      <button className="iconbtn danger" onClick={() => void act(() => api.reblockBlocked(b.id), () => loadBlocked(blockStatus))}>Re-block</button>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        {visibleBlocked.length === 0 && <div className="empty">Nothing here.</div>}
      </div>
    </>
  );
}
