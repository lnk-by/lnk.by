import { useEffect, useState } from "react";
import { api } from "../api/client";
import { ensureActiveOrg } from "./org";
import { session } from "./session";

// What the viewer may see in analytics: the active org's plan depth (statsLevel; a superadmin sees
// everything) and whether they are a superadmin (platform-wide scope). `ready` once the active org is
// set, so org-scoped requests carry it. A failed plan lookup fails open: the server gates the data anyway.
// apiUsage: may open the API usage view (the audit pages): a superadmin, or an admin of the active org
// whose plan has an audit view (auditDays != 0), as the server's auditWindow allows. Fails closed: it only
// decides whether a link is shown; only worked out when asked for (withApiUsage), as it costs a request.
// cityStats: the plan shows the Cities breakdown (a superadmin always; fails open like level).
export function useStatsAccess(withApiUsage = false): { ready: boolean; level: number; cityStats: boolean; superadmin: boolean; orgId: string | null; apiUsage: boolean } {
  const [state, setState] = useState({ ready: false, level: 3, cityStats: true, superadmin: false, orgId: null as string | null, apiUsage: false });
  useEffect(() => {
    let alive = true;
    (async () => {
      let superadmin = false;
      let level = 3;
      let cityStats = true;
      let apiUsage = false;
      try {
        await ensureActiveOrg();
        const me = await api.me();
        superadmin = me.superadmin;
        apiUsage = withApiUsage && superadmin;
        if (!superadmin && session.orgId) {
          const ent = await api.entitlements(session.orgId);
          level = ent.statsLevel;
          cityStats = !!ent.cityStats;
          if (withApiUsage && ent.auditDays !== 0) {
            const members = await api.listMembers(session.orgId).catch(() => []);
            apiUsage = members.some((m) => m.customerId === me.userId && m.role === "admin");
          }
        }
      } catch {
        /* keep the defaults */
      }
      if (alive) setState({ ready: true, level, cityStats, superadmin, orgId: session.orgId, apiUsage });
    })();
    return () => {
      alive = false;
    };
  }, [withApiUsage]);
  return state;
}
