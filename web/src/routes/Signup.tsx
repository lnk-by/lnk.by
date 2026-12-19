import { useEffect, useState, type FormEvent } from "react";
import { useNavigate, useSearchParams, Link } from "react-router-dom";
import { api, ApiError } from "../api/client";
import { session } from "../lib/session";
import { getAuthConfig, passwordHint } from "../lib/config";
import { t } from "../lib/i18n";
import { SocialButtons } from "../components/SocialButtons";
import { rich } from "../lib/rich";

export default function Signup() {
  const [params] = useSearchParams();
  const navigate = useNavigate();
  const next = params.get("next") || "/";
  const [providers, setProviders] = useState<string[]>([]);
  const [email, setEmail] = useState(params.get("email") ?? "");
  const [name, setName] = useState("");
  const [password, setPassword] = useState("");
  const [confirm, setConfirm] = useState("");
  const [pwPolicy, setPwPolicy] = useState({ passwordMinLength: 10, passwordRequireMixed: true });
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [sent, setSent] = useState(false);

  useEffect(() => { getAuthConfig().then((c) => { setProviders(c.oauthProviders); setPwPolicy(c); }).catch(() => {}); }, []);

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (password !== confirm) {
      setError(t("The passwords don't match."));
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
      setError(err instanceof ApiError ? err.message : t("Could not create the account."));
    } finally {
      setBusy(false);
    }
  }

  if (sent) {
    return (
      <div className="auth-wrap">
        <div className="card auth-card">
          <h1 style={{ marginTop: 0 }}>{t("Check your email")}</h1>
          <p className="sub">{rich(t("We sent a verification link to {email}. Open it to finish signing up."), { email: <strong dir="ltr">{email}</strong> })}</p>
          <Link className="btn btn-ghost" style={{ width: "100%", textAlign: "center" }} to="/login">{t("Back to sign in")}</Link>
        </div>
      </div>
    );
  }

  return (
    <div className="auth-wrap">
      <form className="card auth-card" onSubmit={submit}>
        <span className="brand" style={{ fontSize: 20 }}>lnk<span className="dot">.</span>by</span>
        <h1 style={{ marginTop: 14 }}>{t("Create account")}</h1>
        {error && <div className="err">{error}</div>}
        <label htmlFor="name">{t("Name")}</label>
        <input id="name" value={name} onChange={(e) => setName(e.target.value)} placeholder={t("Your name")} />
        <label htmlFor="email">{t("Email")}</label>
        <input id="email" type="email" dir="ltr" value={email} onChange={(e) => setEmail(e.target.value)} placeholder="you@example.com" />
        <label htmlFor="password">{t("Password")}</label>
        <input id="password" type="password" value={password} onChange={(e) => setPassword(e.target.value)} placeholder={passwordHint(pwPolicy)} />
        <label htmlFor="confirm">{t("Confirm password")}</label>
        <input id="confirm" type="password" value={confirm} onChange={(e) => setConfirm(e.target.value)} placeholder={t("Re-enter your password")} />
        <button className="btn btn-primary" style={{ width: "100%", marginTop: 4 }} disabled={busy}>
          {busy ? <span className="spinner" /> : t("Create account")}
        </button>
        <div style={{ marginTop: 12, fontSize: 13, textAlign: "center" }}>
          {t("Already have an account?")} <Link to={`/login${email.trim() ? `?email=${encodeURIComponent(email.trim())}` : ""}`}>{t("Sign in")}</Link>
        </div>
        <SocialButtons providers={providers} next={next} />
      </form>
    </div>
  );
}

