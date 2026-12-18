import { useEffect, useState } from "react";
import { session } from "../lib/session";
import { t } from "../lib/i18n";

// Full-screen gate shown when the API reports this account is blocked/cancelled (a 403 whose error
// names an account status). The request wrapper emits an "account-blocked" event; we catch it here
// so a blocked user sees a clear message + the moderation reason instead of a broken app.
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
      <div className="card pad" style={{ maxWidth: 440, textAlign: "center" }}>
        <h2 style={{ marginTop: 0 }}>{closed ? t("Account closed") : t("Account blocked")}</h2>
        <p className="muted">{info.note || (closed ? t("This account is no longer active.") : t("This account has been blocked."))}</p>
        {!closed && <p className="muted" style={{ fontSize: 13 }}>{t("If you believe this is a mistake, please contact support.")}</p>}
        <button className="btn btn-ghost btn-sm" onClick={() => session.signOut()}>{t("Sign out")}</button>
      </div>
    </div>
  );
}
