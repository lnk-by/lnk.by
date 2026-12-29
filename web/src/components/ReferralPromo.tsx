// Referral bonus promotion on the plan screens (docs/USAGE.md): built from the real formula, never
// promising what it won't give, hidden while the program is off.
import { useState } from "react";
import { Link } from "react-router-dom";
import type { ReferralTerms } from "../api/types";
import { featureName } from "../lib/bonus";
import { t } from "../lib/i18n";
import { formatMoney } from "../lib/money";
import { ratesSentence, stepSentences } from "../lib/referralText";
import { dismissPromo, hintCurrency, promoDismissed, rewardableNames } from "../lib/usage";
import { BonusIcon } from "./BonusIcon";

/** The Plan screen's promo card: what each paying friend adds, from the formula; dismissible. */
export function ReferralPromoCard({ terms }: { terms: ReferralTerms | null }) {
  const [hidden, setHidden] = useState(promoDismissed);
  if (!terms || !terms.enabled || hidden) return null;
  const cur = hintCurrency(terms);
  const milestones = Object.entries(terms.milestones ?? {}).filter(([, n]) => n > 0).sort((a, b) => a[1] - b[1]);
  if (!cur && milestones.length === 0) return null;
  const min = cur ? terms.minPayment?.[cur] : undefined;
  return (
    <div className="card pad bonus-promo" role="note">
      <BonusIcon />
      <div>
        <h3>{t("Get more for free: invite friends")}</h3>
        {cur && <p>{t("Each friend who subscribes adds {rates}.", { rates: ratesSentence(cur, terms.rates[cur]) })}</p>}
        {milestones.map(([f, n]) => (
          <p key={f}>{t("With {count} active friends: {feature}.", { count: n, feature: featureName(f) })}</p>
        ))}
        {stepSentences(terms).map((line) => <p key={line}>{line}</p>)}
        <p>
          {min !== undefined && min > 0 && cur ? t("Friends paying from {amount} a month count, up to {count} at once.", { amount: formatMoney(min, cur), count: terms.maxReferrals }) : t("Up to {count} friends at once.", { count: terms.maxReferrals })}{" "}
          {t("The bonus stays on any plan.")}
        </p>
        <Link to="/referrals" className="btn btn-primary btn-sm" style={{ marginTop: 6 }}>
          {t("Invite a friend →")}
        </Link>
      </div>
      <button
        type="button"
        className="promo-close"
        aria-label={t("Hide")}
        title={t("Hide")}
        onClick={() => {
          dismissPromo();
          setHidden(true);
        }}
      >
        ✕
      </button>
    </div>
  );
}

/** After a payment: one line pointing to the Referral bonus. */
export function AfterPaymentLine({ terms }: { terms: ReferralTerms | null }) {
  if (!terms || !terms.enabled) return null;
  return (
    <div className="bonus-line">
      <BonusIcon /> {t("Know someone who'd use lnk.by?")} <Link to="/referrals">{t("Invite a friend and get more for free →")}</Link>
    </div>
  );
}

/** The composer: "Or get some of this free: invite friends →" with the rewardable features offered. */
export function ComposerFreeLine({ terms, features }: { terms: ReferralTerms | null; features: string[] }) {
  const names = rewardableNames(terms, features);
  if (names.length === 0) return null;
  return (
    <div className="bonus-line">
      <BonusIcon /> <Link to="/referrals">{t("Or get some of this free: invite friends →")}</Link>
      <div className="muted" style={{ fontSize: 12 }}>{names.join(", ")}</div>
    </div>
  );
}
