// A thin, typed fetch wrapper around the lnk.by API. It attaches the session token and the
// active-org header, and maps non-2xx responses to a thrown ApiError carrying the status.

import { session } from "../lib/session";
import type { Entitlements, LoginResult, Organization, ShortURL, Stats } from "./types";

const BASE = import.meta.env.VITE_API_BASE ?? "/api";

export class ApiError extends Error {
  status: number;
  constructor(status: number, message: string) {
    super(message);
    this.status = status;
    this.name = "ApiError";
  }
}

interface RequestOptions {
  method?: string;
  body?: unknown;
  /** attach the X-Org-Id header from the active org (org-scoped endpoints) */
  orgScoped?: boolean;
  /** send even without a token (public endpoints like POST /shorturls, /dev/login) */
  anonymous?: boolean;
}

async function request<T>(path: string, opts: RequestOptions = {}): Promise<T> {
  const headers: Record<string, string> = {};
  const token = session.token;
  if (token && !opts.anonymous) headers["Authorization"] = `Bearer ${token}`;
  if (opts.orgScoped && session.orgId) headers["X-Org-Id"] = session.orgId;

  let body: BodyInit | undefined;
  if (opts.body !== undefined) {
    headers["Content-Type"] = "application/json";
    body = JSON.stringify(opts.body);
  }

  const res = await fetch(BASE + path, { method: opts.method ?? "GET", headers, body });
  const text = await res.text();
  const data = text && text[0] === "{" ? JSON.parse(text) : text;

  if (!res.ok) {
    const message = (data && typeof data === "object" && data.error) || res.statusText || "request failed";
    throw new ApiError(res.status, message);
  }
  return data as T;
}

export const api = {
  devLogin: (email: string) =>
    request<LoginResult>("/dev/login", { method: "POST", body: { email }, anonymous: true }),

  listOrganizations: () => request<Organization[]>("/organizations"),

  createOrganization: (name: string) =>
    request<Organization>("/organizations", { method: "POST", body: { name } }),

  entitlements: (orgId: string) => request<Entitlements>(`/organizations/${orgId}/entitlements`, { orgScoped: true }),

  listShortURLs: () => request<ShortURL[]>("/shorturls", { orgScoped: true }),

  createShortURL: (input: { target: string; key?: string }, opts?: { anonymous?: boolean }) =>
    request<ShortURL>("/shorturls", {
      method: "POST",
      body: input,
      orgScoped: !opts?.anonymous,
      anonymous: opts?.anonymous,
    }),

  stats: (key: string) => request<Stats>(`/shorturls/${key}/stats`, { orgScoped: true }),
};
