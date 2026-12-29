import { useCallback, useEffect, useMemo, useState, type FormEvent, type ReactNode } from "react";
import { Link, useLocation, useNavigate, useParams } from "react-router-dom";
import { api } from "../api/client";
import type { AppealKind, Me, Plan, Request, RequestGrant, RequestQuery, RequestThread, RequestType, UsageField } from "../api/types";
import { SignInPrompt } from "../components/SignInPrompt";
import { featureName } from "../lib/bonus";
import { fmtRelative, t } from "../lib/i18n";
import {
  MAX_TEXT, REQUEST_METERS, draftError, outcomeText, parsePrefill, requestTypeName, requestsChanged, statusLabel, statusPill, subjectOf,
} from "../lib/requests";
import { session } from "../lib/session";
import { useSession } from "../lib/useSession";

const msg = (e: unknown, fallback: string) => (e instanceof Error ? e.message : fallback);

function StatusPill({ r }: { r: Request }) {
  return <span className={"pill " + statusPill(r.status)}>{statusLabel(r.status)}</span>;
}

// /requests (docs/REQUESTS.md): My requests / To decide. A request is a structured conversation about one thing
// that needs a decision — more capacity, a custom plan, an appeal of a block — not chat.
export default function Requests() {
  const { isLoggedIn } = useSession();
  const navigate = useNavigate();
  const location = useLocation();
  const box: "mine" | "decide" = new URLSearchParams(location.search).get("box") === "decide" ? "decide" : "mine";
  const [status, setStatus] = useState<RequestQuery["status"]>("");
  const [list, setList] = useState<Request[] | null>(null);
  const [counts, setCounts] = useState<{ toDecide: number; mineOpen: number } | null>(null);
  const [error, setError] = useState<string | null>(null);

  const load = useCallback(async () => {
    setError(null);
    try {
      const [page, sum] = await Promise.all([api.requests({ box, status, limit: 100 }), api.requestSummary()]);
      setList(page.requests);
      setCounts(sum);
    } catch (e) {
      setError(msg(e, t("Couldn't load the requests.")));
    }
  }, [box, status]);

  useEffect(() => {
    if (isLoggedIn) void load();
  }, [isLoggedIn, load]);

  if (!isLoggedIn) {
    return (
      <>
        <div className="page-head"><h1>{t("Requests")}</h1></div>
        <SignInPrompt note={t("Ask your admins or lnk.by for more, and follow the answer.")} />
      </>
    );
  }

  return (
    <>
      <div className="page-head">
        <div>
          <h1>{t("Requests")}</h1>
          <div className="sub">{t("Ask for something that needs a decision — more capacity, a custom plan, an appeal of a block — and follow the answer here. Approving applies the change.")}</div>
        </div>
        <Link className="btn btn-primary" to="/requests/new">{t("New request")}</Link>
      </div>

      <div className="inbox-toolbar">
        <div className="seg" role="tablist" aria-label={t("Requests")}>
          <button type="button" role="tab" aria-selected={box === "mine"} aria-pressed={box === "mine"} onClick={() => navigate("/requests")}>
            {t("My requests")}{counts && counts.mineOpen > 0 ? ` (${counts.mineOpen})` : ""}
          </button>
          <button type="button" role="tab" aria-selected={box === "decide"} aria-pressed={box === "decide"} onClick={() => navigate("/requests?box=decide")}>
            {t("To decide")}{counts && counts.toDecide > 0 ? ` (${counts.toDecide})` : ""}
          </button>
        </div>
        <select className="filter-select" aria-label={t("Status")} value={status} onChange={(e) => setStatus(e.target.value as RequestQuery["status"])}>
          <option value="">{t("Any status")}</option>
          <option value="pending">{t("Pending")}</option>
          <option value="closed">{t("Closed")}</option>
        </select>
      </div>

      {error && <div className="err">{error}</div>}
      <div className="card">
        {list === null ? (
          <div className="empty"><span className="spinner" /> {t("Loading…")}</div>
        ) : list.length === 0 ? (
          <div className="empty">{box === "decide" ? t("Nothing waits for your decision.") : t("You haven't asked for anything yet.")}</div>
        ) : (
          <ul className="inbox-list">
            {list.map((r) => (
              <li key={r.id} className="inbox-row req-row">
                <Link to={`/requests/${r.id}`} className="req-link">
                  <span className="req-main">
                    <strong>{subjectOf(r)}</strong>
                    <span className="inbox-meta">
                      {requestTypeName(r.type)}
                      {box === "decide" && (r.requesterName || r.requesterEmail) && <> · <bdi>{r.requesterName || r.requesterEmail}</bdi></>}
                      {r.orgName && <> · <bdi>{r.orgName}</bdi></>}
                      {" · "}<time dateTime={r.createdAt}>{fmtRelative(r.createdAt)}</time>
                      {r.comments > 0 && <> · 💬 {r.comments}</>}
                    </span>
                  </span>
                  <StatusPill r={r} />
                </Link>
              </li>
            ))}
          </ul>
        )}
      </div>
    </>
  );
}

// ---- detail ----------------------------------------------------------------------------------------

function PayloadView({ r }: { r: Request }) {
  const p = r.payload as Record<string, unknown>;
  const rows: [string, ReactNode][] = [];
  switch (r.type) {
    case "more_capacity":
      rows.push([t("What"), featureName(String(p.meter ?? ""))], [t("How many more"), String(p.amount ?? "")]);
      if (p.reason) rows.push([t("Why"), String(p.reason)]);
      break;
    case "custom_plan": {
      const limits = (p.limits ?? {}) as Record<string, number>;
      for (const [k, v] of Object.entries(limits)) rows.push([featureName(k), t("{n} in total", { n: v })]);
      if (p.budget) rows.push([t("Budget"), String(p.budget)]);
      if (p.message) rows.push([t("Message"), String(p.message)]);
      break;
    }
    case "blocked_appeal":
      if (p.value) rows.push([p.kind === "shortcode" ? t("Short code") : t("Link"), <bdi key="v" dir="ltr">{String(p.value)}</bdi>]);
      rows.push([t("Explanation"), String(p.explanation ?? "")]);
      break;
  }
  return (
    <dl className="req-payload">
      {rows.map(([k, v], i) => (
        <div key={i}><dt>{k}</dt><dd>{v}</dd></div>
      ))}
    </dl>
  );
}

/** The superadmin's choice when approving a custom plan: comps (extra limits) and/or a plan. */
function CustomPlanDecision({ r, grants, setGrants, plan, setPlan }: {
  r: Request; grants: RequestGrant[]; setGrants: (g: RequestGrant[]) => void; plan: string; setPlan: (p: string) => void;
}) {
  const [plans, setPlans] = useState<Plan[]>([]);
  useEffect(() => {
    api.listPlans().then(setPlans, () => setPlans([]));
  }, []);
  // prefill a comp for each wanted limit (what is wanted beyond the current limit)
  useEffect(() => {
    const wanted = ((r.payload as Record<string, unknown>).limits ?? {}) as Record<string, number>;
    if (!r.orgId || !Object.keys(wanted).length) return;
    api.orgUsage(r.orgId).then((u) => {
      setGrants(Object.entries(wanted).map(([k, v]) => {
        const m = u.meters[k as UsageField];
        return { feature: k, delta: m && m.limit >= 0 ? Math.max(1, v - m.limit) : v };
      }));
    }, () => setGrants(Object.entries(wanted).map(([k, v]) => ({ feature: k, delta: v }))));
  }, [r.orgId, r.payload, setGrants]);
  const set = (i: number, g: Partial<RequestGrant>) => setGrants(grants.map((x, j) => (j === i ? { ...x, ...g } : x)));
  const visible = plans.filter((p) => p.audience === "everyone" || p.ownerOrgId === r.orgId);
  return (
    <div className="req-decision">
      <div className="muted">{t("Extra limits (added on top of the plan; they survive plan changes):")}</div>
      {grants.map((g, i) => (
        <div key={i} className="req-grant">
          <select className="fld-input" value={g.feature} aria-label={t("Limit")} onChange={(e) => set(i, { feature: e.target.value })}>
            {REQUEST_METERS.map((m) => <option key={m} value={m}>{featureName(m)}</option>)}
          </select>
          <input className="fld-input" type="number" min={1} aria-label={t("How many more")} value={g.delta ?? ""} onChange={(e) => set(i, { delta: Number(e.target.value) || undefined })} />
          <button type="button" className="btn btn-ghost btn-sm" onClick={() => setGrants(grants.filter((_, j) => j !== i))} aria-label={t("Remove")}>✕</button>
        </div>
      ))}
      <button type="button" className="btn btn-ghost btn-sm" onClick={() => setGrants([...grants, { feature: "maxShortURLs", delta: 1 }])}>+ {t("Add a limit")}</button>
      <label className="req-plan">
        <span>{t("Move to plan")}</span>
        <select className="fld-input" value={plan} onChange={(e) => setPlan(e.target.value)}>
          <option value="">{t("Keep the current plan")}</option>
          {visible.map((p) => <option key={p.plan} value={String(p.plan)}>{p.name}</option>)}
        </select>
      </label>
      <div className="muted req-note">{t("Prices and discounts can't be set here yet: write the offer in the comment and arrange it in Payments.")}</div>
    </div>
  );
}

export function RequestDetail() {
  const { id = "" } = useParams();
  const { isLoggedIn } = useSession();
  const [r, setR] = useState<RequestThread | null>(null);
  const [me, setMe] = useState<Me | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [comment, setComment] = useState("");
  const [busy, setBusy] = useState(false);
  const [forward, setForward] = useState(true);
  const [grants, setGrants] = useState<RequestGrant[]>([]);
  const [plan, setPlan] = useState("");

  const load = useCallback(() => {
    api.request(id).then(setR, (e) => setError(msg(e, t("Couldn't load the request."))));
  }, [id]);
  useEffect(() => {
    if (isLoggedIn) {
      load();
      api.me().then(setMe, () => setMe(null));
    }
  }, [isLoggedIn, load]);

  async function act(f: () => Promise<RequestThread>) {
    setBusy(true);
    setError(null);
    try {
      setR(await f());
      setComment("");
      requestsChanged();
    } catch (e) {
      setError(msg(e, t("That didn't work.")));
    } finally {
      setBusy(false);
    }
  }

  if (!isLoggedIn) return <SignInPrompt note={t("Sign in to see this request.")} />;
  if (!r) {
    return error ? <div className="err">{error}</div> : <div className="empty"><span className="spinner" /> {t("Loading…")}</div>;
  }
  const outcome = outcomeText(r);
  const superadmin = me?.superadmin ?? false;
  const followUp = (r.result?.followUp ?? null) as Record<string, string> | null;
  const tooLong = comment.trim().length > MAX_TEXT;

  function onComment(e: FormEvent) {
    e.preventDefault();
    if (comment.trim() && !tooLong) void act(() => api.commentRequest(r!.id, comment));
  }

  return (
    <>
      <div className="page-head">
        <div>
          <div className="sub"><Link to={r.canDecide ? "/requests?box=decide" : "/requests"}>← {t("Requests")}</Link></div>
          <h1>{subjectOf(r)} <StatusPill r={r} /></h1>
          <div className="sub">
            {requestTypeName(r.type)}
            {(r.requesterName || r.requesterEmail) && <> · {t("asked by {who}", { who: r.requesterName || r.requesterEmail || "" })}</>}
            {r.orgName && <> · <bdi>{r.orgName}</bdi></>}
            {" · "}{fmtRelative(r.createdAt)}
            {r.status === "pending" && r.expiresAt && <> · {t("expires {when}", { when: fmtRelative(r.expiresAt) })}</>}
          </div>
        </div>
      </div>
      {error && <div className="err">{error}</div>}

      <div className="card pad">
        <PayloadView r={r} />
        {r.decider === "superadmins" && <div className="muted req-note">{t("Decided by lnk.by.")}</div>}
        {r.decider === "org_admins" && <div className="muted req-note">{t("Decided by the admins of {org}.", { org: r.orgName ?? "" })}</div>}
        {outcome && <div className="inbox-note" role="status">✅ {outcome}</div>}
        {r.parentId && <div className="req-note"><Link to={`/requests/${r.parentId}`}>{t("Forwarded from a member's request")}</Link></div>}
        {r.forwardedTo && <div className="req-note"><Link to={`/requests/${r.forwardedTo}`}>{t("See the forwarded request")}</Link></div>}
        {followUp && superadmin && (
          <div className="req-note">
            {t("Finish by hand:")} <Link to={followUp.plans}>{t("Plan catalog")}</Link> · <Link to={followUp.limits}>{t("Organizations → Limits")}</Link> · <Link to={followUp.payments}>{t("Payments")}</Link>
          </div>
        )}
        {r.type === "more_capacity" && r.status === "approved" && r.result?.outcome === "admin_upgrades" && r.canComment && !r.isRequester && (
          <div className="req-note"><Link to="/plan">{t("Upgrade the plan")}</Link></div>
        )}
      </div>

      <h2 className="req-h">{t("Conversation")}</h2>
      <ol className="req-thread">
        {r.thread.length === 0 && <li className="muted">{t("No comments yet.")}</li>}
        {r.thread.map((c) => (
          <li key={c.id} className={"req-comment req-" + c.kind + (c.authorRole === "requester" ? " req-mine-side" : "")}>
            <div className="req-comment-head">
              <strong>
                {c.authorRole === "system" ? t("lnk.by") : c.authorName || c.authorEmail || (c.authorRole === "decider" && r.decider === "superadmins" ? t("lnk.by") : t("An admin"))}
              </strong>
              {c.kind === "decision" && <span className="pill pill-closed">{t("Decision")}</span>}
              <time dateTime={c.createdAt}>{fmtRelative(c.createdAt)}</time>
            </div>
            <div className="req-body">{c.body}</div>
          </li>
        ))}
      </ol>

      {r.canComment && (
        <form className="card pad req-form" onSubmit={onComment}>
          <textarea className="fld-input" rows={3} value={comment} maxLength={MAX_TEXT + 100} onChange={(e) => setComment(e.target.value)}
            placeholder={r.canDecide ? t("Ask a question, or explain your decision") : t("Add a comment")} aria-label={t("Comment")} />
          {tooLong && <div className="err">{t("Keep it under {max} characters.", { max: MAX_TEXT })}</div>}

          {r.canDecide && r.type === "more_capacity" && (
            <label className="req-check">
              <input type="checkbox" checked={forward} onChange={(e) => setForward(e.target.checked)} />{" "}
              {t("If the plan has no room for this, forward it to lnk.by as a custom plan request (otherwise you upgrade the plan yourself)")}
            </label>
          )}
          {r.canDecide && r.type === "custom_plan" && superadmin && (
            <CustomPlanDecision r={r} grants={grants} setGrants={setGrants} plan={plan} setPlan={setPlan} />
          )}

          <div className="req-actions">
            <button type="submit" className="btn btn-ghost" disabled={busy || !comment.trim() || tooLong}>{t("Comment")}</button>
            {r.canWithdraw && (
              <button type="button" className="btn btn-ghost" disabled={busy} onClick={() => void act(() => api.withdrawRequest(r.id))}>{t("Withdraw")}</button>
            )}
            {r.canDecide && (
              <>
                <button type="button" className="btn btn-ghost btn-danger" disabled={busy || tooLong} onClick={() => void act(() => api.rejectRequest(r.id, comment.trim() || undefined))}>
                  {t("Reject")}
                </button>
                <button type="button" className="btn btn-primary" disabled={busy || tooLong} onClick={() => void act(() => api.approveRequest(r.id, {
                  comment: comment.trim() || undefined,
                  ...(r.type === "more_capacity" && !forward && { forward: false }),
                  ...(r.type === "custom_plan" && grants.length > 0 && { grants: grants.filter((g) => g.delta && g.delta > 0) }),
                  ...(r.type === "custom_plan" && plan !== "" && { plan: Number(plan) }),
                }))}>
                  {t("Approve")}
                </button>
              </>
            )}
          </div>
        </form>
      )}
    </>
  );
}

// ---- new -------------------------------------------------------------------------------------------

export function NewRequest() {
  const { isLoggedIn } = useSession();
  const navigate = useNavigate();
  const location = useLocation();
  const prefill = useMemo(() => parsePrefill(location.search), [location.search]);
  const [type, setType] = useState<RequestType>(prefill.type);
  const [meter, setMeter] = useState<UsageField>(prefill.meter ?? "maxShortURLs");
  const [amount, setAmount] = useState<number | undefined>(prefill.amount ?? 1);
  const [message, setMessage] = useState("");
  const [budget, setBudget] = useState("");
  const [limits, setLimits] = useState<Record<string, number>>(prefill.meter ? { [prefill.meter]: 0 } : {});
  const [kind, setKind] = useState<AppealKind>(prefill.kind ?? "target");
  const [value, setValue] = useState(prefill.value ?? "");
  const [isAdmin, setIsAdmin] = useState<boolean | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    const org = session.orgId;
    if (!isLoggedIn || !org) return;
    api.orgUsage(org).then((u) => setIsAdmin(u.isAdmin), () => setIsAdmin(false));
  }, [isLoggedIn]);

  if (!isLoggedIn) return <SignInPrompt note={t("Sign in to file a request.")} />;

  // members ask their admins for more; admins ask lnk.by for a custom plan
  const types: RequestType[] = isAdmin ? ["custom_plan", "blocked_appeal"] : ["more_capacity", "blocked_appeal"];
  const shown: RequestType = types.includes(type) ? type : types[0];

  async function submit(e: FormEvent) {
    e.preventDefault();
    const f = { meter, amount, limits, message, kind, value, explanation: message };
    const bad = draftError(shown, f);
    if (bad) {
      setError(bad);
      return;
    }
    setBusy(true);
    setError(null);
    try {
      const payload =
        shown === "more_capacity" ? { meter, amount: amount ?? 1, reason: message.trim() || undefined }
        : shown === "custom_plan" ? { limits: Object.fromEntries(Object.entries(limits).filter(([, n]) => n > 0)), budget: budget.trim() || undefined, message: message.trim() || undefined }
        : { kind, value: kind === "target" || kind === "shortcode" ? value.trim() : undefined, explanation: message.trim() };
      const r = await api.createRequest(shown, payload);
      requestsChanged();
      navigate(`/requests/${r.id}`);
    } catch (err) {
      setError(msg(err, t("Couldn't send the request.")));
    } finally {
      setBusy(false);
    }
  }

  return (
    <>
      <div className="page-head">
        <div>
          <div className="sub"><Link to="/requests">← {t("Requests")}</Link></div>
          <h1>{t("New request")}</h1>
        </div>
      </div>
      <form className="card pad form-grid req-new" onSubmit={submit}>
        <label className="field-row">
          <span>{t("What do you need?")}</span>
          <select value={shown} onChange={(e) => setType(e.target.value as RequestType)}>
            {types.map((x) => <option key={x} value={x}>{requestTypeName(x)}</option>)}
          </select>
        </label>

        {shown === "more_capacity" && (
          <>
            <div className="muted">{t("Your organization's admins decide. If the plan has no room, they can forward it to lnk.by.")}</div>
            <label className="field-row">
              <span>{t("More of")}</span>
              <select value={meter} onChange={(e) => setMeter(e.target.value as UsageField)}>
                {REQUEST_METERS.map((m) => <option key={m} value={m}>{featureName(m)}</option>)}
              </select>
            </label>
            <label className="field-row">
              <span>{t("How many more")}</span>
              <input type="number" min={1} max={1000000} value={amount ?? ""} onChange={(e) => setAmount(Number(e.target.value) || undefined)} />
            </label>
            <label className="field-row">
              <span>{t("Why (optional)")}</span>
              <textarea rows={3} value={message} onChange={(e) => setMessage(e.target.value)} />
            </label>
          </>
        )}

        {shown === "custom_plan" && (
          <>
            <div className="muted">{t("lnk.by decides. Say which limits you need in total; we may offer extra limits, a special plan or a price.")}</div>
            {REQUEST_METERS.map((m) => (
              <label key={m} className="field-row">
                <span>{featureName(m)}</span>
                <input type="number" min={0} placeholder={t("as now")} value={limits[m] || ""} onChange={(e) => setLimits({ ...limits, [m]: Number(e.target.value) || 0 })} />
              </label>
            ))}
            <label className="field-row">
              <span>{t("Budget (optional)")}</span>
              <input maxLength={200} value={budget} onChange={(e) => setBudget(e.target.value)} placeholder={t("e.g. about $50 a month")} />
            </label>
            <label className="field-row">
              <span>{t("Message")}</span>
              <textarea rows={4} value={message} onChange={(e) => setMessage(e.target.value)} />
            </label>
          </>
        )}

        {shown === "blocked_appeal" && (
          <>
            <div className="muted">{t("lnk.by reviews it. If it was a mistake, approving allows it at once.")}</div>
            <label className="field-row">
              <span>{t("What was blocked")}</span>
              <select value={kind} onChange={(e) => setKind(e.target.value as AppealKind)}>
                <option value="target">{t("A link I tried to shorten")}</option>
                <option value="shortcode">{t("A short code I tried to use")}</option>
                <option value="organization">{t("This organization")}</option>
              </select>
            </label>
            {(kind === "target" || kind === "shortcode") && (
              <label className="field-row">
                <span>{kind === "target" ? t("Link") : t("Short code")}</span>
                <input dir="ltr" value={value} onChange={(e) => setValue(e.target.value)} />
              </label>
            )}
            <label className="field-row">
              <span>{t("Why it should be allowed")}</span>
              <textarea rows={4} value={message} onChange={(e) => setMessage(e.target.value)} />
            </label>
          </>
        )}

        {error && <div className="err">{error}</div>}
        <div className="req-actions">
          <button type="submit" className="btn btn-primary" disabled={busy}>{t("Send request")}</button>
        </div>
      </form>
    </>
  );
}
