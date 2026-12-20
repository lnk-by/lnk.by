import { useEffect, useState } from "react";
import { Link, useLocation } from "react-router-dom";
import { api } from "../api/client";
import { session } from "../lib/session";
import type { BillingState } from "../api/types";
import { fmtDate, t } from "../lib/i18n";

// Shown on every screen while the active organization's last renewal payment failed (past due).
export function PastDueBanner() {
  const [state, setState] = useState<BillingState | null>(null);
  const { pathname } = useLocation();
  useEffect(() => {
    if (!session.orgId) return;
    api.billingState().then(setState).catch(() => {});
  }, [pathname]);
  if (state?.status !== "past_due") return null;
  const retry = state.subscription?.nextRetryAt;
  return (
    <div className="banner" role="alert">
      <div className="ico" aria-hidden="true">!</div>
      <div>
        <h3>{t("The last payment for {plan} failed", { plan: state.planName })}</h3>
        <p>
          {retry
            ? t("We’ll try again on {date}. If the payments keep failing, the organization moves to the Free plan; nothing is deleted.", { date: fmtDate(retry) })
            : t("We’ll try again soon. If the payments keep failing, the organization moves to the Free plan; nothing is deleted.")}
        </p>
      </div>
      <Link className="btn btn-primary btn-sm cta" to="/plan">
        {t("Open plan")}
      </Link>
    </div>
  );
}
