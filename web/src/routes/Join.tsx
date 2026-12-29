// Public landing for a Referral bonus invitation (/join?invite=TOKEN) or referral link (/join?ref=CODE).
// It remembers where the visitor came from (lib/referral.ts); the app shell claims it once the visitor
// has an account and is signed in.
import { useEffect, useState } from "react";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { api } from "../api/client";
import { useSession } from "../lib/useSession";
import { rememberReferral } from "../lib/referral";
import { t } from "../lib/i18n";
import { rich } from "../lib/rich";

export default function Join() {
  const [params] = useSearchParams();
  const navigate = useNavigate();
  const { isLoggedIn } = useSession();
  const invite = params.get("invite")?.trim() || "";
  const ref = params.get("ref")?.trim() || "";
  const [info, setInfo] = useState<{ referrer: string; email: string; expired: boolean } | null>(null);
  const [loading, setLoading] = useState(Boolean(invite));
  const [invalid, setInvalid] = useState(false);

  useEffect(() => {
    rememberReferral({ invite, ref });
  }, [invite, ref]);

  useEffect(() => {
    if (!invite) return;
    let alive = true;
    api.describeReferralInvite(invite).then(
      (d) => alive && setInfo(d),
      () => alive && setInvalid(true),
    ).finally(() => alive && setLoading(false));
    return () => {
      alive = false;
    };
  }, [invite]);

  const email = info?.email ?? "";
  const signupTo = `/signup?${new URLSearchParams({ ...(email && { email }) }).toString()}`;
  const loginTo = `/login?${new URLSearchParams({ ...(email && { email }) }).toString()}`;

  return (
    <div className="auth-wrap">
      <div className="card auth-card">
        <span className="brand" style={{ fontSize: 20 }}>
          lnk<span className="dot">.</span>by
        </span>
        {loading ? (
          <div className="empty" style={{ marginTop: 18 }}><span className="spinner" /> {t("Loading invitation…")}</div>
        ) : (
          <>
            <h1 style={{ marginTop: 14 }}>
              {info ? rich(t("{referrer} invites you to lnk.by"), { referrer: <strong>{info.referrer}</strong> }) : t("You're invited to lnk.by")}
            </h1>
            <p className="sub">{t("Short links, QR codes, landing pages and analytics.")}</p>
            {info?.expired && <div className="err">{t("This invitation has expired. You can still sign up.")}</div>}
            {invalid && <div className="err">{t("This invitation link is not valid. You can still sign up.")}</div>}
            {!invite && !ref && <div className="muted" style={{ marginBottom: 10 }}>{t("This link carries no invitation.")}</div>}

            {isLoggedIn ? (
              <button className="btn btn-primary" style={{ width: "100%", marginTop: 8 }} onClick={() => navigate("/")}>
                {t("Go to {site}", { site: "lnk.by" })}
              </button>
            ) : (
              <>
                <button className="btn btn-primary" style={{ width: "100%", marginTop: 8 }} onClick={() => navigate(signupTo)}>
                  {t("Create an account")}
                </button>
                <p className="muted" style={{ fontSize: 13, marginTop: 14, textAlign: "center" }}>
                  {t("Already have an account?")} <Link to={loginTo} style={{ fontWeight: 600 }}>{t("Sign in")}</Link>
                </p>
              </>
            )}
          </>
        )}
      </div>
    </div>
  );
}
