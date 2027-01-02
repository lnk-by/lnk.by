import type { VisitorPeriod } from "../lib/visitors";
import type { StatsFilters } from "../lib/statsFilters";
// Hand-written API types for the endpoints the app uses today.
//
// These mirror shared/httpapi/openapi.yaml. Once the toolchain is installed, run
// `npm run gen:api` to generate src/api/schema.d.ts from the spec and migrate these to
// the generated types — the spec is the source of truth (and has a drift-guard test).

export type Status = "active" | "blocked" | "cancelled" | "deleted";

export interface ShortURL {
  key: string;
  target: string;
  validFrom: string;
  validUntil: string;
  campaignId: string | null;
  landingPageId: string | null;
  routerId: string | null;
  organizationId: string | null;
  customerId: string | null;
  status: Status;
  totalLimit: number;
  dailyLimit: number;
  hourlyLimit: number;
  // Forward the click's utm_* (and a QR scan's qr=<ref>) to the target: "inherit" = the org default.
  utmPassthrough: "inherit" | "on" | "off";
  /** append lnk_cid=<click id> for conversion tracking; inherit = the organization's default (docs/CONVERSIONS.md) */
  conversionTracking?: "inherit" | "on" | "off";
  hasPassword?: boolean; // password-protected (docs/LINK_PASSWORD.md); read-only
  password?: string; // write-only: set / change the password on create/update (never returned)
  clearPassword?: boolean; // write-only: remove the password
  // The custom password page (a "password"-template page of the org) shown instead of the built-in
  // password form; null = the built-in one; omitted on update = unchanged.
  passwordPageId?: string | null;
  // how long a browser stays unlocked after the right password, in seconds; 0 = ask every time, null = the
  // platform default (GET /config linkPasswordRememberSeconds)
  passwordRememberSeconds?: number | null;
  createdAt: string;
  updatedAt: string;
}

// An organization's defaults for its short links.
export interface LinkSettings {
  utmPassthrough: boolean;
}

// Bulk CSV import (POST /shorturls/import): one row's outcome, and the whole report. See docs/CSV_IMPORT.md.
export type ImportRowStatus = "ok" | "created" | "exists" | "error";
export type ImportErrorCode =
  | "invalid"
  | "invalid_url"
  | "key_taken"
  | "key_duplicate"
  | "blocked"
  | "plan_limit"
  | "forbidden"
  | "not_found"
  | "error";

export interface ImportRow {
  row: number; // line number in the file (1 = header)
  target: string;
  key?: string;
  status: ImportRowStatus;
  code?: ImportErrorCode;
  reason?: string;
  shortUrl?: string;
  link?: ShortURL;
}

export interface ImportReport {
  dryRun: boolean;
  total: number;
  ok: number;
  created: number;
  exists: number;
  failed: number;
  warnings: string[];
  rows: ImportRow[];
}

// Cached Open Graph preview of a short link's target (thumbnail card shown in messengers).
export interface LinkPreview {
  title: string;
  description: string;
  image: string;
}

// The link owner's custom preview: each field "" = use the captured value. image is set only by upload.
export interface LinkPreviewOverride {
  title: string;
  description: string;
  image: string;
}

// A link's whole preview: captured (automatic), custom, and the effective card crawlers get.
// generated: the automatic image is our rendered card, so custom text is drawn on it.
// Automatic refresh (docs/LINK_PREVIEW.md): autoRefresh false = the owner keeps this preview; checkedAt =
// last successful fetch of the site; nextRefreshAt = next automatic refresh (null = due / not scheduled);
// refreshable = a plain http(s) link (not a landing page / router); refreshDays = the organization's
// effective interval, 0 = off.
export interface LinkPreviewState {
  automatic: LinkPreview;
  custom: LinkPreviewOverride;
  effective: LinkPreview;
  generated: boolean;
  autoRefresh: boolean;
  checkedAt: string | null;
  nextRefreshAt: string | null;
  refreshable: boolean;
  refreshDays: number;
}

// An organization's automatic link-preview refresh policy. refreshDays: null = platform default,
// 0 = off, else days; effectiveDays = max(choice or platform default, planMinDays), 0 = off.
export interface PreviewSettings {
  refreshDays: number | null;
  platformDefaultDays: number;
  planMinDays: number;
  effectiveDays: number;
}

// An organization's visitor counting period (docs/CLICK_EVENTS.md, "Visitors"). period: null = the
// platform default; effective = the choice (or default) cut to the plan's planMax.
export interface VisitorSettings {
  period: VisitorPeriod | null;
  platformDefault: VisitorPeriod;
  planMax: VisitorPeriod;
  effective: VisitorPeriod;
  currentFrom?: string; // the open period (absent before its first click)
  currentTo?: string;
}

export interface Customer {
  id: string;
  email: string;
  name: string;
  status: Status;
}

// Account status incl. moderation states. 'blocked' = disabled by a superadmin or auto-moderation.
export type AccountStatus = "active" | "blocked" | "cancelled" | "deleted";

// Superadmin moderation view of a user account.
export interface AdminUser {
  id: string;
  email: string;
  name: string;
  status: AccountStatus;
  statusNote: string;
  blockedAttempts: number;
  createdAt: string;
}

// Superadmin moderation view of an organization.
export interface AdminOrg {
  id: string;
  name: string;
  status: AccountStatus;
  statusNote: string;
  blockedAttempts: number;
  plan: number;
  createdAt: string;
}

export type OrgRole = "admin" | "member";

export interface OrgContentCounts {
  shortURLs: number;
  campaigns: number;
  landingPages: number;
  routers: number;
}
export interface OrgDeleteImpactMember {
  customerId: string;
  name: string;
  email: string;
  role: OrgRole;
  stranded: boolean;
}
export interface OrgDeleteImpact {
  status: string;
  members: OrgDeleteImpactMember[];
  content: OrgContentCounts;
}

export interface Member {
  customerId: string;
  email: string;
  name: string;
  role: OrgRole;
}

export type ProtectionKind = "domain" | "shortcode";
export type ProtectionStatus = "pending" | "approved" | "rejected";

export interface ProtectedEntry {
  id: string;
  kind: ProtectionKind;
  value: string;
  organizationId: string;
  organizationName?: string;
  status: ProtectionStatus;
  reviewNote?: string;
  createdAt: string;
  updatedAt: string;
}

export interface BlockedAttempt {
  id: string;
  kind: "target" | "shortcode";
  value: string;
  reason: string;
  detector: string;
  organizationId: string | null;
  organizationName?: string;
  submitterEmail?: string;
  attempts: number;
  status: "blocked" | "allowed";
  reviewNote?: string;
  reviewedBy?: string;
  createdAt: string;
  updatedAt: string;
}

export interface InvitationDisplay {
  organizationId: string;
  organizationName: string;
  role: OrgRole;
  email: string;
  expired: boolean;
}

export interface PendingInvitation {
  token: string;
  email: string;
  role: OrgRole;
  invitedBy?: string;
  createdAt: string;
  validUntil: string;
}

export interface Setting {
  key: string;
  label: string;
  kind: "string" | "duration" | "bool" | "email" | "percent" | "currencies" | "choice";
  optional?: boolean;
  options?: string[]; // the allowed values of a "choice" setting
  secret: boolean;
  default: string;
  help?: string;
  value: string;
  source: "db" | "env" | "default";
  updatedAt?: string | null;
}

export interface Superadmin {
  customerId: string;
  email: string;
  name: string;
}

export interface PendingSuperadminInvite {
  token: string;
  email: string;
  invitedBy?: string;
  createdAt: string;
  validUntil: string;
}

export interface Campaign {
  id: string;
  name: string;
  organizationId: string | null;
  customerId: string | null;
  status: Status;
  createdAt: string;
  updatedAt: string;
}

export interface Organization {
  id: string;
  name: string;
  status: Status;
  plan: number;
  createdAt: string;
  updatedAt: string;
}

export interface Entitlements {
  plan: number;
  name: string;
  priceCents: number;
  currency: string;
  maxShortURLs: number; // -1 = unlimited
  customKeys: boolean;
  maxCampaigns: number; // -1 = unlimited
  maxUrlsPerCampaign: number; // -1 = unlimited
  maxTtlSeconds: number; // 0 = unlimited (not yet enforced)
  statsLevel: number; // 0 none, 1 total, 2 +daily, 3 +hourly/geo — now enforced server-side
  smartRouting: boolean; // conditional / transparent routing (routers with conditions or auto mode)

  maxSeats: number; // members per org; -1 = unlimited
  maxOwnedOrganizations: number; // orgs a user may create (per-user); -1 = unlimited
  maxLandingPages: number; // -1 = unlimited
  maxRouters: number; // -1 = unlimited
  maxBrandProtections: number; // brand/short-code protections per org; -1 = unlimited
  customQR: boolean; // branded QR (logo/colours)
  formRelay: boolean; // server-side form forwarding to an external URL
  brandProtection: boolean; // may request brand/short-code protection
  maxBlockedAttempts: number; // flagged URL-creation attempts tolerated before auto-block; -1 = never
  maxQRCodesPerLink: number; // QR codes (each with its own ref) per short link; -1 = unlimited
  statsHistoryDays: number; // days of click stats kept and shown; -1 = unlimited
  customQRRefs: boolean; // may choose a QR code's ref (?qr=<ref>) or derive it from the name; otherwise refs are qr, qr-2, …
  maxApiTokens: number; // API tokens per organization; 0 = no API access, -1 = unlimited
  apiTokenTtls: string; // lifetimes a new API token may get: "30d,90d,365d,never" (<n>h, <n>d, never); the first is the default
  qrStats: boolean; // QR scans vs link clicks and scans per QR code, also below statsLevel 3 (hours need 3)
  previewRefreshMinDays: number; // fastest automatic link-preview refresh allowed, in days (lower = more); >= 1
  linkPasswords: boolean; // may protect a short link with a password
  maxNotificationSubscriptions: number; // notification subscriptions (webhooks, chat) per org; 0 = none, -1 = unlimited
  auditDays: number; // days of the organization's audit log its admins see; 0 = no audit view, -1 = unlimited
  maxVisitorPeriodDays: number; // longest visitor counting period, days: 1 day, 7 week, 31 month, 92 3 months, 366 year
  maxUploadMb: number; // the largest file a member may upload, MB (1..100)
  storageMb: number; // total size of the organization's stored uploads, MB; -1 = unlimited
  assistantQuestionsMonthly: number; // AI assistant questions per calendar month (UTC); 0 = not available, -1 = unlimited
  cityStats: boolean; // the Cities breakdown of click statistics, at any statsLevel
  conversionsMonthly: number; // conversions (leads, sales, refunds) per calendar month (UTC); 0 = conversion tracking not available, -1 = unlimited
  maxMonitoredHosts: number; // hosts whose links are health-checked (docs/LINK_HEALTH.md); 0 = none, -1 = unlimited
  healthCheckMinutes: number; // how often a monitored host is checked, minutes (lower = more); >= 1
  // Effective entitlements only (an org's / member's): what additive grants (Referral bonus, superadmin
  // comps) add, by field name — the fields already include it (base = field - bonus[field]).
  bonus?: Record<string, number>;
  bonusFlags?: string[]; // on/off fields a grant turned on
}

// An organization's storage use and its plan's upload limits (GET /organizations/:id/storage).
/** One countable limit (GET /organizations/:id/usage, docs/USAGE.md). limit = plan + bonus; -1 = unlimited. */
export interface UsageMeter {
  used: number;
  plan: number;
  bonus: number;
  limit: number;
  /** storageMb only: the exact stored size (used is MB, rounded up) */
  usedBytes?: number;
}

/** The fields usage meters are reported for (entitlement field names). */
export type UsageField =
  | "maxShortURLs"
  | "maxCampaigns"
  | "maxLandingPages"
  | "maxRouters"
  | "maxApiTokens"
  | "maxSeats"
  | "maxNotificationSubscriptions"
  | "maxBrandProtections"
  | "maxMonitoredHosts"
  | "storageMb"
  | "assistantQuestionsMonthly"
  | "conversionsMonthly";

export interface OrgUsage {
  orgId: string;
  meters: Partial<Record<UsageField, UsageMeter>>;
  /** links in the ?campaign= campaign against maxUrlsPerCampaign */
  campaign?: UsageMeter;
  /** the meters show Upgrade / Invite a friend from this share used; 0 = always */
  nudgeThresholdPct: number;
  /** the caller administers the organization (may upgrade and earn the bonus) */
  isAdmin: boolean;
}

export interface StorageUsage {
  usedBytes: number;
  storageMb: number; // -1 = unlimited
  maxUploadMb: number;
}

// Who owns, sees and edits a plan, where it is shown and how it is priced (docs/BILLING.md).
export type PlanAudience = "owner" | "everyone";
export type PlanEditors = "owner" | "superadmin";
export type PlanSection = "main" | "more";
export type PlanPricing = "fixed" | "composed";

export interface PlanAccess {
  ownerOrgId?: string | null; // superadmins only; absent = a platform plan
  ownerOrgName?: string | null; // superadmins only
  audience: PlanAudience;
  editors: PlanEditors;
  section: PlanSection;
  pricing: PlanPricing;
  sort: number;
  replacedBy?: number | null; // superadmins only: the organization's newer version
}

// A plan in the catalog: what its default bundle grants, plus its access.
export type Plan = Entitlements & PlanAccess;

// A sparse capability OVERRIDE bundle: every capability is nullable — null = "inherit from parent",
// a set value pins it (a nullable boolean is tri-state: null inherit, true grant, false deny). The
// editable unit behind the per-org / per-member / per-customer and seed/default editors.
export interface EntitlementBundle {
  id: string;
  parentId?: string | null;
  maxShortURLs: number | null;
  customKeys: boolean | null;
  maxCampaigns: number | null;
  maxUrlsPerCampaign: number | null;
  maxTtlSeconds: number | null;
  statsLevel: number | null;
  smartRouting: boolean | null;

  maxSeats: number | null;
  maxOwnedOrganizations: number | null;
  maxLandingPages: number | null;
  maxRouters: number | null;
  maxBrandProtections: number | null;
  customQR: boolean | null;
  formRelay: boolean | null;
  brandProtection: boolean | null;
  maxBlockedAttempts: number | null;
  maxQRCodesPerLink: number | null;
  statsHistoryDays: number | null;
  customQRRefs: boolean | null;
  maxApiTokens: number | null;
  apiTokenTtls: string | null;
  qrStats: boolean | null;
  previewRefreshMinDays: number | null;
  linkPasswords: boolean | null;
  maxNotificationSubscriptions: number | null;
  auditDays: number | null;
  maxVisitorPeriodDays: number | null;
  maxUploadMb: number | null;
  storageMb: number | null;
  assistantQuestionsMonthly: number | null;
  cityStats: boolean | null;
  conversionsMonthly: number | null;
  maxMonitoredHosts: number | null;
  healthCheckMinutes: number | null;
}

// An API token (its secret is returned only by create, as `token`).
export interface APIToken {
  id: string;
  organizationId: string;
  customerId: string;
  email?: string;
  name: string;
  prefix: string; // the token's first characters, e.g. lnk_a1B2c3
  createdAt: string;
  lastUsedAt?: string | null;
  expiresAt?: string | null;
}

export interface APITokenList {
  tokens: APIToken[];
  used: number; // the organization's tokens, all members
  limit: number; // the plan's maxApiTokens: 0 = no API access, -1 = unlimited
  lifetimes: string[]; // the plan's apiTokenTtls: "12h", "30d", "never"; the first is the default
}

export interface Me {
  userId: string | null;
  email: string;
  name: string;
  superadmin: boolean;
}

// GET /stats/summary: humans only (bots counted separately); day/hour series in the viewer's zone.
export interface StatsSummary {
  from: string;
  to: string;
  tz: string;
  historyFrom?: string; // set when `from` was clamped by the plan's history limit
  total: number;
  bots: number;
  // distinct anonymous visitors of the human clicks (counted per counting period) and those seen on an earlier day
  visitors: number;
  returning: number;
  visitorPeriods?: { period: VisitorPeriod; from: string; to: string }[]; // one organization's scope only
  byDay?: Record<string, number>;
  byHour?: Record<string, number>;
  byHourDate?: Record<string, number[]>;
  dims?: Record<string, Record<string, number>>;
  // source, qr and the campaign tags, dim -> value -> ...: per local date, per local date and hour,
  // per local hour of day
  dimsByDay?: Record<string, Record<string, Record<string, number>>>;
  dimsByHourDate?: Record<string, Record<string, Record<string, number[]>>>;
  dimsByHour?: Record<string, Record<string, Record<string, number>>>;
  links: { key: string; clicks: number }[];
  linkCount: number;
  campaigns: { id: string | null; clicks: number }[];
  // one breakdown over time, asked for with SummaryParams.series (statsLevel 3)
  series?: DimSeries;
}

export interface DimSeries {
  dim: string;
  values: string[]; // top values, busiest first; "(other)" last when the rest has clicks
  totals: Record<string, number>;
  byDay: Record<string, Record<string, number>>; // value -> local date -> clicks
  byHourDate?: Record<string, Record<string, number[]>>; // value -> local date -> [24]; ranges up to 7 days
}

// GET /stats/live: the scope's human clicks of the last 60 minutes
export interface LiveStats {
  from: string; // the first minute (UTC, RFC 3339); minutes[i] is from + i minutes
  minutes: number[]; // 60, oldest first; the last is the current minute
  total: number;
  bots: number;
}

// GET /stats/decay: human clicks in the range by the age of their link (whole days since it was created)
export interface DecayStats {
  from: string;
  to: string;
  tz: string;
  historyFrom?: string;
  maxAge: number;
  byAge: number[]; // maxAge+1
  older: number; // clicks at an age above maxAge
  total: number;
  links: number;
  sinceCreation?: boolean; // only links created in the range (the last year), each from its day 0
  young: number; // of links, those younger than maxAge days (they weigh on the early days only)
}

// The scope and range of a summary request. Omit org fields for the active org.
// GET /stats/export tables: links (needs statsLevel 1), daily (2), hourly and breakdowns (3).
export type ExportTable = "links" | "daily" | "hourly" | "breakdowns";

export interface SummaryParams {
  from: string;
  to: string;
  tz: string;
  platform?: boolean; // superadmin: every org
  campaign?: string; // a campaign id, or "none"
  keys?: string[];
  top?: number;
  filters?: StatsFilters; // drill-down (statsLevel 3)
  series?: string; // a dimension: SummaryParams' summary carries it over time
  seriesTop?: number;
  orgId?: string; // an organization other than the active one
}

// GET /stats/flows/{kind}/{id}: where the visits of a router or a landing page went (docs/FLOWS.md).
export type FlowKind = "router" | "page";

export interface FlowExit {
  kind: "link" | "url"; // a short link, or another exit (tel:, mailto:, a messenger, a plain URL)
  id: string; // the short link key, or the exit's id / link
  label: string;
  target?: string; // a link exit's destination
  clicks: number;
  byDay?: Record<string, number>; // local date -> clicks (statsLevel 2+)
}

export interface FlowReport {
  kind: FlowKind;
  id: string;
  name: string;
  mode?: "auto" | "pick";
  from: string;
  to: string;
  tz: string;
  historyFrom?: string;
  entryLinks: string[]; // the short links that open the source
  entries: number;
  entriesByDay?: Record<string, number>;
  exits: FlowExit[];
  exited: number;
  noExit: number; // entries - exited: left without choosing (page) / no rule matched (router)
}

// One of a short link's QR codes; it encodes <short url>?qr=<ref>.
export interface QRCode {
  id: string;
  ref: string;
  name: string;
  config: Record<string, unknown>;
  createdAt: string;
  updatedAt: string;
}

// GET /shorturls/{id}/stats: humans only everywhere; bots apart in bots and byAgent.device_bot.
export interface Stats {
  key: string;
  total: number; // lifetime human clicks
  bots: number; // lifetime bot clicks
  byDay: Record<string, number>;
  byHour: Record<string, number>;
  byHourDate: Record<string, number[]>; // "YYYY-MM-DD" -> 24 clicks-per-hour (UTC)
  byAgent: Record<string, number>;
  byCountry: Record<string, number>;
  byCity?: Record<string, number>; // "country|region|city" -> human clicks; only with the plan's cityStats
}

// GET /stats/geo: the GeoIP database behind country and city statistics.
export interface GeoStatus {
  resolver: boolean; // this server resolves click locations itself (false: another process does, e.g. on AWS)
  loaded: boolean;
  path?: string; // superadmin only
  type?: string; // e.g. GeoLite2-City, DBIP-City-Lite
  vendor?: "maxmind" | "dbip";
  built?: string;
  hasCities: boolean;
  city: boolean; // cities are collected
  cityDisabled?: boolean; // GEO_CITY=off
}

export interface LoginResult {
  accessToken: string;
  idToken?: string;
  sub?: string;
  email?: string;
}

// ---- pages ----

export type PageConfig = Record<string, unknown>;

export interface LandingPage {
  id: string;
  name: string;
  template: string;
  style: string;
  configuration: PageConfig;
  organizationId: string | null;
  customerId: string | null;
  routerId: string | null; // a router whose branches become the page's buttons
  status: Status;
  url?: string; // where the page opens: its public baked HTML, or for a private page the app's view path with a view token
  private?: boolean; // a password-protected link points at it: served by the app after the link's unlock, not publicly
  createdAt: string;
  updatedAt: string;
}

export interface RouterBranch {
  position?: number;
  label: string;
  targetKey: string | null; // a short-URL key
  conditionCel?: string | null; // P3
  conditionUi?: unknown; // P3
}

export interface Router {
  id: string;
  name: string;
  mode: "auto" | "pick";
  organizationId: string | null;
  customerId: string | null;
  status: Status;
  defaultTargetKey: string | null;
  branches: RouterBranch[];
  createdAt: string;
  updatedAt: string;
}

export interface PageInput {
  name: string;
  template: string;
  configuration: PageConfig;
}

export type FieldType = "text" | "textarea" | "color" | "url" | "tel" | "email" | "image" | "document" | "checkbox" | "number" | "select" | "language" | "channels" | "list" | "categoryGroups" | "categories";

export interface TemplateField {
  key: string;
  label: string;
  type: FieldType;
  item?: TemplateField[]; // for type "list": the fields of one repeated item
  options?: string[]; // for type "select": the choices
}

export interface PageTemplate {
  name: string;
  label: string;
  fields: TemplateField[];
  defaults?: Record<string, unknown>;
}

// One contact channel on a visit card (type drives the href scheme + icon in the template).
export interface Channel {
  type: string; // phone | email | telegram | linkedin | slack | teams | website
  value: string;
  enabled: boolean;
  actions?: string[]; // for type "phone": which phone-based actions to expose (call | sms | whatsapp | signal | viber | facetime)
  label?: string;
}

// --- Billing (docs/BILLING.md). Money is an integer in minor units (cents) plus a currency code. ---
export type BillingPeriod = "month" | "year";

export interface PaymentProviderInfo {
  name: string;
  displayName?: string;
  test: boolean; // moves no real money: show "Test payments"
}

/** A payment provider offered at checkout for a billing country. */
export interface PaymentOption {
  name: string;
  displayName: string;
  methods: string[]; // e.g. Card, PayPal, Apple Pay, Google Pay
  test: boolean;
}

export interface PaymentOptions {
  country: string; // ISO-3166 alpha-2, "" when unknown
  options: PaymentOption[];
}

/** The billing country and provider chosen at checkout of a first paid plan. */
export interface PaymentChoice {
  billingCountry: string;
  provider: string;
}

/** System settings → Payment providers. */
export interface ProviderRule {
  country: string;
  providers: string[];
}

export interface ProviderStatus {
  name: string;
  displayName: string;
  methods: string[];
  configured: boolean;
  test: boolean;
  default: boolean; // PAYMENT_PROVIDER
  note?: string;
}

export interface ProviderRulesView {
  rules: ProviderRule[];
  default: string[];
  providers: ProviderStatus[];
  live: boolean;
}

export interface CatalogPlan extends Entitlements, PlanAccess {
  own: boolean; // the active organization's own plan
  current: boolean; // the plan the active organization is on
  editable: boolean; // the organization's admins may change it in the composer
  replaces?: number; // the organization's plan this one is a newer version of
  hasPrice: boolean;
  monthlyMinor: number;
  annualMinor: number; // effective annual price
}

export interface BillingCatalog {
  currencies: string[];
  currency: string;
  defaultCurrency: string;
  lockedCurrency: string | null;
  annualDiscountPercent: number;
  provider: PaymentProviderInfo | null;
  plans: CatalogPlan[];
}

export interface QuoteLine {
  kind: "list" | "annual" | "adjustment" | "promo" | "cap";
  amountMinor: number;
  percent?: number;
  code?: string;
}

export interface Quote {
  plan: number;
  planName: string;
  currency: string;
  period: BillingPeriod;
  pricing: "fixed" | "composed";
  monthlyMinor: number;
  listMinor: number;
  lines: QuoteLine[];
  amountMinor: number;
  computedAt: string;
}

export interface PlanChange {
  kind: "new" | "upgrade" | "downgrade" | "resume" | "same";
  effective: "now" | "period_end";
  chargeMinor: number;
  creditMinor: number;
}

export interface Subscription {
  id: string;
  orgId: string;
  plan: number;
  planName: string;
  currency: string;
  period: BillingPeriod;
  status: "trialing" | "active" | "past_due" | "canceled";
  quote: Quote;
  periodStart: string;
  periodEnd: string;
  pendingPlan: number | null;
  pendingPlanName: string | null;
  pendingPeriod: BillingPeriod | null;
  provider: string;
  cancelAtEnd: boolean;
  retryCount: number;
  nextRetryAt: string | null;
  // a fixed term: the current period is payment periodsBilled of termPeriods; it ends at termEndsAt
  periodsBilled: number;
  termPeriods: number | null; // null = renews until cancelled
  termThenPlan: number | null; // null = Free
  termThenPlanName: string | null;
  termEndsAt: string | null;
  billingCountry?: string | null; // chosen at checkout (null before it was recorded)
}

export interface SubscriptionTermInput {
  termPeriods: number;
  periodsBilled?: number;
  thenPlan?: number | null;
}

export interface BillingPreview {
  quote: Quote;
  change: PlanChange;
  subscription: Subscription | null;
  cheaper?: CheaperPlan[]; // quote of a composition: plans for everyone with these limits for less
}

export interface CheaperPlan {
  plan: number;
  name: string;
  monthlyMinor: number;
}

// A composed plan: feature → the chosen option's value.
export type Choices = Record<string, string>;

export interface SavedPlan {
  plan: Plan;
  versioned: boolean; // the edited plan was in use, so this is a new plan
  replaces?: number;
}

// A plan as composer options (Customize / edit).
export interface PlanComposition {
  plan: number;
  name: string;
  choices: Choices;
  inexact: string[]; // features no option covers
  editable: boolean;
}

export interface CheckoutResult {
  status: "redirect" | "applied" | "scheduled" | "pending";
  url?: string;
  paymentId?: string;
  message?: string;
  change: PlanChange;
  quote: Quote;
}

export interface BillingState {
  plan: number;
  planName: string;
  status?: Subscription["status"];
  subscription?: Subscription | null; // admins only
  provider: PaymentProviderInfo | null;
  fakeDeclines?: boolean; // superadmin + test provider
}

export interface Payment {
  id: string;
  orgId: string;
  subscription: string | null;
  kind: "initial" | "renewal" | "proration" | "refund";
  amountMinor: number;
  currency: string;
  quote: Quote;
  status: "pending" | "succeeded" | "failed";
  provider: string;
  message: string | null;
  createdAt: string;
  refundOf?: string | null; // a refund (negative amount): the payment it refunds
  refundedMinor?: number; // succeeded refunds of this payment (positive)
}

export interface PlanPrice {
  plan?: number;
  currency: string;
  monthlyMinor: number;
  annualMinor: number | null;
}

export interface FeatureOption {
  value: string;
  label?: string | null;
  sort: number;
  prices: Record<string, number>;
}

export interface FeatureInfo {
  feature: string;
  kind: "count" | "bool" | "level" | "ttl" | "ttls" | "days" | "minutes"; // days/minutes: a minimum interval, lower = more
  freeValue: string;
  options: FeatureOption[];
}

export interface PlanComparison {
  plan: number;
  name: string;
  priceMinor: number | null;
  composed: { amountMinor: number; choices: Record<string, string>; missing: string[] };
  savingPercent: number;
  costsMore: boolean;
}

export interface BillingSettings {
  annualDiscountPercent: number;
  maxCombinedDiscount: number | null;
  currencies: string[];
}

// --- Notifications (docs/NOTIFICATIONS.md): webhooks and chat messages on events ---

export type NotificationPreset = "slack" | "teams" | "telegram" | "discord" | "generic";
export type NotificationStatus = "active" | "failing" | "disabled";
export type DeliveryStatus = "pending" | "succeeded" | "failed" | "cancelled";

// Where a subscription delivers; the fields depend on the preset. Secrets come back masked ("••••••"):
// sending a masked value back keeps the stored one.
export interface NotificationTarget {
  url?: string; // generic, slack, discord, teams
  method?: string; // generic: POST (default), PUT, PATCH
  headers?: Record<string, string>; // generic
  botToken?: string; // telegram
  chatId?: string; // telegram
}

export interface NotificationSubscriptionInput {
  name: string;
  enabled?: boolean;
  eventTypes: string[];
  filter: string; // CEL; "" = every event
  preset: NotificationPreset;
  transform: string; // jq; "" = the preset's template
  target: NotificationTarget;
}

export interface NotificationSubscription extends NotificationSubscriptionInput {
  id: string;
  enabled: boolean;
  status: NotificationStatus;
  disabledReason?: string;
  consecutiveFailures: number;
  failingSince?: string;
  createdAt: string;
  updatedAt: string;
  secret?: string; // generic: the signing secret, only in the create response
}

export interface NotificationList {
  subscriptions: NotificationSubscription[];
  used: number;
  limit: number; // the plan's maxNotificationSubscriptions; -1 = unlimited
}

export interface NotificationEvent {
  id: string;
  type: string;
  specVersion: string;
  time: string;
  orgId: string;
  source: string;
  data: Record<string, unknown>;
}

export interface NotificationDelivery {
  id: string;
  subscriptionId?: string;
  eventId: string;
  eventType: string;
  eventCount: number;
  status: DeliveryStatus;
  attempts: number;
  nextAttemptAt?: string;
  lastStatusCode?: number;
  lastError?: string;
  responseExcerpt?: string;
  durationMs?: number;
  deliveredAt?: string;
  createdAt: string;
  updatedAt: string;
  event?: NotificationEvent; // single delivery view only
}

export interface NotificationPresetInfo {
  id: NotificationPreset;
  name: string;
  fields: string[]; // target fields it needs
  template: string; // its jq program
}

export interface NotificationEventType {
  type: string;
  sample: NotificationEvent;
}

export interface NotificationPreviewInput {
  eventType: string;
  event?: NotificationEvent;
  preset: NotificationPreset;
  transform: string;
  filter: string;
  target: NotificationTarget;
}

export interface NotificationPreview {
  matches: boolean;
  output?: unknown;
  error?: string;
  method?: string;
  url?: string;
  headers?: Record<string, string>;
}

// A form page's stored submission, with the delivery to the page's Submit URL when it has one.
export interface FormSubmission {
  id: string;
  pageId: string;
  fields: Record<string, string | string[]>;
  eventId?: string;
  createdAt: string;
  relay?: { status: DeliveryStatus; attempts: number; lastError?: string; statusCode?: number };
}

// ---- audit log (docs/AUDIT.md) ----

export type AuditActorKind = "user" | "api_token" | "system" | "support" | "anonymous";

// One field's change; note "redacted" = a secret (before/after only say whether it was set),
// "omitted" = content not recorded.
export interface AuditChange {
  before?: unknown;
  after?: unknown;
  note?: "redacted" | "omitted";
}

export interface AuditEntry {
  id: string;
  occurredAt: string;
  orgId?: string | null; // absent = platform-level
  orgName?: string;
  actorKind: AuditActorKind;
  actorId?: string;
  actorEmail?: string; // absent for "support" in an organization's own view
  tokenId?: string;
  tokenName?: string;
  actorSystem?: string;
  action: string;
  objectType?: string;
  objectId?: string;
  objectLabel?: string;
  changes?: Record<string, AuditChange>;
  result: "success" | "failure";
  httpStatus?: number;
  route?: string;
  clientIp?: string;
  userAgent?: string;
  requestId?: string;
}

export interface AuditPage {
  entries: AuditEntry[];
  nextCursor?: string;
  nextOffset?: number;
  windowDays?: number; // the plan's window applied to an org admin; -1 = none
}

export type AuditSortColumn =
  | "occurredAt" | "org" | "actor" | "actorKind" | "action" | "objectType" | "objectId" | "objectLabel" | "result" | "httpStatus" | "clientIp";

// GET /audit and /organizations/:id/audit query: every key optional.
export interface AuditQuery {
  from?: string;
  to?: string;
  actor?: string;
  actorKind?: string;
  action?: string;
  objectType?: string;
  objectId?: string;
  object?: string;
  result?: string;
  ip?: string;
  requestId?: string;
  org?: string;
  sort?: AuditSortColumn;
  order?: "asc" | "desc";
  limit?: number;
  cursor?: string;
  offset?: number;
}

// ---- API usage analytics over the audit log (docs/AUDIT.md, "API usage analytics") ----

export interface AuditStatTotals {
  calls: number;
  failures: number;
  actors: number; // distinct users (a token counts as its owner) and system components
  tokens: number; // distinct API tokens
}

export interface AuditStats {
  from: string;
  to: string;
  tz: string;
  windowFrom?: string; // RFC 3339: the plan window cut the range here
  windowDays: number; // -1 = unlimited
  totals: AuditStatTotals;
  previous?: { from: string; to: string; windowFrom?: string; totals: AuditStatTotals; dims: Record<string, Record<string, number>> };
  byDay: Record<string, number>;
  failuresByDay: Record<string, number>;
  byHourDate: Record<string, number[]>;
  failuresByHourDate: Record<string, number[]>;
  dims: Record<string, Record<string, number>>;
  dimFailures: Record<string, Record<string, number>>;
  series?: {
    dim: string;
    values: string[];
    totals: Record<string, number>;
    byDay: Record<string, Record<string, number>>;
    byHourDate?: Record<string, Record<string, number[]>>;
  };
}

export interface AuditStatsParams {
  from: string;
  to: string;
  tz: string;
  filters?: string[]; // "dim:value"
  series?: string;
  seriesTop?: number;
  compare?: boolean;
}

export interface AuditArchiveFile {
  id: string;
  month: string; // YYYY-MM
  orgId?: string | null; // absent = the platform file
  orgName?: string;
  location: string;
  entries: number;
  sha256: string;
  bytes: number;
  createdAt: string;
}

// ---- superadmin billing manager (GET /admin/payments) ----
export interface AdminPayment {
  id: string;
  createdAt: string;
  amountMinor: number;
  currency: string;
  amount: string; // major units, e.g. "9.00"
  kind: Payment["kind"];
  status: Payment["status"];
  message: string | null;
  plan: number;
  planName: string;
  period: BillingPeriod;
  quote: Quote;
  provider: string;
  providerRef: string | null;
  subscription: string | null;
  org: { id: string; name: string };
  user: { id: string; email: string; name: string } | null;
  minorDigits: number; // decimals of the currency's minor unit
  refundOf: string | null; // a refund: the payment it refunds
  reason: string | null; // a refund: why
  refundedMinor: number; // succeeded refunds of this payment (positive)
  refundableMinor: number; // what can still be refunded; 0 when nothing can
}

export interface RefundResult {
  refund: AdminPayment;
  payment: AdminPayment;
  subscription: AdminSubscription | null;
  canceled: boolean;
  replayed: boolean;
}

export interface CurrencyTotal {
  currency: string;
  count: number;
  sumMinor: number;
  sum: string;
}

export interface AdminPaymentPage {
  payments: AdminPayment[];
  total: number;
  limit: number;
  offset: number;
  summary: CurrencyTotal[];
}

export interface AdminPaymentQuery {
  from?: string;
  to?: string;
  org?: string; // organization id or name substring
  user?: string;
  status?: string;
  kind?: string;
  provider?: string;
  currency?: string;
  plan?: string;
  minAmount?: string; // minor units
  maxAmount?: string;
  refundOf?: string; // a payment id: its refunds
  sort?: "date" | "amount";
  order?: "asc" | "desc";
  limit?: number;
  offset?: number;
}

export interface AdminSubscription extends Subscription {
  providerRef: string | null;
  amount: string;
}

// ---- Referral bonus (docs/REFERRALS.md) ----

export type ReferralStatus =
  | "invited" | "signed_up" | "on_hold" | "active" | "waiting" | "suspended" | "ended"
  | "not_eligible" | "revoked" | "expired" | "canceled";

// One invitation-to-payment record. Customers see the invitee as typed (invitations) or masked (links);
// superadmins also see referrerEmail, inviteeId and payingOrgId.
export interface Referral {
  id: string;
  referrerId: string | null;
  referrerEmail?: string;
  bonusOrgId: string | null;
  bonusOrgName?: string;
  source: "invite" | "link";
  invitee: string;
  inviteeId?: string;
  status: ReferralStatus;
  reason: string | null;
  payingOrgId?: string;
  currency: string | null;
  countedMinor: number | null;
  bonus: Record<string, number> | null; // grants by entitlement field name
  createdAt: string;
  signedUpAt: string | null;
  qualifiedAt: string | null;
  holdUntil: string | null;
  activatedAt: string | null;
  suspendedAt: string | null;
  endedAt: string | null;
}

// GET /referral-bonus: the global formula and, for an organization, its standing. Keys are entitlement
// field names (maxShortURLs, customKeys…); rates are units per 100 major units of the monthly payment.
export interface ReferralTerms {
  enabled: boolean;
  maxReferrals: number;
  holdDays: number;
  rates: Record<string, Record<string, number>>;
  maxCounted: Record<string, number> | null;
  minPayment: Record<string, number> | null;
  milestones: Record<string, number>;
  /** field -> +units for every N active referrals (API tokens, brand protections, seats, assistant questions) */
  perReferrals?: Record<string, number>;
  /** field -> units each per-friends step adds, listed when above 1 (e.g. assistantQuestionsMonthly: 50) */
  perReferralUnits?: Record<string, number>;
  /** +percent on the rate-based bonus for every `every` active referrals; every 0 = off */
  stepBonus?: ReferralStepBonus;
  resumeDays: number;
  active: number;
  waiting: number;
  bonus: Record<string, number>;
  flags: string[];
  /** the step bonus reached now, in % (already included in bonus) */
  boostPercent?: number;
}

/** The step bonus ("on the house"); maxSteps 0 = no limit of its own (the cap of friends bounds it). */
export interface ReferralStepBonus {
  every: number;
  percent: number;
  maxSteps: number;
}

export interface ReferralLink {
  code: string;
  bonusOrgId: string | null;
  shortKey: string | null;
  url: string;
  shortUrl: string;
}

// The bonus formula (superadmin). Keys are entitlement columns (max_short_urls, custom_keys…).
export interface ReferralConfig {
  maxReferrals: number;
  holdDays: number;
  rates: Record<string, Record<string, number>>; // currency -> column -> units per 100 major units
  maxCounted: Record<string, number>; // currency -> minor units of monthly payment counted at most
  milestones: Record<string, number>; // column -> active referrals needed
  perReferrals: Record<string, number>; // column -> +units for every N active referrals
  perReferralUnits?: Record<string, number>; // column -> units per step (missing or 0 = 1)
  stepBonus: ReferralStepBonus;
  ceiling: Record<string, number>; // column -> the most referral bonus an organization may have
  /** referral contests (docs/REFERRAL_CONTESTS.md); absent = the defaults, switched off */
  contests?: ContestConfig;
}

// ---- Referral contests (docs/REFERRAL_CONTESTS.md) ----

export type ContestPeriod = "month" | "year";
export type ContestScope = "overall" | "country";

export interface ContestPeriodRules {
  winners: number; // 0 = no contest in this period
  multipliers: number[]; // per place; a place past the list gets the last one
  minQualified: number;
}

export interface ContestConfig {
  enabled: boolean;
  periods: { month: ContestPeriodRules; year: ContestPeriodRules };
  scopes: ContestScope[];
  maxMultiplier: number;
  autoApprove: boolean;
  excludedCountries: string[];
  /** a prize a revocation after the close takes away passes to the next entry (true, the default) or the place stays vacant */
  reawardOnRevocation?: boolean | null;
  /** input only: the superadmin confirms the rules were reviewed — required to switch contests on */
  confirmRulesReviewed?: boolean;
  rulesReviewedBy?: string | null; // set by the server at the last switch-on
  rulesReviewedAt?: string | null;
  since?: string; // set by the server when contests are switched on
}

/** GET /referral-contests/rules (public). */
export interface ContestRules {
  enabled: boolean;
  periods: { period: ContestPeriod; winners: number; multipliers: number[]; minQualified: number }[];
  scopes: ContestScope[];
  maxMultiplier: number;
  excludedCountries: string[];
  holdDays: number;
  autoApprove: boolean;
  revocationDays: number;
  reawardOnRevocation: boolean;
  startsAt: string | null;
}

export interface ContestGap {
  toNext: number;
  nextRank: number;
  toQualify: number;
}

export interface ContestRank {
  country?: string;
  rank: number; // 0 = no confirmed friends in the period yet
  entries: number;
  qualified: number;
  gap: ContestGap;
}

export interface ContestPeriodStanding {
  period: ContestPeriod;
  startsAt: string;
  endsAt: string;
  minQualified: number;
  winners: number;
  overall: ContestRank | null;
  country: ContestRank | null;
}

export type ContestPrizeStatus = "pending" | "active" | "ended" | "revoked" | "rejected";

export interface ContestPrize {
  contestId: string;
  period: ContestPeriod;
  startsAt: string;
  scope: ContestScope;
  country?: string;
  rank: number;
  qualified: number;
  multiplier: number;
  status: ContestPrizeStatus;
  from: string | null;
  until: string | null;
}

export type ContestAnnounce = "" | "person" | "organization" | "nickname" | "anonymous";

export interface ContestConsent {
  announce: ContestAnnounce;
  personName: string;
  displayName: string;
  publicName: string; // "" = anonymous
  country: string;
  ask: boolean;
}

/** GET /referral-contests/me: the contest card of the Referral bonus page. */
export interface MyContest {
  enabled: boolean;
  periods: ContestPeriodStanding[];
  prizes: ContestPrize[];
  multiplier: number;
  consent: ContestConsent;
}

export interface ContestPublicEntry {
  rank: number;
  name: string; // "" = anonymous
  country: string;
  qualified: number;
}

export interface ContestLeaderboard {
  enabled: boolean;
  period: ContestPeriod;
  country?: string;
  startsAt: string;
  endsAt: string;
  top: ContestPublicEntry[];
  pastWinners: (ContestPublicEntry & { period: ContestPeriod; startsAt: string; scope: ContestScope })[];
}

export interface AdminContestEntry {
  orgId: string;
  orgName: string;
  publicName: string;
  country: string;
  qualified: number;
  amountMinor: number;
  mixed: boolean;
  lastAt: string;
  rank: number;
  flags: string[] | null;
  prizeMultiplier: number | null;
  prizeStatus: "pending" | "active" | "revoked" | "rejected" | null;
  prizeFrom: string | null;
  prizeUntil: string | null;
}

export interface AdminContest {
  id: string;
  period: ContestPeriod;
  startsAt: string;
  endsAt: string;
  scope: ContestScope;
  country: string;
  status: "proposed" | "approved" | "rejected";
  currency: string;
  test: boolean;
  closedAt: string;
  decidedAt: string | null;
  /** places whose prize a revocation after the close took away and nobody got */
  vacantPlaces: number[] | null;
  entries: AdminContestEntry[];
}

export interface AdminContestStandings {
  period: ContestPeriod;
  startsAt: string;
  endsAt: string;
  currency: string;
  rules: ContestPeriodRules;
  entries: AdminContestEntry[];
}

/** The value check of one contest prize (a place's multiplier, or monthly × yearly stacked). */
export interface ContestPrizeValue {
  period: ContestPeriod | "stacked";
  place: number;
  multiplier: number;
  percent: number;
  ok: boolean;
}

export interface ReferralSettings {
  enabled: boolean;
  minPayment: Record<string, number>; // currency -> minor units, monthly equivalent
  maxValuePercent: number;
}

export interface ReferralConfigBody {
  config: ReferralConfig;
  settings?: Partial<ReferralSettings>;
}

export interface ReferralCurrencyValue {
  currency: string;
  earns: boolean;
  minPaymentMinor: number | null;
  maxCountedMinor: number | null;
  features: { feature: string; ratePer100: number; unitMinor: number; percent: number; priced: boolean }[] | null;
  milestones: { feature: string; at: number; priceMinor: number; percent: number; priced: boolean }[] | null;
  steps?: { feature: string; every: number; unitMinor: number; percent: number; priced: boolean }[] | null;
  ratePercent: number;
  milestonePercent: number;
  stepPercent?: number;
  boostSteps?: number;
  boostPercent?: number;
  totalPercent: number;
  maxValueMinor: number | null;
  examples: { monthlyMinor: number; deltas: Record<string, number> | null; valueMinor: number }[] | null;
  prizes?: ContestPrizeValue[] | null;
  prizeStacked?: ContestPrizeValue | null;
  ok: boolean;
  problems: string[] | null;
  notes: string[] | null;
}

/** POST /admin/referrals/resync: organizations looked at, those whose grants changed, those that failed. */
export interface ReferralResyncResult {
  organizations: number;
  changed: number;
  failed: number;
}

export interface ReferralEvaluation {
  config: ReferralConfig;
  settings: ReferralSettings & Record<string, unknown>;
  currencies: ReferralCurrencyValue[] | null;
  ok: boolean;
}

export interface AdminReferralQuery {
  status?: string;
  reason?: string;
  org?: string;
  q?: string;
  limit?: number;
  offset?: number;
}

// An additive grant on an organization: a referral bonus, a milestone or a superadmin comp.
export interface Grant {
  id: string;
  orgId: string;
  feature: string; // entitlement column
  field: string; // entitlement field name
  delta: number | null;
  flag: boolean | null;
  sourceKind: "referral" | "referral_milestone" | "referral_step" | "referral_boost" | "superadmin";
  sourceId: string | null;
  status: "active" | "suspended" | "ended" | "revoked";
  validUntil: string | null;
  note?: string;
  createdAt: string;
}

// The in-app inbox (docs/INBOX.md): system alerts and announcements.
export type InboxSeverity = "info" | "warning" | "problem";
export interface InboxItem {
  id: string;
  orgId?: string; // absent for announcements
  audience: "admins" | "members" | "user" | "user_admins" | "everyone";
  severity: InboxSeverity;
  title: string; // English (the server's text); the web translates known sources from params
  body?: string;
  link?: string; // in-app route to the fix
  source: string; // the alert key, or "announcement"
  params?: Record<string, unknown>;
  read: boolean;
  resolved: boolean;
  resolvedAt?: string;
  createdAt: string;
}
export interface InboxPage {
  items: InboxItem[];
  nextBefore?: string;
}
export interface InboxQuery {
  unread?: boolean;
  severity?: InboxSeverity | "";
  before?: string;
  limit?: number;
}
export interface InboxAnnouncement {
  severity?: "info" | "warning";
  title: string;
  body?: string;
  link?: string;
}

// Requests with threads (docs/REQUESTS.md).
export type RequestType = "more_capacity" | "custom_plan" | "blocked_appeal";
export type RequestStatus = "pending" | "approved" | "rejected" | "withdrawn" | "expired";
export type AppealKind = "target" | "shortcode" | "account" | "organization";
export interface MoreCapacityPayload {
  meter: UsageField;
  amount: number;
  reason?: string;
}
export interface CustomPlanPayload {
  limits?: Partial<Record<UsageField, number>>;
  budget?: string;
  message?: string;
}
export interface BlockedAppealPayload {
  kind: AppealKind;
  value?: string;
  explanation: string;
  attemptId?: string;
}
export type RequestPayload = MoreCapacityPayload | CustomPlanPayload | BlockedAppealPayload;
export interface Request {
  id: string;
  orgId?: string;
  orgName?: string;
  type: RequestType;
  decider: "org_admins" | "superadmins";
  status: RequestStatus;
  requesterId?: string;
  requesterEmail?: string;
  requesterName?: string;
  title: string;
  payload: Record<string, unknown>;
  result?: Record<string, unknown>;
  parentId?: string;
  decidedBy?: string;
  decidedAt?: string;
  expiresAt?: string;
  closedAt?: string;
  createdAt: string;
  updatedAt: string;
  comments: number;
}
export interface RequestComment {
  id: string;
  authorId?: string;
  authorEmail?: string;
  authorName?: string;
  authorRole: "requester" | "decider" | "system";
  kind: "comment" | "decision" | "system";
  body: string;
  createdAt: string;
}
export interface RequestThread extends Request {
  thread: RequestComment[];
  forwardedTo?: string;
  canComment: boolean;
  canWithdraw: boolean;
  canDecide: boolean;
  isRequester: boolean;
}
export interface RequestPage {
  requests: Request[];
  total: number;
}
export interface RequestQuery {
  box?: "mine" | "decide";
  status?: RequestStatus | "closed" | "";
  type?: RequestType | "";
  limit?: number;
  offset?: number;
}
export interface RequestGrant {
  feature: string;
  delta?: number;
  flag?: boolean;
  validUntil?: string;
  note?: string;
}
export interface RequestDecision {
  comment?: string;
  forward?: boolean; // more_capacity: false = approve without forwarding to lnk.by
  grants?: RequestGrant[]; // custom_plan: superadmin comps
  plan?: number; // custom_plan: move the organization to this plan
}

// "Ask lnk.by", the AI help assistant (docs/HELP_ASSISTANT.md).
export interface AssistantAllowance {
  configured: boolean; // the server has an API key
  available: boolean; // configured and the organization's allowance is not 0
  limit: number; // questions a month, bonus included; -1 = unlimited, 0 = not on the plan
  bonus: number;
  used: number;
  remaining: number; // -1 = unlimited
  month: string; // YYYY-MM (UTC)
  plan: string;
}

export interface AssistantTurn {
  role: "user" | "assistant";
  text: string;
}

export interface AssistantAnswer {
  answer: string; // Markdown, no HTML
  handover: boolean; // the assistant couldn't help: offer Contact support
  used: number;
  limit: number;
  remaining: number;
  toolCalls: number;
  truncated?: boolean;
}

export interface AssistantPlatformUsage {
  configured: boolean;
  model: string;
  month: string;
  questions: number;
  organizations: number;
  top: { orgId: string; name: string; questions: number }[];
}

// Conversion tracking (docs/CONVERSIONS.md).
export type ConversionModel = "last" | "first";
export interface ConversionSettings {
  enabled: boolean; // the default for links set to "inherit"
  model: ConversionModel;
  windowDays: number; // 1..365
}
/** GET /organizations/:id/conversion-settings: the settings plus the plan's allowance this month (UTC). */
export interface ConversionSettingsView extends ConversionSettings {
  available: boolean;
  limit: number; // -1 = unlimited
  used: number;
  month: string; // YYYY-MM
}
export interface ConversionKey {
  id: string;
  name: string;
  key: string; // lnkpk_…, public by design
  allowedOrigins: string[];
  createdAt: string;
  lastUsedAt?: string;
  expiresAt?: string; // set by a rotation
  revokedAt?: string;
}
export interface ConversionCounts {
  clicks: number;
  leads: number;
  sales: number;
  refunds: number;
  revenue: Record<string, number>; // currency -> net minor units
}
export interface ConversionRow extends ConversionCounts {
  value: string;
}
export type ConversionDim = "link" | "campaign" | "country" | "device" | "qr";
export interface ConversionReport extends ConversionCounts {
  from: string;
  to: string;
  tz: string;
  historyFrom?: string;
  unverified: number;
  customers: number;
  currencies: { currency: string; sales: number; refunds: number; net: number }[];
  byDay: (ConversionCounts & { date: string })[];
  breakdowns: Partial<Record<ConversionDim, ConversionRow[]>>;
}

// Link health monitoring and failover (docs/LINK_HEALTH.md).
/** How a host is monitored for the organization: its own slot, a free gift (another customer monitors it), on the house, or not. */
export type MonitoringCoverage = "own" | "gift" | "house" | "";
export type HealthState = "unknown" | "up" | "down" | "unverifiable";
export type HealthCause = "" | "unreachable" | "failing" | "gone" | "unverifiable";

export interface MonitoringQuota {
  limit: number; // plan + bonus; -1 = unlimited
  plan: number;
  bonus: number; // from grants (the referral prize 🎁)
  used: number;
  intervalMinutes: number;
  slotFree: boolean;
}

export interface MonitoredHost {
  host: string;
  coverage: MonitoringCoverage;
  slot: boolean;
  overQuota: boolean;
  links: number;
  broken: number;
  state: HealthState;
  cause?: HealthCause;
  lastStatus?: number;
  lastCheckedAt?: string | null;
  addedAt?: string | null;
  stopped?: boolean;
}

export interface MonitoredHostsPage {
  quota: MonitoringQuota;
  hosts: MonitoredHost[];
}

export interface CoverageInfo {
  host: string;
  monitorable: boolean;
  coverage: MonitoringCoverage;
  quota: MonitoringQuota;
  entitled: boolean;
  overQuota?: boolean;
}

export interface LinkHealthBadge {
  key: string;
  status: HealthState;
  cause?: HealthCause;
  coverage: MonitoringCoverage;
  failover?: boolean;
}

export interface LinkHealthStatus {
  monitored: boolean;
  coverage: MonitoringCoverage;
  status: HealthState;
  cause?: HealthCause;
  lastStatus?: number;
  lastError?: string;
  lastCheckedAt?: string | null;
  changedAt?: string | null;
  failover?: string | null; // the backup in use; "" = the unavailable page
  host: string;
}

export interface LinkHealth {
  key: string;
  settings: { backups: string[]; unavailablePage: boolean };
  status: LinkHealthStatus;
  coverageInfo: CoverageInfo;
}

export interface LinkHealthInput {
  monitor?: boolean;
  backups: string[];
  unavailablePage: boolean;
}
