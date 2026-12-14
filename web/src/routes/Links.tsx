import { useCallback, useEffect, useState, type FormEvent } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { api } from "../api/client";
import { useSession } from "../lib/useSession";
import { anonStore } from "../lib/anonStore";
import { loadEntitlements } from "../lib/entitlements";
import { getShortUrlBase, shortUrl } from "../lib/config";
import { UpgradeButton } from "../components/Upgrade";
import { QRPanel } from "../components/QRPanel";
import type { Campaign, Entitlements, LandingPage } from "../api/types";

interface Row {
  key: string;
  target: string;
  // number = click total; undefined = still loading; null = withheld from guests
  clicks: number | null | undefined;
  created: number; // epoch ms, for sorting + display
  campaignId: string | null;
  landingPageId: string | null;
}

type SortCol = "short" | "target" | "campaign" | "clicks" | "created";

const YEAR_SEC = 365 * 24 * 3600;

function clickRank(c: number | null | undefined): number {
  return typeof c === "number" ? c : -1;
}

// datetime-local inputs use local wall-clock, "YYYY-MM-DDTHH:MM".
function toLocalInput(d: Date): string {
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

function humanDuration(sec: number): string {
  const d = Math.floor(sec / 86400);
  if (d >= 1) return d === 1 ? "1 day" : `${d} days`;
  const h = Math.floor(sec / 3600);
  if (h >= 1) return h === 1 ? "1 hour" : `${h} hours`;
  return `${Math.max(1, Math.floor(sec / 60))} minutes`;
}

// Default validity window: start now, end at the plan cap (or a year if uncapped).
function scheduleDefaults(capSec: number): { from: string; until: string } {
  const now = new Date();
  const span = capSec > 0 ? Math.min(capSec, YEAR_SEC) : YEAR_SEC;
  return { from: toLocalInput(now), until: toLocalInput(new Date(now.getTime() + span * 1000)) };
}

export default function Links() {
  const { isLoggedIn } = useSession();
  const navigate = useNavigate();

  const [rows, setRows] = useState<Row[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [input, setInput] = useState("");
  const [customKey, setCustomKey] = useState("");
  const [creating, setCreating] = useState(false);
  const [ent, setEnt] = useState<Entitlements | null>(null);
  const [qr, setQr] = useState<{ url: string; key: string } | null>(null);
  const [campaigns, setCampaigns] = useState<Campaign[]>([]);
  const [campaignId, setCampaignId] = useState("");
  const [pages, setPages] = useState<LandingPage[]>([]);
  const [destType, setDestType] = useState<"url" | "page">("url");
  const [landingPageId, setLandingPageId] = useState("");
  const [shortBase, setShortBase] = useState("");
  const [validFrom, setValidFrom] = useState("");
  const [validUntil, setValidUntil] = useState("");
  const [query, setQuery] = useState("");
  const [searchParams] = useSearchParams();
  const [campaignFilter, setCampaignFilter] = useState(searchParams.get("campaign") ?? "");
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
    setShortBase(await getShortUrlBase().catch(() => ""));

    if (!isLoggedIn) {
      setEnt(null);
      resetSchedule(0);
      setRows(
        anonStore.list().map((a) => ({ key: a.key, target: a.target, clicks: null, created: a.createdAt, campaignId: null, landingPageId: null })),
      );
      setLoading(false);
      return;
    }

    setLoading(true);
    try {
      const e = await loadEntitlements(); // also ensures an active org
      setEnt(e);
      resetSchedule(e?.maxTtlSeconds ?? 0);

      const [list, camps, pgs] = await Promise.all([
        api.listShortURLs(),
        api.listCampaigns().catch(() => []),
        api.listPages().catch(() => []),
      ]);
      setCampaigns(camps);
      setPages(pgs);
      setRows(
        list.map((s) => ({
          key: s.key,
          target: s.target,
          clicks: undefined,
          created: Date.parse(s.createdAt),
          campaignId: s.campaignId,
          landingPageId: s.landingPageId,
        })),
      );
      setLoading(false);

      // fill click totals from the stats endpoint, matched by key
      const results = await Promise.allSettled(list.map((s) => api.stats(s.key)));
      const totals: Record<string, number> = {};
      list.forEach((s, i) => {
        const r = results[i];
        totals[s.key] = r.status === "fulfilled" ? r.value.total : 0;
      });
      setRows((prev) => prev.map((r) => (r.key in totals ? { ...r, clicks: totals[r.key] } : r)));
    } catch (e) {
      setError(e instanceof Error ? e.message : "Failed to load links.");
      setLoading(false);
    }
  }, [isLoggedIn, resetSchedule]);

  useEffect(() => {
    void load();
  }, [load]);

  async function create(e: FormEvent) {
    e.preventDefault();

    // Destination is either a pasted URL or one of the org's landing pages. When a page is
    // chosen we still send a target (its public path) as the post-detach fallback; the server
    // resolves the live page URL from landingPageId on redirect.
    const usePage = destType === "page" && isLoggedIn;
    const page = usePage ? pages.find((p) => p.id === landingPageId) : undefined;
    if (usePage && !page) {
      setError("Choose a landing page, or switch to an external URL.");
      return;
    }
    // For a page link the server derives the target from the page; for a URL link it's required.
    const target = usePage ? "" : input.trim();
    if (!usePage && !target) return;

    const fromDate = new Date(validFrom);
    const untilDate = new Date(validUntil);
    if (untilDate <= fromDate) {
      setError("The expiry must be after the start time.");
      return;
    }
    if (capSec > 0 && (untilDate.getTime() - fromDate.getTime()) / 1000 > capSec) {
      setError(
        `Your ${ent?.name ?? "current"} plan allows a link to stay active for up to ${humanDuration(
          capSec,
        )}. Choose an earlier expiry or upgrade your plan.`,
      );
      return;
    }

    setCreating(true);
    setError(null);
    try {
      const body = {
        target,
        validFrom: fromDate.toISOString(),
        validUntil: untilDate.toISOString(),
        ...(customAllowed && customKey.trim() && { key: customKey.trim() }),
        ...(campaignId && { campaignId }),
        ...(usePage && page && { landingPageId: page.id }),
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
          campaignId: su.campaignId ?? null,
          landingPageId: su.landingPageId ?? null,
        },
        ...prev,
      ]);
      setInput("");
      setCustomKey("");
      setCampaignId("");
      setLandingPageId("");
      setDestType("url");
      resetSchedule(capSec);
    } catch (e) {
      setError(e instanceof Error ? e.message : "Couldn't shorten that link.");
    } finally {
      setCreating(false);
    }
  }

  function toggleSort(col: SortCol) {
    setSort((s) =>
      s.col === col
        ? { col, dir: s.dir === "asc" ? "desc" : "asc" }
        : { col, dir: col === "short" || col === "target" || col === "campaign" ? "asc" : "desc" },
    );
  }

  const campaignName = new Map(campaigns.map((c) => [c.id, c.name]));
  const pageName = new Map(pages.map((p) => [p.id, p.name]));
  const nameOf = (id: string | null) => (id ? campaignName.get(id) ?? "" : "");
  const q = query.trim().toLowerCase();
  const visibleRows = rows
    .filter((r) => {
      if (campaignFilter === "none") return r.campaignId == null;
      if (campaignFilter) return r.campaignId === campaignFilter;
      return true;
    })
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
          return (clickRank(a.clicks) - clickRank(b.clicks)) * dir;
        case "created":
          return (a.created - b.created) * dir;
      }
    });

  const capHint =
    capSec > 0
      ? `Your ${ent?.name ?? "current"} plan allows a link to stay active for up to ${humanDuration(capSec)}.`
      : "Links can stay active indefinitely on your plan.";

  function Th({ col, label }: { col: SortCol; label: string }) {
    const active = sort.col === col;
    return (
      <th>
        <button type="button" className={"th-sort" + (active ? " active" : "")} onClick={() => toggleSort(col)}>
          {label}
          {active && <span className="th-arrow">{sort.dir === "asc" ? "▲" : "▼"}</span>}
        </button>
      </th>
    );
  }

  return (
    <>
      <div className="page-head">
        <div>
          <h1>Links</h1>
          <div className="sub">{isLoggedIn ? "Signed in" : "Saved in this browser"}</div>
        </div>
      </div>

      <form className="card create" onSubmit={create}>
        {isLoggedIn && pages.length > 0 && (
          <div className="dest-toggle" role="group" aria-label="Destination type">
            <button type="button" className={destType === "url" ? "on" : ""} onClick={() => setDestType("url")}>
              External URL
            </button>
            <button type="button" className={destType === "page" ? "on" : ""} onClick={() => setDestType("page")}>
              Landing page
            </button>
          </div>
        )}
        <div className="create-row">
          {destType === "page" && isLoggedIn ? (
            <label className="field" aria-label="Landing page">
              <span className="glyph">🪪</span>
              <select value={landingPageId} onChange={(e) => setLandingPageId(e.target.value)}>
                <option value="">Choose a landing page…</option>
                {pages.map((p) => (
                  <option key={p.id} value={p.id}>{p.name}</option>
                ))}
              </select>
            </label>
          ) : (
            <label className="field" aria-label="URL to shorten">
              <span className="glyph">↳</span>
              <input
                type="text"
                placeholder="Paste a long URL to shorten…"
                value={input}
                onChange={(e) => setInput(e.target.value)}
              />
            </label>
          )}
          <button className="btn btn-primary" disabled={creating}>
            {creating ? <span className="spinner" /> : "Shorten"}
          </button>
        </div>

        <div className="schedule">
          {campaigns.length > 0 && (
            <label className="sched-field">
              <span>Campaign</span>
              <select value={campaignId} onChange={(e) => setCampaignId(e.target.value)}>
                <option value="">No campaign</option>
                {campaigns.map((c) => (
                  <option key={c.id} value={c.id}>{c.name}</option>
                ))}
              </select>
            </label>
          )}
          {customAllowed ? (
            <label className="sched-field">
              <span>Custom code</span>
              <input
                type="text"
                placeholder="my-code (optional)"
                value={customKey}
                onChange={(e) => setCustomKey(e.target.value)}
              />
            </label>
          ) : (
            <div
              className="locked-field"
              title="Custom short codes are a premium feature — upgrade to choose your own."
            >
              <label className="sched-field">
                <span>
                  Custom code <span className="lk">🔒</span>
                </span>
                <input type="text" placeholder="Premium feature" disabled />
              </label>
              <UpgradeButton label="Upgrade" />
            </div>
          )}

          <label className="sched-field">
            <span>Active from</span>
            <input type="datetime-local" value={validFrom} onChange={(e) => setValidFrom(e.target.value)} />
          </label>
          <label className="sched-field">
            <span>Expires</span>
            <input type="datetime-local" value={validUntil} onChange={(e) => setValidUntil(e.target.value)} />
          </label>
        </div>
        <div className="sched-hint">{capHint}</div>
      </form>

      {!isLoggedIn && rows.length > 0 && (
        <div className="banner">
          <span className="ico">🗂️</span>
          <div>
            <h3>These links live in this browser only.</h3>
            <p>Create a free account to keep them, see where your clicks come from, and change where a link points.</p>
          </div>
          <button className="btn btn-coral cta" onClick={() => navigate("/login")}>
            Claim my links
          </button>
        </div>
      )}

      {error && <div className="err">{error}</div>}

      <div className="card">
        {loading ? (
          <div className="empty">
            <span className="spinner" /> Loading…
          </div>
        ) : rows.length === 0 ? (
          <div className="empty">No links yet — paste a URL above to make your first one.</div>
        ) : (
          <>
            <div className="list-toolbar">
              <div className="filters">
                <input
                  className="search"
                  type="search"
                  placeholder="Search short or long URL…"
                  value={query}
                  onChange={(e) => setQuery(e.target.value)}
                />
                {campaigns.length > 0 && (
                  <select
                    className="filter-select"
                    value={campaignFilter}
                    onChange={(e) => setCampaignFilter(e.target.value)}
                  >
                    <option value="">All campaigns</option>
                    <option value="none">No campaign</option>
                    {campaigns.map((c) => (
                      <option key={c.id} value={c.id}>{c.name}</option>
                    ))}
                  </select>
                )}
              </div>
              <span className="muted" style={{ fontSize: 13 }}>
                {visibleRows.length} of {rows.length}
              </span>
            </div>
            <div className="table-wrap">
              <table className="links">
                <thead>
                  <tr>
                    <Th col="short" label="Short link" />
                    <Th col="target" label="Points to" />
                    <Th col="campaign" label="Campaign" />
                    <Th col="clicks" label="Clicks" />
                    <Th col="created" label="Created" />
                    <th />
                  </tr>
                </thead>
                <tbody>
                  {visibleRows.map((r) => {
                    const full = shortBase ? shortUrl(shortBase, r.key) : r.key;
                    return (
                      <tr key={r.key}>
                        <td>
                          <a className="lk-short" href={full} target="_blank" rel="noreferrer" title={full}>
                            {full}
                          </a>
                        </td>
                        <td>
                          {r.landingPageId ? (
                            <div className="lk-target">
                              <span className="pagepill" title={r.target}>🪪 {pageName.get(r.landingPageId) ?? "Landing page"}</span>
                            </div>
                          ) : (
                            <div className="lk-target" title={r.target}>
                              {r.target}
                            </div>
                          )}
                        </td>
                        <td>
                          <span className="muted">{nameOf(r.campaignId) || "—"}</span>
                        </td>
                        <td>
                          {r.clicks === null ? (
                            <span className="pending">Sign in to see</span>
                          ) : r.clicks === undefined ? (
                            <span className="pending">…</span>
                          ) : (
                            <span className="clicks">{r.clicks.toLocaleString()}</span>
                          )}
                        </td>
                        <td>
                          <span className="muted" title={new Date(r.created).toLocaleString()}>
                            {new Date(r.created).toLocaleDateString()}
                          </span>
                        </td>
                        <td>
                          <div className="row-actions">
                            {isLoggedIn && (
                              <button className="iconbtn icon" title="Analytics" aria-label="Analytics" onClick={() => navigate(`/analytics/${r.key}`)}>📊</button>
                            )}
                            <button className="iconbtn icon" title="QR code" aria-label="QR code" onClick={() => setQr({ url: full, key: r.key })}>▦</button>
                            <button className="iconbtn icon" title="Copy short link" aria-label="Copy short link" onClick={() => void navigator.clipboard?.writeText(full)}>⧉</button>
                          </div>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
            {visibleRows.length === 0 && <div className="empty">No links match “{query}”.</div>}
          </>
        )}
      </div>
      {qr && <QRPanel url={qr.url} shortKey={qr.key} canBrand={(ent?.plan ?? 0) > 0} onClose={() => setQr(null)} />}
    </>
  );
}
