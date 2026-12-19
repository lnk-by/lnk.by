import { useCallback, useEffect, useState } from "react";
import { useNavigate } from "react-router-dom";
import { api } from "../api/client";
import { session } from "../lib/session";
import { useSession } from "../lib/useSession";
import type { Plan as PlanType } from "../api/types";
import { fmtNum, t } from "../lib/i18n";

// Ensure the signed-in caller has an active org (create one if they have none).
async function ensureOrg(): Promise<void> {
  if (session.orgId) return;
  const orgs = await api.listOrganizations();
  const org = orgs[0] ?? (await api.createOrganization(t("My organization")));
  session.setActiveOrg(org.id);
}

function price(p: PlanType): string {
  if (p.priceCents === 0) return t("Free");
  const amount = fmtNum(p.priceCents / 100, {
    style: "currency",
    currency: p.currency || "USD",
    minimumFractionDigits: 0,
  });
  return t("{price}/mo", { price: amount });
}

function statsLabel(level: number): string {
  switch (level) {
    case 0:
      return t("No analytics");
    case 1:
      return t("Total clicks");
    case 2:
      return t("Daily analytics");
    case 3:
      return t("Hourly + geo analytics");
    default:
      return t("Analytics");
  }
}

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
      setError(e instanceof Error ? e.message : t("Failed to load plans."));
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
      setError(e instanceof Error ? e.message : t("Couldn't switch plan."));
    } finally {
      setSwitching(null);
    }
  }

  return (
    <>
      <div className="page-head">
        <div>
          <h1>{t("Plan")}</h1>
          <div className="sub">
            {t("Pick the plan that fits. Billing isn’t wired up yet — switch freely for now.")}
          </div>
        </div>
      </div>

      {error && <div className="err">{error}</div>}

      {loading ? (
        <div className="card">
          <div className="empty">
            <span className="spinner" /> {t("Loading plans…")}
          </div>
        </div>
      ) : (
        <div className="plan-grid">
          {plans.map((p) => {
            const isCurrent = current === p.plan;
            const isDowngrade = current !== null && p.plan < current;
            return (
              <div key={p.plan} className={"plan-card" + (isCurrent ? " current" : "")}>
                {isCurrent && <span className="plan-tag">{t("Current")}</span>}
                <div className="plan-name">{p.name}</div>
                <div className="plan-price">{price(p)}</div>
                <ul className="plan-feats">
                  <li>{p.maxShortURLs < 0 ? t("Unlimited short links") : t("{count} short links", { count: p.maxShortURLs })}</li>
                  <li>{p.maxCampaigns < 0 ? t("Unlimited campaigns") : t("{count} campaigns", { count: p.maxCampaigns })}</li>
                  <li>{p.maxUrlsPerCampaign < 0 ? t("Unlimited links / campaign") : t("{count} links / campaign", { count: p.maxUrlsPerCampaign })}</li>
                  <li className={p.customKeys ? "" : "off"}>
                    {p.customKeys ? t("Custom short codes") : t("Random short codes only")}
                  </li>
                  <li>{statsLabel(p.statsLevel)}</li>
                </ul>
                {isCurrent ? (
                  <button className="btn btn-ghost" disabled>
                    {t("Current plan")}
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
                      t("Downgrade")
                    ) : isLoggedIn ? (
                      t("Choose")
                    ) : (
                      t("Sign in to choose")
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
