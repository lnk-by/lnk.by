import { useCallback, useEffect, useState, type FormEvent } from "react";
import { useNavigate } from "react-router-dom";
import { api } from "../api/client";
import { session } from "../lib/session";
import { useSession } from "../lib/useSession";
import { anonStore } from "../lib/anonStore";

interface Row {
  key: string;
  target: string;
  // number = click total; undefined = still loading; null = withheld from guests
  clicks: number | null | undefined;
}

// Ensure the signed-in caller has an active org (create one if they have none).
async function ensureOrg(): Promise<void> {
  if (session.orgId) return;
  const orgs = await api.listOrganizations();
  const org = orgs[0] ?? (await api.createOrganization("My organization"));
  session.setActiveOrg(org.id);
}

export default function Links() {
  const { isLoggedIn } = useSession();
  const navigate = useNavigate();

  const [rows, setRows] = useState<Row[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [input, setInput] = useState("");
  const [creating, setCreating] = useState(false);
  const [showSchedule, setShowSchedule] = useState(false);
  const [validFrom, setValidFrom] = useState("");
  const [validUntil, setValidUntil] = useState("");

  const load = useCallback(async () => {
    setError(null);
    if (!isLoggedIn) {
      setRows(anonStore.list().map((a) => ({ key: a.key, target: a.target, clicks: null })));
      setLoading(false);
      return;
    }
    setLoading(true);
    try {
      await ensureOrg();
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
  }, [isLoggedIn]);

  useEffect(() => {
    void load();
  }, [load]);

  async function create(e: FormEvent) {
    e.preventDefault();
    const target = input.trim();
    if (!target) return;

    // datetime-local values are local wall-clock; convert to RFC3339 (UTC) for the API.
    const from = validFrom ? new Date(validFrom).toISOString() : undefined;
    const until = validUntil ? new Date(validUntil).toISOString() : undefined;
    if (from && until && new Date(until) <= new Date(from)) {
      setError("The expiry must be after the start time.");
      return;
    }

    setCreating(true);
    setError(null);
    try {
      const body = { target, ...(from && { validFrom: from }), ...(until && { validUntil: until }) };
      const su = isLoggedIn
        ? await api.createShortURL(body)
        : await api.createShortURL(body, { anonymous: true });
      if (!isLoggedIn) anonStore.add({ key: su.key, target: su.target, createdAt: Date.now() });
      setRows((prev) => [{ key: su.key, target: su.target, clicks: isLoggedIn ? 0 : null }, ...prev]);
      setInput("");
      setValidFrom("");
      setValidUntil("");
      setShowSchedule(false);
    } catch (e) {
      setError(e instanceof Error ? e.message : "Couldn't shorten that link.");
    } finally {
      setCreating(false);
    }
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

        <button
          type="button"
          className="schedule-toggle"
          aria-expanded={showSchedule}
          onClick={() => setShowSchedule((s) => !s)}
        >
          {showSchedule ? "▾" : "▸"} Schedule (optional)
        </button>

        {showSchedule && (
          <div className="schedule">
            <label className="sched-field">
              <span>Active from</span>
              <input type="datetime-local" value={validFrom} onChange={(e) => setValidFrom(e.target.value)} />
            </label>
            <label className="sched-field">
              <span>Expires</span>
              <input type="datetime-local" value={validUntil} onChange={(e) => setValidUntil(e.target.value)} />
            </label>
            <span className="sched-hint">Leave blank for “active now, never expires”. Your plan may cap the maximum lifetime.</span>
          </div>
        )}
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
                {rows.map((r) => (
                  <tr key={r.key}>
                    <td>
                      <span className="lk-short">lnk.by/{r.key}</span>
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
                        <button
                          className="iconbtn"
                          onClick={() => void navigator.clipboard?.writeText(`lnk.by/${r.key}`)}
                        >
                          Copy
                        </button>
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>
    </>
  );
}
