import { useEffect, useState } from "react";
import { useNavigate, useParams } from "react-router-dom";
import { api } from "../api/client";
import { useSession } from "../lib/useSession";
import { t } from "../lib/i18n";
import { rich } from "../lib/rich";

// Public accept page for a superadmin invitation (/superadmin-invite/:token). The invitee signs
// in (or signs up) with the invited email, then accepts to be elevated to platform superadmin.
export default function SuperadminAccept() {
  const { token } = useParams<{ token: string }>();
  const { isLoggedIn } = useSession();
  const navigate = useNavigate();

  const [info, setInfo] = useState<{ email: string; expired: boolean } | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [accepting, setAccepting] = useState(false);

  useEffect(() => {
    let alive = true;
    (async () => {
      if (!token) return;
      try {
        const d = await api.describeSuperadminInvite(token);
        if (alive) setInfo(d);
      } catch (e) {
        if (alive) setError(e instanceof Error ? e.message : t("This invitation link is not valid."));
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
      const q = new URLSearchParams({ next: `/superadmin-invite/${token}`, email: info?.email ?? "" });
      navigate(`/login?${q.toString()}`);
      return;
    }
    setAccepting(true);
    setError(null);
    try {
      await api.acceptSuperadminInvite(token);
      navigate("/admin/settings");
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Couldn't accept the invitation."));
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
          <div className="empty" style={{ marginTop: 18 }}><span className="spinner" /> {t("Loading invitation…")}</div>
        ) : error && !info ? (
          <>
            <h1 style={{ marginTop: 14 }}>{t("Admin invitation")}</h1>
            <div className="err" style={{ marginTop: 10 }}>{error}</div>
            <button className="btn btn-ghost" style={{ width: "100%", marginTop: 8 }} onClick={() => navigate("/")}>{t("Go to {site}", { site: "lnk.by" })}</button>
          </>
        ) : info ? (
          <>
            <h1 style={{ marginTop: 14 }}>{t("Admin invitation")}</h1>
            <p className="sub">
              {rich(t("You've been invited to become a platform {administrator}."), { administrator: <strong>{t("administrator")}</strong> })}
              {info.email ? <> {rich(t("Invited as {email}."), { email: <span dir="ltr">{info.email}</span> })}</> : null}
            </p>

            {error && <div className="err">{error}</div>}

            {info.expired ? (
              <div className="err">{t("This invitation has expired — ask an admin to send a new one.")}</div>
            ) : (
              <button className="btn btn-primary" style={{ width: "100%", marginTop: 8 }} disabled={accepting} onClick={() => void accept()}>
                {accepting ? <span className="spinner" /> : isLoggedIn ? t("Accept & become admin") : t("Sign in to accept")}
              </button>
            )}
            {!isLoggedIn && !info.expired && (
              <p className="muted" style={{ fontSize: 12.5, marginTop: 14, textAlign: "center" }}>
                {rich(t("Sign in with {email} to accept."), { email: <strong dir="ltr">{info.email}</strong> })}
              </p>
            )}
          </>
        ) : null}
      </div>
    </div>
  );
}

