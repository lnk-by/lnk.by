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
interface AuthConfig {
  authMode: string;
  oauthProviders: string[];
  passwordMinLength: number;
  passwordRequireMixed: boolean;
  passwordHint: string; // human-readable rule for the signup/reset hints, built from the policy
  mailEnabled: boolean; // server has a mail transport → offer server-side invite delivery
}
let cachedAuth: Promise<AuthConfig> | null = null;
export function getAuthConfig(): Promise<AuthConfig> {
  cachedAuth ??= api
    .config()
    .then((c) => build(c.authMode ?? "", c.oauthProviders ?? [], c.passwordMinLength ?? 10, c.passwordRequireMixed ?? true, c.mailEnabled ?? false))
    .catch(() => build("", [], 10, true, false));
  return cachedAuth;
}

function build(authMode: string, oauthProviders: string[], min: number, mixed: boolean, mailEnabled: boolean): AuthConfig {
  return {
    authMode,
    oauthProviders,
    passwordMinLength: min,
    passwordRequireMixed: mixed,
    passwordHint: `At least ${min} characters${mixed ? ", with a digit or symbol" : ""}`,
    mailEnabled,
  };
}
