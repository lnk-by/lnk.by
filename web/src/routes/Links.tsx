import { useCallback, useEffect, useState, type FormEvent } from "react";
import { useNavigate } from "react-router-dom";
import { api } from "../api/client";
import { useSession } from "../lib/useSession";
import { anonStore } from "../lib/anonStore";
import { loadEntitlements } from "../lib/entitlements";
import { getShortUrlBase, shortUrl } from "../lib/config";
import { UpgradeButton } from "../components/Upgrade";
import type { Entitlements } from "../api/types";

interface Row {
  key: string;
  target: string;
  // number = click total; undefined = still loading; null = withheld from guests
  clicks: number | null | undefined;
}

const YEAR_SEC = 365 * 24 * 3600;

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
  const [shortBase, setShortBase] = useState("");
  const [validFrom, setValidFrom] = useState("");
  const [validUntil, setValidUntil] = useState("");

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
      setRows(anonStore.list().map((a) => ({ key: a.key, target: a.target, clicks: null })));
      setLoading(false);
      return;
    }

    setLoading(true);
    try {
      const e = await loadEntitlements(); // also ensures an active org
      setEnt(e);
      resetSchedule(e?.maxTtlSeconds ?? 0);

      const list = await api.listShortURLs();
      setRows(list.map((s) => ({ key: s.key, target: s.target, clicks: undefined })));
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
    const target = input.trim();
    if (!target) return;

    const fromDate = new Date(validFrom);
    const untilDate = new Date(validUntil);
    if (untilDate <= fromDate) {
      setError("The expiry must be after the start time.");
      return;
    }
    // Enforce the plan's max lifetime in the UI (the server also caps it).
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
      };
      const su = isLoggedIn
        ? await api.createShortURL(body)
        : await api.createShortURL(body, { anonymous: true });
      if (!isLoggedIn) anonStore.add({ key: su.key, target: su.target, createdAt: Date.now() });
      setRows((prev) => [{ key: su.key, target: su.target, clicks: isLoggedIn ? 0 : null }, ...prev]);
      setInput("");
      setCustomKey("");
      resetSchedule(capSec);
    } catch (e) {
      setError(e instanceof Error ? e.message : "Couldn't shorten that link.");
    } finally {
      setCreating(false);
    }
  }

  const capHint =
    capSec > 0
      ? `Your ${ent?.name ?? "current"} plan allows a link to stay active for up to ${humanDuration(capSec)}.`
      : "Links can stay active indefinitely on your plan.";

  return (
    <>
      <div className="page-head">
        <div>
          <h1>Links</h1>
          <div className="sub">{isLoggedIn ? "Signed in" : "Saved in this browser"}</div>
        </div>
      </div>

      <form className="card create" onSubmit={create}>
        <div className="create-row">
          <label className="field" aria-label="URL to shorten">
            <span className="glyph">↳</span>
            <input
              type="text"
              placeholder="Paste a long URL to shorten…"
              value={input}
              onChange={(e) => setInput(e.target.value)}
            />
          </label>
          <button className="btn btn-primary" disabled={creating}>
            {creating ? <span className="spinner" /> : "Shorten"}
          </button>
        </div>

        <div className="schedule">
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
          <div className="table-wrap">
            <table className="links">
              <thead>
                <tr>
                  <th>Short link</th>
                  <th>Points to</th>
                  <th>Clicks</th>
                  <th />
                </tr>
              </thead>
              <tbody>
                {rows.map((r) => {
                  const full = shortBase ? shortUrl(shortBase, r.key) : r.key;
                  return (
                    <tr key={r.key}>
                      <td>
                        <a className="lk-short" href={full} target="_blank" rel="noreferrer">
                          {full}
                        </a>
                      </td>
                      <td>
                        <div className="lk-target" title={r.target}>
                          {r.target}
                        </div>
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
                        <div style={{ display: "flex", gap: 6 }}>
                          {isLoggedIn && (
                            <button className="iconbtn" onClick={() => navigate(`/analytics/${r.key}`)}>Stats</button>
                          )}
                          <button className="iconbtn" onClick={() => void navigator.clipboard?.writeText(full)}>
                            Copy
                          </button>
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </div>
    </>
  );
}
