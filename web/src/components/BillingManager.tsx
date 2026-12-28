// The superadmin billing manager (docs/BILLING.md, "Billing manager (superadmin)"): every payment across
// organizations with server-side filters, sorting by date or amount, offset paging, the succeeded totals
// per currency, CSV export, and a row's details (quote lines, provider reference, failure message). With
// an organization id it also shows that organization's current subscription.
import { Fragment, useEffect, useMemo, useState } from "react";
import { api, ApiError } from "../api/client";
import type { AdminPayment, AdminPaymentPage, AdminSubscription, Plan } from "../api/types";
import { fmtDate, fmtDateTime, t } from "../lib/i18n";
import { formatMoney } from "../lib/money";
import { periodName } from "../lib/plans";
import { noBillingFilters, paymentKindLabel, paymentStatusLabel, subscriptionStatusLabel, toQuery, type BillingFilters } from "../lib/billing";
import { QuoteLines, TestBadge } from "./BillingQuote";

const PAGE = 50;
const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

function save(blob: Blob, name: string) {
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = name;
  a.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

const statusPill = (s: AdminPayment["status"]) =>
  s === "succeeded" ? "pill-approved" : s === "failed" ? "pill-rejected" : "pill-pending";

function SubscriptionSummary({ sub, test }: { sub: AdminSubscription | null; test: boolean }) {
  if (!sub) {
    return <div className="card pad muted" style={{ marginBottom: 16 }}>{t("This organization has no subscription.")}</div>;
  }
  const live = sub.status === "active" || sub.status === "past_due";
  return (
    <div className="card pad" style={{ marginBottom: 16 }}>
      <div style={{ display: "flex", gap: 10, alignItems: "center", flexWrap: "wrap" }}>
        <strong style={{ fontSize: 16 }}>{t("Subscription: {plan}", { plan: sub.planName })}</strong>
        <span className={"pill " + (sub.status === "active" ? "pill-approved" : sub.status === "past_due" ? "pill-pending" : "pill-rejected")}>
          {subscriptionStatusLabel(sub.status)}
        </span>
        {sub.cancelAtEnd && <span className="pill pill-pending">{t("Cancels at period end")}</span>}
        {test && <TestBadge />}
      </div>
      <div className="muted" style={{ display: "flex", gap: 16, flexWrap: "wrap", marginTop: 6, fontSize: 13.5 }}>
        <span>{formatMoney(sub.quote.amountMinor, sub.currency, true)} · {periodName(sub.period)}</span>
        <span>{t("Period: {from} – {to}", { from: fmtDate(sub.periodStart), to: fmtDate(sub.periodEnd) })}</span>
        {live && <span>{sub.cancelAtEnd ? t("Ends on {date}", { date: fmtDate(sub.periodEnd) }) : t("Renews on {date}", { date: fmtDate(sub.periodEnd) })}</span>}
        {sub.status === "past_due" && sub.nextRetryAt && (
          <span>{t("Retry {n} on {date}", { n: sub.retryCount + 1, date: fmtDate(sub.nextRetryAt) })}</span>
        )}
        {(sub.pendingPlan !== null || sub.pendingPeriod !== null) && (
          <span>{t("Changes to {plan} ({period}) on {date}.", { plan: sub.pendingPlanName ?? sub.planName, period: periodName(sub.pendingPeriod ?? sub.period), date: fmtDate(sub.periodEnd) })}</span>
        )}
        <span dir="ltr">{sub.provider}{sub.providerRef ? ` · ${sub.providerRef}` : ""}</span>
      </div>
    </div>
  );
}

function Details({ p }: { p: AdminPayment }) {
  return (
    <div style={{ padding: "6px 4px 12px", display: "grid", gap: 10, gridTemplateColumns: "minmax(220px, 360px) 1fr", alignItems: "start" }}>
      <QuoteLines quote={p.quote} />
      <div style={{ display: "grid", gap: 4, fontSize: 13 }}>
        {p.message && <div className="err" style={{ margin: 0 }}>{p.message}</div>}
        <div><span className="muted">{t("Provider")}:</span> <span dir="ltr">{p.provider}</span></div>
        <div><span className="muted">{t("Provider reference")}:</span> <code dir="ltr">{p.providerRef ?? "—"}</code></div>
        <div><span className="muted">{t("Payment")}:</span> <code dir="ltr">{p.id}</code></div>
        <div><span className="muted">{t("Subscription")}:</span> <code dir="ltr">{p.subscription ?? "—"}</code></div>
        <div><span className="muted">{t("Organization")}:</span> {p.org.name} <code dir="ltr">{p.org.id}</code></div>
        <div>
          <span className="muted">{t("Paid by")}:</span>{" "}
          {p.user ? <>{p.user.name} <span dir="ltr">{p.user.email}</span></> : <span className="muted">{p.kind === "renewal" ? t("automatic renewal") : t("deleted account")}</span>}
        </div>
      </div>
    </div>
  );
}

export default function BillingManager({ initialOrg, orgName }: { initialOrg?: string; orgName?: string }) {
  const [filters, setFilters] = useState<BillingFilters>({ ...noBillingFilters, org: initialOrg ?? "" });
  const [applied, setApplied] = useState<BillingFilters>(filters); // text filters settle after typing pauses
  const [sort, setSort] = useState<{ col: "date" | "amount"; desc: boolean }>({ col: "date", desc: true });
  const [paging, setPaging] = useState<{ key: string; offset: number }>({ key: "", offset: 0 });
  const [page, setPage] = useState<AdminPaymentPage | null>(null);
  const [plans, setPlans] = useState<Plan[]>([]);
  const [sub, setSub] = useState<{ sub: AdminSubscription | null; test: boolean } | null>(null);
  const [open, setOpen] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    setFilters((f) => ({ ...f, org: initialOrg ?? "" }));
  }, [initialOrg]);
  useEffect(() => {
    const h = setTimeout(() => setApplied(filters), 350);
    return () => clearTimeout(h);
  }, [filters]);
  useEffect(() => {
    api.listPlans().then(setPlans, () => setPlans([]));
  }, []);

  const { query, badAmount } = useMemo(() => {
    const r = toQuery(applied);
    return { query: { ...r.query, sort: sort.col, order: sort.desc ? ("desc" as const) : ("asc" as const) }, badAmount: r.badAmount };
  }, [applied, sort]);
  // a new filter or order starts at the first page
  const key = JSON.stringify(query);
  const offset = paging.key === key ? paging.offset : 0;
  const setOffset = (o: number) => setPaging({ key, offset: o });

  const orgId = UUID.test(applied.org.trim()) ? applied.org.trim() : null;
  useEffect(() => {
    if (!orgId) {
      setSub(null);
      return;
    }
    api.adminOrgSubscription(orgId).then(
      (r) => setSub({ sub: r.subscription, test: r.provider?.test ?? false }),
      () => setSub(null),
    );
  }, [orgId]);

  useEffect(() => {
    if (badAmount) {
      setError(t("Amounts are numbers like 9.90."));
      return;
    }
    let stale = false;
    setBusy(true);
    api.adminPayments({ ...query, limit: PAGE, offset }).then(
      (p) => {
        if (stale) return;
        setPage(p);
        setError(null);
      },
      (e) => {
        if (stale) return;
        setError(e instanceof ApiError && e.status === 403 ? t("This page is for platform superadmins only.") : e instanceof Error ? e.message : String(e));
        setPage({ payments: [], total: 0, limit: PAGE, offset: 0, summary: [] });
      },
    ).finally(() => {
      if (!stale) setBusy(false);
    });
    return () => {
      stale = true;
    };
  }, [query, badAmount, offset]);

  const set = (k: keyof BillingFilters, v: string) => setFilters((f) => ({ ...f, [k]: v }));
  const toggleSort = (col: "date" | "amount") => setSort((s) => (s.col === col ? { col, desc: !s.desc } : { col, desc: true }));

  const exportCsv = async () => {
    try {
      const { blob, name } = await api.adminPaymentsExport(query);
      save(blob, name);
    } catch (e) {
      setError(e instanceof ApiError ? e.message : String(e));
    }
  };

  function Th({ col, label }: { col: "date" | "amount"; label: string }) {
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

  const text = (k: keyof BillingFilters, placeholder: string, ltr = false, width = 90) => (
    <input className="search" style={{ width: "100%", minWidth: width }} type="search" dir={ltr ? "ltr" : undefined}
      placeholder={placeholder} value={filters[k]} onChange={(e) => set(k, e.target.value)} />
  );
  const cols = 9;
  const total = page?.total ?? 0;
  const shownName = orgId ? (orgName ?? page?.payments[0]?.org.name) : undefined;

  return (
    <>
      {orgId && sub && (
        <>
          {shownName && <h2 style={{ fontSize: 18, margin: "0 0 8px" }}>{shownName}</h2>}
          <SubscriptionSummary sub={sub.sub} test={sub.test} />
        </>
      )}
      <div className="card">
        <div className="list-toolbar" style={{ gap: 10, flexWrap: "wrap" }}>
          <div className="filters" style={{ gap: 6, alignItems: "center", flexWrap: "wrap" }}>
            <label className="muted" style={{ fontSize: 13 }}>{t("From")}</label>
            <input type="date" className="filter-select" value={filters.from} onChange={(e) => set("from", e.target.value)} />
            <label className="muted" style={{ fontSize: 13 }}>{t("To")}</label>
            <input type="date" className="filter-select" value={filters.to} onChange={(e) => set("to", e.target.value)} />
            {JSON.stringify(filters) !== JSON.stringify(noBillingFilters) && (
              <button className="btn btn-sm btn-ghost" onClick={() => setFilters(noBillingFilters)}>{t("Clear filters")}</button>
            )}
          </div>
          <div style={{ marginInlineStart: "auto", display: "flex", gap: 12, alignItems: "center", flexWrap: "wrap" }}>
            {page && page.summary.length > 0 && (
              <span className="muted" style={{ fontSize: 13 }} title={t("Succeeded payments matching the filter; refunds count negative.")}>
                {t("Paid")}: {page.summary.map((s) => `${formatMoney(s.sumMinor, s.currency, true)} (${s.count})`).join(" · ")}
              </span>
            )}
            <button className="btn btn-sm btn-ghost" onClick={() => void exportCsv()}>⬇ {t("Export CSV")}</button>
          </div>
        </div>

        {error && <div className="err" style={{ margin: "0 16px 12px" }}>{error}</div>}

        <div className="table-wrap">
          <table className="links">
            <thead>
              <tr>
                <Th col="date" label={t("Date")} />
                <th>{t("Organization")}</th>
                <th>{t("Paid by")}</th>
                <th>{t("Plan")}</th>
                <th>{t("Type")}</th>
                <Th col="amount" label={t("Amount")} />
                <th>{t("Status")}</th>
                <th>{t("Provider")}</th>
                <th>{t("Period")}</th>
              </tr>
              <tr className="filter-row">
                <th />
                <th>{text("org", t("Name or id"))}</th>
                <th>{text("user", t("Email or name"))}</th>
                <th>
                  <select className="filter-select" value={filters.plan} onChange={(e) => set("plan", e.target.value)}>
                    <option value="">{t("All")}</option>
                    {plans.map((p) => <option key={p.plan} value={String(p.plan)}>{p.name}</option>)}
                  </select>
                </th>
                <th>
                  <select className="filter-select" value={filters.kind} onChange={(e) => set("kind", e.target.value)}>
                    <option value="">{t("All")}</option>
                    {(["initial", "renewal", "proration", "refund"] as const).map((k) => <option key={k} value={k}>{paymentKindLabel(k)}</option>)}
                  </select>
                </th>
                <th>
                  <div style={{ display: "grid", gap: 4 }}>
                    <div style={{ display: "flex", gap: 4 }}>
                      {text("min", t("Min"), true, 50)}
                      {text("max", t("Max"), true, 50)}
                    </div>
                    {text("currency", t("Currency"), true, 50)}
                  </div>
                </th>
                <th>
                  <select className="filter-select" value={filters.status} onChange={(e) => set("status", e.target.value)}>
                    <option value="">{t("All")}</option>
                    {(["succeeded", "failed", "pending"] as const).map((s) => <option key={s} value={s}>{paymentStatusLabel(s)}</option>)}
                  </select>
                </th>
                <th>{text("provider", t("Provider"), true, 60)}</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {page === null && <tr><td colSpan={cols}><div className="empty"><span className="spinner" /> {t("Loading…")}</div></td></tr>}
              {page?.payments.map((p) => (
                <Fragment key={p.id}>
                  <tr onClick={() => setOpen(open === p.id ? null : p.id)} style={{ cursor: "pointer" }}>
                    <td style={{ whiteSpace: "nowrap" }}>{fmtDateTime(p.createdAt)}</td>
                    <td>{p.org.name}</td>
                    <td dir="ltr">{p.user ? p.user.email : <span className="muted">—</span>}</td>
                    <td>{p.planName}</td>
                    <td>{paymentKindLabel(p.kind)}</td>
                    <td style={{ fontVariantNumeric: "tabular-nums", whiteSpace: "nowrap" }}>{formatMoney(p.amountMinor, p.currency, true)}</td>
                    <td>
                      <span className={"pill " + statusPill(p.status)} title={p.message ?? undefined}>{paymentStatusLabel(p.status)}</span>
                    </td>
                    <td dir="ltr">{p.provider}</td>
                    <td>{p.period ? periodName(p.period) : "—"}</td>
                  </tr>
                  {open === p.id && (
                    <tr><td colSpan={cols} style={{ background: "var(--surface-2)" }}><Details p={p} /></td></tr>
                  )}
                </Fragment>
              ))}
              {page?.payments.length === 0 && !error && <tr><td colSpan={cols}><div className="empty">{t("No payments match.")}</div></td></tr>}
            </tbody>
          </table>
        </div>
        {total > 0 && (
          <div style={{ padding: 12, display: "flex", gap: 10, justifyContent: "center", alignItems: "center" }}>
            <button className="btn btn-sm btn-ghost" disabled={busy || offset === 0} onClick={() => setOffset(Math.max(0, offset - PAGE))}>← {t("Previous")}</button>
            <span className="muted" style={{ fontSize: 13 }}>
              {t("{from}–{to} of {total}", { from: offset + 1, to: Math.min(offset + PAGE, total), total })}
            </span>
            <button className="btn btn-sm btn-ghost" disabled={busy || offset + PAGE >= total} onClick={() => setOffset(offset + PAGE)}>{t("Next")} →</button>
          </div>
        )}
      </div>
    </>
  );
}
