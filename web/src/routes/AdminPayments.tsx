// Superadmin: the Payments screen (the billing manager) — every payment across organizations (?org=<id or
// name> filters it; the Organizations screen's "Payments" button opens it for one organization, with its
// subscription on top). The old path /admin/billing redirects here.
import { useEffect, useState } from "react";
import { Link, useSearchParams } from "react-router-dom";
import { api } from "../api/client";
import BillingManager from "../components/BillingManager";
import { t } from "../lib/i18n";

export default function AdminPayments() {
  const [params] = useSearchParams();
  const org = params.get("org") ?? "";
  const [allowed, setAllowed] = useState<boolean | null>(null);
  const [orgName, setOrgName] = useState<string | undefined>(undefined);

  useEffect(() => {
    api.me().then((me) => setAllowed(me.superadmin), () => setAllowed(false));
  }, []);
  useEffect(() => {
    setOrgName(undefined);
    if (!org || allowed !== true) return;
    api.listAdminOrgs().then((list) => setOrgName(list.find((o) => o.id === org)?.name), () => undefined);
  }, [org, allowed]);

  if (allowed === false) {
    return <div className="card"><div className="empty">{t("This page is for platform superadmins only.")}</div></div>;
  }
  return (
    <>
      <div className="page-head">
        <div>
          <h1>{t("Payments")}</h1>
          <div className="sub">
            {t("Every payment by every organization: filter, sort, export. Click a row for the details.")}
            {org && <> · <Link to="/admin/payments">{t("All organizations")}</Link></>}
          </div>
        </div>
      </div>
      {allowed && <BillingManager initialOrg={org} orgName={orgName} />}
    </>
  );
}
