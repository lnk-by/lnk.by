// Superadmin: the whole platform's audit log (every organization, sign-ins, system actions) and the
// archived months.
import { AuditArchives } from "../components/AuditLog";
import AuditTabs from "../components/AuditTabs";
import { t } from "../lib/i18n";

export default function AdminAudit() {
  return (
    <>
      <div className="page-head">
        <div>
          <h1>{t("Platform audit log")}</h1>
          <div className="sub">{t("Who did what, when and from where, across the whole platform. Click a row for the details.")}</div>
        </div>
      </div>
      <AuditTabs orgId={null} />
      <div style={{ marginTop: 16 }}>
        <AuditArchives />
      </div>
    </>
  );
}
