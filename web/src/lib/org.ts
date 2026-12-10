import { api } from "../api/client";
import { session } from "./session";

// ensureActiveOrg makes sure the signed-in caller has an active org selected, creating one
// if they have none. Org-scoped endpoints need it (X-Org-Id).
export async function ensureActiveOrg(): Promise<void> {
  if (session.orgId) return;
  const orgs = await api.listOrganizations();
  const org = orgs[0] ?? (await api.createOrganization("My organization"));
  session.setActiveOrg(org.id);
}
