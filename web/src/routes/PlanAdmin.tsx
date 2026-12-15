import { useCallback, useEffect, useState } from "react";
import { api } from "../api/client";
import { useConfirm } from "../components/Confirm";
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
};

const NUMS: { key: keyof Plan; label: string }[] = [
  { key: "priceCents", label: "Price (cents)" },
  { key: "maxShortURLs", label: "Max URLs  (-1 = ∞)" },
  { key: "maxCampaigns", label: "Max campaigns  (-1 = ∞)" },
  { key: "maxUrlsPerCampaign", label: "URLs / campaign  (-1 = ∞)" },
  { key: "maxTtlSeconds", label: "Max TTL sec  (0 = ∞)" },
  { key: "statsLevel", label: "Stats level  (0–3)" },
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
      <label className="af af-check">
        <input
          type="checkbox"
          checked={value.customKeys}
          onChange={(e) => set("customKeys", e.target.checked)}
        />
        <span>Custom short codes</span>
      </label>
      <label className="af af-check">
        <input
          type="checkbox"
          checked={value.smartRouting}
          onChange={(e) => set("smartRouting", e.target.checked)}
        />
        <span>Smart routing (conditions / transparent)</span>
      </label>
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
        </>
      )}
    </>
  );
}
