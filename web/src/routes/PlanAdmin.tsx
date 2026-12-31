import { useCallback, useEffect, useState } from "react";
import { api } from "../api/client";
import { useConfirm } from "../components/Confirm";
import { BundleEditor } from "../components/BundleEditor";
import { BillingSettingsTab, FeaturePricesTab, PlanPricesEditor } from "../components/BillingAdmin";
import type { AdminOrg, BillingSettings, Plan, PlanAccess, PlanComparison, PlanPrice } from "../api/types";
import { t } from "../lib/i18n";
import { formatMoney } from "../lib/money";
import { rich } from "../lib/rich";

const EMPTY: Plan = {
  plan: 0,
  name: "",
  priceCents: 0,
  currency: "USD",
  maxShortURLs: 25,
  customKeys: false,
  smartRouting: false,
  maxCampaigns: 1,
  maxUrlsPerCampaign: 5,
  maxTtlSeconds: 0,
  statsLevel: 1,
  maxSeats: 2,
  maxOwnedOrganizations: 1,
  maxLandingPages: 3,
  maxRouters: 1,
  maxBrandProtections: 0,
  customQR: false,
  formRelay: false,
  brandProtection: false,
  maxBlockedAttempts: 3,
  maxQRCodesPerLink: 1,
  statsHistoryDays: 30,
  customQRRefs: false,
  qrStats: false,
  cityStats: false,
  linkPasswords: false,
  maxApiTokens: 0,
  apiTokenTtls: "30d,90d,365d",
  previewRefreshMinDays: 30,
  maxNotificationSubscriptions: 0,
  auditDays: 0,
  maxVisitorPeriodDays: 1,
  maxUploadMb: 10,
  storageMb: 100,
  assistantQuestionsMonthly: 0,
  conversionsMonthly: 0,
  maxMonitoredHosts: 0,
  healthCheckMinutes: 60,
  audience: "everyone",
  editors: "superadmin",
  section: "main",
  pricing: "fixed",
  sort: 0,
};

// Which group of the catalog a plan is in (docs/BILLING.md, "Who sees and edits a plan").
type Group = "standard" | "published" | "org" | "special";

function groupOf(p: PlanAccess): Group {
  if (p.audience === "everyone") return p.section === "main" ? "standard" : "published";
  return p.editors === "owner" ? "org" : "special";
}

function groupLabel(g: Group): string {
  switch (g) {
    case "standard":
      return t("Standard plans");
    case "published":
      return t("Custom plans");
    case "org":
      return t("Organizations' plans");
    default:
      return t("Special");
  }
}

// Who owns, sees and edits a plan, where it is shown and how it is priced.
function AccessFields({ value, orgs, onChange }: { value: PlanAccess; orgs: AdminOrg[]; onChange: (a: PlanAccess) => void }) {
  const set = (patch: Partial<PlanAccess>) => {
    const next = { ...value, ...patch };
    if (next.audience === "everyone") next.editors = "superadmin"; // others may be paying for it
    if (!next.ownerOrgId && next.editors === "owner") next.editors = "superadmin";
    onChange(next);
  };
  const known = orgs.some((o) => o.id === value.ownerOrgId);
  return (
    <div className="plan-access">
      <label>
        <span>{t("Owner organization")}</span>
        <select value={value.ownerOrgId ?? ""} onChange={(e) => set({ ownerOrgId: e.target.value || null })}>
          <option value="">{t("— none (platform plan) —")}</option>
          {!known && value.ownerOrgId && <option value={value.ownerOrgId}>{value.ownerOrgName ?? value.ownerOrgId}</option>}
          {orgs.map((o) => (
            <option key={o.id} value={o.id}>
              {o.name}
            </option>
          ))}
        </select>
      </label>
      <label>
        <span>{t("Who sees it")}</span>
        <select value={value.audience} onChange={(e) => set({ audience: e.target.value as PlanAccess["audience"] })}>
          <option value="everyone">{t("Everyone")}</option>
          <option value="owner">{t("The owner organization only")}</option>
        </select>
      </label>
      <label>
        <span>{t("Who edits it")}</span>
        <select value={value.editors} onChange={(e) => set({ editors: e.target.value as PlanAccess["editors"] })}>
          <option value="superadmin">{t("Superadmins only")}</option>
          <option value="owner" disabled={value.audience === "everyone" || !value.ownerOrgId}>
            {t("The owner's admins")}
          </option>
        </select>
      </label>
      <label>
        <span>{t("Shown in")}</span>
        <select value={value.section} disabled={value.audience !== "everyone"} onChange={(e) => set({ section: e.target.value as PlanAccess["section"] })}>
          <option value="main">{t("Main plans")}</option>
          <option value="more">{t("Custom plans")}</option>
        </select>
      </label>
      <label>
        <span>{t("Price")}</span>
        <select value={value.pricing} onChange={(e) => set({ pricing: e.target.value as PlanAccess["pricing"] })}>
          <option value="fixed">{t("Set by hand")}</option>
          <option value="composed">{t("Sum of feature prices")}</option>
        </select>
      </label>
      <label>
        <span>{t("Order")}</span>
        <input type="number" style={{ width: 70 }} value={value.sort} onChange={(e) => set({ sort: Number(e.target.value) })} />
      </label>
    </div>
  );
}

// Functions, not module constants: the labels are translated in the current UI language.
const nums = (): { key: keyof Plan; label: string }[] => [
  { key: "maxShortURLs", label: t("Max short URLs  (-1 = unlimited)") },
  { key: "maxCampaigns", label: t("Max campaigns  (-1 = unlimited)") },
  { key: "maxUrlsPerCampaign", label: t("Max URLs per campaign  (-1 = unlimited)") },
  { key: "maxTtlSeconds", label: t("Max link lifetime, seconds  (0 = unlimited)") },
  { key: "statsLevel", label: t("Stats level  (0–3)") },
  { key: "maxSeats", label: t("Max members per organization  (-1 = unlimited)") },
  { key: "maxOwnedOrganizations", label: t("Max organizations per user  (-1 = unlimited)") },
  { key: "maxLandingPages", label: t("Max landing pages  (-1 = unlimited)") },
  { key: "maxRouters", label: t("Max routers  (-1 = unlimited)") },
  { key: "maxBrandProtections", label: t("Max brand protections  (-1 = unlimited)") },
  { key: "maxBlockedAttempts", label: t("Max flagged URL attempts before auto-block  (-1 = never)") },
  { key: "maxQRCodesPerLink", label: t("Max QR codes per short link  (-1 = unlimited)") },
  { key: "statsHistoryDays", label: t("Stats history, days  (-1 = unlimited)") },
  { key: "maxApiTokens", label: t("Max API tokens  (0 = no API, -1 = unlimited)") },
  { key: "previewRefreshMinDays", label: t("Fastest link-preview refresh, days  (≥ 1)") },
  { key: "maxNotificationSubscriptions", label: t("Max notification subscriptions  (-1 = unlimited)") },
  { key: "auditDays", label: t("Audit log, days  (0 = none, -1 = unlimited)") },
  { key: "maxVisitorPeriodDays", label: t("Longest visitor counting period, days  (1, 7, 31, 92, 366)") },
  { key: "maxUploadMb", label: t("Largest upload, MB  (1–100)") },
  { key: "storageMb", label: t("Storage, MB  (-1 = unlimited)") },
  { key: "assistantQuestionsMonthly", label: t("AI assistant questions a month  (0 = none, -1 = unlimited)") },
  { key: "conversionsMonthly", label: t("Conversions a month  (0 = no conversion tracking, -1 = unlimited)") },
  { key: "maxMonitoredHosts", label: t("Monitored hosts  (0 = none, -1 = unlimited)") },
  { key: "healthCheckMinutes", label: t("Health check interval, minutes  (≥ 1)") },
];

const flags = (): { key: keyof Plan; label: string }[] => [
  { key: "customKeys", label: t("Custom short codes") },
  { key: "smartRouting", label: t("Smart routing (conditions / transparent)") },
  { key: "customQR", label: t("Branded QR (logo)") },
  { key: "formRelay", label: t("Form relay (forward to external URL)") },
  { key: "brandProtection", label: t("Brand protection") },
  { key: "customQRRefs", label: t("Custom QR refs") },
  { key: "qrStats", label: t("QR statistics") },
  { key: "cityStats", label: t("City statistics") },
  { key: "linkPasswords", label: t("Password-protected links") },
];

function PlanFields({
  value,
  onChange,
  lockLevel,
  autoLevel,
}: {
  value: Plan;
  onChange: (p: Plan) => void;
  lockLevel: boolean;
  autoLevel?: boolean;
}) {
  const set = (k: keyof Plan, v: number | string | boolean) => onChange({ ...value, [k]: v });
  return (
    <div className="admin-fields">
      <label className="af">
        <span>{lockLevel ? t("Level") : t("Level (empty = next from 1000)")}</span>
        <input
          type="number"
          value={autoLevel ? "" : value.plan}
          disabled={lockLevel}
          onChange={(e) => onChange({ ...value, plan: e.target.value === "" ? -1 : Number(e.target.value) })}
        />
      </label>
      <label className="af">
        <span>{t("Name")}</span>
        <input type="text" value={value.name} onChange={(e) => set("name", e.target.value)} />
      </label>
      {!lockLevel && (
        <>
          <label className="af">
            <span>{t("Monthly price (cents)")}</span>
            <input type="number" value={value.priceCents} onChange={(e) => set("priceCents", Number(e.target.value))} />
          </label>
          <label className="af">
            <span>{t("Currency")}</span>
            <input
              type="text"
              dir="ltr"
              value={value.currency}
              maxLength={3}
              onChange={(e) => set("currency", e.target.value.toUpperCase())}
            />
          </label>
        </>
      )}
      <label className="af">
        <span>{t("API token lifetimes  (e.g. 24h,30d,never; first = default)")}</span>
        <input type="text" dir="ltr" value={value.apiTokenTtls} onChange={(e) => set("apiTokenTtls", e.target.value)} />
      </label>
      {nums().map((f) => (
        <label className="af" key={f.key}>
          <span>{f.label}</span>
          <input
            type="number"
            value={value[f.key] as number}
            onChange={(e) => set(f.key, Number(e.target.value))}
          />
        </label>
      ))}
      {flags().map((f) => (
        <label className="af af-check" key={f.key}>
          <input
            type="checkbox"
            checked={value[f.key] as boolean}
            onChange={(e) => set(f.key, e.target.checked)}
          />
          <span>{f.label}</span>
        </label>
      ))}
    </div>
  );
}

function PlanCard({
  initial,
  prices,
  comparisons,
  orgs,
  onSaved,
  onPricesSaved,
  onDeleted,
}: {
  initial: Plan;
  prices: PlanPrice[];
  comparisons: Record<string, PlanComparison | undefined>;
  orgs: AdminOrg[];
  onSaved: (p: Plan) => void;
  onPricesSaved: () => void;
  onDeleted: (level: number) => void;
}) {
  const confirm = useConfirm();
  const [p, setP] = useState<Plan>(initial);
  const [access, setAccess] = useState<PlanAccess>(initial);
  const [busy, setBusy] = useState<null | "save" | "del" | "access">(null);
  const [err, setErr] = useState<string | null>(null);
  const [accessSaved, setAccessSaved] = useState(false);

  async function saveAccess() {
    setBusy("access");
    setErr(null);
    setAccessSaved(false);
    try {
      const u = await api.setPlanAccess(initial.plan, { ...access, name: p.name });
      setAccess(u);
      onSaved(u);
      if (u.pricing === "fixed") onPricesSaved(); // switching to a fixed price may have seeded the price list
      setAccessSaved(true);
    } catch (e) {
      setErr(e instanceof Error ? e.message : t("Save failed."));
    } finally {
      setBusy(null);
    }
  }

  async function save() {
    setBusy("save");
    setErr(null);
    try {
      const u = await api.updatePlan(initial.plan, p);
      onSaved({ ...initial, ...access, ...u }); // the limits endpoint answers without the access fields
    } catch (e) {
      setErr(e instanceof Error ? e.message : t("Save failed."));
    } finally {
      setBusy(null);
    }
  }

  async function del() {
    const ok = await confirm({
      title: t("Delete plan tier?"),
      body: t("The “{name}” tier (level {level}) will be removed from the catalog.", { name: initial.name, level: initial.plan }),
      confirmLabel: t("Delete"),
      danger: true,
    });
    if (!ok) return;
    setBusy("del");
    setErr(null);
    try {
      await api.deletePlan(initial.plan);
      onDeleted(initial.plan);
    } catch (e) {
      setErr(e instanceof Error ? e.message : t("Delete failed."));
    } finally {
      setBusy(null);
    }
  }

  return (
    <div className="card admin-card">
      <div className="admin-card-head">
        <strong>
          {t("Level {level} — {name}", { level: initial.plan, name: initial.name })}
        </strong>
        <span className="plan-kind">{groupLabel(groupOf(initial))}</span>
        {initial.ownerOrgName && (
          <span className="muted" style={{ marginInlineStart: 8, fontSize: 13 }}>
            {t("Owner: {org}", { org: initial.ownerOrgName })}
          </span>
        )}
        {initial.replacedBy != null && (
          <span className="muted" style={{ marginInlineStart: 8, fontSize: 13 }}>
            {t("Replaced by level {level}", { level: initial.replacedBy })}
          </span>
        )}
      </div>
      <PlanFields value={p} onChange={setP} lockLevel />
      {err && <div className="err">{err}</div>}
      <div className="admin-actions">
        <button className="btn btn-primary btn-sm" disabled={busy !== null} onClick={() => void save()}>
          {busy === "save" ? <span className="spinner" /> : t("Save")}
        </button>
        <button className="btn btn-ghost btn-sm" disabled={busy !== null} onClick={() => void del()}>
          {busy === "del" ? <span className="spinner" /> : t("Delete")}
        </button>
      </div>
      <AccessFields value={access} orgs={orgs} onChange={(a) => { setAccessSaved(false); setAccess(a); }} />
      <div className="admin-actions">
        <button className="btn btn-ghost btn-sm" disabled={busy !== null} onClick={() => void saveAccess()}>
          {busy === "access" ? <span className="spinner" /> : t("Save access")}
        </button>
        {accessSaved && <span className="muted" style={{ alignSelf: "center" }}>{t("Saved.")}</span>}
      </div>
      {initial.pricing === "fixed" ? (
        <PlanPricesEditor plan={initial.plan} initial={prices} comparisons={comparisons} onSaved={onPricesSaved} />
      ) : (
        <div className="muted" style={{ marginTop: 12, fontSize: 13 }}>
          {Object.entries(comparisons)
            .filter(([, c]) => c !== undefined)
            .map(([cur, c]) =>
              c!.composed.missing.length > 0
                ? t("{currency}: no price for {features}", { currency: cur, features: c!.composed.missing.join(", ") })
                : t("{currency}: {price}/month from feature prices", { currency: cur, price: formatMoney(c!.composed.amountMinor, cur) }),
            )
            .join(" · ")}
        </div>
      )}
    </div>
  );
}

type Tab = "plans" | "features" | "settings";
type Filter = "all" | Group;

export default function PlanAdmin() {
  const [tab, setTab] = useState<Tab>("plans");
  const [plans, setPlans] = useState<Plan[] | null>(null);
  const [prices, setPrices] = useState<PlanPrice[]>([]);
  const [currencies, setCurrencies] = useState<string[]>(["USD"]);
  // currency → plan → its comparison with the composed price
  const [comparisons, setComparisons] = useState<Record<string, Record<number, PlanComparison>>>({});
  const [forbidden, setForbidden] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [adding, setAdding] = useState<Plan>({ ...EMPTY, plan: -1 });
  const [filter, setFilter] = useState<Filter>("standard");
  const [orgs, setOrgs] = useState<AdminOrg[]>([]);
  const [addBusy, setAddBusy] = useState(false);
  // Seed/default capability bundle currently open in the editor (root, anon, def:org:N, def:usr:N).
  const [editBundle, setEditBundle] = useState<{ id: string; title: string } | null>(null);

  const load = useCallback(async () => {
    setError(null);
    try {
      const me = await api.me();
      if (!me.superadmin) {
        setForbidden(true);
        return;
      }
      setPlans(await api.listPlans());
      setOrgs(await api.listAdminOrgs().catch(() => []));
      await loadPrices();
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Failed to load."));
    }
  }, []);

  // Prices per currency, the billing currencies and each plan's composed-price comparison.
  async function loadPrices() {
    const [list, settings] = await Promise.all([api.listPlanPrices(), api.billingSettings()]);
    setPrices(list);
    await applySettings(settings, list);
  }

  async function applySettings(settings: BillingSettings, list = prices) {
    setCurrencies(settings.currencies);
    const curs = Array.from(new Set([...settings.currencies, ...list.map((p) => p.currency)]));
    const entries = await Promise.all(curs.map(async (c) => [c, await api.planComposition(c)] as const));
    setComparisons(Object.fromEntries(entries.map(([c, cmp]) => [c, Object.fromEntries(cmp.map((x) => [x.plan, x]))])));
  }

  useEffect(() => {
    void load();
  }, [load]);

  async function add() {
    setAddBusy(true);
    setError(null);
    try {
      const { plan, ...rest } = adding;
      await api.createPlan(plan < 0 ? rest : adding);
      setAdding({ ...EMPTY, plan: -1 });
      setPlans(await api.listPlans());
      await loadPrices();
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Create failed."));
    } finally {
      setAddBusy(false);
    }
  }

  if (forbidden) {
    return (
      <div className="card">
        <div className="empty">{t("This page is for platform superadmins only.")}</div>
      </div>
    );
  }

  return (
    <>
      <div className="page-head">
        <div>
          <h1>{t("Plan catalog")}</h1>
          <div className="sub">{t("Define the tiers customers can choose. Changes take effect immediately.")}</div>
        </div>
      </div>

      {error && <div className="err">{error}</div>}

      <div className="tabs" role="tablist">
        <button role="tab" aria-selected={tab === "plans"} onClick={() => setTab("plans")}>
          {t("Plans")}
        </button>
        <button role="tab" aria-selected={tab === "features"} onClick={() => setTab("features")}>
          {t("Feature prices")}
        </button>
        <button role="tab" aria-selected={tab === "settings"} onClick={() => setTab("settings")}>
          {t("Billing settings")}
        </button>
      </div>

      {tab === "features" ? (
        <FeaturePricesTab currencies={currencies} />
      ) : tab === "settings" ? (
        <BillingSettingsTab onSaved={(s) => void applySettings(s)} />
      ) : plans === null ? (
        <div className="card">
          <div className="empty">
            <span className="spinner" /> {t("Loading…")}
          </div>
        </div>
      ) : (
        <>
          <div className="seg plan-filters" role="group" aria-label={t("Show")}>
            {(["all", "standard", "published", "org", "special"] as Filter[]).map((f) => (
              <button key={f} type="button" aria-pressed={filter === f} onClick={() => setFilter(f)}>
                {f === "all" ? t("All") : groupLabel(f)} ({f === "all" ? plans.length : plans.filter((p) => groupOf(p) === f).length})
              </button>
            ))}
          </div>
          {plans.filter((p) => filter === "all" || groupOf(p) === filter).map((p) => (
            <PlanCard
              key={p.plan}
              initial={p}
              orgs={orgs}
              prices={prices.filter((x) => x.plan === p.plan)}
              comparisons={Object.fromEntries(Object.entries(comparisons).map(([c, m]) => [c, m[p.plan]]))}
              onPricesSaved={() => void loadPrices().catch((e) => setError(e instanceof Error ? e.message : t("Failed to load.")))}
              onSaved={(u) => {
                setPlans((cur) => (cur ?? []).map((x) => (x.plan === u.plan ? u : x)));
                void loadPrices().catch(() => {}); // the limits changed: refresh the composed-price comparison
              }}
              onDeleted={(level) => setPlans((cur) => (cur ?? []).filter((x) => x.plan !== level))}
            />
          ))}

          <div className="card admin-card">
            <div className="admin-card-head">
              <strong>{t("Add a tier")}</strong>
            </div>
            <PlanFields value={adding} onChange={setAdding} lockLevel={false} autoLevel={adding.plan < 0} />
            <AccessFields value={adding} orgs={orgs} onChange={(a) => setAdding({ ...adding, ...a })} />
            <div className="muted" style={{ fontSize: 12.5, marginTop: 8 }}>
              {t("A special plan for one organization: choose the owner, “The owner organization only” and “Superadmins only”; then put the organization on it.")}
            </div>
            <div className="admin-actions">
              <button className="btn btn-primary btn-sm" disabled={addBusy} onClick={() => void add()}>
                {addBusy ? <span className="spinner" /> : t("Create tier")}
              </button>
            </div>
          </div>

          <div className="card admin-card">
            <div className="admin-card-head">
              <strong>{t("Capability defaults & floors")}</strong>
            </div>
            <div className="sub" style={{ marginBottom: 10 }}>
              {t("The seed bundles the whole tree inherits from.")}{" "}
              {rich(t("{root} is the absolute floor; {anonymous} is the logged-out floor; each tier’s org and personal defaults are what an organization vs. a solo user on that tier receives."), {
                root: <strong dir="ltr">root</strong>,
                anonymous: <strong dir="ltr">anonymous</strong>,
              })}{" "}
              {t("(The per-tier numbers above write these too; edit here to set an org/personal default that differs.)")}
            </div>
            <div style={{ display: "flex", flexWrap: "wrap", gap: 8, alignItems: "center" }}>
              <button className="btn btn-ghost btn-sm" onClick={() => setEditBundle({ id: "root", title: t("Floor · root") })}>{t("Floor (root)")}</button>
              <button className="btn btn-ghost btn-sm" onClick={() => setEditBundle({ id: "anonymous", title: t("Anonymous floor") })}>{t("Anonymous")}</button>
            </div>
            <div style={{ marginTop: 10, display: "flex", flexDirection: "column", gap: 6 }}>
              {(plans ?? []).filter((p) => !p.ownerOrgId).map((p) => (
                <div key={p.plan} style={{ display: "flex", gap: 8, alignItems: "center" }}>
                  <span className="muted" style={{ minWidth: 150 }}>{t("L{level} · {name}", { level: p.plan, name: p.name })}</span>
                  <button className="btn btn-ghost btn-sm" onClick={() => setEditBundle({ id: `def:org:${p.plan}`, title: t("Org default · {name}", { name: p.name }) })}>{t("org default")}</button>
                  <button className="btn btn-ghost btn-sm" onClick={() => setEditBundle({ id: `def:usr:${p.plan}`, title: t("Personal default · {name}", { name: p.name }) })}>{t("personal default")}</button>
                </div>
              ))}
            </div>
          </div>
        </>
      )}

      {editBundle && (
        <BundleEditor
          title={editBundle.title}
          subtitle={t("Seed / default capability bundle. Unchecked = inherit from the parent floor.")}
          load={() => api.getBundle(editBundle.id)}
          save={(b) => api.setBundle(editBundle.id, b)}
          onClose={() => setEditBundle(null)}
        />
      )}
    </>
  );
}
