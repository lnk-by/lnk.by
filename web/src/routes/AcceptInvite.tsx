import { useEffect, useState } from "react";
import { useNavigate, useParams } from "react-router-dom";
import { api } from "../api/client";
import { session } from "../lib/session";
import { useSession } from "../lib/useSession";
import type { InvitationDisplay } from "../api/types";

// Public accept page for an invitation link (/invite/:token). Describes the invite, then
// accepts it once signed in — routing through /login (with ?next) if the visitor isn't.
export default function AcceptInvite() {
  const { token } = useParams<{ token: string }>();
  const { isLoggedIn } = useSession();
  const navigate = useNavigate();

  const [info, setInfo] = useState<InvitationDisplay | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [accepting, setAccepting] = useState(false);

  useEffect(() => {
    let alive = true;
    (async () => {
      if (!token) return;
      try {
        const d = await api.describeInvitation(token);
        if (alive) setInfo(d);
      } catch (e) {
        if (alive) setError(e instanceof Error ? e.message : "This invitation link is not valid.");
      } finally {
        if (alive) setLoading(false);
      }
    })();
    return () => {
      alive = false;
    };
  }, [token]);

  async function accept() {
    if (!token) return;
    if (!isLoggedIn) {
      const q = new URLSearchParams({ next: `/invite/${token}`, email: info?.email ?? "" });
      navigate(`/login?${q.toString()}`);
      return;
    }
    setAccepting(true);
    setError(null);
    try {
      const res = await api.acceptInvitation(token);
      session.setActiveOrg(res.organizationId);
      navigate("/");
    } catch (e) {
      setError(e instanceof Error ? e.message : "Couldn't accept the invitation.");
    } finally {
      setAccepting(false);
    }
  }

  return (
    <div className="auth-wrap">
      <div className="card auth-card">
        <span className="brand" style={{ fontSize: 20 }}>
          lnk<span className="dot">.</span>by
        </span>

        {loading ? (
          <div className="empty" style={{ marginTop: 18 }}><span className="spinner" /> Loading invitation…</div>
        ) : error && !info ? (
          <>
            <h1 style={{ marginTop: 14 }}>Invitation</h1>
            <div className="err" style={{ marginTop: 10 }}>{error}</div>
            <button className="btn btn-ghost" style={{ width: "100%", marginTop: 8 }} onClick={() => navigate("/")}>Go to lnk.by</button>
          </>
        ) : info ? (
          <>
            <h1 style={{ marginTop: 14 }}>You're invited</h1>
            <p className="sub">
              Join <strong>{info.organizationName}</strong> as <strong>{info.role}</strong>
              {info.email ? <> (invited as {info.email})</> : null}.
            </p>

            {error && <div className="err">{error}</div>}

            {info.expired ? (
              <div className="err">This invitation has expired — ask an admin to send a new one.</div>
            ) : (
              <button className="btn btn-primary" style={{ width: "100%", marginTop: 8 }} disabled={accepting} onClick={() => void accept()}>
                {accepting ? <span className="spinner" /> : isLoggedIn ? "Accept invitation" : "Sign in to accept"}
              </button>
            )}
            {!isLoggedIn && !info.expired && (
              <p className="muted" style={{ fontSize: 12.5, marginTop: 14, textAlign: "center" }}>
                Sign in with <strong>{info.email}</strong> to accept.
              </p>
            )}
          </>
        ) : null}
      </div>
    </div>
  );
}
