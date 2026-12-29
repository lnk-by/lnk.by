import { useCallback, useEffect, useState, type FormEvent } from "react";
import { Link } from "react-router-dom";
import { api, BASE } from "../api/client";
import { SignInPrompt } from "../components/SignInPrompt";
import { useConfirm } from "../components/Confirm";
import { ensureActiveOrg } from "../lib/org";
import { useSession } from "../lib/useSession";
import type { APIToken, APITokenList } from "../api/types";
import { fmtDate, fmtDateTime, t } from "../lib/i18n";
import { FullActions, RewardHintLine, UsageMeter } from "../components/UsageMeter";
import { LimitNudge } from "../components/LimitNudge";
import { useUsage } from "../lib/useUsage";

function msg(e: unknown, fallback: string): string {
  return e instanceof Error ? e.message : fallback;
}

// A lifetime the plan offers ("12h", "30d" or "never"; GET /apitokens lists them, the first is the default).
const lifetimeLabel = (l: string) => {
  if (l === "never") return t("Never expires");
  const n = Number(l.slice(0, -1));
  return l.endsWith("h") ? t("{count} hours", { count: n }) : t("{count} days", { count: n });
};

// The API's absolute address, for the example: BASE may be a path on this site ("/api").
const apiBase = () => new URL(BASE, window.location.origin).toString().replace(/\/$/, "");

export default function ApiTokens() {
  const { isLoggedIn } = useSession();
  const confirm = useConfirm();
  const [data, setData] = useState<APITokenList | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [name, setName] = useState("");
  const [lifetime, setLifetime] = useState(""); // "" = the plan's first
  const [busy, setBusy] = useState(false);
  const [created, setCreated] = useState<(APIToken & { token: string }) | null>(null);
  const [copied, setCopied] = useState(false);
  const meters = useUsage();
  const reloadMeters = meters.reload;

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      await ensureActiveOrg();
      setData(await api.listAPITokens());
    } catch (e) {
      setError(msg(e, t("Failed to load API tokens.")));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    if (isLoggedIn) void load();
    else setLoading(false);
  }, [isLoggedIn, load]);

  const limit = data?.limit ?? 0;
  const noApi = data !== null && limit === 0;
  const atLimit = data !== null && limit > 0 && data.used >= limit;

  async function create(e: FormEvent) {
    e.preventDefault();
    if (!name.trim()) return;
    setBusy(true);
    setError(null);
    try {
      const tok = await api.createAPIToken(name.trim(), lifetime || (data?.lifetimes[0] ?? ""));
      setCreated(tok);
      setCopied(false);
      setName("");
      setData((d) => (d ? { ...d, used: d.used + 1, tokens: [tok, ...d.tokens] } : d));
      reloadMeters();
    } catch (e) {
      setError(msg(e, t("Couldn't create the token.")));
    } finally {
      setBusy(false);
    }
  }

  async function revoke(tok: APIToken) {
    const ok = await confirm({
      title: t("Revoke “{name}”?", { name: tok.name }),
      body: t("Scripts and integrations using this token stop working at once."),
      confirmLabel: t("Revoke"),
      danger: true,
    });
    if (!ok) return;
    setError(null);
    try {
      await api.deleteAPIToken(tok.id);
      setData((d) => (d ? { ...d, used: Math.max(0, d.used - 1), tokens: d.tokens.filter((x) => x.id !== tok.id) } : d));
      if (created?.id === tok.id) setCreated(null);
      reloadMeters();
    } catch (e) {
      setError(msg(e, t("Couldn't revoke the token.")));
    }
  }

  async function copy(text: string) {
    try {
      await navigator.clipboard.writeText(text);
      setCopied(true);
    } catch {
      setCopied(false);
    }
  }

  if (!isLoggedIn) {
    return (
      <>
        <div className="page-head"><h1>{t("API tokens")}</h1></div>
        <SignInPrompt note={t("Create links and read stats from your own scripts and integrations.")} />
      </>
    );
  }

  const showOwner = data?.tokens.some((x) => x.email && x.email !== data.tokens[0]?.email) ?? false;

  return (
    <>
      <div className="page-head">
        <div>
          <h1>{t("API tokens")}</h1>
          <div className="sub">
            {t("A token lets a script or an integration use lnk.by as you, in this organization only: links, QR codes, campaigns, pages and stats. It can't manage members, plans or other tokens.")}{" "}
            <a href={`${apiBase()}/docs`} target="_blank" rel="noreferrer">{t("API reference")}</a>
          </div>
        </div>
        {data && !meters.usage && (
          <span className="muted">
            {limit < 0 ? t("{count} tokens", { count: data.used }) : t("{used} of {max}", { used: data.used, max: limit })}
          </span>
        )}
      </div>
      {!noApi && <UsageMeter field="maxApiTokens" state={meters} />}

      {error && <div className="err">{error}</div>}
      <LimitNudge error={error} />

      {noApi ? (
        <div className="card">
          <div className="empty">
            {t("API access isn't included in your plan.")} <Link to="/plan">{t("See plans")}</Link>
            <div className="limit-nudge" style={{ justifyContent: "center", marginTop: 10 }}>
              <FullActions field="maxApiTokens" state={meters} />
            </div>
            <RewardHintLine field="maxApiTokens" terms={meters.terms} isAdmin={!!meters.usage?.isAdmin} />
          </div>
        </div>
      ) : (
        <form className="card create" onSubmit={create}>
          <div className="create-row">
            <label className="field" aria-label={t("Token name")}>
              <span className="glyph">🔑</span>
              <input type="text" maxLength={128} placeholder={t("Name, e.g. CRM integration")} value={name} disabled={atLimit} onChange={(e) => setName(e.target.value)} />
            </label>
            <select className="filter-select" value={lifetime || (data?.lifetimes[0] ?? "")} disabled={atLimit} onChange={(e) => setLifetime(e.target.value)} aria-label={t("Expires")}>
              {(data?.lifetimes ?? []).map((l) => <option key={l} value={l}>{lifetimeLabel(l)}</option>)}
            </select>
            {atLimit ? (
              <FullActions field="maxApiTokens" state={meters} />
            ) : (
              <button className="btn btn-primary" disabled={busy || !name.trim()}>
                {busy ? <span className="spinner" /> : t("Create token")}
              </button>
            )}
          </div>
          {atLimit && <div className="sched-hint">{t("Your plan's limit is reached: revoke a token or upgrade the plan.")}</div>}
        </form>
      )}

      {created && (
        <div className="card token-created" role="status">
          <strong>{t("Copy your new token now. You won't be able to see it again.")}</strong>
          <div className="token-secret-row">
            <code className="token-secret" dir="ltr">{created.token}</code>
            <button className="btn btn-ghost btn-sm" type="button" onClick={() => void copy(created.token)}>{copied ? t("Copied") : t("Copy")}</button>
          </div>
          <div className="muted" style={{ fontSize: 12.5 }}>{t("Try it:")}</div>
          <pre className="token-example" dir="ltr">{`curl -X POST ${apiBase()}/shorturls \\
  -H "Authorization: Bearer ${created.token}" \\
  -H "Content-Type: application/json" \\
  -d '{"target": "https://example.com"}'`}</pre>
          <button className="btn btn-ghost btn-sm" type="button" onClick={() => setCreated(null)}>{t("Done")}</button>
        </div>
      )}

      <div className="card">
        {loading ? (
          <div className="empty"><span className="spinner" /> {t("Loading…")}</div>
        ) : !data || data.tokens.length === 0 ? (
          <div className="empty">{noApi ? t("No tokens.") : t("No tokens yet — create one above.")}</div>
        ) : (
          <div className="table-wrap">
            <table className="links">
              <thead>
                <tr>
                  <th>{t("Name")}</th>
                  <th>{t("Token")}</th>
                  {showOwner && <th>{t("Member")}</th>}
                  <th>{t("Created")}</th>
                  <th>{t("Last used")}</th>
                  <th>{t("Expires")}</th>
                  <th />
                </tr>
              </thead>
              <tbody>
                {data.tokens.map((x) => {
                  const expired = !!x.expiresAt && new Date(x.expiresAt).getTime() < Date.now();
                  return (
                    <tr key={x.id}>
                      <td><strong>{x.name}</strong></td>
                      <td><code className="mono muted" dir="ltr">{x.prefix}…</code></td>
                      {showOwner && <td><span className="muted" dir="ltr">{x.email}</span></td>}
                      <td><span className="muted" title={fmtDateTime(x.createdAt)}>{fmtDate(x.createdAt)}</span></td>
                      <td><span className="muted" title={x.lastUsedAt ? fmtDateTime(x.lastUsedAt) : undefined}>{x.lastUsedAt ? fmtDate(x.lastUsedAt) : t("never")}</span></td>
                      <td>
                        {x.expiresAt
                          ? <span className="muted" style={expired ? { color: "var(--bad)" } : undefined} title={fmtDateTime(x.expiresAt)}>{expired ? t("expired") : fmtDate(x.expiresAt)}</span>
                          : <span className="muted">{t("never")}</span>}
                      </td>
                      <td style={{ textAlign: "end" }}>
                        <button className="btn btn-ghost btn-sm" onClick={() => void revoke(x)}>{t("Revoke")}</button>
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
