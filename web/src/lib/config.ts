import { api } from "../api/client";
import { t } from "./i18n";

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

// How long a password-protected link that doesn't choose stays unlocked in a browser, in seconds (the
// platform default, LINK_PASSWORD_REMEMBER; 12 hours unless set).
let cachedRemember: Promise<number> | null = null;
export function getLinkPasswordRemember(): Promise<number> {
  cachedRemember ??= api
    .config()
    .then((c) => c.linkPasswordRememberSeconds ?? 43200)
    .catch(() => 43200);
  return cachedRemember;
}

// The server's auth mode + enabled social providers, so the sign-in UI renders the right controls.
interface AuthConfig {
  authMode: string;
  oauthProviders: string[];
  passwordMinLength: number;
  passwordRequireMixed: boolean;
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
    mailEnabled,
  };
}

// The human-readable password rule for the signup/reset hints, built from the policy. Computed at
// render time (translated), so it is not part of the cached config.
export function passwordHint(c: { passwordMinLength: number; passwordRequireMixed: boolean } = { passwordMinLength: 10, passwordRequireMixed: true }): string {
  return c.passwordRequireMixed
    ? t("At least {count} characters, with a digit or symbol", { count: c.passwordMinLength })
    : t("At least {count} characters", { count: c.passwordMinLength });
}
