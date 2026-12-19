import { useEffect, useRef, useState } from "react";
import { useLocation, useNavigate } from "react-router-dom";
import { api, BASE } from "../api/client";
import { session } from "../lib/session";
import { useSession } from "../lib/useSession";
import { t } from "../lib/i18n";

// The browser extension's sign-in. The extension opens /extension/connect#n=<one-time code> in a tab; here,
// signed in, we mint the extension's own token and put it in the page in an element tagged with that code.
// The extension reads it from this tab (it has permission for this site only) and closes the tab. The token
// never travels in a URL, and a page the extension didn't open has no code to match.
export default function ExtensionConnect() {
  const { isLoggedIn } = useSession();
  const { hash } = useLocation();
  const navigate = useNavigate();
  const nonce = new URLSearchParams(hash.slice(1)).get("n") ?? "";
  const [handoff, setHandoff] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const ran = useRef(false);

  useEffect(() => {
    if (!/^[A-Za-z0-9_-]{16,64}$/.test(nonce)) {
      setError(t("Open this page from the lnk.by extension (its Connect button)."));
      return;
    }
    if (!isLoggedIn) {
      navigate(`/login?next=${encodeURIComponent(`/extension/connect${hash}`)}`, { replace: true });
      return;
    }
    if (ran.current) return;
    ran.current = true;
    api
      .extensionToken()
      .then((r) =>
        setHandoff(
          JSON.stringify({
            token: r.accessToken,
            email: r.email,
            expiresAt: Date.now() + r.expiresIn * 1000,
            apiBase: new URL(BASE, window.location.origin).toString().replace(/\/$/, ""),
            appUrl: window.location.origin,
            orgId: session.orgId,
          }),
        ),
      )
      .catch((e) => setError(e instanceof Error ? e.message : t("Couldn't connect the extension.")));
  }, [nonce, isLoggedIn, hash, navigate]);

  return (
    <div className="auth-wrap">
      <div className="card auth-card">
        <h1 style={{ fontSize: 20, margin: "0 0 8px" }}>{t("Connect the browser extension")}</h1>
        {error ? (
          <div className="err">{error}</div>
        ) : handoff ? (
          <>
            <p className="sub">{t("Connected. The extension will close this tab; you can also close it yourself.")}</p>
            <script type="application/json" id="lnkby-extension-handoff" data-nonce={nonce} dangerouslySetInnerHTML={{ __html: handoff.replace(/</g, "\\u003c") }} />
          </>
        ) : (
          <p className="sub"><span className="spinner" /> {t("Connecting…")}</p>
        )}
      </div>
    </div>
  );
}
