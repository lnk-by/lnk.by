// The plan composer (docs/BILLING.md, "Custom plans"): one option per feature, the running price, and a
// note when a plan for everyone gives as much for less. /plan/compose starts from the free options;
// ?from=N starts from plan N's limits (Customize); ?edit=N changes the organization's own plan N.
import { useEffect, useMemo, useState } from "react";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { api } from "../api/client";
import { useSession } from "../lib/useSession";
import { BillingControls, QuoteDialog, TestBadge } from "../components/BillingQuote";
import { featureName } from "../components/BillingAdmin";
import type { BillingCatalog, BillingPeriod, BillingPreview, Choices, FeatureInfo, FeatureOption, PaymentChoice, PlanComposition } from "../api/types";
import { fmtNum, t } from "../lib/i18n";
import { formatMoney } from "../lib/money";
import { checkoutChoice, ensureOrg, perPeriod, statsLabel } from "../lib/plans";
import { ComposerFreeLine } from "../components/ReferralPromo";
import { useBonusContext } from "../lib/useUsage";

const errMsg = (e: unknown, fallback: string) => (e instanceof Error ? e.message : fallback);

// Customer-facing names: the Plan catalog's names, except where those are technical.
function composerFeatureName(f: string): string {
  switch (f) {
    case "max_ttl_seconds":
      return t("Link lifetime");
    case "stats_level":
      return t("Analytics");
    case "stats_history_days":
      return t("Stats history");
    default:
      return featureName(f);
  }
}

// An option's value as text in the UI language.
function optionText(info: FeatureInfo, o: FeatureOption): string {
  const v = o.value;
  switch (info.kind) {
    case "bool":
      return v === "true" ? t("On") : t("Off");
    case "level":
      return info.feature === "stats_level" ? statsLabel(Number(v)) : (o.label ?? v);
    case "ttl": {
      const n = Number(v);
      if (n === 0) return t("Unlimited");
      return n % 86400 === 0 ? t("{count} days", { count: n / 86400 }) : t("{seconds} s", { seconds: n });
    }
    case "days":
      return t("every {count} days", { count: Number(v) });
    case "minutes":
      return t("every {count} min", { count: Number(v) });
    case "ttls":
      return v
        .split(",")
        .map((x) => (x === "never" ? t("never") : x))
        .join(", ");
    default: {
      const n = Number(v);
      if (n < 0) return t("Unlimited");
      return info.feature === "stats_history_days" ? t("{count} days", { count: n }) : fmtNum(n);
    }
  }
}

function freeChoices(features: FeatureInfo[]): Choices {
  return Object.fromEntries(features.filter((f) => f.options.length > 0).map((f) => [f.feature, f.freeValue]));
}

function FeatureRow({
  info,
  value,
  currency,
  onChange,
}: {
  info: FeatureInfo;
  value: string;
  currency: string;
  onChange: (v: string) => void;
}) {
  const price = (o: FeatureOption) => {
    const m = o.prices[currency];
    if (m === undefined) return t("no price");
    return m === 0 ? t("Included") : t("+{price}/mo", { price: formatMoney(m, currency) });
  };
  const id = `feat-${info.feature}`;
  return (
    <div className="composer-row">
      <label className="composer-name" htmlFor={id}>
        {composerFeatureName(info.feature)}
      </label>
      {info.options.length <= 4 ? (
        <div className="seg composer-seg" role="group" aria-label={composerFeatureName(info.feature)} id={id}>
          {info.options.map((o) => (
            <button key={o.value} type="button" aria-pressed={o.value === value} onClick={() => onChange(o.value)}>
              <span>{optionText(info, o)}</span>
              <small>{price(o)}</small>
            </button>
          ))}
        </div>
      ) : (
        <select id={id} value={value} onChange={(e) => onChange(e.target.value)}>
          {info.options.map((o) => (
            <option key={o.value} value={o.value}>
              {optionText(info, o)} · {price(o)}
            </option>
          ))}
        </select>
      )}
    </div>
  );
}

export default function PlanComposer() {
  const { isLoggedIn } = useSession();
  const navigate = useNavigate();
  const [params] = useSearchParams();
  const fromParam = params.get("from");
  const editParam = params.get("edit");
  const source = editParam ?? fromParam;

  const [catalog, setCatalog] = useState<BillingCatalog | null>(null);
  const [features, setFeatures] = useState<FeatureInfo[] | null>(null);
  const [base, setBase] = useState<PlanComposition | null>(null);
  const [isAdmin, setIsAdmin] = useState(true);
  const [inUse, setInUse] = useState<number[]>([]); // the organization's current and scheduled plans
  const [choices, setChoices] = useState<Choices>({});
  const [name, setName] = useState("");
  const [currency, setCurrency] = useState<string | undefined>(undefined);
  const [period, setPeriod] = useState<BillingPeriod>("month");
  const [live, setLive] = useState<BillingPreview | null>(null);
  const [pricing, setPricing] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [preview, setPreview] = useState<BillingPreview | null>(null);
  const [busy, setBusy] = useState<null | "save" | "choose" | "pay">(null);
  const bonus = useBonusContext(); // the referral terms: what a friend could give for free

  // the catalog (currencies, the annual discount, the provider)
  useEffect(() => {
    let stop = false;
    (async () => {
      try {
        if (isLoggedIn) await ensureOrg();
        const cat = await api.billingCatalog(currency);
        if (!stop) setCatalog(cat);
      } catch (e) {
        if (!stop) setError(errMsg(e, t("Failed to load plans.")));
      }
    })();
    return () => {
      stop = true;
    };
  }, [isLoggedIn, currency]);

  // the features, the plan to start from, and whether the caller may save
  useEffect(() => {
    let stop = false;
    (async () => {
      try {
        if (isLoggedIn) await ensureOrg();
        const [fs, comp, st] = await Promise.all([
          api.listFeatures(),
          source !== null ? api.planCompositionOf(Number(source)) : Promise.resolve(null),
          isLoggedIn ? api.billingState() : Promise.resolve(null),
        ]);
        if (stop) return;
        setFeatures(fs);
        setBase(comp);
        setIsAdmin(st === null || st.subscription !== undefined);
        setInUse(st ? [st.plan, ...(st.subscription?.pendingPlan != null ? [st.subscription.pendingPlan] : [])] : []);
        setChoices({ ...freeChoices(fs), ...(comp?.choices ?? {}) });
        setName(comp && editParam !== null && comp.editable ? comp.name : "");
        if (st?.subscription && (st.subscription.status === "active" || st.subscription.status === "past_due")) {
          setPeriod(st.subscription.period);
        }
      } catch (e) {
        if (!stop) setError(errMsg(e, t("Failed to load.")));
      }
    })();
    return () => {
      stop = true;
    };
  }, [isLoggedIn, source, editParam]);

  const editing = editParam !== null && base?.editable === true;
  const cur = catalog?.currency ?? "USD";
  const test = catalog?.provider?.test ?? false;
  const offered = useMemo(() => (features ?? []).filter((f) => f.options.length > 0), [features]);

  // the running price (debounced)
  const key = JSON.stringify([choices, cur, period]);
  useEffect(() => {
    if (offered.length === 0 || Object.keys(choices).length === 0) return;
    let stop = false;
    setPricing(true);
    const timer = window.setTimeout(async () => {
      try {
        const pv = await api.billingQuoteComposition(choices, "", cur, period);
        if (!stop) {
          setLive(pv);
          setError(null);
        }
      } catch (e) {
        if (!stop) setError(errMsg(e, t("Couldn't price this plan.")));
      } finally {
        if (!stop) setPricing(false);
      }
    }, 250);
    return () => {
      stop = true;
      window.clearTimeout(timer);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key, offered.length]);

  async function save(andChoose: boolean) {
    if (!isLoggedIn) {
      navigate("/login");
      return;
    }
    setBusy(andChoose ? "choose" : "save");
    setError(null);
    setNotice(null);
    try {
      const saved = editing ? await api.updateComposedPlan(base!.plan, name, choices) : await api.saveComposedPlan(name, choices);
      if (!andChoose) {
        navigate("/plan?notice=saved");
        return;
      }
      if (saved.versioned) {
        setNotice(t("Your current plan is in use, so the changes were saved as a new version. Confirm to switch to it."));
      }
      // from now on, editing changes the saved plan
      setBase({ plan: saved.plan.plan, name: saved.plan.name, choices, inexact: [], editable: true });
      navigate(`/plan/compose?edit=${saved.plan.plan}`, { replace: true });
      setPreview(await api.billingQuote(saved.plan.plan, cur, period));
    } catch (e) {
      setError(errMsg(e, t("Save failed.")));
    } finally {
      setBusy(null);
    }
  }

  async function chooseInstead(plan: number) {
    if (!isLoggedIn) {
      navigate("/login");
      return;
    }
    setError(null);
    try {
      setPreview(await api.billingQuote(plan, cur, period));
    } catch (e) {
      setError(errMsg(e, t("Couldn't price this plan.")));
    }
  }

  async function checkout(pay?: PaymentChoice) {
    if (!preview) return;
    setBusy("pay");
    setError(null);
    try {
      const note = await checkoutChoice(preview, navigate, pay);
      setPreview(null);
      if (note !== null) navigate(`/plan?notice=${encodeURIComponent(note)}`);
    } catch (e) {
      setPreview(null);
      setError(errMsg(e, t("Couldn't switch plan.")));
    } finally {
      setBusy(null);
    }
  }

  const quote = live?.quote;
  const cheaper = live?.cheaper ?? [];
  const title = editing ? t("Edit {name}", { name: base!.name }) : t("Build your own plan");

  return (
    <>
      <div className="page-head">
        <div>
          <h1>
            {title} {test && <TestBadge />}
          </h1>
          <div className="sub">
            <Link to="/plan">{t("← All plans")}</Link>
            {" · "}
            {t("Pick one option per feature. The price is the sum of the options.")}
          </div>
        </div>
        {catalog && <BillingControls catalog={catalog} period={period} onPeriod={setPeriod} onCurrency={setCurrency} />}
      </div>

      {error && <div className="err">{error}</div>}
      {notice && <div className="ok-note">{notice}</div>}
      {base && !editing && (
        <div className="muted" style={{ marginBottom: 12 }}>
          {t("Starting from the limits of {name}.", { name: base.name })}
          {base.inexact.length > 0 &&
            " " +
              t("No option matches these exactly, so the largest is chosen: {features}.", {
                features: base.inexact.map(composerFeatureName).join(", "),
              })}
        </div>
      )}

      {!features ? (
        <div className="card">
          <div className="empty">
            <span className="spinner" /> {t("Loading…")}
          </div>
        </div>
      ) : (
        <div className="composer">
          <div className="card pad composer-features">
            {offered.map((f) => (
              <FeatureRow
                key={f.feature}
                info={f}
                value={choices[f.feature] ?? f.freeValue}
                currency={cur}
                onChange={(v) => setChoices((c) => ({ ...c, [f.feature]: v }))}
              />
            ))}
          </div>

          <div className="card pad composer-summary">
            <label className="af">
              <span>{t("Plan name")}</span>
              <input type="text" value={name} maxLength={64} placeholder={t("Custom plan")} onChange={(e) => setName(e.target.value)} />
            </label>
            <div className="composer-total">
              {quote ? (
                quote.amountMinor === 0 ? (
                  t("Free")
                ) : (
                  perPeriod(quote.amountMinor, quote.currency, quote.period)
                )
              ) : (
                <span className="spinner" />
              )}
              {pricing && quote && <span className="spinner" style={{ marginInlineStart: 8 }} />}
            </div>
            {quote && quote.period === "year" && quote.listMinor < quote.monthlyMinor * 12 && (
              <div className="plan-price-note">{t("instead of {price}", { price: formatMoney(quote.monthlyMinor * 12, quote.currency) })}</div>
            )}
            <ComposerFreeLine terms={bonus.terms} features={offered.map((f) => f.feature)} />

            {cheaper.length > 0 && (
              <div className="composer-cheaper">
                <strong>{t("A standard plan with these limits costs less")}</strong>
                {cheaper.slice(0, 2).map((p) => (
                  <div key={p.plan} className="composer-cheaper-row">
                    <span>
                      {p.name} · {p.monthlyMinor === 0 ? t("Free") : perPeriod(p.monthlyMinor, cur, "month")}
                    </span>
                    <button type="button" className="btn btn-ghost btn-sm" onClick={() => void chooseInstead(p.plan)}>
                      {t("Choose {name}", { name: p.name })}
                    </button>
                  </div>
                ))}
              </div>
            )}

            {!isAdmin && <div className="muted">{t("Only organization admins can save plans.")}</div>}
            <div className="composer-actions">
              <button className="btn btn-primary" disabled={busy !== null || !isAdmin || !quote} onClick={() => void save(true)}>
                {busy === "choose" ? <span className="spinner" /> : isLoggedIn ? t("Save and choose") : t("Sign in to save")}
              </button>
              {isLoggedIn && (
                <button className="btn btn-ghost" disabled={busy !== null || !isAdmin || !quote} onClick={() => void save(false)}>
                  {busy === "save" ? <span className="spinner" /> : editing ? t("Save changes") : t("Save for later")}
                </button>
              )}
            </div>
            {editing && inUse.includes(base!.plan) && <div className="muted composer-hint">{t("While your plan is in use, saving makes a new version; you keep the current one until you switch.")}</div>}
          </div>
        </div>
      )}

      {preview && (
        <QuoteDialog
          preview={preview}
          test={test}
          busy={busy === "pay"}
          onConfirm={(pay) => void checkout(pay)}
          onClose={() => busy !== "pay" && setPreview(null)}
        />
      )}
    </>
  );
}
