import { useCallback, useEffect, useState } from "react";
import { api } from "../api/client";
import { useConfirm } from "../components/Confirm";
import { BundleEditor } from "../components/BundleEditor";
import type { Plan } from "../api/types";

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
};

const NUMS: { key: keyof Plan; label: string }[] = [
  { key: "priceCents", label: "Price (cents)" },
  { key: "maxShortURLs", label: "Max short URLs  (-1 = unlimited)" },
  { key: "maxCampaigns", label: "Max campaigns  (-1 = unlimited)" },
  { key: "maxUrlsPerCampaign", label: "Max URLs per campaign  (-1 = unlimited)" },
  { key: "maxTtlSeconds", label: "Max link lifetime, seconds  (0 = unlimited)" },
  { key: "statsLevel", label: "Stats level  (0–3)" },
  { key: "maxSeats", label: "Max members per organization  (-1 = unlimited)" },
  { key: "maxOwnedOrganizations", label: "Max organizations per user  (-1 = unlimited)" },
  { key: "maxLandingPages", label: "Max landing pages  (-1 = unlimited)" },
  { key: "maxRouters", label: "Max routers  (-1 = unlimited)" },
  { key: "maxBrandProtections", label: "Max brand protections  (-1 = unlimited)" },
  { key: "maxBlockedAttempts", label: "Max flagged URL attempts before auto-block  (-1 = never)" },
  { key: "maxQRCodesPerLink", label: "Max QR codes per short link  (-1 = unlimited)" },
  { key: "statsHistoryDays", label: "Stats history, days  (-1 = unlimited)" },
];

const FLAGS: { key: keyof Plan; label: string }[] = [
  { key: "customKeys", label: "Custom short codes" },
  { key: "smartRouting", label: "Smart routing (conditions / transparent)" },
  { key: "customQR", label: "Branded QR (logo)" },
  { key: "formRelay", label: "Form relay (forward to external URL)" },
  { key: "brandProtection", label: "Brand protection" },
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
        <span>Level</span>
        <input
          type="number"
          value={value.plan}
          disabled={lockLevel}
          onChange={(e) => set("plan", Number(e.target.value))}
        />
      </label>
      <label className="af">
        <span>Name</span>
        <input type="text" value={value.name} onChange={(e) => set("name", e.target.value)} />
      </label>
      <label className="af">
        <span>Currency</span>
        <input
          type="text"
          value={value.currency}
          maxLength={3}
          onChange={(e) => set("currency", e.target.value.toUpperCase())}
        />
      </label>
      {NUMS.map((f) => (
        <label className="af" key={f.key}>
          <span>{f.label}</span>
          <input
            type="number"
            value={value[f.key] as number}
            onChange={(e) => set(f.key, Number(e.target.value))}
          />
        </label>
      ))}
      {FLAGS.map((f) => (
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
      setErr(e instanceof Error ? e.message : "Save failed.");
    } finally {
      setBusy(null);
    }
  }

  async function del() {
    const ok = await confirm({
      title: "Delete plan tier?",
      body: `The "${initial.name}" tier (level ${initial.plan}) will be removed from the catalog.`,
      confirmLabel: "Delete",
      danger: true,
    });
    if (!ok) return;
    setBusy("del");
    setErr(null);
    try {
      await api.deletePlan(initial.plan);
      onDeleted(initial.plan);
    } catch (e) {
      setErr(e instanceof Error ? e.message : "Delete failed.");
    } finally {
      setBusy(null);
    }
  }

  return (
    <div className="card admin-card">
      <div className="admin-card-head">
        <strong>
          Level {initial.plan} — {initial.name}
        </strong>
      </div>
      <PlanFields value={p} onChange={setP} lockLevel />
      {err && <div className="err">{err}</div>}
      <div className="admin-actions">
        <button className="btn btn-primary btn-sm" disabled={busy !== null} onClick={() => void save()}>
          {busy === "save" ? <span className="spinner" /> : "Save"}
        </button>
        <button className="btn btn-ghost btn-sm" disabled={busy !== null} onClick={() => void del()}>
          {busy === "del" ? <span className="spinner" /> : "Delete"}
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
      setError(e instanceof Error ? e.message : "Failed to load.");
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
      setError(e instanceof Error ? e.message : "Create failed.");
    } finally {
      setAddBusy(false);
    }
  }

  if (forbidden) {
    return (
      <div className="card">
        <div className="empty">This page is for platform superadmins only.</div>
      </div>
    );
  }

  return (
    <>
      <div className="page-head">
        <div>
          <h1>Plan catalog</h1>
          <div className="sub">Define the tiers customers can choose. Changes take effect immediately.</div>
        </div>
      </div>

      {error && <div className="err">{error}</div>}

      {plans === null ? (
        <div className="card">
          <div className="empty">
            <span className="spinner" /> Loading…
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
              <strong>Add a tier</strong>
            </div>
            <PlanFields value={adding} onChange={setAdding} lockLevel={false} />
            <div className="admin-actions">
              <button className="btn btn-primary btn-sm" disabled={addBusy} onClick={() => void add()}>
                {addBusy ? <span className="spinner" /> : "Create tier"}
              </button>
            </div>
          </div>

          <div className="card admin-card">
            <div className="admin-card-head">
              <strong>Capability defaults &amp; floors</strong>
            </div>
            <div className="sub" style={{ marginBottom: 10 }}>
              The seed bundles the whole tree inherits from. <strong>root</strong> is the absolute floor; <strong>anonymous</strong> is the logged-out floor; each tier’s <em>org</em> and <em>personal</em> defaults are what an organization vs. a solo user on that tier receives. (The per-tier numbers above write these too; edit here to set an org/personal default that differs.)
            </div>
            <div style={{ display: "flex", flexWrap: "wrap", gap: 8, alignItems: "center" }}>
              <button className="btn btn-ghost btn-sm" onClick={() => setEditBundle({ id: "root", title: "Floor · root" })}>Floor (root)</button>
              <button className="btn btn-ghost btn-sm" onClick={() => setEditBundle({ id: "anonymous", title: "Anonymous floor" })}>Anonymous</button>
            </div>
            <div style={{ marginTop: 10, display: "flex", flexDirection: "column", gap: 6 }}>
              {(plans ?? []).map((p) => (
                <div key={p.plan} style={{ display: "flex", gap: 8, alignItems: "center" }}>
                  <span className="muted" style={{ minWidth: 150 }}>L{p.plan} · {p.name}</span>
                  <button className="btn btn-ghost btn-sm" onClick={() => setEditBundle({ id: `def:org:${p.plan}`, title: `Org default · ${p.name}` })}>org default</button>
                  <button className="btn btn-ghost btn-sm" onClick={() => setEditBundle({ id: `def:usr:${p.plan}`, title: `Personal default · ${p.name}` })}>personal default</button>
                </div>
              ))}
            </div>
          </div>
        </>
      )}

      {editBundle && (
        <BundleEditor
          title={editBundle.title}
          subtitle="Seed / default capability bundle. Unchecked = inherit from the parent floor."
          load={() => api.getBundle(editBundle.id)}
          save={(b) => api.setBundle(editBundle.id, b)}
          onClose={() => setEditBundle(null)}
        />
      )}
    </>
  );
}
