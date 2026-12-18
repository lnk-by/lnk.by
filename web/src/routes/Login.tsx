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
  const [mailEnabled, setMailEnabled] = useState(false);
  const [email, setEmail] = useState(params.get("email") ?? "");
  const [password, setPassword] = useState("");
  const [code, setCode] = useState("");
  const [codeStep, setCodeStep] = useState(false); // true once a sign-in code has been emailed
  const [busy, setBusy] = useState(false);
  const authErr = params.get("authError");
  const [error, setError] = useState<string | null>(authErr ? OAUTH_ERRORS[authErr] ?? "Sign-in failed." : null);
  const [needVerify, setNeedVerify] = useState(false);
  const [resent, setResent] = useState(false);

  useEffect(() => {
    getAuthConfig().then((c) => { setMode(c.authMode); setProviders(c.oauthProviders); setMailEnabled(c.mailEnabled); }).catch(() => {});
  }, []);

  const isLocal = mode === "local";

  // Switch to passwordless: email a one-time code, then show the code field.
  async function emailCode() {
    if (!email.trim()) { setError("Enter your email first."); return; }
    setBusy(true);
    setError(null);
    try {
      await api.requestCode(email.trim());
      setCodeStep(true);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Couldn't send a code.");
    } finally {
      setBusy(false);
    }
  }

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (!email.trim()) return;
    setBusy(true);
    setError(null);
    setNeedVerify(false);
    try {
      if (codeStep) {
        const r = await api.verifyCode(email.trim(), code.trim());
        session.signIn(r.accessToken, r.email);
      } else if (isLocal) {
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
        <input id="email" type="email" autoFocus={!codeStep} value={email} disabled={codeStep} onChange={(e) => setEmail(e.target.value)} placeholder="you@example.com" />

        {codeStep ? (
          <>
            <div className="muted" style={{ fontSize: 12.5, margin: "4px 0 2px" }}>We emailed a 6-digit code to <strong>{email}</strong>.</div>
            <label htmlFor="code">Sign-in code</label>
            <input id="code" inputMode="numeric" autoComplete="one-time-code" autoFocus maxLength={6} value={code} onChange={(e) => setCode(e.target.value.replace(/\D/g, ""))} placeholder="123456" style={{ letterSpacing: 4, fontSize: 18, textAlign: "center" }} />
          </>
        ) : isLocal ? (
          <>
            <label htmlFor="password">Password</label>
            <input id="password" type="password" value={password} onChange={(e) => setPassword(e.target.value)} />
          </>
        ) : null}

        <button className="btn btn-primary" style={{ width: "100%" }} disabled={busy}>
          {busy ? <span className="spinner" /> : codeStep || isLocal ? "Sign in" : "Continue"}
        </button>

        {codeStep && (
          <div style={{ display: "flex", justifyContent: "space-between", marginTop: 10, fontSize: 13 }}>
            <button type="button" className="linklike" onClick={() => void emailCode()}>Resend code</button>
            <button type="button" className="linklike" onClick={() => { setCodeStep(false); setCode(""); setError(null); }}>Use password instead</button>
          </div>
        )}

        {!codeStep && isLocal && (
          <>
            <div style={{ display: "flex", justifyContent: "space-between", marginTop: 8, fontSize: 13 }}>
              {mailEnabled ? <button type="button" className="linklike" onClick={() => void emailCode()}>Email me a sign-in code</button> : <span />}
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
