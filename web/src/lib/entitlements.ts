import { api } from "../api/client";
import { ensureActiveOrg } from "./org";
import { session } from "./session";
import type { Entitlements } from "../api/types";

// Load the active org's entitlements (ensuring an org exists first). Returns null when the
// caller has no org (e.g. a guest) — callers then treat the UI as the locked-down default.
export async function loadEntitlements(): Promise<Entitlements | null> {
  await ensureActiveOrg();
  if (!session.orgId) return null;
  return api.entitlements(session.orgId);
}
