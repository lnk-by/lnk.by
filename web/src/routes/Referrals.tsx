// The user's "Referral bonus" page (docs/REFERRALS.md, "UI"): the terms, the bonus organization's standing,
// the personal referral link, invitations by email and the list of referrals.
import { useCallback, useEffect, useState, type FormEvent } from "react";
import { Link } from "react-router-dom";
import { api, ApiError } from "../api/client";
import { SignInPrompt } from "../components/SignInPrompt";
import { useConfirm } from "../components/Confirm";
import { session } from "../lib/session";
import { useSession } from "../lib/useSession";
import { fmtDate, t } from "../lib/i18n";
import { rich } from "../lib/rich";
import { referralStatusPill, referralStatusText, standingText, termsSentences } from "../lib/referralText";
import { nextStepText } from "../lib/usage";
import type { Entitlements, Referral, ReferralLink, ReferralTerms } from "../api/types";
import { BonusIcon } from "../components/BonusIcon";
import ContestCard from "../components/ContestCard";
import { QRPanel } from "../components/QRPanel";

interface OrgOption {
  id: string;
  name: string;
}

const errText = (e: unknown) => (e instanceof Error ? e.message : String(e));

export default function Referrals() {
  const { isLoggedIn } = useSession();
  const confirm = useConfirm();
  const [enabled, setEnabled] = useState<boolean | null>(null);
  const [terms, setTerms] = useState<ReferralTerms | null>(null);
  const [link, setLink] = useState<ReferralLink | null>(null);
  const [orgs, setOrgs] = useState<OrgOption[] | null>(null); // organizations the caller admins
  const [orgId, setOrgId] = useState<string>("");
  const [list, setList] = useState<Referral[] | null>(null);
  const [email, setEmail] = useState("");
  const [busy, setBusy] = useState(false);
  const [copied, setCopied] = useState(false);
  // the referral link's QR code: the link lives in the bonus organization, so its plan decides branding
  const [qr, setQr] = useState<Entitlements | "plain" | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);

  // the program's switch, then the link and the organizations the caller may pick
  useEffect(() => {
    if (!isLoggedIn) return;
    let alive = true;
    (async () => {
      try {
        const tm = await api.referralTerms();
        if (!alive) return;
        setEnabled(tm.enabled);
        setTerms(tm);
        if (!tm.enabled) return;
        const [me, all, l] = await Promise.all([api.me(), api.listOrganizations(), api.referralLink()]);
        if (!alive) return;
        setLink(l);
        const mine = me.superadmin
          ? all
          : (
              await Promise.all(
                all.map((o) =>
                  api.listMembers(o.id).then(
                    (ms) => (ms.find((m) => m.customerId === me.userId)?.role === "admin" ? o : null),
                    () => null,
                  ),
                ),
              )
            ).filter((o): o is NonNullable<typeof o> => o !== null);
        if (!alive) return;
        const opts = mine.map((o) => ({ id: o.id, name: o.name }));
        setOrgs(opts);
        const pick =
          (l.bonusOrgId && opts.find((o) => o.id === l.bonusOrgId)?.id) ||
          opts.find((o) => o.id === session.orgId)?.id ||
          opts[0]?.id ||
          "";
        setOrgId(pick);
        if (!pick) {
          setList(await api.listReferrals().catch(() => []));
        }
      } catch (e) {
        if (!alive) return;
        if (e instanceof ApiError && e.status === 403) setEnabled(false);
        else setError(errText(e));
      }
    })();
    return () => {
      alive = false;
    };
  }, [isLoggedIn]);

  const loadOrg = useCallback(async (id: string) => {
    if (!id) return;
    const [tm, rs] = await Promise.all([api.referralTerms(id).catch(() => null), api.listReferrals(id).catch(() => [] as Referral[])]);
    if (tm) setTerms(tm);
    setList(rs ?? []);
  }, []);

  useEffect(() => {
    if (orgId) void loadOrg(orgId);
  }, [orgId, loadOrg]);

  async function changeOrg(id: string) {
    setError(null);
    setNotice(null);
    try {
      setLink(await api.setReferralLinkOrg(id));
      setOrgId(id);
    } catch (e) {
      setError(errText(e));
    }
  }

  async function copy() {
    const url = link?.shortUrl || link?.url;
    if (!url) return;
    try {
      await navigator.clipboard?.writeText(url);
      setCopied(true);
      setTimeout(() => setCopied(false), 1500);
    } catch {
      /* clipboard may be blocked */
    }
  }

  async function openQR() {
    if (!link?.bonusOrgId) return;
    // without the plan's entitlements the panel still works: a plain QR is free on every plan
    setQr(await api.entitlements(link.bonusOrgId).catch(() => "plain" as const));
  }

  async function rotate() {
    const ok = await confirm({
      title: t("Make a new referral link?"),
      body: t("The current link stops working, and so do QR codes of it you printed or shared. Friends who already signed up through it keep counting."),
      confirmLabel: t("Make a new link"),
      cancelLabel: t("Cancel"),
    });
    if (!ok) return;
    setError(null);
    try {
      setLink(await api.rotateReferralLink());
    } catch (e) {
      setError(errText(e));
    }
  }

  async function invite(e: FormEvent) {
    e.preventDefault();
    const to = email.trim();
    if (!to) return;
    setBusy(true);
    setError(null);
    setNotice(null);
    try {
      const r = await api.inviteReferral(to, orgId || undefined);
      setNotice(r.sent ? t("Invitation sent to {email}.", { email: to }) : t("Invitation created, but the email wasn't sent."));
      setEmail("");
      if (orgId) await loadOrg(orgId);
      else setList(await api.listReferrals().catch(() => []));
    } catch (err) {
      if (err instanceof ApiError && err.status === 409) setError(t("This address was invited recently."));
      else if (err instanceof ApiError && err.status === 429) setError(t("You've sent the most invitations for today; try again tomorrow."));
      else setError(errText(err));
    } finally {
      setBusy(false);
    }
  }

  async function withdraw(r: Referral) {
    const ok = await confirm({
      title: t("Withdraw the invitation?"),
      body: t("The invitation link sent to {email} stops working.", { email: r.invitee }),
      confirmLabel: t("Withdraw"),
      cancelLabel: t("Cancel"),
      danger: true,
    });
    if (!ok) return;
    setError(null);
    try {
      await api.withdrawReferral(r.id);
      setList((l) => (l ?? []).filter((x) => x.id !== r.id));
    } catch (e) {
      setError(errText(e));
    }
  }

  const head = (
    <div className="page-head">
      <div>
        <h1><BonusIcon /> {t("Referral bonus")}</h1>
        <div className="sub">{t("Invite friends to lnk.by and get more capacity while they pay.")}</div>
      </div>
    </div>
  );
  // the other kind of invitation, for a user who came here by mistake
  const teammates = (
    <div className="muted" style={{ fontSize: 13 }}>
      {rich(t("Want a teammate to work in your organization instead? Invite them on {page}: no bonus, but they see and edit your links."),
        { page: <Link to="/organizations">{t("Organizations")}</Link> })}
    </div>
  );

  if (!isLoggedIn) {
    return (
      <>
        {head}
        <SignInPrompt note={t("Invite friends to lnk.by and get more capacity while they pay.")} />
      </>
    );
  }
  if (enabled === false) {
    return (
      <>
        {head}
        <div className="card"><div className="empty">{t("The Referral bonus isn't available right now.")}</div></div>
      </>
    );
  }
  if (enabled === null || orgs === null) {
    return (
      <>
        {head}
        {error ? <div className="err">{error}</div> : <div className="card"><div className="empty"><span className="spinner" /> {t("Loading…")}</div></div>}
      </>
    );
  }

  const shown = link?.shortUrl || link?.url || "";
  return (
    <>
      {head}
      {error && <div className="err">{error}</div>}
      {notice && <div className="ok-note">{notice}</div>}

      <div className="card pad" style={{ marginBottom: 16 }}>
        <div className="chart-head"><h2>{t("How it works")}</h2></div>
        {terms && (
          <div style={{ display: "grid", gap: 4, fontSize: 14 }}>
            {termsSentences(terms).map((s, i) => <div key={i}>{s}</div>)}
          </div>
        )}
        {terms && orgId && (
          <div style={{ marginTop: 12, fontWeight: 600 }}>
            {standingText(terms)}
            {terms.waiting > 0 && <span className="muted" style={{ fontWeight: 400 }}> · {t("Waiting for a free slot: {n}", { n: terms.waiting })}</span>}
            {nextStepText(terms) && <div className="usage-hint" style={{ fontWeight: 400, marginTop: 4 }}><BonusIcon /> {nextStepText(terms)}</div>}
          </div>
        )}
      </div>

      {orgId && <ContestCard orgId={orgId} orgName={orgs.find((o) => o.id === orgId)?.name ?? ""} />}

      <div className="card pad" style={{ marginBottom: 16, display: "grid", gap: 14 }}>
        <div style={{ display: "grid", gap: 4, fontSize: 14 }}>
          <div>{t("A friend who follows your link or invitation signs up for their own lnk.by account and organization, and pays for their own plan. They don't join your organization and can't see your links.")}</div>
          {teammates}
        </div>
        <div>
          <div className="chart-head"><h2>{t("Your referral link")}</h2></div>
          <div style={{ display: "flex", gap: 8, alignItems: "center", flexWrap: "wrap" }}>
            <input className="fld-input" style={{ flex: "1 1 260px", maxWidth: 480 }} readOnly dir="ltr" value={shown} onFocus={(e) => e.target.select()} aria-label={t("Your referral link")} />
            <button className="btn btn-primary btn-sm" disabled={!shown} onClick={() => void copy()}>{copied ? t("Copied") : t("Copy")}</button>
            {link?.shortKey && link.bonusOrgId && (
              <button className="btn btn-ghost btn-sm" onClick={() => void openQR()} title={t("A QR code of your referral link, for a poster, a slide or a business card")}>▦ {t("QR code")}</button>
            )}
            <button className="btn btn-ghost btn-sm" onClick={() => void rotate()} title={t("Make a new link; the current one stops working")}>↻ {t("New link")}</button>
          </div>
        </div>

        {orgs.length > 0 ? (
          <label className="field-row" style={{ justifyContent: "flex-start" }}>
            <span title={t("Your friend's subscription adds capacity to this organization of yours; it doesn't invite them into it.")}>{t("Your organization that earns the bonus")}</span>
            <select value={orgId} onChange={(e) => void changeOrg(e.target.value)}>
              {orgs.map((o) => <option key={o.id} value={o.id}>{o.name}</option>)}
            </select>
          </label>
        ) : (
          <div className="muted">{t("You need to be an admin of an organization to receive the bonus.")}</div>
        )}

        <form onSubmit={invite} style={{ display: "flex", gap: 8, alignItems: "center", flexWrap: "wrap" }}>
          <input className="fld-input" style={{ flex: "1 1 260px", maxWidth: 360 }} type="email" dir="ltr" required
            placeholder={t("friend@example.com")} value={email} onChange={(e) => setEmail(e.target.value)} aria-label={t("Friend's email")} />
          <button className="btn btn-primary btn-sm" disabled={busy || !email.trim() || orgs.length === 0}>{busy ? <span className="spinner" /> : t("Invite by email")}</button>
        </form>
      </div>

      <div className="card">
        <div className="table-wrap">
          <table className="links">
            <thead>
              <tr>
                <th>{t("Friend")}</th>
                <th>{t("Source")}</th>
                <th>{t("Sent")}</th>
                <th>{t("Status")}</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {list === null && <tr><td colSpan={5}><div className="empty"><span className="spinner" /> {t("Loading…")}</div></td></tr>}
              {list?.length === 0 && (
                <tr><td colSpan={5}><div className="empty">{t("No referrals yet. Share your link or invite a friend by email.")}</div></td></tr>
              )}
              {list?.map((r) => (
                <tr key={r.id}>
                  <td dir="ltr">{r.invitee || "—"}</td>
                  <td>{r.source === "invite" ? t("Invitation") : t("Link")}</td>
                  <td style={{ whiteSpace: "nowrap" }}>{fmtDate(r.createdAt)}</td>
                  <td>
                    <span className={"pill " + referralStatusPill(r.status)} style={{ textTransform: "none" }}>{referralStatusText(r)}</span>
                  </td>
                  <td style={{ textAlign: "end" }}>
                    {r.status === "invited" && <button className="iconbtn danger" onClick={() => void withdraw(r)}>{t("Withdraw")}</button>}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </div>
      {orgs.length > 0 && orgId && (
        <p className="muted" style={{ fontSize: 12.5, marginTop: 10 }}>
          {rich(t("Shown: your referrals and every referral earning for {org}."), { org: <strong>{orgs.find((o) => o.id === orgId)?.name}</strong> })}
        </p>
      )}
      {qr && link?.shortKey && link.bonusOrgId && (
        <QRPanel
          url={link.shortUrl}
          shortKey={link.shortKey}
          orgId={link.bonusOrgId}
          canBrand={qr !== "plain" && (qr.customQR ?? false)}
          maxCodes={qr !== "plain" ? qr.maxQRCodesPerLink ?? 1 : 1}
          customRefs={qr !== "plain" && (qr.customQRRefs ?? false)}
          onClose={() => setQr(null)}
        />
      )}
    </>
  );
}
