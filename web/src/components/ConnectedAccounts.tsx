import { useEffect, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { api, BASE } from "../api/client";
import { getAuthConfig } from "../lib/config";

const LABELS: Record<string, string> = { google: "Google", github: "GitHub", facebook: "Facebook" };

// Settings card to link/unlink social sign-in providers. Only shown in AUTH_MODE=local when at least
// one provider is configured.
export function ConnectedAccounts() {
  const [params] = useSearchParams();
  const [providers, setProviders] = useState<string[]>([]);
  const [linked, setLinked] = useState<{ provider: string; email: string }[]>([]);
  const [local, setLocal] = useState(false);
  const [error, setError] = useState<string | null>(params.get("linkError") ? `Couldn't link ${params.get("linkError")}.` : null);
  const note = params.get("linked") ? `Linked ${params.get("linked")}.` : null;

  async function reload() {
    setLinked(await api.listIdentities().catch(() => []));
  }
  useEffect(() => {
    getAuthConfig().then((c) => {
      setLocal(c.authMode === "local");
      setProviders(c.oauthProviders);
      if (c.authMode === "local" && c.oauthProviders.length) void reload();
    }).catch(() => {});
  }, []);

  if (!local || providers.length === 0) return null;

  const linkedBy = new Map(linked.map((l) => [l.provider, l.email]));

  async function link(p: string) {
    try {
      const { linkToken } = await api.linkToken();
      window.location.href = `${BASE}/auth/oauth/${p}/start?link=${encodeURIComponent(linkToken)}`;
    } catch {
      setError("Couldn't start linking.");
    }
  }
  async function unlink(p: string) {
    setError(null);
    try {
      await api.unlinkIdentity(p);
      await reload();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Couldn't unlink.");
    }
  }

  return (
    <div className="card pad">
      <div className="chart-head"><h2>Connected accounts</h2></div>
      {note && <div className="muted" style={{ marginBottom: 8 }}>{note}</div>}
      {error && <div className="err">{error}</div>}
      <div style={{ display: "grid", gap: 10, marginTop: 8 }}>
        {providers.map((p) => {
          const email = linkedBy.get(p);
          return (
            <div key={p} style={{ display: "flex", justifyContent: "space-between", alignItems: "center" }}>
              <div>
                <strong>{LABELS[p] ?? p}</strong>
                {email && <div className="muted" style={{ fontSize: 12.5 }}>{email}</div>}
              </div>
              {email
                ? <button className="btn btn-ghost btn-sm" onClick={() => void unlink(p)}>Unlink</button>
                : <button className="btn btn-ghost btn-sm" onClick={() => void link(p)}>Link</button>}
            </div>
          );
        })}
      </div>
    </div>
  );
}
