// Loads what the usage meters need for the active organization: its usage, the referral terms (what the
// formula rewards) and the organization's name. Meters are an extra: a failure leaves them out rather than
// breaking the page.
import { useCallback, useEffect, useState } from "react";
import { api } from "../api/client";
import type { OrgUsage, ReferralTerms } from "../api/types";
import { ensureActiveOrg } from "./org";
import { session } from "./session";
import { useSession } from "./useSession";

const TTL = 60_000;
const termsCache = new Map<string, { at: number; p: Promise<ReferralTerms | null> }>();
const nameCache = new Map<string, { at: number; p: Promise<string> }>();

function cached<T>(m: Map<string, { at: number; p: Promise<T> }>, key: string, load: () => Promise<T>): Promise<T> {
  const hit = m.get(key);
  if (hit && Date.now() - hit.at < TTL) return hit.p;
  const p = load();
  m.set(key, { at: Date.now(), p });
  return p;
}

/** The referral terms for an organization (cached a minute); null when they can't be read. */
export const referralTermsFor = (org: string): Promise<ReferralTerms | null> =>
  cached(termsCache, org, () => api.referralTerms(org).catch(() => null));

const orgNameOf = (org: string): Promise<string> =>
  cached(nameCache, org, () =>
    api.listOrganizations().then((l) => l.find((o) => o.id === org)?.name ?? "", () => ""),
  );

export interface UsageState {
  usage: OrgUsage | null;
  terms: ReferralTerms | null;
  orgName: string;
  reload: () => void;
}

/** Usage of the active organization; campaign adds "links in this campaign". */
export function useUsage(campaign?: string): UsageState {
  const { isLoggedIn, orgId } = useSession();
  const [usage, setUsage] = useState<OrgUsage | null>(null);
  const [terms, setTerms] = useState<ReferralTerms | null>(null);
  const [orgName, setOrgName] = useState("");
  const [tick, setTick] = useState(0);

  useEffect(() => {
    if (!isLoggedIn) return;
    let live = true;
    void (async () => {
      try {
        await ensureActiveOrg();
        const org = session.orgId;
        if (!org) return;
        // a stale campaign (another organization's, deleted) must not take the organization's meters away
        const usageOf = campaign ? api.orgUsage(org, campaign).catch(() => api.orgUsage(org)) : api.orgUsage(org);
        const [u, tm, name] = await Promise.all([usageOf, referralTermsFor(org), orgNameOf(org)]);
        if (!live) return;
        setUsage(u);
        setTerms(tm);
        setOrgName(name);
      } catch {
        if (live) setUsage(null);
      }
    })();
    return () => {
      live = false;
    };
  }, [isLoggedIn, orgId, campaign, tick]);

  const reload = useCallback(() => setTick((n) => n + 1), []);
  return { usage, terms, orgName, reload };
}

const adminCache = new Map<string, { at: number; p: Promise<boolean> }>();

export interface BonusContext {
  /** loaded (until then callers show plain Upgrade, as before) */
  ready: boolean;
  isAdmin: boolean;
  terms: ReferralTerms | null;
  orgName: string;
}

/**
 * What a locked feature or a refused create needs: whether the caller admins the active organization, the
 * referral terms and the organization's name — cached, so several locked sections on a page cost one call.
 */
export function useBonusContext(): BonusContext {
  const { isLoggedIn, orgId } = useSession();
  const [ctx, setCtx] = useState<BonusContext>({ ready: false, isAdmin: false, terms: null, orgName: "" });
  useEffect(() => {
    if (!isLoggedIn || !orgId) return;
    let live = true;
    const admin = cached(adminCache, orgId, () => api.orgUsage(orgId).then((u) => u.isAdmin, () => false));
    void Promise.all([admin, referralTermsFor(orgId), orgNameOf(orgId)]).then(([isAdmin, terms, orgName]) => {
      if (live) setCtx({ ready: true, isAdmin, terms, orgName });
    });
    return () => {
      live = false;
    };
  }, [isLoggedIn, orgId]);
  return ctx;
}
