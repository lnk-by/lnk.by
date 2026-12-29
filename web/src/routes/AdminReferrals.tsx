// Superadmin: the Referral bonus — the formula with its live value check, and every referral.
import { useEffect, useState } from "react";
import { Link, useSearchParams } from "react-router-dom";
import { api } from "../api/client";
import ReferralBonusEditor from "../components/ReferralBonusEditor";
import ReferralAdminList from "../components/ReferralAdminList";
import ReferralContestsAdmin from "../components/ReferralContestsAdmin";
import { CONTEST_ICON } from "../lib/contestText";
import { t } from "../lib/i18n";
import { rich } from "../lib/rich";

export default function AdminReferrals() {
  const [params, setParams] = useSearchParams();
  const tab = params.get("tab") === "referrals" ? "referrals" : params.get("tab") === "contests" ? "contests" : "formula";
  const [allowed, setAllowed] = useState<boolean | null>(null);

  useEffect(() => {
    api.me().then((me) => setAllowed(me.superadmin), () => setAllowed(false));
  }, []);

  if (allowed === false) {
    return <div className="card"><div className="empty">{t("This page is for platform superadmins only.")}</div></div>;
  }
  return (
    <>
      <div className="page-head">
        <div>
          <h1>{t("Referral bonus")}</h1>
          <div className="sub">{t("What a friend who subscribes earns the organization that invited them, and every referral.")}</div>
          <div className="sub">{rich(t("Platform settings for every customer. Your own referral link and invitations are on {page} (avatar menu)."),
            { page: <Link to="/referrals">{t("your Referral bonus page")}</Link> })}</div>
        </div>
      </div>
      <div className="tabs" role="tablist">
        <button role="tab" aria-selected={tab === "formula"} onClick={() => setParams({}, { replace: true })}>{t("Bonus formula")}</button>
        <button role="tab" aria-selected={tab === "referrals"} onClick={() => setParams({ tab: "referrals" }, { replace: true })}>{t("Referrals")}</button>
        <button role="tab" aria-selected={tab === "contests"} onClick={() => setParams({ tab: "contests" }, { replace: true })}><span aria-hidden="true">{CONTEST_ICON}</span> {t("Contests")}</button>
      </div>
      {allowed && (tab === "formula" ? <ReferralBonusEditor /> : tab === "referrals" ? <ReferralAdminList /> : <ReferralContestsAdmin />)}
    </>
  );
}
