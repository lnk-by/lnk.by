import { useCallback, useEffect, useState, type FormEvent } from "react";
import { Link } from "react-router-dom";
import { api, ApiError, BASE } from "../api/client";
import { SignInPrompt } from "../components/SignInPrompt";
import { useConfirm } from "../components/Confirm";
import { ensureActiveOrg } from "../lib/org";
import { session } from "../lib/session";
import { useSession } from "../lib/useSession";
import { fmtDate, fmtDateTime, fmtNum, t } from "../lib/i18n";
import { rich } from "../lib/rich";
import type { ConversionKey, ConversionModel, ConversionSettingsView } from "../api/types";

// The API's absolute address, for the snippet and the examples: BASE may be a path on this site ("/api").
const apiBase = () => new URL(BASE, window.location.origin).toString().replace(/\/$/, "");

const msg = (e: unknown, fallback: string) => (e instanceof Error ? e.message : fallback);

/** One origin per line (or comma-separated) → a list without blanks. */
export function parseOrigins(text: string): string[] {
  return text.split(/[\s,]+/).map((s) => s.trim()).filter(Boolean);
}

/** The <script> tag a site adds to its pages for the key. */
export function scriptSnippet(api: string, key: string, days: number): string {
  return `<script src="${api}/lnkby.js" data-key="${key}" data-days="${days}" async></script>`;
}

const keyState = (k: ConversionKey, now: number): "revoked" | "expiring" | "expired" | "active" => {
  if (k.revokedAt) return "revoked";
  if (k.expiresAt) return new Date(k.expiresAt).getTime() <= now ? "expired" : "expiring";
  return "active";
};

// Conversion tracking settings of the active organization (docs/CONVERSIONS.md): the default for links,
// the attribution model and window (members read, admins change), the publishable keys for lnkby.js with
// their allowed origins (admins), and how to report conversions from a site or a backend.
export default function ConversionSettings() {
  const { isLoggedIn } = useSession();
  const confirm = useConfirm();
  const [orgId, setOrgId] = useState<string | null>(null);
  const [view, setView] = useState<ConversionSettingsView | null>(null);
  const [draft, setDraft] = useState<{ enabled: boolean; model: ConversionModel; windowDays: string } | null>(null);
  const [keys, setKeys] = useState<ConversionKey[] | null>(null); // null = not an admin (or not loaded)
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [saved, setSaved] = useState(false);
  const [busy, setBusy] = useState(false);
  const [newName, setNewName] = useState("");
  const [newOrigins, setNewOrigins] = useState("");
  const [editingKey, setEditingKey] = useState<{ id: string; name: string; origins: string } | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      await ensureActiveOrg();
      const oid = session.orgId;
      if (!oid) throw new Error(t("Choose an organization first."));
      setOrgId(oid);
      const v = await api.getConversionSettings(oid);
      setView(v);
      setDraft({ enabled: v.enabled, model: v.model, windowDays: String(v.windowDays) });
      try {
        setKeys(await api.listConversionKeys(oid));
      } catch (e) {
        if (!(e instanceof ApiError && e.status === 403)) throw e;
        setKeys(null);
      }
    } catch (e) {
      setError(msg(e, t("Couldn't load the conversion settings.")));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    if (isLoggedIn) void load();
    else setLoading(false);
  }, [isLoggedIn, load]);

  const isAdmin = keys !== null;

  async function save(e: FormEvent) {
    e.preventDefault();
    if (!orgId || !draft) return;
    const windowDays = Number(draft.windowDays);
    if (!Number.isInteger(windowDays) || windowDays < 1 || windowDays > 365) {
      setError(t("The attribution window must be 1 to 365 days."));
      return;
    }
    setBusy(true);
    setError(null);
    try {
      const v = await api.setConversionSettings(orgId, { enabled: draft.enabled, model: draft.model, windowDays });
      setView(v);
      setDraft({ enabled: v.enabled, model: v.model, windowDays: String(v.windowDays) });
      setSaved(true);
      setTimeout(() => setSaved(false), 1500);
    } catch (e) {
      setError(msg(e, t("Couldn't save.")));
    } finally {
      setBusy(false);
    }
  }

  async function createKey(e: FormEvent) {
    e.preventDefault();
    if (!orgId) return;
    const origins = parseOrigins(newOrigins);
    if (origins.length === 0) {
      setError(t("Add at least one allowed origin, e.g. https://shop.example.com."));
      return;
    }
    setBusy(true);
    setError(null);
    try {
      const k = await api.createConversionKey(orgId, { name: newName.trim(), allowedOrigins: origins });
      setKeys((ks) => [k, ...(ks ?? [])]);
      setNewName("");
      setNewOrigins("");
    } catch (e) {
      setError(msg(e, t("Couldn't create the key.")));
    } finally {
      setBusy(false);
    }
  }

  async function saveKey(e: FormEvent) {
    e.preventDefault();
    if (!orgId || !editingKey) return;
    setError(null);
    try {
      const k = await api.updateConversionKey(orgId, editingKey.id, { name: editingKey.name.trim(), allowedOrigins: parseOrigins(editingKey.origins) });
      setKeys((ks) => (ks ?? []).map((x) => (x.id === k.id ? k : x)));
      setEditingKey(null);
    } catch (e) {
      setError(msg(e, t("Couldn't save the key.")));
    }
  }

  async function rotate(k: ConversionKey) {
    if (!orgId) return;
    const ok = await confirm({
      title: t("Rotate “{name}”?", { name: k.name || k.key }),
      body: t("A new key is made with the same origins. The old one keeps working for 24 hours, so you can update your pages."),
      confirmLabel: t("Rotate"),
    });
    if (!ok) return;
    setError(null);
    try {
      await api.rotateConversionKey(orgId, k.id);
      setKeys(await api.listConversionKeys(orgId));
    } catch (e) {
      setError(msg(e, t("Couldn't rotate the key.")));
    }
  }

  async function revoke(k: ConversionKey) {
    if (!orgId) return;
    const ok = await confirm({
      title: t("Revoke “{name}”?", { name: k.name || k.key }),
      body: t("Pages using this key stop reporting conversions at once."),
      confirmLabel: t("Revoke"),
      danger: true,
    });
    if (!ok) return;
    setError(null);
    try {
      await api.revokeConversionKey(orgId, k.id);
      setKeys(await api.listConversionKeys(orgId));
    } catch (e) {
      setError(msg(e, t("Couldn't revoke the key.")));
    }
  }

  if (!isLoggedIn) {
    return (
      <>
        <div className="page-head"><h1>{t("Conversion tracking")}</h1></div>
        <SignInPrompt note={t("See which links bring sign-ups and sales.")} />
      </>
    );
  }

  const now = Date.now();
  const activeKey = keys?.find((k) => keyState(k, now) === "active");
  const days = view?.windowDays ?? 90;
  const base = apiBase();

  return (
    <>
      <div className="page-head">
        <div>
          <h1>{t("Conversion tracking")}</h1>
          <div className="sub">
            {t("Each click on a tracked link gets a click id (lnk_cid) added to the destination. Your site or backend reports sign-ups (leads) and sales with it, and Analytics shows which links, campaigns and QR codes brought them.")}
          </div>
        </div>
        {view?.available && (
          <span className="muted" data-testid="conv-usage">
            {view.limit < 0
              ? t("{count} conversions this month · unlimited", { count: view.used })
              : t("{used} of {limit} conversions this month", { used: fmtNum(view.used), limit: fmtNum(view.limit) })}
          </span>
        )}
      </div>

      {error && <div className="err">{error}</div>}

      {loading ? (
        <div className="card"><div className="empty"><span className="spinner" /> {t("Loading…")}</div></div>
      ) : view && draft ? (
        <>
          {!view.available && (
            <div className="card">
              <div className="empty">
                {t("Conversion tracking isn't included in your plan.")} <Link to="/plan">{t("See plans")}</Link>
              </div>
            </div>
          )}

          <form className="card pad" onSubmit={save} aria-label={t("Attribution")}>
            <div className="chart-head"><h2>{t("Attribution")}</h2></div>
            <label className="field-row">
              <span>{t("Track new and inheriting links")}</span>
              <select aria-label={t("Track new and inheriting links")} value={draft.enabled ? "on" : "off"} disabled={!isAdmin || (!view.available && !draft.enabled)}
                onChange={(e) => setDraft({ ...draft, enabled: e.target.value === "on" })}>
                <option value="off">{t("Off")}</option>
                <option value="on" disabled={!view.available}>{t("On")}</option>
              </select>
            </label>
            <label className="field-row">
              <span>{t("Credit a conversion to")}</span>
              <select aria-label={t("Credit a conversion to")} value={draft.model} disabled={!isAdmin} onChange={(e) => setDraft({ ...draft, model: e.target.value as ConversionModel })}>
                <option value="last">{t("The last click (recommended)")}</option>
                <option value="first">{t("The first click")}</option>
              </select>
            </label>
            <label className="field-row">
              <span>{t("Attribution window, days")}</span>
              <input aria-label={t("Attribution window, days")} type="number" min={1} max={365} value={draft.windowDays} disabled={!isAdmin}
                onChange={(e) => setDraft({ ...draft, windowDays: e.target.value })} />
            </label>
            <div className="muted" style={{ fontSize: 12.5, marginTop: 8 }}>
              {t("A conversion counts for a click at most this many days old (90 is common). Links can be turned on or off one by one in the link editor; links that existed before keep following this default.")}
            </div>
            {isAdmin ? (
              <div style={{ marginTop: 12 }}>
                <button className="btn btn-primary btn-sm" disabled={busy}>{t("Save")}</button>
                {saved && <span className="muted" style={{ marginInlineStart: 8 }}>{t("Saved.")}</span>}
              </div>
            ) : (
              <div className="muted" style={{ fontSize: 12.5, marginTop: 8 }}>{t("Only organization admins can change these settings.")}</div>
            )}
          </form>

          {isAdmin && (
            <div className="card pad">
              <div className="chart-head"><h2>{t("Publishable keys")}</h2></div>
              <div className="muted" style={{ marginBottom: 12 }}>
                {t("For lnkby.js on your pages. A key is public: it only works from the origins you allow, and what browsers report is marked unverified. Report sales from your backend with an API token when you can.")}
              </div>
              {view.available && (
                <form className="create-row" onSubmit={createKey} aria-label={t("New key")}>
                  <input type="text" aria-label={t("Key name")} placeholder={t("Name, e.g. Shop")} maxLength={128} value={newName} onChange={(e) => setNewName(e.target.value)} />
                  <input type="text" aria-label={t("Allowed origins")} placeholder="https://shop.example.com" dir="ltr" value={newOrigins} onChange={(e) => setNewOrigins(e.target.value)} />
                  <button className="btn btn-primary btn-sm" disabled={busy}>{t("Create key")}</button>
                </form>
              )}
              {keys && keys.length > 0 ? (
                <div className="table-wrap">
                  <table className="links">
                    <thead>
                      <tr>
                        <th>{t("Name")}</th>
                        <th>{t("Key")}</th>
                        <th>{t("Allowed origins")}</th>
                        <th>{t("Last used")}</th>
                        <th>{t("Status")}</th>
                        <th />
                      </tr>
                    </thead>
                    <tbody>
                      {keys.map((k) => {
                        const st = keyState(k, now);
                        const live = st === "active" || st === "expiring";
                        return (
                          <tr key={k.id} data-key-id={k.id}>
                            <td><strong>{k.name || "—"}</strong></td>
                            <td><code className="mono" dir="ltr">{k.key}</code></td>
                            <td><span className="muted" dir="ltr">{k.allowedOrigins.join(", ")}</span></td>
                            <td><span className="muted" title={k.lastUsedAt ? fmtDateTime(k.lastUsedAt) : undefined}>{k.lastUsedAt ? fmtDate(k.lastUsedAt) : t("never")}</span></td>
                            <td>
                              {st === "active" && t("Active")}
                              {st === "expiring" && t("Works until {date}", { date: fmtDateTime(k.expiresAt!) })}
                              {st === "expired" && t("Expired")}
                              {st === "revoked" && t("Revoked")}
                            </td>
                            <td style={{ whiteSpace: "nowrap" }}>
                              {live && (
                                <>
                                  <button type="button" className="btn btn-ghost btn-sm" onClick={() => setEditingKey({ id: k.id, name: k.name, origins: k.allowedOrigins.join("\n") })}>{t("Edit")}</button>
                                  {st === "active" && view.available && <button type="button" className="btn btn-ghost btn-sm" onClick={() => void rotate(k)}>{t("Rotate")}</button>}
                                  <button type="button" className="btn btn-ghost btn-sm" onClick={() => void revoke(k)}>{t("Revoke")}</button>
                                </>
                              )}
                            </td>
                          </tr>
                        );
                      })}
                    </tbody>
                  </table>
                </div>
              ) : (
                <div className="empty">{t("No keys yet.")}</div>
              )}
              {editingKey && (
                <form className="card pad" onSubmit={saveKey} aria-label={t("Edit key")} style={{ marginTop: 12 }}>
                  <label className="field-row">
                    <span>{t("Key name")}</span>
                    <input type="text" aria-label={t("Key name")} maxLength={128} value={editingKey.name} onChange={(e) => setEditingKey({ ...editingKey, name: e.target.value })} />
                  </label>
                  <label className="field-row">
                    <span>{t("Allowed origins")}</span>
                    <textarea aria-label={t("Allowed origins")} rows={3} dir="ltr" value={editingKey.origins} onChange={(e) => setEditingKey({ ...editingKey, origins: e.target.value })} />
                  </label>
                  <div className="muted" style={{ fontSize: 12.5 }}>{t("One per line: scheme, host and port, e.g. https://www.shop.example.com.")}</div>
                  <div style={{ marginTop: 8 }}>
                    <button className="btn btn-primary btn-sm">{t("Save")}</button>{" "}
                    <button type="button" className="btn btn-ghost btn-sm" onClick={() => setEditingKey(null)}>{t("Cancel")}</button>
                  </div>
                </form>
              )}
            </div>
          )}

          {view.available && (
            <div className="card pad">
              <div className="chart-head"><h2>{t("Set up your site")}</h2></div>
              <div className="muted" style={{ marginBottom: 8 }}>{t("1. Add the script to every page of your site (it keeps the click id in a first-party cookie for the window):")}</div>
              <pre className="token-example" dir="ltr" data-testid="conv-snippet">{scriptSnippet(base, activeKey?.key ?? "lnkpk_…", days)}</pre>
              <div className="muted" style={{ margin: "12px 0 8px" }}>{t("2. Report a sign-up or a purchase from the page:")}</div>
              <pre className="token-example" dir="ltr">{`lnkby.track("signup", { customerId: "user-123" });
lnkby.track("purchase", { customerId: "user-123", amount: 4999, currency: "USD", invoiceId: "INV-1001" });`}</pre>
              <div className="muted" style={{ margin: "12px 0 8px" }}>
                {rich(t("Or, verified, from your backend with an {token} (amounts in cents; the invoice id makes a retry safe):"), { token: <Link to="/api-tokens">{t("API token")}</Link> })}
              </div>
              <pre className="token-example" dir="ltr" data-testid="conv-curl">{`curl -X POST ${base}/track/lead \\
  -H "Authorization: Bearer lnk_…" -H "Content-Type: application/json" \\
  -d '{"clickId": "<lnk_cid>", "customerId": "user-123", "eventName": "signup"}'

curl -X POST ${base}/track/sale \\
  -H "Authorization: Bearer lnk_…" -H "Content-Type: application/json" \\
  -d '{"customerId": "user-123", "amount": 4999, "currency": "USD", "invoiceId": "INV-1001"}'

curl -X POST ${base}/track/refund \\
  -H "Authorization: Bearer lnk_…" -H "Content-Type: application/json" \\
  -d '{"invoiceId": "INV-1001"}'`}</pre>
              <div className="muted" style={{ fontSize: 12.5, marginTop: 8 }}>
                {t("In the EU, the click id cookie and the customer id may need the visitor's consent: load the script after consent if your banner requires it.")}
              </div>
            </div>
          )}
        </>
      ) : null}
    </>
  );
}
