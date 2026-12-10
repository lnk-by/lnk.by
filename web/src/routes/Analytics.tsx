import { useCallback, useEffect, useState } from "react";
import { useNavigate } from "react-router-dom";
import { api } from "../api/client";
import { ensureActiveOrg } from "../lib/org";
import { useSession } from "../lib/useSession";
import type { ShortURL } from "../api/types";

export default function Analytics() {
  const { isLoggedIn } = useSession();
  const navigate = useNavigate();
  const [links, setLinks] = useState<ShortURL[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      await ensureActiveOrg();
      setLinks(await api.listShortURLs());
    } catch (e) {
      setError(e instanceof Error ? e.message : "Failed to load links.");
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    if (isLoggedIn) void load();
    else setLoading(false);
  }, [isLoggedIn, load]);

  if (!isLoggedIn) {
    return (
      <>
        <div className="page-head"><h1>Analytics</h1></div>
        <div className="card"><div className="empty">Sign in to see link analytics.</div></div>
      </>
    );
  }

  return (
    <>
      <div className="page-head">
        <div>
          <h1>Analytics</h1>
          <div className="sub">Pick a link to see its clicks over time, hours, countries and devices.</div>
        </div>
      </div>

      {error && <div className="err">{error}</div>}

      <div className="card">
        {loading ? (
          <div className="empty"><span className="spinner" /> Loading…</div>
        ) : links.length === 0 ? (
          <div className="empty">No links yet — make one on the Links page first.</div>
        ) : (
          <div className="table-wrap">
            <table className="links">
              <thead>
                <tr><th>Link</th><th>Points to</th><th /></tr>
              </thead>
              <tbody>
                {links.map((l) => (
                  <tr key={l.key}>
                    <td><span className="lk-short">lnk.by/{l.key}</span></td>
                    <td><div className="lk-target" title={l.target}>{l.target}</div></td>
                    <td>
                      <button className="iconbtn key" onClick={() => navigate(`/analytics/${l.key}`)}>View stats →</button>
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
