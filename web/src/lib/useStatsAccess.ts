import { useEffect, useState } from "react";
import { api } from "../api/client";
import { ensureActiveOrg } from "./org";
import { session } from "./session";

// What the viewer may see in analytics: the active org's plan depth (statsLevel; a superadmin sees
// everything) and whether they are a superadmin (platform-wide scope). `ready` once the active org is
// set, so org-scoped requests carry it. A failed plan lookup fails open: the server gates the data anyway.
export function useStatsAccess(): { ready: boolean; level: number; superadmin: boolean; orgId: string | null } {
  const [state, setState] = useState({ ready: false, level: 3, superadmin: false, orgId: null as string | null });
  useEffect(() => {
    let alive = true;
    (async () => {
      let superadmin = false;
      let level = 3;
      try {
        await ensureActiveOrg();
        superadmin = (await api.me()).superadmin;
        if (!superadmin && session.orgId) level = (await api.entitlements(session.orgId)).statsLevel;
      } catch {
        /* keep the defaults */
      }
      if (alive) setState({ ready: true, level, superadmin, orgId: session.orgId });
    })();
    return () => {
      alive = false;
    };
  }, []);
  return state;
}
