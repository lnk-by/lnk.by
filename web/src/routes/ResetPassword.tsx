import { useEffect, useState, type FormEvent } from "react";
import { useNavigate, useSearchParams, Link } from "react-router-dom";
import { api, ApiError } from "../api/client";
import { getAuthConfig } from "../lib/config";

export default function ResetPassword() {
  const [params] = useSearchParams();
  const navigate = useNavigate();
  const token = params.get("token") ?? "";
  const [password, setPassword] = useState("");
  const [pwHint, setPwHint] = useState("At least 10 characters");
  const [busy, setBusy] = useState(false);

  useEffect(() => { getAuthConfig().then((c) => setPwHint(c.passwordHint)).catch(() => {}); }, []);
  const [error, setError] = useState<string | null>(token ? null : "This reset link is invalid.");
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
      setError(err instanceof ApiError ? err.message : "Could not reset the password.");
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="auth-wrap">
      <form className="card auth-card" onSubmit={submit}>
        <h1 style={{ marginTop: 0 }}>Choose a new password</h1>
        {error && <div className="err">{error}</div>}
        {done ? (
          <p className="sub">Password updated. Redirecting to sign in…</p>
        ) : (
          <>
            <label htmlFor="password">New password</label>
            <input id="password" type="password" autoFocus value={password} onChange={(e) => setPassword(e.target.value)} placeholder={pwHint} disabled={!token} />
            <button className="btn btn-primary" style={{ width: "100%" }} disabled={busy || !token}>
              {busy ? <span className="spinner" /> : "Update password"}
            </button>
          </>
        )}
        <div style={{ marginTop: 12, fontSize: 13, textAlign: "center" }}><Link to="/login">Back to sign in</Link></div>
      </form>
    </div>
  );
}
