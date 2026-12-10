// Session — the signed-in user's token, email and active organization, persisted in
// localStorage. Mirrors the Session concept from the old static ui/general.js. A cached
// snapshot is kept so React can subscribe via useSyncExternalStore without re-render loops.

const TOKEN = "lnkby.token";
const EMAIL = "lnkby.email";
const ORG = "lnkby.orgId";

export interface SessionSnapshot {
  isLoggedIn: boolean;
  email: string | null;
  orgId: string | null;
}

type Listener = () => void;
const listeners = new Set<Listener>();

function compute(): SessionSnapshot {
  return {
    isLoggedIn: Boolean(localStorage.getItem(TOKEN)),
    email: localStorage.getItem(EMAIL),
    orgId: localStorage.getItem(ORG),
  };
}

let snapshot: SessionSnapshot = compute();

function emit() {
  snapshot = compute();
  for (const l of listeners) l();
}

export function getSessionSnapshot(): SessionSnapshot {
  return snapshot;
}

export function subscribeSession(l: Listener): () => void {
  listeners.add(l);
  return () => listeners.delete(l);
}

export const session = {
  get token(): string | null {
    return localStorage.getItem(TOKEN);
  },
  get email(): string | null {
    return localStorage.getItem(EMAIL);
  },
  get orgId(): string | null {
    return localStorage.getItem(ORG);
  },
  get isLoggedIn(): boolean {
    return Boolean(localStorage.getItem(TOKEN));
  },

  signIn(token: string, email: string) {
    localStorage.setItem(TOKEN, token);
    localStorage.setItem(EMAIL, email);
    emit();
  },

  setActiveOrg(orgId: string | null) {
    if (orgId) localStorage.setItem(ORG, orgId);
    else localStorage.removeItem(ORG);
    emit();
  },

  signOut() {
    localStorage.removeItem(TOKEN);
    localStorage.removeItem(EMAIL);
    localStorage.removeItem(ORG);
    emit();
  },
};
