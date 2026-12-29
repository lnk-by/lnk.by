import { useEffect, useState, type FormEvent } from "react";
import { api } from "../api/client";
import type { Request } from "../api/types";
import { session } from "../lib/session";
import { fmtRelative, t } from "../lib/i18n";
import { MAX_TEXT, statusLabel } from "../lib/requests";

// Full-screen gate shown when the API reports this account is blocked/cancelled (a 403 whose error
// names an account status). The request wrapper emits an "account-blocked" event; we catch it here
// so a blocked user sees a clear message + the moderation reason instead of a broken app. A blocked
// (not closed) account can appeal from here: a blocked_appeal request (docs/REQUESTS.md), the one thing
// the API still lets it do.
export function BlockedOverlay() {
  const [info, setInfo] = useState<{ message: string; note: string } | null>(null);
  useEffect(() => {
    const handler = (e: Event) => setInfo((e as CustomEvent).detail);
    window.addEventListener("account-blocked", handler);
    return () => window.removeEventListener("account-blocked", handler);
  }, []);
  if (!info) return null;
  const closed = info.message.includes("cancelled") || info.message.includes("deleted");
  return (
    <div style={{ position: "fixed", inset: 0, zIndex: 9999, background: "rgba(15,17,22,0.8)", display: "flex", alignItems: "center", justifyContent: "center", padding: 20 }}>
      <div className="card pad" style={{ maxWidth: 480, textAlign: "center" }}>
        <h2 style={{ marginTop: 0 }}>{closed ? t("Account closed") : t("Account blocked")}</h2>
        <p className="muted">{info.note || (closed ? t("This account is no longer active.") : t("This account has been blocked."))}</p>
        {!closed && <AccountAppeal />}
        <button className="btn btn-ghost btn-sm" onClick={() => session.signOut()}>{t("Sign out")}</button>
      </div>
    </div>
  );
}

/** The blocked account's appeal: its latest one (status, the last answer), or a form to file one. */
function AccountAppeal() {
  const [appeal, setAppeal] = useState<Request | null | undefined>(undefined);
  const [last, setLast] = useState<string>("");
  const [text, setText] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const load = () =>
    api.requests({ box: "mine", type: "blocked_appeal", limit: 20 }).then(
      async (p) => {
        const a = p.requests.find((r) => r.payload.kind === "account") ?? null;
        setAppeal(a);
        if (a) {
          const th = await api.request(a.id).catch(() => null);
          const answer = th?.thread.filter((c) => c.authorRole !== "requester").pop();
          setLast(answer?.body ?? "");
        }
      },
      () => setAppeal(null),
    );
  useEffect(() => {
    void load();
  }, []);

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (!text.trim() || text.length > MAX_TEXT) return;
    setBusy(true);
    setError(null);
    try {
      await api.createRequest("blocked_appeal", { kind: "account", explanation: text.trim() }, { noOrg: true });
      setText("");
      await load();
    } catch (err) {
      setError(err instanceof Error ? err.message : t("Couldn't send the appeal."));
    } finally {
      setBusy(false);
    }
  }

  if (appeal === undefined) return null;
  if (appeal && appeal.status === "pending") {
    return (
      <p className="muted" style={{ fontSize: 13 }}>
        {t("Your appeal was sent {when} and waits for a decision.", { when: fmtRelative(appeal.createdAt) })}
        {last && <><br />{t("Latest answer: {text}", { text: last })}</>}
      </p>
    );
  }
  return (
    <form onSubmit={submit} style={{ textAlign: "start", margin: "12px 0" }}>
      {appeal && (
        <p className="muted" style={{ fontSize: 13 }}>
          {t("Your last appeal: {status}.", { status: statusLabel(appeal.status) })} {last}
        </p>
      )}
      <label className="muted" style={{ fontSize: 13 }} htmlFor="appeal-text">{t("If you believe this is a mistake, tell us why and we'll review it:")}</label>
      <textarea id="appeal-text" className="fld-input" rows={3} value={text} onChange={(e) => setText(e.target.value)} maxLength={MAX_TEXT} />
      {error && <div className="err">{error}</div>}
      <div style={{ marginTop: 8 }}>
        <button className="btn btn-primary btn-sm" type="submit" disabled={busy || !text.trim()}>{t("Appeal")}</button>
      </div>
    </form>
  );
}
