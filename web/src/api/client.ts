// A thin, typed fetch wrapper around the lnk.by API. It attaches the session token and the
// active-org header, and maps non-2xx responses to a thrown ApiError carrying the status.

import { session } from "../lib/session";
import { t } from "../lib/i18n";
import { localZone } from "../lib/period";
import { scopeQuery } from "../lib/orgScope";
import type { VisitorPeriod } from "../lib/visitors";
import { encodeFilters, type StatsFilters } from "../lib/statsFilters";
import type { ClickCounts } from "../lib/clickLimits";
import type { FraudDay } from "../lib/fraudTrend";
import type {
  FlowKind,
  FlowReport,
  AdminPaymentPage,
  AdminPaymentQuery,
  AdminSubscription,
  RefundResult,
  AdminOrg,
  AuditArchiveFile,
  AuditPage,
  AuditQuery,
  AuditStats,
  AuditStatsParams,
  BillingCatalog,
  BillingPeriod,
  BillingPreview,
  BillingSettings,
  Choices,
  BillingState,
  CheckoutResult,
  PaymentChoice,
  PaymentOptions,
  ProviderRule,
  ProviderRulesView,
  FeatureInfo,
  FeatureOption,
  Payment,
  PlanAccess,
  PlanComparison,
  PlanComposition,
  PlanPrice,
  SavedPlan,
  Subscription,
  SubscriptionTermInput,
  APIToken,
  APITokenList,
  FormSubmission,
  NotificationDelivery,
  CoverageInfo,
  InboxAnnouncement,
  LinkHealth,
  LinkHealthBadge,
  LinkHealthInput,
  MonitoredHostsPage,
  InboxItem,
  InboxPage,
  InboxQuery,
  Request as LnkRequest,
  RequestDecision,
  RequestPage,
  RequestPayload,
  RequestQuery,
  RequestThread,
  RequestType,
  NotificationEventType,
  NotificationList,
  NotificationPresetInfo,
  NotificationPreview,
  NotificationPreviewInput,
  NotificationSubscription,
  NotificationSubscriptionInput,
  AdminUser,
  Campaign,
  Customer,
  Entitlements,
  EntitlementBundle,
  InvitationDisplay,
  LandingPage,
  LoginResult,
  Me,
  Member,
  Organization,
  OrgContentCounts,
  OrgDeleteImpact,
  OrgRole,
  ProtectedEntry,
  ProtectionKind,
  ProtectionStatus,
  BlockedAttempt,
  PageInput,
  PageTemplate,
  PendingInvitation,
  PendingSuperadminInvite,
  Plan,
  Router,
  RouterBranch,
  Setting,
  ShortURL,
  LinkSettings,
  ConversionKey,
  ConversionReport,
  ConversionSettings,
  ConversionSettingsView,
  ImportReport,
  LinkPreview,
  LinkPreviewOverride,
  LinkPreviewState,
  PreviewSettings,
  VisitorSettings,
  StorageUsage,
  OrgUsage,
  Stats,
  StatsSummary,
  GeoStatus,
  LiveStats,
  DecayStats,
  SummaryParams,
  ExportTable,
  QRCode,
  Status,
  Superadmin,
  AdminReferralQuery,
  Grant,
  Referral,
  ReferralConfigBody,
  ReferralEvaluation,
  ReferralResyncResult,
  ReferralLink,
  ReferralTerms,
  AdminContest,
  AdminContestStandings,
  ContestAnnounce,
  ContestLeaderboard,
  ContestPeriod,
  ContestRules,
  MyContest,
  AssistantAllowance,
  AssistantAnswer,
  AssistantPlatformUsage,
  AssistantTurn,
} from "./types";

// Where the SPA reaches the API. Runtime config (window.__ENV__.apiBase, injected by env-config.js)
// wins so ONE build works in any deployment: "" = same origin (UI served by the API server), "/api"
// = the dev vite proxy, or an absolute origin like "https://api.302.ws" when the SPA is on a CDN.
// Falls back to the build-time VITE_API_BASE, then the dev proxy default.
const runtimeApiBase = (window as unknown as { __ENV__?: { apiBase?: string } }).__ENV__?.apiBase;
export const BASE = (runtimeApiBase ?? import.meta.env.VITE_API_BASE ?? "/api").replace(/\/$/, "");

export class ApiError extends Error {
  status: number;
  /** the parsed error body, for endpoints that explain a refusal (e.g. PUT /admin/referral-bonus) */
  data?: unknown;
  constructor(status: number, message: string, data?: unknown) {
    super(message);
    this.status = status;
    this.name = "ApiError";
    this.data = data;
  }
}

interface RequestOptions {
  method?: string;
  body?: unknown;
  /** attach the X-Org-Id header from the active org (org-scoped endpoints) */
  orgScoped?: boolean;
  /** with orgScoped: this organization instead of the active one (e.g. the referral link's bonus org) */
  orgId?: string;
  /** send even without a token (public endpoints like POST /shorturls, /dev/login) */
  anonymous?: boolean;
}

async function request<T>(path: string, opts: RequestOptions = {}): Promise<T> {
  const headers: Record<string, string> = {};
  const token = session.token;
  if (token && !opts.anonymous) headers["Authorization"] = `Bearer ${token}`;
  const org = opts.orgId || session.orgId;
  if (opts.orgScoped && org) headers["X-Org-Id"] = org;

  let body: BodyInit | undefined;
  if (opts.body !== undefined) {
    headers["Content-Type"] = "application/json";
    body = JSON.stringify(opts.body);
  }

  const res = await fetch(BASE + path, { method: opts.method ?? "GET", headers, body });
  const text = await res.text();
  // Parse any JSON body (objects or arrays); fall back to the raw text otherwise.
  let data: unknown = text;
  if (text) {
    try {
      data = JSON.parse(text);
    } catch {
      data = text;
    }
  }

  if (!res.ok) {
    // A 401 on an authenticated call means the token is invalid/expired. Drop the stale
    // session so the UI falls back to the signed-out state instead of looking logged-in.
    if (res.status === 401 && token && !opts.anonymous) {
      session.signOut();
    }
    const errObj = data as { error?: string; note?: string } | null;
    const message = (errObj && typeof errObj === "object" && errObj.error) || res.statusText || t("Request failed.");
    // A 403 whose error names an account status means this account is blocked/cancelled — surface it
    // globally so the app shows a "you're blocked" screen instead of a pile of failed requests.
    if (res.status === 403 && token && !opts.anonymous && typeof message === "string" && message.startsWith("account ")) {
      window.dispatchEvent(new CustomEvent("account-blocked", { detail: { message, note: errObj?.note ?? "" } }));
    }
    throw new ApiError(res.status, message, data);
  }
  return data as T;
}

export const api = {
  devLogin: (email: string) =>
    request<LoginResult>("/dev/login", { method: "POST", body: { email }, anonymous: true }),

  config: () => request<{ shortUrlBase: string; authMode: string; oauthProviders: string[]; passwordMinLength: number; passwordRequireMixed: boolean; mailEnabled: boolean; linkPasswordRememberSeconds?: number }>("/config", { anonymous: true }),

  // --- local auth (AUTH_MODE=local): the server is the identity provider ---
  signup: (email: string, name: string, password: string) =>
    request<{ accessToken?: string; message?: string; sub?: string; email?: string }>("/auth/signup", { method: "POST", body: { email, name, password }, anonymous: true }),
  login: (email: string, password: string) =>
    request<{ accessToken: string; sub: string; email: string }>("/auth/login", { method: "POST", body: { email, password }, anonymous: true }),
  logout: () => request<unknown>("/auth/logout", { method: "POST" }).catch(() => {}),
  verifyEmail: (token: string) =>
    request<{ accessToken: string; sub: string; email: string }>("/auth/verify-email", { method: "POST", body: { token }, anonymous: true }),
  resendVerification: (email: string) =>
    request<{ message: string }>("/auth/resend-verification", { method: "POST", body: { email }, anonymous: true }),
  requestReset: (email: string) =>
    request<{ message: string }>("/auth/request-reset", { method: "POST", body: { email }, anonymous: true }),
  resetPassword: (token: string, password: string) =>
    request<{ message: string }>("/auth/reset", { method: "POST", body: { token, password }, anonymous: true }),
  // passwordless: email a one-time sign-in code, then verify it
  requestCode: (email: string) =>
    request<{ message: string }>("/auth/request-code", { method: "POST", body: { email }, anonymous: true }),
  verifyCode: (email: string, code: string) =>
    request<{ accessToken: string; sub: string; email: string }>("/auth/verify-code", { method: "POST", body: { email, code }, anonymous: true }),
  // linked social accounts (authenticated)
  listIdentities: () => request<{ provider: string; email: string }[]>("/auth/identities"),
  linkToken: () => request<{ linkToken: string }>("/auth/link-token", { method: "POST" }),
  // API tokens of the active organization (session only; an admin sees everyone's)
  listAPITokens: () => request<APITokenList>("/apitokens", { orgScoped: true }),
  createAPIToken: (name: string, expiresIn: string) =>
    request<APIToken & { token: string }>("/apitokens", { method: "POST", body: { name, expiresIn }, orgScoped: true }),
  deleteAPIToken: (id: string) => request<unknown>(`/apitokens/${encodeURIComponent(id)}`, { method: "DELETE", orgScoped: true }),

  // Notifications of the active organization (members read, admins manage)
  notificationPresets: () => request<{ presets: NotificationPresetInfo[]; prelude: string }>("/notifications/presets"),
  notificationEventTypes: () => request<{ eventTypes: NotificationEventType[]; specVersion: string }>("/notifications/event-types"),
  listNotifications: () => request<NotificationList>("/notifications/subscriptions", { orgScoped: true }),
  createNotification: (in_: NotificationSubscriptionInput) =>
    request<NotificationSubscription>("/notifications/subscriptions", { method: "POST", body: in_, orgScoped: true }),
  updateNotification: (id: string, in_: NotificationSubscriptionInput) =>
    request<NotificationSubscription>(`/notifications/subscriptions/${encodeURIComponent(id)}`, { method: "PUT", body: in_, orgScoped: true }),
  deleteNotification: (id: string) =>
    request<unknown>(`/notifications/subscriptions/${encodeURIComponent(id)}`, { method: "DELETE", orgScoped: true }),
  rotateNotificationSecret: (id: string) =>
    request<{ secret: string }>(`/notifications/subscriptions/${encodeURIComponent(id)}/rotate-secret`, { method: "POST", orgScoped: true }),
  testNotification: (id: string) =>
    request<NotificationDelivery>(`/notifications/subscriptions/${encodeURIComponent(id)}/test`, { method: "POST", orgScoped: true }),
  previewNotification: (in_: NotificationPreviewInput) =>
    request<NotificationPreview>("/notifications/preview", { method: "POST", body: in_, orgScoped: true }),
  notificationDeliveries: (id: string, status?: string, before?: string) => {
    const q = new URLSearchParams();
    if (status) q.set("status", status);
    if (before) q.set("before", before);
    const qs = q.toString();
    return request<{ deliveries: NotificationDelivery[] }>(`/notifications/subscriptions/${encodeURIComponent(id)}/deliveries${qs ? "?" + qs : ""}`, { orgScoped: true });
  },
  notificationDelivery: (id: string) => request<NotificationDelivery>(`/notifications/deliveries/${encodeURIComponent(id)}`, { orgScoped: true }),
  retryNotificationDelivery: (id: string) =>
    request<NotificationDelivery>(`/notifications/deliveries/${encodeURIComponent(id)}/retry`, { method: "POST", orgScoped: true }),

  // A form page's stored submissions
  pageSubmissions: (pageId: string, before?: string) =>
    request<{ submissions: FormSubmission[]; total: number }>(
      `/landingpages/${encodeURIComponent(pageId)}/submissions${before ? "?before=" + encodeURIComponent(before) : ""}`, { orgScoped: true }),
  deletePageSubmissions: (pageId: string, ids?: string[]) =>
    request<{ deleted: number }>(`/landingpages/${encodeURIComponent(pageId)}/submissions`, { method: "DELETE", body: ids ? { ids } : undefined, orgScoped: true }),
  pageSubmissionsCSV: async (pageId: string): Promise<{ blob: Blob; name: string }> => {
    const headers: Record<string, string> = {};
    if (session.token) headers["Authorization"] = `Bearer ${session.token}`;
    if (session.orgId) headers["X-Org-Id"] = session.orgId;
    const res = await fetch(`${BASE}/landingpages/${encodeURIComponent(pageId)}/submissions?format=csv`, { headers });
    if (!res.ok) {
      const body = await res.json().catch(() => ({}));
      throw new ApiError(res.status, (body as { error?: string }).error || t("Export failed."));
    }
    const m = /filename="([^"]+)"/.exec(res.headers.get("Content-Disposition") ?? "");
    return { blob: await res.blob(), name: m?.[1] ?? "submissions.csv" };
  },
  // a 30-day token for the browser extension, handed over on /extension/connect
  extensionToken: () => request<{ accessToken: string; email: string; expiresIn: number }>("/auth/extension-token", { method: "POST" }),
  unlinkIdentity: (provider: string) => request<unknown>(`/auth/identities/${provider}`, { method: "DELETE" }),

  me: () => request<Me>("/me"),

  listOrganizations: () => request<Organization[]>("/organizations"),

  getOrganization: (id: string) => request<Organization>(`/organizations/${id}`),

  createOrganization: (name: string) =>
    request<Organization>("/organizations", { method: "POST", body: { name } }),

  // update replaces fields, so send status alongside the new name
  updateOrganization: (id: string, body: { name: string; status: Status }) =>
    request<Organization>(`/organizations/${id}`, { method: "PUT", body }),

  // Cascade-deletes the org + content; returns the caller's fresh personal org if they were re-homed.
  deleteOrganization: (id: string) =>
    request<{ rehomed: number; newOrgId: string | null }>(`/organizations/${id}`, { method: "DELETE", orgScoped: true }),
  orgDeleteImpact: (id: string) =>
    request<OrgDeleteImpact>(`/organizations/${id}/delete-impact`, { orgScoped: true }),
  moveOrgContent: (id: string, body: { targetOrgId?: string; newOrgName?: string }) =>
    request<{ targetOrgId: string; moved: OrgContentCounts }>(`/organizations/${id}/move-content`, { method: "POST", body, orgScoped: true }),

  // --- members (scoped to the given org) ---
  listMembers: (orgId: string) =>
    request<Member[]>(`/organizations/${orgId}/members`, { orgScoped: true }),

  changeMemberRole: (orgId: string, cid: string, role: OrgRole) =>
    request<unknown>(`/organizations/${orgId}/members/${cid}`, { method: "PATCH", body: { role }, orgScoped: true }),

  removeMember: (orgId: string, cid: string) =>
    request<unknown>(`/organizations/${orgId}/members/${cid}`, { method: "DELETE", orgScoped: true }),

  // --- invitations ---
  // creates an invite into the ACTIVE org; returns the token (link is built client-side)
  createInvitation: (email: string, role: OrgRole) =>
    request<{ token: string }>("/invitations", {
      method: "POST",
      body: { email, role },
      orgScoped: true,
    }),

  describeInvitation: (token: string) =>
    request<InvitationDisplay>(`/invitations/${token}`, { anonymous: true }),

  acceptInvitation: (token: string) =>
    request<{ organizationId: string }>("/invitations/accept", { method: "POST", body: { token } }),

  // outstanding invitations in the active org (admin) + cancel one
  listInvitations: () => request<PendingInvitation[]>("/invitations", { orgScoped: true }),

  cancelInvitation: (token: string) =>
    request<unknown>(`/invitations/${token}`, { method: "DELETE", orgScoped: true }),
  // server-side email delivery of an invite (available when the server has a mail transport)
  sendInvitation: (token: string) =>
    request<{ sent: boolean; to: string }>(`/invitations/${token}/send`, { method: "POST", orgScoped: true }),
  sendSuperadminInvite: (token: string) =>
    request<{ sent: boolean; to: string }>(`/superadmin-invites/${token}/send`, { method: "POST" }),

  entitlements: (orgId: string) => request<Entitlements>(`/organizations/${orgId}/entitlements`, { orgScoped: true, orgId }),
  /** How much of its plan the organization has used (docs/USAGE.md); campaign adds "links in this campaign". */
  // Link health monitoring and failover (docs/LINK_HEALTH.md).
  monitoredHosts: () => request<MonitoredHostsPage>("/monitoring/hosts", { orgScoped: true }),
  monitorHost: (host: string) => request<MonitoredHostsPage>("/monitoring/hosts", { method: "POST", body: { host }, orgScoped: true }),
  unmonitorHost: (host: string) => request<void>(`/monitoring/hosts/${encodeURIComponent(host)}`, { method: "DELETE", orgScoped: true }),
  monitoringCoverage: (target: string) => request<CoverageInfo>(`/monitoring/coverage?target=${encodeURIComponent(target)}`, { orgScoped: true }),
  linkHealthBadges: () => request<{ links: LinkHealthBadge[] }>("/link-health", { orgScoped: true }).then((r) => r.links),
  linkHealth: (key: string) => request<LinkHealth>(`/shorturls/${encodeURIComponent(key)}/health`, { orgScoped: true }),
  setLinkHealth: (key: string, in_: LinkHealthInput) =>
    request<LinkHealth>(`/shorturls/${encodeURIComponent(key)}/health`, { method: "PUT", body: in_, orgScoped: true }),
  // The in-app inbox (docs/INBOX.md): the active organization's items the caller may see + personal ones.
  inbox: (q: InboxQuery = {}) => {
    const p = new URLSearchParams();
    if (q.unread) p.set("unread", "true");
    if (q.severity) p.set("severity", q.severity);
    if (q.before) p.set("before", q.before);
    if (q.limit) p.set("limit", String(q.limit));
    const qs = p.toString();
    return request<InboxPage>(`/inbox${qs ? `?${qs}` : ""}`, { orgScoped: true });
  },
  inboxUnreadCount: () => request<{ count: number }>("/inbox/unread-count", { orgScoped: true }).then((r) => r.count),
  markInboxRead: (id: string) => request<void>(`/inbox/${encodeURIComponent(id)}/read`, { method: "POST", orgScoped: true }),
  markInboxAllRead: () => request<void>("/inbox/read-all", { method: "POST", orgScoped: true }),
  inboxMutes: () => request<{ keys: string[] }>("/inbox/mutes").then((r) => r.keys),
  muteInbox: (key: string) => request<void>("/inbox/mute", { method: "POST", body: { key } }),
  unmuteInbox: (key: string) => request<void>("/inbox/unmute", { method: "POST", body: { key } }),
  postAnnouncement: (a: InboxAnnouncement) => request<InboxItem>("/inbox/announcements", { method: "POST", body: a }),

  // Requests with threads (docs/REQUESTS.md): a new request belongs to the active organization.
  requests: (q: RequestQuery = {}) => {
    const p = new URLSearchParams();
    if (q.box) p.set("box", q.box);
    if (q.status) p.set("status", q.status);
    if (q.type) p.set("type", q.type);
    if (q.limit) p.set("limit", String(q.limit));
    if (q.offset) p.set("offset", String(q.offset));
    const qs = p.toString();
    return request<RequestPage>(`/requests${qs ? `?${qs}` : ""}`);
  },
  requestSummary: () => request<{ toDecide: number; mineOpen: number }>("/requests/summary"),
  request: (id: string) => request<RequestThread>(`/requests/${encodeURIComponent(id)}`),
  createRequest: (type: RequestType, payload: RequestPayload, opts: { noOrg?: boolean } = {}) =>
    request<LnkRequest>("/requests", { method: "POST", body: { type, payload }, orgScoped: !opts.noOrg }),
  commentRequest: (id: string, body: string) =>
    request<RequestThread>(`/requests/${encodeURIComponent(id)}/comments`, { method: "POST", body: { body } }),
  withdrawRequest: (id: string) => request<RequestThread>(`/requests/${encodeURIComponent(id)}/withdraw`, { method: "POST" }),
  approveRequest: (id: string, d: RequestDecision = {}) =>
    request<RequestThread>(`/requests/${encodeURIComponent(id)}/approve`, { method: "POST", body: d }),
  rejectRequest: (id: string, comment?: string) =>
    request<RequestThread>(`/requests/${encodeURIComponent(id)}/reject`, { method: "POST", body: { comment } }),
  orgUsage: (orgId: string, campaign?: string) =>
    request<OrgUsage>(`/organizations/${orgId}/usage${campaign ? `?campaign=${encodeURIComponent(campaign)}` : ""}`, { orgScoped: true }),
  storageUsage: (orgId: string) => request<StorageUsage>(`/organizations/${orgId}/storage`, { orgScoped: true }),

  // --- effective entitlements + capability overrides (the entitlement tree) ---
  myEntitlements: () => request<Entitlements>("/me/entitlements"),

  memberEntitlements: (orgId: string, cid: string) =>
    request<Entitlements>(`/organizations/${orgId}/members/${cid}/entitlements`, { orgScoped: true }),

  // org's own override bundle (superadmin: grant the org above its plan)
  orgOverride: (orgId: string) =>
    request<EntitlementBundle>(`/organizations/${orgId}/entitlement-override`, { orgScoped: true }),
  setOrgOverride: (orgId: string, b: EntitlementBundle) =>
    request<Entitlements>(`/organizations/${orgId}/entitlement-override`, { method: "PUT", body: b, orgScoped: true }),

  // a member's override bundle (org admin; capped at the org's effective set)
  memberOverride: (orgId: string, cid: string) =>
    request<EntitlementBundle>(`/organizations/${orgId}/members/${cid}/entitlement-override`, { orgScoped: true }),
  setMemberOverride: (orgId: string, cid: string, b: EntitlementBundle) =>
    request<Entitlements>(`/organizations/${orgId}/members/${cid}/entitlement-override`, { method: "PUT", body: b, orgScoped: true }),

  // seed/default bundles (root, anon, def:org:N, def:usr:N) — superadmin
  getBundle: (id: string) => request<EntitlementBundle>(`/entitlements/${encodeURIComponent(id)}`),
  setBundle: (id: string, b: EntitlementBundle) =>
    request<EntitlementBundle>(`/entitlements/${encodeURIComponent(id)}`, { method: "PUT", body: b }),

  // all customers (superadmin: self-scope is nil → full list) — for the comp-a-user picker
  listCustomers: () => request<Customer[]>("/customers"),

  // --- account / org moderation (superadmin) ---
  // daily flagged attempts in tz, split by detector (docs/FRAUD_EVENTS.md)
  fraudTrend: (days = 30, tz = localZone()) =>
    request<FraudDay[]>(`/admin/fraud-trend?${new URLSearchParams({ days: String(days), tz, by: "detector" })}`),
  anonymousFlagged: () => request<{ count: number }>("/admin/anonymous-flagged"),
  listUsers: (status?: string) => request<AdminUser[]>(`/admin/users${status ? `?status=${encodeURIComponent(status)}` : ""}`),
  listAdminOrgs: (status?: string) => request<AdminOrg[]>(`/admin/organizations${status ? `?status=${encodeURIComponent(status)}` : ""}`),
  setCustomerStatus: (cid: string, status: string, note: string) =>
    request<{ status: string; note: string }>(`/customers/${cid}/status`, { method: "PUT", body: { status, note } }),
  setOrgStatus: (orgId: string, status: string, note: string) =>
    request<{ status: string; note: string }>(`/organizations/${orgId}/status`, { method: "PUT", body: { status, note } }),
  getOrgExpectedCountry: (orgId: string) =>
    request<{ expectedCountry: string }>(`/organizations/${orgId}/expected-country`, { orgScoped: true }),
  setOrgExpectedCountry: (orgId: string, expectedCountry: string) =>
    request<{ expectedCountry: string }>(`/organizations/${orgId}/expected-country`, { method: "PUT", body: { expectedCountry }, orgScoped: true }),
  getOrgLinkSettings: (orgId: string) => request<LinkSettings>(`/organizations/${orgId}/link-settings`, { orgScoped: true }),
  setOrgLinkSettings: (orgId: string, body: LinkSettings) =>
    request<LinkSettings>(`/organizations/${orgId}/link-settings`, { method: "PUT", body, orgScoped: true }),
  // conversion tracking (docs/CONVERSIONS.md): settings (members read, admins change) and publishable keys (admins)
  getConversionSettings: (orgId: string) =>
    request<ConversionSettingsView>(`/organizations/${orgId}/conversion-settings`, { orgScoped: true }),
  setConversionSettings: (orgId: string, body: ConversionSettings) =>
    request<ConversionSettingsView>(`/organizations/${orgId}/conversion-settings`, { method: "PUT", body, orgScoped: true }),
  listConversionKeys: (orgId: string) => request<ConversionKey[]>(`/organizations/${orgId}/conversion-keys`, { orgScoped: true }),
  createConversionKey: (orgId: string, body: { name: string; allowedOrigins: string[] }) =>
    request<ConversionKey>(`/organizations/${orgId}/conversion-keys`, { method: "POST", body, orgScoped: true }),
  updateConversionKey: (orgId: string, id: string, body: { name: string; allowedOrigins: string[] }) =>
    request<ConversionKey>(`/organizations/${orgId}/conversion-keys/${encodeURIComponent(id)}`, { method: "PUT", body, orgScoped: true }),
  rotateConversionKey: (orgId: string, id: string) =>
    request<ConversionKey>(`/organizations/${orgId}/conversion-keys/${encodeURIComponent(id)}/rotate`, { method: "POST", orgScoped: true }),
  revokeConversionKey: (orgId: string, id: string) =>
    request<unknown>(`/organizations/${orgId}/conversion-keys/${encodeURIComponent(id)}`, { method: "DELETE", orgScoped: true }),
  getOrgVisitorSettings: (orgId: string) =>
    request<VisitorSettings>(`/organizations/${orgId}/visitor-settings`, { orgScoped: true }),
  setOrgVisitorSettings: (orgId: string, period: VisitorPeriod | null) =>
    request<VisitorSettings>(`/organizations/${orgId}/visitor-settings`, { method: "PUT", body: { period }, orgScoped: true }),
  getOrgPreviewSettings: (orgId: string) =>
    request<PreviewSettings>(`/organizations/${orgId}/preview-settings`, { orgScoped: true }),
  setOrgPreviewSettings: (orgId: string, refreshDays: number | null) =>
    request<PreviewSettings>(`/organizations/${orgId}/preview-settings`, { method: "PUT", body: { refreshDays }, orgScoped: true }),

  // personal (org-less) user entitlements — superadmin comps an individual account
  customerEntitlements: (cid: string) => request<Entitlements>(`/customers/${cid}/entitlements`),
  customerOverride: (cid: string) => request<EntitlementBundle>(`/customers/${cid}/entitlement-override`),
  setCustomerOverride: (cid: string, b: EntitlementBundle) =>
    request<Entitlements>(`/customers/${cid}/entitlement-override`, { method: "PUT", body: b }),
  setCustomerPlan: (cid: string, plan: number) =>
    request<Entitlements>(`/customers/${cid}/plan`, { method: "PUT", body: { plan } }),

  // --- platform settings (superadmin) ---
  listSettings: () => request<Setting[]>("/settings"),

  setSetting: (key: string, value: string) =>
    request<unknown>(`/settings/${encodeURIComponent(key)}`, { method: "PUT", body: { value } }),

  // --- superadmin management (superadmin) ---
  listSuperadmins: () => request<Superadmin[]>("/superadmins"),

  revokeSuperadmin: (cid: string) => request<unknown>(`/superadmins/${cid}`, { method: "DELETE" }),

  listSuperadminInvites: () => request<PendingSuperadminInvite[]>("/superadmin-invites"),

  // Add a superadmin by email: grants now if the account exists ("granted"/"already"), else
  // mints an invitation ("invited", with a token).
  addSuperadmin: (email: string) =>
    request<{ status: "granted" | "already" | "invited"; token?: string }>("/superadmin-invites", {
      method: "POST",
      body: { email },
    }),

  cancelSuperadminInvite: (token: string) =>
    request<unknown>(`/superadmin-invites/${token}`, { method: "DELETE" }),

  describeSuperadminInvite: (token: string) =>
    request<{ email: string; expired: boolean }>(`/superadmin-invites/${token}`, { anonymous: true }),

  acceptSuperadminInvite: (token: string) =>
    request<{ ok: boolean }>("/superadmin-invites/accept", { method: "POST", body: { token } }),

  // --- brand / short-code protections ---
  listProtections: () => request<ProtectedEntry[]>("/protections", { orgScoped: true }),

  requestProtection: (kind: ProtectionKind, value: string) =>
    request<ProtectedEntry>("/protections", { method: "POST", body: { kind, value }, orgScoped: true }),

  deleteProtection: (id: string) => request<unknown>(`/protections/${id}`, { method: "DELETE", orgScoped: true }),

  // superadmin
  listAllProtections: (status?: ProtectionStatus) =>
    request<ProtectedEntry[]>(`/admin/protections${status ? `?status=${status}` : ""}`),

  approveProtection: (id: string) => request<unknown>(`/protections/${id}/approve`, { method: "POST" }),

  rejectProtection: (id: string, note: string) =>
    request<unknown>(`/protections/${id}/reject`, { method: "POST", body: { note } }),

  listBlocked: (status?: "blocked" | "allowed") =>
    request<BlockedAttempt[]>(`/admin/blocked${status ? `?status=${status}` : ""}`),

  allowBlocked: (id: string, note: string) =>
    request<unknown>(`/admin/blocked/${id}/allow`, { method: "POST", body: { note } }),

  reblockBlocked: (id: string) => request<unknown>(`/admin/blocked/${id}/block`, { method: "POST" }),

  // the plan catalog (public)
  listPlans: () => request<Plan[]>("/plans"),

  // put an org on a plan directly, without payment (superadmin only; customers use billingCheckout)
  setPlan: (orgId: string, plan: number) =>
    request<Entitlements>(`/organizations/${orgId}/plan`, { method: "PUT", body: { plan }, orgScoped: true }),

  // --- billing: prices, quotes, checkout and the subscription of the active org ---
  billingCatalog: (currency?: string) =>
    request<BillingCatalog>(`/billing/catalog${currency ? `?currency=${encodeURIComponent(currency)}` : ""}`, { orgScoped: true }),

  billingQuote: (plan: number, currency: string, period: BillingPeriod) =>
    request<BillingPreview>("/billing/quote", { method: "POST", body: { plan, currency, period }, orgScoped: true }),

  // price an unsaved composition (plan -1 in the quote) and list cheaper plans for everyone
  billingQuoteComposition: (choices: Choices, name: string, currency: string, period: BillingPeriod) =>
    request<BillingPreview>("/billing/quote", { method: "POST", body: { choices, name, currency, period }, orgScoped: true }),

  // custom plans of the active org (org admin): save new, change (a new version when in use), delete a draft
  saveComposedPlan: (name: string, choices: Choices) =>
    request<SavedPlan>("/billing/plans", { method: "POST", body: { name, choices }, orgScoped: true }),

  updateComposedPlan: (plan: number, name: string, choices: Choices) =>
    request<SavedPlan>(`/billing/plans/${plan}`, { method: "PUT", body: { name, choices }, orgScoped: true }),

  deleteComposedPlan: (plan: number) => request<unknown>(`/billing/plans/${plan}`, { method: "DELETE", orgScoped: true }),

  // a plan as composer options (Customize)
  planCompositionOf: (plan: number) => request<PlanComposition>(`/billing/plans/${plan}/composition`, { orgScoped: true }),

  billingCheckout: (plan: number, currency: string, period: BillingPeriod, pay?: PaymentChoice) =>
    request<CheckoutResult>("/billing/checkout", { method: "POST", body: { plan, currency, period, ...pay }, orgScoped: true }),

  // the providers offered for a billing country ("" = pre-fill the country from geo / the org)
  paymentOptions: (country?: string) =>
    request<PaymentOptions>(`/billing/payment-options${country ? `?country=${encodeURIComponent(country)}` : ""}`, { orgScoped: true }),

  // a provider's public browser settings (Paddle's checkout page)
  providerClientConfig: (provider: string) => request<Record<string, string>>(`/billing/providers/${encodeURIComponent(provider)}/client-config`),

  // superadmin: the geo rules choosing payment providers
  providerRules: () => request<ProviderRulesView>("/billing/provider-rules"),

  setProviderRules: (rules: ProviderRule[], defaults: string[]) =>
    request<ProviderRulesView>("/billing/provider-rules", { method: "PUT", body: { rules, default: defaults } }),

  billingState: () => request<BillingState>("/billing/subscription", { orgScoped: true }),

  cancelSubscription: () => request<Subscription>("/billing/subscription/cancel", { method: "POST", orgScoped: true }),

  resumeSubscription: () => request<Subscription>("/billing/subscription/resume", { method: "POST", orgScoped: true }),

  billingPayments: () => request<Payment[]>("/billing/payments", { orgScoped: true }),

  // the fake payment provider's checkout page (development)
  fakeCheckout: (paymentId: string) => request<{ payment: Payment; test: boolean }>(`/billing/fake/checkouts/${paymentId}`),

  fakeCheckoutResult: (paymentId: string, pay: boolean) =>
    request<{ status: "success" | "cancel"; returnPath: string }>(`/billing/fake/checkouts/${paymentId}/${pay ? "pay" : "decline"}`, { method: "POST" }),

  // superadmin dev switches for the fake provider
  setFakeDeclines: (orgId: string, decline: boolean) =>
    request<unknown>(`/billing/fake/decline/${orgId}`, { method: "PUT", body: { decline } }),

  fakeRenewNow: (orgId: string) => request<Subscription>(`/billing/fake/renew/${orgId}`, { method: "POST" }),

  // superadmin: price lists and billing settings
  listPlanPrices: () => request<PlanPrice[]>("/billing/plan-prices"),

  setPlanPrices: (plan: number, prices: PlanPrice[]) =>
    request<PlanPrice[]>(`/plans/${plan}/prices`, { method: "PUT", body: prices }),

  listFeatures: () => request<FeatureInfo[]>("/billing/features"),

  setFeatureOptions: (feature: string, options: FeatureOption[]) =>
    request<FeatureInfo>(`/billing/features/${feature}/options`, { method: "PUT", body: options }),

  planComposition: (currency: string) =>
    request<PlanComparison[]>(`/billing/composition?currency=${encodeURIComponent(currency)}`),

  billingSettings: () => request<BillingSettings>("/billing/settings"),

  setBillingSettings: (s: BillingSettings) => request<BillingSettings>("/billing/settings", { method: "PUT", body: s }),

  // superadmin-only plan catalog management
  // without a plan id the server takes the next one from 1000 up
  createPlan: (p: Omit<Plan, "plan"> & { plan?: number }) => request<Plan>("/plans", { method: "POST", body: p }),

  // who owns, sees and edits a plan, where it is shown, how it is priced, and its name
  setPlanAccess: (plan: number, access: PlanAccess & { name?: string }) =>
    request<Plan>(`/plans/${plan}/access`, { method: "PUT", body: access }),

  updatePlan: (level: number, p: Plan) => request<Plan>(`/plans/${level}`, { method: "PUT", body: p }),

  deletePlan: (level: number) => request<unknown>(`/plans/${level}`, { method: "DELETE" }),

  // the active org's links; all: every org's (superadmin only, ?scope=all)
  listShortURLs: (all?: boolean) => request<ShortURL[]>(`/shorturls${scopeQuery(all)}`, { orgScoped: true }),

  // claim guest ("quick shorten") links made before signing in, into the active org
  claimShortURLs: (keys: string[]) =>
    request<{ claimed: number }>("/shorturls/claim", { method: "POST", body: { keys }, orgScoped: true }),

  // move links to a campaign within the org (campaignId null/"" detaches). Owner-or-admin.
  moveToCampaign: (keys: string[], campaignId: string | null) =>
    request<{ moved: number }>("/shorturls/campaign", { method: "POST", body: { keys, campaignId }, orgScoped: true }),

  // bulk import from CSV: a dry run reports every row without creating; the real run creates the valid
  // rows. campaignId is the default campaign for rows that name none. Dates without a zone are read in
  // the browser's zone (what the person typed them in).
  importShortURLs: (csv: string, opts: { dryRun: boolean; campaignId?: string | null }) => {
    const q = new URLSearchParams({ tz: localZone() });
    if (opts.dryRun) q.set("dryRun", "1");
    if (opts.campaignId) q.set("campaignId", opts.campaignId);
    return request<ImportReport>(`/shorturls/import?${q}`, { method: "POST", body: { csv }, orgScoped: true });
  },
  importTemplateUrl: () => `${BASE}/shorturls/import/template`,

  listCampaigns: (all?: boolean) => request<Campaign[]>(`/campaigns${scopeQuery(all)}`, { orgScoped: true }),

  getCampaign: (id: string) => request<Campaign>(`/campaigns/${id}`, { orgScoped: true }),

  createCampaign: (name: string) =>
    request<Campaign>("/campaigns", { method: "POST", body: { name }, orgScoped: true }),

  // UpdateOwned replaces fields (owner is preserved server-side), so send status too.
  updateCampaign: (id: string, body: { name: string; status: Status }) =>
    request<Campaign>(`/campaigns/${id}`, { method: "PUT", body, orgScoped: true }),

  deleteCampaign: (id: string) => request<unknown>(`/campaigns/${id}`, { method: "DELETE", orgScoped: true }),

  createShortURL: (
    input: { target: string; key?: string; validFrom?: string; validUntil?: string; campaignId?: string; landingPageId?: string; utmPassthrough?: "inherit" | "on" | "off"; conversionTracking?: "inherit" | "on" | "off" },
    opts?: { anonymous?: boolean },
  ) =>
    request<ShortURL>("/shorturls", {
      method: "POST",
      body: input,
      orgScoped: !opts?.anonymous,
      anonymous: opts?.anonymous,
    }),

  deleteShortURL: (key: string) => request<unknown>(`/shorturls/${encodeURIComponent(key)}`, { method: "DELETE", orgScoped: true }),

  getShortURL: (key: string) => request<ShortURL>(`/shorturls/${encodeURIComponent(key)}`, { orgScoped: true }),
  // The update replaces the record (owner aside), so callers send the full current object with edits.
  updateShortURL: (key: string, body: Partial<ShortURL>) =>
    request<ShortURL>(`/shorturls/${encodeURIComponent(key)}`, { method: "PUT", body, orgScoped: true }),

  stats: (key: string) => request<Stats>(`/shorturls/${key}/stats`, { orgScoped: true }),
  // lifetime clicks of every link of the active org (what stats(key).total reports), today's and this hour's
  // (UTC; only when the plan has daily / hourly stats, else left out), and the click-limit use of the links
  // that have a limit (human clicks, as the redirect counts them), in one call. all: every org's links (the
  // platform view, superadmin only), to match listShortURLs(true)
  statsTotals: (all?: boolean) =>
    request<Partial<ClickCounts>>(`/stats/totals${all ? "?platform=1" : ""}`, { orgScoped: true }).then((r): ClickCounts => ({
      totals: r.totals ?? {},
      ...(r.today ? { today: r.today } : {}),
      ...(r.hour ? { hour: r.hour } : {}),
      limits: r.limits ?? {},
    })),

  // aggregate stats of the active org / a campaign / some links, or the whole platform (superadmin)
  statsSummary: (p: SummaryParams) => {
    const q = new URLSearchParams({ from: p.from, to: p.to, tz: p.tz });
    if (p.platform) q.set("platform", "1");
    if (p.campaign) q.set("campaign", p.campaign);
    if (p.keys?.length) q.set("keys", p.keys.join(","));
    if (p.top) q.set("top", String(p.top));
    if (p.series) q.set("series", p.series);
    if (p.seriesTop) q.set("seriesTop", String(p.seriesTop));
    addFilters(q, p.filters);
    return request<StatsSummary>(`/stats/summary?${q}`, { orgScoped: !p.platform, orgId: p.orgId });
  },

  // the GeoIP database behind country and city statistics (whether cities are collected; whose data)
  statsGeo: () => request<GeoStatus>("/stats/geo"),
  // the conversion funnel and revenue of the scope (GET /stats/conversions; needs the plan's conversion tracking)
  statsConversions: (p: SummaryParams) => {
    const q = new URLSearchParams({ from: p.from, to: p.to, tz: p.tz });
    if (p.platform) q.set("platform", "1");
    if (p.campaign) q.set("campaign", p.campaign);
    if (p.keys?.length) q.set("keys", p.keys.join(","));
    return request<ConversionReport>(`/stats/conversions?${q}`, { orgScoped: !p.platform, orgId: p.orgId });
  },
  // one CSV row per conversion of the scope (GET /stats/conversions/export)
  conversionsExport: async (p: SummaryParams): Promise<{ blob: Blob; name: string }> => {
    const q = new URLSearchParams({ from: p.from, to: p.to, tz: p.tz });
    if (p.platform) q.set("platform", "1");
    if (p.campaign) q.set("campaign", p.campaign);
    if (p.keys?.length) q.set("keys", p.keys.join(","));
    const headers: Record<string, string> = {};
    if (session.token) headers["Authorization"] = `Bearer ${session.token}`;
    if (session.orgId && !p.platform) headers["X-Org-Id"] = session.orgId;
    const res = await fetch(`${BASE}/stats/conversions/export?${q}`, { headers });
    if (!res.ok) {
      const body = await res.json().catch(() => ({}));
      throw new ApiError(res.status, (body as { error?: string }).error || t("Export failed."));
    }
    const m = /filename="([^"]+)"/.exec(res.headers.get("Content-Disposition") ?? "");
    return { blob: await res.blob(), name: m?.[1] ?? "lnkby-conversions.csv" };
  },

  // the scope's clicks of the last hour, per minute (live view; statsLevel 2)
  statsLive: (p: Omit<SummaryParams, "from" | "to" | "tz" | "top">) => {
    const q = new URLSearchParams();
    if (p.platform) q.set("platform", "1");
    if (p.campaign) q.set("campaign", p.campaign);
    if (p.keys?.length) q.set("keys", p.keys.join(","));
    addFilters(q, p.filters);
    return request<LiveStats>(`/stats/live?${q}`, { orgScoped: !p.platform });
  },

  // clicks by the age of their link (link decay; statsLevel 2). since "created": ignore the range, follow
  // each link created in the last year from its day 0; otherwise the clicks of the range
  statsDecay: (p: SummaryParams & { maxAge?: number; since?: "created" }) => {
    const q = new URLSearchParams({ from: p.from, to: p.to, tz: p.tz });
    if (p.platform) q.set("platform", "1");
    if (p.campaign) q.set("campaign", p.campaign);
    if (p.keys?.length) q.set("keys", p.keys.join(","));
    if (p.maxAge) q.set("maxAge", String(p.maxAge));
    if (p.since) q.set("since", p.since);
    addFilters(q, p.filters);
    return request<DecayStats>(`/stats/decay?${q}`, { orgScoped: !p.platform });
  },

  // where the visits of a router or a landing page went (GET /stats/flows/{kind}/{id})
  // campaign: a router's flow narrowed to visits through that campaign's links (a campaign id, or "none")
  flowReport: (kind: FlowKind, id: string, p: { from: string; to: string; tz: string; campaign?: string }) => {
    const q = new URLSearchParams({ from: p.from, to: p.to, tz: p.tz });
    if (p.campaign) q.set("campaign", p.campaign);
    return request<FlowReport>(`/stats/flows/${kind}/${encodeURIComponent(id)}?${q}`, { orgScoped: true });
  },

  // the same report as CSV rows (date, exit kind, exit, label, clicks)
  flowCSV: async (kind: FlowKind, id: string, p: { from: string; to: string; tz: string; campaign?: string }): Promise<{ blob: Blob; name: string }> => {
    const q = new URLSearchParams({ from: p.from, to: p.to, tz: p.tz, format: "csv" });
    if (p.campaign) q.set("campaign", p.campaign);
    const headers: Record<string, string> = {};
    if (session.token) headers["Authorization"] = `Bearer ${session.token}`;
    if (session.orgId) headers["X-Org-Id"] = session.orgId;
    const res = await fetch(`${BASE}/stats/flows/${kind}/${encodeURIComponent(id)}?${q}`, { headers });
    if (!res.ok) {
      const body = await res.json().catch(() => ({}));
      throw new ApiError(res.status, (body as { error?: string }).error || t("Export failed."));
    }
    const m = /filename="([^"]+)"/.exec(res.headers.get("Content-Disposition") ?? "");
    return { blob: await res.blob(), name: m?.[1] ?? `flow-${kind}-${id}.csv` };
  },

  // a link's QR codes (each encodes <short url>?qr=<ref>); changes: owner or org admin
  // orgId: the link's organization when it isn't the active one (the referral link's QR code)
  listQRCodes: (key: string, orgId?: string) => request<QRCode[]>(`/shorturls/${encodeURIComponent(key)}/qrcodes`, { orgScoped: true, orgId }),
  createQRCode: (key: string, body: { name?: string; ref?: string; config?: unknown }, orgId?: string) =>
    request<QRCode>(`/shorturls/${encodeURIComponent(key)}/qrcodes`, { method: "POST", body, orgScoped: true, orgId }),
  updateQRCode: (key: string, ref: string, body: { name?: string; config?: unknown }, orgId?: string) =>
    request<QRCode>(`/shorturls/${encodeURIComponent(key)}/qrcodes/${encodeURIComponent(ref)}`, { method: "PUT", body, orgScoped: true, orgId }),
  deleteQRCode: (key: string, ref: string, orgId?: string) =>
    request<unknown>(`/shorturls/${encodeURIComponent(key)}/qrcodes/${encodeURIComponent(ref)}`, { method: "DELETE", orgScoped: true, orgId }),

  // target preview (Open Graph) — batch-read for the list, refresh one link on demand
  linkPreviews: (keys: string[]) =>
    request<Record<string, LinkPreview>>(`/link-previews?keys=${encodeURIComponent(keys.join(","))}`, { orgScoped: true }),
  refreshPreview: (key: string) =>
    request<LinkPreview>(`/shorturls/${encodeURIComponent(key)}/preview`, { method: "POST", orgScoped: true }),
  // the owner's custom preview over the captured one (creator or org admin may change it)
  getPreviewState: (key: string) =>
    request<LinkPreviewState>(`/shorturls/${encodeURIComponent(key)}/preview`, { orgScoped: true }),
  setPreviewOverride: (key: string, o: LinkPreviewOverride) =>
    request<LinkPreviewState>(`/shorturls/${encodeURIComponent(key)}/preview`, { method: "PUT", body: o, orgScoped: true }),
  // false = keep this preview (no automatic refresh); the custom values stay as they are
  setPreviewAutoRefresh: (key: string, autoRefresh: boolean) =>
    request<LinkPreviewState>(`/shorturls/${encodeURIComponent(key)}/preview`, { method: "PUT", body: { autoRefresh }, orgScoped: true }),
  resetPreview: (key: string) =>
    request<LinkPreviewState>(`/shorturls/${encodeURIComponent(key)}/preview`, { method: "DELETE", orgScoped: true }),
  uploadPreviewImage: (key: string, file: File, onProgress?: (fraction: number) => void): Promise<LinkPreviewState> =>
    uploadFile<LinkPreviewState>(file, "preview", { ref: key, onProgress }),

  // per-link QR design (arbitrary JSON); GET for any member, PUT for owner/admin
  getQR: (key: string) => request<Record<string, unknown>>(`/shorturls/${encodeURIComponent(key)}/qr`, { orgScoped: true }),

  saveQR: (key: string, design: unknown) =>
    request<unknown>(`/shorturls/${encodeURIComponent(key)}/qr`, { method: "PUT", body: design, orgScoped: true }),

  // Attach (pageId) or detach (null) the landing page a short URL resolves to.
  attachLandingPage: (key: string, landingPageId: string | null) =>
    request<unknown>(`/shorturls/${encodeURIComponent(key)}/landingpage`, {
      method: "PUT",
      body: { landingPageId },
      orgScoped: true,
    }),

  // A scope's statistics as granular rows (GET /stats/export): one table as CSV, or every table the plan
  // allows as JSON or a ZIP of CSVs. Returns the file and the server's file name.
  statsExport: async (p: SummaryParams, format: "csv" | "json" | "zip", table?: ExportTable): Promise<{ blob: Blob; name: string }> => {
    const q = new URLSearchParams({ from: p.from, to: p.to, tz: p.tz, format });
    if (table) q.set("table", table);
    if (p.platform) q.set("platform", "1");
    if (p.campaign) q.set("campaign", p.campaign);
    if (p.keys?.length) q.set("keys", p.keys.join(","));
    addFilters(q, p.filters);
    const headers: Record<string, string> = {};
    if (session.token) headers["Authorization"] = `Bearer ${session.token}`;
    if (session.orgId && !p.platform) headers["X-Org-Id"] = session.orgId;
    const res = await fetch(`${BASE}/stats/export?${q}`, { headers });
    if (!res.ok) {
      const body = await res.json().catch(() => ({}));
      throw new ApiError(res.status, (body as { error?: string }).error || t("Export failed."));
    }
    const m = /filename="([^"]+)"/.exec(res.headers.get("Content-Disposition") ?? "");
    return { blob: await res.blob(), name: m?.[1] ?? `lnkby-stats.${format}` };
  },

  // ---- audit log: the platform's (superadmin, orgId null) or one organization's (its admins) ----
  auditLog: (orgId: string | null, q: AuditQuery) =>
    request<AuditPage>(`${orgId ? `/organizations/${orgId}/audit` : "/audit"}?${auditParams(q)}`),
  // API usage analytics over the log, with the log's scoping (orgId null: the platform, superadmins)
  auditStats: (orgId: string | null, p: AuditStatsParams) => {
    const q = new URLSearchParams({ from: p.from, to: p.to, tz: p.tz });
    for (const f of p.filters ?? []) q.append("filter", f);
    if (p.series) q.set("series", p.series);
    if (p.seriesTop) q.set("seriesTop", String(p.seriesTop));
    if (p.compare) q.set("compare", "previous");
    return request<AuditStats>(`${orgId ? `/organizations/${orgId}/audit/stats` : "/audit/stats"}?${q}`);
  },
  // The whole filtered result as CSV (streamed by the server).
  auditExport: async (orgId: string | null, q: AuditQuery): Promise<{ blob: Blob; name: string }> => {
    const { cursor: _c, offset: _o, limit: _l, ...rest } = q;
    const res = await fetch(`${BASE}${orgId ? `/organizations/${orgId}/audit` : "/audit"}?${auditParams(rest)}&format=csv`, { headers: authHeaders() });
    if (!res.ok) {
      const body = await res.json().catch(() => ({}));
      throw new ApiError(res.status, (body as { error?: string }).error || t("Export failed."));
    }
    const m = /filename="([^"]+)"/.exec(res.headers.get("Content-Disposition") ?? "");
    return { blob: await res.blob(), name: m?.[1] ?? "lnkby-audit.csv" };
  },
  // ---- "Ask lnk.by", the AI help assistant (docs/HELP_ASSISTANT.md) ----
  assistantUsage: () => request<AssistantAllowance>("/assistant/usage", { orgScoped: true }),
  assistantAsk: (question: string, history: AssistantTurn[], page: string) =>
    request<AssistantAnswer>("/assistant/ask", { method: "POST", body: { question, history, page }, orgScoped: true }),
  adminAssistantUsage: () => request<AssistantPlatformUsage>("/admin/assistant-usage"),
  // ---- Referral bonus (docs/REFERRALS.md) ----
  referralTerms: (orgId?: string) =>
    request<ReferralTerms>(`/referral-bonus${orgId ? `?orgId=${encodeURIComponent(orgId)}` : ""}`, { orgScoped: true }),
  referralLink: () => request<ReferralLink>("/me/referral-link", { orgScoped: true }),
  setReferralLinkOrg: (bonusOrgId: string) =>
    request<ReferralLink>("/me/referral-link", { method: "PUT", body: { bonusOrgId }, orgScoped: true }),
  rotateReferralLink: () => request<ReferralLink>("/me/referral-link/rotate", { method: "POST", orgScoped: true }),
  listReferrals: (orgId?: string) =>
    request<Referral[]>(`/referrals${orgId ? `?orgId=${encodeURIComponent(orgId)}` : ""}`, { orgScoped: true }),
  inviteReferral: (email: string, bonusOrgId?: string) =>
    request<{ referral: Referral; sent: boolean }>("/referrals", { method: "POST", body: { email, bonusOrgId }, orgScoped: true }),
  withdrawReferral: (id: string) => request<unknown>(`/referrals/${encodeURIComponent(id)}`, { method: "DELETE", orgScoped: true }),
  claimReferral: (body: { invite: string } | { ref: string }) =>
    request<{ referral: Referral | null }>("/referrals/claim", { method: "POST", body }),
  describeReferralInvite: (token: string) =>
    request<{ referrer: string; email: string; expired: boolean }>(`/referral-invites/${encodeURIComponent(token)}`, { anonymous: true }),
  // superadmin
  adminReferralBonus: () => request<ReferralEvaluation>("/admin/referral-bonus"),
  checkReferralBonus: (body: ReferralConfigBody) =>
    request<ReferralEvaluation>("/admin/referral-bonus/check", { method: "POST", body }),
  saveReferralBonus: (body: ReferralConfigBody) => request<ReferralEvaluation>("/admin/referral-bonus", { method: "PUT", body }),
  adminReferrals: (q: AdminReferralQuery) =>
    request<{ referrals: Referral[] | null; total: number }>(`/admin/referrals?${auditParams(q)}`),
  approveReferral: (id: string) => request<Referral>(`/admin/referrals/${encodeURIComponent(id)}/approve`, { method: "POST" }),
  revokeReferral: (id: string) => request<Referral>(`/admin/referrals/${encodeURIComponent(id)}/revoke`, { method: "POST" }),
  releaseReferralHold: (id: string) => request<Referral>(`/admin/referrals/${encodeURIComponent(id)}/release-hold`, { method: "POST" }),
  runReferralJob: () => request<{ changed: number }>("/admin/referrals/run", { method: "POST" }),
  resyncReferrals: () => request<ReferralResyncResult>("/admin/referrals/resync", { method: "POST" }),
  // ---- Referral contests (docs/REFERRAL_CONTESTS.md) ----
  contestRules: () => request<ContestRules>("/referral-contests/rules", { anonymous: true }),
  contestLeaderboard: (period: ContestPeriod, country?: string) =>
    request<ContestLeaderboard>(`/referral-contests/leaderboard?period=${period}${country ? `&country=${encodeURIComponent(country)}` : ""}`, { anonymous: true }),
  myContest: (orgId: string) => request<MyContest>(`/referral-contests/me?orgId=${encodeURIComponent(orgId)}`, { orgScoped: true }),
  setContestConsent: (orgId: string, body: { announce?: Exclude<ContestAnnounce, "">; displayName?: string }) =>
    request<MyContest>(`/referral-contests/consent?orgId=${encodeURIComponent(orgId)}`, { method: "PUT", body, orgScoped: true }),
  adminContests: (status?: string) => request<AdminContest[]>(`/admin/referral-contests${status ? `?status=${encodeURIComponent(status)}` : ""}`),
  adminContestStandings: (period: ContestPeriod) => request<AdminContestStandings>(`/admin/referral-contests/standings?period=${period}`),
  approveContest: (id: string) => request<unknown>(`/admin/referral-contests/${encodeURIComponent(id)}/approve`, { method: "POST" }),
  rejectContest: (id: string) => request<unknown>(`/admin/referral-contests/${encodeURIComponent(id)}/reject`, { method: "POST" }),
  revokeContestPrize: (id: string, orgId: string) =>
    request<unknown>(`/admin/referral-contests/${encodeURIComponent(id)}/entries/${encodeURIComponent(orgId)}/revoke`, { method: "POST" }),
  closeContestNow: (period: ContestPeriod) => request<unknown>("/admin/referral-contests/close-now", { method: "POST", body: { period } }),
  orgGrants: (orgId: string) => request<Grant[] | null>(`/organizations/${encodeURIComponent(orgId)}/grants`),
  addOrgGrant: (orgId: string, body: { feature: string; delta?: number; flag?: boolean; validUntil?: string; note?: string }) =>
    request<Grant>(`/organizations/${encodeURIComponent(orgId)}/grants`, { method: "POST", body }),
  endOrgGrant: (orgId: string, gid: string) =>
    request<unknown>(`/organizations/${encodeURIComponent(orgId)}/grants/${encodeURIComponent(gid)}`, { method: "DELETE" }),

  // ---- superadmin billing manager ----
  adminPayments: (q: AdminPaymentQuery) => request<AdminPaymentPage>(`/admin/payments?${auditParams(q)}`),
  adminPaymentsExport: async (q: AdminPaymentQuery): Promise<{ blob: Blob; name: string }> => {
    const { limit: _l, offset: _o, ...rest } = q;
    const res = await fetch(`${BASE}/admin/payments.csv?${auditParams(rest)}`, { headers: authHeaders() });
    if (!res.ok) {
      const body = await res.json().catch(() => ({}));
      throw new ApiError(res.status, (body as { error?: string }).error || t("Export failed."));
    }
    const m = /filename="([^"]+)"/.exec(res.headers.get("Content-Disposition") ?? "");
    return { blob: await res.blob(), name: m?.[1] ?? "lnkby-payments.csv" };
  },
  adminOrgSubscription: (orgId: string) =>
    request<{ subscription: AdminSubscription | null; provider: { name: string; test: boolean } | null; fakeDeclines?: boolean }>(
      `/admin/organizations/${encodeURIComponent(orgId)}/subscription`,
    ),
  // amount in minor units (omitted = everything still refundable); the same key never refunds twice
  adminRefund: (paymentId: string, body: { amount?: number; reason: string; cancel: boolean; idempotencyKey: string }) =>
    request<RefundResult>(`/admin/payments/${encodeURIComponent(paymentId)}/refunds`, { method: "POST", body }),
  // superadmin: a fixed term on an organization's subscription (docs/BILLING.md, "Fixed-term subscriptions")
  setSubscriptionTerm: (orgId: string, term: SubscriptionTermInput) =>
    request<{ subscription: AdminSubscription }>(`/admin/organizations/${encodeURIComponent(orgId)}/subscription/term`, {
      method: "PUT",
      body: term,
    }),
  removeSubscriptionTerm: (orgId: string) =>
    request<{ subscription: AdminSubscription }>(`/admin/organizations/${encodeURIComponent(orgId)}/subscription/term`, {
      method: "DELETE",
    }),
  auditArchives: (orgId?: string) =>
    request<{ files: AuditArchiveFile[]; configured: boolean }>(`/audit/archives${orgId ? `?org=${encodeURIComponent(orgId)}` : ""}`),
  // an organization's own archived months (its admins, within the plan window)
  orgAuditArchives: (orgId: string) =>
    request<{ files: AuditArchiveFile[]; configured: boolean; windowDays: number }>(`/organizations/${encodeURIComponent(orgId)}/audit/archives`, { orgScoped: true }),
  // orgId: download through the organization's route (support staff masked for its admins)
  auditArchiveDownload: async (f: AuditArchiveFile, orgId?: string): Promise<Blob> => {
    const path = orgId
      ? `/organizations/${encodeURIComponent(orgId)}/audit/archives/${encodeURIComponent(f.id)}/download`
      : `/audit/archives/${encodeURIComponent(f.id)}/download`;
    const res = await fetch(`${BASE}${path}`, { headers: authHeaders() });
    if (!res.ok) {
      const body = await res.json().catch(() => ({}));
      throw new ApiError(res.status, (body as { error?: string }).error || t("Download failed."));
    }
    return res.blob();
  },

  // ---- pages ----

  pageTemplates: () => request<PageTemplate[]>("/page-templates", { orgScoped: true }),

  listPages: (all?: boolean) => request<LandingPage[]>(`/landingpages${scopeQuery(all)}`, { orgScoped: true }),

  getPage: (id: string) => request<LandingPage>(`/landingpages/${id}`, { orgScoped: true }),

  createPage: (body: PageInput) => request<LandingPage>("/landingpages", { method: "POST", body, orgScoped: true }),

  updatePage: (id: string, body: PageInput) =>
    request<LandingPage>(`/landingpages/${id}`, { method: "PUT", body, orgScoped: true }),

  deletePage: (id: string) => request<unknown>(`/landingpages/${id}`, { method: "DELETE", orgScoped: true }),

  // Attach (routerId) or detach (null) the router a page sources its buttons from.
  attachPageRouter: (pageId: string, routerId: string | null) =>
    request<unknown>(`/landingpages/${pageId}/router`, { method: "PUT", body: { routerId }, orgScoped: true }),

  // Attach (routerId) or detach (null) the router a short link resolves through (transparent).
  attachShortURLRouter: (key: string, routerId: string | null) =>
    request<unknown>(`/shorturls/${encodeURIComponent(key)}/router`, { method: "PUT", body: { routerId }, orgScoped: true }),

  // ---- routers (decision graph of short-URL targets) ----
  listRouters: (all?: boolean) => request<Router[]>(`/routers${scopeQuery(all)}`, { orgScoped: true }),
  getRouter: (id: string) => request<Router>(`/routers/${id}`, { orgScoped: true }),
  createRouter: (body: { name: string; mode?: string; defaultTargetKey?: string | null; branches: RouterBranch[] }) =>
    request<Router>("/routers", { method: "POST", body, orgScoped: true }),
  updateRouter: (id: string, body: { name: string; mode?: string; defaultTargetKey?: string | null; branches: RouterBranch[] }) =>
    request<Router>(`/routers/${id}`, { method: "PUT", body, orgScoped: true }),
  deleteRouter: (id: string) => request<unknown>(`/routers/${id}`, { method: "DELETE", orgScoped: true }),

  // preview returns raw HTML (not JSON), so it bypasses the JSON wrapper
  // lang: which of the page's languages to render ("" = its default). editing: the page editor's preview,
  // with in-place editing marks and placeholders for empty fields.
  previewPage: async (template: string, configuration: Record<string, unknown>, lang = "", editing = false): Promise<string> => {
    const headers: Record<string, string> = { "Content-Type": "application/json" };
    if (session.token) headers["Authorization"] = `Bearer ${session.token}`;
    if (session.orgId) headers["X-Org-Id"] = session.orgId;
    const res = await fetch(BASE + "/page-preview", {
      method: "POST",
      headers,
      body: JSON.stringify({ template, configuration, lang, editing }),
    });
    if (!res.ok) throw new ApiError(res.status, t("Preview failed."));
    return res.text();
  },

  // page image upload (direct to S3 when the server's store is S3), returns { path }
  uploadImage: (file: File, onProgress?: (fraction: number) => void): Promise<{ path: string }> =>
    uploadFile<{ path: string }>(file, "image", { onProgress }),

  // a brochure's PDF (direct to S3 when the server's store is S3); the server renders its pages (seconds)
  // and returns the document as the JSON string the page's "document" field keeps (docs/BROCHURE.md)
  // keepPdf: also keep the PDF itself (cleaned up) for the download button — the page's "pdfDownload";
  // otherwise only the page images are stored
  uploadDocument: (file: File, keepPdf: boolean, onProgress?: (fraction: number) => void): Promise<{ document: string; pages: number }> =>
    uploadFile<{ document: string; pages: number }>(file, "document", { onProgress, ref: keepPdf ? "download" : undefined }),
};

// ---- uploads (docs/UPLOADS.md) ----

/** What an uploaded file is for; the server registers each purpose (image, preview, …). */
export type UploadPurpose = "image" | "preview" | (string & {});

export interface UploadOptions {
  /** what the purpose needs besides the file, e.g. the link of a preview image */
  ref?: string;
  /** called with 0..1 as the file is sent */
  onProgress?: (fraction: number) => void;
}

interface UploadStart {
  direct: boolean;
  id?: string;
  url?: string;
  method?: string;
  headers?: Record<string, string>;
}

/**
 * Uploads a file for a purpose and returns the purpose's answer (image: { path }). The server is asked first
 * (POST /uploads, which also checks the plan's limits): with an S3 store the file is PUT straight to the
 * bucket with a presigned URL — so it isn't capped by API Gateway's ~6 MB body limit — and then completed;
 * otherwise it is posted to the API (POST /uploads/file).
 */
export async function uploadFile<T = unknown>(file: File, purpose: UploadPurpose, opts: UploadOptions = {}): Promise<T> {
  const start = await request<UploadStart>("/uploads", {
    method: "POST",
    orgScoped: true,
    body: { purpose, ref: opts.ref, filename: file.name, size: file.size, contentType: file.type || "application/octet-stream" },
  });
  if (start.direct && start.id && start.url) {
    const put = await send(start.method || "PUT", start.url, start.headers ?? {}, file, opts.onProgress);
    if (put.status < 200 || put.status >= 300) throw new ApiError(put.status, t("Upload failed."));
    return request<T>(`/uploads/${encodeURIComponent(start.id)}/complete`, { method: "POST", orgScoped: true });
  }
  const fd = new FormData();
  fd.append("file", file);
  const q = new URLSearchParams({ purpose });
  if (opts.ref) q.set("ref", opts.ref);
  const headers: Record<string, string> = {};
  if (session.token) headers["Authorization"] = `Bearer ${session.token}`;
  if (session.orgId) headers["X-Org-Id"] = session.orgId;
  const res = await send("POST", `${BASE}/uploads/file?${q}`, headers, fd, opts.onProgress);
  let data: { error?: string } = {};
  try {
    data = JSON.parse(res.text);
  } catch {
    /* not JSON */
  }
  if (res.status < 200 || res.status >= 300) throw new ApiError(res.status, data.error || t("Upload failed."));
  return data as T;
}

// send makes a request whose upload progress can be followed (XMLHttpRequest; fetch can't report it).
function send(method: string, url: string, headers: Record<string, string>, body: Blob | FormData, onProgress?: (fraction: number) => void): Promise<{ status: number; text: string }> {
  if (!onProgress) {
    return fetch(url, { method, headers, body }).then(async (r) => ({ status: r.status, text: await r.text() }));
  }
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    xhr.open(method, url);
    for (const [k, v] of Object.entries(headers)) xhr.setRequestHeader(k, v);
    xhr.upload.onprogress = (e) => {
      if (e.lengthComputable && e.total > 0) onProgress(e.loaded / e.total);
    };
    xhr.onload = () => resolve({ status: xhr.status, text: xhr.responseText });
    xhr.onerror = () => reject(new ApiError(0, t("Upload failed.")));
    xhr.send(body);
  });
}

function authHeaders(): Record<string, string> {
  return session.token ? { Authorization: `Bearer ${session.token}` } : {};
}

// the drill-down filters as repeated filter=dim:value parameters
function addFilters(q: URLSearchParams, f?: StatsFilters) {
  if (f) for (const p of encodeFilters(f)) q.append("filter", p);
}

function auditParams(q: AuditQuery | AdminPaymentQuery | AdminReferralQuery): string {
  const p = new URLSearchParams();
  for (const [k, v] of Object.entries(q)) {
    if (v !== undefined && v !== null && v !== "") p.set(k, String(v));
  }
  return p.toString();
}
