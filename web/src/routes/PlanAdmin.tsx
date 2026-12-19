import { useCallback, useEffect, useState } from "react";
import { api } from "../api/client";
import { useConfirm } from "../components/Confirm";
import { BundleEditor } from "../components/BundleEditor";
import type { Plan } from "../api/types";
import { t } from "../lib/i18n";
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
  maxApiTokens: 0,
  apiTokenTtls: "30d,90d,365d",
};

// Functions, not module constants: the labels are translated in the current UI language.
const nums = (): { key: keyof Plan; label: string }[] => [
  { key: "priceCents", label: t("Price (cents)") },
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
];

const flags = (): { key: keyof Plan; label: string }[] => [
  { key: "customKeys", label: t("Custom short codes") },
  { key: "smartRouting", label: t("Smart routing (conditions / transparent)") },
  { key: "customQR", label: t("Branded QR (logo)") },
  { key: "formRelay", label: t("Form relay (forward to external URL)") },
  { key: "brandProtection", label: t("Brand protection") },
  { key: "customQRRefs", label: t("Custom QR refs") },
  { key: "qrStats", label: t("QR statistics") },
];

function PlanFields({
  value,
  onChange,
  lockLevel,
}: {
  value: Plan;
  onChange: (p: Plan) => void;
  lockLevel: boolean;
}) {
  const set = (k: keyof Plan, v: number | string | boolean) => onChange({ ...value, [k]: v });
  return (
    <div className="admin-fields">
      <label className="af">
        <span>{t("Level")}</span>
        <input
          type="number"
          value={value.plan}
          disabled={lockLevel}
          onChange={(e) => set("plan", Number(e.target.value))}
        />
      </label>
      <label className="af">
        <span>{t("Name")}</span>
        <input type="text" value={value.name} onChange={(e) => set("name", e.target.value)} />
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
  onSaved,
  onDeleted,
}: {
  initial: Plan;
  onSaved: (p: Plan) => void;
  onDeleted: (level: number) => void;
}) {
  const confirm = useConfirm();
  const [p, setP] = useState<Plan>(initial);
  const [busy, setBusy] = useState<null | "save" | "del">(null);
  const [err, setErr] = useState<string | null>(null);

  async function save() {
    setBusy("save");
    setErr(null);
    try {
      onSaved(await api.updatePlan(initial.plan, p));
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
    </div>
  );
}

export default function PlanAdmin() {
  const [plans, setPlans] = useState<Plan[] | null>(null);
  const [forbidden, setForbidden] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [adding, setAdding] = useState<Plan>({ ...EMPTY });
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
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Failed to load."));
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  async function add() {
    setAddBusy(true);
    setError(null);
    try {
      await api.createPlan(adding);
      setAdding({ ...EMPTY });
      setPlans(await api.listPlans());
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

      {plans === null ? (
        <div className="card">
          <div className="empty">
            <span className="spinner" /> {t("Loading…")}
          </div>
        </div>
      ) : (
        <>
          {plans.map((p) => (
            <PlanCard
              key={p.plan}
              initial={p}
              onSaved={(u) => setPlans((cur) => (cur ?? []).map((x) => (x.plan === u.plan ? u : x)))}
              onDeleted={(level) => setPlans((cur) => (cur ?? []).filter((x) => x.plan !== level))}
            />
          ))}

          <div className="card admin-card">
            <div className="admin-card-head">
              <strong>{t("Add a tier")}</strong>
            </div>
            <PlanFields value={adding} onChange={setAdding} lockLevel={false} />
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
              {(plans ?? []).map((p) => (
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
