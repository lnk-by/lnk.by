import { useState, type FormEvent } from "react";
import { Link, useSearchParams } from "react-router-dom";
import { api } from "../api/client";
import { t } from "../lib/i18n";
import { rich } from "../lib/rich";

export default function ForgotPassword() {
  const [params] = useSearchParams();
  const [email, setEmail] = useState(params.get("email") ?? "");
  const [busy, setBusy] = useState(false);
  const [sent, setSent] = useState(false);

  async function submit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    await api.requestReset(email.trim()).catch(() => {});
    setBusy(false);
    setSent(true); // always, to avoid revealing whether the email exists
  }

  return (
    <div className="auth-wrap">
      <form className="card auth-card" onSubmit={submit}>
        <h1 style={{ marginTop: 0 }}>{t("Reset password")}</h1>
        {sent ? (
          <p className="sub">{rich(t("If an account exists for {email}, we've sent a reset link. Check your inbox."), { email: <strong dir="ltr">{email}</strong> })}</p>
        ) : (
          <>
            <p className="sub">{t("Enter your email and we'll send a reset link.")}</p>
            <label htmlFor="email">{t("Email")}</label>
            <input id="email" type="email" dir="ltr" autoFocus value={email} onChange={(e) => setEmail(e.target.value)} placeholder="you@example.com" />
            <button className="btn btn-primary" style={{ width: "100%" }} disabled={busy}>
              {busy ? <span className="spinner" /> : t("Send reset link")}
            </button>
          </>
        )}
        <div style={{ marginTop: 12, fontSize: 13, textAlign: "center" }}><Link to="/login">{t("Back to sign in")}</Link></div>
      </form>
    </div>
  );
}

