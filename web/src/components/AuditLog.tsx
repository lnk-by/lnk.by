// The audit log table (docs/AUDIT.md): the platform's (superadmin, orgId null) or one organization's (its
// admins). Every column sorts (header click) and filters (the row under the headers); the time range
// applies on top. Time order pages by cursor, other orders by offset; rows expand to the before/after.
import { Fragment, useCallback, useEffect, useMemo, useState } from "react";
import { api, ApiError } from "../api/client";
import type { AuditEntry, AuditQuery, AuditSortColumn } from "../api/types";
import { fmtDateTime, t } from "../lib/i18n";

const PAGE = 100;

// Readable names of the recorded actions; unknown codes show as they are.
export function actionLabel(code: string): string {
  const labels: Record<string, string> = {
    "api.post": t("API request (create)"),
    "api.put": t("API request (update)"),
    "api.patch": t("API request (update)"),
    "api.delete": t("API request (delete)"),
    "api_token.created": t("API token created"),
    "api_token.revoked": t("API token revoked"),
    "audit.archive_downloaded": t("Audit archive downloaded"),
    "audit.exported": t("Audit log exported"),
    "auth.email_verification.failed": t("Email verification failed"),
    "auth.email_verified": t("Email verified"),
    "auth.extension_token_created": t("Browser extension connected"),
    "auth.identity_linked": t("Social account linked"),
    "auth.identity_unlinked": t("Social account unlinked"),
    "auth.login": t("Signed in"),
    "auth.login.failed": t("Sign-in failed"),
    "auth.login.throttled": t("Sign-in throttled"),
    "auth.login_code.requested": t("Sign-in code requested"),
    "auth.logout": t("Signed out"),
    "auth.password_reset.completed": t("Password reset"),
    "auth.password_reset.failed": t("Password reset failed"),
    "auth.password_reset.requested": t("Password reset requested"),
    "auth.password_reset.throttled": t("Password reset throttled"),
    "auth.signup": t("Signed up"),
    "auth.signup.failed": t("Sign-up failed"),
    "billing.feature_prices_changed": t("Feature prices changed"),
    "billing.payment_refunded": t("Payment refunded"),
    "billing.settings_changed": t("Billing settings changed"),
    "campaign.created": t("Campaign created"),
    "campaign.deleted": t("Campaign deleted"),
    "campaign.updated": t("Campaign updated"),
    "entitlement.bundle_changed": t("Capability bundle changed"),
    "link.claimed": t("Link claimed"),
    "link.created": t("Link created"),
    "link.deleted": t("Link deleted"),
    "link.flagged": t("Flagged URL refused"),
    "link.moved": t("Link moved"),
    "link.page_changed": t("Link page changed"),
    "link.router_changed": t("Link router changed"),
    "link.updated": t("Link updated"),
    "member.added": t("Member joined"),
    "member.entitlements_changed": t("Member limits changed"),
    "member.invite_canceled": t("Invitation canceled"),
    "member.invite_sent": t("Invitation sent"),
    "member.invited": t("Member invited"),
    "member.removed": t("Member removed"),
    "member.role_changed": t("Member role changed"),
    "moderation.allowed": t("URL allowed"),
    "moderation.blocked": t("URL blocked"),
    "org.content_moved": t("Organization content moved"),
    "org.created": t("Organization created"),
    "org.deleted": t("Organization deleted"),
    "org.entitlements_changed": t("Organization limits changed"),
    "org.settings_changed": t("Organization settings changed"),
    "org.status_changed": t("Organization status changed"),
    "org.updated": t("Organization renamed"),
    "page.created": t("Page created"),
    "page.deleted": t("Page deleted"),
    "page.router_changed": t("Page router changed"),
    "page.updated": t("Page updated"),
    "plan.access_changed": t("Plan access changed"),
    "plan.changed": t("Plan changed"),
    "plan.created": t("Plan created"),
    "plan.deleted": t("Plan deleted"),
    "plan.prices_changed": t("Plan prices changed"),
    "plan.updated": t("Plan updated"),
    "protection.approved": t("Protection approved"),
    "protection.deleted": t("Protection deleted"),
    "protection.rejected": t("Protection rejected"),
    "protection.requested": t("Protection requested"),
    "qr.created": t("QR code created"),
    "qr.deleted": t("QR code deleted"),
    "qr.design_changed": t("QR design changed"),
    "qr.updated": t("QR code updated"),
    "router.created": t("Router created"),
    "router.deleted": t("Router deleted"),
    "router.updated": t("Router updated"),
    "setting.changed": t("System setting changed"),
    "subscription.canceled": t("Subscription canceled"),
    "subscription.checkout": t("Checkout"),
    "subscription.renewal_failed": t("Renewal payment failed"),
    "subscription.renewed": t("Subscription renewed"),
    "subscription.resumed": t("Subscription resumed"),
    "superadmin.granted": t("Superadmin granted"),
    "superadmin.invite_canceled": t("Superadmin invitation canceled"),
    "superadmin.invite_sent": t("Superadmin invitation sent"),
    "superadmin.invited": t("Superadmin invited"),
    "superadmin.revoked": t("Superadmin revoked"),
    "user.auto_blocked": t("Account auto-blocked"),
    "user.created": t("User created"),
    "user.deleted": t("User deleted"),
    "user.entitlements_changed": t("User limits changed"),
    "user.plan_changed": t("User plan changed"),
    "user.status_changed": t("Account status changed"),
    "user.updated": t("User updated"),
  };
  return labels[code] ?? code;
}

// Action filter choices: an area (prefix) of actions.
const actionAreas = (): { value: string; label: string }[] => [
  { value: "auth.", label: t("Sign-in & account security") },
  { value: "org.", label: t("Organization") },
  { value: "member.", label: t("Members & invitations") },
  { value: "plan.", label: t("Plans") },
  { value: "subscription.", label: t("Subscription & billing") },
  { value: "api_token.", label: t("API tokens") },
  { value: "link.", label: t("Links") },
  { value: "qr.", label: t("QR codes") },
  { value: "page.", label: t("Pages") },
  { value: "router.", label: t("Routers") },
  { value: "campaign.", label: t("Campaigns") },
  { value: "protection.", label: t("Brand protection") },
  { value: "moderation.", label: t("Moderation") },
  { value: "user.", label: t("Users") },
  { value: "superadmin.", label: t("Superadmins") },
  { value: "setting.", label: t("System settings") },
  { value: "audit.", label: t("Audit log") },
  { value: "api.", label: t("Other API requests") },
];

const actorKinds = (): { value: string; label: string }[] => [
  { value: "user", label: t("User") },
  { value: "api_token", label: t("API token") },
  { value: "support", label: t("lnk.by support") },
  { value: "system", label: t("System") },
  { value: "anonymous", label: t("Anonymous") },
];

function Actor({ e }: { e: AuditEntry }) {
  switch (e.actorKind) {
    case "support":
      return <span title={e.actorEmail}>🛟 {t("lnk.by support")}{e.actorEmail && <div className="muted" dir="ltr" style={{ fontSize: 12 }}>{e.actorEmail}</div>}</span>;
    case "system":
      return <span>⚙️ {t("System")}{e.actorSystem && <div className="muted" dir="ltr" style={{ fontSize: 12 }}>{e.actorSystem}</div>}</span>;
    case "api_token":
      return <span>🔑 {e.tokenName || t("API token")}{e.actorEmail && <div className="muted" dir="ltr" style={{ fontSize: 12 }}>{e.actorEmail}</div>}</span>;
    case "anonymous":
      return <span className="muted">{t("Anonymous")}</span>;
    default:
      return <span dir="ltr">{e.actorEmail || e.actorId}</span>;
  }
}

function show(v: unknown): string {
  if (v === undefined || v === null) return "—";
  if (typeof v === "string") return v;
  return JSON.stringify(v);
}

function Details({ e }: { e: AuditEntry }) {
  const changes = Object.entries(e.changes ?? {});
  return (
    <div style={{ padding: "6px 4px 12px", display: "grid", gap: 10 }}>
      {changes.length > 0 && (
        <table className="links" style={{ fontSize: 12.5 }}>
          <thead>
            <tr><th>{t("Field")}</th><th>{t("Before")}</th><th>{t("After")}</th></tr>
          </thead>
          <tbody>
            {changes.map(([field, c]) => (
              <tr key={field}>
                <td><code>{field}</code></td>
                {c.note === "redacted" ? (
                  <td colSpan={2} className="muted">{t("secret: not recorded")} ({c.before ? t("was set") : t("was not set")} → {c.after ? t("set") : t("not set")})</td>
                ) : c.note === "omitted" ? (
                  <td colSpan={2} className="muted">{t("content not recorded")}</td>
                ) : (
                  <>
                    <td dir="auto" style={{ wordBreak: "break-word", color: "var(--bad)" }}>{show(c.before)}</td>
                    <td dir="auto" style={{ wordBreak: "break-word", color: "var(--good)" }}>{show(c.after)}</td>
                  </>
                )}
              </tr>
            ))}
          </tbody>
        </table>
      )}
      <div className="muted" style={{ fontSize: 12.5, display: "flex", gap: 16, flexWrap: "wrap" }} dir="ltr">
        <span>{e.action}</span>
        {e.route && <span>{e.route}</span>}
        {e.httpStatus ? <span>HTTP {e.httpStatus}</span> : null}
        {e.objectType && <span>{e.objectType}{e.objectId ? ` ${e.objectId}` : ""}</span>}
        {e.requestId && <span>{t("request")} {e.requestId}</span>}
        {e.userAgent && <span style={{ wordBreak: "break-all" }}>{e.userAgent}</span>}
      </div>
    </div>
  );
}

function save(blob: Blob, name: string) {
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = name;
  a.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

type Filters = Required<Pick<AuditQuery, "from" | "to" | "org" | "actor" | "actorKind" | "action" | "object" | "result" | "ip">>;
const noFilters: Filters = { from: "", to: "", org: "", actor: "", actorKind: "", action: "", object: "", result: "", ip: "" };

export default function AuditLog({ orgId, initial }: { orgId: string | null; initial?: Partial<Filters> }) {
  const platform = orgId === null;
  const [filters, setFilters] = useState<Filters>(() => ({ ...noFilters, ...initial }));
  const [applied, setApplied] = useState<Filters>(() => ({ ...noFilters, ...initial })); // text filters settle after typing pauses
  const [sort, setSort] = useState<{ col: AuditSortColumn; desc: boolean }>({ col: "occurredAt", desc: true });
  const [entries, setEntries] = useState<AuditEntry[] | null>(null);
  const [next, setNext] = useState<{ cursor?: string; offset?: number }>({});
  const [windowDays, setWindowDays] = useState<number | undefined>(undefined);
  const [open, setOpen] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    const h = setTimeout(() => setApplied(filters), 350);
    return () => clearTimeout(h);
  }, [filters]);

  const query = useMemo<AuditQuery>(() => ({ ...applied, sort: sort.col, order: sort.desc ? "desc" : "asc", limit: PAGE }), [applied, sort]);

  const load = useCallback(
    async (more: { cursor?: string; offset?: number } | null) => {
      setBusy(true);
      try {
        const page = await api.auditLog(orgId, { ...query, ...(more ?? {}) });
        setEntries((cur) => (more && cur ? [...cur, ...page.entries] : page.entries));
        setNext({ cursor: page.nextCursor || undefined, offset: page.nextOffset || undefined });
        setWindowDays(page.windowDays);
        setError(null);
      } catch (e) {
        if (e instanceof ApiError && e.status === 403) {
          setError(e.message.includes("plan")
            ? t("Your plan doesn't include the audit log. Upgrade to see who did what in your organization, and when.")
            : t("Only organization admins can see the audit log."));
        } else {
          setError(e instanceof ApiError ? e.message : String(e));
        }
        if (!more) setEntries([]);
      } finally {
        setBusy(false);
      }
    },
    [orgId, query],
  );

  useEffect(() => {
    void load(null);
  }, [load]);

  const set = (k: keyof Filters, v: string) => setFilters((f) => ({ ...f, [k]: v }));
  const toggleSort = (col: AuditSortColumn) =>
    setSort((s) => (s.col === col ? { col, desc: !s.desc } : { col, desc: col === "occurredAt" || col === "httpStatus" }));

  const exportCsv = async () => {
    try {
      const { blob, name } = await api.auditExport(orgId, query);
      save(blob, name);
    } catch (e) {
      setError(e instanceof ApiError ? e.message : String(e));
    }
  };

  function Th({ col, label }: { col: AuditSortColumn; label: string }) {
    const active = sort.col === col;
    return (
      <th>
        <button type="button" className={"th-sort" + (active ? " active" : "")} onClick={() => toggleSort(col)}>
          {label}
          {active && <span className="th-arrow">{sort.desc ? "▼" : "▲"}</span>}
        </button>
      </th>
    );
  }

  const text = (k: keyof Filters, placeholder: string, ltr = false) => (
    <input className="search" style={{ width: "100%", minWidth: 90 }} type="search" dir={ltr ? "ltr" : undefined}
      placeholder={placeholder} value={filters[k]} onChange={(e) => set(k, e.target.value)} />
  );
  const cols = platform ? 7 : 6;
  const hasMore = next.cursor !== undefined || next.offset !== undefined;

  return (
    <div className="card">
      <div className="list-toolbar" style={{ gap: 10, flexWrap: "wrap" }}>
        <div className="filters" style={{ gap: 6, alignItems: "center" }}>
          <label className="muted" style={{ fontSize: 13 }}>{t("From")}</label>
          <input type="date" className="filter-select" value={filters.from} onChange={(e) => set("from", e.target.value)} />
          <label className="muted" style={{ fontSize: 13 }}>{t("To")}</label>
          <input type="date" className="filter-select" value={filters.to} onChange={(e) => set("to", e.target.value)} />
          {JSON.stringify(filters) !== JSON.stringify(noFilters) && (
            <button className="btn btn-sm btn-ghost" onClick={() => setFilters(noFilters)}>{t("Clear filters")}</button>
          )}
        </div>
        <div style={{ marginInlineStart: "auto", display: "flex", gap: 8, alignItems: "center" }}>
          {windowDays !== undefined && windowDays > 0 && (
            <span className="muted" style={{ fontSize: 12.5 }}>{t("Your plan shows the last {days} days.", { days: windowDays })}</span>
          )}
          <button className="btn btn-sm btn-ghost" onClick={() => void exportCsv()}>⬇ {t("Export CSV")}</button>
        </div>
      </div>

      {error && <div className="err" style={{ margin: "0 16px 12px" }}>{error}</div>}

      <div className="table-wrap">
        <table className="links">
          <thead>
            <tr>
              <Th col="occurredAt" label={t("Time")} />
              {platform && <Th col="org" label={t("Organization")} />}
              <Th col="actor" label={t("Who")} />
              <Th col="action" label={t("Action")} />
              <Th col="objectLabel" label={t("Object")} />
              <Th col="result" label={t("Result")} />
              <Th col="clientIp" label={t("IP address")} />
            </tr>
            <tr className="filter-row">
              <th />
              {platform && <th>{text("org", t("Name or id"))}</th>}
              <th>
                <div style={{ display: "grid", gap: 4 }}>
                  {text("actor", t("Email, token…"))}
                  <select className="filter-select" value={filters.actorKind} onChange={(e) => set("actorKind", e.target.value)}>
                    <option value="">{t("Anyone")}</option>
                    {actorKinds().map((k) => <option key={k.value} value={k.value}>{k.label}</option>)}
                  </select>
                </div>
              </th>
              <th>
                <select className="filter-select" value={filters.action} onChange={(e) => set("action", e.target.value)}>
                  <option value="">{t("All")}</option>
                  {actionAreas().map((a) => <option key={a.value} value={a.value}>{a.label}</option>)}
                  {/* one exact action (opened from API usage) */}
                  {filters.action && !actionAreas().some((a) => a.value === filters.action) && <option value={filters.action}>{actionLabel(filters.action)}</option>}
                </select>
              </th>
              <th>{text("object", t("Search…"))}</th>
              <th>
                <select className="filter-select" value={filters.result} onChange={(e) => set("result", e.target.value)}>
                  <option value="">{t("All")}</option>
                  <option value="success">{t("Success")}</option>
                  <option value="failure">{t("Failure")}</option>
                </select>
              </th>
              <th>{text("ip", t("IP or range"), true)}</th>
            </tr>
          </thead>
          <tbody>
            {entries === null && <tr><td colSpan={cols}><div className="empty"><span className="spinner" /> {t("Loading…")}</div></td></tr>}
            {entries?.map((e) => (
              <Fragment key={e.id}>
                <tr onClick={() => setOpen(open === e.id ? null : e.id)} style={{ cursor: "pointer" }}>
                  <td style={{ whiteSpace: "nowrap" }}>{fmtDateTime(e.occurredAt)}</td>
                  {platform && <td>{e.orgName ?? (e.orgId ? <code>{e.orgId.slice(0, 8)}</code> : <span className="muted">{t("platform")}</span>)}</td>}
                  <td><Actor e={e} /></td>
                  <td>{actionLabel(e.action)}</td>
                  <td dir="auto" style={{ wordBreak: "break-word" }}>{e.objectLabel ?? (e.objectId ? <code>{e.objectId}</code> : "—")}</td>
                  <td>
                    <span className={"pill " + (e.result === "success" ? "pill-approved" : "pill-rejected")}>
                      {e.result === "success" ? t("Success") : t("Failure")}
                    </span>
                  </td>
                  <td dir="ltr" style={{ fontVariantNumeric: "tabular-nums" }}>{e.clientIp ?? "—"}</td>
                </tr>
                {open === e.id && (
                  <tr><td colSpan={cols} style={{ background: "var(--surface-2)" }}><Details e={e} /></td></tr>
                )}
              </Fragment>
            ))}
            {entries?.length === 0 && !error && <tr><td colSpan={cols}><div className="empty">{t("No entries match.")}</div></td></tr>}
          </tbody>
        </table>
      </div>
      {hasMore && (
        <div style={{ padding: 12, textAlign: "center" }}>
          <button className="btn btn-sm btn-ghost" disabled={busy} onClick={() => void load(next)}>{busy ? t("Loading…") : t("Load more")}</button>
        </div>
      )}
    </div>
  );
}

// The list of archived months (AUDIT_ARCHIVE), each file downloadable: the superadmin's (every file), or
// with orgId an organization's own, for its admins. The organization's card shows only when it has files.
export function AuditArchives({ orgId }: { orgId?: string } = {}) {
  const [files, setFiles] = useState<Awaited<ReturnType<typeof api.auditArchives>> | null>(null);
  const [error, setError] = useState<string | null>(null);
  useEffect(() => {
    const load = orgId ? api.orgAuditArchives(orgId) : api.auditArchives();
    load.then(setFiles, (e) => (orgId ? setFiles(null) : setError(e instanceof ApiError ? e.message : String(e))));
  }, [orgId]);
  const download = async (f: (typeof files & object)["files"][number]) => {
    try {
      save(await api.auditArchiveDownload(f, orgId), `${f.month}-${f.orgId ? `org-${f.orgId}` : "platform"}.jsonl.gz`);
    } catch (e) {
      setError(e instanceof ApiError ? e.message : String(e));
    }
  };
  if (orgId && !files?.files.length && !error) return null;
  return (
    <div className="card pad">
      <h2 style={{ marginTop: 0 }}>{t("Archived months")}</h2>
      {orgId && <p className="muted">{t("Months older than the log keeps in the database, as gzip JSON Lines files (one entry per line).")}</p>}
      {error && <div className="err">{error}</div>}
      {files && !files.configured && (
        <p className="muted">{t("No archive is configured (AUDIT_ARCHIVE): months past the retention period are kept in the database.")}</p>
      )}
      {files && files.files.length === 0 && files.configured && <p className="muted">{t("Nothing archived yet.")}</p>}
      {files && files.files.length > 0 && (
        <div className="table-wrap">
          <table className="links">
            <thead>
              <tr><th>{t("Month")}</th><th>{t("Organization")}</th><th>{t("Entries")}</th><th>{t("Size")}</th><th>SHA-256</th><th /></tr>
            </thead>
            <tbody>
              {files.files.map((f) => (
                <tr key={f.id}>
                  <td dir="ltr">{f.month}</td>
                  <td>{f.orgId ? f.orgName || <code>{f.orgId.slice(0, 8)}</code> : <strong>{t("Whole platform")}</strong>}</td>
                  <td style={{ fontVariantNumeric: "tabular-nums" }}>{f.entries}</td>
                  <td style={{ fontVariantNumeric: "tabular-nums" }}>{Math.max(1, Math.round(f.bytes / 1024))} KB</td>
                  <td dir="ltr"><code title={f.sha256}>{f.sha256.slice(0, 12)}…</code></td>
                  <td style={{ textAlign: "end" }}><button className="iconbtn" onClick={() => void download(f)}>⬇ {t("Download")}</button></td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );
}
