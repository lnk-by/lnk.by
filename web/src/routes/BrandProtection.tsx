import { useCallback, useEffect, useState, type FormEvent } from "react";
import { api } from "../api/client";
import { SignInPrompt } from "../components/SignInPrompt";
import { useConfirm } from "../components/Confirm";
import { ensureActiveOrg } from "../lib/org";
import { useSession } from "../lib/useSession";
import type { ProtectedEntry, ProtectionKind } from "../api/types";
import { fmtDate, fmtDateTime, t } from "../lib/i18n";
import { FullActions, UsageMeter, meterFull } from "../components/UsageMeter";
import { LimitNudge } from "../components/LimitNudge";
import { useUsage } from "../lib/useUsage";

function msg(e: unknown, fallback: string): string {
  return e instanceof Error ? e.message : fallback;
}

function StatusPill({ status }: { status: string }) {
  const label = status === "pending" ? t("pending") : status === "approved" ? t("approved") : status === "rejected" ? t("rejected") : status;
  return <span className={`pill pill-${status}`}>{label}</span>;
}

const kindLabel = (k: string) => (k === "domain" ? t("Domain") : k === "shortcode" ? t("Short code") : k);

export default function BrandProtection() {
  const { isLoggedIn } = useSession();
  const confirm = useConfirm();
  const [list, setList] = useState<ProtectedEntry[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [kind, setKind] = useState<ProtectionKind>("domain");
  const [value, setValue] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const meters = useUsage();
  const reloadMeters = meters.reload;

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      await ensureActiveOrg();
      setList(await api.listProtections());
    } catch (e) {
      setError(msg(e, t("Failed to load protections.")));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    if (isLoggedIn) void load();
    else setLoading(false);
  }, [isLoggedIn, load]);

  async function submit(e: FormEvent) {
    e.preventDefault();
    const v = value.trim();
    if (!v) return;
    setSubmitting(true);
    setError(null);
    try {
      const entry = await api.requestProtection(kind, v);
      setList((p) => [entry, ...p]);
      setValue("");
      reloadMeters();
    } catch (e) {
      setError(msg(e, t("Couldn't submit the request.")));
    } finally {
      setSubmitting(false);
    }
  }

  async function withdraw(id: string) {
    const ok = await confirm({
      title: t("Withdraw request?"),
      body: t("This protection request will be withdrawn."),
      confirmLabel: t("Withdraw"),
      danger: true,
    });
    if (!ok) return;
    setError(null);
    try {
      await api.deleteProtection(id);
      setList((p) => p.filter((x) => x.id !== id));
      reloadMeters();
    } catch (e) {
      setError(msg(e, t("Couldn't withdraw the request.")));
    }
  }

  if (!isLoggedIn) {
    return (
      <>
        <div className="page-head"><h1>{t("Brand protection")}</h1></div>
        <SignInPrompt note={t("Protect your brand domains and reserve short codes.")} />
      </>
    );
  }

  return (
    <>
      <div className="page-head">
        <div>
          <h1>{t("Brand protection")}</h1>
          <div className="sub">
            {t("Protect your domain (so look-alike links are flagged) or reserve a short code (so no one else can register it, e.g. {example}).", { example: "lnk.by/yourbrand" })}{" "}
            {t("Requests are reviewed by our team before they take effect.")}
          </div>
        </div>
      </div>

      <UsageMeter field="maxBrandProtections" state={meters} />
      {error && <div className="err">{error}</div>}
      <LimitNudge error={error} />

      <form className="card create" onSubmit={submit}>
        <div className="create-row">
          <select className="filter-select" value={kind} onChange={(e) => setKind(e.target.value as ProtectionKind)}>
            <option value="domain">{t("Domain")}</option>
            <option value="shortcode">{t("Short code")}</option>
          </select>
          <label className="field" aria-label={t("Value to protect")}>
            <span className="glyph">🛡️</span>
            <input
              type="text"
              dir="ltr"
              placeholder={kind === "domain" ? "yourbrand.com" : "yourbrand"}
              value={value}
              onChange={(e) => setValue(e.target.value)}
            />
          </label>
          {meterFull(meters, "maxBrandProtections") ? (
            <FullActions field="maxBrandProtections" state={meters} />
          ) : (
            <button className="btn btn-primary" disabled={submitting}>
              {submitting ? <span className="spinner" /> : t("Request")}
            </button>
          )}
        </div>
        <div className="sched-hint">
          {kind === "domain"
            ? t("We'll flag shorten attempts whose target domain looks like yours (typosquats, homographs).")
            : t("We'll stop anyone else from creating a short link with this code.")}
        </div>
      </form>

      <div className="card">
        {loading ? (
          <div className="empty"><span className="spinner" /> {t("Loading…")}</div>
        ) : list.length === 0 ? (
          <div className="empty">{t("No protections yet — request one above.")}</div>
        ) : (
          <div className="table-wrap">
            <table className="links">
              <thead>
                <tr><th>{t("Protected value")}</th><th>{t("Kind")}</th><th>{t("Status")}</th><th>{t("Requested")}</th><th /></tr>
              </thead>
              <tbody>
                {list.map((p) => (
                  <tr key={p.id}>
                    <td><strong dir="ltr">{p.value}</strong>{p.reviewNote && <div className="muted" style={{ fontSize: 12 }}>{p.reviewNote}</div>}</td>
                    <td><span className="muted">{kindLabel(p.kind)}</span></td>
                    <td><StatusPill status={p.status} /></td>
                    <td><span className="muted" title={fmtDateTime(p.createdAt)}>{fmtDate(p.createdAt)}</span></td>
                    <td style={{ textAlign: "end" }}>
                      <button className="iconbtn danger" onClick={() => void withdraw(p.id)}>{t("Withdraw")}</button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>
    </>
  );
}
