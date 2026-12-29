// An organization's audit log, for its admins: who changed what in the active organization, and when.
import AuditTabs from "../components/AuditTabs";
import { AuditArchives } from "../components/AuditLog";
import { useSession } from "../lib/useSession";
import { t } from "../lib/i18n";

export default function OrgAudit() {
  const { orgId } = useSession();
  return (
    <>
      <div className="page-head">
        <div>
          <h1>{t("Audit log")}</h1>
          <div className="sub">{t("Who changed what in this organization, and when. Click a row for the details.")}</div>
        </div>
      </div>
      {orgId ? (
        <>
          <AuditTabs key={orgId} orgId={orgId} />
          <div style={{ marginTop: 16 }}><AuditArchives key={orgId} orgId={orgId} /></div>
        </>
      ) : <div className="empty">{t("Select an organization first.")}</div>}
    </>
  );
}
