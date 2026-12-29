import { useCallback, useEffect, useState } from "react";
import { api } from "../api/client";
import { useConfirm, usePrompt } from "../components/Confirm";
import { TrendChart } from "../components/TrendChart";
import type { FraudDay } from "../lib/fraudTrend";
import { localZone } from "../lib/period";
import type { AccountStatus, AdminOrg, AdminUser } from "../api/types";
import { fmtNum, t } from "../lib/i18n";

const STATUSES: AccountStatus[] = ["active", "blocked", "cancelled", "deleted"];
const FLAG_THRESHOLDS = [0, 1, 3, 5, 10]; // "≥ N flagged URLs" filter options (0 = Any)

// Display name of an account/org status (the value itself is sent to the API untranslated).
function statusLabel(s: AccountStatus): string {
  switch (s) {
    case "active": return t("active");
    case "blocked": return t("blocked");
    case "cancelled": return t("cancelled");
    case "deleted": return t("deleted");
    default: return s;
  }
}

function StatusTag({ s }: { s: AccountStatus }) {
  const color = s === "active" ? "#1a7f37" : s === "blocked" ? "#c0392b" : "#8a6d3b";
  return <span className="plan-tag" style={{ position: "static", background: color + "22", color }}>{statusLabel(s)}</span>;
}

function Stat({ label, value, warn }: { label: string; value: number; warn?: boolean }) {
  return (
    <div className="card pad" style={{ flex: "1 1 120px", textAlign: "center" }}>
      <div style={{ fontSize: 26, fontWeight: 700, color: warn && value > 0 ? "#c0392b" : "var(--ink)" }}>{fmtNum(value)}</div>
      <div className="muted" style={{ fontSize: 12.5 }}>{label}</div>
    </div>
  );
}

// Superadmin moderation + abuse analytics: block/reactivate accounts and organizations, surface who's
// accumulating flagged-URL attempts (the auto-block signal), and watch the platform fraud trend.
export default function AdminUsers() {
  const confirm = useConfirm();
  const prompt = usePrompt();
  const [tab, setTab] = useState<"users" | "orgs">("users");
  const [users, setUsers] = useState<AdminUser[] | null>(null);
  const [orgs, setOrgs] = useState<AdminOrg[] | null>(null);
  const [trend, setTrend] = useState<FraudDay[]>([]);
  const trendTZ = localZone(); // the zone fraudTrend counts days in by default
  const [anonFlagged, setAnonFlagged] = useState(0);
  const [forbidden, setForbidden] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // Per-column filters.
  const [statusFilter, setStatusFilter] = useState<"" | AccountStatus>("");
  const [minFlagged, setMinFlagged] = useState(0);
  const [q, setQ] = useState("");
  const [selected, setSelected] = useState<Set<string>>(new Set());

  const load = useCallback(async () => {
    setError(null);
    try {
      const me = await api.me();
      if (!me.superadmin) {
        setForbidden(true);
        return;
      }
      const [u, o, tr, anon] = await Promise.all([
        api.listUsers(),
        api.listAdminOrgs(),
        api.fraudTrend(365).catch(() => []),
        api.anonymousFlagged().then((r) => r.count).catch(() => 0),
      ]);
      setUsers(u);
      setOrgs(o);
      setTrend(tr);
      setAnonFlagged(anon);
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Failed to load."));
    }
  }, []);
  useEffect(() => {
    void load();
  }, [load]);

  async function act(fn: () => Promise<unknown>) {
    setError(null);
    try {
      await fn();
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Action failed."));
    }
  }
  const setStatus = (kind: "users" | "orgs", id: string, status: string, note: string) =>
    kind === "users" ? api.setCustomerStatus(id, status, note) : api.setOrgStatus(id, status, note);

  const blockOne = async (kind: "users" | "orgs", id: string, label: string) => {
    const note = await prompt({ title: t("Block {name}", { name: label }), body: kind === "users" ? t("The reason is shown to the user on the blocked screen.") : t("Blocking disables the organization for all its members."), label: t("Reason"), placeholder: t("e.g. phishing"), confirmLabel: t("Block"), danger: true });
    if (note !== null) await act(() => setStatus(kind, id, "blocked", note));
  };
  const reactivateOne = async (kind: "users" | "orgs", id: string, label: string) => {
    if (await confirm({ title: t("Reactivate?"), body: t("{name} will be usable again.", { name: label }), confirmLabel: t("Reactivate") }))
      await act(() => setStatus(kind, id, "active", ""));
  };

  async function blockSelected() {
    const kind = tab;
    const ids = [...selected];
    const note = await prompt({ title: kind === "users" ? t("Block {count} accounts", { count: ids.length }) : t("Block {count} organizations", { count: ids.length }), body: t("This reason applies to all selected."), label: t("Reason"), placeholder: t("e.g. phishing"), confirmLabel: t("Block all"), danger: true });
    if (note === null) return;
    await act(async () => { for (const id of ids) await setStatus(kind, id, "blocked", note); });
    setSelected(new Set());
  }
  async function reactivateSelected() {
    const kind = tab;
    const ids = [...selected];
    if (!(await confirm({ title: t("Reactivate {count} selected?", { count: ids.length }), confirmLabel: t("Reactivate all") }))) return;
    await act(async () => { for (const id of ids) await setStatus(kind, id, "active", ""); });
    setSelected(new Set());
  }

  function switchTab(next: "users" | "orgs") {
    setTab(next);
    setSelected(new Set());
  }

  if (forbidden) {
    return <div className="card"><div className="empty">{t("This page is for platform superadmins only.")}</div></div>;
  }

  const u = users ?? [];
  const o = orgs ?? [];
  // Total includes anonymous attempts, which never attach to any account.
  const totalFlagged = u.reduce((s, x) => s + x.blockedAttempts, 0) + anonFlagged;
  const blockedAccounts = u.filter((x) => x.status === "blocked").length + o.filter((x) => x.status === "blocked").length;
  const flaggedAccounts = u.filter((x) => x.blockedAttempts > 0).length;

  // Offenders to the top. Filters: search, status (per-column), and ≥N flagged.
  const byFlagged = <T extends { blockedAttempts: number }>(a: T, b: T) => b.blockedAttempts - a.blockedAttempts;
  const ql = q.toLowerCase();
  const passFilters = (status: AccountStatus, flagged: number, hay: string) =>
    (!statusFilter || status === statusFilter) && flagged >= minFlagged && (!q || hay.includes(ql));
  const visibleUsers = [...u].filter((x) => passFilters(x.status, x.blockedAttempts, `${x.name} ${x.email}`.toLowerCase())).sort(byFlagged);
  const visibleOrgs = [...o].filter((x) => passFilters(x.status, x.blockedAttempts, x.name.toLowerCase())).sort(byFlagged);

  const visibleIds = (tab === "users" ? visibleUsers : visibleOrgs).map((x) => x.id);
  const allSelected = visibleIds.length > 0 && visibleIds.every((id) => selected.has(id));
  const toggle = (id: string) => setSelected((s) => { const n = new Set(s); n.has(id) ? n.delete(id) : n.add(id); return n; });
  const toggleAll = () => setSelected(() => (allSelected ? new Set() : new Set(visibleIds)));

  const flaggedCell = (n: number) => <td style={{ textAlign: "end", color: n ? "#c0392b" : "var(--muted)", fontVariantNumeric: "tabular-nums" }}>{fmtNum(n)}</td>;

  // The per-column filter row shared by both tables (search under name, status under Status,
  // ≥N under Flagged URLs).
  const filterRow = (
    <tr className="filter-row">
      <th style={{ width: 28 }} />
      <th><input className="search" style={{ width: "100%", minWidth: 120 }} type="search" placeholder={t("Search…")} value={q} onChange={(e) => setQ(e.target.value)} /></th>
      <th>
        <select className="filter-select" value={statusFilter} onChange={(e) => setStatusFilter(e.target.value as "" | AccountStatus)}>
          <option value="">{t("All")}</option>
          {STATUSES.map((s) => <option key={s} value={s}>{statusLabel(s)}</option>)}
        </select>
      </th>
      <th>
        <select className="filter-select" value={minFlagged} onChange={(e) => setMinFlagged(Number(e.target.value))}>
          {FLAG_THRESHOLDS.map((n) => <option key={n} value={n}>{n === 0 ? t("Any") : `≥ ${n}`}</option>)}
        </select>
      </th>
      <th />
      <th />
    </tr>
  );

  return (
    <>
      <div className="page-head">
        <div>
          <h1>{t("Moderation")}</h1>
          <div className="sub">{t("Block / reactivate accounts and organizations, and watch flagged-URL attempts.")}</div>
        </div>
      </div>

      {error && <div className="err">{error}</div>}

      <div style={{ display: "flex", gap: 12, flexWrap: "wrap", marginBottom: 16 }}>
        <Stat label={t("Blocked accounts")} value={blockedAccounts} warn />
        <Stat label={t("Accounts with flags")} value={flaggedAccounts} warn />
        <Stat label={t("Total flagged attempts")} value={totalFlagged} warn />
      </div>

      <div style={{ marginBottom: 16 }}><TrendChart data={trend} tz={trendTZ} /></div>

      <div className="card">
        <div className="list-toolbar" style={{ gap: 10 }}>
          <div className="filters" style={{ gap: 6 }}>
            <button className={`btn btn-sm ${tab === "users" ? "btn-primary" : "btn-ghost"}`} onClick={() => switchTab("users")}>{t("Users")}</button>
            <button className={`btn btn-sm ${tab === "orgs" ? "btn-primary" : "btn-ghost"}`} onClick={() => switchTab("orgs")}>{t("Organizations")}</button>
          </div>
          {selected.size > 0 && (
            <div style={{ display: "flex", gap: 6, alignItems: "center", marginInlineStart: "auto" }}>
              <span className="muted" style={{ fontSize: 12.5 }}>{t("{count} selected", { count: selected.size })}</span>
              <button className="btn btn-sm btn-danger" onClick={() => void blockSelected()}>{t("Block")}</button>
              <button className="btn btn-sm btn-ghost" onClick={() => void reactivateSelected()}>{t("Reactivate")}</button>
              <button className="btn btn-sm btn-ghost" onClick={() => setSelected(new Set())}>{t("Clear")}</button>
            </div>
          )}
        </div>

        {users === null || orgs === null ? (
          <div className="empty"><span className="spinner" /> {t("Loading…")}</div>
        ) : tab === "users" ? (
          <div className="table-wrap">
            <table className="links">
              <thead>
                <tr>
                  <th style={{ width: 28 }}><input type="checkbox" checked={allSelected} onChange={toggleAll} /></th>
                  <th>{t("User")}</th><th>{t("Status")}</th><th>{t("Flagged URLs")}</th><th>{t("Note")}</th><th />
                </tr>
                {filterRow}
              </thead>
              <tbody>
                {statusFilter === "" && !q && anonFlagged >= minFlagged && anonFlagged > 0 && (
                  <tr style={{ background: "#8a6d3b11" }}>
                    <td />
                    <td><strong>🕶️ {t("Anonymous")}</strong><div className="muted" style={{ fontSize: 12.5 }}>{t("no account — “quick shorten” submissions")}</div></td>
                    <td><span className="muted">—</span></td>
                    {flaggedCell(anonFlagged)}
                    <td><span className="muted" style={{ fontSize: 12.5 }}>{t("No account to block; controlled by rate limits")}</span></td>
                    <td />
                  </tr>
                )}
                {visibleUsers.map((x) => (
                  <tr key={x.id} style={selected.has(x.id) ? { background: "var(--accent-weak, #0a84ff14)" } : undefined}>
                    <td><input type="checkbox" checked={selected.has(x.id)} onChange={() => toggle(x.id)} /></td>
                    <td><strong>{x.name || x.email}</strong>{x.name && <div className="muted" dir="ltr" style={{ fontSize: 12.5 }}>{x.email}</div>}</td>
                    <td><StatusTag s={x.status} /></td>
                    {flaggedCell(x.blockedAttempts)}
                    <td><span className="muted" style={{ fontSize: 12.5 }}>{x.statusNote}</span></td>
                    <td style={{ textAlign: "end", whiteSpace: "nowrap" }}>
                      {x.status === "active"
                        ? <button className="iconbtn danger" onClick={() => void blockOne("users", x.id, x.email)}>{t("Block")}</button>
                        : <button className="iconbtn" onClick={() => void reactivateOne("users", x.id, x.email)}>{t("Reactivate")}</button>}
                    </td>
                  </tr>
                ))}
                {visibleUsers.length === 0 && <tr><td colSpan={6}><div className="empty">{t("No users match.")}</div></td></tr>}
              </tbody>
            </table>
          </div>
        ) : (
          <div className="table-wrap">
            <table className="links">
              <thead>
                <tr>
                  <th style={{ width: 28 }}><input type="checkbox" checked={allSelected} onChange={toggleAll} /></th>
                  <th>{t("Organization")}</th><th>{t("Status")}</th><th>{t("Flagged URLs")}</th><th>{t("Note")}</th><th />
                </tr>
                {filterRow}
              </thead>
              <tbody>
                {visibleOrgs.map((x) => (
                  <tr key={x.id} style={selected.has(x.id) ? { background: "var(--accent-weak, #0a84ff14)" } : undefined}>
                    <td><input type="checkbox" checked={selected.has(x.id)} onChange={() => toggle(x.id)} /></td>
                    <td><strong>{x.name}</strong><div className="muted" style={{ fontSize: 12.5 }}>{t("plan {plan}", { plan: x.plan })}</div></td>
                    <td><StatusTag s={x.status} /></td>
                    {flaggedCell(x.blockedAttempts)}
                    <td><span className="muted" style={{ fontSize: 12.5 }}>{x.statusNote}</span></td>
                    <td style={{ textAlign: "end", whiteSpace: "nowrap" }}>
                      {x.status === "active"
                        ? <button className="iconbtn danger" onClick={() => void blockOne("orgs", x.id, `“${x.name}”`)}>{t("Block")}</button>
                        : <button className="iconbtn" onClick={() => void reactivateOne("orgs", x.id, `“${x.name}”`)}>{t("Reactivate")}</button>}
                    </td>
                  </tr>
                ))}
                {visibleOrgs.length === 0 && <tr><td colSpan={6}><div className="empty">{t("No organizations match.")}</div></td></tr>}
              </tbody>
            </table>
          </div>
        )}
      </div>
    </>
  );
}
