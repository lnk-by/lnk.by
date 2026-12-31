// Requests with threads (docs/REQUESTS.md): pure helpers for the Requests pages, the inbox and the entry points
// (tested in requests.test.ts). The server words titles in English (they also go to Slack/Teams); here they are
// rebuilt from the type and the payload in the UI language.
import type { AppealKind, InboxItem, Request, RequestStatus, RequestType, UsageField } from "../api/types";
import { featureName } from "./bonus";
import { t } from "./i18n";

/** The meters a member may ask more of (the usage meters, docs/USAGE.md). */
export const REQUEST_METERS: UsageField[] = [
  "maxShortURLs", "maxCampaigns", "maxLandingPages", "maxRouters", "maxApiTokens", "maxSeats",
  "maxNotificationSubscriptions", "maxBrandProtections", "maxMonitoredHosts", "storageMb",
];

export const isRequestMeter = (field: string | null | undefined): field is UsageField =>
  !!field && (REQUEST_METERS as string[]).includes(field);

/** The longest comment, reason, message or explanation the server takes. */
export const MAX_TEXT = 2000;

export function requestTypeName(type: string): string {
  switch (type) {
    case "more_capacity": return t("More capacity");
    case "custom_plan": return t("Custom plan");
    case "blocked_appeal": return t("Appeal of a block");
    default: return type;
  }
}

export function statusLabel(s: RequestStatus): string {
  switch (s) {
    case "pending": return t("Pending");
    case "approved": return t("Approved");
    case "rejected": return t("Rejected");
    case "withdrawn": return t("Withdrawn");
    case "expired": return t("Expired");
  }
}

/** The CSS pill of a status. */
export const statusPill = (s: RequestStatus): string =>
  s === "pending" ? "pill-pending" : s === "approved" ? "pill-approved" : s === "rejected" ? "pill-rejected" : "pill-closed";

const str = (v: unknown): string => (typeof v === "string" ? v : v == null ? "" : String(v));
const num = (v: unknown): number => (typeof v === "number" ? v : Number(v) || 0);

/** A request's one-line subject in the UI language, from its type and payload (or inbox params). */
export function requestSubject(type: string, p: Record<string, unknown>, fallback = ""): string {
  switch (type) {
    case "more_capacity": {
      const meter = str(p.meter);
      return meter ? t("{feature}: +{amount}", { feature: featureName(meter), amount: num(p.amount) }) : fallback;
    }
    case "custom_plan": {
      const org = str(p.orgName);
      return org ? t("Custom plan for {org}", { org }) : t("Custom plan");
    }
    case "blocked_appeal":
      switch (str(p.kind) as AppealKind) {
        case "target": return t("Appeal: blocked link {value}", { value: str(p.value) });
        case "shortcode": return t("Appeal: blocked short code {value}", { value: str(p.value) });
        case "account": return t("Appeal: blocked account");
        case "organization": return str(p.orgName) ? t("Appeal: blocked organization {org}", { org: str(p.orgName) }) : t("Appeal: blocked organization");
      }
  }
  return fallback;
}

/** The subject of a loaded request. */
export const subjectOf = (r: Request): string => requestSubject(r.type, { ...r.payload, orgName: r.orgName }, r.title);

/** Inbox items made by requests: their title in the UI language (null for other items). */
export function requestInboxText(item: InboxItem): { title: string; body: string } | null {
  if (!item.source.startsWith("request.")) return null;
  const p = item.params ?? {};
  const subject = requestSubject(str(p.type), p, str(p.title) || item.title);
  const body = item.body ?? "";
  switch (item.source) {
    case "request.created": return { title: t("New request: {subject}", { subject }), body };
    case "request.commented": return { title: t("New comment on: {subject}", { subject }), body };
    case "request.expired": return { title: t("Request expired: {subject}", { subject }), body };
    case "request.decided": {
      const status = str(p.status);
      if (p.forwarded) {
        return { title: status === "approved" ? t("lnk.by approved the forwarded request: {subject}", { subject }) : t("lnk.by rejected the forwarded request: {subject}", { subject }), body };
      }
      const title = status === "approved" ? t("Request approved: {subject}", { subject })
        : status === "rejected" ? t("Request rejected: {subject}", { subject })
        : t("Request withdrawn: {subject}", { subject });
      return { title, body };
    }
  }
  return { title: item.title, body };
}

/** What Approve did, in a sentence (from the stored result). */
export function outcomeText(r: Request): string | null {
  if (r.status !== "approved") return null;
  const res = r.result ?? {};
  switch (res.outcome) {
    case "forwarded": return t("Forwarded to lnk.by as a custom plan request.");
    case "capacity_available": return t("There was room for this already: nothing had to change.");
    case "admin_upgrades": return t("An admin of the organization upgrades the plan.");
  }
  if (res.allowed) return t("Allowed: it can be used now.");
  if (res.reactivated === "account") return t("The account is active again.");
  if (res.reactivated === "organization") return t("The organization is active again.");
  const applied: string[] = [];
  if (Array.isArray(res.grants) && res.grants.length) applied.push(t("extra limits added"));
  if (res.plan !== undefined) applied.push(t("plan changed"));
  if (applied.length) return t("Applied: {what}.", { what: applied.join(", ") });
  if (r.type === "custom_plan") return t("Approved: the price or plan is arranged by hand.");
  return null;
}

/** A refused create that can be appealed: the refused URL (target) or a brand-reserved short code. */
export function appealableError(message: string | null | undefined): { kind: "target" | "shortcode"; value?: string } | null {
  if (!message) return null;
  const code = /short code "([^"]+)" is reserved by its brand owner/i.exec(message);
  if (code) return { kind: "shortcode", value: code[1] };
  if (/unsafe url|can't shorten this link|can’t shorten this link/i.test(message)) return { kind: "target" };
  return null;
}

/** What a new-request form starts with (from the query string). */
export interface Prefill {
  type: RequestType;
  meter?: UsageField;
  amount?: number;
  kind?: AppealKind;
  value?: string;
}

const TYPES: RequestType[] = ["more_capacity", "custom_plan", "blocked_appeal"];
const KINDS: AppealKind[] = ["target", "shortcode", "account", "organization"];

/** The route of a prefilled new-request form. */
export function newRequestPath(p: Prefill): string {
  const q = new URLSearchParams({ type: p.type });
  if (p.meter) q.set("meter", p.meter);
  if (p.amount) q.set("amount", String(p.amount));
  if (p.kind) q.set("kind", p.kind);
  if (p.value) q.set("value", p.value);
  return `/requests/new?${q.toString()}`;
}

/** Reads a new-request form's prefill; unknown values are dropped. */
export function parsePrefill(search: string): Prefill {
  const q = new URLSearchParams(search);
  const type = TYPES.find((x) => x === q.get("type")) ?? "more_capacity";
  const out: Prefill = { type };
  const meter = q.get("meter");
  if (isRequestMeter(meter)) out.meter = meter;
  const amount = Number(q.get("amount"));
  if (Number.isInteger(amount) && amount > 0) out.amount = amount;
  const kind = KINDS.find((x) => x === q.get("kind"));
  if (kind) out.kind = kind;
  const value = q.get("value");
  if (value) out.value = value.slice(0, 2048);
  return out;
}

/** Client-side checks of a form (the server checks again); null when it may be sent. */
export function draftError(type: RequestType, f: { meter?: string; amount?: number; limits?: Record<string, number>; message?: string; kind?: string; value?: string; explanation?: string }): string | null {
  const long = (s?: string) => (s ?? "").trim().length > MAX_TEXT;
  switch (type) {
    case "more_capacity":
      if (!isRequestMeter(f.meter)) return t("Choose what you need more of.");
      if (!f.amount || !Number.isInteger(f.amount) || f.amount < 1 || f.amount > 1_000_000) return t("Enter how many more, a whole number from 1.");
      if (long(f.message)) return t("Keep it under {max} characters.", { max: MAX_TEXT });
      return null;
    case "custom_plan": {
      const limits = Object.values(f.limits ?? {}).filter((n) => n > 0);
      if (!limits.length && !(f.message ?? "").trim()) return t("Say what you need: some limits or a message.");
      if (long(f.message)) return t("Keep it under {max} characters.", { max: MAX_TEXT });
      return null;
    }
    case "blocked_appeal":
      if ((f.kind === "target" || f.kind === "shortcode") && !(f.value ?? "").trim()) return t("Enter the refused link or short code.");
      if (!(f.explanation ?? "").trim()) return t("Explain why it should be allowed.");
      if (long(f.explanation)) return t("Keep it under {max} characters.", { max: MAX_TEXT });
      return null;
  }
}

/** Fired after a request changes, so the sidebar badge refreshes. */
export const REQUESTS_CHANGED = "lnkby:requests-changed";
export const requestsChanged = () => window.dispatchEvent(new Event(REQUESTS_CHANGED));
