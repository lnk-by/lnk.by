import { useEffect, useState, type FormEvent } from "react";
import { useNavigate, useSearchParams, Link } from "react-router-dom";
import { api, ApiError } from "../api/client";
import { session } from "../lib/session";
import { getAuthConfig } from "../lib/config";
import { SocialButtons } from "../components/SocialButtons";

const OAUTH_ERRORS: Record<string, string> = {
  denied: "Sign-in was cancelled.",
  link_required: "That email already has an account. Sign in with your password, then link the provider in Settings.",
  state: "The sign-in link expired. Please try again.",
};

// Sign-in. In AUTH_MODE=local it's email+password with social buttons and signup/reset links; in dev
// mode it stays the password-less email form.
export default function Login() {
  const [params] = useSearchParams();
  const navigate = useNavigate();
  const next = params.get("next") || "/";
  const [mode, setMode] = useState("");
  const [providers, setProviders] = useState<string[]>([]);
  const [email, setEmail] = useState(params.get("email") ?? "");
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const authErr = params.get("authError");
  const [error, setError] = useState<string | null>(authErr ? OAUTH_ERRORS[authErr] ?? "Sign-in failed." : null);
  const [needVerify, setNeedVerify] = useState(false);
  const [resent, setResent] = useState(false);

  useEffect(() => {
    getAuthConfig().then((c) => { setMode(c.authMode); setProviders(c.oauthProviders); }).catch(() => {});
  }, []);

  const isLocal = mode === "local";

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (!email.trim()) return;
    setBusy(true);
    setError(null);
    setNeedVerify(false);
    try {
      if (isLocal) {
        const r = await api.login(email.trim(), password);
        session.signIn(r.accessToken, r.email);
      } else {
        const r = await api.devLogin(email.trim());
        session.signIn(r.accessToken, email.trim());
      }
      navigate(next);
    } catch (err) {
      if (err instanceof ApiError && err.status === 403 && /not verified/i.test(err.message)) {
        setNeedVerify(true);
        setError("Please verify your email before signing in.");
      } else if (err instanceof ApiError && err.status === 404) {
        setError("Dev login is not enabled on the server (set AUTH_MODE=dev).");
      } else {
        setError(err instanceof Error ? err.message : "Sign-in failed.");
      }
    } finally {
      setBusy(false);
    }
  }

  async function resend() {
    await api.resendVerification(email.trim()).catch(() => {});
    setResent(true);
  }

  return (
    <div className="auth-wrap">
      <form className="card auth-card" onSubmit={submit}>
        <span className="brand" style={{ fontSize: 20 }}>lnk<span className="dot">.</span>by</span>
        <h1 style={{ marginTop: 14 }}>Sign in</h1>
        <p className="sub">{isLocal ? "Welcome back." : "Enter your email to continue. No password in dev mode."}</p>

        {error && <div className="err">{error}</div>}
        {needVerify && (
          <div className="muted" style={{ fontSize: 12.5, marginBottom: 8 }}>
            {resent ? "Verification email sent." : <button type="button" className="btn btn-ghost btn-sm" onClick={() => void resend()}>Resend verification email</button>}
          </div>
        )}

        <label htmlFor="email">Email</label>
        <input id="email" type="email" autoFocus value={email} onChange={(e) => setEmail(e.target.value)} placeholder="you@example.com" />

        {isLocal && (
          <>
            <label htmlFor="password">Password</label>
            <input id="password" type="password" value={password} onChange={(e) => setPassword(e.target.value)} />
          </>
        )}

        <button className="btn btn-primary" style={{ width: "100%" }} disabled={busy}>
          {busy ? <span className="spinner" /> : isLocal ? "Sign in" : "Continue"}
        </button>

        {isLocal && (
          <>
            <div style={{ textAlign: "right", marginTop: 8, fontSize: 13 }}>
              <Link to={`/forgot${email.trim() ? `?email=${encodeURIComponent(email.trim())}` : ""}`}>Forgot password?</Link>
            </div>
            <div style={{ display: "flex", alignItems: "center", gap: 8, margin: "14px 0 10px", color: "var(--muted)", fontSize: 12.5 }}>
              <span style={{ flex: 1, height: 1, background: "var(--line)" }} /> new here? <span style={{ flex: 1, height: 1, background: "var(--line)" }} />
            </div>
            <Link className="btn btn-ghost" style={{ width: "100%", textAlign: "center" }} to={`/signup?${new URLSearchParams({ ...(email.trim() && { email: email.trim() }), ...(next !== "/" && { next }) }).toString()}`}>
              Create an account
            </Link>
            <SocialButtons providers={providers} next={next} />
          </>
        )}

        <p className="muted" style={{ fontSize: 12.5, marginTop: 16, textAlign: "center" }}>
          <a href="/" style={{ color: "var(--primary)", fontWeight: 600 }}>← Keep shortening as a guest</a>
        </p>
      </form>
    </div>
  );
}
