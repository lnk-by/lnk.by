import { api } from "../api/client";
import { session } from "./session";
import { t } from "./i18n";

// ensureActiveOrg makes sure the signed-in caller has a VALID active org selected, creating
// one if they have none. It validates the stored org against the caller's actual orgs, so a
// remembered org is kept only if it's still theirs — a stale org from a previous user (which
// would make org-scoped calls 403) is self-corrected rather than trusted.
export async function ensureActiveOrg(): Promise<void> {
  const orgs = await api.listOrganizations();
  if (session.orgId && orgs.some((o) => o.id === session.orgId)) return; // stored org is still ours
  const org = orgs[0] ?? (await api.createOrganization(t("My organization")));
  session.setActiveOrg(org.id);
}
