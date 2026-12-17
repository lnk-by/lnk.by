import { useEffect, useState, type FormEvent } from "react";
import { useNavigate, useSearchParams, Link } from "react-router-dom";
import { api, ApiError } from "../api/client";
import { session } from "../lib/session";
import { getAuthConfig } from "../lib/config";
import { SocialButtons } from "../components/SocialButtons";

export default function Signup() {
  const [params] = useSearchParams();
  const navigate = useNavigate();
  const next = params.get("next") || "/";
  const [providers, setProviders] = useState<string[]>([]);
  const [email, setEmail] = useState(params.get("email") ?? "");
  const [name, setName] = useState("");
  const [password, setPassword] = useState("");
  const [confirm, setConfirm] = useState("");
  const [minLen, setMinLen] = useState(10);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [sent, setSent] = useState(false);

  useEffect(() => { getAuthConfig().then((c) => { setProviders(c.oauthProviders); setMinLen(c.passwordMinLength); }).catch(() => {}); }, []);

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (password !== confirm) {
      setError("The passwords don't match.");
      return;
    }
    setBusy(true);
    setError(null);
    try {
      const r = await api.signup(email.trim(), name.trim(), password);
      if (r.accessToken) {
        session.signIn(r.accessToken, r.email ?? email.trim());
        navigate(next);
      } else {
        setSent(true); // verification required
      }
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Could not create the account.");
    } finally {
      setBusy(false);
    }
  }

  if (sent) {
    return (
      <div className="auth-wrap">
        <div className="card auth-card">
          <h1 style={{ marginTop: 0 }}>Check your email</h1>
          <p className="sub">We sent a verification link to <strong>{email}</strong>. Open it to finish signing up.</p>
          <Link className="btn btn-ghost" style={{ width: "100%", textAlign: "center" }} to="/login">Back to sign in</Link>
        </div>
      </div>
    );
  }

  return (
    <div className="auth-wrap">
      <form className="card auth-card" onSubmit={submit}>
        <span className="brand" style={{ fontSize: 20 }}>lnk<span className="dot">.</span>by</span>
        <h1 style={{ marginTop: 14 }}>Create account</h1>
        {error && <div className="err">{error}</div>}
        <label htmlFor="name">Name</label>
        <input id="name" value={name} onChange={(e) => setName(e.target.value)} placeholder="Your name" />
        <label htmlFor="email">Email</label>
        <input id="email" type="email" value={email} onChange={(e) => setEmail(e.target.value)} placeholder="you@example.com" />
        <label htmlFor="password">Password</label>
        <input id="password" type="password" value={password} onChange={(e) => setPassword(e.target.value)} placeholder={`At least ${minLen} characters, with a digit or symbol`} />
        <label htmlFor="confirm">Confirm password</label>
        <input id="confirm" type="password" value={confirm} onChange={(e) => setConfirm(e.target.value)} placeholder="Re-enter your password" />
        <button className="btn btn-primary" style={{ width: "100%", marginTop: 4 }} disabled={busy}>
          {busy ? <span className="spinner" /> : "Create account"}
        </button>
        <div style={{ marginTop: 12, fontSize: 13, textAlign: "center" }}>
          Already have an account? <Link to={`/login${email.trim() ? `?email=${encodeURIComponent(email.trim())}` : ""}`}>Sign in</Link>
        </div>
        <SocialButtons providers={providers} next={next} />
      </form>
    </div>
  );
}
