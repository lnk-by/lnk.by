// Where a visitor came from, kept between the /join page and the first signed-in screen, so the new
// account can be linked to the invitation or referral link (POST /referrals/claim). Pure: the storage
// and the clock are parameters, so the rules are testable.
//
// Rules: an invitation (?invite=) beats a referral link (?ref=) — a later ?ref= never replaces a fresh
// invitation, a later ?invite= replaces anything. Both are kept for REFERRAL_TTL_MS (30 days) from when
// they were seen; an older one is dropped when read.

export const REFERRAL_KEY = "lnkby.referral";
export const REFERRAL_TTL_MS = 30 * 24 * 3600 * 1000;

export interface KeyValueStore {
  getItem(key: string): string | null;
  setItem(key: string, value: string): void;
  removeItem(key: string): void;
}

interface Stored {
  invite?: string;
  ref?: string;
  at: number; // when it was seen, ms since the epoch
}

export type PendingClaim = { invite: string } | { ref: string };

function read(store: KeyValueStore): Stored | null {
  try {
    const raw = store.getItem(REFERRAL_KEY);
    if (!raw) return null;
    const v = JSON.parse(raw) as Stored;
    if (typeof v !== "object" || v === null || typeof v.at !== "number") return null;
    if (!v.invite && !v.ref) return null;
    return v;
  } catch {
    return null;
  }
}

const fresh = (v: Stored, now: number) => now - v.at >= 0 && now - v.at < REFERRAL_TTL_MS;

/** Remember what the /join URL carried (?invite= / ?ref=). Empty values are ignored. */
export function rememberReferral(
  params: { invite?: string | null; ref?: string | null },
  now: number = Date.now(),
  store: KeyValueStore = localStorage,
): void {
  const invite = params.invite?.trim();
  const ref = params.ref?.trim();
  if (invite) {
    store.setItem(REFERRAL_KEY, JSON.stringify({ invite, at: now } satisfies Stored));
    return;
  }
  if (!ref) return;
  const cur = read(store);
  if (cur?.invite && fresh(cur, now)) return; // an invitation beats a referral link
  store.setItem(REFERRAL_KEY, JSON.stringify({ ref, at: now } satisfies Stored));
}

/** What to claim now: the invitation, else the referral link, if still fresh. A stale entry is dropped. */
export function pendingClaim(now: number = Date.now(), store: KeyValueStore = localStorage): PendingClaim | null {
  const cur = read(store);
  if (!cur) {
    store.removeItem(REFERRAL_KEY); // also drops a corrupt value
    return null;
  }
  if (!fresh(cur, now)) {
    store.removeItem(REFERRAL_KEY);
    return null;
  }
  if (cur.invite) return { invite: cur.invite };
  if (cur.ref) return { ref: cur.ref };
  return null;
}

export function clearReferral(store: KeyValueStore = localStorage): void {
  store.removeItem(REFERRAL_KEY);
}

/**
 * Whether a claim attempt settled the stored referral, so it should be forgotten. A success or a refusal
 * (4xx: already used, expired, unknown code…) settles it; a network error (status 0 / undefined), a server
 * error (5xx) or 403 (the Referral bonus is off right now) leaves it for a later try.
 */
export function claimSettled(status: number | undefined): boolean {
  if (status === undefined || status === 0) return false;
  if (status >= 200 && status < 300) return true;
  if (status === 403) return false;
  return status >= 400 && status < 500;
}
