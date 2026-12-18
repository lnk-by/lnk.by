import { useEffect, useRef } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { session } from "../lib/session";
import { t } from "../lib/i18n";

// Landing spot for the OAuth flow: the backend redirects here with a freshly-minted session token
// (?token=…&next=…). We store it and bounce to `next`. The email is read from the token for display.
export default function AuthCallback() {
  const [params] = useSearchParams();
  const navigate = useNavigate();
  const ran = useRef(false);

  useEffect(() => {
    if (ran.current) return;
    ran.current = true;
    const token = params.get("token");
    const next = params.get("next") || "/";
    if (!token) { navigate("/login?authError=failed", { replace: true }); return; }
    session.signIn(token, emailFromToken(token));
    navigate(next.startsWith("/") ? next : "/", { replace: true });
  }, [params, navigate]);

  return (
    <div className="auth-wrap">
      <div className="card auth-card"><p className="sub"><span className="spinner" /> {t("Signing you in…")}</p></div>
    </div>
  );
}

// Best-effort email from a JWT payload (display only — never trusted for auth).
function emailFromToken(token: string): string {
  try {
    return JSON.parse(atob(token.split(".")[1])).email ?? "";
  } catch {
    return "";
  }
}
