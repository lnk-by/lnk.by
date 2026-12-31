import { useCallback, useEffect, useId, useMemo, useRef, useState, type CSSProperties, type FormEvent, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { useNavigate, useSearchParams } from "react-router-dom";
import { api } from "../api/client";
import { useSession } from "../lib/useSession";
import { anonStore } from "../lib/anonStore";
import { loadEntitlements } from "../lib/entitlements";
import { getLinkPasswordRemember, getShortUrlBase, shortUrl } from "../lib/config";
import { describeRemember, fromParts, REMEMBER_UNITS, toParts, UNIT_SECONDS, type RememberParts, type RememberUnit } from "../lib/remember";
import { UpgradeOrInvite } from "../components/Upgrade";
import { FullActions, UsageMeter, meterFull } from "../components/UsageMeter";
import { LimitNudge } from "../components/LimitNudge";
import { useUsage } from "../lib/useUsage";
import { QRPanel } from "../components/QRPanel";
import { RouterEditor } from "../components/RouterEditor";
import { UtmBuilder } from "../components/UtmBuilder";
import { ConversionTrackingControl, type ConversionTracking } from "../components/ConversionTrackingControl";
import { session } from "../lib/session";
import type { Passthrough } from "../lib/utm";
import { useConfirm } from "../components/Confirm";
import { ShareButtons } from "../components/ShareButtons";
import { ThumbHover } from "../components/ThumbHover";
import { LinkPreviewEditor } from "../components/LinkPreviewEditor";
import { LinkHealthEditor, MonitorOnCreate, type CreateMonitoring } from "../components/LinkHealthEditor";
import { badgeMap, badgeTitle, isBroken, stateIcon } from "../lib/health";
import type { LinkHealthBadge } from "../api/types";
import { ImportLinks } from "../components/ImportLinks";
import { useEscape } from "../lib/useEscape";
import { maybeStartTour } from "../lib/tours";
import { useOverlayClose } from "../lib/useOverlayClose";
import { fmtDate, fmtDateTime, fmtNum, t } from "../lib/i18n";
import type { ShareContent } from "../lib/share";
import { choosesPasswordPage, passwordPageChoice, passwordPages } from "../lib/passwordPage";
import {
  availablePeriods,
  cellText,
  clicksCell,
  inputsOf,
  linkClicks,
  parseLimitInput,
  parseLimits,
  pickPeriod,
  reachedPeriods,
  sortValue,
  tooltipPeriods,
  usageWithLimits,
  warnPeriods,
  type ClickCounts,
  type LimitInputs,
  type LimitPeriod,
  type LimitUsage,
  type LinkClicks,
} from "../lib/clickLimits";
import type { Campaign, ConversionSettingsView, Entitlements, LandingPage, LinkPreview, ShortURL } from "../api/types";
import { OrgCell, OrgScopeSwitch, useOrgScope } from "../components/OrgScope";

interface Row {
  key: string;
  target: string;
  // number = click total; undefined = still loading; null = withheld from guests
  clicks: number | null | undefined;
  created: number; // epoch ms, for sorting + display
  validFrom: number; // epoch ms, 0 when unknown (guest links)
  validUntil: number; // epoch ms, 0 when unknown (guest links)
  campaignId: string | null;
  landingPageId: string | null;
  routerId: string | null;
  hasPassword: boolean;
  organizationId?: string | null; // shown in the superadmin's all-organizations view
}

// The password control of the link editor: a new password to set ("" = keep) and whether to remove the
// current one on save.
interface PasswordEdit {
  pw: string;
  clear: boolean;
}

const PW_MIN = 4; // server: linkpassword.MinLength

const NO_LIMITS: LimitInputs = { total: "", day: "", hour: "" };

// Why a used-up limit refuses the link's clicks, per period (the list badge's tooltip and the editor).
function reachedText(p: LimitPeriod): string {
  switch (p) {
    case "total": return t("The total click limit is used up: the link no longer redirects.");
    case "day": return t("Today's click limit is used up. It resets at midnight UTC.");
    case "hour": return t("This hour's click limit is used up. It resets at the start of the next hour.");
  }
}

// "312 of 1,000 clicks used" / "Today: 3 of 50" / "This hour: 1 of 5".
function usageText(p: LimitPeriod, used: number, limit: number): string {
  const vars = { used: fmtNum(used), limit: fmtNum(limit) };
  switch (p) {
    case "total": return t("{used} of {limit} clicks used", vars);
    case "day": return t("Today: {used} of {limit}", vars);
    case "hour": return t("This hour: {used} of {limit}", vars);
  }
}

type SortCol = "short" | "target" | "campaign" | "clicks" | "created" | "expires";
type LinkStatus = "active" | "scheduled" | "expired";

function linkStatus(from: number, until: number, now: number): LinkStatus {
  if (until && now >= until) return "expired";
  if (from && now < from) return "scheduled";
  return "active";
}

function hostOf(u: string): string {
  try {
    return new URL(u).hostname.replace(/^www\./, "");
  } catch {
    return "";
  }
}

// Build a share message that doesn't read like phishing: lead with the sender's own note, or failing
// that the honest destination, so a shortened link arrives with context instead of bare "click here".
function shareContent(url: string, dest: string, msg: string) {
  const host = hostOf(dest);
  const m = msg.trim();
  return {
    url,
    subject: m || (host ? t("A link to {host}", { host }) : t("A link I wanted to share")),
    body: m ? `${m}\n${url}` : host ? `${t("Link to {host}:", { host })}\n${url}` : url,
  };
}

// Share several links at once: one per line in the body, led by the sender's optional note. The
// body-based channels (email, WhatsApp, native share) carry them all; url is a fallback for the
// url-only channels. Mirrors shareContent() for the single-link case.
function bulkShareContent(urls: string[], msg: string): ShareContent {
  const m = msg.trim();
  const list = urls.join("\n");
  return {
    url: urls[0] ?? "",
    subject: m || t("{count} links", { count: urls.length }),
    body: m ? `${m}\n\n${list}` : list,
  };
}

// The share glyph — shared by the per-row share button and the bulk Share button so they match.
const ShareIcon = (
  <svg viewBox="0 0 24 24" width="15" height="15" fill="currentColor" aria-hidden="true" style={{ display: "block" }}>
    <path d="M18 16.08c-.76 0-1.44.3-1.96.77L8.91 12.7c.05-.23.09-.46.09-.7s-.04-.47-.09-.7l7.05-4.11c.54.5 1.25.81 2.04.81 1.66 0 3-1.34 3-3s-1.34-3-3-3-3 1.34-3 3c0 .24.04.47.09.7L8.04 9.81C7.5 9.31 6.79 9 6 9c-1.66 0-3 1.34-3 3s1.34 3 3 3c.79 0 1.5-.31 2.04-.81l7.12 4.16c-.05.21-.08.43-.08.65 0 1.61 1.31 2.92 2.92 2.92s2.92-1.31 2.92-2.92-1.31-2.92-2.92-2.92z" />
  </svg>
);

// The eye glyph of the password field's press-and-hold "show" button.
const EyeIcon = (
  <svg viewBox="0 0 24 24" width="17" height="17" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" style={{ display: "block" }}>
    <path d="M1 12s4-7 11-7 11 7 11 7-4 7-11 7S1 12 1 12z" />
    <circle cx="12" cy="12" r="3" />
  </svg>
);

// The QR glyph — shared by the per-row and edit-popup action toolbars.
const QrIcon = (
  <svg viewBox="0 0 21 21" width="15" height="15" fill="currentColor" fillRule="evenodd" aria-hidden="true" style={{ display: "block" }}>
    <path d="M0 0h7v7H0z M1 1h5v5H1z M2 2h3v3H2z M14 0h7v7h-7z M15 1h5v5h-5z M16 2h3v3h-3z M0 14h7v7H0z M1 15h5v5H1z M2 16h3v3H2z M9 1h2v2H9z M10 4h1v3h-1z M12 9h2v2h-2z M9 12h2v2H9z M14 14h3v3h-3z M18 10h2v2h-2z M18 14h2v2h-2z M18 18h3v3h-3z M14 19h2v2h-2z M10 18h2v2h-2z M9 9h2v1H9z" />
  </svg>
);

// RouteThumbs shows a smart route's possible destinations as a small fan of overlapping thumbnails
// (the route resolves to one of them per request). Hovering spreads them apart. Renders nothing until
// at least one destination has a cached preview image.
function RouteThumbs({ targets }: { targets: { key: string; image?: string; host: string }[] }) {
  const withImg = targets.filter((x) => x.image).slice(0, 3);
  if (withImg.length === 0) return null;
  const extra = targets.length - withImg.length; // destinations not shown as a thumbnail
  const names = targets.map((x) => x.host || x.key).filter(Boolean);
  return (
    <span className="route-thumbs" title={names.length ? t("Routes to: {destinations}", { destinations: names.join(" · ") }) : undefined}>
      {withImg.map((x, i) => (
        <img key={x.key} className="route-thumb" src={x.image} alt="" loading="lazy" style={{ zIndex: 10 - i }} />
      ))}
      {extra > 0 && <span className="route-more">+{extra}</span>}
    </span>
  );
}

const YEAR_SEC = 365 * 24 * 3600;

// datetime-local inputs use local wall-clock, "YYYY-MM-DDTHH:MM".
function toLocalInput(d: Date): string {
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

function humanDuration(sec: number): string {
  const d = Math.floor(sec / 86400);
  if (d >= 1) return t("{count} days", { count: d });
  const h = Math.floor(sec / 3600);
  if (h >= 1) return t("{count} hours", { count: h });
  return t("{count} minutes", { count: Math.max(1, Math.floor(sec / 60)) });
}

// "Your Pro plan allows a link to stay active for up to 30 days." (plan name unknown → "your current plan")
function capMessage(plan: string | undefined, capSec: number): string {
  const duration = humanDuration(capSec);
  return plan
    ? t("Your {plan} plan allows a link to stay active for up to {duration}.", { plan, duration })
    : t("Your current plan allows a link to stay active for up to {duration}.", { duration });
}

// Remember the campaign + status filters across refreshes and navigation (go to another page and
// back). A ?campaign= deep link (from the campaigns view) still takes precedence on first load.
const LS_CAMPAIGN = "links.filter.campaign";
const LS_STATUS = "links.filter.status";
const LS_PAGESIZE = "links.pageSize";
const LS_CLICKS_PERIOD = "links.clicksPeriod"; // the Clicks column's period: total | day | hour
const PAGE_SIZES = [100, 200, 300, 400, 500];
const DEFAULT_PAGE_SIZE = 100;
const lsGet = (k: string) => {
  try {
    return localStorage.getItem(k) ?? "";
  } catch {
    return "";
  }
};
const lsSet = (k: string, v: string) => {
  try {
    localStorage.setItem(k, v);
  } catch {
    /* storage may be blocked */
  }
};

// Session-scoped view state (selection, page, scroll) so leaving the list and coming back — via the
// browser, the sidebar, a "Back to links" button, or a page's back-to-link — returns to the same view.
const SS_SELECTED = "links.selected";
const SS_PAGE = "links.page";
const SS_SCROLL = "links.scroll";
const ssGet = (k: string) => {
  try {
    return sessionStorage.getItem(k) ?? "";
  } catch {
    return "";
  }
};
const ssSet = (k: string, v: string) => {
  try {
    sessionStorage.setItem(k, v);
  } catch {
    /* storage may be blocked */
  }
};

// Default validity window: start now, end at the plan cap (or a year if uncapped).
function scheduleDefaults(capSec: number): { from: string; until: string } {
  const now = new Date();
  const span = capSec > 0 ? Math.min(capSec, YEAR_SEC) : YEAR_SEC;
  return { from: toLocalInput(now), until: toLocalInput(new Date(now.getTime() + span * 1000)) };
}

export default function Links() {
  const { isLoggedIn } = useSession();
  const navigate = useNavigate();
  const confirm = useConfirm();

  const [rows, setRows] = useState<Row[]>([]);
  const [loading, setLoading] = useState(true);
  // the first-run tour, once the list has rendered
  useEffect(() => (loading ? undefined : maybeStartTour("links")), [isLoggedIn, loading]);
  const [error, setError] = useState<string | null>(null);
  const [input, setInput] = useState("");
  const [customKey, setCustomKey] = useState("");
  const [attempted, setAttempted] = useState(""); // the target of the last create, for an appeal of a refusal
  const [creating, setCreating] = useState(false);
  const [ent, setEnt] = useState<Entitlements | null>(null);
  const [qr, setQr] = useState<{ url: string; key: string } | null>(null);
  const [smart, setSmart] = useState<{ key: string; routerId: string | null; target: string } | null>(null);
  const [sharing, setSharing] = useState<{ urls: string[]; dest: string } | null>(null);
  const [selected, setSelected] = useState<Set<string>>(() => {
    try {
      const a = JSON.parse(ssGet(SS_SELECTED) || "[]");
      return new Set<string>(Array.isArray(a) ? a : []);
    } catch {
      return new Set<string>();
    }
  }); // bulk-op selection, by key — restored on return
  const [copiedN, setCopiedN] = useState(0); // transient "copied N" confirmation
  const [moving, setMoving] = useState(false); // bulk "move to campaign" modal open
  const [importing, setImporting] = useState(false); // CSV import modal open
  const [moveTarget, setMoveTarget] = useState(""); // chosen campaign id ("" = no campaign)
  const [pageSize, setPageSize] = useState(() => {
    const n = Number(lsGet(LS_PAGESIZE));
    return PAGE_SIZES.includes(n) ? n : DEFAULT_PAGE_SIZE;
  });
  const [page, setPage] = useState(() => Number(ssGet(SS_PAGE)) || 1);
  const [previews, setPreviews] = useState<Record<string, LinkPreview>>({});
  const [routerTargets, setRouterTargets] = useState<Record<string, string[]>>({}); // routerId → dest keys
  const [shareMsg, setShareMsg] = useState("");
  const [editing, setEditing] = useState<{
    key: string;
    from: string;
    until: string;
    target: string;
    passthrough: Passthrough;
    conversion: ConversionTracking;
    full: ShortURL;
    saving: boolean;
    error: string | null;
    pw: PasswordEdit;
    pwPage: string; // the custom password page's id, "" = the built-in form
    remember: RememberParts; // "remember the unlock for"; an empty amount = the platform default
    limits: LimitInputs; // the click-limit fields; "" = no limit
  } | null>(null);
  const [newLimits, setNewLimits] = useState<LimitInputs>(NO_LIMITS); // the create form's click limits
  const [newMonitor, setNewMonitor] = useState<CreateMonitoring | null>(null); // the create form's "monitor this host"
  const [health, setHealth] = useState<Record<string, LinkHealthBadge>>({}); // monitored links' health (GET /link-health)
  const [limitUse, setLimitUse] = useState<Record<string, LimitUsage>>({}); // click-limit use by key (GET /stats/totals)
  const [counts, setCounts] = useState<ClickCounts | null>(null); // every link's clicks: total / today / this hour
  const [periodPref, setPeriodPref] = useState(() => lsGet(LS_CLICKS_PERIOD)); // the remembered Clicks period
  const [rememberDefault, setRememberDefault] = useState(43200); // the platform default, seconds (GET /config)
  // Targets of the loaded links, so the UTM fields can suggest values the org already uses.
  const usedTargets = useMemo(() => rows.map((r) => r.target), [rows]);
  const [orgUtmDefault, setOrgUtmDefault] = useState<boolean | null>(null); // org's UTM passthrough default (null = unknown)
  const [orgConversions, setOrgConversions] = useState<ConversionSettingsView | null>(null); // org's conversion tracking (null = unknown)
  // "broken": monitored links that are down or can't be verified (docs/LINK_HEALTH.md)
  const [statusFilter, setStatusFilter] = useState<"" | LinkStatus | "broken">((lsGet(LS_STATUS) as "" | LinkStatus | "broken") || "");
  const [activeRow, setActiveRow] = useState<string | null>(null); // touch: tap ⋯ to reveal a row's toolbar
  const [focusActive, setFocusActive] = useState(true); // the returned-to highlight clears on first interaction
  const [selectedRow, setSelectedRow] = useState<string | null>(null); // last link you interacted with — stays marked
  useEscape(() => setSharing(null), !!sharing);
  useEscape(() => setEditing(null), !!editing);
  const editOverlay = useOverlayClose(() => setEditing(null));
  const shareOverlay = useOverlayClose(() => setSharing(null));
  const [campaigns, setCampaigns] = useState<Campaign[]>([]);
  const [pages, setPages] = useState<LandingPage[]>([]);
  const pwPages = useMemo(() => passwordPages(pages), [pages]);
  const [shortBase, setShortBase] = useState("");
  const [validFrom, setValidFrom] = useState("");
  const [validUntil, setValidUntil] = useState("");
  const [searchParams] = useSearchParams();
  const [query, setQuery] = useState(searchParams.get("q") ?? "");
  // When we arrive from the page editor (?focus=KEY), highlight that row and scroll it into view
  // rather than filtering — so the link is marked within the full list.
  const focusKey = searchParams.get("focus");
  const [campaignFilter, setCampaignFilter] = useState(searchParams.get("campaign") ?? lsGet(LS_CAMPAIGN));
  const usage = useUsage(isLoggedIn && campaignFilter && campaignFilter !== "none" ? campaignFilter : undefined);
  const reloadUsage = usage.reload;
  const scope = useOrgScope();
  const { all: allOrgs, ready: scopeReady } = scope;
  const [sort, setSort] = useState<{ col: SortCol; dir: "asc" | "desc" }>({ col: "created", dir: "desc" });

  const customAllowed = ent?.customKeys ?? false;
  const capSec = ent?.maxTtlSeconds ?? 0;

  const resetSchedule = useCallback((capsec: number) => {
    const d = scheduleDefaults(capsec);
    setValidFrom(d.from);
    setValidUntil(d.until);
  }, []);

  const load = useCallback(async () => {
    setError(null);
    // Keep the restored selection, but drop any keys that no longer exist (e.g. deleted elsewhere).
    const pruneSelection = (keys: string[]) => {
      const live = new Set(keys);
      setSelected((prev) => {
        const n = new Set([...prev].filter((k) => live.has(k)));
        return n.size === prev.size ? prev : n;
      });
    };
    setShortBase(await getShortUrlBase().catch(() => ""));
    void getLinkPasswordRemember().then(setRememberDefault);

    if (!isLoggedIn) {
      setEnt(null);
      resetSchedule(0);
      const anon = anonStore.list();
      setRows(
        anon.map((a) => ({ key: a.key, target: a.target, clicks: null, created: a.createdAt, validFrom: 0, validUntil: 0, campaignId: null, landingPageId: null, routerId: null, hasPassword: false })),
      );
      pruneSelection(anon.map((a) => a.key));
      setLoading(false);
      return;
    }

    setLoading(true);
    try {
      const e = await loadEntitlements(); // also ensures an active org
      setEnt(e);
      resetSchedule(e?.maxTtlSeconds ?? 0);

      // Claim any guest ("quick shorten") links made before signing in: assign them to this
      // account (keys + clicks preserved), then clear the browser store. On failure, keep them so
      // the next load retries.
      const pending = anonStore.list();
      if (pending.length) {
        try {
          await api.claimShortURLs(pending.map((a) => a.key));
          anonStore.clear();
        } catch {
          /* leave the store intact; retried on the next load */
        }
      }

      // the superadmin's all-organizations view lists every org's links, and their campaigns and pages to name them
      const [list, camps, pgs] = await Promise.all([
        api.listShortURLs(allOrgs),
        api.listCampaigns(allOrgs).catch(() => []),
        api.listPages(allOrgs).catch(() => []),
      ]);
      setCampaigns(camps);
      setPages(pgs);
      setRows(
        list.map((s) => ({
          key: s.key,
          target: s.target,
          clicks: undefined,
          created: Date.parse(s.createdAt),
          validFrom: s.validFrom ? Date.parse(s.validFrom) : 0,
          validUntil: s.validUntil ? Date.parse(s.validUntil) : 0,
          campaignId: s.campaignId,
          landingPageId: s.landingPageId,
          routerId: s.routerId,
          hasPassword: !!s.hasPassword,
          organizationId: s.organizationId,
        })),
      );
      pruneSelection(list.map((s) => s.key));
      setLoading(false);

      // target thumbnails (Open Graph), one batch call for all links
      api.linkPreviews(list.map((s) => s.key)).then(setPreviews).catch(() => {});
      // monitored links' health (badges, the "Broken links" filter); the selected organization's only
      if (!allOrgs) api.linkHealthBadges().then((b) => setHealth(badgeMap(b))).catch(() => {});

      // smart-route links: load each referenced router so we can fan out its destinations' thumbnails
      const routerIds = [...new Set(list.map((s) => s.routerId).filter(Boolean) as string[])];
      if (routerIds.length) {
        Promise.allSettled(routerIds.map((id) => api.getRouter(id))).then((res) => {
          const map: Record<string, string[]> = {};
          res.forEach((r, i) => {
            if (r.status === "fulfilled") {
              const keys = [...r.value.branches.map((b) => b.targetKey), r.value.defaultTargetKey].filter(Boolean) as string[];
              map[routerIds[i]] = [...new Set(keys)];
            }
          });
          setRouterTargets(map);
        });
      }

      // fill click totals: every link's lifetime clicks in one call (a link missing from the answer shows 0)
      // and the click-limit use of the links that have a limit (human clicks), from the same call
      // and today's / this hour's when the plan gives them (the Clicks column's period switch)
      const c = await api.statsTotals(allOrgs).catch((): ClickCounts => ({ totals: {}, limits: {} }));
      setRows((prev) => prev.map((r) => ({ ...r, clicks: c.totals[r.key] ?? 0 })));
      setCounts(c);
      setLimitUse(c.limits);
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Failed to load links."));
      setLoading(false);
    }
  }, [isLoggedIn, resetSchedule, allOrgs]);

  useEffect(() => {
    if (scopeReady) void load();
  }, [load, scopeReady]);

  // Persist the filters + page size (localStorage, long-lived) and the selection + page (sessionStorage,
  // this-tab) so they survive a refresh and leaving/returning to this view.
  useEffect(() => lsSet(LS_CAMPAIGN, campaignFilter), [campaignFilter]);
  useEffect(() => lsSet(LS_STATUS, statusFilter), [statusFilter]);
  useEffect(() => lsSet(LS_PAGESIZE, String(pageSize)), [pageSize]);
  useEffect(() => ssSet(SS_SELECTED, JSON.stringify([...selected])), [selected]);
  useEffect(() => ssSet(SS_PAGE, String(page)), [page]);

  // Any filter change reshapes the list → back to page 1. Skip the first run so a restored page (on
  // return) isn't clobbered on mount.
  const filtersMounted = useRef(false);
  useEffect(() => {
    if (!filtersMounted.current) {
      filtersMounted.current = true;
      return;
    }
    setPage(1);
  }, [campaignFilter, statusFilter, query, sort, pageSize]);

  // Save the scroll position when leaving, so returning lands where we were.
  useEffect(() => () => ssSet(SS_SCROLL, String(window.scrollY)), []);
  const restored = useRef(false);

  // Close the (click-opened) row toolbar when clicking anywhere outside an actions cell.
  useEffect(() => {
    if (!activeRow) return;
    const onDown = (e: MouseEvent) => {
      if (!(e.target as HTMLElement).closest(".actions-cell")) setActiveRow(null);
    };
    document.addEventListener("mousedown", onDown);
    return () => document.removeEventListener("mousedown", onDown);
  }, [activeRow]);

  async function create(e: FormEvent) {
    e.preventDefault();
    setError(null); // a repeated error is a new one (struggle tips count them)

    // Destination is either a pasted URL or one of the org's landing pages. When a page is
    // chosen we still send a target (its public path) as the post-detach fallback; the server
    // resolves the live page URL from landingPageId on redirect.
    const target = input.trim();
    if (!target) return;

    const fromDate = new Date(validFrom);
    const untilDate = new Date(validUntil);
    if (untilDate <= fromDate) {
      setError(t("The expiry must be after the start time."));
      return;
    }
    if (capSec > 0 && (untilDate.getTime() - fromDate.getTime()) / 1000 > capSec) {
      setError(`${capMessage(ent?.name, capSec)} ${t("Choose an earlier expiry or upgrade your plan.")}`);
      return;
    }
    const parsedLimits = parseLimits(isLoggedIn ? newLimits : NO_LIMITS);
    if ("invalid" in parsedLimits) {
      setError(t("A click limit must be a whole number of at least 1, or blank for no limit."));
      return;
    }
    const { totalLimit, dailyLimit, hourlyLimit } = parsedLimits.limits;

    setCreating(true);
    setError(null);
    setAttempted(target);
    try {
      const body = {
        target,
        validFrom: fromDate.toISOString(),
        validUntil: untilDate.toISOString(),
        ...(customAllowed && customKey.trim() && { key: customKey.trim() }),
        // The single campaign selector doubles as the "working campaign": a new link joins whatever
        // campaign is selected (so it shows up in the list you're looking at). "All"/"No campaign" = none.
        ...(campaignFilter && campaignFilter !== "none" && { campaignId: campaignFilter }),
        // click limits: 0 = none, so only the ones set are sent
        ...(totalLimit > 0 && { totalLimit }),
        ...(dailyLimit > 0 && { dailyLimit }),
        ...(hourlyLimit > 0 && { hourlyLimit }),
      };
      const su = isLoggedIn
        ? await api.createShortURL(body)
        : await api.createShortURL(body, { anonymous: true });
      if (!isLoggedIn) anonStore.add({ key: su.key, target: su.target, createdAt: Date.now() });
      setRows((prev) => [
        {
          key: su.key,
          target: su.target,
          clicks: isLoggedIn ? 0 : null,
          created: su.createdAt ? Date.parse(su.createdAt) : Date.now(),
          validFrom: su.validFrom ? Date.parse(su.validFrom) : fromDate.getTime(),
          validUntil: su.validUntil ? Date.parse(su.validUntil) : untilDate.getTime(),
          campaignId: su.campaignId ?? null,
          landingPageId: su.landingPageId ?? null,
          routerId: su.routerId ?? null,
          hasPassword: !!su.hasPassword,
          organizationId: su.organizationId,
        },
        ...prev,
      ]);
      const use = usageWithLimits(undefined, su);
      if (use) setLimitUse((m) => ({ ...m, [su.key]: use }));
      setInput("");
      setCustomKey("");
      setNewLimits(NO_LIMITS);
      if (isLoggedIn && newMonitor?.monitor) {
        // take a slot for the host now that a link points to it (the server requires one)
        await api.monitorHost(newMonitor.host).catch((err) => setError(err instanceof Error ? err.message : t("Couldn't start monitoring.")));
      }
      setNewMonitor(null);
      resetSchedule(capSec);
      if (isLoggedIn) reloadUsage();
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Couldn't shorten that link."));
    } finally {
      setCreating(false);
    }
  }

  async function del(key: string, full: string) {
    const ok = await confirm({
      title: t("Delete this short link?"),
      body: (
        <>
          <strong dir="ltr">{full}</strong>{" "}
          {t("will stop working immediately and its click history is removed. This can’t be undone.")}
        </>
      ),
      confirmLabel: t("Delete"),
      danger: true,
    });
    if (!ok) return;
    try {
      if (isLoggedIn) await api.deleteShortURL(key);
      else anonStore.remove(key);
      setRows((prev) => prev.filter((r) => r.key !== key));
      if (isLoggedIn) reloadUsage();
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Couldn't delete that link."));
    }
  }

  async function openEdit(key: string) {
    try {
      const su = await api.getShortURL(key); // full record — the update replaces everything but the owner
      setEditing({
        key,
        from: toLocalInput(new Date(su.validFrom)),
        until: toLocalInput(new Date(su.validUntil)),
        target: su.target,
        passthrough: su.utmPassthrough ?? "inherit",
        conversion: su.conversionTracking ?? "inherit",
        full: su,
        saving: false,
        error: null,
        pw: { pw: "", clear: false },
        pwPage: su.passwordPageId ?? "",
        remember: su.passwordRememberSeconds != null
          ? toParts(su.passwordRememberSeconds)
          : { amount: "", unit: toParts(rememberDefault).unit },
        limits: inputsOf(su),
      });
      const oid = session.orgId;
      if (oid) api.getOrgLinkSettings(oid).then((ls) => setOrgUtmDefault(ls.utmPassthrough)).catch(() => setOrgUtmDefault(null));
      if (oid) api.getConversionSettings(oid).then(setOrgConversions).catch(() => setOrgConversions(null));
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Couldn't load that link."));
    }
  }

  // While the editor is open, coming back to this tab re-reads the pages: the "create a password page"
  // link opens the page editor in another tab.
  const editingOpen = editing != null;
  useEffect(() => {
    if (!editingOpen || !isLoggedIn) return;
    const onFocus = () => void api.listPages().then(setPages).catch(() => {});
    window.addEventListener("focus", onFocus);
    return () => window.removeEventListener("focus", onFocus);
  }, [editingOpen, isLoggedIn]);

  async function saveEdit() {
    if (!editing) return;
    const from = new Date(editing.from);
    const until = new Date(editing.until);
    if (until <= from) {
      setEditing({ ...editing, error: t("The expiry must be after the start time.") });
      return;
    }
    if (capSec > 0 && (until.getTime() - from.getTime()) / 1000 > capSec) {
      setEditing({ ...editing, error: capMessage(ent?.name, capSec) });
      return;
    }
    const target = editing.target.trim();
    if (!target) {
      setEditing({ ...editing, error: t("A destination URL is required.") });
      return;
    }
    const remember = fromParts(editing.remember);
    if ("error" in remember) {
      setEditing({ ...editing, error: remember.error });
      return;
    }
    const pw = editing.pw.clear ? "" : editing.pw.pw;
    if (pw && [...pw].length < PW_MIN) {
      setEditing({ ...editing, error: t("The password must be at least {n} characters.", { n: PW_MIN }) });
      return;
    }
    const parsedLimits = parseLimits(editing.limits);
    if ("invalid" in parsedLimits) {
      setEditing({ ...editing, error: t("A click limit must be a whole number of at least 1, or blank for no limit.") });
      return;
    }
    setEditing({ ...editing, saving: true, error: null });
    try {
      // Send the write-only password inputs only when they change something (never the read-only flag).
      const body: Partial<ShortURL> = {
        ...editing.full,
        target,
        utmPassthrough: editing.passthrough,
        conversionTracking: editing.conversion,
        validFrom: from.toISOString(),
        validUntil: until.toISOString(),
        ...(pw && { password: pw }),
        ...(editing.pw.clear && { clearPassword: true }),
        passwordPageId: editing.pwPage || null,
        passwordRememberSeconds: remember.seconds,
        ...parsedLimits.limits, // all three: the update replaces them (0 = none)
      };
      delete body.hasPassword;
      const saved = await api.updateShortURL(editing.key, body);
      const hasPassword = saved?.hasPassword ?? (pw ? true : editing.pw.clear ? false : !!editing.full.hasPassword);
      setRows((prev) => prev.map((r) => (r.key === editing.key ? { ...r, target, validFrom: from.getTime(), validUntil: until.getTime(), hasPassword } : r)));
      setLimitUse((m) => {
        const next = { ...m };
        const use = usageWithLimits(m[editing.key], parsedLimits.limits);
        if (use) next[editing.key] = use;
        else delete next[editing.key];
        return next;
      });
      setEditing(null);
      // A password set or removed can move the link's page between public and private storage (its URL).
      if (editing.full.landingPageId) void api.listPages().then(setPages).catch(() => {});
    } catch (e) {
      setEditing({ ...editing, saving: false, error: e instanceof Error ? e.message : t("Couldn't save.") });
    }
  }

  async function refreshPreview(key: string) {
    try {
      const p = await api.refreshPreview(key);
      setPreviews((m) => ({ ...m, [key]: p }));
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Couldn't refresh the preview."));
    }
  }

  function toggleSort(col: SortCol) {
    setSort((s) =>
      s.col === col
        ? { col, dir: s.dir === "asc" ? "desc" : "asc" }
        : { col, dir: col === "short" || col === "target" || col === "campaign" || col === "expires" ? "asc" : "desc" },
    );
  }

  // The Clicks column shows one period for every row: the remembered one if the plan gives it, else total.
  const periods = availablePeriods(counts);
  const period = pickPeriod(periodPref, periods);
  const choosePeriod = (p: LimitPeriod) => {
    setPeriodPref(p);
    lsSet(LS_CLICKS_PERIOD, p);
  };
  const clicksOf = (r: Row): LinkClicks | undefined => (typeof r.clicks === "number" ? linkClicks(counts, r.key, limitUse[r.key]) : undefined);

  const campaignName = new Map(campaigns.map((c) => [c.id, c.name]));
  const pageName = new Map(pages.map((p) => [p.id, p.name]));
  const rowByKey = new Map(rows.map((r) => [r.key, r]));
  // A smart route's destinations: each branch/default target key + its cached thumbnail and host.
  const routeTargets = (routerId: string) =>
    (routerTargets[routerId] ?? []).map((k) => ({ key: k, image: previews[k]?.image, host: hostOf(rowByKey.get(k)?.target ?? "") }));
  const nameOf = (id: string | null) => (id ? campaignName.get(id) ?? "" : "");
  const q = query.trim().toLowerCase();
  const now = Date.now();
  const visibleRows = rows
    .filter((r) => {
      if (campaignFilter === "none") return r.campaignId == null;
      if (campaignFilter) return r.campaignId === campaignFilter;
      return true;
    })
    .filter((r) => !statusFilter || (statusFilter === "broken" ? isBroken(health[r.key]) : linkStatus(r.validFrom, r.validUntil, now) === statusFilter))
    .filter((r) => !q || r.key.toLowerCase().includes(q) || r.target.toLowerCase().includes(q))
    .sort((a, b) => {
      const dir = sort.dir === "asc" ? 1 : -1;
      switch (sort.col) {
        case "short":
          return a.key.localeCompare(b.key) * dir;
        case "target":
          return a.target.localeCompare(b.target) * dir;
        case "campaign":
          return nameOf(a.campaignId).localeCompare(nameOf(b.campaignId)) * dir;
        case "clicks":
          return (sortValue(clicksOf(a), period) - sortValue(clicksOf(b), period)) * dir;
        case "created":
          return (a.created - b.created) * dir;
        case "expires": {
          // Links with no expiry (0) sort last regardless of direction's intent on "soonest".
          const av = a.validUntil || Infinity;
          const bv = b.validUntil || Infinity;
          return (av - bv) * dir;
        }
      }
    });

  // Pagination slices only what's rendered; selection/filters still operate on the whole filtered set.
  const pageCount = Math.max(1, Math.ceil(visibleRows.length / pageSize));
  const pageClamped = Math.min(page, pageCount);
  const pageStart = (pageClamped - 1) * pageSize;
  const pagedRows = visibleRows.slice(pageStart, pageStart + pageSize);

  // Once loaded: restore the scroll (return visit), else bring a ?focus= deep-linked row into view —
  // jumping to its page first if it's not on the current one. Runs once per mount.
  useEffect(() => {
    if (loading || restored.current) return;
    if (focusKey) {
      const idx = visibleRows.findIndex((r) => r.key === focusKey);
      if (idx >= 0) {
        const p = Math.floor(idx / pageSize) + 1;
        if (p !== page) {
          setPage(p);
          return; // re-run after the page updates
        }
      }
    }
    restored.current = true;
    const savedY = Number(ssGet(SS_SCROLL));
    if (savedY > 0) {
      requestAnimationFrame(() => window.scrollTo(0, savedY));
    } else if (focusKey) {
      requestAnimationFrame(() => document.getElementById(`linkrow-${focusKey}`)?.scrollIntoView({ block: "center", behavior: "smooth" }));
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [loading, focusKey, page, pageSize, visibleRows]);

  // --- bulk selection (scoped to the current filter view, per the select-all contract) ---
  const selectedVisible = visibleRows.filter((r) => selected.has(r.key));
  const allVisibleSelected = visibleRows.length > 0 && selectedVisible.length === visibleRows.length;
  const someVisibleSelected = selectedVisible.length > 0 && !allVisibleSelected;
  const selectedFullUrls = () => selectedVisible.map((r) => (shortBase ? shortUrl(shortBase, r.key) : r.key));

  const toggleRow = (key: string) =>
    setSelected((prev) => {
      const next = new Set(prev);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  const toggleAllVisible = () =>
    setSelected((prev) => {
      const next = new Set(prev);
      visibleRows.forEach((r) => (allVisibleSelected ? next.delete(r.key) : next.add(r.key)));
      return next;
    });
  const clearSelection = () => setSelected(new Set());

  // An icon-only bulk-toolbar button. It stays in the bar at all times; with no selection it reads as
  // disabled (greyed, no-op) but still shows a tooltip explaining why — so hover teaches the gesture.
  // We use aria-disabled rather than the native `disabled` so the title tooltip still appears on hover.
  const hasSelection = selectedVisible.length > 0;
  const bulkBtn = (icon: ReactNode, label: string, run: () => void, extra = "") => (
    <button
      type="button"
      className={`iconbtn icon bulk-btn ${extra} ${hasSelection ? "" : "is-disabled"}`.trim()}
      aria-disabled={!hasSelection}
      aria-label={label}
      title={hasSelection ? label : t("Select one or more links for bulk actions")}
      onClick={hasSelection ? run : undefined}
    >
      {icon}
    </button>
  );

  async function bulkDelete() {
    const keys = selectedVisible.map((r) => r.key);
    const ok = await confirm({
      title: t("Delete {count} links?", { count: keys.length }),
      body: <>{t("They will stop working immediately and their click history is removed. This can’t be undone.")}</>,
      confirmLabel: t("Delete"),
      danger: true,
    });
    if (!ok) return;
    const results = await Promise.allSettled(keys.map((k) => (isLoggedIn ? api.deleteShortURL(k) : Promise.resolve(anonStore.remove(k)))));
    const deleted = new Set(keys.filter((_, i) => results[i].status === "fulfilled"));
    setRows((prev) => prev.filter((r) => !deleted.has(r.key)));
    setSelected(new Set());
    if (isLoggedIn && deleted.size > 0) reloadUsage();
    if (deleted.size < keys.length) setError(t("Couldn't delete {failed} of {count} links.", { failed: keys.length - deleted.size, count: keys.length }));
  }

  async function bulkRefresh() {
    const keys = selectedVisible.map((r) => r.key);
    const results = await Promise.allSettled(keys.map((k) => api.refreshPreview(k)));
    setPreviews((m) => {
      const next = { ...m };
      results.forEach((res, i) => {
        if (res.status === "fulfilled") next[keys[i]] = res.value;
      });
      return next;
    });
  }

  async function bulkCopy() {
    const urls = selectedFullUrls();
    try {
      await navigator.clipboard?.writeText(urls.join("\n"));
      setCopiedN(urls.length);
      setTimeout(() => setCopiedN(0), 1600);
    } catch {
      setError(t("Couldn't copy to the clipboard."));
    }
  }

  function bulkShare() {
    setSharing({ urls: selectedFullUrls(), dest: "" });
    setShareMsg("");
  }

  // Combined analytics for the selection: the Analytics view already merges stats for a set of links,
  // so hand it the chosen keys and let it do the aggregation.
  function bulkAnalytics() {
    navigate("/analytics", { state: { selectKeys: selectedVisible.map((r) => r.key) } });
  }

  // Reassign the selected links to a campaign (or detach, campaignId null) within the org.
  async function bulkMove(campaignId: string | null) {
    const keys = selectedVisible.map((r) => r.key);
    try {
      await api.moveToCampaign(keys, campaignId);
      setRows((prev) => prev.map((r) => (selected.has(r.key) ? { ...r, campaignId } : r)));
      setMoving(false);
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Couldn't move the links."));
    }
  }

  // The per-link action buttons, shared by the row ⋯ menu and the edit popup. inEdit closes the popup
  // before opening another modal (so they don't stack); navigation closes the list anyway.
  function linkActions(a: { key: string; full: string; landingPageId: string | null; routerId: string | null; target: string; inEdit?: boolean }) {
    const { key, full, landingPageId, routerId, target, inEdit } = a;
    const leave = () => inEdit && setEditing(null);
    return (
      <>
        {isLoggedIn && (
          <button className="iconbtn icon" title={t("Analytics")} aria-label={t("Analytics")} onClick={() => navigate(`/analytics/${key}`)}>📊</button>
        )}
        {isLoggedIn && (
          <button
            className={"iconbtn icon" + (landingPageId ? " on" : "")}
            title={landingPageId ? t("Edit landing page") : t("Attach a landing page")}
            aria-label={landingPageId ? t("Edit landing page") : t("Attach a landing page")}
            onClick={() => navigate(landingPageId ? `/pages/${landingPageId}?from=${encodeURIComponent(key)}` : `/pages?attachTo=${encodeURIComponent(key)}`)}
          >🪪</button>
        )}
        {isLoggedIn && (
          <button
            className={"iconbtn icon" + (routerId ? " on" : "")}
            title={routerId ? t("Edit smart route") : t("Smart route (by device / country / language)")}
            aria-label={t("Smart route")}
            onClick={() => { leave(); setSmart({ key, routerId, target }); }}
          >🔀</button>
        )}
        <button className="iconbtn icon" title={t("QR code")} aria-label={t("QR code")} onClick={() => { leave(); setQr({ url: full, key }); }}>{QrIcon}</button>
        {isLoggedIn && !routerId && (
          <button className="iconbtn icon" title={t("Refresh link preview (thumbnail)")} aria-label={t("Refresh preview")} onClick={() => void refreshPreview(key)}>🔄</button>
        )}
        <button className="iconbtn icon" title={t("Copy {url}", { url: full })} aria-label={t("Copy short link")} onClick={() => void navigator.clipboard?.writeText(full)}>⧉</button>
        <button className="iconbtn icon" title={t("Share")} aria-label={t("Share")} onClick={() => { leave(); setSharing({ urls: [full], dest: target }); setShareMsg(""); }}>{ShareIcon}</button>
        {isLoggedIn && !inEdit && (
          <button className="iconbtn icon" title={t("Edit link")} aria-label={t("Edit link")} onClick={() => void openEdit(key)}>✏️</button>
        )}
        <button className="iconbtn icon danger" title={t("Delete link")} aria-label={t("Delete link")} onClick={() => { leave(); void del(key, full); }}>🗑</button>
      </>
    );
  }

  const capHint =
    capSec > 0
      ? capMessage(ent?.name, capSec)
      : t("Links can stay active indefinitely on your plan.");

  function Th({ col, label, children }: { col: SortCol; label: string; children?: ReactNode }) {
    const active = sort.col === col;
    return (
      <th>
        <button type="button" className={"th-sort" + (active ? " active" : "")} onClick={() => toggleSort(col)}>
          {label}
          {active && <span className="th-arrow">{sort.dir === "asc" ? "▲" : "▼"}</span>}
        </button>
        {children}
      </th>
    );
  }

  return (
    <>
      <div className="page-head">
        <div>
          <h1>{t("Links")}</h1>
          <div className="sub">{isLoggedIn ? t("Signed in") : t("Saved in this browser")}</div>
        </div>
        {isLoggedIn && (
          <div className="right" style={{ display: "flex", gap: 10, alignItems: "center" }}>
            <OrgScopeSwitch scope={scope} />
            <button className="btn btn-ghost" onClick={() => setImporting(true)} title={t("Import links from CSV")}>
              ⇪ {t("Import")}
            </button>
          </div>
        )}
      </div>

      {/* the plan meters are the active organization's: not shown over every organization's list */}
      {isLoggedIn && !allOrgs && <UsageMeter field="maxShortURLs" state={usage} />}
      {isLoggedIn && !allOrgs && usage.usage?.campaign && <UsageMeter field="maxUrlsPerCampaign" state={usage} />}

      <form className="card create" onSubmit={create}>
        <div className="create-row">
          {isLoggedIn && campaigns.length > 0 && (
            <label className="field campaign-field" aria-label={t("Campaign")}>
              <span className="glyph">🎯</span>
              <select value={campaignFilter} onChange={(e) => setCampaignFilter(e.target.value)}>
                <option value="">{t("All campaigns")}</option>
                <option value="none">{t("No campaign")}</option>
                {campaigns.map((c) => (
                  <option key={c.id} value={c.id}>{c.name}</option>
                ))}
              </select>
            </label>
          )}
          <label className="field" aria-label={t("URL to shorten")} data-tour="create-url">
            <span className="glyph">↳</span>
            <input
              type="text"
              dir="ltr"
              placeholder={t("Paste a long URL to shorten…")}
              value={input}
              onChange={(e) => setInput(e.target.value)}
            />
          </label>
          {isLoggedIn && (meterFull(usage, "maxShortURLs") || meterFull(usage, "maxUrlsPerCampaign")) ? (
            <FullActions field={meterFull(usage, "maxShortURLs") ? "maxShortURLs" : "maxUrlsPerCampaign"} state={usage} />
          ) : (
            <button className="btn btn-primary" disabled={creating}>
              {creating ? <span className="spinner" /> : t("Shorten")}
            </button>
          )}
        </div>
        {isLoggedIn && campaignFilter && campaignFilter !== "none" && (
          <div className="create-campaign-hint">
            {t("New links join the campaign “{campaign}”, and the list below shows it.", { campaign: campaignName.get(campaignFilter) ?? "" })}
          </div>
        )}

        <div className="schedule" data-tour="create-options">
          {customAllowed ? (
            <label className="sched-field">
              <span>{t("Custom code")}</span>
              <input
                type="text"
                dir="ltr"
                placeholder={t("my-code (optional)")}
                value={customKey}
                onChange={(e) => setCustomKey(e.target.value)}
              />
            </label>
          ) : (
            <div
              className="locked-field"
              title={t("Custom short codes are a premium feature — upgrade to choose your own.")}
            >
              <label className="sched-field">
                <span>
                  {t("Custom code")} <span className="lk">🔒</span>
                </span>
                <input type="text" placeholder={t("Premium feature")} disabled />
              </label>
              <UpgradeOrInvite field="customKeys" label={t("Upgrade")} />
            </div>
          )}

          <label className="sched-field">
            <span>{t("Active from")}</span>
            <input type="datetime-local" value={validFrom} onChange={(e) => setValidFrom(e.target.value)} />
          </label>
          <label className="sched-field">
            <span>{t("Expires")}</span>
            <input type="datetime-local" value={validUntil} onChange={(e) => setValidUntil(e.target.value)} />
          </label>
        </div>
        <div className="sched-hint">{capHint}</div>
        {isLoggedIn && (
          <details className="limits-details">
            <summary>{t("Click limits")}</summary>
            <ClickLimitsControl value={newLimits} onChange={setNewLimits} />
          </details>
        )}
        {isLoggedIn && !allOrgs && <MonitorOnCreate target={input} value={newMonitor} onChange={setNewMonitor} />}
      </form>

      {!isLoggedIn && rows.length > 0 && (
        <div className="banner">
          <span className="ico">🗂️</span>
          <div>
            <h3>{t("These links live in this browser only.")}</h3>
            <p>{t("Create a free account to keep them, see where your clicks come from, and change where a link points.")}</p>
          </div>
          <button className="btn btn-coral cta" onClick={() => navigate("/login")}>
            {t("Keep my links")}
          </button>
        </div>
      )}

      {error && <div className="err">{error}</div>}
      {isLoggedIn && <LimitNudge error={error} target={attempted} />}

      <div className="card" data-tour="links-list">
        {loading ? (
          <div className="empty">
            <span className="spinner" /> {t("Loading…")}
          </div>
        ) : rows.length === 0 ? (
          <div className="empty">{t("No links yet — paste a URL above to make your first one.")}</div>
        ) : (
          <>
            <div className="list-toolbar">
              <div className="filters">
                <input
                  className="search"
                  type="search"
                  placeholder={t("Search short or long URL…")}
                  value={query}
                  onChange={(e) => setQuery(e.target.value)}
                />
                {isLoggedIn && (
                  <select className="filter-select" value={statusFilter} onChange={(e) => setStatusFilter(e.target.value as "" | LinkStatus | "broken")}>
                    <option value="">{t("Any status")}</option>
                    <option value="active">{t("Active")}</option>
                    <option value="scheduled">{t("Scheduled")}</option>
                    <option value="expired">{t("Expired")}</option>
                    <option value="broken">{t("Broken links")}</option>
                  </select>
                )}
                {isLoggedIn && campaignFilter && (
                  <span className="filter-chip">
                    {campaignFilter === "none" ? t("No campaign") : campaignName.get(campaignFilter) ?? t("Campaign")}
                    <button type="button" aria-label={t("Clear campaign filter")} onClick={() => setCampaignFilter("")}>✕</button>
                  </span>
                )}
              </div>
              <span className="muted" style={{ fontSize: 13 }}>
                {t("{shown} of {total}", { shown: visibleRows.length, total: rows.length })}
              </span>
            </div>
            <div className="bulk-bar">
              <span className="bulk-count">{hasSelection ? t("{count} selected", { count: selectedVisible.length }) : t("Select links for bulk actions")}</span>
              <div className="bulk-actions">
                {bulkBtn(copiedN ? <span className="bulk-check">✓</span> : "⧉", copiedN ? t("Copied {count}", { count: copiedN }) : t("Copy links to clipboard"), () => void bulkCopy())}
                {bulkBtn(ShareIcon, t("Share links"), bulkShare)}
                {isLoggedIn && bulkBtn("🔄", t("Refresh preview thumbnails"), () => void bulkRefresh())}
                {isLoggedIn && bulkBtn("🗂", t("Move to campaign"), () => { setMoveTarget(""); setMoving(true); })}
                {isLoggedIn && bulkBtn("📊", t("Combined analytics"), bulkAnalytics)}
                {bulkBtn("🗑", t("Delete links"), () => void bulkDelete(), "danger")}
              </div>
              {hasSelection && (
                <button type="button" className="bulk-clear" onClick={clearSelection}>{t("Clear")}</button>
              )}
            </div>
            <div className="table-wrap">
              <table className="links">
                <thead>
                  <tr>
                    <th className="col-sel">
                      <input
                        type="checkbox"
                        aria-label={t("Select all shown")}
                        checked={allVisibleSelected}
                        ref={(el) => {
                          if (el) el.indeterminate = someVisibleSelected;
                        }}
                        onChange={toggleAllVisible}
                      />
                    </th>
                    <th className="col-thumb" aria-label={t("Preview")} />
                    <Th col="short" label={t("Short link")} />
                    <Th col="target" label={t("Points to")} />
                    {allOrgs && <th>{t("Organization")}</th>}
                    <Th col="campaign" label={t("Campaign")} />
                    <Th col="clicks" label={t("Clicks")}>
                      {periods.length > 1 && (
                        <select
                          className="th-filter th-period"
                          aria-label={t("Clicks period")}
                          title={t("Clicks period")}
                          value={period}
                          onChange={(e) => choosePeriod(e.target.value as LimitPeriod)}
                        >
                          {periods.map((p) => (
                            <option key={p} value={p}>
                              {periodLabel(p)}
                            </option>
                          ))}
                        </select>
                      )}
                    </Th>
                    <Th col="created" label={t("Created")} />
                    <Th col="expires" label={t("Expires")} />
                    <th />
                  </tr>
                </thead>
                <tbody>
                  {pagedRows.map((r) => {
                    const full = shortBase ? shortUrl(shortBase, r.key) : r.key;
                    return (
                      <tr
                        key={r.key}
                        id={`linkrow-${r.key}`}
                        className={[
                          r.key === focusKey && focusActive ? "row-focus" : "",
                          selected.has(r.key) ? "row-checked" : "",
                          r.key === selectedRow ? "row-selected" : "",
                          activeRow === r.key ? "row-open" : "",
                        ].filter(Boolean).join(" ") || undefined}
                        onClick={() => { setSelectedRow(r.key); if (focusActive) setFocusActive(false); }}
                      >
                        <td className="col-sel">
                          <input
                            type="checkbox"
                            aria-label={t("Select {key}", { key: r.key })}
                            checked={selected.has(r.key)}
                            onChange={() => toggleRow(r.key)}
                            onClick={(e) => e.stopPropagation()}
                          />
                        </td>
                        <td className="col-thumb">
                          {previews[r.key]?.image ? (
                            <ThumbHover src={previews[r.key].image} title={previews[r.key].title} description={previews[r.key].description} />
                          ) : (
                            <span className="lk-thumb lk-thumb-empty" aria-hidden="true" />
                          )}
                        </td>
                        <td className="col-key">
                          <a className="lk-short" dir="ltr" href={full} target="_blank" rel="noreferrer" title={full}>
                            {r.key}
                          </a>
                          {r.hasPassword && (
                            <span className="lk-lock" title={t("Password-protected")} aria-label={t("Password-protected")}>🔒</span>
                          )}
                          {health[r.key] && (
                            <span className={"lk-health lk-health-" + health[r.key].status} data-testid={`health-${r.key}`} title={badgeTitle(health[r.key])} aria-label={badgeTitle(health[r.key])}>
                              {health[r.key].status === "up" || health[r.key].status === "unknown" ? "🩺" : stateIcon(health[r.key].status)}
                            </span>
                          )}
                        </td>
                        <td className="col-target">
                          {r.landingPageId ? (
                            <div className="lk-target">
                              <span className="pagepill" title={r.target}>🪪 {pageName.get(r.landingPageId) ?? t("Landing page")}</span>
                            </div>
                          ) : r.routerId ? (
                            <div className="lk-target" title={t("Smart route — resolves by device / country / language; falls back to {url}", { url: r.target })}>
                              <RouteThumbs targets={routeTargets(r.routerId)} />
                              <span className="pagepill">🔀 {t("Smart route")}</span>
                            </div>
                          ) : (
                            <div className="lk-target" title={previews[r.key]?.title ? `${previews[r.key].title}\n${r.target}` : r.target}>
                              <span className="lk-target-text" dir="ltr">{r.target}</span>
                            </div>
                          )}
                        </td>
                        {allOrgs && (
                          <td>
                            <OrgCell id={r.organizationId} names={scope.names} />
                          </td>
                        )}
                        <td>
                          <span className="muted">{nameOf(r.campaignId) || "—"}</span>
                        </td>
                        <td>
                          {r.clicks === null ? (
                            <span className="pending">{t("Sign in to see")}</span>
                          ) : r.clicks === undefined ? (
                            <span className="pending">…</span>
                          ) : (
                            <ClicksCellView lc={clicksOf(r) ?? {}} period={period} periods={periods} />
                          )}
                          <LimitBadge usage={limitUse[r.key]} />
                        </td>
                        <td>
                          <span className="muted" title={fmtDateTime(r.created)}>
                            {fmtDate(r.created)}
                          </span>
                        </td>
                        <td>
                          {r.validUntil ? (
                            <span
                              className="expiry"
                              title={`${t("Active from {date}", { date: fmtDateTime(r.validFrom) })}\n${t("Expires {date}", { date: fmtDateTime(r.validUntil) })}`}
                            >
                              <span className={"status-dot " + linkStatus(r.validFrom, r.validUntil, now)} />
                              <span className="muted">{fmtDate(r.validUntil)}</span>
                            </span>
                          ) : (
                            <span className="muted">—</span>
                          )}
                        </td>
                        <td className="actions-cell">
                          <button
                            className="iconbtn icon actions-more"
                            aria-label={t("Actions")}
                            title={t("Actions")}
                            onClick={() => setActiveRow((k) => (k === r.key ? null : r.key))}
                          >
                            ⋯
                          </button>
                          <div className="row-actions" onClick={() => setActiveRow(null)}>
                            {linkActions({ key: r.key, full, landingPageId: r.landingPageId, routerId: r.routerId, target: r.target })}
                          </div>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
            {visibleRows.length > 0 && (
              <div className="pager">
                <label className="pager-size">
                  <span className="muted">{t("Rows per page")}</span>
                  <select value={pageSize} onChange={(e) => setPageSize(Number(e.target.value))}>
                    {PAGE_SIZES.map((n) => (
                      <option key={n} value={n}>{fmtNum(n)}</option>
                    ))}
                  </select>
                </label>
                <span className="pager-range muted">
                  {t("{from}–{to} of {total}", { from: pageStart + 1, to: Math.min(pageStart + pageSize, visibleRows.length), total: visibleRows.length })}
                </span>
                {pageCount > 1 && (
                  <div className="pager-nav">
                    <button type="button" className="iconbtn icon" disabled={pageClamped <= 1} onClick={() => setPage(1)} aria-label={t("First page")}>«</button>
                    <button type="button" className="iconbtn icon" disabled={pageClamped <= 1} onClick={() => setPage((p) => Math.max(1, p - 1))} aria-label={t("Previous page")}>‹</button>
                    <span className="pager-pos">{t("Page {page} of {pages}", { page: pageClamped, pages: pageCount })}</span>
                    <button type="button" className="iconbtn icon" disabled={pageClamped >= pageCount} onClick={() => setPage((p) => Math.min(pageCount, p + 1))} aria-label={t("Next page")}>›</button>
                    <button type="button" className="iconbtn icon" disabled={pageClamped >= pageCount} onClick={() => setPage(pageCount)} aria-label={t("Last page")}>»</button>
                  </div>
                )}
              </div>
            )}
            {visibleRows.length === 0 && <div className="empty">{t("No links match “{query}”.", { query })}</div>}
          </>
        )}
      </div>
      {qr && <QRPanel url={qr.url} shortKey={qr.key} canBrand={ent?.customQR ?? false} maxCodes={ent?.maxQRCodesPerLink ?? 1} customRefs={ent?.customQRRefs ?? false} onClose={() => setQr(null)} />}
      {smart && (
        <RouterEditor
          title={t("Smart route")}
          subtitle={t("Send this one link to different destinations by device, country or language. The first matching rule wins; otherwise the fallback is used.")}
          name={t("Smart route {key}", { key: smart.key })}
          mode="auto"
          routerId={smart.routerId}
          entryTarget={smart.target}
          attach={(rid) => api.attachShortURLRouter(smart.key, rid)}
          onClose={() => setSmart(null)}
          onSaved={(rid) => setRows((prev) => prev.map((r) => (r.key === smart.key ? { ...r, routerId: rid } : r)))}
        />
      )}
      {editing && (
        <div className="modal-overlay" {...editOverlay}>
          <div className="modal edit-modal" onClick={(e) => e.stopPropagation()}>
            <div className="modal-head">
              <div>
                <h2>{t("Edit link")}</h2>
                <div className="sub mono" dir="ltr">{editing.key}</div>
              </div>
              <button className="iconbtn" onClick={() => setEditing(null)} aria-label={t("Close")}>✕</button>
            </div>
            <div className="edit-body">
              {editing.error && <div className="err">{editing.error}</div>}
              <div className="edit-actions">
                {linkActions({ key: editing.key, full: shortBase ? shortUrl(shortBase, editing.key) : editing.key, landingPageId: editing.full.landingPageId, routerId: editing.full.routerId, target: editing.full.target, inEdit: true })}
              </div>
              {editing.full.landingPageId ? (
                // A landing-page link: show the real baked page (read-only live render), not a card image.
                // The iframe is pointer-events:none, so this wrapper catches the click → open the editor.
                <div
                  className="edit-iframe-wrap"
                  role="button"
                  tabIndex={0}
                  title={t("Open the landing-page editor")}
                  onClick={() => navigate(`/pages/${editing.full.landingPageId}?from=${encodeURIComponent(editing.key)}`)}
                  onKeyDown={(e) => { if (e.key === "Enter" || e.key === " ") navigate(`/pages/${editing.full.landingPageId}?from=${encodeURIComponent(editing.key)}`); }}
                >
                  <iframe className="edit-iframe" src={pageUrl(pages, editing.full.landingPageId)} sandbox="" scrolling="no" title={t("Landing page preview")} />
                  <span className="edit-iframe-hint">{t("Edit page →")}</span>
                </div>
              ) : !isLoggedIn && previews[editing.key]?.image ? (
                <div className="edit-preview">
                  <img src={previews[editing.key].image} alt="" />
                  {(previews[editing.key].title || previews[editing.key].description) && (
                    <div className="edit-preview-cap">
                      {previews[editing.key].title && <div className="edit-preview-title">{previews[editing.key].title}</div>}
                      {previews[editing.key].description && <div className="edit-preview-desc">{previews[editing.key].description}</div>}
                    </div>
                  )}
                </div>
              ) : null}
              <UtmBuilder
                target={editing.target}
                onTarget={(v) => setEditing({ ...editing, target: v })}
                passthrough={editing.passthrough}
                onPassthrough={(v) => setEditing({ ...editing, passthrough: v })}
                orgDefault={orgUtmDefault}
                editTarget={!editing.full.landingPageId && !editing.full.routerId}
                shortLink={shortBase ? shortUrl(shortBase, editing.key) : editing.key}
                usedTargets={usedTargets}
              />
              {isLoggedIn && session.orgId && !editing.full.routerId && (
                <ConversionTrackingControl
                  value={editing.conversion}
                  onChange={(v) => setEditing({ ...editing, conversion: v })}
                  org={orgConversions}
                  landingPage={!!editing.full.landingPageId}
                />
              )}
              <h3 className="edit-subhead">{t("Active window")}</h3>
              <label className="sched-field">
                <span>{t("Active from")}</span>
                <input type="datetime-local" value={editing.from} onChange={(e) => setEditing({ ...editing, from: e.target.value })} />
              </label>
              <label className="sched-field">
                <span>{t("Expires")}</span>
                <input type="datetime-local" value={editing.until} onChange={(e) => setEditing({ ...editing, until: e.target.value })} />
              </label>
              <div className="sched-hint">{capHint}</div>
              <h3 className="edit-subhead">{t("Click limits")}</h3>
              <ClickLimitsControl value={editing.limits} onChange={(limits) => setEditing({ ...editing, limits })} usage={limitUse[editing.key]} />
              <PasswordControl
                value={editing.pw}
                hasPassword={!!editing.full.hasPassword}
                allowed={!!ent?.linkPasswords}
                onChange={(pw) => setEditing({ ...editing, pw })}
                pages={pwPages}
                pageId={passwordPageChoice(editing.pwPage, pwPages)}
                onPageChange={(pwPage) => setEditing({ ...editing, pwPage })}
                remember={editing.remember}
                rememberDefault={rememberDefault}
                onRememberChange={(remember) => setEditing({ ...editing, remember })}
              />
              {isLoggedIn && !allOrgs && !editing.full.landingPageId && !editing.full.routerId && (
                <LinkHealthEditor
                  linkKey={editing.key}
                  target={editing.full.target}
                  onSaved={() => void api.linkHealthBadges().then((b) => setHealth(badgeMap(b))).catch(() => {})}
                />
              )}
              {isLoggedIn && !editing.full.hasPassword && (
                // A protected link has no target preview (crawlers get the password page's neutral card).
                // The messenger card as it will look, with the owner's custom title/description/image.
                // Saved on its own (its own buttons), independently of the active window below.
                <LinkPreviewEditor
                  linkKey={editing.key}
                  domain={hostOf(shortBase ? shortUrl(shortBase, editing.key) : "") || hostOf(editing.full.target)}
                  onChange={(p) => setPreviews((m) => ({ ...m, [editing.key]: p }))}
                />
              )}
            </div>
            <div className="links-foot">
              <button className="btn btn-ghost" onClick={() => setEditing(null)}>{t("Cancel")}</button>
              <button className="btn btn-primary" onClick={() => void saveEdit()} disabled={editing.saving}>
                {editing.saving ? <span className="spinner" /> : t("Save")}
              </button>
            </div>
          </div>
        </div>
      )}
      {importing && (
        <ImportLinks
          campaignId={campaignFilter && campaignFilter !== "none" ? campaignFilter : null}
          campaignName={campaignName.get(campaignFilter) ?? ""}
          onClose={() => setImporting(false)}
          onImported={() => void load()}
        />
      )}
      {moving && (
        <div className="modal-overlay" onClick={() => setMoving(false)}>
          <div className="modal" style={{ maxWidth: 440 }} onClick={(e) => e.stopPropagation()}>
            <div className="modal-head">
              <div>
                <h2>{t("Move {count} links", { count: selectedVisible.length })}</h2>
                <div className="sub">{t("Reassign the selected links to a campaign in this organization.")}</div>
              </div>
              <button className="iconbtn" onClick={() => setMoving(false)} aria-label={t("Close")}>✕</button>
            </div>
            <div style={{ padding: "4px 2px 10px" }}>
              <select className="filter-select" value={moveTarget} onChange={(e) => setMoveTarget(e.target.value)} style={{ width: "100%" }}>
                <option value="">{t("No campaign")}</option>
                {campaigns.map((c) => (
                  <option key={c.id} value={c.id}>{c.name}</option>
                ))}
              </select>
            </div>
            <div className="links-foot">
              <button className="btn btn-ghost" onClick={() => setMoving(false)}>{t("Cancel")}</button>
              <button className="btn btn-primary" onClick={() => void bulkMove(moveTarget || null)}>{t("Move")}</button>
            </div>
          </div>
        </div>
      )}

      {sharing && (
        <div className="modal-overlay" {...shareOverlay}>
          <div className="modal share-modal" onClick={(e) => e.stopPropagation()}>
            <div className="modal-head">
              <div>
                <h2>{sharing.urls.length > 1 ? t("Share {count} links", { count: sharing.urls.length }) : t("Share link")}</h2>
                <div className="sub mono" dir={sharing.urls.length > 1 ? undefined : "ltr"}>
                  {sharing.urls.length > 1
                    ? t("{count} links selected", { count: sharing.urls.length })
                    : `${sharing.urls[0]}${hostOf(sharing.dest) ? ` → ${hostOf(sharing.dest)}` : ""}`}
                </div>
              </div>
              <button className="iconbtn" onClick={() => setSharing(null)} aria-label={t("Close")}>✕</button>
            </div>
            <div className="share-body">
              <label className="share-msg">
                <span>
                  {t("Your message")}{" "}
                  <span className="muted">
                    {sharing.urls.length > 1
                      ? t("— optional, but a note makes the links look trustworthy, not like spam")
                      : t("— optional, but a note makes the link look trustworthy, not like spam")}
                  </span>
                </span>
                <textarea
                  className="fld-input"
                  rows={2}
                  placeholder={hostOf(sharing.dest) ? t("e.g. Here's the {host} page I mentioned…", { host: hostOf(sharing.dest) }) : t("e.g. Here are the links I mentioned…")}
                  value={shareMsg}
                  onChange={(e) => setShareMsg(e.target.value)}
                />
              </label>
              {sharing.urls.length > 1 && <pre className="share-list" dir="ltr">{sharing.urls.join("\n")}</pre>}
              <ShareButtons
                content={sharing.urls.length > 1 ? bulkShareContent(sharing.urls, shareMsg) : shareContent(sharing.urls[0], sharing.dest, shareMsg)}
                social={sharing.urls.length === 1}
              />
            </div>
          </div>
        </div>
      )}
    </>
  );
}

// periodLabel names a Clicks period (the header switch, the cell's tooltip).
function periodLabel(p: LimitPeriod): string {
  switch (p) {
    case "total": return t("Total");
    case "day": return t("Today");
    case "hour": return t("This hour");
  }
}

// ClicksCellView is one link's Clicks cell for the chosen period: the count, "used / limit" with a thin bar
// (amber from 80%, red when used up) when the link has a limit for that period, and ⚠ when another period's
// limit is at 80% or more. Hover or keyboard focus shows every period's count and limit in a popover (in a
// portal, fixed, so the table's overflow doesn't clip it; Escape hides it); the same text is the cell's
// accessible description, so nothing rests on color alone. Days and hours are UTC.
function ClicksCellView({ lc, period, periods }: { lc: LinkClicks; period: LimitPeriod; periods: LimitPeriod[] }) {
  const id = useId();
  const ref = useRef<HTMLSpanElement>(null);
  const [rect, setRect] = useState<DOMRect | null>(null);
  const cell = clicksCell(lc, period);
  const warn = warnPeriods(lc.usage, period);
  const parts = tooltipPeriods(lc, periods).map(({ p, cell: c }) => `${periodLabel(p)} \u2066${cellText(c, fmtNum)}\u2069${c.limit === undefined ? " " + t("(no limit)") : ""}`);
  const warnings = warn.map((p) => warnText(p, lc.usage?.[p]?.used ?? 0, lc.usage?.[p]?.limit ?? 0));
  const show = () => ref.current && setRect(ref.current.getBoundingClientRect());
  const hide = () => setRect(null);
  let style: CSSProperties | undefined;
  if (rect) {
    const top = rect.bottom + 6 + 80 <= window.innerHeight ? rect.bottom + 6 : Math.max(8, rect.top - 6 - 80);
    const left = Math.max(8, Math.min(rect.left, window.innerWidth - 328));
    style = { top, left };
  }
  return (
    <span
      ref={ref}
      className="clicks-cell"
      tabIndex={0}
      aria-describedby={id}
      onMouseEnter={show}
      onMouseLeave={hide}
      onFocus={show}
      onBlur={hide}
      onKeyDown={(e) => e.key === "Escape" && hide()}
    >
      <span className="clicks-line">
        <span className="clicks" dir="ltr">{cellText(cell, fmtNum)}</span>
        {warn.length > 0 && <span className="clicks-warn" aria-hidden="true">⚠</span>}
      </span>
      {cell.fill !== undefined && (
        <span className={"clicks-bar " + cell.state} aria-hidden="true">
          <span style={{ width: `${Math.round(cell.fill * 100)}%` }} />
        </span>
      )}
      <span id={id} hidden>
        {[parts.join(" · "), ...warnings].join(". ")}
      </span>
      {rect &&
        createPortal(
          <div className="clicks-tip" style={style} aria-hidden="true">
            <div className="clicks-tip-row">{parts.join(" · ")}</div>
            {warnings.map((w) => (
              <div key={w} className="clicks-tip-warn">⚠ {w}</div>
            ))}
          </div>,
          document.body,
        )}
    </span>
  );
}

// warnText says which other limit is nearly (or fully) used.
function warnText(p: LimitPeriod, used: number, limit: number): string {
  const vars = { pct: fmtNum(Math.min(100, Math.floor((used / limit) * 100))) };
  switch (p) {
    case "total": return t("The total limit is {pct}% used.", vars);
    case "day": return t("Today's limit is {pct}% used.", vars);
    case "hour": return t("This hour's limit is {pct}% used.", vars);
  }
}

// LimitBadge marks a link whose click limit is used up (the redirect refuses its clicks); the tooltip
// says which limit and how much of each is used. Nothing while every limit has clicks left.
function LimitBadge({ usage }: { usage: LimitUsage | undefined }) {
  const reached = reachedPeriods(usage);
  if (!usage || reached.length === 0) return null;
  const lines = [
    ...reached.map(reachedText),
    ...(["total", "day", "hour"] as const).flatMap((p) => (usage[p] ? [usageText(p, usage[p].used, usage[p].limit)] : [])),
  ];
  return (
    <span className="limit-badge" title={lines.join("\n")}>
      {t("Limit reached")}
    </span>
  );
}

// ClickLimitsControl edits a link's click limits: total, per UTC day and per UTC hour, blank = no limit.
// With usage (the link's counted clicks) it shows how much of each set limit is used. Only human clicks
// count (docs/CLICK_EVENTS.md).
function ClickLimitsControl({ value, onChange, usage }: { value: LimitInputs; onChange: (v: LimitInputs) => void; usage?: LimitUsage }) {
  const fields: { p: LimitPeriod; label: string }[] = [
    { p: "total", label: t("Total limit") },
    { p: "day", label: t("Daily limit") },
    { p: "hour", label: t("Hourly limit") },
  ];
  const reached = reachedPeriods(usage);
  return (
    <div className="limits-control">
      <div className="limits-row">
        {fields.map(({ p, label }) => {
          const v = value[p];
          const bad = "error" in parseLimitInput(v);
          const use = usage?.[p];
          return (
            <label key={p} className="sched-field limit-field">
              <span>{label}</span>
              <input
                type="text"
                inputMode="numeric"
                placeholder={t("No limit")}
                value={v}
                aria-invalid={bad || undefined}
                onChange={(e) => onChange({ ...value, [p]: e.target.value })}
              />
              {use && <span className={"limit-use" + (use.used >= use.limit ? " reached" : "")}>{usageText(p, use.used, use.limit)}</span>}
            </label>
          );
        })}
      </div>
      {reached.length > 0 && (
        <div className="limit-reached-note">
          <span className="limit-badge">{t("Limit reached")}</span> {reached.map(reachedText).join(" ")}
        </div>
      )}
      <div className="sched-hint">{t("Leave blank for no limit. Days and hours are counted in UTC; bots don't count.")}</div>
    </div>
  );
}

// PasswordControl sets, changes or removes a link's password in the link editor (docs/LINK_PASSWORD.md).
// The current password is never shown (only its hash is stored); setting one needs the plan's
// linkPasswords, removing one is always possible.
function PasswordControl({
  value,
  hasPassword,
  allowed,
  onChange,
  pages,
  pageId,
  onPageChange,
  remember,
  rememberDefault,
  onRememberChange,
}: {
  value: PasswordEdit;
  hasPassword: boolean;
  allowed: boolean;
  onChange: (v: PasswordEdit) => void;
  pages: LandingPage[]; // the org's password pages
  pageId: string; // "" = the built-in form
  onPageChange: (id: string) => void;
  remember: RememberParts;
  rememberDefault: number; // seconds: what an empty amount means
  onRememberChange: (v: RememberParts) => void;
}) {
  // The password is shown only while the eye button is held down (mouse, touch or Space/Enter).
  const [peek, setPeek] = useState(false);
  if (hasPassword && value.clear) {
    return (
      <div className="pw-control">
        <span className="pw-title">🔒 {t("Password")}</span>
        <div className="pw-row">
          <span className="muted">{t("The password will be removed when you save.")}</span>
          <button type="button" className="linklike" onClick={() => onChange({ ...value, clear: false })}>{t("Undo")}</button>
        </div>
      </div>
    );
  }
  const hide = () => setPeek(false);
  const remove = hasPassword && (
    <button type="button" className="iconbtn icon danger" title={t("Remove password")} aria-label={t("Remove password")} onClick={() => onChange({ pw: "", clear: true })}>
      🗑
    </button>
  );
  return (
    <div className="pw-control">
      <span className="pw-title">{hasPassword ? "🔒 " : ""}{t("Password")}</span>
      {hasPassword && <span className="pw-state">{t("This link is password-protected.")}</span>}
      {allowed ? (
        <div className="pw-row pw-input-row">
          <div className="pw-field">
            <input
              type={peek ? "text" : "password"}
              value={value.pw}
              autoComplete="new-password"
              maxLength={72}
              placeholder={hasPassword ? t("New password (leave empty to keep)") : t("Optional — visitors must enter it")}
              aria-label={hasPassword ? t("New password") : t("Password")}
              onChange={(e) => onChange({ ...value, pw: e.target.value })}
            />
            <button
              type="button"
              className="pw-eye"
              title={t("Hold to show the password")}
              aria-label={t("Hold to show the password")}
              aria-pressed={peek}
              disabled={!value.pw}
              // preventDefault keeps the focus (and caret) in the input while the button is held
              onPointerDown={(e) => {
                e.preventDefault();
                setPeek(true);
              }}
              onPointerUp={hide}
              onPointerLeave={hide}
              onPointerCancel={hide}
              onKeyDown={(e) => {
                if (e.key === " " || e.key === "Enter") {
                  e.preventDefault();
                  setPeek(true);
                }
              }}
              onKeyUp={hide}
              onBlur={hide}
              onContextMenu={(e) => e.preventDefault()} // a long touch press must not open the context menu
            >
              {EyeIcon}
            </button>
          </div>
          {remove}
        </div>
      ) : hasPassword ? (
        <div className="pw-row">{remove}</div>
      ) : (
        <div className="pw-row">
          <span className="muted">{t("Password-protected links are available on paid plans.")}</span>
          <UpgradeOrInvite field="linkPasswords" label={t("Upgrade")} />
        </div>
      )}
      {(allowed || hasPassword) && (
        <PasswordOptions
          active={choosesPasswordPage(hasPassword, value)}
          pages={pages}
          pageId={pageId}
          onPageChange={onPageChange}
          remember={remember}
          rememberDefault={rememberDefault}
          onRememberChange={onRememberChange}
        />
      )}
    </div>
  );
}

function unitLabel(u: RememberUnit): string {
  switch (u) {
    case "seconds": return t("seconds");
    case "minutes": return t("minutes");
    case "hours": return t("hours");
    default: return t("days");
  }
}

// The options of a protected link, under the password box: how long a browser stays unlocked and which
// page asks for the password. Always shown, so they can be found; disabled until the link has (or is
// getting) a password.
function PasswordOptions({
  active,
  pages,
  pageId,
  onPageChange,
  remember,
  rememberDefault,
  onRememberChange,
}: {
  active: boolean;
  pages: LandingPage[];
  pageId: string;
  onPageChange: (id: string) => void;
  remember: RememberParts;
  rememberDefault: number;
  onRememberChange: (v: RememberParts) => void;
}) {
  const amount = remember.amount.trim();
  const parsed = fromParts(remember);
  const perUnit = rememberDefault / UNIT_SECONDS[remember.unit];
  let hint: string;
  if ("error" in parsed) hint = parsed.error;
  else if (amount === "") hint = t("Empty: the default ({duration}). 0: ask every time.", { duration: describeRemember(rememberDefault) });
  else if (parsed.seconds === 0) hint = t("Visitors enter the password on every click.");
  else hint = t("0: ask every time.");
  return (
    <>
      <div className={"pw-row pw-remember-row" + (active ? "" : " pw-off")}>
        <label className="pw-page">
          <span>{t("Remember the unlock for")}</span>
          <input
            type="number"
            min={0}
            step={1}
            inputMode="numeric"
            className="pw-remember-num"
            value={remember.amount}
            placeholder={Number.isInteger(perUnit) ? String(perUnit) : ""}
            disabled={!active}
            aria-invalid={"error" in parsed}
            onChange={(e) => onRememberChange({ ...remember, amount: e.target.value })}
          />
        </label>
        <select
          value={remember.unit}
          disabled={!active}
          aria-label={t("Unit")}
          onChange={(e) => onRememberChange({ ...remember, unit: e.target.value as RememberUnit })}
        >
          {REMEMBER_UNITS.map((u) => <option key={u} value={u}>{unitLabel(u)}</option>)}
        </select>
        {active && <span className={"pw-hint" + ("error" in parsed ? " pw-hint-error" : "")}>{hint}</span>}
      </div>
      <div className={"pw-row pw-page-row" + (active ? "" : " pw-off")}>
        <label className="pw-page">
          <span>{t("Password page")}</span>
          <select value={pageId} disabled={!active} onChange={(e) => onPageChange(e.target.value)}>
            <option value="">{t("Default")}</option>
            {pages.map((p) => (
              <option key={p.id} value={p.id}>{p.name}</option>
            ))}
          </select>
        </label>
        {pageId ? (
          <a className="linklike" href={`/pages/${encodeURIComponent(pageId)}`} target="_blank" rel="noopener">{t("Edit page ↗")}</a>
        ) : (
          <a className="linklike" href="/pages?create=password" target="_blank" rel="noopener" title={t("Your own page around the password field: logo, texts and colors.")}>
            {t("Create one ↗")}
          </a>
        )}
      </div>
      {!active && <div className="pw-hint">{t("Set a password to choose these.")}</div>}
    </>
  );
}

// pageUrl is where a page opens for its owners: the URL the API gave (a private page, behind a link's
// password, opens through the app with a view token), else its public baked path.
function pageUrl(pages: LandingPage[], id: string): string {
  return pages.find((p) => p.id === id)?.url ?? `/landingpages/pages/${id}.html`;
}
