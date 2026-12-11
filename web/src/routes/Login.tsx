import { useState, type FormEvent } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { api, ApiError } from "../api/client";
import { session } from "../lib/session";

// Dev login (AUTH_MODE=dev on the server): enter an email, get a token. Cognito / OIDC
// sign-in comes later; this is the local-development and demo path.
export default function Login() {
  const [params] = useSearchParams();
  const [email, setEmail] = useState(params.get("email") ?? "");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const navigate = useNavigate();

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (!email.trim()) return;
    setBusy(true);
    setError(null);
    try {
      const result = await api.devLogin(email.trim());
      session.signIn(result.accessToken, email.trim());
      navigate(params.get("next") || "/"); // return to an invite accept page, etc.
    } catch (err) {
      const msg =
        err instanceof ApiError && err.status === 404
          ? "Dev login is not enabled on the server (set AUTH_MODE=dev)."
          : err instanceof Error
            ? err.message
            : "Sign-in failed.";
      setError(msg);
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="auth-wrap">
      <form className="card auth-card" onSubmit={submit}>
        <span className="brand" style={{ fontSize: 20 }}>
          lnk<span className="dot">.</span>by
        </span>
        <h1 style={{ marginTop: 14 }}>Sign in</h1>
        <p className="sub">Enter your email to continue. No password in dev mode.</p>

        {error && <div className="err">{error}</div>}

        <label htmlFor="email">Email</label>
        <input
          id="email"
          type="email"
          autoFocus
          value={email}
          onChange={(e) => setEmail(e.target.value)}
          placeholder="you@example.com"
        />

        <button className="btn btn-primary" style={{ width: "100%" }} disabled={busy}>
          {busy ? <span className="spinner" /> : "Continue"}
        </button>

        <p className="muted" style={{ fontSize: 12.5, marginTop: 16, textAlign: "center" }}>
          <a href="/" style={{ color: "var(--primary)", fontWeight: 600 }}>
            ← Keep shortening as a guest
          </a>
        </p>
      </form>
    </div>
  );
}
