import { useCallback, useEffect, useState } from "react";
import { useNavigate } from "react-router-dom";
import { api } from "../api/client";
import { session } from "../lib/session";
import { useSession } from "../lib/useSession";
import type { Plan as PlanType } from "../api/types";

// Ensure the signed-in caller has an active org (create one if they have none).
async function ensureOrg(): Promise<void> {
  if (session.orgId) return;
  const orgs = await api.listOrganizations();
  const org = orgs[0] ?? (await api.createOrganization("My organization"));
  session.setActiveOrg(org.id);
}

function price(p: PlanType): string {
  if (p.priceCents === 0) return "Free";
  const amount = (p.priceCents / 100).toLocaleString(undefined, {
    style: "currency",
    currency: p.currency || "USD",
    minimumFractionDigits: 0,
  });
  return `${amount}/mo`;
}

function cap(n: number, unit: string): string {
  return n < 0 ? `Unlimited ${unit}` : `${n.toLocaleString()} ${unit}`;
}

const STATS_LABEL = ["No analytics", "Total clicks", "Daily analytics", "Hourly + geo analytics"];

export default function Plan() {
  const { isLoggedIn } = useSession();
  const navigate = useNavigate();

  const [plans, setPlans] = useState<PlanType[]>([]);
  const [current, setCurrent] = useState<number | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [switching, setSwitching] = useState<number | null>(null);

  const load = useCallback(async () => {
    setError(null);
    setLoading(true);
    try {
      const list = await api.listPlans();
      setPlans(list);
      if (isLoggedIn) {
        await ensureOrg();
        const ent = await api.entitlements(session.orgId!);
        setCurrent(ent.plan);
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : "Failed to load plans.");
    } finally {
      setLoading(false);
    }
  }, [isLoggedIn]);

  useEffect(() => {
    void load();
  }, [load]);

  async function choose(level: number) {
    if (!isLoggedIn) {
      navigate("/login");
      return;
    }
    setSwitching(level);
    setError(null);
    try {
      await ensureOrg();
      const ent = await api.setPlan(session.orgId!, level);
      setCurrent(ent.plan);
    } catch (e) {
      setError(e instanceof Error ? e.message : "Couldn't switch plan.");
    } finally {
      setSwitching(null);
    }
  }

  return (
    <>
      <div className="page-head">
        <div>
          <h1>Plan</h1>
          <div className="sub">
            Pick the plan that fits. Billing isn’t wired up yet — switch freely for now.
          </div>
        </div>
      </div>

      {error && <div className="err">{error}</div>}

      {loading ? (
        <div className="card">
          <div className="empty">
            <span className="spinner" /> Loading plans…
          </div>
        </div>
      ) : (
        <div className="plan-grid">
          {plans.map((p) => {
            const isCurrent = current === p.plan;
            const isDowngrade = current !== null && p.plan < current;
            return (
              <div key={p.plan} className={"plan-card" + (isCurrent ? " current" : "")}>
                {isCurrent && <span className="plan-tag">Current</span>}
                <div className="plan-name">{p.name}</div>
                <div className="plan-price">{price(p)}</div>
                <ul className="plan-feats">
                  <li>{cap(p.maxShortURLs, "short links")}</li>
                  <li>{cap(p.maxCampaigns, "campaigns")}</li>
                  <li>{cap(p.maxUrlsPerCampaign, "links / campaign")}</li>
                  <li className={p.customKeys ? "" : "off"}>
                    {p.customKeys ? "Custom short codes" : "Random short codes only"}
                  </li>
                  <li>{STATS_LABEL[p.statsLevel] ?? "Analytics"}</li>
                </ul>
                {isCurrent ? (
                  <button className="btn btn-ghost" disabled>
                    Current plan
                  </button>
                ) : (
                  <button
                    className={isDowngrade ? "btn btn-ghost" : "btn btn-primary"}
                    disabled={switching !== null}
                    onClick={() => void choose(p.plan)}
                  >
                    {switching === p.plan ? (
                      <span className="spinner" />
                    ) : isDowngrade ? (
                      "Downgrade"
                    ) : isLoggedIn ? (
                      "Choose"
                    ) : (
                      "Sign in to choose"
                    )}
                  </button>
                )}
              </div>
            );
          })}
        </div>
      )}
    </>
  );
}
