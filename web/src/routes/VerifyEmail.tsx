import { useEffect, useRef, useState } from "react";
import { useNavigate, useSearchParams, Link } from "react-router-dom";
import { api } from "../api/client";
import { session } from "../lib/session";
import { t } from "../lib/i18n";

// Opened from the verification email (/verify?token=…): verifies and logs the user in.
export default function VerifyEmail() {
  const [params] = useSearchParams();
  const navigate = useNavigate();
  const token = params.get("token") ?? "";
  const [state, setState] = useState<"working" | "ok" | "error">("working");
  const ran = useRef(false);

  useEffect(() => {
    if (ran.current) return; // guard StrictMode double-invoke (the token is single-use)
    ran.current = true;
    if (!token) { setState("error"); return; }
    api.verifyEmail(token)
      .then((r) => { session.signIn(r.accessToken, r.email); setState("ok"); setTimeout(() => navigate("/"), 900); })
      .catch(() => setState("error"));
  }, [token, navigate]);

  return (
    <div className="auth-wrap">
      <div className="card auth-card">
        <h1 style={{ marginTop: 0 }}>{t("Email verification")}</h1>
        {state === "working" && <p className="sub"><span className="spinner" /> {t("Verifying…")}</p>}
        {state === "ok" && <p className="sub">{t("Verified! Signing you in…")}</p>}
        {state === "error" && (
          <>
            <div className="err">{t("This verification link is invalid or has expired.")}</div>
            <Link className="btn btn-ghost" style={{ width: "100%", textAlign: "center" }} to="/login">{t("Back to sign in")}</Link>
          </>
        )}
      </div>
    </div>
  );
}
