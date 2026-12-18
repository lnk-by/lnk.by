import { useState, type FormEvent } from "react";
import { Link, useSearchParams } from "react-router-dom";
import { api } from "../api/client";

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
        <h1 style={{ marginTop: 0 }}>Reset password</h1>
        {sent ? (
          <p className="sub">If an account exists for <strong>{email}</strong>, we've sent a reset link. Check your inbox.</p>
        ) : (
          <>
            <p className="sub">Enter your email and we'll send a reset link.</p>
            <label htmlFor="email">Email</label>
            <input id="email" type="email" autoFocus value={email} onChange={(e) => setEmail(e.target.value)} placeholder="you@example.com" />
            <button className="btn btn-primary" style={{ width: "100%" }} disabled={busy}>
              {busy ? <span className="spinner" /> : "Send reset link"}
            </button>
          </>
        )}
        <div style={{ marginTop: 12, fontSize: 13, textAlign: "center" }}><Link to="/login">Back to sign in</Link></div>
      </form>
    </div>
  );
}
