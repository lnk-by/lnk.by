import { useEffect, useState, type FormEvent } from "react";
import { useNavigate, useSearchParams, Link } from "react-router-dom";
import { api, ApiError } from "../api/client";
import { getAuthConfig, passwordHint } from "../lib/config";
import { t } from "../lib/i18n";

export default function ResetPassword() {
  const [params] = useSearchParams();
  const navigate = useNavigate();
  const token = params.get("token") ?? "";
  const [password, setPassword] = useState("");
  const [pwPolicy, setPwPolicy] = useState({ passwordMinLength: 10, passwordRequireMixed: true });
  const [busy, setBusy] = useState(false);

  useEffect(() => { getAuthConfig().then((c) => setPwPolicy(c)).catch(() => {}); }, []);
  const [error, setError] = useState<string | null>(token ? null : t("This reset link is invalid."));
  const [done, setDone] = useState(false);

  async function submit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError(null);
    try {
      await api.resetPassword(token, password);
      setDone(true);
      setTimeout(() => navigate("/login"), 1200);
    } catch (err) {
      setError(err instanceof ApiError ? err.message : t("Could not reset the password."));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="auth-wrap">
      <form className="card auth-card" onSubmit={submit}>
        <h1 style={{ marginTop: 0 }}>{t("Choose a new password")}</h1>
        {error && <div className="err">{error}</div>}
        {done ? (
          <p className="sub">{t("Password updated. Redirecting to sign in…")}</p>
        ) : (
          <>
            <label htmlFor="password">{t("New password")}</label>
            <input id="password" type="password" autoFocus value={password} onChange={(e) => setPassword(e.target.value)} placeholder={passwordHint(pwPolicy)} disabled={!token} />
            <button className="btn btn-primary" style={{ width: "100%" }} disabled={busy || !token}>
              {busy ? <span className="spinner" /> : t("Update password")}
            </button>
          </>
        )}
        <div style={{ marginTop: 12, fontSize: 13, textAlign: "center" }}><Link to="/login">{t("Back to sign in")}</Link></div>
      </form>
    </div>
  );
}
