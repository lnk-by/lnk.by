import { api } from "../api/client";

// The base to prefix a short-URL key with — e.g. "http://localhost:8080/go" in local dev
// or "https://302.ws" in production. It comes from the API (GET /config) so the UI never
// hardcodes a host or the redirect path. Fetched once and cached for the session.
let cached: Promise<string> | null = null;

export function getShortUrlBase(): Promise<string> {
  cached ??= api
    .config()
    .then((c) => c.shortUrlBase)
    .catch(() => window.location.origin); // last-resort fallback
  return cached;
}

// Build a full, shareable short URL for a key once the base is known.
export function shortUrl(base: string, key: string): string {
  return `${base.replace(/\/$/, "")}/${key}`;
}

// The server's auth mode + enabled social providers, so the sign-in UI renders the right controls.
let cachedAuth: Promise<{ authMode: string; oauthProviders: string[]; passwordMinLength: number }> | null = null;
export function getAuthConfig(): Promise<{ authMode: string; oauthProviders: string[]; passwordMinLength: number }> {
  cachedAuth ??= api
    .config()
    .then((c) => ({ authMode: c.authMode ?? "", oauthProviders: c.oauthProviders ?? [], passwordMinLength: c.passwordMinLength ?? 10 }))
    .catch(() => ({ authMode: "", oauthProviders: [], passwordMinLength: 10 }));
  return cachedAuth;
}
